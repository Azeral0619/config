//go:build windows

package shellenv

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/azeral/envctl/internal/ui"
)

// syncWindowsRegistryEnv ensures non-PATH install directories and env vars are
// also persisted in Windows User Environment Variables so cmd/GUI apps see them.
func (m *Manager) syncWindowsRegistryEnv(entries []Entry, dryRun bool) error {
	var binPaths []string
	envVars := map[string]string{}
	for _, e := range entries {
		binPaths = append(binPaths, e.BinPaths...)
		binPaths = append(binPaths, e.LibPaths...)
		for k, v := range e.Env {
			envVars[k] = v
		}
	}
	if len(binPaths) == 0 && len(envVars) == 0 {
		return nil
	}

	var script strings.Builder
	script.WriteString("$cur = [Environment]::GetEnvironmentVariable('Path', 'User');\n")
	script.WriteString("if (-not $cur) { $cur = '' }\n")
	script.WriteString("$parts = @($cur -split ';' | Where-Object { $_ -ne '' });\n")
	for _, bp := range binPaths {
		q := psQuote(bp)
		script.WriteString(fmt.Sprintf("if ((Test-Path -LiteralPath %s) -and ($parts -notcontains %s)) { $parts = @(%s) + $parts }\n", q, q, q))
	}
	script.WriteString("[Environment]::SetEnvironmentVariable('Path', ($parts -join ';'), 'User');\n")
	for _, k := range sortedKeys(envVars) {
		script.WriteString(fmt.Sprintf("[Environment]::SetEnvironmentVariable(%s, %s, 'User');\n", psQuote(k), psQuote(envVars[k])))
	}

	if dryRun {
		ui.DryRunLog("sync Windows User Environment Variables (%d paths, %d vars)", len(binPaths), len(envVars))
		return nil
	}

	shell := "powershell"
	if _, err := exec.LookPath("pwsh"); err == nil {
		shell = "pwsh"
	}
	cmd := exec.Command(shell, "-NoProfile", "-NonInteractive", "-Command", script.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	ui.Success("Synced Windows User PATH and environment variables")
	return nil
}

// windowsDocumentsDir queries the actual Windows MyDocuments folder (handling OneDrive redirection)
// and falls back to <home>\Documents.
func windowsDocumentsDir(home string) string {
	shell := "powershell"
	if _, err := exec.LookPath("pwsh"); err == nil {
		shell = "pwsh"
	}
	cmd := exec.Command(shell, "-NoProfile", "-NonInteractive", "-Command", "[Environment]::GetFolderPath('MyDocuments')")
	if out, err := cmd.Output(); err == nil {
		if dir := strings.TrimSpace(string(out)); dir != "" {
			return dir
		}
	}
	return filepath.Join(home, "Documents")
}
