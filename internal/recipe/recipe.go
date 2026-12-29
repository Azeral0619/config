package recipe

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/azeral/envctl/internal/config"
	"github.com/azeral/envctl/internal/platform"
	"gopkg.in/yaml.v3"
)

// Method describes one way to install and update a software package.
type Method struct {
	ID          string   `yaml:"id"`
	Description string   `yaml:"description"`
	Kind        string   `yaml:"kind"` // pkg | github_release | archive | source | cargo | go_install | npm | pip | script | detect
	OS          []string `yaml:"os,omitempty"`
	Distro      []string `yaml:"distro,omitempty"`
	Arch        []string `yaml:"arch,omitempty"`
	Priority    int      `yaml:"priority,omitempty"`

	// Package manager fields (kind: pkg)
	PkgManager  string   `yaml:"pkg_manager,omitempty"`
	Package     string   `yaml:"package,omitempty"`
	PPA         string   `yaml:"ppa,omitempty"`
	ScoopBucket string   `yaml:"scoop_bucket,omitempty"`
	PreInstall  []string `yaml:"pre_install,omitempty"`

	// GitHub release fields (kind: github_release)
	Repo            string            `yaml:"repo,omitempty"`
	Asset           map[string]string `yaml:"asset,omitempty"`
	StripComponents int               `yaml:"strip_components,omitempty"`
	ExtractMode     string            `yaml:"extract_mode,omitempty"` // dir | binary
	BinaryName      string            `yaml:"binary_name,omitempty"`

	// Direct archive fields (kind: archive)
	VersionURL string            `yaml:"version_url,omitempty"`
	URL        map[string]string `yaml:"url,omitempty"`

	// Source build fields (kind: source)
	GitURL    string              `yaml:"git_url,omitempty"`
	Branch    string              `yaml:"branch,omitempty"`
	BuildDeps map[string][]string `yaml:"build_deps,omitempty"`
	BuildCmds []string            `yaml:"build_cmds,omitempty"`

	// Script fields (kind: script)
	InstallCmd   string `yaml:"install_cmd,omitempty"`
	UpdateCmd    string `yaml:"update_cmd,omitempty"`
	UninstallCmd string `yaml:"uninstall_cmd,omitempty"`

	// Detect fields (kind: detect)
	DetectPaths []string `yaml:"detect_paths,omitempty"`

	// Installation layout & shell environment registration
	InstallDir  string            `yaml:"install_dir,omitempty"`
	PromptDir   bool              `yaml:"prompt_dir,omitempty"`
	BinSubdirs  []string          `yaml:"bin_subdirs,omitempty"`
	LibSubdirs  []string          `yaml:"lib_subdirs,omitempty"`
	Env         map[string]string `yaml:"env,omitempty"`
	InitHooks   map[string]string `yaml:"init_hooks,omitempty"`
	PostInstall []string          `yaml:"post_install,omitempty"`
}

// Recipe is the full declarative definition for a piece of software.
type Recipe struct {
	Name        string   `yaml:"name"`
	Description string   `yaml:"description"`
	Category    string   `yaml:"category,omitempty"`
	Binary      string   `yaml:"binary,omitempty"`
	VersionCmd  string   `yaml:"version_cmd,omitempty"`
	Depends     []string `yaml:"depends,omitempty"`
	DetectPaths []string `yaml:"detect_paths,omitempty"`
	Configs     []string `yaml:"configs,omitempty"`
	Methods     []Method `yaml:"methods"`
}

// Registry holds all loaded recipes indexed by name.
type Registry struct {
	Recipes map[string]*Recipe
}

// LoadAll reads all *.yaml recipe files from <repoRoot>/recipes.
func LoadAll(repoRoot string) (*Registry, error) {
	dir := filepath.Join(repoRoot, "recipes")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read recipes dir %s: %w", dir, err)
	}

	reg := &Registry{Recipes: map[string]*Recipe{}}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := filepath.Ext(e.Name())
		if ext != ".yaml" && ext != ".yml" {
			continue
		}
		p := filepath.Join(dir, e.Name())
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("read recipe %s: %w", p, err)
		}
		var r Recipe
		if err := yaml.Unmarshal(data, &r); err != nil {
			return nil, fmt.Errorf("parse recipe %s: %w", p, err)
		}
		if r.Name == "" {
			r.Name = strings.TrimSuffix(e.Name(), ext)
		}
		reg.Recipes[r.Name] = &r
	}
	return reg, nil
}

// Get retrieves a recipe by name.
func (r *Registry) Get(name string) (*Recipe, error) {
	rec, ok := r.Recipes[name]
	if !ok {
		return nil, fmt.Errorf("unknown package recipe %q", name)
	}
	return rec, nil
}

// Names returns all recipe names sorted alphabetically.
func (r *Registry) Names() []string {
	out := make([]string, 0, len(r.Recipes))
	for k := range r.Recipes {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ResolveOrder topologically orders requested packages including their dependencies.
func (r *Registry) ResolveOrder(targets []string) ([]*Recipe, error) {
	visited := map[string]int{} // 0=unvisited, 1=visiting, 2=done
	var order []*Recipe

	var visit func(name string) error
	visit = func(name string) error {
		if visited[name] == 2 {
			return nil
		}
		if visited[name] == 1 {
			return fmt.Errorf("circular dependency involving %q", name)
		}
		rec, err := r.Get(name)
		if err != nil {
			return err
		}
		visited[name] = 1
		for _, dep := range rec.Depends {
			if err := visit(dep); err != nil {
				return err
			}
		}
		visited[name] = 2
		order = append(order, rec)
		return nil
	}

	for _, t := range targets {
		if err := visit(t); err != nil {
			return nil, err
		}
	}
	return order, nil
}

// MethodByID returns a method by ID from a recipe.
func (rec *Recipe) MethodByID(id string) (*Method, bool) {
	for i := range rec.Methods {
		if rec.Methods[i].ID == id {
			return &rec.Methods[i], true
		}
	}
	return nil, false
}

// CompatibleMethods returns methods supported on the current host, sorted by preference.
func (rec *Recipe) CompatibleMethods(p *platform.Info, cfg *config.Config, preferredID string) []Method {
	var compatible []Method
	for _, m := range rec.Methods {
		if !MethodMatchesPlatform(m, p) {
			continue
		}
		compatible = append(compatible, m)
	}

	kindRank := map[string]int{}
	for idx, k := range cfg.MethodPriority {
		kindRank[k] = idx
	}

	sort.SliceStable(compatible, func(i, j int) bool {
		a, b := compatible[i], compatible[j]
		if preferredID != "" {
			if a.ID == preferredID && b.ID != preferredID {
				return true
			}
			if b.ID == preferredID && a.ID != preferredID {
				return false
			}
		}
		if a.Priority != b.Priority {
			return a.Priority > b.Priority
		}
		ra, okA := kindRank[a.Kind]
		if !okA {
			ra = 999
		}
		rb, okB := kindRank[b.Kind]
		if !okB {
			rb = 999
		}
		return ra < rb
	})

	return compatible
}

// MethodMatchesPlatform checks whether a recipe method is compatible with the current host.
func MethodMatchesPlatform(m Method, p *platform.Info) bool {
	if len(m.OS) > 0 && !containsCI(m.OS, p.OS) {
		return false
	}
	if len(m.Arch) > 0 && !containsCI(m.Arch, p.Arch) {
		return false
	}
	if len(m.Distro) > 0 {
		matched := false
		for _, d := range m.Distro {
			if p.MatchesDistro(d) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}

	switch m.Kind {
	case "pkg":
		if m.PkgManager != "" && !p.HasPkgManager(m.PkgManager) {
			return false
		}
	case "cargo":
		if !p.HasPkgManager("cargo") {
			return false
		}
	case "go_install":
		if !p.HasPkgManager("go") {
			return false
		}
	case "npm":
		if !p.HasPkgManager("npm") {
			return false
		}
	case "pip":
		if !p.HasPkgManager("pip") {
			return false
		}
	case "github_release":
		if len(m.Asset) > 0 {
			key := p.OS + "/" + p.Arch
			if m.Asset[key] == "" && m.Asset[p.OS] == "" && m.Asset["default"] == "" {
				return false
			}
		}
	case "archive":
		if len(m.URL) > 0 {
			key := p.OS + "/" + p.Arch
			if m.URL[key] == "" && m.URL[p.OS] == "" && m.URL["default"] == "" {
				return false
			}
		}
	}
	return true
}

func containsCI(slice []string, target string) bool {
	for _, s := range slice {
		if strings.EqualFold(s, target) {
			return true
		}
	}
	return false
}
