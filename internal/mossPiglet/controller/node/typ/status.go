package typ

import (
	"encoding/json"
	"time"

	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/meta"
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

// RootFSImage is one rootfs image already present locally on a node,
// mirroring backbone's own RootFSService.ListRootFS. Scheduling uses
// this to prefer a node that already has a sandbox's image cached, over
// one that would need to pull it first.
type RootFSImage struct {
	// Names are every reference (tag/URI) this image is known by -- what
	// Sandbox.Image is matched against.
	Names []string `json:"names"`

	SizeBytes int64 `json:"size_bytes"`
}

// Node is everything the fleet knows about one machine running
// backbone + the keeper agent, reported by that node's own agent.
type Node struct {
	meta.Metadata `json:"metadata"`

	Capacity    Resources   `json:"capacity"`
	Allocatable Resources   `json:"allocatable"`
	Conditions  []Condition `json:"conditions"`
	Addresses   []Address   `json:"addresses"`
	NodeInfo    SystemInfo  `json:"node_info"`

	// RootFS is every rootfs image this node already has pulled locally.
	RootFS []RootFSImage `json:"root_fs"`

	// DeletionTimestamp is nil unless removal of this node has been
	// requested.
	DeletionTimestamp *time.Time `json:"deletion_timestamp,omitempty"`
}

func (*Node) Kind() string { return "node" }

// DeepCopy returns a deep copy, so mutating it never affects n --
// Metadata's Labels, Conditions, Addresses, and DeletionTimestamp are all
// copied rather than shared.
func (n *Node) DeepCopy() api.Object {
	out := *n
	out.Metadata = n.Metadata.Clone()

	out.Conditions = append([]Condition(nil), n.Conditions...)
	out.Addresses = append([]Address(nil), n.Addresses...)

	out.RootFS = make([]RootFSImage, len(n.RootFS))
	for i, r := range n.RootFS {
		out.RootFS[i] = RootFSImage{Names: append([]string(nil), r.Names...), SizeBytes: r.SizeBytes}
	}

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

func (l *NodeList) UnmarshalItems(rows []api.Row) error {
	l.Items = make([]Node, len(rows))
	for i, row := range rows {
		if err := json.Unmarshal(row.Data, &l.Items[i]); err != nil {
			return err
		}
		l.Items[i].SetStateVersion(row.StateVersion)
	}
	return nil
}
