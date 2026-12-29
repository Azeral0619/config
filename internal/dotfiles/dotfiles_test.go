package dotfiles

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/azeral/envctl/internal/config"
	"github.com/azeral/envctl/internal/platform"
	"github.com/azeral/envctl/internal/state"
)

func TestHybridDotfilesApplyStatusBackupAndCapture(t *testing.T) {
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(filepath.Join(repo, "configs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}

	// Prepare repo files: one symlink, one template, one copy.
	if err := os.WriteFile(filepath.Join(repo, "configs", "static.conf"), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "configs", "app.tmpl"), []byte("mirror={{ .Mirrors.Enabled }} user={{ .User.Name }}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "configs", "copied.conf"), []byte("orig"), 0o644); err != nil {
		t.Fatal(err)
	}

	manifest := `entries:
  - name: static
    source: configs/static.conf
    mode: symlink
    target:
      default: ` + filepath.Join(home, "static.conf") + `
  - name: app
    source: configs/app.tmpl
    mode: template
    target:
      default: ` + filepath.Join(home, "app.conf") + `
  - name: copied
    source: configs/copied.conf
    mode: copy
    target:
      default: ` + filepath.Join(home, "copied.conf") + `
`
	if err := os.WriteFile(filepath.Join(repo, "configs", "manifest.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	// Pre-populate an unmanaged file at static.conf to verify automatic backup.
	if err := os.WriteFile(filepath.Join(home, "static.conf"), []byte("pre-existing"), 0o644); err != nil {
		t.Fatal(err)
	}

	p := &platform.Info{
		OS:        "linux",
		Arch:      "amd64",
		HomeDir:   home,
		ConfigDir: filepath.Join(home, ".config"),
		StateDir:  filepath.Join(home, ".local", "state"),
	}
	cfg := config.DefaultConfig(repo)
	cfg.Mirrors.Enabled = true
	cfg.User.Name = "tester"

	st, _ := state.Load(filepath.Join(home, ".local", "state", "envctl", "state.json"))
	mgr, err := NewManager(p, cfg, st)
	if err != nil {
		t.Fatal(err)
	}

	if err := mgr.Apply(nil, false); err != nil {
		t.Fatalf("Apply failed: %v", err)
	}

	// Verify template rendering.
	rendered, err := os.ReadFile(filepath.Join(home, "app.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if string(rendered) != "mirror=true user=tester" {
		t.Fatalf("unexpected rendered template: %q", string(rendered))
	}

	// Verify all 3 entries report OK.
	for _, it := range mgr.Status(nil) {
		if it.State != "OK" {
			t.Fatalf("expected %s OK, got %s (%s)", it.Name, it.State, it.Detail)
		}
	}

	// Verify pre-existing static.conf was backed up.
	backups, _ := filepath.Glob(filepath.Join(p.StateDir, "envctl", "backups", "*", "*static.conf"))
	if len(backups) == 0 {
		t.Fatal("expected backup file for pre-existing static.conf")
	}

	// Modify copied.conf locally -> status should show DRIFTED -> Capture should sync back to repo.
	if err := os.WriteFile(filepath.Join(home, "copied.conf"), []byte("edited-locally"), 0o644); err != nil {
		t.Fatal(err)
	}
	statuses := mgr.Status([]string{"copied"})
	if len(statuses) != 1 || statuses[0].State != "DRIFTED" {
		t.Fatalf("expected copied to be DRIFTED, got %+v", statuses)
	}
	if err := mgr.Capture([]string{"copied"}, false); err != nil {
		t.Fatalf("Capture failed: %v", err)
	}
	repoCopied, err := os.ReadFile(filepath.Join(repo, "configs", "copied.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(repoCopied)) != "edited-locally" {
		t.Fatalf("expected repo copied.conf to contain edited-locally, got %q", string(repoCopied))
	}
}

func TestSymlinkFallbackToCopyStatus(t *testing.T) {
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(filepath.Join(repo, "configs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "configs", "nvim.lua"), []byte("return {}"), 0o644); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(home, "nvim.lua")
	if err := os.WriteFile(target, []byte("return {}"), 0o644); err != nil {
		t.Fatal(err)
	}

	manifest := `entries:
  - name: nvim
    source: configs/nvim.lua
    mode: symlink
    target:
      default: ` + target + `
`
	if err := os.WriteFile(filepath.Join(repo, "configs", "manifest.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	p := &platform.Info{
		OS:        "windows",
		Arch:      "amd64",
		HomeDir:   home,
		ConfigDir: filepath.Join(home, "AppData", "Roaming"),
		StateDir:  filepath.Join(home, "AppData", "Local", "state"),
	}
	cfg := config.DefaultConfig(repo)
	st, _ := state.Load(filepath.Join(p.StateDir, "envctl", "state.json"))
	// Simulate Windows symlink fallback recorded in state as copy.
	st.Configs["nvim"] = &state.DeployedConfig{
		Name:   "nvim",
		Source: "configs/nvim.lua",
		Target: target,
		Mode:   "copy",
	}

	mgr, err := NewManager(p, cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	statuses := mgr.Status([]string{"nvim"})
	if len(statuses) != 1 || statuses[0].State != "OK" || statuses[0].Mode != "copy" {
		t.Fatalf("expected symlink fallback status OK (mode=copy), got %+v", statuses)
	}
}
