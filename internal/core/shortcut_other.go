//go:build !windows

package core

import "fmt"

// CreateWindowsShortcutLNK is only supported on Windows.
func CreateWindowsShortcutLNK(_, _, _, _, _ string) error {
	return fmt.Errorf("Windows .lnk shortcuts are only supported on Windows")
}

// ReadWindowsShortcutLNK is only supported on Windows.
func ReadWindowsShortcutLNK(_ string) (string, string, string, error) {
	return "", "", "", fmt.Errorf("Windows .lnk shortcuts are only supported on Windows")
}
