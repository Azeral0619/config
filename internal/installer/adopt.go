package installer

import (
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/azeral/envctl/internal/recipe"
	"github.com/azeral/envctl/internal/state"
	"github.com/azeral/envctl/internal/ui"
)

// Adopt scans the local host for already-installed packages matching known
// recipes, infers their installation method (apt/brew/pacman/scoop/github-release/detect),
// and records them in state.json so `envctl update` & `envctl env sync` work seamlessly.
func (e *Engine) Adopt(targets []string, dryRun bool) ([]*state.InstalledPackage, error) {
	if len(targets) == 0 {
		targets = e.Registry.Names()
	}

	var adopted []*state.InstalledPackage
	for _, name := range targets {
		rec, err := e.Registry.Get(name)
		if err != nil {
			continue
		}
		if _, exists := e.State.Packages[name]; exists {
			continue
		}

		inst := e.probeExisting(rec)
		if inst == nil {
			continue
		}

		adopted = append(adopted, inst)
		if dryRun {
			ui.DryRunLog("adopt %s -> method=%s [%s] dir=%s ver=%s",
				inst.Name, inst.MethodID, inst.MethodKind, valueOrDash(inst.InstallDir), valueOrDash(inst.Version))
		} else {
			now := time.Now().UTC()
			inst.InstalledAt = now
			inst.UpdatedAt = now
			e.State.Packages[inst.Name] = inst
			ui.Success("Adopted %s (method: %s, path: %s, version: %s)",
				inst.Name, inst.MethodID, valueOrDash(inst.InstallDir), valueOrDash(inst.Version))
		}
	}

	if !dryRun && len(adopted) > 0 {
		if err := e.State.Save(); err != nil {
			return adopted, err
		}
	}
	return adopted, nil
}

func (e *Engine) probeExisting(rec *recipe.Recipe) *state.InstalledPackage {
	// 1. Check detect_paths first (for tools like cuda, tensorrt, miniconda, /opt/nvim, /usr/local/go).
	detectHits := ExpandDetectPaths(rec.DetectPaths)

	// 2. Locate binary on PATH or inside detect_paths.
	var extraBins []string
	for _, h := range detectHits {
		extraBins = append(extraBins, h, filepath.Join(h, "bin"))
	}
	binPath := LookPathWithExtras(rec.Binary, extraBins)

	// If neither binary nor detect_paths exist, package is not installed.
	if binPath == "" && len(detectHits) == 0 {
		return nil
	}

	resolvedBin := binPath
	if resolvedBin != "" {
		if real, err := filepath.EvalSymlinks(resolvedBin); err == nil {
			resolvedBin = real
		}
	}

	// Infer installation method from where the binary lives and OS package DBs.
	method, installDir := e.inferMethod(rec, resolvedBin, detectHits)
	if method == nil {
		return nil
	}

	inst := e.buildStateRecord(rec, *method, installDir, "")
	if inst.Version == "" {
		inst.Version = e.detectVersion(rec, inst.BinPaths)
	}
	return inst
}

func (e *Engine) inferMethod(rec *recipe.Recipe, binPath string, detectHits []string) (*recipe.Method, string) {
	// Case A: If the recipe's primary method is `detect` (e.g. cuda, tensorrt, miniconda),
	// prefer `detect` when a detect_path matches.
	if len(detectHits) > 0 {
		for i := range rec.Methods {
			if rec.Methods[i].Kind == "detect" && rec.Methods[i].Priority >= 80 {
				if binPath == "" || strings.HasPrefix(binPath, detectHits[0]) {
					return &rec.Methods[i], detectHits[0]
				}
			}
		}
	}

	// Case B: Check if binary is owned by a system package manager.
	if binPath != "" {
		if mgr := e.detectPkgOwner(binPath); mgr != "" {
			// Prefer a matching pkg method (e.g. apt-ppa or apt).
			var fallbackPkg *recipe.Method
			for i := range rec.Methods {
				m := &rec.Methods[i]
				if m.Kind == "pkg" && m.PkgManager == mgr {
					if mgr == "apt" && m.PPA != "" && e.hasUbuntuPPA(m.PPA) {
						return m, ""
					}
					if fallbackPkg == nil {
						fallbackPkg = m
					}
				}
			}
			if fallbackPkg != nil {
				return fallbackPkg, ""
			}
		}

		// Case C: Binary in ~/.cargo/bin -> cargo method if defined.
		cargoBin := filepath.Join(e.Platform.HomeDir, ".cargo", "bin")
		inCargoBin := strings.HasPrefix(binPath, cargoBin)
		if e.Platform.OS == "windows" {
			inCargoBin = strings.HasPrefix(strings.ToLower(binPath), strings.ToLower(cargoBin))
		}
		if inCargoBin {
			for i := range rec.Methods {
				if (rec.Methods[i].Kind == "cargo" || rec.Methods[i].Kind == "script") &&
					recipe.MethodMatchesPlatform(rec.Methods[i], e.Platform) {
					return &rec.Methods[i], filepath.Dir(cargoBin)
				}
			}
		}

		// Case D: Binary in a non-standard directory (/opt/<name>/bin, /usr/local/<name>/bin, ~/.local/opt/<name>/bin, /usr/local/bin).
		installDir := filepath.Dir(binPath)
		if strings.EqualFold(filepath.Base(installDir), "bin") && installDir != "/usr/local/bin" && installDir != "/usr/bin" && !strings.EqualFold(installDir, e.Config.BinDir) {
			installDir = filepath.Dir(installDir)
		}
		for _, kind := range []string{"github_release", "archive", "script", "detect"} {
			for i := range rec.Methods {
				if rec.Methods[i].Kind == kind && recipe.MethodMatchesPlatform(rec.Methods[i], e.Platform) {
					return &rec.Methods[i], installDir
				}
			}
		}
	}

	// Fallback to detect if any detectHits matched.
	if len(detectHits) > 0 {
		for i := range rec.Methods {
			if rec.Methods[i].Kind == "detect" {
				return &rec.Methods[i], detectHits[0]
			}
		}
	}

	return nil, ""
}

func (e *Engine) detectPkgOwner(binPath string) string {
	switch e.Platform.OS {
	case "linux":
		if e.Platform.HasPkgManager("apt") {
			if err := exec.Command("dpkg", "-S", binPath).Run(); err == nil {
				return "apt"
			}
		}
		if e.Platform.HasPkgManager("pacman") {
			if err := exec.Command("pacman", "-Qo", binPath).Run(); err == nil {
				return "pacman"
			}
		}
		if e.Platform.HasPkgManager("dnf") || e.Platform.HasPkgManager("yum") {
			if err := exec.Command("rpm", "-qf", binPath).Run(); err == nil {
				if e.Platform.HasPkgManager("dnf") {
					return "dnf"
				}
				return "yum"
			}
		}
	case "darwin":
		if strings.Contains(binPath, "/opt/homebrew/") || strings.Contains(binPath, "/usr/local/Cellar/") {
			return "brew"
		}
	case "windows":
		lower := strings.ToLower(binPath)
		if strings.Contains(lower, `\scoop\`) {
			return "scoop"
		}
		if strings.Contains(lower, `\microsoft\winget\`) {
			return "winget"
		}
		if strings.Contains(lower, `\chocolatey\`) {
			return "choco"
		}
	}
	return ""
}

func (e *Engine) hasUbuntuPPA(ppa string) bool {
	slug := strings.TrimPrefix(ppa, "ppa:")
	slug = strings.ReplaceAll(slug, "/", "-ubuntu-")
	matches, _ := filepath.Glob("/etc/apt/sources.list.d/*" + slug + "*")
	return len(matches) > 0
}
