//go:build !windows

package tools

import (
	"reflect"
	"testing"
)

func TestBuildWtypeKeyArgsAndHyprctlCursorPos(t *testing.T) {
	got, err := buildWtypeKeyArgs([]string{"CTRL", "SHIFT", "ENTER"})
	if err != nil {
		t.Fatalf("buildWtypeKeyArgs failed: %v", err)
	}
	want := []string{"-M", "ctrl", "-M", "shift", "-k", "Return", "-m", "shift", "-m", "ctrl"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("buildWtypeKeyArgs = %v, want %v", got, want)
	}

	if x, y, ok := parseHyprctlCursorPos(`{"x": 420, "y": 880}`); !ok || x != 420 || y != 880 {
		t.Fatalf("parseHyprctlCursorPos JSON = (%d, %d, %v)", x, y, ok)
	}
	if x, y, ok := parseHyprctlCursorPos("512, 768\n"); !ok || x != 512 || y != 768 {
		t.Fatalf("parseHyprctlCursorPos text = (%d, %d, %v)", x, y, ok)
	}
}
