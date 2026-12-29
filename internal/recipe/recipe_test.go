package recipe

import (
	"path/filepath"
	"testing"

	"github.com/azeral/envctl/internal/config"
	"github.com/azeral/envctl/internal/platform"
)

func TestLoadAllRepoRecipes(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	reg, err := LoadAll(repoRoot)
	if err != nil {
		t.Fatalf("LoadAll failed: %v", err)
	}
	if len(reg.Recipes) < 15 {
		t.Fatalf("expected at least 15 recipes, got %d", len(reg.Recipes))
	}

	// Verify fish multi-method matching on Ubuntu.
	fish, err := reg.Get("fish")
	if err != nil {
		t.Fatal(err)
	}
	ubuntu := &platform.Info{
		OS:          "linux",
		Arch:        "amd64",
		Distro:      "ubuntu",
		DistroLike:  "debian",
		PkgManagers: []string{"apt"},
	}
	cfg := config.DefaultConfig(repoRoot)
	compat := fish.CompatibleMethods(ubuntu, cfg, "apt-ppa")
	if len(compat) < 4 {
		t.Fatalf("expected >=4 compatible fish methods on Ubuntu (apt-ppa, apt, github-release, source), got %d", len(compat))
	}
	if compat[0].ID != "apt-ppa" {
		t.Fatalf("expected top method to be apt-ppa, got %s", compat[0].ID)
	}

	// Verify neovim methods on Windows with scoop & winget.
	nvim, err := reg.Get("neovim")
	if err != nil {
		t.Fatal(err)
	}
	win := &platform.Info{
		OS:          "windows",
		Arch:        "amd64",
		Distro:      "windows",
		PkgManagers: []string{"scoop", "winget"},
	}
	winCompat := nvim.CompatibleMethods(win, cfg, "")
	if len(winCompat) < 3 {
		t.Fatalf("expected >=3 compatible neovim methods on Windows, got %d", len(winCompat))
	}
}

func TestResolveOrderDependenciesAndCycles(t *testing.T) {
	reg := &Registry{
		Recipes: map[string]*Recipe{
			"a": {Name: "a", Depends: []string{"b"}},
			"b": {Name: "b", Depends: []string{"c"}},
			"c": {Name: "c"},
		},
	}
	ordered, err := reg.ResolveOrder([]string{"a"})
	if err != nil {
		t.Fatalf("ResolveOrder failed: %v", err)
	}
	if len(ordered) != 3 || ordered[0].Name != "c" || ordered[1].Name != "b" || ordered[2].Name != "a" {
		t.Fatalf("unexpected dependency order: %v", ordered)
	}

	reg.Recipes["c"].Depends = []string{"a"}
	if _, err := reg.ResolveOrder([]string{"a"}); err == nil {
		t.Fatal("expected cycle error, got nil")
	}
}
