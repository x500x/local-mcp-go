package tools

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/x500x/local-mcp-go/internal/agents"
	"github.com/x500x/local-mcp-go/internal/core"
)

func callerIdentityFromAuth(auth *core.AuthService, authCtx core.AuthContext) *agents.CallerIdentity {
	kind := strings.TrimSpace(authCtx.Kind)
	if kind == "" || kind == "ui-cookie" {
		return nil
	}
	clientName := ""
	if auth != nil {
		clientName = auth.LookupCallerClientName(authCtx)
	}
	return &agents.CallerIdentity{
		ID:           authCtx.CallerID,
		ClientName:   clientName,
		SessionID:    authCtx.SessionID,
		MCPSessionID: authCtx.SessionID,
		Channel:      kind,
		Explicit:     authCtx.CallerID != "" || clientName != "",
	}
}

func buildAgentTools(cfg *core.RuntimeConfig, auth *core.AuthService, hub *agents.Hub) []ToolDef {
	return []ToolDef{
		{
			Name:        "agent_list",
			Description: "List engines, models, projects, sessions, tasks, and template.",
			ReadOnly:    true,
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"engine":           map[string]any{"type": "string"},
					"project":          map[string]any{"type": "string"},
					"from_agent":       map[string]any{"type": "string"},
					"include_sessions": map[string]any{"type": "boolean"},
					"limit":            map[string]any{"type": "integer", "minimum": 1, "maximum": 30},
				},
			},
			Handler: func(args map[string]any, _ core.AuthContext) core.ToolResult {
				return core.JSONResult(hub.ListOverview(strArg(args, "engine"), strArg(args, "project"), intArg(args, "limit", 20)))
			},
		},
		{
			Name:        "agent_project",
			Description: "List/create/register projects.",
			Destructive: true,
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":      map[string]any{"type": "string", "enum": []string{"list", "create", "register"}},
					"path":        map[string]any{"type": "string"},
					"name":        map[string]any{"type": "string"},
					"parent_dir":  map[string]any{"type": "string"},
					"git_init":    map[string]any{"type": "boolean"},
					"control_pin": map[string]any{"type": "string"},
				},
			},
			Handler: func(args map[string]any, authCtx core.AuthContext) core.ToolResult {
				action := strArg(args, "action")
				if action == "" {
					action = "list"
				}
				switch action {
				case "create":
					if !cfg.State().AllowWrites {
						return core.ErrorResult(fmt.Errorf("writes are disabled (ALLOW_WRITES=0)"))
					}
					if err := auth.VerifyControlPin(authCtx, strArg(args, "control_pin")); err != nil {
						return core.ErrorResult(err)
					}
					target := strArg(args, "path")
					if target == "" && strArg(args, "name") != "" {
						parent := strArg(args, "parent_dir")
						if parent == "" {
							st := cfg.State()
							if len(st.AllowedRoots) > 0 {
								parent = st.AllowedRoots[0]
							} else {
								parent = st.Cwd
							}
						}
						target = filepath.Join(parent, strArg(args, "name"))
					}
					resolved, err := cfg.ResolveAllowedPath(target, false, "write")
					if err != nil {
						return core.ErrorResult(err)
					}
					proj, err := agents.CreateProjectDirectory(resolved, boolArg(args, "git_init", true))
					if err != nil {
						return core.ErrorResult(err)
					}
					hub.RegisterProject(resolved)
					return core.JSONResult(map[string]any{"ok": true, "project": proj})
				case "register":
					if err := auth.VerifyControlPin(authCtx, strArg(args, "control_pin")); err != nil {
						return core.ErrorResult(err)
					}
					resolved, err := cfg.ResolveAllowedPath(strArg(args, "path"), true, "read")
					if err != nil {
						return core.ErrorResult(err)
					}
					hub.RegisterProject(resolved)
					return core.JSONResult(map[string]any{"ok": true, "registered": resolved})
				default:
					ov := hub.ListOverview("", "", 10)
					return core.JSONResult(map[string]any{"ok": true, "projects": ov["projects"]})
				}
			},
		},
		{
			Name:        "agent_register",
			Description: "Register/renew an agent.",
			Destructive: true,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"agent_id"},
				"properties": map[string]any{
					"agent_id":      map[string]any{"type": "string"},
					"aliases":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"engine":        map[string]any{"type": "string"},
					"role":          map[string]any{"type": "string"},
					"workspace":     map[string]any{"type": "string"},
					"delivery_mode": map[string]any{"type": "string", "enum": []string{"push", "inbox"}},
					"target_id":     map[string]any{"type": "string"},
					"status":        map[string]any{"type": "string"},
					"ttl_seconds":   map[string]any{"type": "integer", "minimum": 60, "maximum": 604800},
					"control_pin":   map[string]any{"type": "string"},
				},
			},
			Handler: func(args map[string]any, authCtx core.AuthContext) core.ToolResult {
				if err := auth.VerifyControlPin(authCtx, strArg(args, "control_pin")); err != nil {
					return core.ErrorResult(err)
				}
				id := strArg(args, "agent_id")
				if id == "" {
					return core.ErrorResult(fmt.Errorf("agent_id is required"))
				}
				ag := hub.RegisterAgent(
					id,
					strArg(args, "engine"),
					strArg(args, "role"),
					strArg(args, "workspace"),
					strArg(args, "delivery_mode"),
					strArg(args, "target_id"),
					strArg(args, "status"),
					strSliceArg(args, "aliases"),
					intArg(args, "ttl_seconds", 86400),
				)
				return core.JSONResult(map[string]any{"ok": true, "agent": ag})
			},
		},
		{
			Name:        "agent_dispatch",
			Description: "Dispatch a task to an agent or engine; returns taskId, status, and output.",
			Destructive: true,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"prompt"},
				"properties": map[string]any{
					"prompt":            map[string]any{"type": "string"},
					"engine":            map[string]any{"type": "string"},
					"target":            map[string]any{"type": "string"},
					"cwd":               map[string]any{"type": "string"},
					"model":             map[string]any{"type": "string"},
					"title":             map[string]any{"type": "string"},
					"preset":            map[string]any{"type": "string", "enum": []string{"handoff", "advisor", "committee"}},
					"from_agent":        map[string]any{"type": "string"},
					"from_session":      map[string]any{"type": "string"},
					"from_display_name": map[string]any{"type": "string"},
					"reply_to":          map[string]any{"type": "string"},
					"delivery_mode":     map[string]any{"type": "string", "enum": []string{"auto", "queue", "steer", "push", "inbox"}},
					"headless":          map[string]any{"type": "boolean"},
					"new_session":       map[string]any{"type": "boolean"},
					"interrupt":         map[string]any{"type": "boolean"},
					"wait_seconds":      map[string]any{"type": "integer", "minimum": 0, "maximum": 20},
					"wait_ms":           map[string]any{"type": "integer", "minimum": 0, "maximum": 20000},
					"after_seq":         map[string]any{"type": "integer", "minimum": 0},
					"control_pin":       map[string]any{"type": "string"},
				},
			},
			Handler: func(args map[string]any, authCtx core.AuthContext) core.ToolResult {
				if err := auth.VerifyControlPin(authCtx, strArg(args, "control_pin")); err != nil {
					return core.ErrorResult(err)
				}
				cwdArg := strArg(args, "cwd")
				var cwd string
				if cwdArg != "" {
					resolved, err := cfg.ResolveAllowedPath(cwdArg, true, "read")
					if err != nil {
						return core.ErrorResult(err)
					}
					cwd = resolved
				}
				afterSeq := intArg(args, "after_seq", 0)
				if afterSeq < 0 {
					afterSeq = 0
				}
				res, err := hub.DispatchWithCursor(agents.DispatchOptions{
					Prompt:          strArg(args, "prompt"),
					Engine:          strArg(args, "engine"),
					Target:          strArg(args, "target"),
					Cwd:             cwd,
					Model:           strArg(args, "model"),
					Title:           strArg(args, "title"),
					Preset:          strArg(args, "preset"),
					FromAgent:       strArg(args, "from_agent"),
					FromSession:     strArg(args, "from_session"),
					FromDisplayName: strArg(args, "from_display_name"),
					ReplyTo:         strArg(args, "reply_to"),
					DeliveryMode:    strArg(args, "delivery_mode"),
					Headless:        boolArg(args, "headless", false),
					Caller:          callerIdentityFromAuth(auth, authCtx),
					NewSession:      boolArg(args, "new_session", false),
					Interrupt:       boolArg(args, "interrupt", false),
					WaitSeconds:     intArg(args, "wait_seconds", 0),
					WaitMs:          intArg(args, "wait_ms", 0),
					AfterSeq:        uint64(afterSeq),
				})
				if err != nil {
					return core.ErrorResult(err)
				}
				out := map[string]any{
					"ok":           true,
					"task":         res.Task,
					"after_seq":    res.AfterSeq,
					"next_poll_ms": res.NextPollMs,
				}
				if len(res.Events) > 0 {
					out["events"] = res.Events
				}
				if res.Steer != nil {
					out["steer"] = res.Steer
				}
				return core.JSONResult(out)
			},
		},
		{
			Name:        "agent_result",
			Description: "Query, cancel, or report task results; returns status, result, and sessionId.",
			Destructive: true,
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"task_id"},
				"properties": map[string]any{
					"task_id":       map[string]any{"type": "string"},
					"action":        map[string]any{"type": "string", "enum": []string{"get", "cancel", "complete", "fail", "input_required"}},
					"result_text":   map[string]any{"type": "string"},
					"message":       map[string]any{"type": "string"},
					"output_cursor": map[string]any{"type": "integer", "minimum": 0},
					"max_chars":     map[string]any{"type": "integer", "minimum": 200, "maximum": 32000},
					"control_pin":   map[string]any{"type": "string"},
				},
			},
			Handler: func(args map[string]any, authCtx core.AuthContext) core.ToolResult {
				action := strArg(args, "action")
				if action == "" {
					action = "get"
				}
				if action != "get" {
					if err := auth.VerifyControlPin(authCtx, strArg(args, "control_pin")); err != nil {
						return core.ErrorResult(err)
					}
				}
				res, err := hub.GetOrUpdateTask(
					strArg(args, "task_id"),
					action,
					strArg(args, "result_text"),
					strArg(args, "message"),
					intArg(args, "output_cursor", 0),
					intArg(args, "max_chars", 16000),
				)
				if err != nil {
					return core.ErrorResult(err)
				}
				return core.JSONResult(res)
			},
		},
		{
			Name:        "agent_notify",
			Description: "Send notifications, read inbox, or read session history (session_read with pagination).",
			Destructive: true,
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":        map[string]any{"type": "string", "enum": []string{"send", "inbox", "session_read"}},
					"from_agent":    map[string]any{"type": "string"},
					"from_session":  map[string]any{"type": "string"},
					"to_agent":      map[string]any{"type": "string"},
					"engine":        map[string]any{"type": "string"},
					"task_id":       map[string]any{"type": "string"},
					"title":         map[string]any{"type": "string"},
					"message":       map[string]any{"type": "string"},
					"delivery_mode": map[string]any{"type": "string", "enum": []string{"auto", "queue", "steer", "push", "inbox"}},
					"headless":      map[string]any{"type": "boolean"},
					"include_read":  map[string]any{"type": "boolean"},
					"mark_read":     map[string]any{"type": "boolean"},
					"before":        map[string]any{"type": "integer", "minimum": 1},
					"limit":         map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
					"wait_ms":       map[string]any{"type": "integer", "minimum": 0, "maximum": 20000},
					"after_seq":     map[string]any{"type": "integer", "minimum": 0},
					"control_pin":   map[string]any{"type": "string"},
				},
			},
			Handler: func(args map[string]any, authCtx core.AuthContext) core.ToolResult {
				action := strArg(args, "action")
				if action == "" {
					action = "inbox"
				}
				if action == "session_read" {
					res, err := hub.ReadSession(strArg(args, "to_agent"), strArg(args, "engine"), intArg(args, "limit", 12), intArg(args, "before", 0))
					if err != nil {
						return core.ErrorResult(err)
					}
					return core.JSONResult(res)
				}
				if action == "send" {
					if err := auth.VerifyControlPin(authCtx, strArg(args, "control_pin")); err != nil {
						return core.ErrorResult(err)
					}
					afterSeq := intArg(args, "after_seq", 0)
					if afterSeq < 0 {
						afterSeq = 0
					}
					nres := hub.NotifySendWithOptions(agents.NotifyOptions{
						FromAgent:    strArg(args, "from_agent"),
						FromSession:  strArg(args, "from_session"),
						ToAgent:      strArg(args, "to_agent"),
						Engine:       strArg(args, "engine"),
						TaskID:       strArg(args, "task_id"),
						Title:        strArg(args, "title"),
						Message:      strArg(args, "message"),
						DeliveryMode: strArg(args, "delivery_mode"),
						Headless:     boolArg(args, "headless", false),
						Caller:       callerIdentityFromAuth(auth, authCtx),
						WaitMs:       intArg(args, "wait_ms", 0),
						AfterSeq:     uint64(afterSeq),
					})
					if nres.Skipped {
						return core.JSONResult(map[string]any{
							"ok":        true,
							"skipped":   true,
							"action":    "send",
							"toAgent":   nres.ToAgent,
							"sessionId": nres.SessionID,
							"delivery":  nres.Delivery,
							"reason":    nres.Reason,
							"message":   "Skipped self-notification: sender and target resolve to the same session.",
						})
					}
					out := map[string]any{
						"ok":           true,
						"message":      nres.Message,
						"after_seq":    nres.AfterSeq,
						"next_poll_ms": nres.NextPollMs,
					}
					if len(nres.Events) > 0 {
						out["events"] = nres.Events
					}
					if nres.Steer != nil {
						out["steer"] = nres.Steer
					}
					return core.JSONResult(out)
				}
				msgs := hub.NotifyInbox(strArg(args, "to_agent"), boolArg(args, "include_read", false), boolArg(args, "mark_read", true), intArg(args, "limit", 50))
				return core.JSONResult(map[string]any{"ok": true, "messages": msgs, "count": len(msgs)})
			},
		},
	}
}
