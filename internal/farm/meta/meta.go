package meta

import "maps"

// Metadata is the identity and bookkeeping every object carries,
// independent of whatever it represents. Embedding it gives a type
// GetID/GetStateVersion/SetStateVersion for free, satisfying that part
// of storage/api.Object.
type Metadata struct {
	// ID is assigned by the system, not the caller. Tagged unique so a
	// gate enqueue requesting per-id dedup (see gate.WithUniqueByID)
	// collapses on this field specifically, not the whole payload.
	ID string `json:"id" river:"unique"`

	// Name is a caller-supplied, human-readable label. Need not be
	// unique.
	Name string `json:"name"`

	Labels map[string]string `json:"labels"`

	// StateVersion isn't serialized here -- storage's own column is the
	// only source Get/List set it from.
	StateVersion int64 `json:"-"`
}

func (m *Metadata) GetID() string { return m.ID }

func (m *Metadata) GetStateVersion() int64 { return m.StateVersion }

func (m *Metadata) SetStateVersion(v int64) { m.StateVersion = v }

// Clone returns a deep copy, so mutating it never affects m -- Labels is
// copied rather than shared.
func (m Metadata) Clone() Metadata {
	out := m
	if m.Labels != nil {
		out.Labels = make(map[string]string, len(m.Labels))
		maps.Copy(out.Labels, m.Labels)
	}
	return out
}
