package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"time"
)

const macReadConsoleCmd = "/usr/sbin/ioreg -n Root -d1 -a | /usr/bin/plutil -extract IOConsoleUsers json -o - -"

// MacDesktopStatus represents the read-only macOS console lock/login state.
type MacDesktopStatus struct {
	State           string `json:"state"`
	AutomaticUnlock bool   `json:"automaticUnlock"`
}

// MacDesktopError represents a blocked macOS GUI/screenshot call when the console is locked or inactive.
type MacDesktopError struct {
	Code     string
	NextStep string
}

func (e *MacDesktopError) Error() string {
	return e.Code + ": " + e.NextStep
}

var macDesktopReaderOverride func() MacDesktopStatus

func asConsoleInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		if float64(int(n)) == n {
			return int(n), true
		}
	case int:
		return n, true
	case int64:
		return int(n), true
	}
	return 0, false
}

// MacConsoleState evaluates IOConsoleUsers rows against the current process UID without
// exposing raw account names or session dictionaries.
func MacConsoleState(users []map[string]any, uid int) string {
	if users == nil || uid < 0 {
		return "unknown"
	}
	var active []map[string]any
	allFalse := true
	for _, row := range users {
		if row == nil {
			allFalse = false
			continue
		}
		onConsole, hasKey := row["kCGSSessionOnConsoleKey"].(bool)
		if hasKey && onConsole {
			active = append(active, row)
			allFalse = false
		} else if !hasKey || onConsole {
			allFalse = false
		}
	}
	if len(active) == 0 && len(users) > 0 && allFalse {
		return "inactive"
	}
	if len(active) != 1 {
		return "unknown"
	}
	session := active[0]
	sessionUID, ok := asConsoleInt(session["kCGSSessionUserIDKey"])
	if !ok {
		return "unknown"
	}
	if loginDone, hasLogin := session["kCGSessionLoginDoneKey"].(bool); (hasLogin && !loginDone) || sessionUID != uid {
		return "inactive"
	}
	if locked, hasLocked := session["CGSSessionScreenIsLocked"].(bool); hasLocked && locked {
		return "locked"
	}
	loginDone, hasLogin := session["kCGSessionLoginDoneKey"].(bool)
	if !hasLogin || !loginDone {
		return "unknown"
	}
	if locked, hasLocked := session["CGSSessionScreenIsLocked"].(bool); !hasLocked || !locked {
		return "unlocked"
	}
	return "unknown"
}

// ReadMacDesktop probes the local macOS console lock status safely with a 2s timeout.
func ReadMacDesktop() MacDesktopStatus {
	if macDesktopReaderOverride != nil {
		return macDesktopReaderOverride()
	}
	if runtime.GOOS != "darwin" {
		return MacDesktopStatus{State: "unknown", AutomaticUnlock: false}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", macReadConsoleCmd)
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
	out, err := cmd.Output()
	if err != nil {
		return MacDesktopStatus{State: "unknown", AutomaticUnlock: false}
	}
	var users []map[string]any
	if err := json.Unmarshal(out, &users); err != nil {
		return MacDesktopStatus{State: "unknown", AutomaticUnlock: false}
	}
	return MacDesktopStatus{
		State:           MacConsoleState(users, os.Getuid()),
		AutomaticUnlock: false,
	}
}

// RequireMacDesktop blocks screenshot, CUA, and cursor/input operations on macOS when the screen is locked or inactive.
func RequireMacDesktop() error {
	if macDesktopReaderOverride == nil && runtime.GOOS != "darwin" {
		return nil
	}
	st := ReadMacDesktop()
	switch st.State {
	case "unlocked":
		return nil
	case "locked":
		return &MacDesktopError{
			Code:     "MAC_SCREEN_LOCKED",
			NextStep: "Unlock the Mac locally, then retry the desktop operation.",
		}
	case "inactive":
		return &MacDesktopError{
			Code:     "MAC_SESSION_INACTIVE",
			NextStep: "Switch to the Mac user running LocalMCP and log in locally.",
		}
	default:
		return &MacDesktopError{
			Code:     "MAC_SESSION_UNKNOWN",
			NextStep: fmt.Sprintf("Check the local console session and retry computer_status (state=%s).", st.State),
		}
	}
}
