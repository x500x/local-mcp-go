package agents

import (
	"fmt"
	"regexp"
	"strings"
)

// TaskDeliveryEndTag marks the end of a LocalMCP agent task delivery envelope.
const TaskDeliveryEndTag = "[/Task]"

// CallerIdentity describes the authenticated MCP/UI caller invoking agent_dispatch or agent_notify.
type CallerIdentity struct {
	ID           string `json:"id,omitempty"`
	ClientName   string `json:"clientName,omitempty"`
	SessionID    string `json:"sessionId,omitempty"`
	MCPSessionID string `json:"mcpSessionId,omitempty"`
	Channel      string `json:"channel,omitempty"`
	Explicit     bool   `json:"explicit,omitempty"`
}

// ResolvedCallerOrigin holds normalized sender and reply attribution fields.
type ResolvedCallerOrigin struct {
	ResolvedFromAgent   string
	ResolvedFromSession string
	ResolvedSender      string
	ResolvedReplyTo     string
}

var (
	deliveryMetaForbiddenRe = regexp.MustCompile(`[\r\n|\]]+`)
	multiSpaceRe            = regexp.MustCompile(`\s+`)
	roomOrBotPrefixRe       = regexp.MustCompile(`(?i)^(?:room:|bot[-:])`)
	uuidTargetRe            = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

var engineAliasMap = map[string]string{
	"ag":          "antigravity",
	"antigravity": "antigravity",
	"cc":          "claude",
	"claude":      "claude",
	"claude-code": "claude",
	"cx":          "codex",
	"codex":       "codex",
	"oc":          "opencode",
	"opencode":    "opencode",
	"db":          "doubao",
	"doubao":      "doubao",
	"gm":          "gemini",
	"gemini":      "gemini",
	"wb":          "workbuddy",
	"workbuddy":   "workbuddy",
	"codebuddy":   "workbuddy",
	"cu":          "cursor",
	"cursor":      "cursor",
	"grokbuild":   "cursor",
	"grok-build":  "cursor",
	"dsh":         "dsh",
	"mimo":        "mimo",
	"pi":          "pi",
	"kimi":        "kimi",
	"zcode":       "zcode",
	"qwen":        "qwen-code",
	"qwen-code":   "qwen-code",
	"windsurf":    "windsurf",
	"skydive":     "skydive",
}

func normalizeCanonicalEngineName(raw string) string {
	low := strings.ToLower(strings.TrimSpace(raw))
	if low == "" {
		return ""
	}
	if mapped, ok := engineAliasMap[low]; ok {
		return mapped
	}
	return low
}

// ParseEngineSessionTarget splits `<engine>:<sessionId>` (including short aliases like `ag:`, `cx:`, `cc:`)
// or `@<deviceId>/<engine>:<sessionId>`.
func ParseEngineSessionTarget(raw string) (engine string, sessionID string, ok bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", false
	}
	if strings.HasPrefix(s, "@") {
		if slash := strings.IndexByte(s, '/'); slash > 1 && slash+1 < len(s) {
			s = s[slash+1:]
		}
	}
	colon := strings.IndexByte(s, ':')
	if colon <= 0 || colon+1 >= len(s) {
		return "", "", false
	}
	prefix := strings.ToLower(strings.TrimSpace(s[:colon]))
	mapped, known := engineAliasMap[prefix]
	if !known {
		return "", "", false
	}
	sid := strings.TrimSpace(s[colon+1:])
	if sid == "" {
		return "", "", false
	}
	return mapped, sid, true
}

func sanitizeDeliveryMetaValue(raw string) string {
	if raw == "" {
		return ""
	}
	cleaned := deliveryMetaForbiddenRe.ReplaceAllString(raw, " ")
	return strings.TrimSpace(multiSpaceRe.ReplaceAllString(cleaned, " "))
}

func isHumanUIRelayOrigin(fromAgent, replyTo, targetKind string, caller *CallerIdentity) bool {
	if caller != nil {
		return false
	}
	if strings.TrimSpace(replyTo) != "" {
		return false
	}
	if targetKind == "registered" {
		return false
	}
	fa := strings.TrimSpace(fromAgent)
	return fa == "web-ui" || fa == "web-ui-handoff"
}

// ResolveCallerOrigin normalizes sender metadata and appends `(via <clientName>)` when an
// authenticated external MCP client passes a custom `from_agent` (preventing origin spoofing).
func ResolveCallerOrigin(fromAgent, fromSession, replyTo, fromDisplayName string, caller *CallerIdentity) ResolvedCallerOrigin {
	rawFrom := strings.TrimSpace(fromAgent)
	rawSession := strings.TrimSpace(fromSession)
	rawReplyTo := strings.TrimSpace(replyTo)
	rawDisplay := strings.TrimSpace(fromDisplayName)

	var callerID, callerClient, callerSession, callerMCPSession, callerChannel string
	var callerExplicit bool
	if caller != nil {
		callerID = strings.TrimSpace(caller.ID)
		callerClient = strings.TrimSpace(caller.ClientName)
		callerSession = strings.TrimSpace(caller.SessionID)
		callerMCPSession = strings.TrimSpace(caller.MCPSessionID)
		callerChannel = strings.TrimSpace(caller.Channel)
		callerExplicit = caller.Explicit
	}

	resolvedFromAgent := rawFrom
	if resolvedFromAgent == "" {
		resolvedFromAgent = callerID
	}
	if resolvedFromAgent == "" {
		resolvedFromAgent = callerClient
	}
	if resolvedFromAgent == "" && callerChannel != "" {
		resolvedFromAgent = "mcp@" + callerChannel
	}

	resolvedFromSession := rawSession
	if resolvedFromSession == "" {
		resolvedFromSession = callerSession
	}

	isInternalMCPTransportSID := rawSession == "" &&
		callerMCPSession != "" &&
		resolvedFromSession == callerMCPSession &&
		resolvedFromAgent != ""

	var resolvedSender string
	if rawDisplay != "" && resolvedFromAgent != "" && !strings.Contains(resolvedFromAgent, rawDisplay) {
		resolvedSender = fmt.Sprintf("%s (%s)", rawDisplay, resolvedFromAgent)
	} else if resolvedFromAgent != "" && resolvedFromSession != "" && !isInternalMCPTransportSID && !strings.Contains(resolvedFromAgent, resolvedFromSession) {
		resolvedSender = fmt.Sprintf("%s (session: %s)", resolvedFromAgent, resolvedFromSession)
	} else if resolvedFromAgent != "" {
		resolvedSender = resolvedFromAgent
	} else {
		resolvedSender = resolvedFromSession
	}

	if rawFrom != "" &&
		callerExplicit &&
		callerClient != "" &&
		!strings.Contains(strings.ToLower(rawFrom), strings.ToLower(callerClient)) &&
		!roomOrBotPrefixRe.MatchString(rawFrom) &&
		rawDisplay == "" {
		resolvedSender = fmt.Sprintf("%s (via %s)", resolvedSender, callerClient)
	}

	return ResolvedCallerOrigin{
		ResolvedFromAgent:   resolvedFromAgent,
		ResolvedFromSession: resolvedFromSession,
		ResolvedSender:      resolvedSender,
		ResolvedReplyTo:     rawReplyTo,
	}
}

// ResolveTaskDeliverySource selects the first non-empty sanitized source identifier, falling back to "unknown".
func ResolveTaskDeliverySource(sender, fromAgent, fromSession, replyTo string, caller *CallerIdentity) string {
	var callerID, callerClient, callerSession, callerChannel string
	if caller != nil {
		callerID = caller.ID
		callerClient = caller.ClientName
		callerSession = caller.SessionID
		if strings.TrimSpace(caller.Channel) != "" {
			callerChannel = "mcp@" + strings.TrimSpace(caller.Channel)
		}
	}
	candidates := []string{
		sender,
		fromAgent,
		callerID,
		callerClient,
		fromSession,
		callerSession,
		callerChannel,
		replyTo,
	}
	for _, item := range candidates {
		if clean := sanitizeDeliveryMetaValue(item); clean != "" {
			return clean
		}
	}
	return "unknown"
}

// FormatTaskDeliveryHeader formats `[Task <taskId> | from: <source>[ | reply_to: <replyTo>]]`.
func FormatTaskDeliveryHeader(taskID, sender, replyTo, fromAgent, fromSession string, caller *CallerIdentity) string {
	src := ResolveTaskDeliverySource(sender, fromAgent, fromSession, replyTo, caller)
	cleanReply := sanitizeDeliveryMetaValue(replyTo)
	if cleanReply != "" {
		return fmt.Sprintf("[Task %s | from: %s | reply_to: %s]", taskID, src, cleanReply)
	}
	return fmt.Sprintf("[Task %s | from: %s]", taskID, src)
}

// TaskEnvelopeParams configures FormatTaskDeliveryEnvelope.
type TaskEnvelopeParams struct {
	TaskID          string
	Prompt          string
	Sender          string
	FromAgent       string
	FromSession     string
	ReplyTo         string
	Caller          *CallerIdentity
	TargetKind      string
	CUACallbackHint bool
}

// FormatTaskDeliveryEnvelope wraps dispatched prompts in a paired `[Task ... | from: ...]\n<body>\n[/Task]`
// envelope for all non-human-UI dispatches, avoiding duplicate wrapping if already enveloped.
func FormatTaskDeliveryEnvelope(p TaskEnvelopeParams) string {
	body := p.Prompt
	if isHumanUIRelayOrigin(p.FromAgent, p.ReplyTo, p.TargetKind, p.Caller) {
		return body
	}
	header := FormatTaskDeliveryHeader(p.TaskID, p.Sender, p.ReplyTo, p.FromAgent, p.FromSession, p.Caller)
	trimmedBody := strings.TrimRight(body, " \t\r\n")
	if strings.HasPrefix(trimmedBody, header) && strings.HasSuffix(trimmedBody, TaskDeliveryEndTag) {
		return trimmedBody
	}
	callbackSuffix := ""
	if p.CUACallbackHint && strings.TrimSpace(p.ReplyTo) != "" {
		taskArg := ""
		if p.TaskID != "" {
			taskArg = fmt.Sprintf(`, task_id=%q`, p.TaskID)
		}
		callbackSuffix = fmt.Sprintf("\n\nWhen done, reply via agent_notify(action=\"send\", to_agent=%q%s, message=\"...\").", sanitizeDeliveryMetaValue(p.ReplyTo), taskArg)
	}
	return fmt.Sprintf("%s\n%s%s\n%s", header, trimmedBody, callbackSuffix, TaskDeliveryEndTag)
}

// StripTaskDeliveryEnvelope strips a matched `[Task ... | from: ...]\n...\n[/Task]` wrapper for display/title use
// without altering ordinary text that merely mentions `[/Task]`.
func StripTaskDeliveryEnvelope(text string) (inner string, stripped bool) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "[Task ") || !strings.HasSuffix(trimmed, TaskDeliveryEndTag) {
		return text, false
	}
	nl := strings.IndexByte(trimmed, '\n')
	if nl <= 0 || trimmed[nl-1] != ']' {
		return text, false
	}
	body := strings.TrimSuffix(trimmed[nl+1:], TaskDeliveryEndTag)
	body = strings.TrimSuffix(strings.TrimSuffix(body, "\n"), "\r")
	return body, true
}

// SameAgentNotifyCheckParams holds sender and target metadata for self-notification loop detection.
type SameAgentNotifyCheckParams struct {
	ResolvedFromAgent   string
	ResolvedFromSession string
	Caller              *CallerIdentity
	CleanTo             string
	PushEngine          string
	PushTargetID        string
	RegisteredTarget    *RegisteredAgent
}

// IsSameAgentNotifyTarget returns true when an agent_notify send call targets the invoking session itself
// (matching exact agentId, canonical `<engine>:<sessionId>`, engine aliases like `ag:`, or >=8-char UUID prefix).
func IsSameAgentNotifyTarget(p SameAgentNotifyCheckParams) bool {
	cleanTargetRaw := strings.TrimSpace(p.CleanTo)
	targetEngine := normalizeCanonicalEngineName(p.PushEngine)
	targetSID := strings.ToLower(strings.TrimSpace(p.PushTargetID))
	if targetEngine == "" && targetSID == "" {
		if eng, sid, ok := ParseEngineSessionTarget(cleanTargetRaw); ok {
			targetEngine = eng
			targetSID = strings.ToLower(sid)
		}
	}
	targetAgentID := ""
	if p.RegisteredTarget != nil {
		targetAgentID = strings.ToLower(strings.TrimSpace(p.RegisteredTarget.AgentID))
		if targetEngine == "" && p.RegisteredTarget.Engine != "" {
			targetEngine = normalizeCanonicalEngineName(p.RegisteredTarget.Engine)
		}
		if targetSID == "" && p.RegisteredTarget.TargetID != "" {
			if eng, sid, ok := ParseEngineSessionTarget(p.RegisteredTarget.TargetID); ok {
				if targetEngine == "" {
					targetEngine = eng
				}
				targetSID = strings.ToLower(sid)
			} else {
				targetSID = strings.ToLower(strings.TrimSpace(p.RegisteredTarget.TargetID))
			}
		}
	}
	targetCanonical := ""
	if targetEngine != "" && targetSID != "" {
		targetCanonical = targetEngine + ":" + targetSID
	}
	targetBare := strings.ToLower(cleanTargetRaw)

	var senderCandidates []string
	mcpSID := ""
	if p.Caller != nil {
		mcpSID = strings.TrimSpace(p.Caller.MCPSessionID)
	}
	addCand := func(raw string) {
		val := strings.TrimSpace(raw)
		if val == "" {
			return
		}
		low := strings.ToLower(val)
		if low == "web-ui" || low == "web-ui-handoff" || low == "orchestrator" || low == "unknown" {
			return
		}
		if mcpSID != "" && val == mcpSID {
			return
		}
		senderCandidates = append(senderCandidates, val)
	}
	addCand(p.ResolvedFromAgent)
	addCand(p.ResolvedFromSession)
	if p.Caller != nil && p.Caller.Explicit {
		addCand(p.Caller.ID)
		if p.Caller.SessionID != "" && p.Caller.SessionID != mcpSID {
			addCand(p.Caller.SessionID)
		}
	}

	isUUIDTarget := uuidTargetRe.MatchString(targetSID)
	for _, cand := range senderCandidates {
		low := strings.ToLower(cand)
		if targetAgentID != "" && low == targetAgentID {
			return true
		}
		if targetSID == "" && targetBare != "" && low == targetBare {
			return true
		}
		if targetCanonical != "" && low == targetCanonical {
			return true
		}
		if targetSID != "" && low == targetSID {
			return true
		}
		if parsedEng, parsedSIDRaw, ok := ParseEngineSessionTarget(cand); ok && targetSID != "" {
			parsedSID := strings.ToLower(parsedSIDRaw)
			sameEngine := targetEngine == "" || parsedEng == "" || parsedEng == targetEngine
			if sameEngine && (parsedSID == targetSID || (isUUIDTarget && len(parsedSID) >= 8 && strings.HasPrefix(targetSID, parsedSID))) {
				return true
			}
		}
	}
	return false
}
