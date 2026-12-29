package cli

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/azeral/envctl/internal/config"
	"github.com/azeral/envctl/internal/dotfiles"
	"github.com/azeral/envctl/internal/installer"
	"github.com/azeral/envctl/internal/platform"
	"github.com/azeral/envctl/internal/recipe"
	"github.com/azeral/envctl/internal/shellenv"
	"github.com/azeral/envctl/internal/state"
	"github.com/azeral/envctl/internal/ui"
	"gopkg.in/yaml.v3"
)

const Version = "0.1.0"

// App holds loaded runtime context shared across subcommands.
type App struct {
	Platform *platform.Info
	Config   *config.Config
	State    *state.State
	Registry *recipe.Registry
	Engine   *installer.Engine
	Dotfiles *dotfiles.Manager
	ShellEnv *shellenv.Manager
	DryRun   bool
}

type globalFlags struct {
	repo    string
	profile string
	mirrors string // "", "true", "false"
	yes     bool
	dryRun  bool
	verbose bool
	noColor bool
}

// Run parses arguments and executes the requested subcommand.
func Run(args []string) int {
	gf, rest := extractGlobalFlags(args)
	ui.Global.Yes = gf.yes
	ui.Global.DryRun = gf.dryRun
	ui.Global.Verbose = gf.verbose
	ui.Global.NoColor = gf.noColor

	if len(rest) == 0 || rest[0] == "help" || rest[0] == "-h" || rest[0] == "--help" {
		printUsage()
		return 0
	}
	if rest[0] == "version" || rest[0] == "--version" {
		fmt.Fprintf(ui.Global.Out, "envctl v%s\n", Version)
		return 0
	}

	app, err := loadApp(gf)
	if err != nil {
		ui.Error("%v", err)
		return 1
	}

	cmd := rest[0]
	cmdArgs := rest[1:]

	var runErr error
	switch cmd {
	case "apply":
		runErr = app.cmdApply(cmdArgs, gf.profile)
	case "install", "add":
		runErr = app.cmdInstall(cmdArgs)
	case "update", "upgrade":
		runErr = app.cmdUpdate(cmdArgs)
	case "uninstall", "remove":
		runErr = app.cmdUninstall(cmdArgs)
	case "adopt":
		runErr = app.cmdAdopt(cmdArgs)
	case "list", "ls":
		runErr = app.cmdList(cmdArgs)
	case "status":
		runErr = app.cmdStatus()
	case "config", "cfg":
		runErr = app.cmdConfig(cmdArgs)
	case "env":
		runErr = app.cmdEnv(cmdArgs)
	case "profile", "profiles":
		runErr = app.cmdProfile(cmdArgs)
	case "doctor":
		runErr = app.cmdDoctor()
	case "init-local":
		runErr = app.cmdInitLocal()
	default:
		ui.Error("Unknown command %q", cmd)
		printUsage()
		return 1
	}

	if runErr != nil {
		ui.Error("%v", runErr)
		return 1
	}
	return 0
}

func loadApp(gf globalFlags) (*App, error) {
	repoRoot, err := config.FindRepoRoot(gf.repo)
	if err != nil {
		return nil, err
	}
	p := platform.Detect()
	cfg, err := config.Load(repoRoot)
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(gf.mirrors) {
	case "true", "1", "on", "yes":
		cfg.Mirrors.Enabled = true
	case "false", "0", "off", "no":
		cfg.Mirrors.Enabled = false
	}

	st, err := state.Load(state.DefaultStatePath(p))
	if err != nil {
		return nil, err
	}
	reg, err := recipe.LoadAll(repoRoot)
	if err != nil {
		return nil, err
	}
	dm, err := dotfiles.NewManager(p, cfg, st)
	if err != nil {
		return nil, err
	}
	eng := installer.NewEngine(p, cfg, st, reg)
	se := shellenv.NewManager(p, cfg, st)

	return &App{
		Platform: p,
		Config:   cfg,
		State:    st,
		Registry: reg,
		Engine:   eng,
		Dotfiles: dm,
		ShellEnv: se,
		DryRun:   gf.dryRun,
	}, nil
}

func (a *App) cmdApply(args []string, globalProfile string) error {
	fs := flag.NewFlagSet("apply", flag.ContinueOnError)
	profName := fs.String("profile", globalProfile, "Profile to apply (default from envctl.yaml)")
	choose := fs.Bool("choose", false, "Interactively choose install method for each package")
	skipPkgs := fs.Bool("skip-packages", false, "Skip package installation")
	skipCfgs := fs.Bool("skip-configs", false, "Skip dotfile deployment")
	if err := parseFlexible(fs, args); err != nil {
		return err
	}

	name := *profName
	if name == "" {
		name = a.Config.DefaultProfile
	}
	prof, err := a.Config.LoadProfile(name)
	if err != nil {
		return err
	}

	ui.Step("Applying profile %q — %s", prof.Name, prof.Description)
	if prof.MirrorsEnabled != nil {
		a.Config.Mirrors.Enabled = *prof.MirrorsEnabled
	}
	for k, v := range prof.PackageMethods {
		if _, exists := a.Config.PackageMethods[k]; !exists {
			a.Config.PackageMethods[k] = v
		}
	}

	if !*skipPkgs && len(prof.Packages) > 0 {
		ordered, err := a.Registry.ResolveOrder(prof.Packages)
		if err != nil {
			return err
		}
		for _, rec := range ordered {
			if _, ok := a.State.Packages[rec.Name]; ok {
				ui.Info("Package %s already tracked (skipping; use `envctl update %s` to upgrade)", rec.Name, rec.Name)
				continue
			}
			// Skip recipes that have no compatible methods on this OS (e.g., fish on Windows).
			compat := rec.CompatibleMethods(a.Platform, a.Config, a.Config.PackageMethods[rec.Name])
			if len(compat) == 0 {
				ui.Warn("Skipping %s: no compatible install method on %s/%s", rec.Name, a.Platform.OS, a.Platform.Arch)
				continue
			}
			if _, err := a.Engine.Install(rec, installer.Options{
				Choose: *choose,
				DryRun: a.DryRun,
			}); err != nil {
				ui.Warn("Package %s failed: %v (continuing profile apply)", rec.Name, err)
			}
		}
	}

	if !*skipCfgs {
		ui.Step("Deploying dotfiles")
		if err := a.Dotfiles.Apply(prof.Configs, a.DryRun); err != nil {
			return err
		}
	}

	ui.Step("Syncing shell environment")
	if err := a.ShellEnv.Sync(a.DryRun); err != nil {
		return err
	}

	if !a.DryRun {
		a.State.Profile = prof.Name
		_ = a.State.Save()
	}
	ui.Success("Profile %q applied successfully!", prof.Name)
	return nil
}

func (a *App) cmdInstall(args []string) error {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	method := fs.String("method", "", "Explicit install method ID (e.g. apt-ppa, github-release, source)")
	choose := fs.Bool("choose", false, "Prompt to choose among compatible methods")
	dir := fs.String("dir", "", "Override installation directory")
	force := fs.Bool("force", false, "Force reinstall even if already tracked")
	withConfig := fs.Bool("with-config", true, "Deploy associated dotfiles after install")
	if err := parseFlexible(fs, args); err != nil {
		return err
	}
	pkgs := fs.Args()
	if len(pkgs) == 0 {
		return fmt.Errorf("usage: envctl install <pkg...> [--method <id>] [--choose] [--dir <path>]")
	}

	ordered, err := a.Registry.ResolveOrder(pkgs)
	if err != nil {
		return err
	}

	var cfgsToApply []string
	for _, rec := range ordered {
		mID := ""
		// Apply --method only to explicitly requested packages (not transitive deps).
		if len(pkgs) == 1 && rec.Name == pkgs[0] {
			mID = *method
		}
		if _, ok := a.State.Packages[rec.Name]; ok && !*force && mID == "" {
			ui.Info("%s is already installed via %s (use --force or `envctl update %s`)",
				rec.Name, a.State.Packages[rec.Name].MethodID, rec.Name)
			continue
		}
		if _, err := a.Engine.Install(rec, installer.Options{
			MethodID:   mID,
			Choose:     *choose,
			InstallDir: *dir,
			Force:      *force,
			DryRun:     a.DryRun,
		}); err != nil {
			return err
		}
		if *withConfig {
			cfgsToApply = append(cfgsToApply, rec.Configs...)
		}
	}

	if len(cfgsToApply) > 0 {
		if err := a.Dotfiles.Apply(cfgsToApply, a.DryRun); err != nil {
			ui.Warn("Config apply warning: %v", err)
		}
	}
	return a.ShellEnv.Sync(a.DryRun)
}

func (a *App) cmdUpdate(args []string) error {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	all := fs.Bool("all", false, "Update all tracked packages")
	force := fs.Bool("force", false, "Force re-download/rebuild even if version matches")
	if err := parseFlexible(fs, args); err != nil {
		return err
	}

	targets := fs.Args()
	if *all || len(targets) == 0 {
		targets = a.State.SortedPackageNames()
	}
	if len(targets) == 0 {
		ui.Warn("No tracked packages to update. Run `envctl adopt` or `envctl install <pkg>` first.")
		return nil
	}

	var failed []string
	for _, name := range targets {
		if err := a.Engine.Update(name, installer.Options{
			Force:  *force,
			DryRun: a.DryRun,
		}); err != nil {
			ui.Error("Update %s failed: %v", name, err)
			failed = append(failed, name)
		}
	}

	if err := a.ShellEnv.Sync(a.DryRun); err != nil {
		ui.Warn("Shell env sync warning: %v", err)
	}
	if len(failed) > 0 {
		return fmt.Errorf("failed to update: %s", strings.Join(failed, ", "))
	}
	return nil
}

func (a *App) cmdUninstall(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: envctl uninstall <pkg...>")
	}
	for _, name := range args {
		if err := a.Engine.Uninstall(name, a.DryRun); err != nil {
			return err
		}
	}
	return a.ShellEnv.Sync(a.DryRun)
}

func (a *App) cmdAdopt(args []string) error {
	ui.Step("Scanning local machine for existing installations...")
	adopted, err := a.Engine.Adopt(args, a.DryRun)
	if err != nil {
		return err
	}
	if len(adopted) == 0 {
		ui.Info("No new untracked installations detected.")
		return nil
	}
	ui.Info("Adopted %d package(s) into local state.", len(adopted))
	return a.ShellEnv.Sync(a.DryRun)
}

func (a *App) cmdList(args []string) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	showMethods := fs.Bool("methods", false, "Show compatible install methods for this OS")
	if err := parseFlexible(fs, args); err != nil {
		return err
	}

	headers := []string{"PACKAGE", "CATEGORY", "STATUS", "METHOD", "METHODS ON THIS HOST"}
	if !*showMethods {
		headers = []string{"PACKAGE", "CATEGORY", "STATUS", "RECORDED METHOD", "DESCRIPTION"}
	}

	var rows [][]string
	for _, name := range a.Registry.Names() {
		rec := a.Registry.Recipes[name]
		status := "available"
		recorded := "-"
		if inst, ok := a.State.Packages[name]; ok {
			status = "installed"
			recorded = inst.MethodID
		}
		compat := rec.CompatibleMethods(a.Platform, a.Config, a.Config.PackageMethods[name])
		if len(compat) == 0 && status != "installed" {
			status = "n/a"
		}

		if *showMethods {
			var mids []string
			for _, m := range compat {
				mids = append(mids, fmt.Sprintf("%s(%s)", m.ID, m.Kind))
			}
			rows = append(rows, []string{rec.Name, rec.Category, status, recorded, strings.Join(mids, ", ")})
		} else {
			rows = append(rows, []string{rec.Name, rec.Category, status, recorded, rec.Description})
		}
	}
	ui.PrintTable(headers, rows)
	return nil
}

func (a *App) cmdStatus() error {
	ui.Step("Platform & Configuration")
	fmt.Fprintf(ui.Global.Out, "  Repo:         %s\n", a.Config.RepoRoot)
	fmt.Fprintf(ui.Global.Out, "  State:        %s\n", a.State.Path)
	fmt.Fprintf(ui.Global.Out, "  OS / Arch:    %s / %s (%s %s)\n", a.Platform.OS, a.Platform.Arch, a.Platform.Distro, a.Platform.DistroVersion)
	fmt.Fprintf(ui.Global.Out, "  Pkg Managers: %s\n", strings.Join(a.Platform.PkgManagers, ", "))
	fmt.Fprintf(ui.Global.Out, "  Shells:       %s\n", strings.Join(a.ShellEnv.TargetShells(), ", "))
	fmt.Fprintf(ui.Global.Out, "  Mirrors:      enabled=%v\n", a.Config.Mirrors.Enabled)
	if a.State.Profile != "" {
		fmt.Fprintf(ui.Global.Out, "  Profile:      %s\n", a.State.Profile)
	}

	fmt.Fprintln(ui.Global.Out)
	ui.Step("Tracked Packages (%d)", len(a.State.Packages))
	if len(a.State.Packages) == 0 {
		ui.Info("None yet. Run `envctl adopt` to register existing tools or `envctl apply` to install.")
	} else {
		var rows [][]string
		for _, name := range a.State.SortedPackageNames() {
			p := a.State.Packages[name]
			ver := p.Version
			if len(ver) > 36 {
				ver = ver[:33] + "..."
			}
			loc := p.InstallDir
			if loc == "" && p.PkgManager != "" {
				loc = p.PkgManager + ":" + p.PkgName
			}
			rows = append(rows, []string{p.Name, p.MethodID, p.MethodKind, ver, loc})
		}
		ui.PrintTable([]string{"NAME", "METHOD", "KIND", "VERSION", "LOCATION"}, rows)
	}

	fmt.Fprintln(ui.Global.Out)
	ui.Step("Dotfiles Status")
	return a.printConfigStatus(nil)
}

func (a *App) cmdConfig(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: envctl config <apply|status|capture|add> [args...]")
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "apply":
		return a.Dotfiles.Apply(rest, a.DryRun)
	case "status", "diff":
		return a.printConfigStatus(rest)
	case "capture":
		return a.Dotfiles.Capture(rest, a.DryRun)
	case "add", "import":
		fs := flag.NewFlagSet("config add", flag.ContinueOnError)
		name := fs.String("name", "", "Config entry name")
		mode := fs.String("mode", "symlink", "Deployment mode: symlink | copy")
		if err := parseFlexible(fs, rest); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return fmt.Errorf("usage: envctl config add <local-path> [--name <n>] [--mode symlink|copy]")
		}
		return a.Dotfiles.ImportNew(fs.Arg(0), *name, *mode, a.DryRun)
	default:
		return fmt.Errorf("unknown config subcommand %q (expected apply|status|capture|add)", sub)
	}
}

func (a *App) printConfigStatus(names []string) error {
	items := a.Dotfiles.Status(names)
	var rows [][]string
	for _, it := range items {
		rows = append(rows, []string{it.Name, it.Mode, it.State, it.Target, it.Detail})
	}
	ui.PrintTable([]string{"CONFIG", "MODE", "STATE", "TARGET", "DETAIL"}, rows)
	return nil
}

func (a *App) cmdEnv(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: envctl env <sync|show> [--shell fish|bash|powershell]")
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "sync":
		return a.ShellEnv.Sync(a.DryRun)
	case "show", "preview":
		fs := flag.NewFlagSet("env show", flag.ContinueOnError)
		sh := fs.String("shell", "", "Shell format: fish | bash | powershell")
		if err := parseFlexible(fs, rest); err != nil {
			return err
		}
		entries := a.ShellEnv.CollectEntries()
		target := *sh
		if target == "" {
			if a.Platform.OS == "windows" {
				target = "powershell"
			} else if a.Platform.HasShell("fish") {
				target = "fish"
			} else {
				target = "bash"
			}
		}
		switch target {
		case "fish":
			fmt.Fprint(ui.Global.Out, a.ShellEnv.RenderFish(entries))
		case "powershell", "pwsh":
			fmt.Fprint(ui.Global.Out, a.ShellEnv.RenderPowerShell(entries))
		default:
			fmt.Fprint(ui.Global.Out, a.ShellEnv.RenderPosix(entries))
		}
		return nil
	default:
		return fmt.Errorf("unknown env subcommand %q (expected sync|show)", sub)
	}
}

func (a *App) cmdProfile(args []string) error {
	names, err := a.Config.ListProfiles()
	if err != nil {
		return err
	}
	var rows [][]string
	for _, n := range names {
		p, err := a.Config.LoadProfile(n)
		if err != nil {
			continue
		}
		rows = append(rows, []string{p.Name, p.Description, strings.Join(p.Packages, ", ")})
	}
	ui.PrintTable([]string{"PROFILE", "DESCRIPTION", "PACKAGES"}, rows)
	return nil
}

func (a *App) cmdDoctor() error {
	ui.Step("Running envctl doctor")
	issues := 0

	// 1. Check essential commands.
	for _, tool := range []string{"git", "curl"} {
		if p, err := exec.LookPath(tool); err == nil {
			ui.Success("Found %s at %s", tool, p)
		} else {
			ui.Warn("Recommended tool %q not found in PATH", tool)
			issues++
		}
	}

	// 2. Check package managers.
	if len(a.Platform.PkgManagers) == 0 {
		ui.Warn("No package manager detected on this host")
		issues++
	} else {
		ui.Success("Package managers: %s", strings.Join(a.Platform.PkgManagers, ", "))
	}

	// 3. Check tracked packages exist.
	for _, name := range a.State.SortedPackageNames() {
		pkg := a.State.Packages[name]
		if pkg.InstallDir != "" {
			if _, err := os.Stat(pkg.InstallDir); err != nil {
				ui.Warn("Tracked package %s install_dir missing: %s", name, pkg.InstallDir)
				issues++
			}
		}
		if rec, err := a.Registry.Get(name); err == nil && rec.Binary != "" {
			if installer.LookPathWithExtras(rec.Binary, pkg.BinPaths) == "" {
				ui.Warn("Tracked package %s binary %q not found", name, rec.Binary)
				issues++
			}
		}
	}

	// 4. Check dotfile drift.
	for _, item := range a.Dotfiles.Status(nil) {
		if item.State != "OK" {
			ui.Warn("Dotfile %s is %s (%s)", item.Name, item.State, item.Detail)
			issues++
		}
	}

	if issues == 0 {
		ui.Success("All checks passed with 0 issues!")
	} else {
		ui.Info("Doctor finished with %d warning(s).", issues)
	}
	return nil
}

func (a *App) cmdInitLocal() error {
	ui.Step("Initializing machine-local config: %s", a.Config.LocalFile)
	name := ui.Input("Git user.name", a.Config.User.Name)
	email := ui.Input("Git user.email", a.Config.User.Email)
	proxy := ui.Input("Optional Git HTTP/SOCKS5 proxy (empty for none)", a.Config.User.GitProxy)
	mirrors := ui.Confirm("Enable China mirrors (USTC/TUNA/GoProxy/HF)?", a.Config.Mirrors.Enabled)
	profile := ui.Input("Default profile (base / dev / ml / windows)", a.Config.DefaultProfile)

	local := map[string]any{
		"default_profile": profile,
		"mirrors": map[string]any{
			"enabled": mirrors,
		},
		"user": map[string]any{
			"name":      name,
			"email":     email,
			"git_proxy": proxy,
		},
	}
	data, err := yaml.Marshal(local)
	if err != nil {
		return err
	}
	if a.DryRun {
		ui.DryRunLog("write %s:\n%s", a.Config.LocalFile, string(data))
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(a.Config.LocalFile), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(a.Config.LocalFile, data, 0o600); err != nil {
		return err
	}
	ui.Success("Saved machine-local configuration to %s", a.Config.LocalFile)
	return nil
}

// parseFlexible allows flags to appear both before and after positional arguments
// (e.g. `envctl install fish --method source` as well as `envctl install --method source fish`).
func parseFlexible(fs *flag.FlagSet, args []string) error {
	boolFlags := map[string]bool{}
	fs.VisitAll(func(f *flag.Flag) {
		type boolFlag interface{ IsBoolFlag() bool }
		if bf, ok := f.Value.(boolFlag); ok && bf.IsBoolFlag() {
			boolFlags[f.Name] = true
		}
	})

	var flagsPart, posPart []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			posPart = append(posPart, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			flagsPart = append(flagsPart, a)
			if !strings.Contains(a, "=") {
				name := strings.TrimLeft(a, "-")
				if !boolFlags[name] && i+1 < len(args) {
					i++
					flagsPart = append(flagsPart, args[i])
				}
			}
		} else {
			posPart = append(posPart, a)
		}
	}
	return fs.Parse(append(flagsPart, posPart...))
}

// extractGlobalFlags pulls recognized global flags from anywhere in args.
func extractGlobalFlags(args []string) (globalFlags, []string) {
	var gf globalFlags
	var rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-y" || a == "--yes":
			gf.yes = true
		case a == "--dry-run":
			gf.dryRun = true
		case a == "-v" || a == "--verbose":
			gf.verbose = true
		case a == "--no-color":
			gf.noColor = true
		case a == "--repo" && i+1 < len(args):
			i++
			gf.repo = args[i]
		case strings.HasPrefix(a, "--repo="):
			gf.repo = strings.TrimPrefix(a, "--repo=")
		case a == "--mirrors" && i+1 < len(args):
			i++
			gf.mirrors = args[i]
		case strings.HasPrefix(a, "--mirrors="):
			gf.mirrors = strings.TrimPrefix(a, "--mirrors=")
		case a == "--cn":
			gf.mirrors = "true"
		default:
			rest = append(rest, a)
		}
	}
	return gf, rest
}

func printUsage() {
	fmt.Fprint(ui.Global.Out, `envctl — Cross-platform personal environment, package & dotfile manager

Usage:
  envctl [global flags] <command> [command flags] [args...]

Commands:
  apply          Apply a full profile (packages + dotfiles + shell env)
  install        Install one or more packages (supports --method, --choose, --dir)
  update         Update tracked packages using each package's local install method
  uninstall      Uninstall tracked packages and clean shell environment
  adopt          Detect already-installed tools on this host and track them
  list           List available software recipes (--methods for host methods)
  status         Show platform info, tracked packages, and dotfiles status
  config         Manage dotfiles: apply | status | capture | add <path>
  env            Manage shell env (fish/bash/zsh/powershell): sync | show
  profiles       List available profiles
  init-local     Interactively configure per-machine overrides (~/.config/envctl/local.yaml)
  doctor         Diagnose environment, tools, and config drift
  version        Print version

Global Flags:
  --repo <dir>         Path to config repository (auto-detected by default)
  --mirrors=true|false Toggle China mirrors (shortcut: --cn)
  --dry-run            Preview all changes without modifying the system
  -y, --yes            Non-interactive mode (accept defaults)
  -v, --verbose        Verbose output
  --no-color           Disable colored output
`)
}
