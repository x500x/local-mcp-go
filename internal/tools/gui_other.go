//go:build !windows

package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/x500x/local-mcp-go/internal/core"
)

func runCmdTimeout(timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s failed: %v (%s)", name, err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func runCmdWithStdin(timeout time.Duration, stdin string, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s failed: %v (%s)", name, err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func runLinuxGuiCmd(timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	env := resolveLinuxDisplayEnv(ctx)
	out, err := runLinuxEnvCmd(ctx, env, name, args...)
	if err != nil {
		return "", fmt.Errorf("%s failed: %v (%s)", name, err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func darwinKeyCode(k string) (int, bool) {
	codes := map[string]int{
		"ENTER": 36, "RETURN": 36, "TAB": 48, "SPACE": 49,
		"BACKSPACE": 51, "DELETE": 117, "DEL": 117, "ESC": 53, "ESCAPE": 53,
		"LEFT": 123, "RIGHT": 124, "DOWN": 125, "UP": 126,
		"HOME": 115, "END": 119, "PGUP": 116, "PGDN": 121,
		"F1": 122, "F2": 120, "F3": 99, "F4": 118, "F5": 96, "F6": 97,
		"F7": 98, "F8": 100, "F9": 101, "F10": 109, "F11": 103, "F12": 111,
	}
	c, ok := codes[strings.ToUpper(strings.TrimSpace(k))]
	return c, ok
}

func linuxKeyName(k string) string {
	m := map[string]string{
		"CTRL": "ctrl", "CONTROL": "ctrl", "ALT": "alt", "OPTION": "alt",
		"SHIFT": "shift", "WIN": "super", "META": "super", "CMD": "super", "COMMAND": "super",
		"ENTER": "Return", "RETURN": "Return", "TAB": "Tab", "SPACE": "space",
		"BACKSPACE": "BackSpace", "DELETE": "Delete", "DEL": "Delete",
		"ESC": "Escape", "ESCAPE": "Escape",
		"UP": "Up", "DOWN": "Down", "LEFT": "Left", "RIGHT": "Right",
		"HOME": "Home", "END": "End", "PGUP": "Prior", "PGDN": "Next",
	}
	up := strings.ToUpper(strings.TrimSpace(k))
	if v, ok := m[up]; ok {
		return v
	}
	if strings.HasPrefix(up, "F") && len(up) <= 3 {
		return up
	}
	return strings.ToLower(strings.TrimSpace(k))
}

func buildWtypeKeyArgs(keys []string) ([]string, error) {
	modMap := map[string]string{
		"CTRL": "ctrl", "CONTROL": "ctrl",
		"ALT": "alt", "OPTION": "alt",
		"SHIFT": "shift",
		"WIN": "logo", "META": "logo", "SUPER": "logo", "CMD": "logo", "COMMAND": "logo",
	}
	var held []string
	var primary string
	for _, k := range keys {
		up := strings.ToUpper(strings.TrimSpace(k))
		if mod, isMod := modMap[up]; isMod {
			held = append(held, mod)
			continue
		}
		primary = linuxKeyName(k)
	}
	if primary == "" {
		return nil, fmt.Errorf("keys must include a non-modifier key")
	}
	args := make([]string, 0, len(held)*4+2)
	for _, m := range held {
		args = append(args, "-M", m)
	}
	args = append(args, "-k", primary)
	for i := len(held) - 1; i >= 0; i-- {
		args = append(args, "-m", held[i])
	}
	return args, nil
}

func parseHyprctlCursorPos(raw string) (int, int, bool) {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "{") {
		var obj struct {
			X int `json:"x"`
			Y int `json:"y"`
		}
		if json.Unmarshal([]byte(trimmed), &obj) == nil {
			return obj.X, obj.Y, true
		}
	}
	parts := strings.Split(trimmed, ",")
	if len(parts) == 2 {
		x, errX := strconv.Atoi(strings.TrimSpace(parts[0]))
		y, errY := strconv.Atoi(strings.TrimSpace(parts[1]))
		if errX == nil && errY == nil {
			return x, y, true
		}
	}
	return 0, 0, false
}

func androidKeyActPayload(keys []string) (map[string]any, error) {
	if len(keys) == 0 {
		return nil, fmt.Errorf("keys must be non-empty")
	}
	primary := ""
	for _, k := range keys {
		up := strings.ToUpper(strings.TrimSpace(k))
		switch up {
		case "CTRL", "CONTROL", "ALT", "OPTION", "SHIFT":
			continue
		default:
			primary = up
		}
	}
	if primary == "" {
		primary = strings.ToUpper(strings.TrimSpace(keys[len(keys)-1]))
	}
	switch primary {
	case "BACK", "ESC", "ESCAPE":
		return map[string]any{"action": "back"}, nil
	case "HOME", "META", "WIN", "CMD", "COMMAND", "SUPER":
		return map[string]any{"action": "home"}, nil
	case "RECENTS", "OVERVIEW", "APP_SWITCH":
		return map[string]any{"action": "recents"}, nil
	case "NOTIFICATIONS":
		return map[string]any{"action": "notifications"}, nil
	case "ENTER", "RETURN":
		return map[string]any{"action": "keyevent", "value": "KEYCODE_ENTER"}, nil
	case "BACKSPACE", "DEL":
		return map[string]any{"action": "keyevent", "value": "KEYCODE_DEL"}, nil
	case "DELETE":
		return map[string]any{"action": "keyevent", "value": "KEYCODE_FORWARD_DEL"}, nil
	case "TAB":
		return map[string]any{"action": "keyevent", "value": "KEYCODE_TAB"}, nil
	case "SPACE":
		return map[string]any{"action": "keyevent", "value": "KEYCODE_SPACE"}, nil
	case "UP":
		return map[string]any{"action": "keyevent", "value": "KEYCODE_DPAD_UP"}, nil
	case "DOWN":
		return map[string]any{"action": "keyevent", "value": "KEYCODE_DPAD_DOWN"}, nil
	case "LEFT":
		return map[string]any{"action": "keyevent", "value": "KEYCODE_DPAD_LEFT"}, nil
	case "RIGHT":
		return map[string]any{"action": "keyevent", "value": "KEYCODE_DPAD_RIGHT"}, nil
	default:
		val := primary
		if !strings.HasPrefix(val, "KEYCODE_") && len(val) == 1 && ((val[0] >= 'A' && val[0] <= 'Z') || (val[0] >= '0' && val[0] <= '9')) {
			val = "KEYCODE_" + val
		}
		return map[string]any{"action": "keyevent", "value": val}, nil
	}
}

func buildWindowsGuiTools(cfg *core.RuntimeConfig, auth *core.AuthService) []ToolDef {
	return []ToolDef{
		{
			Name:        "get_cursor_position",
			Description: "Get current cursor screen coordinates (cross-platform: Windows, macOS, Linux).",
			ReadOnly:    true,
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
			Handler: func(_ map[string]any, _ core.AuthContext) core.ToolResult {
				if !cfg.State().AllowGui {
					return core.ErrorResult(fmt.Errorf("GUI tools are disabled (ALLOW_GUI=0)"))
				}
				switch runtime.GOOS {
				case "darwin":
					if err := RequireMacDesktop(); err != nil {
						return core.ErrorResult(err)
					}
					jxa := `ObjC.import('CoreGraphics'); var e = $.CGEventCreate(null); var p = $.CGEventGetLocation(e); JSON.stringify({ok:true, x:Math.round(p.x), y:Math.round(p.y)});`
					out, err := runCmdTimeout(8*time.Second, "osascript", "-l", "JavaScript", "-e", jxa)
					if err != nil {
						return core.ErrorResult(err)
					}
					var parsed map[string]any
					if json.Unmarshal([]byte(out), &parsed) == nil {
						return core.JSONResult(parsed)
					}
					return core.ErrorResult(fmt.Errorf("unexpected cursor output: %s", out))
				case "linux":
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					env := resolveLinuxDisplayEnv(ctx)
					backend := detectLinuxDesktopBackend(envSliceToMap(env))
					if backend == "hyprland" {
						if _, err := exec.LookPath("hyprctl"); err == nil {
							if out, herr := runLinuxEnvCmd(ctx, env, "hyprctl", "cursorpos", "-j"); herr == nil {
								if x, y, ok := parseHyprctlCursorPos(string(out)); ok {
									return core.JSONResult(map[string]any{"ok": true, "x": x, "y": y, "backend": "hyprland"})
								}
							}
							if out, herr := runLinuxEnvCmd(ctx, env, "hyprctl", "cursorpos"); herr == nil {
								if x, y, ok := parseHyprctlCursorPos(string(out)); ok {
									return core.JSONResult(map[string]any{"ok": true, "x": x, "y": y, "backend": "hyprland"})
								}
							}
						}
					}
					outBytes, err := runLinuxEnvCmd(ctx, env, "xdotool", "getmouselocation", "--shell")
					if err != nil {
						return core.ErrorResult(fmt.Errorf("xdotool (X11) or hyprctl (Hyprland) required on Linux for get_cursor_position: %v (%s)", err, strings.TrimSpace(string(outBytes))))
					}
					var x, y int
					for _, line := range strings.Split(string(outBytes), "\n") {
						if strings.HasPrefix(line, "X=") {
							x, _ = strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(line), "X="))
						} else if strings.HasPrefix(line, "Y=") {
							y, _ = strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(line), "Y="))
						}
					}
					return core.JSONResult(map[string]any{"ok": true, "x": x, "y": y})
				default:
					return core.ErrorResult(fmt.Errorf("get_cursor_position is not supported on %s", runtime.GOOS))
				}
			},
		},
		{
			Name:        "move_mouse",
			Description: "Move cursor to screen coordinates (x, y) (cross-platform: Windows, macOS, Linux).",
			Destructive: true,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"x", "y"},
				"properties": map[string]any{
					"x":           map[string]any{"type": "integer"},
					"y":           map[string]any{"type": "integer"},
					"control_pin": map[string]any{"type": "string"},
				},
			},
			Handler: func(args map[string]any, authCtx core.AuthContext) core.ToolResult {
				if !cfg.State().AllowGui {
					return core.ErrorResult(fmt.Errorf("GUI tools are disabled (ALLOW_GUI=0)"))
				}
				if err := auth.VerifyControlPin(authCtx, strArg(args, "control_pin")); err != nil {
					return core.ErrorResult(err)
				}
				x, y := intArg(args, "x", 0), intArg(args, "y", 0)
				switch runtime.GOOS {
				case "darwin":
					if err := RequireMacDesktop(); err != nil {
						return core.ErrorResult(err)
					}
					jxa := fmt.Sprintf(`ObjC.import('CoreGraphics'); var pt = $.CGPointMake(%d, %d); var ev = $.CGEventCreateMouseEvent(null, $.kCGEventMouseMoved, pt, $.kCGMouseButtonLeft); $.CGEventPost($.kCGHIDEventTap, ev); "ok";`, x, y)
					if _, err := runCmdTimeout(8*time.Second, "osascript", "-l", "JavaScript", "-e", jxa); err != nil {
						return core.ErrorResult(err)
					}
					return core.JSONResult(map[string]any{"ok": true, "x": x, "y": y})
				case "linux":
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					env := resolveLinuxDisplayEnv(ctx)
					backend := detectLinuxDesktopBackend(envSliceToMap(env))
					if backend == "hyprland" {
						if _, err := exec.LookPath("hyprctl"); err == nil {
							if out, herr := runLinuxEnvCmd(ctx, env, "hyprctl", "dispatch", "movecursor", strconv.Itoa(x), strconv.Itoa(y)); herr == nil {
								return core.JSONResult(map[string]any{"ok": true, "x": x, "y": y, "backend": "hyprland"})
							} else if _, yerr := exec.LookPath("ydotool"); yerr != nil {
								return core.ErrorResult(fmt.Errorf("hyprctl movecursor failed: %v (%s)", herr, strings.TrimSpace(string(out))))
							}
						}
					}
					if backend == "x11" {
						if _, err := exec.LookPath("xdotool"); err == nil {
							if out, xerr := runLinuxEnvCmd(ctx, env, "xdotool", "mousemove", strconv.Itoa(x), strconv.Itoa(y)); xerr != nil {
								return core.ErrorResult(fmt.Errorf("xdotool mousemove failed: %v (%s)", xerr, strings.TrimSpace(string(out))))
							}
							return core.JSONResult(map[string]any{"ok": true, "x": x, "y": y})
						}
					}
					if _, err := exec.LookPath("ydotool"); err == nil {
						if out, yerr := runLinuxEnvCmd(ctx, env, "ydotool", "mousemove", "--absolute", "-x", strconv.Itoa(x), "-y", strconv.Itoa(y)); yerr != nil {
							return core.ErrorResult(fmt.Errorf("ydotool mousemove failed: %v (%s)", yerr, strings.TrimSpace(string(out))))
						}
						return core.JSONResult(map[string]any{"ok": true, "x": x, "y": y})
					}
					if _, err := exec.LookPath("xdotool"); err == nil {
						if out, xerr := runLinuxEnvCmd(ctx, env, "xdotool", "mousemove", strconv.Itoa(x), strconv.Itoa(y)); xerr != nil {
							return core.ErrorResult(fmt.Errorf("xdotool mousemove failed: %v (%s)", xerr, strings.TrimSpace(string(out))))
						}
						return core.JSONResult(map[string]any{"ok": true, "x": x, "y": y})
					}
					return core.ErrorResult(fmt.Errorf("xdotool, hyprctl, or ydotool is required on Linux for move_mouse"))
				default:
					return core.ErrorResult(fmt.Errorf("move_mouse is not supported on %s", runtime.GOOS))
				}
			},
		},
		{
			Name:        "mouse_click",
			Description: "Click screen coordinates (x, y) (cross-platform: Windows, macOS, Linux).",
			Destructive: true,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"x", "y"},
				"properties": map[string]any{
					"x":           map[string]any{"type": "integer"},
					"y":           map[string]any{"type": "integer"},
					"button":      map[string]any{"type": "string", "enum": []string{"left", "right", "middle"}},
					"clicks":      map[string]any{"type": "integer", "minimum": 1, "maximum": 3},
					"control_pin": map[string]any{"type": "string"},
				},
			},
			Handler: func(args map[string]any, authCtx core.AuthContext) core.ToolResult {
				if !cfg.State().AllowGui {
					return core.ErrorResult(fmt.Errorf("GUI tools are disabled (ALLOW_GUI=0)"))
				}
				if err := auth.VerifyControlPin(authCtx, strArg(args, "control_pin")); err != nil {
					return core.ErrorResult(err)
				}
				x, y := intArg(args, "x", 0), intArg(args, "y", 0)
				btn := strings.ToLower(strArg(args, "button"))
				if btn == "" {
					btn = "left"
				}
				clicks := intArg(args, "clicks", 1)
				if clicks < 1 {
					clicks = 1
				}
				if clicks > 3 {
					clicks = 3
				}
				if androidBridgeURL() != "" {
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					var payload map[string]any
					if btn == "right" {
						payload = map[string]any{"action": "long_click", "x": x, "y": y}
					} else if clicks > 1 {
						steps := make([]map[string]any, 0, clicks)
						for i := 0; i < clicks; i++ {
							steps = append(steps, map[string]any{"action": "click", "x": x, "y": y})
						}
						payload = map[string]any{"steps": steps, "delay_ms": 80}
					} else {
						payload = map[string]any{"action": "click", "x": x, "y": y}
					}
					res, err := callAndroidBridgeJSON(ctx, "/act", payload)
					if err != nil {
						return core.ErrorResult(err)
					}
					return core.JSONResult(res)
				}
				switch runtime.GOOS {
				case "darwin":
					if err := RequireMacDesktop(); err != nil {
						return core.ErrorResult(err)
					}
					downEv, upEv, cgBtn := "kCGEventLeftMouseDown", "kCGEventLeftMouseUp", "kCGMouseButtonLeft"
					if btn == "right" {
						downEv, upEv, cgBtn = "kCGEventRightMouseDown", "kCGEventRightMouseUp", "kCGMouseButtonRight"
					} else if btn == "middle" {
						downEv, upEv, cgBtn = "kCGEventOtherMouseDown", "kCGEventOtherMouseUp", "kCGMouseButtonCenter"
					}
					jxa := fmt.Sprintf(`ObjC.import('CoreGraphics'); var pt = $.CGPointMake(%d, %d); for (var i = 1; i <= %d; i++) { var d = $.CGEventCreateMouseEvent(null, $.%s, pt, $.%s); $.CGEventSetIntegerValueField(d, $.kCGMouseEventClickState, i); $.CGEventPost($.kCGHIDEventTap, d); var u = $.CGEventCreateMouseEvent(null, $.%s, pt, $.%s); $.CGEventSetIntegerValueField(u, $.kCGMouseEventClickState, i); $.CGEventPost($.kCGHIDEventTap, u); } "ok";`,
						x, y, clicks, downEv, cgBtn, upEv, cgBtn)
					if _, err := runCmdTimeout(8*time.Second, "osascript", "-l", "JavaScript", "-e", jxa); err != nil {
						return core.ErrorResult(err)
					}
					return core.JSONResult(map[string]any{"ok": true, "x": x, "y": y, "button": btn, "clicks": clicks})
				case "linux":
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					env := resolveLinuxDisplayEnv(ctx)
					backend := detectLinuxDesktopBackend(envSliceToMap(env))
					if backend != "x11" {
						if err := linuxWaylandMouseClick(ctx, env, backend, x, y, btn, clicks); err == nil {
							return core.JSONResult(map[string]any{"ok": true, "x": x, "y": y, "button": btn, "clicks": clicks, "backend": backend})
						}
					}
					btnNum := "1"
					if btn == "middle" {
						btnNum = "2"
					} else if btn == "right" {
						btnNum = "3"
					}
					if _, err := exec.LookPath("xdotool"); err == nil {
						out, xerr := runLinuxEnvCmd(ctx, env, "xdotool", "mousemove", strconv.Itoa(x), strconv.Itoa(y), "click", "--repeat", strconv.Itoa(clicks), btnNum)
						if xerr == nil {
							return core.JSONResult(map[string]any{"ok": true, "x": x, "y": y, "button": btn, "clicks": clicks})
						}
						if _, yerr := exec.LookPath("ydotool"); yerr != nil {
							return core.ErrorResult(fmt.Errorf("xdotool click failed: %v (%s)", xerr, strings.TrimSpace(string(out))))
						}
					}
					if err := linuxWaylandMouseClick(ctx, env, backend, x, y, btn, clicks); err == nil {
						return core.JSONResult(map[string]any{"ok": true, "x": x, "y": y, "button": btn, "clicks": clicks})
					}
					return core.ErrorResult(fmt.Errorf("xdotool (X11) or ydotool (Wayland) is required on Linux for mouse_click"))
				default:
					return core.ErrorResult(fmt.Errorf("mouse_click is not supported on %s", runtime.GOOS))
				}
			},
		},
		{
			Name:        "press_keys",
			Description: "Send key chord to active window (cross-platform: Windows, macOS, Linux).",
			Destructive: true,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"keys"},
				"properties": map[string]any{
					"keys":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"control_pin": map[string]any{"type": "string"},
				},
			},
			Handler: func(args map[string]any, authCtx core.AuthContext) core.ToolResult {
				if !cfg.State().AllowGui {
					return core.ErrorResult(fmt.Errorf("GUI tools are disabled (ALLOW_GUI=0)"))
				}
				if err := auth.VerifyControlPin(authCtx, strArg(args, "control_pin")); err != nil {
					return core.ErrorResult(err)
				}
				keys := strSliceArg(args, "keys")
				if len(keys) == 0 {
					return core.ErrorResult(fmt.Errorf("keys must be non-empty"))
				}
				if androidBridgeURL() != "" {
					payload, perr := androidKeyActPayload(keys)
					if perr != nil {
						return core.ErrorResult(perr)
					}
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					res, err := callAndroidBridgeJSON(ctx, "/act", payload)
					if err != nil {
						return core.ErrorResult(err)
					}
					return core.JSONResult(res)
				}
				switch runtime.GOOS {
				case "darwin":
					if err := RequireMacDesktop(); err != nil {
						return core.ErrorResult(err)
					}
					var mods []string
					var primary string
					for _, k := range keys {
						switch strings.ToUpper(strings.TrimSpace(k)) {
						case "CTRL", "CONTROL":
							mods = append(mods, "control down")
						case "CMD", "COMMAND", "META", "WIN":
							mods = append(mods, "command down")
						case "ALT", "OPTION":
							mods = append(mods, "option down")
						case "SHIFT":
							mods = append(mods, "shift down")
						default:
							primary = strings.TrimSpace(k)
						}
					}
					if primary == "" {
						return core.ErrorResult(fmt.Errorf("keys must include a non-modifier key"))
					}
					usingClause := ""
					if len(mods) > 0 {
						usingClause = " using {" + strings.Join(mods, ", ") + "}"
					}
					var script string
					if code, ok := darwinKeyCode(primary); ok {
						script = fmt.Sprintf(`tell application "System Events" to key code %d%s`, code, usingClause)
					} else {
						esc := strings.ReplaceAll(strings.ToLower(primary), `"`, `\"`)
						script = fmt.Sprintf(`tell application "System Events" to keystroke "%s"%s`, esc, usingClause)
					}
					if _, err := runCmdTimeout(8*time.Second, "osascript", "-e", script); err != nil {
						return core.ErrorResult(err)
					}
					return core.JSONResult(map[string]any{"ok": true, "keys": keys})
				case "linux":
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					env := resolveLinuxDisplayEnv(ctx)
					backend := detectLinuxDesktopBackend(envSliceToMap(env))
					if backend != "x11" {
						if _, err := exec.LookPath("wtype"); err == nil {
							wArgs, berr := buildWtypeKeyArgs(keys)
							if berr != nil {
								return core.ErrorResult(berr)
							}
							if out, werr := runLinuxEnvCmd(ctx, env, "wtype", wArgs...); werr == nil {
								return core.JSONResult(map[string]any{"ok": true, "keys": keys, "backend": backend})
							} else if _, xerr := exec.LookPath("xdotool"); xerr != nil {
								return core.ErrorResult(fmt.Errorf("wtype key press failed: %v (%s)", werr, strings.TrimSpace(string(out))))
							}
						}
					}
					if _, err := exec.LookPath("xdotool"); err == nil {
						mapped := make([]string, 0, len(keys))
						for _, k := range keys {
							mapped = append(mapped, linuxKeyName(k))
						}
						chord := strings.Join(mapped, "+")
						out, xerr := runLinuxEnvCmd(ctx, env, "xdotool", "key", "--clearmodifiers", chord)
						if xerr == nil {
							return core.JSONResult(map[string]any{"ok": true, "keys": keys})
						}
						return core.ErrorResult(fmt.Errorf("xdotool key press failed: %v (%s)", xerr, strings.TrimSpace(string(out))))
					}
					if _, err := exec.LookPath("wtype"); err == nil {
						wArgs, berr := buildWtypeKeyArgs(keys)
						if berr != nil {
							return core.ErrorResult(berr)
						}
						out, werr := runLinuxEnvCmd(ctx, env, "wtype", wArgs...)
						if werr == nil {
							return core.JSONResult(map[string]any{"ok": true, "keys": keys})
						}
						return core.ErrorResult(fmt.Errorf("wtype key press failed: %v (%s)", werr, strings.TrimSpace(string(out))))
					}
					return core.ErrorResult(fmt.Errorf("xdotool (X11) or wtype (Wayland) is required on Linux for press_keys"))
				default:
					return core.ErrorResult(fmt.Errorf("press_keys is not supported on %s", runtime.GOOS))
				}
			},
		},
		{
			Name:        "type_text",
			Description: "Type or paste UTF-8 text into active app (cross-platform: Windows, macOS, Linux).",
			Destructive: true,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"text"},
				"properties": map[string]any{
					"text":        map[string]any{"type": "string"},
					"control_pin": map[string]any{"type": "string"},
				},
			},
			Handler: func(args map[string]any, authCtx core.AuthContext) core.ToolResult {
				if !cfg.State().AllowGui {
					return core.ErrorResult(fmt.Errorf("GUI tools are disabled (ALLOW_GUI=0)"))
				}
				if err := auth.VerifyControlPin(authCtx, strArg(args, "control_pin")); err != nil {
					return core.ErrorResult(err)
				}
				text := strArg(args, "text")
				if androidBridgeURL() != "" {
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					res, err := callAndroidBridgeJSON(ctx, "/act", map[string]any{
						"action": "type",
						"value":  text,
					})
					if err != nil {
						return core.ErrorResult(err)
					}
					return core.JSONResult(res)
				}
				switch runtime.GOOS {
				case "darwin":
					if err := RequireMacDesktop(); err != nil {
						return core.ErrorResult(err)
					}
					// Snapshot existing clipboard before overwriting via pbcopy, and restore after Cmd+V completes.
					pctx, pcancel := context.WithTimeout(context.Background(), 3*time.Second)
					prevBytes, prevErr := exec.CommandContext(pctx, "pbpaste").Output()
					pcancel()

					if _, err := runCmdWithStdin(5*time.Second, text, "pbcopy"); err != nil {
						return core.ErrorResult(err)
					}
					_, pasteErr := runCmdTimeout(5*time.Second, "osascript", "-e", `tell application "System Events" to keystroke "v" using {command down}`)
					if prevErr == nil {
						time.Sleep(80 * time.Millisecond)
						_, _ = runCmdWithStdin(3*time.Second, string(prevBytes), "pbcopy")
					}
					if pasteErr != nil {
						return core.ErrorResult(pasteErr)
					}
					return core.JSONResult(map[string]any{"ok": true, "length": len(text)})
				case "linux":
					ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
					defer cancel()
					env := resolveLinuxDisplayEnv(ctx)
					backend := detectLinuxDesktopBackend(envSliceToMap(env))
					if backend != "x11" {
						if _, err := exec.LookPath("wtype"); err == nil {
							if out, werr := runLinuxEnvCmd(ctx, env, "wtype", "--", text); werr == nil {
								return core.JSONResult(map[string]any{"ok": true, "length": len(text), "backend": backend})
							} else if _, xerr := exec.LookPath("xdotool"); xerr != nil {
								if _, yerr := exec.LookPath("ydotool"); yerr != nil {
									return core.ErrorResult(fmt.Errorf("wtype failed: %v (%s)", werr, strings.TrimSpace(string(out))))
								}
							}
						}
						if _, err := exec.LookPath("ydotool"); err == nil {
							if out, yerr := runLinuxEnvCmd(ctx, env, "ydotool", "type", "--", text); yerr == nil {
								return core.JSONResult(map[string]any{"ok": true, "length": len(text), "backend": backend})
							} else if _, xerr := exec.LookPath("xdotool"); xerr != nil {
								return core.ErrorResult(fmt.Errorf("ydotool type failed: %v (%s)", yerr, strings.TrimSpace(string(out))))
							}
						}
					}
					if _, err := exec.LookPath("xdotool"); err == nil {
						out, xerr := runLinuxEnvCmd(ctx, env, "xdotool", "type", "--clearmodifiers", "--delay", "12", "--", text)
						if xerr == nil {
							return core.JSONResult(map[string]any{"ok": true, "length": len(text)})
						}
						return core.ErrorResult(fmt.Errorf("xdotool type failed: %v (%s)", xerr, strings.TrimSpace(string(out))))
					}
					if _, err := exec.LookPath("wtype"); err == nil {
						out, werr := runLinuxEnvCmd(ctx, env, "wtype", "--", text)
						if werr == nil {
							return core.JSONResult(map[string]any{"ok": true, "length": len(text)})
						}
						return core.ErrorResult(fmt.Errorf("wtype failed: %v (%s)", werr, strings.TrimSpace(string(out))))
					}
					if _, err := exec.LookPath("ydotool"); err == nil {
						out, yerr := runLinuxEnvCmd(ctx, env, "ydotool", "type", "--", text)
						if yerr == nil {
							return core.JSONResult(map[string]any{"ok": true, "length": len(text)})
						}
						return core.ErrorResult(fmt.Errorf("ydotool type failed: %v (%s)", yerr, strings.TrimSpace(string(out))))
					}
					return core.ErrorResult(fmt.Errorf("xdotool (X11), wtype, or ydotool (Wayland) is required on Linux for type_text"))
				default:
					return core.ErrorResult(fmt.Errorf("type_text is not supported on %s", runtime.GOOS))
				}
			},
		},
	}
}
