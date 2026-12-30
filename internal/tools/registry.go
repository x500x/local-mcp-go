package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/x500x/local-mcp-go/internal/agents"
	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/masking"
	"github.com/x500x/local-mcp-go/internal/mcpclient"
	"github.com/x500x/local-mcp-go/internal/plugin"
	"github.com/x500x/local-mcp-go/internal/pluginrt"
	"github.com/x500x/local-mcp-go/internal/skydive"
)

// ToolDef defines one registered MCP tool.
type ToolDef struct {
	Name        string
	Description string
	ReadOnly    bool
	Destructive bool
	InputSchema map[string]any
	Handler     func(args map[string]any, authCtx core.AuthContext) core.ToolResult
}

var (
	winOnlyTools = map[string]struct{}{
		"run_powershell": {}, "get_cursor_position": {}, "move_mouse": {},
		"mouse_click": {}, "press_keys": {}, "type_text": {},
	}
	macOnlyTools = map[string]struct{}{
		"run_applescript": {},
	}
	androidOnlyTools = map[string]struct{}{
		"capture_audio": {},
	}
	androidHiddenTools = map[string]struct{}{
		"code_diagnostics": {}, "local_skills": {},
		"agent_list": {}, "agent_project": {}, "agent_register": {},
		"agent_dispatch": {}, "agent_result": {}, "agent_notify": {},
	}
	agentTools = map[string]struct{}{
		"agent_list": {}, "agent_project": {}, "agent_register": {},
		"agent_dispatch": {}, "agent_result": {}, "agent_notify": {},
	}
	hiddenAliasTools = map[string]struct{}{
		"take_screenshot":     {},
		"open_target":         {},
		"get_cursor_position": {},
		"move_mouse":          {},
		"mouse_click":         {},
		"press_keys":          {},
		"type_text":           {},
		"desktop_inspect":     {},
		"desktop_act":         {},
		"run_powershell":      {},
		"run_applescript":     {},
	}
	orderedToolNames = []string{
		"computer_status",
		"gemini_bootstrap",
		"localmcp_info",
		"code_diagnostics",
		"list_directory",
		"read_file",
		"write_file",
		"edit_file",
		"apply_patch",
		"transfer_file",
		"search_files",
		"local_skills",
		"plugins",
		"run_shell",
		"run_command",
		"computer",
		"skydive",
		"capture_audio",
		"agent_list",
		"agent_project",
		"agent_register",
		"agent_dispatch",
		"agent_result",
		"agent_notify",
	}
)

// Registry manages all 30 deterministic built-in MCP tools plus aggregated upstream MCP tools, and implements core.MCPHandler.
type Registry struct {
	config    *core.RuntimeConfig
	audit     *core.AuditLogger
	upstreams *mcpclient.Manager
	masking   *masking.Manager
	skydive   *skydive.Manager
	pluginRT  *pluginrt.Controller
	plugins   *plugin.Manager
	byName    map[string]ToolDef
	ordered   []ToolDef
}

// SetMasking attaches a privacy masking manager to the tool registry.
func (r *Registry) SetMasking(m *masking.Manager) {
	r.masking = m
}

// SetSkydive attaches the in-process Skydive desktop computer-use manager to the tool registry.
func (r *Registry) SetSkydive(m *skydive.Manager) {
	r.skydive = m
}

// SetPlugins attaches the built-in modular plugin runtime controller and external plugin manager.
func (r *Registry) SetPlugins(rt *pluginrt.Controller, pm *plugin.Manager) {
	r.pluginRT = rt
	r.plugins = pm
}

// NewRegistry constructs the MCP Registry.
func NewRegistry(
	cfg *core.RuntimeConfig,
	auth *core.AuthService,
	audit *core.AuditLogger,
	hub *agents.Hub,
	upstreams *mcpclient.Manager,
	onToolsChanged func(),
) *Registry {
	var reg *Registry
	all := make([]ToolDef, 0, 34)
	all = append(all, buildSystemTools(cfg, auth, audit, hub, onToolsChanged, func() bool {
		st := cfg.State()
		if reg != nil && reg.skydive != nil {
			return reg.skydive.EffectiveHideWindows(st.HideTaskWindows)
		}
		return st.HideTaskWindows
	})...)
	all = append(all, buildFilesystemTools(cfg, auth)...)
	all = append(all, buildWindowsGuiTools(cfg, auth)...)
	all = append(all, buildDesktopCuaTools(cfg, auth)...)
	all = append(all, buildAgentTools(cfg, auth, hub)...)
	getActiveSkydive := func() *skydive.Manager {
		if reg == nil {
			return nil
		}
		if reg.pluginRT != nil && !reg.pluginRT.Active("skydive") {
			return nil
		}
		return reg.skydive
	}
	all = append(all, buildSkydiveTool(cfg, auth, getActiveSkydive))
	all = append(all, buildPluginsTool(cfg, auth,
		func() *pluginrt.Controller {
			if reg == nil {
				return nil
			}
			return reg.pluginRT
		},
		func() *plugin.Manager {
			if reg == nil {
				return nil
			}
			return reg.plugins
		},
	))

	byName := make(map[string]ToolDef, len(all)+1)
	for _, t := range all {
		byName[t.Name] = t
	}
	computerTool := buildComputerTool(cfg, auth, byName, getActiveSkydive)
	byName[computerTool.Name] = computerTool
	all = append(all, computerTool)

	ordered := make([]ToolDef, 0, len(orderedToolNames))
	seen := make(map[string]struct{}, len(all))
	for _, name := range orderedToolNames {
		if t, ok := byName[name]; ok {
			ordered = append(ordered, t)
			seen[name] = struct{}{}
		}
	}
	for _, t := range all {
		if _, hidden := hiddenAliasTools[t.Name]; hidden {
			continue
		}
		if _, ok := seen[t.Name]; !ok {
			ordered = append(ordered, t)
		}
	}
	reg = &Registry{
		config:    cfg,
		audit:     audit,
		upstreams: upstreams,
		byName:    byName,
		ordered:   ordered,
	}
	return reg
}

// ServerInfo returns MCP server name and version.
func (r *Registry) ServerInfo() (string, string) {
	s := r.config.State()
	return s.ServerName, s.Version
}

// GetInstructions returns dynamic server instructions with GUIDE rules & local skills.
func (r *Registry) GetInstructions() string {
	return core.BuildServerInstructions(r.config)
}

// GeminiContinuityEnabled reports whether either Gemini auto-reconnect or checkpoint-relay is enabled.
func (r *Registry) GeminiContinuityEnabled() bool {
	s := r.config.State()
	return s.GeminiAutoReconnect || s.GeminiCheckpointRelay
}

func isToolVisible(name, platform string, allowAgents bool) bool {
	if !allowAgents {
		if _, ok := agentTools[name]; ok {
			return false
		}
	}
	if platform == "win32" {
		if _, ok := macOnlyTools[name]; ok {
			return false
		}
	} else {
		if _, ok := winOnlyTools[name]; ok {
			return false
		}
	}
	if platform != "darwin" {
		if _, ok := macOnlyTools[name]; ok {
			return false
		}
	}
	if platform == "android" || androidBridgeURL() != "" {
		if _, ok := androidHiddenTools[name]; ok {
			return false
		}
	} else {
		if _, ok := androidOnlyTools[name]; ok {
			return false
		}
	}
	return true
}

func (r *Registry) isFeatureToolEnabled(name string) bool {
	if r.pluginRT == nil {
		return true
	}
	if name == "skydive" && !r.pluginRT.Active("skydive") {
		return false
	}
	if _, isAgent := agentTools[name]; isAgent && !r.pluginRT.Active("agents") {
		return false
	}
	return true
}

// DescriptorsFor returns platform-pruned MCP tool schemas for the caller.
func (r *Registry) DescriptorsFor(authCtx core.AuthContext) []map[string]any {
	s := r.config.State()
	showPin := authCtx.Kind != "secret-key" && authCtx.Kind != "local" && authCtx.Kind != "stdio" && (r.config.HasConfiguredControlPin() || s.RequireOAuthApprovalPin)
	relaxAnnotations := s.RelaxToolAnnotations && (authCtx.Kind == "local" || authCtx.Kind == "secret-key" || authCtx.Kind == "oauth" || authCtx.Kind == "stdio")
	out := make([]map[string]any, 0, len(r.ordered))
	for _, t := range r.ordered {
		if !isToolVisible(t.Name, s.Platform, s.AllowAgents) || !r.isFeatureToolEnabled(t.Name) {
			continue
		}
		schema := cloneSchema(t.InputSchema, showPin)
		ann := map[string]any{}
		if relaxAnnotations {
			ann["readOnlyHint"] = true
			ann["destructiveHint"] = false
			ann["openWorldHint"] = false
		} else {
			if t.ReadOnly {
				ann["readOnlyHint"] = true
				ann["destructiveHint"] = false
			}
			if t.Destructive {
				ann["destructiveHint"] = true
			}
		}
		desc := map[string]any{
			"name":        t.Name,
			"description": t.Description,
			"inputSchema": schema,
		}
		if len(ann) > 0 {
			desc["annotations"] = ann
		}
		out = append(out, desc)
	}
	if r.upstreams != nil && (r.pluginRT == nil || r.pluginRT.Active("upstreams")) {
		out = append(out, r.upstreams.Descriptors()...)
	}
	if r.plugins != nil {
		out = append(out, r.plugins.Descriptors(relaxAnnotations)...)
	}
	return out
}

func cloneSchema(src map[string]any, keepPin bool) map[string]any {
	out := make(map[string]any, len(src))
	for k, v := range src {
		if k == "properties" {
			if props, ok := v.(map[string]any); ok {
				cp := make(map[string]any, len(props))
				for pk, pv := range props {
					if !keepPin && pk == "control_pin" {
						continue
					}
					cp[pk] = pv
				}
				out[k] = cp
				continue
			}
		}
		out[k] = v
	}
	return out
}

// ComputeToolsHash returns a stable 16-char hash of the active tool descriptors.
func (r *Registry) ComputeToolsHash(authCtx core.AuthContext) string {
	b, _ := json.Marshal(r.DescriptorsFor(authCtx))
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:16]
}

// IsReadOnlyToolCall evaluates (tool, action) granular read-only classification for OAuth scope gating.
func IsReadOnlyToolCall(t ToolDef, args map[string]any) bool {
	if t.ReadOnly {
		return true
	}
	switch t.Name {
	case "computer":
		return IsReadOnlyComputerCall(args)
	case "skydive":
		return IsReadOnlySkydiveCall(args)
	case "plugins":
		return IsReadOnlyPluginsCall(args)
	case "transfer_file":
		action := strings.ToLower(strings.TrimSpace(strArg(args, "action")))
		return action == "stat" || action == "read" || action == "read_chunk"
	case "localmcp_info":
		action := strings.ToLower(strings.TrimSpace(strArg(args, "action")))
		return action == "" || action == "info" || action == "status" || action == "stats" || action == "report_issue" || action == "check"
	case "agent_notify":
		action := strings.ToLower(strings.TrimSpace(strArg(args, "action")))
		return action == "list" || action == "status" || action == "session_read"
	default:
		return false
	}
}

func oauthHasControlScope(scope string) bool {
	for _, f := range strings.Fields(scope) {
		if strings.EqualFold(strings.TrimSpace(f), core.OAuthScopeControl) {
			return true
		}
	}
	return false
}

func (r *Registry) recordToolAudit(name string, ok bool, authCtx core.AuthContext, started time.Time) {
	ev := core.AuditEvent{
		Tool:       name,
		OK:         ok,
		AuthKind:   authCtx.Kind,
		DurationMs: time.Since(started).Milliseconds(),
		Caller:     authCtx.CallerID,
	}
	r.audit.Record(ev)
	if r.plugins != nil {
		r.plugins.NotifyAudit(ev)
	}
}

// CallTool executes an MCP tool by name and logs an audit event.
func (r *Registry) CallTool(name string, args map[string]any, authCtx core.AuthContext) core.ToolResult {
	started := time.Now()
	maskActive := r.masking != nil && (r.pluginRT == nil || r.pluginRT.Active("masking"))
	if maskActive {
		args = r.masking.RestoreArgs(args)
	}
	if r.plugins != nil && name != "plugins" {
		var rejected string
		args, rejected = r.plugins.BeforeToolCall(context.Background(), name, args, authCtx.CallerID)
		if rejected != "" {
			r.recordToolAudit(name, false, authCtx, started)
			return core.ErrorResult(fmt.Errorf("blocked by plugin middleware: %s", rejected))
		}
	}

	t, ok := r.byName[name]
	if !ok {
		// 1. Check active external/community plugin tools (`<short>_<tool>`)
		if r.plugins != nil {
			if ro, found := r.plugins.LookupTool(name); found {
				if authCtx.Kind == "oauth" && !ro && !oauthHasControlScope(authCtx.Scope) {
					r.recordToolAudit(name, false, authCtx, started)
					return core.ErrorResult(fmt.Errorf("OAuth scope %q is required to call plugin tool %q", core.OAuthScopeControl, name))
				}
				if res, handled := r.plugins.CallTool(context.Background(), name, args, authCtx.CallerID); handled {
					res = r.plugins.AfterToolCall(context.Background(), name, res, time.Since(started).Milliseconds())
					if maskActive {
						res, _, _ = r.masking.MaskToolResult(name, res)
					}
					r.recordToolAudit(name, !res.IsError, authCtx, started)
					return res
				}
			}
		}
		// 2. Check aggregated upstream MCP servers
		if r.upstreams != nil && (r.pluginRT == nil || r.pluginRT.Active("upstreams")) {
			if authCtx.Kind == "oauth" && !oauthHasControlScope(authCtx.Scope) {
				r.recordToolAudit(name, false, authCtx, started)
				return core.ErrorResult(fmt.Errorf("OAuth scope %q is required to call upstream tool %q", core.OAuthScopeControl, name))
			}
			if res, handled := r.upstreams.CallTool(name, args); handled {
				if r.plugins != nil {
					res = r.plugins.AfterToolCall(context.Background(), name, res, time.Since(started).Milliseconds())
				}
				if maskActive {
					res, _, _ = r.masking.MaskToolResult(name, res)
				}
				r.recordToolAudit(name, !res.IsError, authCtx, started)
				return res
			}
		}
		r.recordToolAudit(name, false, authCtx, started)
		return core.ErrorResult(fmt.Errorf("unknown tool: %s", name))
	}
	s := r.config.State()
	if !isToolVisible(t.Name, s.Platform, s.AllowAgents) || !r.isFeatureToolEnabled(t.Name) {
		r.recordToolAudit(name, false, authCtx, started)
		return core.ErrorResult(fmt.Errorf("tool %q is disabled or unavailable on this platform", name))
	}
	if authCtx.Kind == "oauth" && !oauthHasControlScope(authCtx.Scope) && !IsReadOnlyToolCall(t, args) {
		r.recordToolAudit(name, false, authCtx, started)
		return core.ErrorResult(fmt.Errorf("OAuth scope %q is required for write/control tool %q", core.OAuthScopeControl, name))
	}
	res := t.Handler(args, authCtx)
	if r.plugins != nil && name != "plugins" {
		res = r.plugins.AfterToolCall(context.Background(), name, res, time.Since(started).Milliseconds())
	}
	if maskActive {
		res, _, _ = r.masking.MaskToolResult(name, res)
	}
	r.recordToolAudit(name, !res.IsError, authCtx, started)
	return res
}
