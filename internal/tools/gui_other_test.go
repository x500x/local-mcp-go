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

func TestAndroidKeyActPayload(t *testing.T) {
	back, err := androidKeyActPayload([]string{"ESC"})
	if err != nil || back["action"] != "back" {
		t.Fatalf("expected back action for ESC, got %+v err=%v", back, err)
	}
	enter, err := androidKeyActPayload([]string{"ENTER"})
	if err != nil || enter["action"] != "keyevent" || enter["value"] != "KEYCODE_ENTER" {
		t.Fatalf("expected KEYCODE_ENTER, got %+v err=%v", enter, err)
	}
	del, err := androidKeyActPayload([]string{"BACKSPACE"})
	if err != nil || del["action"] != "keyevent" || del["value"] != "KEYCODE_DEL" {
		t.Fatalf("expected KEYCODE_DEL, got %+v err=%v", del, err)
	}
}
