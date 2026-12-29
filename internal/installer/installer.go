package installer

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"text/template"
	"time"

	"github.com/azeral/envctl/internal/config"
	"github.com/azeral/envctl/internal/platform"
	"github.com/azeral/envctl/internal/recipe"
	"github.com/azeral/envctl/internal/state"
	"github.com/azeral/envctl/internal/ui"
)

// Options controls install/update execution behavior.
type Options struct {
	MethodID   string // Explicitly chosen method ID
	Choose     bool   // Prompt user to choose among compatible methods
	InstallDir string // Override default install directory
	Force      bool   // Force reinstall / update even if version matches
	DryRun     bool
}

// Engine executes multi-method installs, method-aware updates, and uninstalls.
type Engine struct {
	Platform *platform.Info
	Config   *config.Config
	State    *state.State
	Registry *recipe.Registry
	PkgMgr   *PkgManager
}

// NewEngine creates a new installer engine.
func NewEngine(p *platform.Info, cfg *config.Config, st *state.State, reg *recipe.Registry) *Engine {
	return &Engine{
		Platform: p,
		Config:   cfg,
		State:    st,
		Registry: reg,
		PkgMgr:   NewPkgManager(p, cfg),
	}
}

// Install installs a package using the selected or best compatible method and updates local state.
func (e *Engine) Install(rec *recipe.Recipe, opts Options) (*state.InstalledPackage, error) {
	ui.Step("Installing %s (%s)", rec.Name, rec.Description)

	method, err := e.selectMethod(rec, opts)
	if err != nil {
		return nil, err
	}
	ui.Info("Selected method: %s [%s] — %s", method.ID, method.Kind, method.Description)

	installed, err := e.executeInstall(rec, method, opts)
	if err != nil {
		return nil, err
	}

	if !opts.DryRun {
		now := time.Now().UTC()
		if prev, ok := e.State.Packages[rec.Name]; ok && !prev.InstalledAt.IsZero() {
			installed.InstalledAt = prev.InstalledAt
		} else {
			installed.InstalledAt = now
		}
		installed.UpdatedAt = now
		e.State.Packages[rec.Name] = installed
		if err := e.State.Save(); err != nil {
			return installed, fmt.Errorf("save state: %w", err)
		}
		e.refreshProcessEnv(installed)
	}

	ui.Success("Installed %s via %s (version: %s)", rec.Name, method.ID, valueOrDash(installed.Version))
	return installed, nil
}

// Update upgrades a locally tracked package using the EXACT method recorded in state.json.
func (e *Engine) Update(name string, opts Options) error {
	installed, ok := e.State.Packages[name]
	if !ok {
		return fmt.Errorf("package %q is not tracked in local state (run `envctl adopt` or `envctl install %s` first)", name, name)
	}

	rec, err := e.Registry.Get(name)
	if err != nil {
		return err
	}

	method, ok := rec.MethodByID(installed.MethodID)
	if !ok {
		return fmt.Errorf("recipe %q no longer defines recorded method %q", name, installed.MethodID)
	}

	ui.Step("Updating %s via recorded method %s [%s]", name, method.ID, method.Kind)

	switch method.Kind {
	case "pkg":
		pkgName := installed.PkgName
		if pkgName == "" {
			pkgName = method.Package
		}
		mgr := installed.PkgManager
		if mgr == "" {
			mgr = method.PkgManager
		}
		if err := e.PkgMgr.Upgrade(mgr, pkgName, opts.DryRun); err != nil {
			return err
		}
		if !opts.DryRun {
			installed.Version = e.detectVersion(rec, installed.BinPaths)
			installed.UpdatedAt = time.Now().UTC()
		}

	case "github_release":
		tag, err := FetchGitHubLatestTag(method.Repo)
		if err != nil {
			return err
		}
		if !opts.Force && installed.Version != "" && normalizeVer(installed.Version) == normalizeVer(tag) {
			ui.Success("%s is already up to date (%s)", name, tag)
			return nil
		}
		ui.Info("Updating %s: %s -> %s", name, valueOrDash(installed.Version), tag)
		reOpts := opts
		reOpts.MethodID = method.ID
		reOpts.InstallDir = installed.InstallDir
		updated, err := e.installGitHubRelease(rec, *method, tag, reOpts)
		if err != nil {
			return err
		}
		if !opts.DryRun {
			updated.InstalledAt = installed.InstalledAt
			updated.UpdatedAt = time.Now().UTC()
			e.State.Packages[name] = updated
		}

	case "archive":
		latestVer := ""
		if method.VersionURL != "" {
			v, err := FetchFirstLine(method.VersionURL)
			if err != nil {
				return err
			}
			latestVer = v
			if !opts.Force && installed.Version != "" && normalizeVer(installed.Version) == normalizeVer(latestVer) {
				ui.Success("%s is already up to date (%s)", name, latestVer)
				return nil
			}
			ui.Info("Updating %s: %s -> %s", name, valueOrDash(installed.Version), latestVer)
		}
		reOpts := opts
		reOpts.MethodID = method.ID
		reOpts.InstallDir = installed.InstallDir
		updated, err := e.installArchive(rec, *method, latestVer, reOpts)
		if err != nil {
			return err
		}
		if !opts.DryRun {
			updated.InstalledAt = installed.InstalledAt
			updated.UpdatedAt = time.Now().UTC()
			e.State.Packages[name] = updated
		}

	case "source":
		reOpts := opts
		reOpts.MethodID = method.ID
		reOpts.InstallDir = installed.InstallDir
		updated, err := e.installSource(rec, *method, reOpts)
		if err != nil {
			return err
		}
		if !opts.DryRun {
			updated.InstalledAt = installed.InstalledAt
			updated.UpdatedAt = time.Now().UTC()
			e.State.Packages[name] = updated
		}

	case "cargo":
		if err := e.runLangInstall("cargo", method.Package, true, opts.DryRun); err != nil {
			return err
		}
		if !opts.DryRun {
			installed.Version = e.detectVersion(rec, installed.BinPaths)
			installed.UpdatedAt = time.Now().UTC()
		}

	case "go_install":
		if err := e.runLangInstall("go_install", method.Package, true, opts.DryRun); err != nil {
			return err
		}
		if !opts.DryRun {
			installed.Version = e.detectVersion(rec, installed.BinPaths)
			installed.UpdatedAt = time.Now().UTC()
		}

	case "npm":
		if err := e.runLangInstall("npm", method.Package, true, opts.DryRun); err != nil {
			return err
		}
		if !opts.DryRun {
			installed.Version = e.detectVersion(rec, installed.BinPaths)
			installed.UpdatedAt = time.Now().UTC()
		}

	case "pip":
		if err := e.runLangInstall("pip", method.Package, true, opts.DryRun); err != nil {
			return err
		}
		if !opts.DryRun {
			installed.Version = e.detectVersion(rec, installed.BinPaths)
			installed.UpdatedAt = time.Now().UTC()
		}

	case "script":
		cmdStr := method.UpdateCmd
		if cmdStr == "" {
			cmdStr = method.InstallCmd
		}
		if cmdStr == "" {
			ui.Warn("No update_cmd configured for %s; skipping", name)
			return nil
		}
		rendered, err := e.renderTemplate(cmdStr, e.templateVars(rec, *method, installed.InstallDir, ""))
		if err != nil {
			return err
		}
		if err := RunShell(rendered, e.mirrorEnvMap(), opts.DryRun); err != nil {
			return err
		}
		if !opts.DryRun {
			installed.Version = e.detectVersion(rec, installed.BinPaths)
			installed.UpdatedAt = time.Now().UTC()
		}

	case "detect":
		if installed.InstallDir != "" {
			if _, err := os.Stat(installed.InstallDir); err != nil {
				ui.Warn("Detected external tool %s path no longer exists: %s", name, installed.InstallDir)
				return nil
			}
		}
		ui.Info("%s is externally managed at %s (method: detect); skipping automatic update", name, installed.InstallDir)
		return nil

	default:
		return fmt.Errorf("unsupported method kind %q", method.Kind)
	}

	if !opts.DryRun {
		if err := e.State.Save(); err != nil {
			return err
		}
	}
	ui.Success("Updated %s", name)
	return nil
}

// Uninstall removes a locally tracked package according to its recorded method.
func (e *Engine) Uninstall(name string, dryRun bool) error {
	installed, ok := e.State.Packages[name]
	if !ok {
		return fmt.Errorf("package %q is not tracked in local state", name)
	}

	ui.Step("Uninstalling %s (method: %s [%s])", name, installed.MethodID, installed.MethodKind)
	switch installed.MethodKind {
	case "pkg":
		if err := e.PkgMgr.Uninstall(installed.PkgManager, installed.PkgName, dryRun); err != nil {
			return err
		}
	case "github_release", "archive", "source":
		if installed.InstallDir != "" && installed.InstallDir != e.Config.BinDir && installed.InstallDir != "/usr/local" && installed.InstallDir != "/usr" {
			if dryRun {
				ui.DryRunLog("remove directory %s", installed.InstallDir)
			} else {
				if err := e.removePathMaybeSudo(installed.InstallDir); err != nil {
					return err
				}
			}
		} else if rec, err := e.Registry.Get(name); err == nil && rec.Binary != "" {
			binFile := filepath.Join(e.Config.BinDir, rec.Binary+e.Platform.ExecutableExt())
			if dryRun {
				ui.DryRunLog("remove binary %s", binFile)
			} else {
				_ = os.Remove(binFile)
			}
		}
	case "script":
		if rec, err := e.Registry.Get(name); err == nil {
			if m, ok := rec.MethodByID(installed.MethodID); ok && m.UninstallCmd != "" {
				rendered, err := e.renderTemplate(m.UninstallCmd, e.templateVars(rec, *m, installed.InstallDir, ""))
				if err != nil {
					return err
				}
				if err := RunShell(rendered, e.mirrorEnvMap(), dryRun); err != nil {
					return err
				}
			}
		}
	case "detect":
		ui.Info("Untracking external tool %s (files at %s are preserved)", name, installed.InstallDir)
	}

	if !dryRun {
		delete(e.State.Packages, name)
		if err := e.State.Save(); err != nil {
			return err
		}
	}
	ui.Success("Uninstalled %s", name)
	return nil
}

func (e *Engine) selectMethod(rec *recipe.Recipe, opts Options) (recipe.Method, error) {
	preferred := opts.MethodID
	if preferred == "" {
		preferred = e.Config.PackageMethods[rec.Name]
	}

	if opts.MethodID != "" {
		m, ok := rec.MethodByID(opts.MethodID)
		if !ok {
			return recipe.Method{}, fmt.Errorf("recipe %q has no method %q", rec.Name, opts.MethodID)
		}
		return *m, nil
	}

	compatible := rec.CompatibleMethods(e.Platform, e.Config, preferred)
	if len(compatible) == 0 {
		return recipe.Method{}, fmt.Errorf("no compatible install methods for %q on %s/%s (%s)",
			rec.Name, e.Platform.OS, e.Platform.Arch, e.Platform.Distro)
	}

	if opts.Choose && len(compatible) > 1 {
		labels := make([]string, len(compatible))
		for i, m := range compatible {
			labels[i] = fmt.Sprintf("%s [%s] — %s", m.ID, m.Kind, m.Description)
		}
		idx := ui.Select(fmt.Sprintf("Choose install method for %s", rec.Name), labels, 0)
		return compatible[idx], nil
	}

	return compatible[0], nil
}

func (e *Engine) executeInstall(rec *recipe.Recipe, m recipe.Method, opts Options) (*state.InstalledPackage, error) {
	switch m.Kind {
	case "pkg":
		return e.installPkg(rec, m, opts)
	case "github_release":
		tag := "latest"
		if !opts.DryRun {
			var err error
			tag, err = FetchGitHubLatestTag(m.Repo)
			if err != nil {
				return nil, err
			}
		}
		return e.installGitHubRelease(rec, m, tag, opts)
	case "archive":
		ver := "latest"
		if m.VersionURL != "" && !opts.DryRun {
			var err error
			ver, err = FetchFirstLine(m.VersionURL)
			if err != nil {
				return nil, err
			}
		}
		return e.installArchive(rec, m, ver, opts)
	case "source":
		return e.installSource(rec, m, opts)
	case "cargo", "go_install", "npm", "pip":
		return e.installLangPkg(rec, m, opts)
	case "script":
		return e.installScript(rec, m, opts)
	case "detect":
		return e.installDetect(rec, m, opts)
	default:
		return nil, fmt.Errorf("unsupported method kind %q", m.Kind)
	}
}

func (e *Engine) installPkg(rec *recipe.Recipe, m recipe.Method, opts Options) (*state.InstalledPackage, error) {
	for _, pre := range m.PreInstall {
		rendered, err := e.renderTemplate(pre, e.templateVars(rec, m, "", ""))
		if err != nil {
			return nil, err
		}
		if err := RunShell(rendered, e.mirrorEnvMap(), opts.DryRun); err != nil {
			return nil, err
		}
	}

	pkgName := m.Package
	if pkgName == "" {
		pkgName = rec.Name
	}
	if err := e.PkgMgr.Install(m.PkgManager, pkgName, m.PPA, m.ScoopBucket, opts.DryRun); err != nil {
		return nil, err
	}

	inst := e.buildStateRecord(rec, m, "", "")
	inst.PkgManager = m.PkgManager
	inst.PkgName = pkgName
	if !opts.DryRun {
		inst.Version = e.detectVersion(rec, inst.BinPaths)
	}
	if err := e.runPostInstall(rec, m, inst.InstallDir, opts.DryRun); err != nil {
		ui.Warn("Post-install hook warning for %s: %v", rec.Name, err)
	}
	return inst, nil
}

func (e *Engine) installGitHubRelease(rec *recipe.Recipe, m recipe.Method, tag string, opts Options) (*state.InstalledPackage, error) {
	ver := strings.TrimPrefix(tag, "v")
	assetTmpl := lookupPlatformMap(m.Asset, e.Platform)
	if assetTmpl == "" {
		return nil, fmt.Errorf("no GitHub asset template for %s/%s in %s", e.Platform.OS, e.Platform.Arch, rec.Name)
	}

	installDir := e.resolveInstallDir(rec, m, opts)
	vars := e.templateVars(rec, m, installDir, ver)
	vars["Tag"] = tag
	vars["Version"] = ver

	assetName, err := e.renderTemplate(assetTmpl, vars)
	if err != nil {
		return nil, err
	}
	dlURL := fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", m.Repo, tag, assetName)
	dlURL = e.applyGitHubProxy(dlURL)

	if opts.DryRun {
		ui.DryRunLog("download %s -> extract (%s) -> %s", dlURL, m.ExtractMode, installDir)
		return e.buildStateRecord(rec, m, installDir, tag), nil
	}

	if err := e.downloadAndPlace(dlURL, assetName, rec, m, installDir); err != nil {
		return nil, err
	}

	inst := e.buildStateRecord(rec, m, installDir, tag)
	if err := e.runPostInstall(rec, m, installDir, opts.DryRun); err != nil {
		ui.Warn("Post-install hook warning for %s: %v", rec.Name, err)
	}
	return inst, nil
}

func (e *Engine) installArchive(rec *recipe.Recipe, m recipe.Method, ver string, opts Options) (*state.InstalledPackage, error) {
	urlTmpl := lookupPlatformMap(m.URL, e.Platform)
	if urlTmpl == "" {
		return nil, fmt.Errorf("no archive URL for %s/%s in %s", e.Platform.OS, e.Platform.Arch, rec.Name)
	}
	installDir := e.resolveInstallDir(rec, m, opts)
	vars := e.templateVars(rec, m, installDir, ver)
	vars["Version"] = ver
	vars["Tag"] = ver

	dlURL, err := e.renderTemplate(urlTmpl, vars)
	if err != nil {
		return nil, err
	}
	dlURL = e.applyGitHubProxy(dlURL)
	filename := filepath.Base(strings.Split(dlURL, "?")[0])

	if opts.DryRun {
		ui.DryRunLog("download %s -> extract (%s) -> %s", dlURL, m.ExtractMode, installDir)
		return e.buildStateRecord(rec, m, installDir, ver), nil
	}

	if err := e.downloadAndPlace(dlURL, filename, rec, m, installDir); err != nil {
		return nil, err
	}

	inst := e.buildStateRecord(rec, m, installDir, ver)
	if err := e.runPostInstall(rec, m, installDir, opts.DryRun); err != nil {
		ui.Warn("Post-install hook warning for %s: %v", rec.Name, err)
	}
	return inst, nil
}

func (e *Engine) downloadAndPlace(dlURL, filename string, rec *recipe.Recipe, m recipe.Method, installDir string) error {
	tmpDir, err := os.MkdirTemp("", "envctl-dl-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	archiveFile := filepath.Join(tmpDir, filename)
	if err := DownloadFile(dlURL, archiveFile); err != nil {
		return err
	}

	stageDir := filepath.Join(tmpDir, "stage")
	if err := ExtractArchive(archiveFile, stageDir, m.StripComponents); err != nil {
		return err
	}

	mode := m.ExtractMode
	if mode == "" {
		mode = "dir"
	}

	if mode == "binary" {
		binName := m.BinaryName
		if binName == "" {
			binName = rec.Binary
		}
		if binName == "" {
			binName = rec.Name
		}
		srcBin, err := FindBinaryInDir(stageDir, binName)
		if err != nil {
			return err
		}
		dstBin := filepath.Join(installDir, binName+e.Platform.ExecutableExt())
		return e.installFileMaybeSudo(srcBin, dstBin, 0o755)
	}

	// ExtractMode == "dir": unwrap single top-level directory if StripComponents == 0.
	srcRoot := stageDir
	if m.StripComponents == 0 {
		if entries, err := os.ReadDir(stageDir); err == nil && len(entries) == 1 && entries[0].IsDir() {
			srcRoot = filepath.Join(stageDir, entries[0].Name())
		}
	}
	return e.replaceDirMaybeSudo(srcRoot, installDir)
}

func (e *Engine) installSource(rec *recipe.Recipe, m recipe.Method, opts Options) (*state.InstalledPackage, error) {
	installDir := e.resolveInstallDir(rec, m, opts)

	// Install build dependencies if declared for host's primary package manager.
	pmName := e.Platform.PrimaryPkgManager()
	if deps := m.BuildDeps[pmName]; len(deps) > 0 {
		ui.Info("Installing build dependencies via %s: %s", pmName, strings.Join(deps, ", "))
		for _, dep := range deps {
			if err := e.PkgMgr.Install(pmName, dep, "", "", opts.DryRun); err != nil {
				ui.Warn("Build dependency %s failed (continuing): %v", dep, err)
			}
		}
	}

	srcDir := filepath.Join(e.Platform.CacheDir, "envctl", "src", rec.Name)
	if opts.DryRun {
		ui.DryRunLog("git clone/pull %s -> %s, build into %s", m.GitURL, srcDir, installDir)
		return e.buildStateRecord(rec, m, installDir, "source"), nil
	}

	if m.GitURL != "" {
		if err := os.MkdirAll(filepath.Dir(srcDir), 0o755); err != nil {
			return nil, err
		}
		gitURL := e.applyGitHubProxy(m.GitURL)
		if _, err := os.Stat(filepath.Join(srcDir, ".git")); err == nil {
			ui.Info("Updating source repo in %s", srcDir)
			if err := e.PkgMgr.runCmd([]string{"git", "-C", srcDir, "fetch", "--all"}, false); err != nil {
				return nil, err
			}
			if err := e.PkgMgr.runCmd([]string{"git", "-C", srcDir, "pull", "--ff-only"}, false); err != nil {
				return nil, err
			}
		} else {
			argv := []string{"git", "clone", "--depth=1"}
			if m.Branch != "" {
				argv = append(argv, "--branch", m.Branch)
			}
			argv = append(argv, gitURL, srcDir)
			if err := e.PkgMgr.runCmd(argv, false); err != nil {
				return nil, err
			}
		}
	}

	vars := e.templateVars(rec, m, installDir, "")
	vars["SrcDir"] = srcDir
	vars["Jobs"] = strconv.Itoa(runtime.NumCPU())

	for _, cmdTmpl := range m.BuildCmds {
		rendered, err := e.renderTemplate(cmdTmpl, vars)
		if err != nil {
			return nil, err
		}
		if err := RunShellInDir(srcDir, rendered, e.mirrorEnvMap(), false); err != nil {
			return nil, err
		}
	}

	inst := e.buildStateRecord(rec, m, installDir, "")
	inst.Version = e.detectVersion(rec, inst.BinPaths)
	if err := e.runPostInstall(rec, m, installDir, false); err != nil {
		ui.Warn("Post-install hook warning for %s: %v", rec.Name, err)
	}
	return inst, nil
}

func (e *Engine) installLangPkg(rec *recipe.Recipe, m recipe.Method, opts Options) (*state.InstalledPackage, error) {
	pkg := m.Package
	if pkg == "" {
		pkg = rec.Name
	}
	if err := e.runLangInstall(m.Kind, pkg, opts.Force, opts.DryRun); err != nil {
		return nil, err
	}
	inst := e.buildStateRecord(rec, m, "", "")
	inst.PkgManager = m.Kind
	inst.PkgName = pkg
	if !opts.DryRun {
		inst.Version = e.detectVersion(rec, inst.BinPaths)
	}
	return inst, nil
}

func (e *Engine) runLangInstall(kind, pkg string, upgrade, dryRun bool) error {
	env := e.mirrorEnvMap()
	switch kind {
	case "cargo":
		cmd := fmt.Sprintf("cargo install %s", pkg)
		if upgrade {
			cmd = fmt.Sprintf("cargo install --force %s", pkg)
		}
		return RunShell(cmd, env, dryRun)
	case "go_install":
		target := pkg
		if !strings.Contains(target, "@") {
			target += "@latest"
		}
		return RunShell(fmt.Sprintf("go install %s", target), env, dryRun)
	case "npm":
		if upgrade {
			return RunShell(fmt.Sprintf("npm update -g %s", pkg), env, dryRun)
		}
		return RunShell(fmt.Sprintf("npm install -g %s", pkg), env, dryRun)
	case "pip":
		pipBin := "pip3"
		if _, err := exec.LookPath(pipBin); err != nil {
			pipBin = "pip"
		}
		flag := ""
		if upgrade {
			flag = "-U "
		}
		return RunShell(fmt.Sprintf("%s install --user %s%s", pipBin, flag, pkg), env, dryRun)
	default:
		return fmt.Errorf("unknown language package manager %q", kind)
	}
}

func (e *Engine) installScript(rec *recipe.Recipe, m recipe.Method, opts Options) (*state.InstalledPackage, error) {
	installDir := e.resolveInstallDir(rec, m, opts)
	vars := e.templateVars(rec, m, installDir, "")
	rendered, err := e.renderTemplate(m.InstallCmd, vars)
	if err != nil {
		return nil, err
	}
	if err := RunShell(rendered, e.mirrorEnvMap(), opts.DryRun); err != nil {
		return nil, err
	}
	inst := e.buildStateRecord(rec, m, installDir, "")
	if !opts.DryRun {
		inst.Version = e.detectVersion(rec, inst.BinPaths)
	}
	if err := e.runPostInstall(rec, m, installDir, opts.DryRun); err != nil {
		ui.Warn("Post-install hook warning for %s: %v", rec.Name, err)
	}
	return inst, nil
}

func (e *Engine) installDetect(rec *recipe.Recipe, m recipe.Method, opts Options) (*state.InstalledPackage, error) {
	patterns := m.DetectPaths
	if len(patterns) == 0 {
		patterns = rec.DetectPaths
	}
	found := ExpandDetectPaths(patterns)
	if len(found) == 0 {
		return nil, fmt.Errorf("could not detect any installation of %s in %v", rec.Name, patterns)
	}
	chosen := found[0]
	if len(found) > 1 {
		idx := ui.Select(fmt.Sprintf("Multiple %s installations detected; choose one", rec.Name), found, 0)
		chosen = found[idx]
	}
	ui.Info("Detected %s at %s", rec.Name, chosen)
	inst := e.buildStateRecord(rec, m, chosen, "")
	inst.Version = e.detectVersion(rec, inst.BinPaths)
	return inst, nil
}

func (e *Engine) resolveInstallDir(rec *recipe.Recipe, m recipe.Method, opts Options) string {
	if opts.InstallDir != "" {
		return config.ExpandPath(opts.InstallDir)
	}
	defaultDir := ""
	if m.InstallDir != "" {
		vars := map[string]any{
			"InstallDir": e.Config.InstallDir,
			"BinDir":     e.Config.BinDir,
			"Home":       e.Platform.HomeDir,
			"Name":       rec.Name,
		}
		if rendered, err := e.renderTemplate(m.InstallDir, vars); err == nil && rendered != "" {
			defaultDir = config.ExpandPath(rendered)
		}
	}
	if defaultDir == "" {
		if m.ExtractMode == "binary" {
			defaultDir = e.Config.BinDir
		} else {
			defaultDir = filepath.Join(e.Config.InstallDir, rec.Name)
		}
	}
	if m.PromptDir && !opts.DryRun {
		// If a package-specific env var like SCOOP is already configured, prefer it as prompt default.
		if rec.Name == "scoop" {
			if existing := os.Getenv("SCOOP"); existing != "" {
				defaultDir = config.ExpandPath(existing)
			}
		}
		chosen := ui.Input(fmt.Sprintf("Install directory for %s", rec.Name), defaultDir)
		return config.ExpandPath(chosen)
	}
	return defaultDir
}

// refreshProcessEnv exposes newly installed package bin paths & env vars to the
// current envctl process and re-detects package managers (e.g. after installing scoop).
func (e *Engine) refreshProcessEnv(inst *state.InstalledPackage) {
	if inst == nil {
		return
	}
	for k, v := range inst.Env {
		if k != "" && v != "" {
			_ = os.Setenv(k, v)
		}
	}
	if len(inst.BinPaths) > 0 {
		orig := os.Getenv("PATH")
		sep := string(os.PathListSeparator)
		parts := strings.Split(orig, sep)
		seen := map[string]bool{}
		for _, p := range parts {
			seen[strings.ToLower(filepath.Clean(p))] = true
		}
		var prepend []string
		for _, bp := range inst.BinPaths {
			if bp != "" && !seen[strings.ToLower(filepath.Clean(bp))] {
				prepend = append(prepend, bp)
			}
		}
		if len(prepend) > 0 {
			newPath := strings.Join(prepend, sep)
			if orig != "" {
				newPath += sep + orig
			}
			_ = os.Setenv("PATH", newPath)
		}
	}
	e.Platform.RefreshPkgManagers()
}

func (e *Engine) buildStateRecord(rec *recipe.Recipe, m recipe.Method, installDir, version string) *state.InstalledPackage {
	vars := e.templateVars(rec, m, installDir, version)

	var binPaths []string
	if len(m.BinSubdirs) > 0 && installDir != "" {
		for _, sub := range m.BinSubdirs {
			if sub == "." || sub == "" {
				binPaths = append(binPaths, installDir)
			} else if filepath.IsAbs(sub) {
				binPaths = append(binPaths, sub)
			} else {
				binPaths = append(binPaths, filepath.Join(installDir, sub))
			}
		}
	} else if installDir != "" && (m.Kind == "github_release" || m.Kind == "archive" || m.Kind == "source" || m.Kind == "detect") {
		if m.ExtractMode == "binary" {
			binPaths = append(binPaths, installDir)
		} else {
			binSub := filepath.Join(installDir, "bin")
			if st, err := os.Stat(binSub); err == nil && st.IsDir() {
				binPaths = append(binPaths, binSub)
			} else {
				binPaths = append(binPaths, installDir)
			}
		}
	}

	var libPaths []string
	if installDir != "" {
		for _, sub := range m.LibSubdirs {
			var p string
			if filepath.IsAbs(sub) {
				p = sub
			} else {
				p = filepath.Join(installDir, sub)
			}
			libPaths = append(libPaths, p)
		}
	}

	envMap := map[string]string{}
	for k, v := range m.Env {
		if rendered, err := e.renderTemplate(v, vars); err == nil {
			envMap[k] = config.ExpandPath(rendered)
		} else {
			envMap[k] = v
		}
	}

	hooks := map[string]string{}
	for sh, h := range m.InitHooks {
		if rendered, err := e.renderTemplate(h, vars); err == nil {
			hooks[sh] = rendered
		} else {
			hooks[sh] = h
		}
	}

	return &state.InstalledPackage{
		Name:       rec.Name,
		MethodID:   m.ID,
		MethodKind: m.Kind,
		PkgManager: m.PkgManager,
		PkgName:    m.Package,
		Version:    version,
		InstallDir: installDir,
		BinPaths:   binPaths,
		LibPaths:   libPaths,
		Env:        envMap,
		InitHooks:  hooks,
	}
}

func (e *Engine) runPostInstall(rec *recipe.Recipe, m recipe.Method, installDir string, dryRun bool) error {
	if len(m.PostInstall) == 0 {
		return nil
	}
	vars := e.templateVars(rec, m, installDir, "")
	env := map[string]string{}
	for k, v := range e.mirrorEnvMap() {
		env[k] = v
	}
	if installDir != "" {
		extraPaths := []string{filepath.Join(installDir, "bin"), installDir}
		if orig := os.Getenv("PATH"); orig != "" {
			extraPaths = append(extraPaths, orig)
		}
		env["PATH"] = strings.Join(extraPaths, string(os.PathListSeparator))
	}
	for _, cmdTmpl := range m.PostInstall {
		rendered, err := e.renderTemplate(cmdTmpl, vars)
		if err != nil {
			return err
		}
		rendered = strings.TrimSpace(rendered)
		if rendered == "" {
			continue
		}
		if err := RunShell(rendered, env, dryRun); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) detectVersion(rec *recipe.Recipe, binPaths []string) string {
	if rec.VersionCmd == "" {
		return ""
	}
	origPath := os.Getenv("PATH")
	if len(binPaths) > 0 {
		newPath := strings.Join(binPaths, string(os.PathListSeparator)) + string(os.PathListSeparator) + origPath
		_ = os.Setenv("PATH", newPath)
		defer os.Setenv("PATH", origPath)
	}
	return CaptureCommand(rec.VersionCmd)
}

func (e *Engine) templateVars(rec *recipe.Recipe, m recipe.Method, installDir, version string) map[string]any {
	return map[string]any{
		"Name":       rec.Name,
		"InstallDir": installDir,
		"RootOptDir": e.Config.InstallDir,
		"BinDir":     e.Config.BinDir,
		"Home":       e.Platform.HomeDir,
		"OS":         e.Platform.OS,
		"OSTitle":    e.Platform.OSAlias("title"),
		"OSMacOS":    e.Platform.OSAlias("macos"),
		"Arch":       e.Platform.Arch,
		"ArchGNU":    e.Platform.ArchAlias("gnu"),
		"ArchX64":    e.Platform.ArchAlias("x64"),
		"Distro":     e.Platform.Distro,
		"Version":    version,
		"Tag":        version,
		"Mirrors":    e.Config.Mirrors,
		"RepoRoot":   e.Config.RepoRoot,
	}
}

func (e *Engine) renderTemplate(tmplStr string, vars map[string]any) (string, error) {
	t, err := template.New("t").Parse(tmplStr)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, vars); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func (e *Engine) mirrorEnvMap() map[string]string {
	if !e.Config.Mirrors.Enabled {
		return nil
	}
	env := map[string]string{}
	if e.Config.Mirrors.RustupDistServer != "" {
		env["RUSTUP_DIST_SERVER"] = e.Config.Mirrors.RustupDistServer
	}
	if e.Config.Mirrors.RustupUpdateRoot != "" {
		env["RUSTUP_UPDATE_ROOT"] = e.Config.Mirrors.RustupUpdateRoot
	}
	if e.Config.Mirrors.GoProxy != "" {
		env["GOPROXY"] = e.Config.Mirrors.GoProxy
	}
	if e.Config.Mirrors.HFEndpoint != "" {
		env["HF_ENDPOINT"] = e.Config.Mirrors.HFEndpoint
	}
	return env
}

func (e *Engine) applyGitHubProxy(url string) string {
	if !e.Config.Mirrors.Enabled || e.Config.Mirrors.GitHubProxy == "" {
		return url
	}
	if strings.HasPrefix(url, "https://github.com/") || strings.HasPrefix(url, "https://raw.githubusercontent.com/") {
		proxy := strings.TrimRight(e.Config.Mirrors.GitHubProxy, "/") + "/"
		return proxy + url
	}
	return url
}

func (e *Engine) installFileMaybeSudo(src, dst string, mode os.FileMode) error {
	if !e.Platform.NeedsSudo(dst) {
		return copyFile(src, dst, mode)
	}
	ui.Info("Elevated permission required to install to %s", dst)
	if err := e.PkgMgr.runCmd([]string{"sudo", "mkdir", "-p", filepath.Dir(dst)}, false); err != nil {
		return err
	}
	return e.PkgMgr.runCmd([]string{"sudo", "install", "-m", fmt.Sprintf("%o", mode), src, dst}, false)
}

func (e *Engine) replaceDirMaybeSudo(srcDir, dstDir string) error {
	if !e.Platform.NeedsSudo(dstDir) {
		if err := os.MkdirAll(filepath.Dir(dstDir), 0o755); err != nil {
			return err
		}
		backup := dstDir + ".envctl-old"
		_ = os.RemoveAll(backup)
		hadOld := false
		if _, err := os.Stat(dstDir); err == nil {
			if err := os.Rename(dstDir, backup); err == nil {
				hadOld = true
			}
		}
		if err := moveOrCopyDir(srcDir, dstDir); err != nil {
			if hadOld {
				_ = os.Rename(backup, dstDir)
			}
			return err
		}
		if hadOld {
			_ = os.RemoveAll(backup)
		}
		return nil
	}

	ui.Info("Elevated permission required to update %s", dstDir)
	script := fmt.Sprintf("sudo mkdir -p %q && sudo rm -rf %q && sudo cp -a %q %q",
		filepath.Dir(dstDir), dstDir, srcDir, dstDir)
	return RunShell(script, nil, false)
}

func (e *Engine) removePathMaybeSudo(p string) error {
	if !e.Platform.NeedsSudo(p) {
		return os.RemoveAll(p)
	}
	return e.PkgMgr.runCmd([]string{"sudo", "rm", "-rf", p}, false)
}

func moveOrCopyDir(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	// Cross-device fallback: recursive copy.
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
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
		if info.Mode()&os.ModeSymlink != 0 {
			linkTarget, err := os.Readlink(path)
			if err != nil {
				return err
			}
			_ = os.Remove(target)
			return os.Symlink(linkTarget, target)
		}
		if d.IsDir() {
			return os.MkdirAll(target, info.Mode()&0o777|0o755)
		}
		return copyFile(path, target, info.Mode()&0o777)
	})
}

// ExpandDetectPaths expands ~, env vars, and globs and returns unique existing paths.
func ExpandDetectPaths(patterns []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, raw := range patterns {
		exp := config.ExpandPath(raw)
		matches, err := filepath.Glob(exp)
		if err != nil || len(matches) == 0 {
			if _, statErr := os.Stat(exp); statErr == nil && !seen[exp] {
				seen[exp] = true
				out = append(out, exp)
			}
			continue
		}
		for _, m := range matches {
			if !seen[m] {
				seen[m] = true
				out = append(out, m)
			}
		}
	}
	return out
}

func lookupPlatformMap(m map[string]string, p *platform.Info) string {
	if v := m[p.OS+"/"+p.Arch]; v != "" {
		return v
	}
	if v := m[p.OS]; v != "" {
		return v
	}
	return m["default"]
}

func normalizeVer(v string) string {
	return strings.TrimPrefix(strings.TrimSpace(v), "v")
}

func valueOrDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

// LookPathWithExtras checks exec.LookPath and optional extra dirs.
func LookPathWithExtras(bin string, extras []string) string {
	if bin == "" {
		return ""
	}
	if p, err := exec.LookPath(bin); err == nil {
		return p
	}
	ext := ""
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(bin), ".exe") {
		ext = ".exe"
	}
	for _, dir := range extras {
		cand := filepath.Join(dir, bin+ext)
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	return ""
}
