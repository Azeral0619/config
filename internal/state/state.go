package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/azeral/envctl/internal/platform"
)

const CurrentSchemaVersion = 1

// InstalledPackage records how a specific package was installed locally so
// updates and environment integration match the local installation method.
type InstalledPackage struct {
	Name        string            `json:"name"`
	MethodID    string            `json:"method_id"`
	MethodKind  string            `json:"method_kind"`
	PkgManager  string            `json:"pkg_manager,omitempty"`
	PkgName     string            `json:"pkg_name,omitempty"`
	Version     string            `json:"version,omitempty"`
	InstallDir  string            `json:"install_dir,omitempty"`
	BinPaths    []string          `json:"bin_paths,omitempty"`
	LibPaths    []string          `json:"lib_paths,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	InitHooks   map[string]string `json:"init_hooks,omitempty"`
	InstalledAt time.Time         `json:"installed_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

// DeployedConfig tracks a dotfile deployed by envctl.
type DeployedConfig struct {
	Name       string    `json:"name"`
	Source     string    `json:"source"`
	Target     string    `json:"target"`
	Mode       string    `json:"mode"` // symlink | template | copy
	SHA256     string    `json:"sha256,omitempty"`
	DeployedAt time.Time `json:"deployed_at"`
}

// State is the per-machine state persisted on disk.
type State struct {
	Path     string                       `json:"-"`
	Version  int                          `json:"version"`
	Profile  string                       `json:"profile,omitempty"`
	Packages map[string]*InstalledPackage `json:"packages"`
	Configs  map[string]*DeployedConfig   `json:"configs"`
}

// DefaultStatePath resolves the state JSON file path for this host.
func DefaultStatePath(p *platform.Info) string {
	if custom := os.Getenv("ENVCTL_STATE_FILE"); custom != "" {
		return custom
	}
	return filepath.Join(p.StateDir, "envctl", "state.json")
}

// Load loads the state file or creates an empty initialized state if absent.
func Load(path string) (*State, error) {
	s := &State{
		Path:     path,
		Version:  CurrentSchemaVersion,
		Packages: map[string]*InstalledPackage{},
		Configs:  map[string]*DeployedConfig{},
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, fmt.Errorf("read state %s: %w", path, err)
	}
	if err := json.Unmarshal(data, s); err != nil {
		return nil, fmt.Errorf("parse state %s: %w", path, err)
	}
	s.Path = path
	if s.Packages == nil {
		s.Packages = map[string]*InstalledPackage{}
	}
	if s.Configs == nil {
		s.Configs = map[string]*DeployedConfig{}
	}
	if s.Version == 0 {
		s.Version = CurrentSchemaVersion
	}
	return s, nil
}

// Save atomically persists state to disk.
func (s *State) Save() error {
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o755); err != nil {
		return fmt.Errorf("create state dir: %w", err)
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal state: %w", err)
	}
	tmp := s.Path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("write temp state: %w", err)
	}
	if err := os.Rename(tmp, s.Path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("commit state: %w", err)
	}
	return nil
}

// SortedPackageNames returns package names in deterministic order.
func (s *State) SortedPackageNames() []string {
	names := make([]string, 0, len(s.Packages))
	for k := range s.Packages {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// SortedConfigNames returns deployed config names in deterministic order.
func (s *State) SortedConfigNames() []string {
	names := make([]string, 0, len(s.Configs))
	for k := range s.Configs {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}
