package ui

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/plugin"
	"github.com/x500x/local-mcp-go/internal/pluginrt"
)

// SetPlugins attaches the built-in modular plugin runtime controller and external plugin manager to the UI router.
func (u *Router) SetPlugins(rt *pluginrt.Controller, pm *plugin.Manager) {
	u.pluginRT = rt
	u.plugins = pm
}

func (u *Router) handlePluginsAPI(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path
	if !strings.HasPrefix(p, "/api/ui/plugins/") && p != "/api/ui/plugins" {
		return false
	}

	switch {
	case r.Method == http.MethodGet && (p == "/api/ui/plugins" || p == "/api/ui/plugins/state"):
		var builtins []pluginrt.BuiltinView
		preset := pluginrt.PresetAll
		if u.pluginRT != nil {
			builtins = u.pluginRT.Views()
			preset = u.pluginRT.Preset()
		}
		var installed []plugin.PluginView
		var logs []string
		jsRT, jsNote := "", ""
		if u.plugins != nil {
			installed = u.plugins.ListViews()
			logs = u.plugins.Logs()
			jsRT, jsNote = u.plugins.RuntimeInfo()
		}
		if builtins == nil {
			builtins = []pluginrt.BuiltinView{}
		}
		if installed == nil {
			installed = []plugin.PluginView{}
		}
		if logs == nil {
			logs = []string{}
		}
		core.SendJSON(w, http.StatusOK, map[string]any{
			"ok":            true,
			"preset":        preset,
			"jsRuntime":     jsRT,
			"jsRuntimeNote": jsNote,
			"builtins":      builtins,
			"plugins":       installed,
			"templates":     plugin.BuiltinTemplates(),
			"logs":          logs,
		}, nil)
		return true

	case r.Method == http.MethodPost && p == "/api/ui/plugins/builtin":
		if u.pluginRT == nil {
			core.SendJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "built-in plugin runtime unavailable"}, nil)
			return true
		}
		var body struct {
			Preset  *string        `json:"preset"`
			ID      string         `json:"id"`
			Enabled *bool          `json:"enabled"`
			Config  map[string]any `json:"config"`
		}
		if err := readJSONBody(r, &body); err != nil {
			core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
			return true
		}
		if body.Preset != nil {
			if err := u.pluginRT.SetPreset(*body.Preset); err != nil {
				core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
				return true
			}
		}
		if id := strings.TrimSpace(body.ID); id != "" {
			if body.Enabled != nil {
				if err := u.pluginRT.SetEnabled(id, *body.Enabled); err != nil {
					core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
					return true
				}
			}
			if body.Config != nil {
				if err := u.pluginRT.SetConfig(id, body.Config); err != nil {
					core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
					return true
				}
			}
		}
		core.SendJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"preset":   u.pluginRT.Preset(),
			"builtins": u.pluginRT.Views(),
		}, nil)
		return true

	case r.Method == http.MethodPost && p == "/api/ui/plugins/install":
		if u.plugins == nil {
			core.SendJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "plugin manager unavailable"}, nil)
			return true
		}
		var body struct {
			Spec       string         `json:"spec"`
			TemplateID string         `json:"templateId"`
			Options    map[string]any `json:"options"`
		}
		if err := readJSONBody(r, &body); err != nil {
			core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
			return true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		var (
			view plugin.PluginView
			err  error
		)
		if strings.TrimSpace(body.TemplateID) != "" {
			view, err = u.plugins.InitTemplate(ctx, body.TemplateID)
		} else {
			view, err = u.plugins.Install(ctx, body.Spec, body.Options)
		}
		if err != nil {
			core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
			return true
		}
		core.SendJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"plugin":  view,
			"plugins": u.plugins.ListViews(),
		}, nil)
		return true

	case r.Method == http.MethodPost && p == "/api/ui/plugins/update":
		if u.plugins == nil {
			core.SendJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "plugin manager unavailable"}, nil)
			return true
		}
		var body struct {
			Spec        string         `json:"spec"`
			Enabled     *bool          `json:"enabled"`
			ToolsHidden *bool          `json:"toolsHidden"`
			Options     map[string]any `json:"options"`
		}
		if err := readJSONBody(r, &body); err != nil {
			core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
			return true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		if body.Enabled != nil {
			if err := u.plugins.SetEnabled(ctx, body.Spec, *body.Enabled); err != nil {
				core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
				return true
			}
		}
		if body.ToolsHidden != nil {
			if err := u.plugins.SetToolsHidden(body.Spec, *body.ToolsHidden); err != nil {
				core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
				return true
			}
		}
		if body.Options != nil {
			if err := u.plugins.SetOptions(ctx, body.Spec, body.Options); err != nil {
				status := http.StatusBadRequest
				if strings.HasPrefix(err.Error(), "options_too_large") {
					status = http.StatusRequestEntityTooLarge
				}
				core.SendJSON(w, status, map[string]any{"ok": false, "error": err.Error()}, nil)
				return true
			}
		}
		v, _ := u.plugins.ViewOf(body.Spec)
		core.SendJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"plugin":  v,
			"plugins": u.plugins.ListViews(),
		}, nil)
		return true

	case r.Method == http.MethodPost && p == "/api/ui/plugins/remove":
		if u.plugins == nil {
			core.SendJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "plugin manager unavailable"}, nil)
			return true
		}
		var body struct {
			Spec string `json:"spec"`
		}
		if err := readJSONBody(r, &body); err != nil {
			core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
			return true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		if err := u.plugins.Remove(ctx, body.Spec); err != nil {
			core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
			return true
		}
		core.SendJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"plugins": u.plugins.ListViews(),
		}, nil)
		return true

	case r.Method == http.MethodPost && p == "/api/ui/plugins/reload":
		if u.plugins == nil {
			core.SendJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "plugin manager unavailable"}, nil)
			return true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		err := u.plugins.Reload(ctx)
		errStr := ""
		if err != nil {
			errStr = err.Error()
		}
		core.SendJSON(w, http.StatusOK, map[string]any{
			"ok":      err == nil,
			"error":   errStr,
			"plugins": u.plugins.ListViews(),
			"logs":    u.plugins.Logs(),
		}, nil)
		return true

	case (r.Method == http.MethodGet || r.Method == http.MethodPost) && p == "/api/ui/plugins/page-options":
		if u.plugins == nil {
			core.SendJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "plugin manager unavailable"}, nil)
			return true
		}
		if r.Method == http.MethodGet {
			tok := strings.TrimSpace(r.URL.Query().Get("token"))
			opts, err := u.plugins.PageOptionsByToken(tok)
			if err != nil {
				core.SendJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": err.Error()}, nil)
				return true
			}
			core.SendJSON(w, http.StatusOK, map[string]any{"ok": true, "options": opts}, nil)
			return true
		}
		var body struct {
			Token   string         `json:"token"`
			Options map[string]any `json:"options"`
		}
		if err := readJSONBody(r, &body); err != nil {
			core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
			return true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		if err := u.plugins.SetPageOptionsByToken(ctx, strings.TrimSpace(body.Token), body.Options); err != nil {
			status := http.StatusBadRequest
			if strings.HasPrefix(err.Error(), "options_too_large") {
				status = http.StatusRequestEntityTooLarge
			}
			core.SendJSON(w, status, map[string]any{"ok": false, "error": err.Error()}, nil)
			return true
		}
		core.SendJSON(w, http.StatusOK, map[string]any{"ok": true}, nil)
		return true

	case r.Method == http.MethodPost && p == "/api/ui/plugins/page-read":
		if u.plugins == nil {
			core.SendJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "plugin manager unavailable"}, nil)
			return true
		}
		var body struct {
			Token  string         `json:"token"`
			Scope  string         `json:"scope"`
			Params map[string]any `json:"params"`
		}
		if err := readJSONBody(r, &body); err != nil {
			core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
			return true
		}
		data, err := u.plugins.ReadPageScopeByToken(strings.TrimSpace(body.Token), strings.TrimSpace(body.Scope), body.Params)
		if err != nil {
			core.SendJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": err.Error()}, nil)
			return true
		}
		core.SendJSON(w, http.StatusOK, map[string]any{"ok": true, "data": data}, nil)
		return true
	}

	return false
}
