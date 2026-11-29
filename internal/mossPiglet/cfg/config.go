package cfg

import (
	"fmt"
	"os"

	"github.com/pelletier/go-toml/v2"
)

// Settings configures this node's keeper agent: everything about the node
// that's administratively assigned rather than observed. Anything
// observable about the host itself (capacity, conditions, addresses, ...)
// comes from node.Producer instead, not from here.
type Settings struct {
	// ID identifies this node within the fleet. Optional: GetNodeID falls
	// back to the machine's hostname when unset.
	ID string `toml:"id"`

	// Labels are administrator-assigned, e.g. for scheduling constraints --
	// unlike node.NodeStatus.Addresses/Conditions, never derived from the
	// host.
	Labels map[string]string `toml:"labels"`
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
