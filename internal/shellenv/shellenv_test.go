package shellenv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/azeral/envctl/internal/config"
	"github.com/azeral/envctl/internal/platform"
	"github.com/azeral/envctl/internal/state"
)

func TestRenderAndGuardedBlockIdempotency(t *testing.T) {
	tmp := t.TempDir()
	p := &platform.Info{
		OS:        "linux",
		Arch:      "amd64",
		HomeDir:   tmp,
		ConfigDir: filepath.Join(tmp, ".config"),
		StateDir:  filepath.Join(tmp, ".local", "state"),
		Shells:    []string{"fish", "bash", "zsh"},
	}
	cfg := config.DefaultConfig(tmp)
	cfg.BinDir = filepath.Join(tmp, ".local", "bin")
	cfg.Mirrors.Enabled = true

	st := &state.State{
		Version: 1,
		Packages: map[string]*state.InstalledPackage{
			"neovim": {
				Name:       "neovim",
				MethodID:   "github-release",
				MethodKind: "github_release",
				InstallDir: "/opt/nvim",
				BinPaths:   []string{"/opt/nvim/bin", "/usr/bin"}, // /usr/bin should be skipped
			},
			"cuda": {
				Name:       "cuda",
				MethodID:   "detect",
				MethodKind: "detect",
				InstallDir: "/usr/local/cuda",
				BinPaths:   []string{"/usr/local/cuda/bin"},
				LibPaths:   []string{"/usr/local/cuda/lib64"},
				Env:        map[string]string{"CUDA_HOME": "/usr/local/cuda"},
			},
		},
		Configs: map[string]*state.DeployedConfig{},
	}

	mgr := NewManager(p, cfg, st)
	entries := mgr.CollectEntries()

	fishOut := mgr.RenderFish(entries)
	if !strings.Contains(fishOut, "/opt/nvim/bin") {
		t.Fatalf("fish output missing /opt/nvim/bin:\n%s", fishOut)
	}
	if strings.Contains(fishOut, "'/usr/bin'") {
		t.Fatalf("fish output should not inject standard /usr/bin:\n%s", fishOut)
	}
	if !strings.Contains(fishOut, "set -gx CUDA_HOME '/usr/local/cuda'") {
		t.Fatalf("fish output missing CUDA_HOME:\n%s", fishOut)
	}
	if !strings.Contains(fishOut, "LD_LIBRARY_PATH") {
		t.Fatalf("fish output missing LD_LIBRARY_PATH:\n%s", fishOut)
	}

	psOut := mgr.RenderPowerShell(entries)
	if !strings.Contains(psOut, "$env:CUDA_HOME = '/usr/local/cuda'") {
		t.Fatalf("powershell output missing CUDA_HOME:\n%s", psOut)
	}
	if !strings.Contains(psOut, "user-profile.ps1") {
		t.Fatalf("powershell output missing user-profile.ps1 hook:\n%s", psOut)
	}

	// Verify Sync writes fish conf.d and injects guarded block into .bashrc idempotently.
	bashrc := filepath.Join(tmp, ".bashrc")
	if err := os.WriteFile(bashrc, []byte("# existing user bashrc\nexport FOO=bar\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Sync(false); err != nil {
		t.Fatalf("first Sync failed: %v", err)
	}
	if err := mgr.Sync(false); err != nil {
		t.Fatalf("second Sync failed: %v", err)
	}

	data, err := os.ReadFile(bashrc)
	if err != nil {
		t.Fatal(err)
	}
	content := string(data)
	if !strings.Contains(content, "export FOO=bar") {
		t.Fatal("existing user bashrc content was lost")
	}
	if strings.Count(content, blockStart) != 1 {
		t.Fatalf("expected exactly 1 guarded block, found %d:\n%s", strings.Count(content, blockStart), content)
	}
	if _, err := os.Stat(filepath.Join(tmp, ".config", "fish", "conf.d", "90-envctl.fish")); err != nil {
		t.Fatalf("expected fish env file to exist: %v", err)
	}
}
