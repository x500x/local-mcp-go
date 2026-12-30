package tools

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/plugin"
	"github.com/x500x/local-mcp-go/internal/pluginrt"
)

// IsReadOnlyPluginsCall reports whether a `plugins` MCP tool call is strictly read-only.
func IsReadOnlyPluginsCall(args map[string]any) bool {
	action := strings.ToLower(strings.TrimSpace(strArg(args, "action")))
	if action == "" {
		action = "list"
	}
	switch action {
	case "list", "builtin_list", "templates", "logs":
		return true
	default:
		return false
	}
}

func buildPluginsTool(
	cfg *core.RuntimeConfig,
	auth *core.AuthService,
	getRT func() *pluginrt.Controller,
	getPM func() *plugin.Manager,
) ToolDef {
	return ToolDef{
		Name:        "plugins",
		Description: "Manage LocalMCP Go's Magpie-compatible Plugin System: inspect or toggle built-in modular runtime features (preset all/essentials, schema-validated settings), install/enable/disable/remove external JS/ESM/Page/Middleware plugins (local path, github:owner/repo, npm package, or starter templates), configure plugin JSON options, and reload the plugin host.",
		Destructive: true,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action": map[string]any{
					"type": "string",
					"enum": []string{
						"list", "builtin_list", "templates", "logs",
						"builtin_preset", "builtin_toggle", "builtin_config",
						"install", "init_template", "toggle", "hide_tools",
						"set_options", "reload", "remove",
					},
				},
				"id":          map[string]any{"type": "string", "description": "Built-in plugin ID (for builtin_toggle/builtin_config) or starter template ID (starter-tools, starter-guard, starter-dashboard)."},
				"spec":        map[string]any{"type": "string", "description": "External plugin spec or short name (local folder/.mjs path, github:owner/repo, or npm package)."},
				"preset":      map[string]any{"type": "string", "enum": []string{"all", "essentials"}},
				"enabled":     map[string]any{"type": "boolean"},
				"hidden":      map[string]any{"type": "boolean"},
				"options":     map[string]any{"type": "object", "description": "Plugin JSON options or built-in plugin settings object."},
				"control_pin": map[string]any{"type": "string"},
			},
		},
		Handler: func(args map[string]any, authCtx core.AuthContext) core.ToolResult {
			rt := getRT()
			pm := getPM()
			action := strings.ToLower(strings.TrimSpace(strArg(args, "action")))
			if action == "" {
				action = "list"
			}

			switch action {
			case "list":
				var builtins []pluginrt.BuiltinView
				preset := pluginrt.PresetAll
				if rt != nil {
					builtins = rt.Views()
					preset = rt.Preset()
				}
				var installed []plugin.PluginView
				jsRT, jsErr := "", ""
				if pm != nil {
					installed = pm.ListViews()
					jsRT, jsErr = pm.RuntimeInfo()
				}
				return core.JSONResult(map[string]any{
					"ok":            true,
					"preset":        preset,
					"jsRuntime":     jsRT,
					"jsRuntimeNote": jsErr,
					"builtins":      builtins,
					"plugins":       installed,
					"templates":     plugin.BuiltinTemplates(),
				})

			case "builtin_list":
				if rt == nil {
					return core.ErrorResult(fmt.Errorf("built-in plugin runtime not initialized"))
				}
				return core.JSONResult(map[string]any{
					"ok":       true,
					"preset":   rt.Preset(),
					"builtins": rt.Views(),
				})

			case "templates":
				return core.JSONResult(map[string]any{
					"ok":        true,
					"templates": plugin.BuiltinTemplates(),
				})

			case "logs":
				var logs []string
				if pm != nil {
					logs = pm.Logs()
				}
				return core.JSONResult(map[string]any{"ok": true, "logs": logs})
			}

			if err := auth.VerifyControlPin(authCtx, strArg(args, "control_pin")); err != nil {
				return core.ErrorResult(err)
			}
			_ = cfg

			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()

			switch action {
			case "builtin_preset":
				if rt == nil {
					return core.ErrorResult(fmt.Errorf("built-in plugin runtime not initialized"))
				}
				if err := rt.SetPreset(strArg(args, "preset")); err != nil {
					return core.ErrorResult(err)
				}
				return core.JSONResult(map[string]any{"ok": true, "preset": rt.Preset(), "builtins": rt.Views()})

			case "builtin_toggle":
				if rt == nil {
					return core.ErrorResult(fmt.Errorf("built-in plugin runtime not initialized"))
				}
				id := strings.TrimSpace(strArg(args, "id"))
				if id == "" {
					return core.ErrorResult(fmt.Errorf("id is required for builtin_toggle"))
				}
				en := boolArg(args, "enabled", true)
				if err := rt.SetEnabled(id, en); err != nil {
					return core.ErrorResult(err)
				}
				return core.JSONResult(map[string]any{"ok": true, "id": id, "enabled": en, "builtins": rt.Views()})

			case "builtin_config":
				if rt == nil {
					return core.ErrorResult(fmt.Errorf("built-in plugin runtime not initialized"))
				}
				id := strings.TrimSpace(strArg(args, "id"))
				opts, _ := args["options"].(map[string]any)
				if id == "" || opts == nil {
					return core.ErrorResult(fmt.Errorf("id and options object are required for builtin_config"))
				}
				if err := rt.SetConfig(id, opts); err != nil {
					return core.ErrorResult(err)
				}
				return core.JSONResult(map[string]any{"ok": true, "id": id, "builtins": rt.Views()})

			case "install":
				if pm == nil {
					return core.ErrorResult(fmt.Errorf("plugin manager not initialized"))
				}
				spec := strings.TrimSpace(strArg(args, "spec"))
				opts, _ := args["options"].(map[string]any)
				view, err := pm.Install(ctx, spec, opts)
				if err != nil {
					return core.ErrorResult(err)
				}
				return core.JSONResult(map[string]any{"ok": true, "plugin": view})

			case "init_template":
				if pm == nil {
					return core.ErrorResult(fmt.Errorf("plugin manager not initialized"))
				}
				tplID := strings.TrimSpace(strArg(args, "id"))
				if tplID == "" {
					tplID = strings.TrimSpace(strArg(args, "spec"))
				}
				view, err := pm.InitTemplate(ctx, tplID)
				if err != nil {
					return core.ErrorResult(err)
				}
				return core.JSONResult(map[string]any{"ok": true, "plugin": view})

			case "toggle":
				if pm == nil {
					return core.ErrorResult(fmt.Errorf("plugin manager not initialized"))
				}
				spec := strings.TrimSpace(strArg(args, "spec"))
				en := boolArg(args, "enabled", true)
				if err := pm.SetEnabled(ctx, spec, en); err != nil {
					return core.ErrorResult(err)
				}
				v, _ := pm.ViewOf(spec)
				return core.JSONResult(map[string]any{"ok": true, "plugin": v})

			case "hide_tools":
				if pm == nil {
					return core.ErrorResult(fmt.Errorf("plugin manager not initialized"))
				}
				spec := strings.TrimSpace(strArg(args, "spec"))
				hid := boolArg(args, "hidden", true)
				if err := pm.SetToolsHidden(spec, hid); err != nil {
					return core.ErrorResult(err)
				}
				v, _ := pm.ViewOf(spec)
				return core.JSONResult(map[string]any{"ok": true, "plugin": v})

			case "set_options":
				if pm == nil {
					return core.ErrorResult(fmt.Errorf("plugin manager not initialized"))
				}
				spec := strings.TrimSpace(strArg(args, "spec"))
				opts, _ := args["options"].(map[string]any)
				if err := pm.SetOptions(ctx, spec, opts); err != nil {
					return core.ErrorResult(err)
				}
				v, _ := pm.ViewOf(spec)
				return core.JSONResult(map[string]any{"ok": true, "plugin": v})

			case "reload":
				if pm == nil {
					return core.ErrorResult(fmt.Errorf("plugin manager not initialized"))
				}
				err := pm.Reload(ctx)
				errStr := ""
				if err != nil {
					errStr = err.Error()
				}
				return core.JSONResult(map[string]any{"ok": err == nil, "error": errStr, "plugins": pm.ListViews()})

			case "remove":
				if pm == nil {
					return core.ErrorResult(fmt.Errorf("plugin manager not initialized"))
				}
				spec := strings.TrimSpace(strArg(args, "spec"))
				if err := pm.Remove(ctx, spec); err != nil {
					return core.ErrorResult(err)
				}
				return core.JSONResult(map[string]any{"ok": true, "removed": spec, "plugins": pm.ListViews()})

			default:
				return core.ErrorResult(fmt.Errorf("unsupported plugins action %q", action))
			}
		},
	}
}
