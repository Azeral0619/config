package config

import (
	"path/filepath"
	"testing"
)

func TestExpandPathSupportsPercentEnvAndUnixEnv(t *testing.T) {
	t.Setenv("LOCALAPPDATA", "/tmp/win/AppData/Local")
	t.Setenv("APPDATA", "/tmp/win/AppData/Roaming")
	t.Setenv("CUSTOM_DIR", "/tmp/custom")

	gotLocal := ExpandPath("%LOCALAPPDATA%/nvim")
	wantLocal := filepath.Clean("/tmp/win/AppData/Local/nvim")
	if gotLocal != wantLocal {
		t.Fatalf("ExpandPath(%%LOCALAPPDATA%%/nvim) = %q, want %q", gotLocal, wantLocal)
	}

	gotRoaming := ExpandPath("%APPDATA%/pip/pip.ini")
	wantRoaming := filepath.Clean("/tmp/win/AppData/Roaming/pip/pip.ini")
	if gotRoaming != wantRoaming {
		t.Fatalf("ExpandPath(%%APPDATA%%/pip/pip.ini) = %q, want %q", gotRoaming, wantRoaming)
	}

	gotUnix := ExpandPath("$CUSTOM_DIR/sub")
	wantUnix := filepath.Clean("/tmp/custom/sub")
	if gotUnix != wantUnix {
		t.Fatalf("ExpandPath($CUSTOM_DIR/sub) = %q, want %q", gotUnix, wantUnix)
	}

	// Unknown %VAR% should be left intact rather than silently erased.
	gotUnknown := ExpandPath("/tmp/%ENVCTL_UNSET_VAR_XYZ%/cfg")
	wantUnknown := filepath.Clean("/tmp/%ENVCTL_UNSET_VAR_XYZ%/cfg")
	if gotUnknown != wantUnknown {
		t.Fatalf("ExpandPath with unset %%VAR%% = %q, want %q", gotUnknown, wantUnknown)
	}
}
