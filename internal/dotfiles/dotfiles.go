package dotfiles

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"text/template"
	"time"

	"github.com/azeral/envctl/internal/config"
	"github.com/azeral/envctl/internal/platform"
	"github.com/azeral/envctl/internal/state"
	"github.com/azeral/envctl/internal/ui"
	"gopkg.in/yaml.v3"
)

// Entry describes one managed dotfile or directory in configs/manifest.yaml.
type Entry struct {
	Name        string            `yaml:"name"`
	Description string            `yaml:"description,omitempty"`
	Source      string            `yaml:"source"`
	Mode        string            `yaml:"mode,omitempty"` // symlink (default) | template | copy
	OS          []string          `yaml:"os,omitempty"`
	Target      map[string]string `yaml:"target"`
	FileMode    os.FileMode       `yaml:"file_mode,omitempty"`
}

// Manifest is the root structure of configs/manifest.yaml.
type Manifest struct {
	Entries []Entry `yaml:"entries"`
}

// StatusItem reports the live sync status of a manifest entry.
type StatusItem struct {
	Name   string
	Mode   string
	Source string
	Target string
	State  string // OK | MISSING | DRIFTED | UNMANAGED | SKIPPED
	Detail string
}

// Manager handles hybrid dotfile deployment, templating, status, and capture.
type Manager struct {
	Platform *platform.Info
	Config   *config.Config
	State    *state.State
	Manifest *Manifest
}

// LoadManifest reads <repoRoot>/configs/manifest.yaml.
func LoadManifest(repoRoot string) (*Manifest, error) {
	p := filepath.Join(repoRoot, "configs", "manifest.yaml")
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("read manifest %s: %w", p, err)
	}
	var m Manifest
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse manifest %s: %w", p, err)
	}
	return &m, nil
}

// NewManager creates a dotfiles manager.
func NewManager(p *platform.Info, cfg *config.Config, st *state.State) (*Manager, error) {
	m, err := LoadManifest(cfg.RepoRoot)
	if err != nil {
		return nil, err
	}
	return &Manager{
		Platform: p,
		Config:   cfg,
		State:    st,
		Manifest: m,
	}, nil
}

// ResolveTarget resolves the OS-specific destination path for an entry.
func (m *Manager) ResolveTarget(e Entry) string {
	raw := e.Target[m.Platform.OS]
	if raw == "" {
		raw = e.Target["default"]
	}
	if raw == "" {
		return ""
	}
	return config.ExpandPath(raw)
}

// MatchesOS checks if an entry applies to the current operating system.
func (m *Manager) MatchesOS(e Entry) bool {
	if len(e.OS) > 0 {
		ok := false
		for _, o := range e.OS {
			if strings.EqualFold(o, m.Platform.OS) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return m.ResolveTarget(e) != ""
}

// Apply deploys the requested config names (or all OS-matching entries when names is empty).
func (m *Manager) Apply(names []string, dryRun bool) error {
	selected := m.selectEntries(names)
	if len(selected) == 0 {
		ui.Warn("No matching config entries to apply.")
		return nil
	}

	backupRoot := filepath.Join(m.Platform.StateDir, "envctl", "backups", time.Now().Format("20060102-150405"))
	for _, e := range selected {
		if err := m.applyOne(e, backupRoot, dryRun); err != nil {
			ui.Error("Config %s failed: %v", e.Name, err)
			return err
		}
	}

	if !dryRun {
		if err := m.State.Save(); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) applyOne(e Entry, backupRoot string, dryRun bool) error {
	srcAbs := filepath.Join(m.Config.RepoRoot, filepath.FromSlash(e.Source))
	target := m.ResolveTarget(e)
	mode := e.Mode
	if mode == "" {
		if strings.HasSuffix(e.Source, ".tmpl") {
			mode = "template"
		} else {
			mode = "symlink"
		}
	}

	if _, err := os.Stat(srcAbs); err != nil {
		return fmt.Errorf("source %s missing: %w", srcAbs, err)
	}

	switch mode {
	case "symlink":
		// Check if already properly symlinked.
		if linkDest, err := os.Readlink(target); err == nil {
			if filepath.Clean(linkDest) == filepath.Clean(srcAbs) {
				ui.Info("Config %s already linked -> %s", e.Name, target)
				if !dryRun {
					m.recordState(e, target, "symlink", "")
				}
				return nil
			}
		}

		if dryRun {
			ui.DryRunLog("symlink %s -> %s", target, srcAbs)
			return nil
		}

		if err := m.backupIfExists(target, backupRoot, e.Name); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.Symlink(srcAbs, target); err != nil {
			if runtime.GOOS == "windows" {
				ui.Warn("Symlink failed on Windows for %s (%v); falling back to copy mode", e.Name, err)
				return m.applyCopy(e, srcAbs, target, backupRoot, false)
			}
			return fmt.Errorf("symlink %s -> %s: %w", target, srcAbs, err)
		}
		m.recordState(e, target, "symlink", "")
		ui.Success("Linked %s -> %s", e.Name, target)
		return nil

	case "template":
		rendered, err := m.renderTemplateFile(srcAbs)
		if err != nil {
			return err
		}
		newHash := hashBytes(rendered)

		if curData, err := os.ReadFile(target); err == nil && hashBytes(curData) == newHash {
			ui.Info("Config %s (template) already up to date -> %s", e.Name, target)
			if !dryRun {
				m.recordState(e, target, "template", newHash)
			}
			return nil
		}

		if dryRun {
			ui.DryRunLog("render template %s -> %s (%d bytes)", e.Source, target, len(rendered))
			return nil
		}

		if err := m.backupIfExists(target, backupRoot, e.Name); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		perm := e.FileMode
		if perm == 0 {
			perm = 0o644
		}
		if err := os.WriteFile(target, rendered, perm); err != nil {
			return err
		}
		m.recordState(e, target, "template", newHash)
		ui.Success("Rendered %s -> %s", e.Name, target)
		return nil

	case "copy":
		return m.applyCopy(e, srcAbs, target, backupRoot, dryRun)

	default:
		return fmt.Errorf("unknown config mode %q for %s", mode, e.Name)
	}
}

func (m *Manager) applyCopy(e Entry, srcAbs, target, backupRoot string, dryRun bool) error {
	if dryRun {
		ui.DryRunLog("copy %s -> %s", srcAbs, target)
		return nil
	}
	if err := m.backupIfExists(target, backupRoot, e.Name); err != nil {
		return err
	}
	if err := copyRecursive(srcAbs, target); err != nil {
		return err
	}
	hash, _ := hashPath(target)
	m.recordState(e, target, "copy", hash)
	ui.Success("Copied %s -> %s", e.Name, target)
	return nil
}

// Status checks live synchronization status of all OS-applicable configs.
func (m *Manager) Status(names []string) []StatusItem {
	selected := m.selectEntries(names)
	var items []StatusItem

	for _, e := range selected {
		srcAbs := filepath.Join(m.Config.RepoRoot, filepath.FromSlash(e.Source))
		target := m.ResolveTarget(e)
		mode := e.Mode
		if mode == "" {
			if strings.HasSuffix(e.Source, ".tmpl") {
				mode = "template"
			} else {
				mode = "symlink"
			}
		}

		item := StatusItem{
			Name:   e.Name,
			Mode:   mode,
			Source: e.Source,
			Target: target,
		}

		if _, err := os.Lstat(target); os.IsNotExist(err) {
			item.State = "MISSING"
			item.Detail = "target does not exist"
			items = append(items, item)
			continue
		}

		switch mode {
		case "symlink":
			if dest, err := os.Readlink(target); err == nil {
				if filepath.Clean(dest) == filepath.Clean(srcAbs) {
					item.State = "OK"
					item.Detail = "symlinked"
				} else {
					item.State = "DRIFTED"
					item.Detail = fmt.Sprintf("points to %s", dest)
				}
			} else if deployed, ok := m.State.Configs[e.Name]; ok && deployed.Mode == "copy" {
				item.Mode = "copy"
				srcHash, _ := hashPath(srcAbs)
				dstHash, _ := hashPath(target)
				if srcHash != "" && srcHash == dstHash {
					item.State = "OK"
					item.Detail = "copied (symlink fallback)"
				} else {
					item.State = "DRIFTED"
					item.Detail = "local copy differs from repo"
				}
			} else {
				item.State = "UNMANAGED"
				item.Detail = "regular file/dir (not symlink)"
			}
		case "template":
			rendered, err := m.renderTemplateFile(srcAbs)
			if err != nil {
				item.State = "ERROR"
				item.Detail = err.Error()
			} else if curData, err := os.ReadFile(target); err != nil {
				item.State = "ERROR"
				item.Detail = err.Error()
			} else if hashBytes(curData) == hashBytes(rendered) {
				item.State = "OK"
				item.Detail = "matches rendered template"
			} else {
				item.State = "DRIFTED"
				item.Detail = "local file differs from rendered template"
			}
		case "copy":
			srcHash, _ := hashPath(srcAbs)
			dstHash, _ := hashPath(target)
			if srcHash != "" && srcHash == dstHash {
				item.State = "OK"
				item.Detail = "matches repo"
			} else {
				item.State = "DRIFTED"
				item.Detail = "local copy differs from repo"
			}
		}
		items = append(items, item)
	}
	return items
}

// Capture pulls local changes back into the repository for managed configs.
func (m *Manager) Capture(names []string, dryRun bool) error {
	selected := m.selectEntries(names)
	if len(selected) == 0 {
		ui.Warn("No matching configs to capture.")
		return nil
	}

	for _, e := range selected {
		srcAbs := filepath.Join(m.Config.RepoRoot, filepath.FromSlash(e.Source))
		target := m.ResolveTarget(e)
		mode := e.Mode
		if mode == "" {
			if strings.HasSuffix(e.Source, ".tmpl") {
				mode = "template"
			} else {
				mode = "symlink"
			}
		}

		st, err := os.Lstat(target)
		if err != nil {
			ui.Warn("Skipping %s: local target %s not found", e.Name, target)
			continue
		}

		// If symlinked directly to repo, edits are already in repo!
		if st.Mode()&os.ModeSymlink != 0 {
			if dest, err := os.Readlink(target); err == nil && filepath.Clean(dest) == filepath.Clean(srcAbs) {
				ui.Info("Config %s is symlinked; changes are already live in %s", e.Name, e.Source)
				continue
			}
		}

		if mode == "template" {
			ui.Warn("Config %s uses template (%s); edit the template directly or update local.yaml to preserve cross-platform variables", e.Name, e.Source)
			continue
		}

		if dryRun {
			ui.DryRunLog("capture %s -> %s", target, srcAbs)
			continue
		}
		if err := copyRecursive(target, srcAbs); err != nil {
			return fmt.Errorf("capture %s: %w", e.Name, err)
		}
		ui.Success("Captured %s (%s -> %s)", e.Name, target, e.Source)
	}
	return nil
}

// ImportNew imports an untracked local file/directory into the repo and appends it to manifest.yaml.
func (m *Manager) ImportNew(localPath, name, mode string, dryRun bool) error {
	absLocal := config.ExpandPath(localPath)
	if _, err := os.Stat(absLocal); err != nil {
		return fmt.Errorf("local path %s not accessible: %w", absLocal, err)
	}
	if mode == "" {
		mode = "symlink"
	}
	if name == "" {
		name = strings.TrimPrefix(filepath.Base(absLocal), ".")
	}
	for _, existing := range m.Manifest.Entries {
		if existing.Name == name {
			return fmt.Errorf("config entry %q already exists in manifest.yaml", name)
		}
	}

	relSource := filepath.ToSlash(filepath.Join("configs", name, filepath.Base(absLocal)))
	dstRepo := filepath.Join(m.Config.RepoRoot, filepath.FromSlash(relSource))

	targetDisplay := absLocal
	if strings.HasPrefix(absLocal, m.Platform.HomeDir) {
		relHome, err := filepath.Rel(m.Platform.HomeDir, absLocal)
		if err == nil {
			targetDisplay = "~/" + filepath.ToSlash(relHome)
		}
	}

	entry := Entry{
		Name:   name,
		Source: relSource,
		Mode:   mode,
		Target: map[string]string{
			"default": targetDisplay,
		},
	}

	if dryRun {
		ui.DryRunLog("import %s -> %s and add %q to configs/manifest.yaml", absLocal, relSource, name)
		return nil
	}

	if err := copyRecursive(absLocal, dstRepo); err != nil {
		return err
	}

	m.Manifest.Entries = append(m.Manifest.Entries, entry)
	manifestPath := filepath.Join(m.Config.RepoRoot, "configs", "manifest.yaml")
	data, err := yaml.Marshal(m.Manifest)
	if err != nil {
		return err
	}
	if err := os.WriteFile(manifestPath, data, 0o644); err != nil {
		return err
	}
	ui.Success("Imported %s into %s and registered in configs/manifest.yaml", absLocal, relSource)
	return nil
}

func (m *Manager) selectEntries(names []string) []Entry {
	filter := map[string]bool{}
	for _, n := range names {
		filter[n] = true
	}
	var out []Entry
	for _, e := range m.Manifest.Entries {
		if len(filter) > 0 && !filter[e.Name] {
			continue
		}
		if !m.MatchesOS(e) {
			continue
		}
		out = append(out, e)
	}
	return out
}

func (m *Manager) renderTemplateFile(srcAbs string) ([]byte, error) {
	raw, err := os.ReadFile(srcAbs)
	if err != nil {
		return nil, err
	}
	tmpl, err := template.New(filepath.Base(srcAbs)).Parse(string(raw))
	if err != nil {
		return nil, fmt.Errorf("parse template %s: %w", srcAbs, err)
	}
	ctx := map[string]any{
		"OS":        m.Platform.OS,
		"Arch":      m.Platform.Arch,
		"Distro":    m.Platform.Distro,
		"Home":      m.Platform.HomeDir,
		"ConfigDir": m.Platform.ConfigDir,
		"BinDir":    m.Config.BinDir,
		"Mirrors":   m.Config.Mirrors,
		"User":      m.Config.User,
		"Vars":      m.Config.Vars,
		"Packages":  m.State.Packages,
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, ctx); err != nil {
		return nil, fmt.Errorf("render template %s: %w", srcAbs, err)
	}
	return buf.Bytes(), nil
}

func (m *Manager) backupIfExists(target, backupRoot, name string) error {
	st, err := os.Lstat(target)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	// If it's a dangling or old symlink managed previously, simply remove it.
	if st.Mode()&os.ModeSymlink != 0 {
		return os.Remove(target)
	}

	backupPath := filepath.Join(backupRoot, name+"_"+filepath.Base(target))
	if err := os.MkdirAll(filepath.Dir(backupPath), 0o755); err != nil {
		return err
	}
	if err := os.Rename(target, backupPath); err != nil {
		// Cross-device fallback
		if copyErr := copyRecursive(target, backupPath); copyErr != nil {
			return copyErr
		}
		if rmErr := os.RemoveAll(target); rmErr != nil {
			return rmErr
		}
	}
	ui.Info("Backed up existing %s -> %s", target, backupPath)
	return nil
}

func (m *Manager) recordState(e Entry, target, mode, hash string) {
	m.State.Configs[e.Name] = &state.DeployedConfig{
		Name:       e.Name,
		Source:     e.Source,
		Target:     target,
		Mode:       mode,
		SHA256:     hash,
		DeployedAt: time.Now().UTC(),
	}
}

func hashBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func hashPath(p string) (string, error) {
	st, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	if !st.IsDir() {
		data, err := os.ReadFile(p)
		if err != nil {
			return "", err
		}
		return hashBytes(data), nil
	}
	h := sha256.New()
	err = filepath.WalkDir(p, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, _ := filepath.Rel(p, path)
		h.Write([]byte(filepath.ToSlash(rel)))
		if d.IsDir() {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(h, f)
		_ = f.Close()
		return copyErr
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func copyRecursive(src, dst string) error {
	st, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		return copySingleFile(src, dst, st.Mode()&0o777)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	return filepath.WalkDir(src, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(target, info.Mode()&0o777|0o755)
		}
		return copySingleFile(path, target, info.Mode()&0o777)
	})
}

func copySingleFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if mode == 0 {
		mode = 0o644
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}
