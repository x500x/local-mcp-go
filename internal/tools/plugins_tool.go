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
	case "list", "builtin_list", "templates", "market", "providers", "logs":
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
		Description: "Manage LocalMCP Go's standalone Magpie/OpenCode-compatible Plugin System (works 100% standalone without Magpie installed): inspect or toggle built-in modular runtime features, install/enable/disable/remove @magpie-community/* Provider/Middleware/Tools/Page plugins (via npm, magpie-community dist branch, github:owner/repo, local path, or starter templates), inspect or configure Magpie provider plugins, and reload the plugin host.",
		Destructive: true,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action": map[string]any{
					"type": "string",
					"enum": []string{
						"list", "builtin_list", "templates", "market", "providers", "logs",
						"builtin_preset", "builtin_toggle", "builtin_config",
						"install", "init_template", "import_local", "toggle", "hide_tools",
						"set_options", "provider_option", "sign_out", "usage", "checkin", "reload", "remove",
					},
				},
				"id":          map[string]any{"type": "string", "description": "Built-in plugin ID, starter template ID, or provider option key."},
				"spec":        map[string]any{"type": "string", "description": "External plugin spec or short name (@magpie-community/*, npm package, github:owner/repo, or local folder/.mjs path)."},
				"provider":    map[string]any{"type": "string", "description": "Magpie provider ID (e.g. workbuddy, opencode-zen-free, qoder) for provider_option/sign_out/usage/checkin."},
				"account":     map[string]any{"type": "string", "description": "Optional provider account key (e.g. workbuddy or workbuddy#slot)."},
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
				var providers []plugin.ProviderView
				jsRT, jsErr := "", ""
				if pm != nil {
					installed = pm.ListViews()
					providers = pm.CachedProviders()
					jsRT, jsErr = pm.RuntimeInfo()
				}
				return core.JSONResult(map[string]any{
					"ok":            true,
					"standalone":    true,
					"preset":        preset,
					"jsRuntime":     jsRT,
					"jsRuntimeNote": jsErr,
					"builtins":      builtins,
					"plugins":       installed,
					"providers":     providers,
					"market":        plugin.CommunityMarket(),
					"templates":     plugin.BuiltinTemplates(),
				})

			case "market":
				return core.JSONResult(map[string]any{
					"ok":     true,
					"market": plugin.CommunityMarket(),
				})

			case "providers":
				if pm == nil {
					return core.JSONResult(map[string]any{"ok": true, "providers": []any{}})
				}
				pctx, pcancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer pcancel()
				provs, err := pm.Providers(pctx, boolArg(args, "enabled", false))
				errStr := ""
				if err != nil {
					errStr = err.Error()
				}
				return core.JSONResult(map[string]any{
					"ok":        true,
					"providers": provs,
					"error":     errStr,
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

			case "import_local":
				if pm == nil {
					return core.ErrorResult(fmt.Errorf("plugin manager not initialized"))
				}
				res, err := pm.ImportLocalEcosystem(ctx)
				if err != nil {
					return core.ErrorResult(err)
				}
				return core.JSONResult(map[string]any{"ok": true, "imported": res, "plugins": pm.ListViews(), "providers": pm.CachedProviders()})

			case "provider_option":
				if pm == nil {
					return core.ErrorResult(fmt.Errorf("plugin manager not initialized"))
				}
				prov := strings.TrimSpace(strArg(args, "provider"))
				key := strings.TrimSpace(strArg(args, "id"))
				val := boolArg(args, "enabled", true)
				if err := pm.SetProviderOption(ctx, prov, key, val); err != nil {
					return core.ErrorResult(err)
				}
				return core.JSONResult(map[string]any{"ok": true, "providers": pm.CachedProviders()})

			case "sign_out":
				if pm == nil {
					return core.ErrorResult(fmt.Errorf("plugin manager not initialized"))
				}
				prov := strings.TrimSpace(strArg(args, "provider"))
				acc := strings.TrimSpace(strArg(args, "account"))
				if err := pm.SignOutProvider(ctx, prov, acc); err != nil {
					return core.ErrorResult(err)
				}
				return core.JSONResult(map[string]any{"ok": true, "providers": pm.CachedProviders()})

			case "usage":
				if pm == nil {
					return core.ErrorResult(fmt.Errorf("plugin manager not initialized"))
				}
				u, err := pm.ProviderUsage(ctx, strArg(args, "provider"), strArg(args, "account"))
				if err != nil {
					return core.ErrorResult(err)
				}
				return core.JSONResult(map[string]any{"ok": true, "usage": u})

			case "checkin":
				if pm == nil {
					return core.ErrorResult(fmt.Errorf("plugin manager not initialized"))
				}
				ci, err := pm.ProviderCheckin(ctx, strArg(args, "provider"), strArg(args, "account"))
				if err != nil {
					return core.ErrorResult(err)
				}
				return core.JSONResult(map[string]any{"ok": true, "checkin": ci})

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
