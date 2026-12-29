package installer

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/azeral/envctl/internal/config"
	"github.com/azeral/envctl/internal/platform"
	"github.com/azeral/envctl/internal/ui"
)

// PkgManager abstracts OS native package manager operations.
type PkgManager struct {
	Platform     *platform.Info
	Config       *config.Config
	aptUpdated   bool
	scoopUpdated bool
}

func NewPkgManager(p *platform.Info, cfg *config.Config) *PkgManager {
	return &PkgManager{Platform: p, Config: cfg}
}

func (pm *PkgManager) sudoPrefix() []string {
	if pm.Platform.OS == "windows" || pm.Platform.IsRoot {
		return nil
	}
	if pm.Platform.HasSudo {
		return []string{"sudo"}
	}
	return nil
}

// Install installs a package using the given package manager.
func (pm *PkgManager) Install(manager, pkg, ppa, scoopBucket string, dryRun bool) error {
	switch manager {
	case "apt":
		if ppa != "" {
			if err := pm.addUbuntuPPA(ppa, dryRun); err != nil {
				return err
			}
			pm.aptUpdated = false
		}
		if !pm.aptUpdated {
			if err := pm.runCmd(append(pm.sudoPrefix(), "apt-get", "update"), dryRun); err != nil {
				return err
			}
			pm.aptUpdated = true
		}
		return pm.runCmd(append(pm.sudoPrefix(), "apt-get", "install", "-y", pkg), dryRun)

	case "dnf":
		return pm.runCmd(append(pm.sudoPrefix(), "dnf", "install", "-y", pkg), dryRun)
	case "yum":
		return pm.runCmd(append(pm.sudoPrefix(), "yum", "install", "-y", pkg), dryRun)
	case "pacman":
		return pm.runCmd(append(pm.sudoPrefix(), "pacman", "-Sy", "--needed", "--noconfirm", pkg), dryRun)
	case "zypper":
		return pm.runCmd(append(pm.sudoPrefix(), "zypper", "install", "-y", pkg), dryRun)
	case "brew":
		return pm.runCmd([]string{"brew", "install", pkg}, dryRun)
	case "snap":
		return pm.runCmd(append(pm.sudoPrefix(), "snap", "install", pkg), dryRun)
	case "scoop":
		if scoopBucket != "" {
			_ = pm.runCmd([]string{"scoop", "bucket", "add", scoopBucket}, dryRun)
		}
		return pm.runCmd([]string{"scoop", "install", pkg}, dryRun)
	case "winget":
		return pm.runCmd([]string{"winget", "install", "--id", pkg, "-e", "--accept-package-agreements", "--accept-source-agreements"}, dryRun)
	case "choco":
		return pm.runCmd([]string{"choco", "install", pkg, "-y"}, dryRun)
	default:
		return fmt.Errorf("unsupported package manager %q", manager)
	}
}

// Upgrade upgrades a single package via the same package manager that installed it.
func (pm *PkgManager) Upgrade(manager, pkg string, dryRun bool) error {
	switch manager {
	case "apt":
		if !pm.aptUpdated {
			if err := pm.runCmd(append(pm.sudoPrefix(), "apt-get", "update"), dryRun); err != nil {
				return err
			}
			pm.aptUpdated = true
		}
		return pm.runCmd(append(pm.sudoPrefix(), "apt-get", "install", "--only-upgrade", "-y", pkg), dryRun)
	case "dnf":
		return pm.runCmd(append(pm.sudoPrefix(), "dnf", "upgrade", "-y", pkg), dryRun)
	case "yum":
		return pm.runCmd(append(pm.sudoPrefix(), "yum", "update", "-y", pkg), dryRun)
	case "pacman":
		return pm.runCmd(append(pm.sudoPrefix(), "pacman", "-Syu", "--needed", "--noconfirm", pkg), dryRun)
	case "zypper":
		return pm.runCmd(append(pm.sudoPrefix(), "zypper", "update", "-y", pkg), dryRun)
	case "brew":
		return pm.runCmd([]string{"brew", "upgrade", pkg}, dryRun)
	case "snap":
		return pm.runCmd(append(pm.sudoPrefix(), "snap", "refresh", pkg), dryRun)
	case "scoop":
		if !pm.scoopUpdated {
			_ = pm.runCmd([]string{"scoop", "update"}, dryRun)
			pm.scoopUpdated = true
		}
		return pm.runCmd([]string{"scoop", "update", pkg}, dryRun)
	case "winget":
		return pm.runCmd([]string{"winget", "upgrade", "--id", pkg, "-e", "--accept-package-agreements", "--accept-source-agreements"}, dryRun)
	case "choco":
		return pm.runCmd([]string{"choco", "upgrade", pkg, "-y"}, dryRun)
	default:
		return fmt.Errorf("unsupported package manager %q", manager)
	}
}

// Uninstall removes a package via its native package manager.
func (pm *PkgManager) Uninstall(manager, pkg string, dryRun bool) error {
	switch manager {
	case "apt":
		return pm.runCmd(append(pm.sudoPrefix(), "apt-get", "remove", "-y", pkg), dryRun)
	case "dnf":
		return pm.runCmd(append(pm.sudoPrefix(), "dnf", "remove", "-y", pkg), dryRun)
	case "yum":
		return pm.runCmd(append(pm.sudoPrefix(), "yum", "remove", "-y", pkg), dryRun)
	case "pacman":
		return pm.runCmd(append(pm.sudoPrefix(), "pacman", "-Rns", "--noconfirm", pkg), dryRun)
	case "zypper":
		return pm.runCmd(append(pm.sudoPrefix(), "zypper", "remove", "-y", pkg), dryRun)
	case "brew":
		return pm.runCmd([]string{"brew", "uninstall", pkg}, dryRun)
	case "snap":
		return pm.runCmd(append(pm.sudoPrefix(), "snap", "remove", pkg), dryRun)
	case "scoop":
		return pm.runCmd([]string{"scoop", "uninstall", pkg}, dryRun)
	case "winget":
		return pm.runCmd([]string{"winget", "uninstall", "--id", pkg, "-e"}, dryRun)
	case "choco":
		return pm.runCmd([]string{"choco", "uninstall", pkg, "-y"}, dryRun)
	default:
		return fmt.Errorf("unsupported package manager %q", manager)
	}
}

func (pm *PkgManager) addUbuntuPPA(ppa string, dryRun bool) error {
	ui.Info("Adding Ubuntu PPA: %s", ppa)
	if err := pm.runCmd(append(pm.sudoPrefix(), "add-apt-repository", "-y", ppa), dryRun); err != nil {
		return err
	}

	// If China mirror is enabled, rewrite Launchpad PPA host to the configured PPA proxy (e.g. USTC).
	if pm.Config.Mirrors.Enabled && pm.Config.Mirrors.PPAProxy != "" {
		slug := strings.TrimPrefix(ppa, "ppa:")
		slug = strings.ReplaceAll(slug, "/", "-ubuntu-")
		matches, _ := filepath.Glob("/etc/apt/sources.list.d/*" + slug + "*")
		for _, m := range matches {
			ui.Info("Applying PPA mirror (%s) to %s", pm.Config.Mirrors.PPAProxy, m)
			sedExpr := fmt.Sprintf("s|ppa\\.launchpadcontent\\.net|%s|g; s|ppa\\.launchpad\\.net|%s|g",
				pm.Config.Mirrors.PPAProxy, pm.Config.Mirrors.PPAProxy)
			if err := pm.runCmd(append(pm.sudoPrefix(), "sed", "-i", sedExpr, m), dryRun); err != nil {
				ui.Warn("Failed to rewrite PPA mirror in %s: %v", m, err)
			}
		}
	}
	return nil
}

func (pm *PkgManager) runCmd(argv []string, dryRun bool) error {
	if len(argv) == 0 {
		return nil
	}
	if dryRun {
		ui.DryRunLog("exec: %s", strings.Join(argv, " "))
		return nil
	}
	ui.Debug("Running: %s", strings.Join(argv, " "))
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = ui.Global.Out
	cmd.Stderr = ui.Global.ErrOut
	return cmd.Run()
}

// RunShell executes a shell command string cross-platform (bash/sh on Unix, pwsh/powershell on Windows).
func RunShell(script string, extraEnv map[string]string, dryRun bool) error {
	return RunShellInDir("", script, extraEnv, dryRun)
}

// RunShellInDir executes a shell command string cross-platform with an optional working directory.
func RunShellInDir(dir, script string, extraEnv map[string]string, dryRun bool) error {
	if dryRun {
		if dir != "" {
			ui.DryRunLog("shell (in %s): %s", dir, script)
		} else {
			ui.DryRunLog("shell: %s", script)
		}
		return nil
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		shell := "powershell"
		if _, err := exec.LookPath("pwsh"); err == nil {
			shell = "pwsh"
		}
		cmd = exec.Command(shell, "-NoProfile", "-Command", script)
	} else {
		shell := "bash"
		if _, err := exec.LookPath("bash"); err != nil {
			shell = "sh"
		}
		cmd = exec.Command(shell, "-e", "-c", script)
	}
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = os.Environ()
	for k, v := range extraEnv {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.Stdin = os.Stdin
	cmd.Stdout = ui.Global.Out
	cmd.Stderr = ui.Global.ErrOut
	return cmd.Run()
}

// CaptureCommand runs a command and returns trimmed stdout (used for version checks).
func CaptureCommand(script string) string {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		shell := "powershell"
		if _, err := exec.LookPath("pwsh"); err == nil {
			shell = "pwsh"
		}
		cmd = exec.Command(shell, "-NoProfile", "-Command", script)
	} else {
		cmd = exec.Command("sh", "-c", script)
	}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) > 0 {
		return strings.TrimSpace(lines[0])
	}
	return ""
}
