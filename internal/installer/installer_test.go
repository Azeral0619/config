package installer

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/azeral/envctl/internal/config"
	"github.com/azeral/envctl/internal/platform"
	"github.com/azeral/envctl/internal/recipe"
	"github.com/azeral/envctl/internal/state"
	"github.com/azeral/envctl/internal/ui"
)

func TestDryRunUpdateDispatchesToRecordedMethod(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	reg, err := recipe.LoadAll(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	p := &platform.Info{
		OS:          "linux",
		Arch:        "amd64",
		Distro:      "ubuntu",
		DistroLike:  "debian",
		PkgManagers: []string{"apt"},
		HasSudo:     true,
	}
	cfg := config.DefaultConfig(repoRoot)
	st := &state.State{
		Path:    filepath.Join(t.TempDir(), "state.json"),
		Version: 1,
		Packages: map[string]*state.InstalledPackage{
			"fish": {
				Name:       "fish",
				MethodID:   "apt-ppa",
				MethodKind: "pkg",
				PkgManager: "apt",
				PkgName:    "fish",
			},
			"cuda": {
				Name:       "cuda",
				MethodID:   "detect",
				MethodKind: "detect",
				InstallDir: "/usr/local/cuda",
			},
		},
		Configs: map[string]*state.DeployedConfig{},
	}

	var out bytes.Buffer
	origOut := ui.Global.Out
	ui.Global.Out = &out
	defer func() { ui.Global.Out = origOut }()

	eng := NewEngine(p, cfg, st, reg)
	if err := eng.Update("fish", Options{DryRun: true}); err != nil {
		t.Fatalf("dry-run update fish failed: %v", err)
	}
	if !strings.Contains(out.String(), "apt-get install --only-upgrade -y fish") {
		t.Fatalf("expected apt upgrade command for fish, got:\n%s", out.String())
	}

	out.Reset()
	if err := eng.Update("cuda", Options{DryRun: true}); err != nil {
		t.Fatalf("dry-run update cuda failed: %v", err)
	}
	if !strings.Contains(out.String(), "externally managed") && !strings.Contains(out.String(), "detect") {
		t.Fatalf("expected detect skip message for cuda, got:\n%s", out.String())
	}
}

func TestFindBinaryInDirStandaloneFallback(t *testing.T) {
	dir := t.TempDir()
	rawBin := filepath.Join(dir, "tealdeer-linux-x86_64-musl")
	if err := os.WriteFile(rawBin, []byte("ELF"), 0o755); err != nil {
		t.Fatal(err)
	}

	got, err := FindBinaryInDir(dir, "tldr")
	if err != nil {
		t.Fatalf("FindBinaryInDir failed for standalone binary: %v", err)
	}
	if got != rawBin {
		t.Fatalf("got %q, want %q", got, rawBin)
	}
}

func TestResolveInstallDirPromptDir(t *testing.T) {
	p := &platform.Info{OS: "windows", Arch: "amd64", HomeDir: "/home/tester"}
	cfg := config.DefaultConfig(t.TempDir())
	st := &state.State{Packages: map[string]*state.InstalledPackage{}, Configs: map[string]*state.DeployedConfig{}}
	eng := NewEngine(p, cfg, st, &recipe.Registry{})

	origIn := ui.Global.In
	origOut := ui.Global.Out
	origYes := ui.Global.Yes
	ui.Global.In = strings.NewReader("D:/Programs/Scoop\n")
	ui.Global.Out = &bytes.Buffer{}
	ui.Global.Yes = false
	defer func() {
		ui.Global.In = origIn
		ui.Global.Out = origOut
		ui.Global.Yes = origYes
	}()

	rec := &recipe.Recipe{Name: "scoop"}
	m := recipe.Method{ID: "scoop-installer", Kind: "script", PromptDir: true, InstallDir: "{{.Home}}/scoop"}
	got := eng.resolveInstallDir(rec, m, Options{})
	want := filepath.Clean("D:/Programs/Scoop")
	if got != want {
		t.Fatalf("resolveInstallDir with PromptDir = %q, want %q", got, want)
	}
}
