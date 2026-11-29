package typ

import (
	"encoding/json"
	"time"

	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/meta"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/storage/api"
)

var (
	_ api.Object     = (*Sandbox)(nil)
	_ api.ObjectList = (*SandboxList)(nil)
)

type Phase string

const (
	PhasePending             Phase = "pending"
	PhaseScheduled           Phase = "scheduled"
	PhaseFailedToSchedule    Phase = "fail_to_schedule"
	PhaseRunning             Phase = "running"
	PhaseStopped             Phase = "stopped"
	PhaseScheduledForRemoval Phase = "scheduled_for_removal"
	PhaseFailed              Phase = "failed"
)

// Resources is what backbone's own SandboxResources describes: fractional
// cores, bytes.
type Resources struct {
	Cpu          float64 `json:"cpu"`
	MemoryBytes  int64   `json:"memory_bytes"`
	StorageBytes int64   `json:"storage_bytes"`
}

// Affinity constrains which nodes a sandbox may be scheduled onto, by
// matching against a node's own labels -- the same ANDed label-matching
// backbone's own SandboxFilter.label_selector already uses.
type Affinity struct {
	// RequiredNodeLabels must all be present, with equal values, on a
	// node for it to be eligible at all. Empty means any node is
	// eligible.
	RequiredNodeLabels map[string]string `json:"required_node_labels,omitempty"`

	// PreferredNodeLabels aren't required: a node matching more of them
	// scores higher than one matching fewer, all else equal.
	PreferredNodeLabels map[string]string `json:"preferred_node_labels,omitempty"`
}

// Status is this sandbox's observed state.
type Status struct {
	Phase Phase `json:"phase"`
}

// Sandbox is the fleet's desired+observed state for one sandbox:
// ProvisionSandbox drives backbone's CreateSandbox/StartSandbox from it,
// and reports back into Status as it does. Exactly one of Image or
// CheckpointRef is expected to be set -- the same boot_source choice
// SandboxConfig itself offers -- CheckpointRef taking precedence when
// both are, since resuming already carries its own resources/boot config.
type Sandbox struct {
	meta.Metadata `json:"metadata"`

	// Realm scopes this sandbox to a tenant/isolation boundary.
	Realm string `json:"realm"`

	// NodeID is which node this sandbox is scheduled onto, set by the
	// scheduler. Empty until scheduled.
	NodeID string `json:"node_id"`

	Affinity Affinity `json:"affinity"`

	// Image identifies the rootfs to boot the sandbox from. Ignored if
	// CheckpointRef is set.
	Image string `json:"image,omitempty"`

	// CheckpointRef resumes the sandbox from a previously captured
	// Checkpoint instead of booting Image fresh.
	CheckpointRef string `json:"checkpoint_ref,omitempty"`

	Resources Resources `json:"resources"`

	Status Status `json:"status"`

	// IPAddress is set once the sandbox has been provisioned and attached
	// to a network.
	IPAddress string `json:"ip_address"`

	// DeletionTimestamp is nil unless removal of this sandbox has been
	// requested.
	DeletionTimestamp *time.Time `json:"deletion_timestamp,omitempty"`
}

func (*Sandbox) Kind() string { return "sandbox" }

// DeepCopy returns a deep copy, so mutating it never affects s --
// Metadata's Labels and DeletionTimestamp are copied rather than shared.
func (s *Sandbox) DeepCopy() api.Object {
	out := *s
	out.Metadata = s.Metadata.Clone()

	if s.DeletionTimestamp != nil {
		t := *s.DeletionTimestamp
		out.DeletionTimestamp = &t
	}

	return &out
}

type SandboxList struct {
	Items []Sandbox
}

func (SandboxList) Kind() string { return "sandbox" }

func (l *SandboxList) UnmarshalItems(rows []api.Row) error {
	l.Items = make([]Sandbox, len(rows))
	for i, row := range rows {
		if err := json.Unmarshal(row.Data, &l.Items[i]); err != nil {
			return err
		}
		l.Items[i].SetStateVersion(row.StateVersion)
	}
	return nil
}
