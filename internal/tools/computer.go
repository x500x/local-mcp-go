package tools

import (
	"fmt"
	"strings"
	"time"

	"github.com/x500x/local-mcp-go/internal/core"
)

const (
	maxComputerBatchSteps = 20
	maxComputerWaitMs     = 10000
	maxComputerTextBytes  = 16000
)

var readonlyComputerActions = map[string]struct{}{
	"windows":      {},
	"list_apps":    {},
	"window_state": {},
	"ui_tree":      {},
	"cua_tools":    {},
	"screenshot":   {},
	"cursor":       {},
	"wait":         {},
}

var computerInspectActionMap = map[string]string{
	"windows":      "windows",
	"list_apps":    "apps",
	"window_state": "window_state",
	"ui_tree":      "tree",
	"cua_tools":    "tools",
}

var computerCoreFields = []string{
	"pid", "window_id", "app", "target", "background",
	"x", "y", "text", "keys", "key", "holdMs",
	"restoreClipboard", "tool", "wait_ms",
}

func isReadOnlyComputerAction(action string) bool {
	_, ok := readonlyComputerActions[action]
	return ok
}

// ResolveComputerBatchSteps extracts the step list from args["steps"] or args["actions"].
func ResolveComputerBatchSteps(args map[string]any) ([]any, bool) {
	if args == nil {
		return nil, false
	}
	if raw, ok := args["steps"].([]any); ok && len(raw) > 0 {
		return raw, true
	}
	if raw, ok := args["actions"].([]any); ok && len(raw) > 0 {
		return raw, true
	}
	return nil, false
}

// IsReadOnlyComputerCall reports whether a computer tool invocation (single action or batch)
// performs strictly read-only operations. Rejects write, unknown, empty, oversized, or nested batches.
func IsReadOnlyComputerCall(args map[string]any) bool {
	if args == nil {
		return false
	}
	action := strings.TrimSpace(strArg(args, "action"))
	rawSteps, hasSteps := ResolveComputerBatchSteps(args)
	if action == "" && hasSteps {
		action = "batch"
	}
	if action == "batch" {
		if !hasSteps || len(rawSteps) == 0 || len(rawSteps) > maxComputerBatchSteps {
			return false
		}
		for _, item := range rawSteps {
			stepMap, ok := item.(map[string]any)
			if !ok {
				return false
			}
			if _, nestedSteps := stepMap["steps"]; nestedSteps {
				return false
			}
			if _, nestedActions := stepMap["actions"]; nestedActions {
				return false
			}
			stepAction := strings.TrimSpace(strArg(stepMap, "action"))
			if stepAction == "" || stepAction == "batch" || !isReadOnlyComputerAction(stepAction) {
				return false
			}
		}
		return true
	}
	return isReadOnlyComputerAction(action)
}

func mergeComputerArgs(args map[string]any) (map[string]any, error) {
	merged := make(map[string]any, len(args))
	if rawExtra, exists := args["arguments"]; exists && rawExtra != nil {
		extra, ok := rawExtra.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("arguments must be a plain object")
		}
		for k, v := range extra {
			merged[k] = v
		}
	}
	for _, k := range computerCoreFields {
		if v, exists := args[k]; exists && v != nil {
			merged[k] = v
		}
	}
	return merged, nil
}

func validateComputerMergedArgs(merged map[string]any) error {
	for _, coord := range []string{"x", "y"} {
		if _, exists := merged[coord]; exists {
			v := intArg(merged, coord, 0)
			if v < -32768 || v > 32767 {
				return fmt.Errorf("invalid screen coordinate %s=%d", coord, v)
			}
		}
	}
	if rawText, exists := merged["text"]; exists && rawText != nil {
		s, ok := rawText.(string)
		if !ok {
			return fmt.Errorf("text must be a string")
		}
		if len(s) > maxComputerTextBytes {
			return fmt.Errorf("text exceeds %d bytes", maxComputerTextBytes)
		}
	}
	if rawKeys, exists := merged["keys"]; exists && rawKeys != nil {
		arr, ok := rawKeys.([]any)
		if !ok || len(arr) < 1 || len(arr) > 8 {
			return fmt.Errorf("keys must be an array of 1-8 non-empty strings")
		}
		for _, item := range arr {
			if ks, ok := item.(string); !ok || strings.TrimSpace(ks) == "" {
				return fmt.Errorf("keys must contain non-empty strings")
			}
		}
	}
	if _, exists := merged["wait_ms"]; exists {
		w := intArg(merged, "wait_ms", -1)
		if w < 0 || w > maxComputerWaitMs {
			return fmt.Errorf("wait_ms must be between 0 and %d", maxComputerWaitMs)
		}
	}
	return nil
}

func buildComputerTool(cfg *core.RuntimeConfig, auth *core.AuthService, byName map[string]ToolDef) ToolDef {
	dispatch := func(action string, merged map[string]any, controlPin string, authCtx core.AuthContext) core.ToolResult {
		withPin := func(m map[string]any) map[string]any {
			if controlPin != "" {
				m["control_pin"] = controlPin
			}
			return m
		}
		callLegacy := func(name string, payload map[string]any) core.ToolResult {
			t, ok := byName[name]
			if !ok {
				return core.ErrorResult(fmt.Errorf("computer action %q is unavailable on platform %s", action, cfg.State().Platform))
			}
			return t.Handler(payload, authCtx)
		}

		if mode, ok := computerInspectActionMap[action]; ok {
			payload := make(map[string]any, len(merged)+1)
			for k, v := range merged {
				payload[k] = v
			}
			payload["mode"] = mode
			if _, hasApp := payload["appName"]; !hasApp {
				if app := strArg(merged, "app"); app != "" {
					payload["appName"] = app
				}
			}
			return callLegacy("desktop_inspect", payload)
		}

		switch action {
		case "cua_act":
			payload := make(map[string]any, len(merged)+2)
			for k, v := range merged {
				payload[k] = v
			}
			if _, hasAct := payload["action"]; !hasAct {
				if tool := strArg(merged, "tool"); tool != "" {
					payload["action"] = tool
				}
			}
			if _, hasApp := payload["appName"]; !hasApp {
				if app := strArg(merged, "app"); app != "" {
					payload["appName"] = app
				}
			}
			return callLegacy("desktop_act", withPin(payload))

		case "screenshot":
			payload := make(map[string]any, len(merged))
			for k, v := range merged {
				payload[k] = v
			}
			return callLegacy("take_screenshot", payload)

		case "cursor":
			if macDesktopReaderOverride != nil && androidBridgeURL() == "" {
				if err := RequireMacDesktop(); err != nil {
					return core.ErrorResult(err)
				}
			}
			return callLegacy("get_cursor_position", map[string]any{})

		case "open":
			payload := map[string]any{
				"target": strArg(merged, "target"),
			}
			if _, ok := merged["background"]; ok {
				payload["background"] = boolArg(merged, "background", false)
			}
			return callLegacy("open_target", withPin(payload))

		case "move":
			if _, ok := byName["move_mouse"]; ok {
				return callLegacy("move_mouse", withPin(map[string]any{
					"x": intArg(merged, "x", 0),
					"y": intArg(merged, "y", 0),
				}))
			}
			return callLegacy("desktop_act", withPin(map[string]any{
				"action": "move",
				"x":      intArg(merged, "x", 0),
				"y":      intArg(merged, "y", 0),
			}))

		case "click", "right_click", "double_click", "middle_click":
			if _, ok := byName["mouse_click"]; ok {
				btn := "left"
				clicks := 1
				switch action {
				case "right_click":
					btn = "right"
				case "double_click":
					clicks = 2
				case "middle_click":
					btn = "middle"
				}
				payload := map[string]any{
					"button": btn,
					"clicks": clicks,
				}
				if _, hasX := merged["x"]; hasX {
					payload["x"] = intArg(merged, "x", 0)
				}
				if _, hasY := merged["y"]; hasY {
					payload["y"] = intArg(merged, "y", 0)
				}
				return callLegacy("mouse_click", withPin(payload))
			}
			payload := map[string]any{"action": action}
			if _, hasX := merged["x"]; hasX {
				payload["x"] = intArg(merged, "x", 0)
			}
			if _, hasY := merged["y"]; hasY {
				payload["y"] = intArg(merged, "y", 0)
			}
			return callLegacy("desktop_act", withPin(payload))

		case "type":
			if _, ok := byName["type_text"]; ok {
				payload := map[string]any{"text": strArg(merged, "text")}
				if _, hasRC := merged["restoreClipboard"]; hasRC {
					payload["restoreClipboard"] = boolArg(merged, "restoreClipboard", true)
				}
				return callLegacy("type_text", withPin(payload))
			}
			return callLegacy("desktop_act", withPin(map[string]any{
				"action": "type_text",
				"text":   strArg(merged, "text"),
			}))

		case "key":
			keys := strSliceArg(merged, "keys")
			if len(keys) == 0 {
				if single := strings.TrimSpace(strArg(merged, "key")); single != "" {
					keys = []string{single}
				}
			}
			if len(keys) == 0 {
				return core.ErrorResult(fmt.Errorf("key or keys is required for action=key"))
			}
			if _, ok := byName["press_keys"]; ok {
				anyKeys := make([]any, len(keys))
				for i, k := range keys {
					anyKeys[i] = k
				}
				payload := map[string]any{"keys": anyKeys}
				if _, hasHold := merged["holdMs"]; hasHold {
					payload["holdMs"] = intArg(merged, "holdMs", 25)
				}
				return callLegacy("press_keys", withPin(payload))
			}
			return callLegacy("desktop_act", withPin(map[string]any{
				"action": "key",
				"key":    strings.Join(keys, "+"),
			}))

		case "wait":
			if err := auth.VerifyControlPin(authCtx, controlPin); err != nil {
				return core.ErrorResult(err)
			}
			ms := intArg(merged, "wait_ms", 200)
			if ms < 0 || ms > maxComputerWaitMs {
				return core.ErrorResult(fmt.Errorf("wait_ms must be between 0 and %d", maxComputerWaitMs))
			}
			if ms > 0 {
				time.Sleep(time.Duration(ms) * time.Millisecond)
			}
			return core.JSONResult(map[string]any{"ok": true, "action": "wait", "waitedMs": ms})

		default:
			return core.ErrorResult(fmt.Errorf("unsupported computer action %q", action))
		}
	}

	return ToolDef{
		Name:        "computer",
		Description: "Unified desktop/mobile inspect, screenshot, open, keyboard/mouse, CUA, and batch tool.",
		Destructive: true,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action": map[string]any{
					"type": "string",
					"enum": []string{
						"windows", "list_apps", "window_state", "ui_tree", "cua_tools", "cua_act",
						"screenshot", "cursor", "open",
						"click", "right_click", "double_click", "middle_click",
						"move", "type", "key", "wait", "batch",
					},
				},
				"pid":              map[string]any{"type": "integer", "minimum": 1},
				"window_id":        map[string]any{"type": "integer", "minimum": 1},
				"app":              map[string]any{"type": "string", "minLength": 1},
				"target":           map[string]any{"type": "string", "minLength": 1},
				"background":       map[string]any{"type": "boolean"},
				"x":                map[string]any{"type": "integer"},
				"y":                map[string]any{"type": "integer"},
				"text":             map[string]any{"type": "string"},
				"keys":             map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"key":              map[string]any{"type": "string"},
				"holdMs":           map[string]any{"type": "integer"},
				"restoreClipboard": map[string]any{"type": "boolean"},
				"tool":             map[string]any{"type": "string"},
				"wait_ms":          map[string]any{"type": "integer"},
				"arguments":        map[string]any{"type": "object"},
				"steps": map[string]any{
					"type":     "array",
					"minItems": 1,
					"maxItems": maxComputerBatchSteps,
					"items": map[string]any{
						"type":     "object",
						"required": []string{"action"},
					},
				},
				"actions": map[string]any{
					"type":     "array",
					"minItems": 1,
					"maxItems": maxComputerBatchSteps,
					"items": map[string]any{
						"type":     "object",
						"required": []string{"action"},
					},
				},
				"stopOnError": map[string]any{"type": "boolean"},
				"control_pin": map[string]any{"type": "string"},
			},
		},
		Handler: func(args map[string]any, authCtx core.AuthContext) core.ToolResult {
			action := strings.TrimSpace(strArg(args, "action"))
			rawSteps, hasSteps := ResolveComputerBatchSteps(args)
			if action == "" && hasSteps {
				action = "batch"
			}
			if action == "" {
				return core.ErrorResult(fmt.Errorf("action is required (or pass steps[]/actions[] for batch)"))
			}
			controlPin := strArg(args, "control_pin")

			if action == "batch" {
				if !hasSteps || len(rawSteps) == 0 {
					return core.ErrorResult(fmt.Errorf("steps or actions array (1-%d items) is required for action=batch", maxComputerBatchSteps))
				}
				if len(rawSteps) > maxComputerBatchSteps {
					return core.ErrorResult(fmt.Errorf("batch supports at most %d steps (got %d)", maxComputerBatchSteps, len(rawSteps)))
				}
				stopOnError := boolArg(args, "stopOnError", true)
				// Pre-validate every step before executing any action.
				parsedSteps := make([]struct {
					action string
					merged map[string]any
				}, len(rawSteps))
				for i, raw := range rawSteps {
					stepMap, ok := raw.(map[string]any)
					if !ok {
						return core.ErrorResult(fmt.Errorf("steps[%d] must be an object", i))
					}
					if _, nestedSteps := stepMap["steps"]; nestedSteps {
						return core.ErrorResult(fmt.Errorf("steps[%d]: nested steps are not allowed", i))
					}
					if _, nestedActions := stepMap["actions"]; nestedActions {
						return core.ErrorResult(fmt.Errorf("steps[%d]: nested actions are not allowed", i))
					}
					if _, nestedPin := stepMap["control_pin"]; nestedPin {
						return core.ErrorResult(fmt.Errorf("steps[%d]: control_pin must be set at top level", i))
					}
					stepAction := strings.TrimSpace(strArg(stepMap, "action"))
					if stepAction == "" || stepAction == "batch" {
						return core.ErrorResult(fmt.Errorf("steps[%d]: invalid action %q", i, stepAction))
					}
					if stepAction == "screenshot" && i != len(rawSteps)-1 {
						return core.ErrorResult(fmt.Errorf("steps[%d]: screenshot is only allowed as the final step", i))
					}
					merged, err := mergeComputerArgs(stepMap)
					if err != nil {
						return core.ErrorResult(fmt.Errorf("steps[%d]: %w", i, err))
					}
					if err := validateComputerMergedArgs(merged); err != nil {
						return core.ErrorResult(fmt.Errorf("steps[%d]: %w", i, err))
					}
					parsedSteps[i].action = stepAction
					parsedSteps[i].merged = merged
				}

				results := make([]map[string]any, 0, len(parsedSteps))
				var finalMedia []core.ContentItem
				succeeded := 0
				failed := 0
				for i, st := range parsedSteps {
					res := dispatch(st.action, st.merged, controlPin, authCtx)
					entry := map[string]any{
						"index":  i,
						"action": st.action,
						"ok":     !res.IsError,
					}
					if len(res.Content) > 0 {
						for _, blk := range res.Content {
							if blk.Type == "image" || blk.Type == "audio" {
								finalMedia = append(finalMedia, blk)
							} else if blk.Text != "" {
								entry["output"] = blk.Text
							}
						}
					}
					results = append(results, entry)
					if res.IsError {
						failed++
						if stopOnError {
							break
						}
					} else {
						succeeded++
					}
				}
				summary := core.JSONResult(map[string]any{
					"ok":        failed == 0,
					"batch":     true,
					"total":     len(parsedSteps),
					"executed":  len(results),
					"succeeded": succeeded,
					"failed":    failed,
					"results":   results,
				})
				if len(finalMedia) > 0 {
					summary.Content = append(finalMedia, summary.Content...)
				}
				return summary
			}

			merged, err := mergeComputerArgs(args)
			if err != nil {
				return core.ErrorResult(err)
			}
			if err := validateComputerMergedArgs(merged); err != nil {
				return core.ErrorResult(err)
			}
			return dispatch(action, merged, controlPin, authCtx)
		},
	}
}
