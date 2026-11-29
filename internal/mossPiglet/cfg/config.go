package cfg

import (
	"fmt"
	"os"
	"time"

	"github.com/pelletier/go-toml/v2"
)

// defaultSyncInterval is used for any Sync field left unset.
const defaultSyncInterval = 30 * time.Second

// Duration unmarshals a TOML string like "30s" into a time.Duration,
// which doesn't implement UnmarshalText itself.
type Duration time.Duration

func (d *Duration) UnmarshalText(text []byte) error {
	parsed, err := time.ParseDuration(string(text))
	if err != nil {
		return fmt.Errorf("duration: %w", err)
	}
	*d = Duration(parsed)
	return nil
}

// get returns d, falling back to defaultSyncInterval if it was left
// unset (or set to zero).
func (d Duration) get() time.Duration {
	if d != 0 {
		return time.Duration(d)
	}
	return defaultSyncInterval
}

// SyncSettings is how often producer/local's handlers re-check each
// kind's own state, one interval per kind. Each is optional: Settings'
// GetXSyncInterval methods fall back to defaultSyncInterval when unset.
type SyncSettings struct {
	Node       Duration `toml:"node"`
	Sandbox    Duration `toml:"sandbox"`
	Checkpoint Duration `toml:"checkpoint"`
}

// Settings configures this node's keeper agent: everything about the node
// that's administratively assigned rather than observed. Anything
// observable about the host itself (capacity, conditions, addresses, ...)
// comes from producer/local.Collector instead, not from here.
type Settings struct {
	// ID identifies this node within the fleet. Optional: GetNodeID falls
	// back to the machine's hostname when unset.
	ID string `toml:"id"`

	// Labels are administrator-assigned, e.g. for scheduling constraints --
	// unlike node.NodeStatus.Addresses/Conditions, never derived from the
	// host.
	Labels map[string]string `toml:"labels"`

	Sync SyncSettings `toml:"sync"`
}

// GetNodeID returns ID, falling back to the machine's hostname if ID was
// left unset.
func (s *Settings) GetNodeID() string {
	if s.ID != "" {
		return s.ID
	}
	hostname, _ := os.Hostname()
	return hostname
}

func (s *Settings) GetNodeSyncInterval() time.Duration { return s.Sync.Node.get() }

func (s *Settings) GetSandboxSyncInterval() time.Duration { return s.Sync.Sandbox.get() }

func (s *Settings) GetCheckpointSyncInterval() time.Duration { return s.Sync.Checkpoint.get() }

// Load reads and parses the TOML config file at path.
func Load(path string) (*Settings, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: read %s: %w", path, err)
	}

	var settings Settings
	if err := toml.Unmarshal(data, &settings); err != nil {
		return nil, fmt.Errorf("config: parse %s: %w", path, err)
	}
	return &settings, nil
}
