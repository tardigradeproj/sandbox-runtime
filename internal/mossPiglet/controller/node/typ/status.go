package typ

import (
	"encoding/json"
	"maps"
	"time"

	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/storage/api"
)

type ConditionType string

const (
	ConditionReady              ConditionType = "Ready"
	ConditionMemoryPressure     ConditionType = "MemoryPressure"
	ConditionDiskPressure       ConditionType = "DiskPressure"
	ConditionNetworkUnavailable ConditionType = "NetworkUnavailable"
)

type ConditionStatus string

const (
	ConditionTrue    ConditionStatus = "True"
	ConditionFalse   ConditionStatus = "False"
	ConditionUnknown ConditionStatus = "Unknown"
)

// Condition is one health signal about a node. LastHeartbeatTime is bumped
// every time the node reports this condition; LastTransitionTime only
// moves when Status itself flips.
type Condition struct {
	Type               ConditionType   `json:"type"`
	Status             ConditionStatus `json:"status"`
	Reason             string          `json:"reason"`
	Message            string          `json:"message"`
	LastHeartbeatTime  time.Time       `json:"last_heartbeat_time"`
	LastTransitionTime time.Time       `json:"last_transition_time"`
}

type AddressType string

const (
	AddressInternalIP AddressType = "InternalIP"
	AddressExternalIP AddressType = "ExternalIP"
	AddressHostname   AddressType = "Hostname"
)

type Address struct {
	Type    AddressType `json:"type"`
	Address string      `json:"address"`
}

// Resources is a resource snapshot, in the same units backbone uses for
// SandboxResources (fractional cores, bytes).
type Resources struct {
	Cpu          float64 `json:"cpu"`
	MemoryBytes  int64   `json:"memory_bytes"`
	StorageBytes int64   `json:"storage_bytes"`
}

type SystemInfo struct {
	MachineID       string `json:"machine_id"`
	KernelVersion   string `json:"kernel_version"`
	OperatingSystem string `json:"operating_system"`
	Architecture    string `json:"architecture"`
	KeeperVersion   string `json:"keeper_version"`
}

// Node is everything the fleet knows about one machine running
// backbone + the keeper agent, reported by that node's own agent.
type Node struct {
	ID          string            `json:"id"`
	Labels      map[string]string `json:"labels"`
	Capacity    Resources         `json:"capacity"`
	Allocatable Resources         `json:"allocatable"`
	Conditions  []Condition       `json:"conditions"`
	Addresses   []Address         `json:"addresses"`
	NodeInfo    SystemInfo        `json:"node_info"`

	// DeletionTimestamp is nil unless removal of this node has been
	// requested.
	DeletionTimestamp *time.Time `json:"deletion_timestamp,omitempty"`

	// StateVersion is Producer's best-known current value; Writer.Update
	// increments the stored value itself and rejects a stale one.
	StateVersion int64 `json:"state_version"`
}

func (Node) Kind() string { return "node" }

func (n Node) GetID() string { return n.ID }

func (n Node) GetStateVersion() int64 { return n.StateVersion }

// DeepCopy returns a deep copy, so mutating it never affects n -- Labels,
// Conditions, Addresses, and DeletionTimestamp are all copied rather than
// shared.
func (n Node) DeepCopy() api.Object {
	out := n

	if n.Labels != nil {
		out.Labels = make(map[string]string, len(n.Labels))
		maps.Copy(out.Labels, n.Labels)
	}

	out.Conditions = append([]Condition(nil), n.Conditions...)
	out.Addresses = append([]Address(nil), n.Addresses...)

	if n.DeletionTimestamp != nil {
		t := *n.DeletionTimestamp
		out.DeletionTimestamp = &t
	}

	return &out
}

type NodeList struct {
	Items []Node
}

func (NodeList) Kind() string { return "node" }

func (l *NodeList) UnmarshalItems(items []json.RawMessage) error {
	l.Items = make([]Node, len(items))
	for i, raw := range items {
		if err := json.Unmarshal(raw, &l.Items[i]); err != nil {
			return err
		}
	}
	return nil
}
