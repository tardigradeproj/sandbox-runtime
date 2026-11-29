package typ

import (
	"encoding/json"
	"maps"
	"time"

	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/meta"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/storage/api"
)

var (
	_ api.Object     = (*Checkpoint)(nil)
	_ api.ObjectList = (*CheckpointList)(nil)
)

// Locality is where a checkpoint's data lives, which depends on whether
// the node's own backbone (SRI) supports storing it anywhere other than
// locally.
type Locality string

const (
	LocalityLocal  Locality = "local"
	LocalityRemote Locality = "remote"
)

type Phase string

const (
	PhasePending  Phase = "pending"
	PhaseReady    Phase = "ready"
	PhaseFailed   Phase = "failed"
	PhaseRemoving Phase = "removing"
	PhaseRemoved  Phase = "removed"
)

// Resources is what backbone's own SandboxResources describes: fractional
// cores, bytes.
type Resources struct {
	Cpu          float64 `json:"cpu"`
	MemoryBytes  int64   `json:"memory_bytes"`
	StorageBytes int64   `json:"storage_bytes"`
}

// Source snapshots the sandbox a checkpoint was captured from, since
// that sandbox can be removed later while the checkpoint remains.
type Source struct {
	SandboxID string            `json:"sandbox_id"`
	Name      string            `json:"name"`
	Realm     string            `json:"realm"`
	Image     string            `json:"image,omitempty"`
	Resources Resources         `json:"resources"`
	Labels    map[string]string `json:"labels,omitempty"`
}

// Status is this checkpoint's observed state.
type Status struct {
	Phase  Phase  `json:"phase"`
	Source Source `json:"source"`
}

// Checkpoint is the fleet's record of one sandbox checkpoint, as captured
// by backbone's own CheckpointSandbox -- usable later as a sandbox's
// CheckpointRef boot source.
type Checkpoint struct {
	meta.Metadata `json:"metadata"`

	// NodeID is which node holds this checkpoint's data on disk.
	NodeID string `json:"node_id"`

	Locality Locality `json:"locality"`

	// Realm scopes this checkpoint to a tenant/isolation boundary.
	Realm string `json:"realm"`

	Status Status `json:"status"`

	CreatedAt time.Time `json:"created_at"`

	// DeletionTimestamp is nil unless removal of this checkpoint has
	// been requested.
	DeletionTimestamp *time.Time `json:"deletion_timestamp,omitempty"`
}

func (*Checkpoint) Kind() string { return "checkpoint" }

// DeepCopy returns a deep copy, so mutating it never affects c --
// Metadata's Labels, Status.Source's Labels, and DeletionTimestamp are
// all copied rather than shared.
func (c *Checkpoint) DeepCopy() api.Object {
	out := *c
	out.Metadata = c.Metadata.Clone()

	if c.Status.Source.Labels != nil {
		out.Status.Source.Labels = make(map[string]string, len(c.Status.Source.Labels))
		maps.Copy(out.Status.Source.Labels, c.Status.Source.Labels)
	}

	if c.DeletionTimestamp != nil {
		t := *c.DeletionTimestamp
		out.DeletionTimestamp = &t
	}

	return &out
}

type CheckpointList struct {
	Items []Checkpoint
}

func (CheckpointList) Kind() string { return "checkpoint" }

func (l *CheckpointList) UnmarshalItems(rows []api.Row) error {
	l.Items = make([]Checkpoint, len(rows))
	for i, row := range rows {
		if err := json.Unmarshal(row.Data, &l.Items[i]); err != nil {
			return err
		}
		l.Items[i].SetStateVersion(row.StateVersion)
	}
	return nil
}
