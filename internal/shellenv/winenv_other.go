//go:build !windows

package shellenv

import "path/filepath"

func (m *Manager) syncWindowsRegistryEnv(_ []Entry, _ bool) error {
	return nil
}

func windowsDocumentsDir(home string) string {
	return filepath.Join(home, "Documents")
}
