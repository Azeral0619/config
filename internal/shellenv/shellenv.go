package shellenv

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/azeral/envctl/internal/config"
	"github.com/azeral/envctl/internal/platform"
	"github.com/azeral/envctl/internal/state"
	"github.com/azeral/envctl/internal/ui"
)

const (
	blockStart = "# >>> envctl initialize >>>"
	blockEnd   = "# <<< envctl initialize <<<"
)

// Entry represents the aggregated shell environment for one package or section.
type Entry struct {
	Name      string
	Env       map[string]string
	BinPaths  []string
	LibPaths  []string
	InitHooks map[string]string
}

// Manager generates and wires up shell environment files across Fish/Bash/Zsh/PowerShell.
type Manager struct {
	Platform *platform.Info
	Config   *config.Config
	State    *state.State
}

// NewManager creates a shellenv manager.
func NewManager(p *platform.Info, cfg *config.Config, st *state.State) *Manager {
	return &Manager{Platform: p, Config: cfg, State: st}
}

// CollectEntries builds the ordered list of environment sections from local state and config.
func (m *Manager) CollectEntries() []Entry {
	var entries []Entry

	// Always ensure envctl's own BinDir is on PATH if non-standard.
	if m.Config.BinDir != "" && !m.Platform.IsStandardPathDir(m.Config.BinDir) {
		entries = append(entries, Entry{
			Name:     "envctl",
			BinPaths: []string{m.Config.BinDir},
		})
	}

	// Global mirror environment variables when mirrors are enabled.
	if m.Config.Mirrors.Enabled {
		mirrorEnv := map[string]string{}
		if m.Config.Mirrors.HFEndpoint != "" {
			mirrorEnv["HF_ENDPOINT"] = m.Config.Mirrors.HFEndpoint
		}
		if m.Config.Mirrors.PyPI != "" {
			mirrorEnv["MIRROR_PIP"] = m.Config.Mirrors.PyPI
		}
		if m.Config.Mirrors.TorchPipMirror != "" {
			mirrorEnv["MIRROR_TORCH_PIP"] = m.Config.Mirrors.TorchPipMirror
		}
		if m.Config.Mirrors.TorchCondaMirror != "" {
			mirrorEnv["MIRROR_TORCH_CONDA"] = m.Config.Mirrors.TorchCondaMirror
		}
		if m.Config.Mirrors.RustupDistServer != "" {
			mirrorEnv["RUSTUP_DIST_SERVER"] = m.Config.Mirrors.RustupDistServer
		}
		if m.Config.Mirrors.RustupUpdateRoot != "" {
			mirrorEnv["RUSTUP_UPDATE_ROOT"] = m.Config.Mirrors.RustupUpdateRoot
		}
		if m.Config.Mirrors.GoProxy != "" {
			mirrorEnv["GOPROXY"] = m.Config.Mirrors.GoProxy
		}
		if len(mirrorEnv) > 0 {
			entries = append(entries, Entry{
				Name: "mirrors",
				Env:  mirrorEnv,
			})
		}
	}

	for _, name := range m.State.SortedPackageNames() {
		pkg := m.State.Packages[name]
		var nonStdBins []string
		for _, bp := range pkg.BinPaths {
			if bp != "" && !m.Platform.IsStandardPathDir(bp) {
				nonStdBins = append(nonStdBins, bp)
			}
		}
		if len(nonStdBins) == 0 && len(pkg.LibPaths) == 0 && len(pkg.Env) == 0 && len(pkg.InitHooks) == 0 {
			continue
		}
		entries = append(entries, Entry{
			Name:      pkg.Name,
			Env:       pkg.Env,
			BinPaths:  nonStdBins,
			LibPaths:  pkg.LibPaths,
			InitHooks: pkg.InitHooks,
		})
	}
	return entries
}

// TargetShells resolves which shells should be managed.
func (m *Manager) TargetShells() []string {
	if len(m.Config.Shells) == 0 || (len(m.Config.Shells) == 1 && m.Config.Shells[0] == "auto") {
		if len(m.Platform.Shells) > 0 {
			return m.Platform.Shells
		}
		if m.Platform.OS == "windows" {
			return []string{"powershell"}
		}
		return []string{"bash"}
	}
	return m.Config.Shells
}

// Sync regenerates managed shell environment files and ensures rc files source them.
func (m *Manager) Sync(dryRun bool) error {
	entries := m.CollectEntries()
	shells := m.TargetShells()

	posixWritten := false
	for _, sh := range shells {
		switch sh {
		case "fish":
			if err := m.syncFish(entries, dryRun); err != nil {
				return err
			}
		case "bash":
			if !posixWritten {
				if err := m.writePosixEnv(entries, dryRun); err != nil {
					return err
				}
				posixWritten = true
			}
			rcPath := filepath.Join(m.Platform.HomeDir, ".bashrc")
			if m.Platform.OS == "darwin" {
				if _, err := os.Stat(rcPath); os.IsNotExist(err) {
					rcPath = filepath.Join(m.Platform.HomeDir, ".bash_profile")
				}
			}
			if err := m.ensurePosixHook(rcPath, dryRun); err != nil {
				return err
			}
		case "zsh":
			if !posixWritten {
				if err := m.writePosixEnv(entries, dryRun); err != nil {
					return err
				}
				posixWritten = true
			}
			rcPath := filepath.Join(m.Platform.HomeDir, ".zshrc")
			if err := m.ensurePosixHook(rcPath, dryRun); err != nil {
				return err
			}
		case "powershell", "pwsh":
			if err := m.syncPowerShell(entries, dryRun); err != nil {
				return err
			}
		}
	}

	if m.Platform.OS == "windows" {
		if err := m.syncWindowsRegistryEnv(entries, dryRun); err != nil {
			ui.Warn("Windows User PATH sync skipped: %v", err)
		}
	}

	return nil
}

// RenderFish produces the managed Fish conf.d snippet.
func (m *Manager) RenderFish(entries []Entry) string {
	var b strings.Builder
	b.WriteString("# Managed by envctl — do not edit manually; run `envctl env sync` to regenerate.\n\n")
	libVar := m.Platform.LibraryPathVar()

	for _, e := range entries {
		b.WriteString(fmt.Sprintf("# --- %s ---\n", e.Name))
		for _, k := range sortedKeys(e.Env) {
			b.WriteString(fmt.Sprintf("set -gx %s %s\n", k, fishQuote(e.Env[k])))
		}
		for _, p := range e.BinPaths {
			q := fishQuote(p)
			b.WriteString(fmt.Sprintf("if test -d %s\n    if type -q fish_add_path\n        fish_add_path --prepend %s\n    else if not contains %s $PATH\n        set -gx PATH %s $PATH\n    end\nend\n", q, q, q, q))
		}
		if libVar != "PATH" {
			for _, lp := range e.LibPaths {
				q := fishQuote(lp)
				b.WriteString(fmt.Sprintf("if test -d %s; and not contains %s $%s\n    set -gx %s %s $%s\nend\n", q, q, libVar, libVar, q, libVar))
			}
		}
		if hook := e.InitHooks["fish"]; hook != "" {
			b.WriteString(strings.TrimSpace(hook) + "\n")
		}
		b.WriteString("\n")
	}
	return b.String()
}

// RenderPosix produces a POSIX sh/bash/zsh compatible environment script.
func (m *Manager) RenderPosix(entries []Entry) string {
	var b strings.Builder
	b.WriteString("# Managed by envctl — do not edit manually; run `envctl env sync` to regenerate.\n\n")
	b.WriteString("_envctl_prepend_path() {\n")
	b.WriteString("    [ -d \"$1\" ] || return 0\n")
	b.WriteString("    case \":$PATH:\" in\n")
	b.WriteString("        *\":$1:\"*) ;;\n")
	b.WriteString("        *) export PATH=\"$1:$PATH\" ;;\n")
	b.WriteString("    esac\n")
	b.WriteString("}\n\n")

	libVar := m.Platform.LibraryPathVar()
	if libVar != "PATH" {
		b.WriteString(fmt.Sprintf("_envctl_prepend_lib() {\n    [ -d \"$1\" ] || return 0\n    case \":${%s:-}:\" in\n        *\":$1:\"*) ;;\n        *) export %s=\"$1${%s:+:$%s}\" ;;\n    esac\n}\n\n", libVar, libVar, libVar, libVar))
	}

	for _, e := range entries {
		b.WriteString(fmt.Sprintf("# --- %s ---\n", e.Name))
		for _, k := range sortedKeys(e.Env) {
			b.WriteString(fmt.Sprintf("export %s=%s\n", k, posixQuote(e.Env[k])))
		}
		for _, p := range e.BinPaths {
			b.WriteString(fmt.Sprintf("_envctl_prepend_path %s\n", posixQuote(p)))
		}
		if libVar != "PATH" {
			for _, lp := range e.LibPaths {
				b.WriteString(fmt.Sprintf("_envctl_prepend_lib %s\n", posixQuote(lp)))
			}
		}
		if hook := e.InitHooks["bash"]; hook != "" {
			b.WriteString(strings.TrimSpace(hook) + "\n")
		} else if hook := e.InitHooks["posix"]; hook != "" {
			b.WriteString(strings.TrimSpace(hook) + "\n")
		}
		b.WriteString("\n")
	}
	return b.String()
}

// RenderPowerShell produces a PowerShell environment script.
func (m *Manager) RenderPowerShell(entries []Entry) string {
	var b strings.Builder
	b.WriteString("# Managed by envctl — do not edit manually; run `envctl env sync` to regenerate.\n\n")
	b.WriteString("function _EnvctlPrependPath([string]$Dir) {\n")
	b.WriteString("    if (-not (Test-Path -LiteralPath $Dir)) { return }\n")
	b.WriteString("    $parts = $env:PATH -split [IO.Path]::PathSeparator\n")
	b.WriteString("    if ($parts -notcontains $Dir) {\n")
	b.WriteString("        $env:PATH = \"$Dir$([IO.Path]::PathSeparator)$env:PATH\"\n")
	b.WriteString("    }\n")
	b.WriteString("}\n\n")

	for _, e := range entries {
		b.WriteString(fmt.Sprintf("# --- %s ---\n", e.Name))
		for _, k := range sortedKeys(e.Env) {
			b.WriteString(fmt.Sprintf("$env:%s = %s\n", k, psQuote(e.Env[k])))
		}
		for _, p := range e.BinPaths {
			b.WriteString(fmt.Sprintf("_EnvctlPrependPath %s\n", psQuote(p)))
		}
		if m.Platform.LibraryPathVar() == "PATH" {
			for _, lp := range e.LibPaths {
				b.WriteString(fmt.Sprintf("_EnvctlPrependPath %s\n", psQuote(lp)))
			}
		}
		if hook := e.InitHooks["powershell"]; hook != "" {
			b.WriteString(strings.TrimSpace(hook) + "\n")
		}
		b.WriteString("\n")
	}

	userProf := m.psUserProfilePath()
	b.WriteString("# --- user profile ---\n")
	b.WriteString(fmt.Sprintf("if (Test-Path -LiteralPath %s) {\n    . %s\n}\n", psQuote(userProf), psQuote(userProf)))
	return b.String()
}

func (m *Manager) fishEnvPath() string {
	return filepath.Join(m.Platform.ConfigDir, "fish", "conf.d", "90-envctl.fish")
}

func (m *Manager) posixEnvPath() string {
	return filepath.Join(m.Platform.ConfigDir, "envctl", "env.sh")
}

func (m *Manager) psEnvPath() string {
	return filepath.Join(m.Platform.ConfigDir, "envctl", "env.ps1")
}

func (m *Manager) psUserProfilePath() string {
	return filepath.Join(m.Platform.ConfigDir, "envctl", "user-profile.ps1")
}

func (m *Manager) syncFish(entries []Entry, dryRun bool) error {
	target := m.fishEnvPath()
	content := m.RenderFish(entries)
	if dryRun {
		ui.DryRunLog("write %s (%d bytes)", target, len(content))
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		return err
	}
	ui.Success("Synced Fish environment -> %s", target)
	return nil
}

func (m *Manager) writePosixEnv(entries []Entry, dryRun bool) error {
	target := m.posixEnvPath()
	content := m.RenderPosix(entries)
	if dryRun {
		ui.DryRunLog("write %s (%d bytes)", target, len(content))
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		return err
	}
	ui.Success("Generated POSIX environment -> %s", target)
	return nil
}

func (m *Manager) ensurePosixHook(rcPath string, dryRun bool) error {
	envFile := m.posixEnvPath()
	snippet := fmt.Sprintf("%s\nif [ -f %s ]; then\n    . %s\nfi\n%s",
		blockStart, posixQuote(envFile), posixQuote(envFile), blockEnd)
	if dryRun {
		ui.DryRunLog("update guarded block in %s", rcPath)
		return nil
	}
	changed, err := upsertGuardedBlock(rcPath, snippet)
	if err != nil {
		return err
	}
	if changed {
		ui.Success("Updated shell hook in %s", rcPath)
	}
	return nil
}

func (m *Manager) syncPowerShell(entries []Entry, dryRun bool) error {
	envFile := m.psEnvPath()
	content := m.RenderPowerShell(entries)
	if dryRun {
		ui.DryRunLog("write %s (%d bytes)", envFile, len(content))
	} else {
		if err := os.MkdirAll(filepath.Dir(envFile), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(envFile, []byte(content), 0o644); err != nil {
			return err
		}
		ui.Success("Generated PowerShell environment -> %s", envFile)
	}

	var profiles []string
	if m.Platform.OS == "windows" {
		docsDir := windowsDocumentsDir(m.Platform.HomeDir)
		profiles = []string{
			filepath.Join(docsDir, "PowerShell", "Microsoft.PowerShell_profile.ps1"),
			filepath.Join(docsDir, "WindowsPowerShell", "Microsoft.PowerShell_profile.ps1"),
		}
	} else {
		profiles = []string{
			filepath.Join(m.Platform.ConfigDir, "powershell", "Microsoft.PowerShell_profile.ps1"),
		}
	}

	snippet := fmt.Sprintf("%s\nif (Test-Path -LiteralPath %s) {\n    . %s\n}\n%s",
		blockStart, psQuote(envFile), psQuote(envFile), blockEnd)

	for _, prof := range profiles {
		if dryRun {
			ui.DryRunLog("update guarded block in %s", prof)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(prof), 0o755); err != nil {
			return err
		}
		if changed, err := upsertGuardedBlock(prof, snippet); err != nil {
			return err
		} else if changed {
			ui.Success("Updated PowerShell profile hook -> %s", prof)
		}
	}
	return nil
}

// upsertGuardedBlock inserts or replaces the envctl block in rcPath safely.
func upsertGuardedBlock(path, block string) (bool, error) {
	var existing string
	if data, err := os.ReadFile(path); err == nil {
		existing = string(data)
	} else if !os.IsNotExist(err) {
		return false, err
	}

	startIdx := strings.Index(existing, blockStart)
	endIdx := strings.Index(existing, blockEnd)

	var updated string
	if startIdx >= 0 && endIdx > startIdx {
		endPos := endIdx + len(blockEnd)
		updated = existing[:startIdx] + block + existing[endPos:]
	} else {
		trimmed := strings.TrimRight(existing, "\n")
		if trimmed == "" {
			updated = block + "\n"
		} else {
			updated = trimmed + "\n\n" + block + "\n"
		}
	}

	if updated == existing {
		return false, nil
	}
	if err := os.WriteFile(path, []byte(updated), 0o644); err != nil {
		return false, err
	}
	return true, nil
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func posixQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func fishQuote(s string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), "'", `\'`) + "'"
}

func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}
