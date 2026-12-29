package config

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"gopkg.in/yaml.v3"
)

// MirrorConfig holds regional mirror settings (e.g. China mirrors).
type MirrorConfig struct {
	Enabled          bool   `yaml:"enabled"`
	GitHubProxy      string `yaml:"github_proxy"`
	PPAProxy         string `yaml:"ppa_proxy"`
	PyPI             string `yaml:"pypi"`
	PyPIHost         string `yaml:"pypi_host"`
	CargoRegistry    string `yaml:"cargo_registry"`
	NPMRegistry      string `yaml:"npm_registry"`
	GoProxy          string `yaml:"goproxy"`
	CondaMirror      string `yaml:"conda_mirror"`
	CondaNvidia      string `yaml:"conda_nvidia"`
	RustupDistServer string `yaml:"rustup_dist_server"`
	RustupUpdateRoot string `yaml:"rustup_update_root"`
	HFEndpoint       string `yaml:"hf_endpoint"`
	TorchPipMirror   string `yaml:"torch_pip_mirror"`
	TorchCondaMirror string `yaml:"torch_conda_mirror"`
}

// UserConfig stores personal identity and optional network settings.
type UserConfig struct {
	Name     string `yaml:"name"`
	Email    string `yaml:"email"`
	GitProxy string `yaml:"git_proxy"`
}

// Config is the merged repository + machine-local configuration.
type Config struct {
	RepoRoot       string            `yaml:"-"`
	LocalFile      string            `yaml:"-"`
	DefaultProfile string            `yaml:"default_profile"`
	InstallDir     string            `yaml:"install_dir"`
	BinDir         string            `yaml:"bin_dir"`
	MethodPriority []string          `yaml:"method_priority"`
	Shells         []string          `yaml:"shells"`
	Mirrors        MirrorConfig      `yaml:"mirrors"`
	User           UserConfig        `yaml:"user"`
	PackageMethods map[string]string `yaml:"package_methods"`
	Vars           map[string]string `yaml:"vars"`
}

// Profile defines a curated set of packages, configs, and overrides.
type Profile struct {
	Name           string            `yaml:"name"`
	Description    string            `yaml:"description"`
	Extends        []string          `yaml:"extends"`
	Packages       []string          `yaml:"packages"`
	Configs        []string          `yaml:"configs"`
	MirrorsEnabled *bool             `yaml:"mirrors_enabled,omitempty"`
	PackageMethods map[string]string `yaml:"package_methods"`
}

// DefaultConfig returns sensible cross-platform defaults.
func DefaultConfig(repoRoot string) *Config {
	home, _ := os.UserHomeDir()
	installDir := filepath.Join(home, ".local", "opt")
	binDir := filepath.Join(home, ".local", "bin")
	if runtime.GOOS == "windows" {
		localAppData := os.Getenv("LOCALAPPDATA")
		if localAppData == "" {
			localAppData = filepath.Join(home, "AppData", "Local")
		}
		installDir = filepath.Join(localAppData, "envctl", "opt")
		binDir = filepath.Join(localAppData, "envctl", "bin")
	}

	return &Config{
		RepoRoot:       repoRoot,
		LocalFile:      DefaultLocalConfigPath(),
		DefaultProfile: "base",
		InstallDir:     installDir,
		BinDir:         binDir,
		MethodPriority: []string{
			"pkg",
			"github_release",
			"archive",
			"cargo",
			"go_install",
			"npm",
			"pip",
			"script",
			"source",
			"detect",
		},
		Shells: []string{"auto"},
		Mirrors: MirrorConfig{
			Enabled:          false,
			GitHubProxy:      "",
			PPAProxy:         "launchpad.proxy.ustclug.org",
			PyPI:             "https://pypi.tuna.tsinghua.edu.cn/simple",
			PyPIHost:         "pypi.tuna.tsinghua.edu.cn",
			CargoRegistry:    "sparse+https://mirrors.ustc.edu.cn/crates.io-index/",
			NPMRegistry:      "https://registry.npmmirror.com/",
			GoProxy:          "https://goproxy.cn,direct",
			CondaMirror:      "https://mirrors.tuna.tsinghua.edu.cn/anaconda",
			CondaNvidia:      "https://mirrors.sustech.edu.cn/anaconda-extra/cloud",
			RustupDistServer: "https://mirrors.ustc.edu.cn/rust-static",
			RustupUpdateRoot: "https://mirrors.ustc.edu.cn/rust-static/rustup",
			HFEndpoint:       "https://hf-mirror.com",
			TorchPipMirror:   "https://mirrors.aliyun.com/pytorch-wheels",
			TorchCondaMirror: "https://mirrors.tuna.tsinghua.edu.cn/anaconda/cloud/pytorch/linux-64/",
		},
		PackageMethods: map[string]string{},
		Vars:           map[string]string{},
	}
}

// DefaultLocalConfigPath returns the per-machine override config file path.
func DefaultLocalConfigPath() string {
	if custom := os.Getenv("ENVCTL_LOCAL_CONFIG"); custom != "" {
		return custom
	}
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "windows" {
		appData := os.Getenv("APPDATA")
		if appData == "" {
			appData = filepath.Join(home, "AppData", "Roaming")
		}
		return filepath.Join(appData, "envctl", "local.yaml")
	}
	xdg := os.Getenv("XDG_CONFIG_HOME")
	if xdg == "" {
		xdg = filepath.Join(home, ".config")
	}
	return filepath.Join(xdg, "envctl", "local.yaml")
}

// FindRepoRoot locates the repository root containing envctl.yaml.
func FindRepoRoot(explicit string) (string, error) {
	if explicit != "" {
		abs, err := filepath.Abs(explicit)
		if err != nil {
			return "", err
		}
		return abs, nil
	}
	if envRoot := os.Getenv("ENVCTL_REPO"); envRoot != "" {
		abs, err := filepath.Abs(envRoot)
		if err == nil {
			return abs, nil
		}
	}

	// Walk upwards from CWD.
	if cwd, err := os.Getwd(); err == nil {
		dir := cwd
		for {
			if _, err := os.Stat(filepath.Join(dir, "envctl.yaml")); err == nil {
				return dir, nil
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}

	// Fallback: check binary directory and its parent (e.g. <repo>/bin/envctl).
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		for _, candidate := range []string{exeDir, filepath.Dir(exeDir)} {
			if _, err := os.Stat(filepath.Join(candidate, "envctl.yaml")); err == nil {
				return candidate, nil
			}
		}
	}

	return "", fmt.Errorf("could not locate envctl.yaml; run inside the config repo or pass --repo / ENVCTL_REPO")
}

// Load reads <repoRoot>/envctl.yaml and merges machine-local overrides if present.
func Load(repoRoot string) (*Config, error) {
	cfg := DefaultConfig(repoRoot)

	mainPath := filepath.Join(repoRoot, "envctl.yaml")
	if data, err := os.ReadFile(mainPath); err == nil {
		if err := yaml.Unmarshal(data, cfg); err != nil {
			return nil, fmt.Errorf("parse %s: %w", mainPath, err)
		}
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("read %s: %w", mainPath, err)
	}

	// Merge optional machine-local overrides (~/.config/envctl/local.yaml).
	if data, err := os.ReadFile(cfg.LocalFile); err == nil {
		if err := yaml.Unmarshal(data, cfg); err != nil {
			return nil, fmt.Errorf("parse local config %s: %w", cfg.LocalFile, err)
		}
	}

	if cfg.PackageMethods == nil {
		cfg.PackageMethods = map[string]string{}
	}
	if cfg.Vars == nil {
		cfg.Vars = map[string]string{}
	}
	cfg.InstallDir = ExpandPath(cfg.InstallDir)
	cfg.BinDir = ExpandPath(cfg.BinDir)
	return cfg, nil
}

// LoadProfile loads a profile by name and recursively resolves `extends`.
func (c *Config) LoadProfile(name string) (*Profile, error) {
	visited := map[string]bool{}
	return c.loadProfileRecursive(name, visited)
}

func (c *Config) loadProfileRecursive(name string, visited map[string]bool) (*Profile, error) {
	if visited[name] {
		return nil, fmt.Errorf("cyclic profile inheritance detected at %q", name)
	}
	visited[name] = true

	pPath := filepath.Join(c.RepoRoot, "profiles", name+".yaml")
	data, err := os.ReadFile(pPath)
	if err != nil {
		return nil, fmt.Errorf("load profile %q (%s): %w", name, pPath, err)
	}
	var raw Profile
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse profile %s: %w", pPath, err)
	}
	if raw.Name == "" {
		raw.Name = name
	}

	merged := &Profile{
		Name:           raw.Name,
		Description:    raw.Description,
		PackageMethods: map[string]string{},
	}

	pkgSeen := map[string]bool{}
	cfgSeen := map[string]bool{}

	for _, parentName := range raw.Extends {
		parent, err := c.loadProfileRecursive(parentName, visited)
		if err != nil {
			return nil, err
		}
		for _, p := range parent.Packages {
			if !pkgSeen[p] {
				pkgSeen[p] = true
				merged.Packages = append(merged.Packages, p)
			}
		}
		for _, cf := range parent.Configs {
			if !cfgSeen[cf] {
				cfgSeen[cf] = true
				merged.Configs = append(merged.Configs, cf)
			}
		}
		if parent.MirrorsEnabled != nil {
			merged.MirrorsEnabled = parent.MirrorsEnabled
		}
		for k, v := range parent.PackageMethods {
			merged.PackageMethods[k] = v
		}
	}

	for _, p := range raw.Packages {
		if !pkgSeen[p] {
			pkgSeen[p] = true
			merged.Packages = append(merged.Packages, p)
		}
	}
	for _, cf := range raw.Configs {
		if !cfgSeen[cf] {
			cfgSeen[cf] = true
			merged.Configs = append(merged.Configs, cf)
		}
	}
	if raw.MirrorsEnabled != nil {
		merged.MirrorsEnabled = raw.MirrorsEnabled
	}
	for k, v := range raw.PackageMethods {
		merged.PackageMethods[k] = v
	}

	return merged, nil
}

// ListProfiles returns all available profile names in <repo>/profiles.
func (c *Config) ListProfiles() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(c.RepoRoot, "profiles"))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := filepath.Ext(e.Name())
		if ext == ".yaml" || ext == ".yml" {
			out = append(out, e.Name()[:len(e.Name())-len(ext)])
		}
	}
	return out, nil
}

// ExpandPath expands leading ~ and environment variables ($VAR, ${VAR}, and Windows %VAR%).
func ExpandPath(p string) string {
	if p == "" {
		return ""
	}
	p = expandPercentEnv(p)
	p = os.ExpandEnv(p)
	if p == "~" || (len(p) >= 2 && p[0] == '~' && (p[1] == '/' || p[1] == '\\')) {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, p[1:])
		}
	}
	return filepath.Clean(p)
}

// expandPercentEnv expands Windows-style %VAR% environment variable references.
func expandPercentEnv(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '%' {
			end := strings.IndexByte(s[i+1:], '%')
			if end > 0 {
				key := s[i+1 : i+1+end]
				if val, ok := os.LookupEnv(key); ok {
					b.WriteString(val)
					i += end + 2
					continue
				}
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}
