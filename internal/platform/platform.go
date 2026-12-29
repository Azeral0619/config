package platform

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Info captures detected runtime environment details across Linux/macOS/Windows.
type Info struct {
	OS             string
	Arch           string
	Distro         string
	DistroLike     string
	DistroVersion  string
	DistroCodename string
	HomeDir        string
	ConfigDir      string
	StateDir       string
	CacheDir       string
	PkgManagers    []string
	Shells         []string
	IsRoot         bool
	HasSudo        bool
}

// Detect inspects the current machine and returns its platform info.
func Detect() *Info {
	home, _ := os.UserHomeDir()
	info := &Info{
		OS:      runtime.GOOS,
		Arch:    runtime.GOARCH,
		HomeDir: home,
		IsRoot:  os.Geteuid() == 0,
	}

	switch info.OS {
	case "linux":
		parseOSRelease(info)
		info.ConfigDir = envOrDefault("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
		info.StateDir = envOrDefault("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
		info.CacheDir = envOrDefault("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	case "darwin":
		info.Distro = "macos"
		info.DistroLike = "darwin"
		info.ConfigDir = envOrDefault("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
		info.StateDir = envOrDefault("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
		info.CacheDir = envOrDefault("XDG_CACHE_HOME", filepath.Join(home, "Library", "Caches"))
	case "windows":
		info.Distro = "windows"
		info.DistroLike = "windows"
		info.IsRoot = false
		appData := envOrDefault("APPDATA", filepath.Join(home, "AppData", "Roaming"))
		localAppData := envOrDefault("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
		info.ConfigDir = appData
		info.StateDir = filepath.Join(localAppData, "state")
		info.CacheDir = filepath.Join(localAppData, "cache")
	}

	if info.OS != "windows" {
		if _, err := exec.LookPath("sudo"); err == nil {
			info.HasSudo = true
		}
	}

	// Detect package managers
	info.RefreshPkgManagers()

	// Detect installed shells
	shellChecks := []struct {
		name string
		bins []string
	}{
		{"fish", []string{"fish"}},
		{"zsh", []string{"zsh"}},
		{"bash", []string{"bash"}},
		{"powershell", []string{"pwsh", "powershell"}},
	}
	for _, sc := range shellChecks {
		for _, b := range sc.bins {
			if _, err := exec.LookPath(b); err == nil {
				info.Shells = append(info.Shells, sc.name)
				break
			}
		}
	}

	return info
}

func parseOSRelease(info *Info) {
	f, err := os.Open("/etc/os-release")
	if err != nil {
		info.Distro = "linux"
		return
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.Trim(v, `"'`)
		switch k {
		case "ID":
			info.Distro = strings.ToLower(v)
		case "ID_LIKE":
			info.DistroLike = strings.ToLower(v)
		case "VERSION_ID":
			info.DistroVersion = v
		case "VERSION_CODENAME":
			info.DistroCodename = v
		}
	}
	if info.Distro == "" {
		info.Distro = "linux"
	}
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// RefreshPkgManagers re-scans PATH for available OS and language package managers.
// Call this after installing a package manager (e.g. scoop, cargo, go, node) mid-apply.
func (i *Info) RefreshPkgManagers() {
	pmChecks := []struct {
		name string
		bin  string
	}{
		{"apt", "apt-get"},
		{"dnf", "dnf"},
		{"yum", "yum"},
		{"pacman", "pacman"},
		{"zypper", "zypper"},
		{"brew", "brew"},
		{"snap", "snap"},
		{"flatpak", "flatpak"},
		{"winget", "winget"},
		{"scoop", "scoop"},
		{"choco", "choco"},
		{"cargo", "cargo"},
		{"go", "go"},
		{"npm", "npm"},
		{"pip", "pip3"},
		{"pip", "pip"},
	}
	pmSeen := map[string]bool{}
	var found []string
	for _, c := range pmChecks {
		if pmSeen[c.name] {
			continue
		}
		if _, err := exec.LookPath(c.bin); err == nil {
			pmSeen[c.name] = true
			found = append(found, c.name)
		}
	}
	i.PkgManagers = found
}

// HasPkgManager reports whether a package manager is installed on this host.
func (i *Info) HasPkgManager(name string) bool {
	for _, pm := range i.PkgManagers {
		if pm == name {
			return true
		}
	}
	return false
}

// HasShell reports whether a shell is available on this host.
func (i *Info) HasShell(name string) bool {
	for _, sh := range i.Shells {
		if sh == name {
			return true
		}
	}
	return false
}

// MatchesDistro checks if the current host matches a distro constraint
// (e.g., "ubuntu", "debian", "arch", "fedora").
func (i *Info) MatchesDistro(target string) bool {
	target = strings.ToLower(target)
	if i.Distro == target {
		return true
	}
	for _, like := range strings.Fields(i.DistroLike) {
		if like == target {
			return true
		}
	}
	return false
}

// PrimaryPkgManager returns the preferred native OS package manager.
func (i *Info) PrimaryPkgManager() string {
	switch i.OS {
	case "darwin":
		if i.HasPkgManager("brew") {
			return "brew"
		}
	case "windows":
		for _, pm := range []string{"scoop", "winget", "choco"} {
			if i.HasPkgManager(pm) {
				return pm
			}
		}
	case "linux":
		for _, pm := range []string{"apt", "dnf", "pacman", "zypper", "yum", "brew"} {
			if i.HasPkgManager(pm) {
				return pm
			}
		}
	}
	return ""
}

// LibraryPathVar returns LD_LIBRARY_PATH (Linux), DYLD_LIBRARY_PATH (macOS), or PATH (Windows).
func (i *Info) LibraryPathVar() string {
	switch i.OS {
	case "darwin":
		return "DYLD_LIBRARY_PATH"
	case "windows":
		return "PATH"
	default:
		return "LD_LIBRARY_PATH"
	}
}

// ExecutableExt returns ".exe" on Windows and "" elsewhere.
func (i *Info) ExecutableExt() string {
	if i.OS == "windows" {
		return ".exe"
	}
	return ""
}

// IsStandardPathDir returns true if dir is already a default system PATH dir
// that does not need to be injected into user shell configs.
func (i *Info) IsStandardPathDir(dir string) bool {
	clean := filepath.Clean(dir)
	switch i.OS {
	case "windows":
		lower := strings.ToLower(clean)
		return strings.HasPrefix(lower, `c:\windows\system32`) || strings.HasPrefix(lower, `c:\windows`)
	default:
		switch clean {
		case "/usr/bin", "/bin", "/usr/sbin", "/sbin", "/usr/local/bin":
			return true
		}
		return false
	}
}

// NeedsSudo returns true on Unix if the user lacks write permission to targetPath
// (or its closest existing ancestor directory).
func (i *Info) NeedsSudo(targetPath string) bool {
	if i.OS == "windows" || i.IsRoot {
		return false
	}
	cur := filepath.Clean(targetPath)
	for {
		st, err := os.Stat(cur)
		if err == nil {
			if !st.IsDir() {
				cur = filepath.Dir(cur)
			}
			// Test writability by attempting to create & remove a temp probe file.
			f, err := os.CreateTemp(cur, ".envctl-perm-*")
			if err != nil {
				return true
			}
			name := f.Name()
			_ = f.Close()
			_ = os.Remove(name)
			return false
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return true
		}
		cur = parent
	}
}

// ArchAlias maps Go's GOARCH to common release naming conventions.
func (i *Info) ArchAlias(style string) string {
	switch style {
	case "x86_64", "gnu", "uname":
		switch i.Arch {
		case "amd64":
			return "x86_64"
		case "arm64":
			return "aarch64"
		case "386":
			return "i686"
		}
	case "x64":
		switch i.Arch {
		case "amd64":
			return "x64"
		case "arm64":
			return "arm64"
		}
	}
	return i.Arch
}

// OSAlias maps Go's GOOS to common release naming conventions.
func (i *Info) OSAlias(style string) string {
	switch style {
	case "title":
		switch i.OS {
		case "linux":
			return "Linux"
		case "darwin":
			return "Darwin"
		case "windows":
			return "Windows"
		}
	case "macos":
		if i.OS == "darwin" {
			return "macos"
		}
	case "apple":
		switch i.OS {
		case "linux":
			return "unknown-linux-gnu"
		case "darwin":
			return "apple-darwin"
		case "windows":
			return "pc-windows-msvc"
		}
	}
	return i.OS
}
