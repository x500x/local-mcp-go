//go:build windows

package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsShortcutLNKRoundTrip(t *testing.T) {
	dir := t.TempDir()
	lnkPath := filepath.Join(dir, "LocalMCP-Go.lnk")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := CreateWindowsShortcutLNK(lnkPath, exe, "tray --hide-window", dir, "LocalMCP Go Test Shortcut"); err != nil {
		t.Fatalf("CreateWindowsShortcutLNK failed: %v", err)
	}
	st, err := os.Stat(lnkPath)
	if err != nil || st.Size() < 64 {
		t.Fatalf("expected non-empty .lnk file, stat=%v err=%v", st, err)
	}
	gotExe, gotArgs, gotWD, err := ReadWindowsShortcutLNK(lnkPath)
	if err != nil {
		t.Fatalf("ReadWindowsShortcutLNK failed: %v", err)
	}
	if !strings.EqualFold(filepath.Clean(gotExe), filepath.Clean(exe)) {
		t.Fatalf("shortcut target = %q, want %q", gotExe, exe)
	}
	if gotArgs != "tray --hide-window" {
		t.Fatalf("shortcut arguments = %q, want %q", gotArgs, "tray --hide-window")
	}
	if !strings.EqualFold(filepath.Clean(gotWD), filepath.Clean(dir)) {
		t.Fatalf("shortcut workDir = %q, want %q", gotWD, dir)
	}
}
