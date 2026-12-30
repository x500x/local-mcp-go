package agents

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/sessions"
)

// RegisteredAgent represents an explicitly registered external or local agent.
type RegisteredAgent struct {
	AgentID      string   `json:"agentId"`
	Aliases      []string `json:"aliases"`
	Engine       string   `json:"engine"`
	Role         string   `json:"role"`
	Workspace    string   `json:"workspace"`
	DeliveryMode string   `json:"deliveryMode"`
	TargetID     string   `json:"targetId"`
	Status       string   `json:"status"`
	RegisteredAt string   `json:"registeredAt"`
	LastSeenAt   string   `json:"lastSeenAt"`
	ExpiresAt    string   `json:"expiresAt"`
}

// DispatchedTask tracks a background or synchronous task dispatched to an engine.
type DispatchedTask struct {
	TaskID     string            `json:"taskId"`
	Engine     string            `json:"engine"`
	Target     string            `json:"target,omitempty"`
	SessionID  string            `json:"sessionId,omitempty"`
	Title      string            `json:"title,omitempty"`
	Cwd        string            `json:"cwd"`
	Prompt     string            `json:"prompt"`
	Status     string            `json:"status"` // "queued", "running", "completed", "failed", "cancelled", "input_required"
	Output     string            `json:"output"`
	Error      string            `json:"error,omitempty"`
	QuotaError *QuotaErrorSignal `json:"quotaError,omitempty"`
	CreatedAt  string            `json:"createdAt"`
	UpdatedAt  string            `json:"updatedAt"`
	cancelFn   context.CancelFunc
}

// InboxMessage represents a cross-agent notification message.
type InboxMessage struct {
	ID        string `json:"id"`
	FromAgent string `json:"fromAgent"`
	ToAgent   string `json:"toAgent"`
	TaskID    string `json:"taskId,omitempty"`
	Title     string `json:"title,omitempty"`
	Message   string `json:"message"`
	Read      bool   `json:"read"`
	CreatedAt string `json:"createdAt"`
}

// DispatchOptions defines inputs for Dispatch.
type DispatchOptions struct {
	Prompt          string
	Engine          string
	Target          string
	Cwd             string
	Model           string
	Title           string
	Preset          string
	FromAgent       string
	FromSession     string
	FromDisplayName string
	ReplyTo         string
	DeliveryMode    string
	Headless        bool
	Caller          *CallerIdentity
	NewSession      bool
	Interrupt       bool
	WaitSeconds     int
	WaitMs          int
	AfterSeq        uint64
}

// HubEvent records a monotonic task-completion or inbox-notification event for cursor-based waiting.
type HubEvent struct {
	Seq       uint64 `json:"seq"`
	Kind      string `json:"kind"` // "task_done", "notify"
	TaskID    string `json:"taskId,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
	FromAgent string `json:"fromAgent,omitempty"`
	ToAgent   string `json:"toAgent,omitempty"`
	Status    string `json:"status,omitempty"`
	Message   string `json:"message,omitempty"`
	CreatedAt string `json:"createdAt"`
}

// DispatchResult bundles a DispatchedTask with incremental wait cursor hints.
type DispatchResult struct {
	Task       *DispatchedTask   `json:"task"`
	AfterSeq   uint64            `json:"after_seq"`
	NextPollMs int               `json:"next_poll_ms"`
	Events     []HubEvent        `json:"events,omitempty"`
	Steer      *CodexSteerResult `json:"steer,omitempty"`
}

// SkydiveRunFunc executes an in-process Skydive visual desktop task when engine="skydive" is dispatched.
type SkydiveRunFunc func(ctx context.Context, prompt, model, folder string, newSession bool, onChunk func(string)) (output string, sessionID string, err error)

// Hub coordinates multi-engine discovery, project registry, task dispatch, and cross-agent inbox.
type Hub struct {
	config       *core.RuntimeConfig
	sessionIndex *sessions.Index

	mu                 sync.RWMutex
	skydiveRun         SkydiveRunFunc
	hideWinResolver    func(bool) bool
	registeredAgents   map[string]*RegisteredAgent
	registeredProjects []string
	tasks              map[string]*DispatchedTask
	inbox              []InboxMessage
	eventSeq           uint64
	events             []HubEvent
	eventWaiters       map[chan struct{}]struct{}
}

// NewHub initializes an AgentHub backed by artifactDir.
func NewHub(config *core.RuntimeConfig, sessionIndex *sessions.Index) *Hub {
	h := &Hub{
		config:           config,
		sessionIndex:     sessionIndex,
		registeredAgents: make(map[string]*RegisteredAgent),
		tasks:            make(map[string]*DispatchedTask),
		inbox:            make([]InboxMessage, 0),
		events:           make([]HubEvent, 0, 64),
		eventWaiters:     make(map[chan struct{}]struct{}),
	}
	h.loadState()
	return h
}

func (h *Hub) emitEventLocked(ev HubEvent) {
	h.eventSeq++
	ev.Seq = h.eventSeq
	if ev.CreatedAt == "" {
		ev.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	h.events = append(h.events, ev)
	if len(h.events) > 256 {
		h.events = h.events[len(h.events)-256:]
	}
	for ch := range h.eventWaiters {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// WaitForEvents performs event-driven short waiting (0..20000ms) for events newer than afterSeq.
func (h *Hub) WaitForEvents(waitMs int, afterSeq uint64, match func(HubEvent) bool) ([]HubEvent, uint64) {
	if waitMs < 0 {
		waitMs = 0
	}
	if waitMs > 20000 {
		waitMs = 20000
	}
	collectLocked := func() ([]HubEvent, uint64) {
		var matched []HubEvent
		for _, ev := range h.events {
			if ev.Seq <= afterSeq {
				continue
			}
			if match == nil || match(ev) {
				matched = append(matched, ev)
			}
		}
		return matched, h.eventSeq
	}

	h.mu.Lock()
	matched, seq := collectLocked()
	if len(matched) > 0 || waitMs == 0 {
		h.mu.Unlock()
		return matched, seq
	}
	ch := make(chan struct{}, 1)
	h.eventWaiters[ch] = struct{}{}
	h.mu.Unlock()

	defer func() {
		h.mu.Lock()
		delete(h.eventWaiters, ch)
		h.mu.Unlock()
	}()

	timer := time.NewTimer(time.Duration(waitMs) * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case <-ch:
			h.mu.Lock()
			matched, seq = collectLocked()
			h.mu.Unlock()
			if len(matched) > 0 {
				return matched, seq
			}
		case <-timer.C:
			h.mu.RLock()
			matched, seq = collectLocked()
			h.mu.RUnlock()
			return matched, seq
		}
	}
}

func (h *Hub) stateFilePath() string {
	return filepath.Join(h.config.State().ArtifactDir, "agent-hub-state.json")
}

func (h *Hub) loadState() {
	b, err := os.ReadFile(h.stateFilePath())
	if err != nil {
		return
	}
	var saved struct {
		RegisteredAgents   map[string]*RegisteredAgent `json:"registeredAgents"`
		RegisteredProjects []string                    `json:"registeredProjects"`
		Inbox              []InboxMessage              `json:"inbox"`
	}
	if json.Unmarshal(b, &saved) == nil {
		if saved.RegisteredAgents != nil {
			h.registeredAgents = saved.RegisteredAgents
		}
		h.registeredProjects = saved.RegisteredProjects
		h.inbox = saved.Inbox
	}
}

func (h *Hub) saveStateLocked() {
	payload := map[string]any{
		"registeredAgents":   h.registeredAgents,
		"registeredProjects": h.registeredProjects,
		"inbox":              h.inbox,
	}
	if data, err := json.MarshalIndent(payload, "", "  "); err == nil {
		_ = os.MkdirAll(h.config.State().ArtifactDir, 0o700)
		_ = os.WriteFile(h.stateFilePath(), data, 0o600)
	}
}

func newID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}

// SetHideWindowsResolver overrides task window hiding when an interactive visual engine (such as Skydive) is active.
func (h *Hub) SetHideWindowsResolver(fn func(defaultHide bool) bool) {
	h.mu.Lock()
	h.hideWinResolver = fn
	h.mu.Unlock()
}

// SetSkydiveRunner registers the built-in Skydive visual desktop runner for engine="skydive".
func (h *Hub) SetSkydiveRunner(fn SkydiveRunFunc) {
	h.mu.Lock()
	h.skydiveRun = fn
	h.mu.Unlock()
}

// SessionIndex exposes the underlying session index.
func (h *Hub) SessionIndex() *sessions.Index {
	return h.sessionIndex
}

// ListOverview implements agent_list.
func (h *Hub) ListOverview(engineFilter, projectFilter string, limit int) map[string]any {
	if limit <= 0 || limit > 30 {
		limit = 20
	}
	s := h.config.State()
	disabledMap := make(map[string]struct{}, len(s.DisabledSessionEngines))
	for _, e := range s.DisabledSessionEngines {
		disabledMap[e] = struct{}{}
	}
	allSessions, totalSessions := h.sessionIndex.List(sessions.ListOptions{
		Engine:          engineFilter,
		Project:         projectFilter,
		DisabledEngines: disabledMap,
	})
	counts := make(map[string]int)
	for _, sess := range allSessions {
		counts[sess.Engine]++
	}
	engines := DetectEngines(counts)

	h.mu.RLock()
	regProjects := append([]string(nil), h.registeredProjects...)
	regAgents := make([]*RegisteredAgent, 0, len(h.registeredAgents))
	for _, a := range h.registeredAgents {
		cp := *a
		regAgents = append(regAgents, &cp)
	}
	recentTasks := make([]map[string]any, 0, len(h.tasks))
	for _, t := range h.tasks {
		recentTasks = append(recentTasks, map[string]any{
			"taskId":    t.TaskID,
			"engine":    t.Engine,
			"title":     t.Title,
			"cwd":       t.Cwd,
			"status":    t.Status,
			"updatedAt": t.UpdatedAt,
		})
	}
	h.mu.RUnlock()

	projects := DiscoverProjects(s.AllowedRoots, allSessions, regProjects)
	shownSessions := allSessions
	if len(shownSessions) > limit {
		shownSessions = shownSessions[:limit]
	}

	return map[string]any{
		"ok":                 true,
		"engines":            engines,
		"projects":           projects,
		"registered":         regAgents,
		"discoveredSessions": shownSessions,
		"totalSessions":      totalSessions,
		"sessionsTruncated":  totalSessions > len(shownSessions),
		"recentTasks":        recentTasks,
		"totalTasks":         len(recentTasks),
	}
}

// QuotaOverview returns engine availability & quota metrics for /__local_admin/quota and /admin.
func (h *Hub) QuotaOverview() map[string]any {
	h.mu.RLock()
	totalTasks := len(h.tasks)
	runningTasks := 0
	for _, t := range h.tasks {
		if t.Status == "running" || t.Status == "queued" {
			runningTasks++
		}
	}
	regAgents := len(h.registeredAgents)
	h.mu.RUnlock()
	return map[string]any{
		"updatedAt":        time.Now().UTC().Format(time.RFC3339),
		"engines":          DetectEngines(h.sessionIndex.CountsByEngine()),
		"totalTasks":       totalTasks,
		"runningTasks":     runningTasks,
		"registeredAgents": regAgents,
	}
}

// RegisterAgent registers or renews an agent entry.
func (h *Hub) RegisterAgent(id, engine, role, workspace, deliveryMode, targetID, status string, aliases []string, ttlSeconds int) *RegisteredAgent {
	if ttlSeconds <= 0 {
		ttlSeconds = 86400
	}
	if deliveryMode == "" {
		deliveryMode = "inbox"
	}
	if status == "" {
		status = "idle"
	}
	now := time.Now().UTC()
	ag := &RegisteredAgent{
		AgentID:      id,
		Aliases:      aliases,
		Engine:       engine,
		Role:         role,
		Workspace:    workspace,
		DeliveryMode: deliveryMode,
		TargetID:     targetID,
		Status:       status,
		RegisteredAt: now.Format(time.RFC3339),
		LastSeenAt:   now.Format(time.RFC3339),
		ExpiresAt:    now.Add(time.Duration(ttlSeconds) * time.Second).Format(time.RFC3339),
	}
	h.mu.Lock()
	h.registeredAgents[id] = ag
	h.saveStateLocked()
	h.mu.Unlock()
	return ag
}

// RegisterProject adds a project path to the persistent project registry.
func (h *Hub) RegisterProject(path string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	clean := filepath.Clean(path)
	if !containsStr(h.registeredProjects, clean) {
		h.registeredProjects = append(h.registeredProjects, clean)
		h.saveStateLocked()
	}
}

// Dispatch launches a task against a local CLI coding engine (claude, codex, opencode, gemini, etc.).
func (h *Hub) Dispatch(opts DispatchOptions) (*DispatchedTask, error) {
	res, err := h.DispatchWithCursor(opts)
	if err != nil {
		return nil, err
	}
	return res.Task, nil
}

// DispatchWithCursor launches a task and supports event-driven short waiting via wait_ms (0..20000ms) and after_seq.
func (h *Hub) DispatchWithCursor(opts DispatchOptions) (*DispatchResult, error) {
	if strings.TrimSpace(opts.Prompt) == "" {
		return nil, fmt.Errorf("prompt is required")
	}
	engine := strings.ToLower(strings.TrimSpace(opts.Engine))
	sessionID := ""
	targetKind := "engine"
	var regTarget *RegisteredAgent

	cleanTarget := strings.TrimSpace(opts.Target)
	if cleanTarget != "" {
		h.mu.RLock()
		for _, ag := range h.registeredAgents {
			if strings.EqualFold(ag.AgentID, cleanTarget) {
				cp := *ag
				regTarget = &cp
				break
			}
			for _, al := range ag.Aliases {
				if strings.EqualFold(al, cleanTarget) {
					cp := *ag
					regTarget = &cp
					break
				}
			}
			if regTarget != nil {
				break
			}
		}
		h.mu.RUnlock()
	}

	if regTarget != nil {
		targetKind = "registered"
		if engine == "" && regTarget.Engine != "" {
			engine = normalizeCanonicalEngineName(regTarget.Engine)
		}
		if regTarget.TargetID != "" {
			if pEng, pSID, ok := ParseEngineSessionTarget(regTarget.TargetID); ok {
				if engine == "" {
					engine = pEng
				}
				sessionID = pSID
			} else {
				sessionID = regTarget.TargetID
			}
		}
	} else if cleanTarget != "" {
		if pEng, pSID, ok := ParseEngineSessionTarget(cleanTarget); ok {
			if engine == "" {
				engine = pEng
			}
			sessionID = pSID
			targetKind = "session"
		} else if strings.Contains(cleanTarget, ":") {
			parts := strings.SplitN(cleanTarget, ":", 2)
			if engine == "" {
				engine = normalizeCanonicalEngineName(parts[0])
			}
			sessionID = parts[1]
			targetKind = "session"
		}
	}
	if engine != "" {
		engine = normalizeCanonicalEngineName(engine)
	}

	taskID := newID("task")
	origin := ResolveCallerOrigin(opts.FromAgent, opts.FromSession, opts.ReplyTo, opts.FromDisplayName, opts.Caller)
	if origin.ResolvedFromAgent == "" && origin.ResolvedFromSession == "" && opts.Caller == nil {
		if envEng, envSID := core.DetectCallerSessionID(os.Getenv); envEng != "" && envSID != "" {
			origin = ResolveCallerOrigin(envEng+":"+envSID, envSID, opts.ReplyTo, opts.FromDisplayName, nil)
		}
	}
	outboundPrompt := FormatTaskDeliveryEnvelope(TaskEnvelopeParams{
		TaskID:      taskID,
		Prompt:      opts.Prompt,
		Sender:      origin.ResolvedSender,
		FromAgent:   origin.ResolvedFromAgent,
		FromSession: origin.ResolvedFromSession,
		ReplyTo:     origin.ResolvedReplyTo,
		Caller:      opts.Caller,
		TargetKind:  targetKind,
	})

	// Registered inbox-mode agent: enqueue enveloped task directly into cross-agent inbox.
	if regTarget != nil && (strings.EqualFold(regTarget.DeliveryMode, "inbox") || strings.EqualFold(opts.DeliveryMode, "inbox")) {
		now := time.Now().UTC().Format(time.RFC3339)
		title := opts.Title
		if title == "" {
			title = opts.Prompt
			if len([]rune(title)) > 64 {
				title = string([]rune(title)[:64]) + "..."
			}
		}
		task := &DispatchedTask{
			TaskID:    taskID,
			Engine:    regTarget.Engine,
			Target:    regTarget.AgentID,
			SessionID: regTarget.AgentID,
			Title:     title,
			Cwd:       regTarget.Workspace,
			Prompt:    outboundPrompt,
			Status:    "queued",
			CreatedAt: now,
			UpdatedAt: now,
		}
		msg := InboxMessage{
			ID:        newID("msg"),
			FromAgent: ResolveTaskDeliverySource(origin.ResolvedSender, origin.ResolvedFromAgent, origin.ResolvedFromSession, origin.ResolvedReplyTo, opts.Caller),
			ToAgent:   regTarget.AgentID,
			TaskID:    taskID,
			Title:     title,
			Message:   outboundPrompt,
			CreatedAt: now,
		}
		h.mu.Lock()
		h.tasks[taskID] = task
		h.inbox = append(h.inbox, msg)
		if len(h.inbox) > 500 {
			h.inbox = h.inbox[len(h.inbox)-500:]
		}
		h.emitEventLocked(HubEvent{
			Kind:      "notify",
			TaskID:    taskID,
			FromAgent: msg.FromAgent,
			ToAgent:   regTarget.AgentID,
			Message:   outboundPrompt,
			CreatedAt: now,
		})
		curSeq := h.eventSeq
		h.saveStateLocked()
		cp := *task
		h.mu.Unlock()
		return &DispatchResult{
			Task:       &cp,
			AfterSeq:   curSeq,
			NextPollMs: 2000,
		}, nil
	}

	if engine == "" {
		// Pick first available push-capable engine
		for _, eng := range DetectEngines(nil) {
			if eng.Available && eng.SupportsPush {
				engine = eng.Engine
				break
			}
		}
	}
	if engine == "" {
		return nil, fmt.Errorf("no available local coding agent engine found")
	}
	var skydiveRunner SkydiveRunFunc
	if engine == "skydive" {
		st := h.config.State()
		if !st.AllowGui {
			return nil, fmt.Errorf("skydive engine requires ALLOW_GUI=1")
		}
		if !st.AllowScreenshot {
			return nil, fmt.Errorf("skydive engine requires ALLOW_SCREENSHOT=1")
		}
		h.mu.RLock()
		skydiveRunner = h.skydiveRun
		h.mu.RUnlock()
		if skydiveRunner == nil {
			return nil, fmt.Errorf("skydive engine is not initialized")
		}
	}

	cwd := core.NormalizeCrossPlatformPath(opts.Cwd)
	if cwd != "" {
		st, err := os.Stat(cwd)
		if err != nil || !st.IsDir() {
			return nil, fmt.Errorf("explicit workspace/cwd does not exist or is not a directory: %s", cwd)
		}
	} else {
		if (engine == "workbuddy" || engine == "codebuddy") && !opts.NewSession && sessionID != "" {
			if wbCtx := FindWorkBuddySessionContext("", sessionID, os.Getenv); wbCtx != nil && wbCtx.Cwd != "" {
				if st, err := os.Stat(wbCtx.Cwd); err == nil && st.IsDir() {
					cwd = wbCtx.Cwd
				}
			}
		}
		if cwd == "" && regTarget != nil && regTarget.Workspace != "" {
			if st, err := os.Stat(regTarget.Workspace); err == nil && st.IsDir() {
				cwd = regTarget.Workspace
			}
		}
		if cwd == "" {
			roots := h.config.State().AllowedRoots
			if len(roots) > 0 {
				cwd = roots[0]
			} else {
				cwd = h.config.State().Cwd
			}
		}
	}
	if sessionID == "" {
		sessionID = taskID
	}
	now := time.Now().UTC().Format(time.RFC3339)
	title := opts.Title
	if title == "" {
		title = opts.Prompt
		if len([]rune(title)) > 64 {
			title = string([]rune(title)[:64]) + "..."
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	task := &DispatchedTask{
		TaskID:    taskID,
		Engine:    engine,
		Target:    opts.Target,
		SessionID: sessionID,
		Title:     title,
		Cwd:       cwd,
		Prompt:    outboundPrompt,
		Status:    "running",
		CreatedAt: now,
		UpdatedAt: now,
		cancelFn:  cancel,
	}

	h.mu.Lock()
	// Evict stale finished/input_required tasks so they never block capacity or subsequent dispatches.
	if len(h.tasks) >= 32 {
		var oldestID, oldestAt string
		for id, t := range h.tasks {
			if t.Status == "running" || t.Status == "queued" {
				continue
			}
			if oldestID == "" || t.UpdatedAt < oldestAt {
				oldestID = id
				oldestAt = t.UpdatedAt
			}
		}
		if oldestID != "" {
			delete(h.tasks, oldestID)
		}
	}
	h.tasks[taskID] = task
	startSeq := h.eventSeq
	h.mu.Unlock()

	const maxTaskOutputBytes = 256 * 1024
	hideTaskWindows := true
	if h.config != nil {
		hideTaskWindows = h.config.State().HideTaskWindows
	}
	h.mu.RLock()
	hwFn := h.hideWinResolver
	h.mu.RUnlock()
	if hwFn != nil {
		hideTaskWindows = hwFn(hideTaskWindows)
	}
	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		defer cancel()
		onChunk := func(chunk string) {
			if chunk == "" {
				return
			}
			h.mu.Lock()
			task.Output = core.TrimUTF8TailBytes(task.Output+chunk, maxTaskOutputBytes)
			task.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
			h.mu.Unlock()
		}
		var (
			out         string
			capturedSID string
			err         error
		)
		if engine == "skydive" && skydiveRunner != nil {
			out, capturedSID, err = skydiveRunner(ctx, outboundPrompt, opts.Model, cwd, opts.NewSession, onChunk)
		} else {
			out, capturedSID, err = runEngineCommand(ctx, engine, cwd, outboundPrompt, sessionID, opts.Model, opts.NewSession, hideTaskWindows, onChunk)
		}
		h.mu.Lock()
		if capturedSID != "" {
			task.SessionID = capturedSID
		}
		if out != "" && task.Output == "" {
			task.Output = core.TrimUTF8TailBytes(out, maxTaskOutputBytes)
		}
		task.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		if ctx.Err() == context.Canceled {
			task.Status = "cancelled"
		} else if vErr, qSig := ValidateAssistantCompletion(engine, task.Output, err, opts.Model); vErr != nil {
			task.Status = "failed"
			task.Error = vErr.Error()
			task.QuotaError = qSig
		} else {
			task.Status = "completed"
		}
		h.emitEventLocked(HubEvent{
			Kind:      "task_done",
			TaskID:    task.TaskID,
			SessionID: task.SessionID,
			ToAgent:   origin.ResolvedFromAgent,
			Status:    task.Status,
		})
		h.mu.Unlock()
	}()

	var steerOut *CodexSteerResult
	if engine == "codex" && !opts.NewSession && !strings.HasPrefix(sessionID, "task_") &&
		(strings.EqualFold(opts.DeliveryMode, "steer") || opts.DeliveryMode == "" || strings.EqualFold(opts.DeliveryMode, "auto")) {
		headless := opts.Headless
		if h.config != nil && !h.config.State().AllowGui {
			headless = true
		}
		sr := SteerQueuedCodexDesktopMessage(ctx, CodexSteerOptions{
			ThreadID:     sessionID,
			Prompt:       outboundPrompt,
			DeliveryMode: opts.DeliveryMode,
			Headless:     headless,
		})
		if sr.Attempted || strings.EqualFold(opts.DeliveryMode, "steer") {
			steerOut = &sr
		}
	}

	waitMs := opts.WaitMs
	if waitMs <= 0 && opts.WaitSeconds > 0 {
		waitMs = opts.WaitSeconds * 1000
	}
	if waitMs > 20000 {
		waitMs = 20000
	}
	cursor := opts.AfterSeq
	if cursor == 0 {
		cursor = startSeq
	}
	var matchedEvents []HubEvent
	var curSeq uint64
	if waitMs > 0 {
		matchedEvents, curSeq = h.WaitForEvents(waitMs, cursor, func(ev HubEvent) bool {
			return ev.TaskID == taskID || (origin.ResolvedFromAgent != "" && ev.Kind == "notify" && strings.EqualFold(ev.ToAgent, origin.ResolvedFromAgent))
		})
	} else {
		h.mu.RLock()
		curSeq = h.eventSeq
		h.mu.RUnlock()
	}

	h.mu.RLock()
	cp := *task
	if curSeq < h.eventSeq {
		curSeq = h.eventSeq
	}
	h.mu.RUnlock()
	nextPollMs := 0
	if cp.Status == "running" || cp.Status == "queued" {
		nextPollMs = 2000
	}
	return &DispatchResult{
		Task:       &cp,
		AfterSeq:   curSeq,
		NextPollMs: nextPollMs,
		Events:     matchedEvents,
		Steer:      steerOut,
	}, nil
}

// CursorStreamState tracks stream-json parsing state for headless desktop-IDE CLIs (e.g. cursor-agent).
type CursorStreamState struct {
	SessionID    string
	FinalMessage string
	ErrorMessage string
	AbortError   string
}

func extractCursorContentText(raw any) string {
	switch v := raw.(type) {
	case string:
		return v
	case []any:
		var parts []string
		for _, item := range v {
			switch blk := item.(type) {
			case string:
				if strings.TrimSpace(blk) != "" {
					parts = append(parts, blk)
				}
			case map[string]any:
				if bt, _ := blk["type"].(string); bt == "" || bt == "text" {
					if txt, _ := blk["text"].(string); strings.TrimSpace(txt) != "" {
						parts = append(parts, txt)
					}
				}
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

func extractCursorErrorText(raw any) string {
	switch v := raw.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(v)
	case map[string]any:
		for _, k := range []string{"message", "error", "detail", "result"} {
			if s, ok := v[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
			if sub, ok := v[k].(map[string]any); ok {
				if s, ok := sub["message"].(string); ok && strings.TrimSpace(s) != "" {
					return strings.TrimSpace(s)
				}
			}
		}
		if b, err := json.Marshal(v); err == nil {
			return string(b)
		}
	}
	return strings.TrimSpace(fmt.Sprint(raw))
}

// ParseCursorStreamLine parses a single NDJSON (`--output-format stream-json`) or fallback text line
// emitted by headless Cursor CLI (`cursor-agent` / `cursor`).
func ParseCursorStreamLine(line string, state *CursorStreamState, stream string) {
	if state == nil {
		return
	}
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return
	}
	if strings.HasPrefix(trimmed, "{") {
		var obj map[string]any
		if json.Unmarshal([]byte(trimmed), &obj) == nil && obj != nil {
			for _, sk := range []string{"session_id", "sessionId", "chat_id", "chatId", "thread_id", "conversation_id"} {
				if sid, ok := obj[sk].(string); ok && strings.TrimSpace(sid) != "" {
					state.SessionID = strings.TrimSpace(sid)
					break
				}
			}
			typ, _ := obj["type"].(string)
			switch typ {
			case "assistant":
				var txt string
				if msg, ok := obj["message"].(map[string]any); ok {
					txt = extractCursorContentText(msg["content"])
				}
				if txt == "" {
					txt = extractCursorContentText(obj["content"])
				}
				if txt == "" {
					if s, ok := obj["text"].(string); ok {
						txt = s
					}
				}
				if strings.TrimSpace(txt) != "" {
					state.FinalMessage = txt
				}
				return
			case "result":
				isErr, _ := obj["is_error"].(bool)
				subtype, _ := obj["subtype"].(string)
				if isErr || strings.EqualFold(subtype, "error") {
					errMsg := extractCursorErrorText(obj["error"])
					if errMsg == "" {
						errMsg = extractCursorErrorText(obj["result"])
					}
					if errMsg == "" {
						errMsg = extractCursorErrorText(obj["message"])
					}
					if errMsg == "" {
						errMsg = "CLI agent reported an error"
					}
					state.ErrorMessage = errMsg
					state.AbortError = errMsg
					return
				}
				resTxt := extractCursorContentText(obj["result"])
				if strings.TrimSpace(resTxt) != "" {
					state.FinalMessage = resTxt
				}
				return
			case "error":
				errMsg := extractCursorErrorText(obj["error"])
				if errMsg == "" {
					errMsg = extractCursorErrorText(obj["message"])
				}
				if errMsg != "" {
					state.ErrorMessage = errMsg
					state.AbortError = errMsg
				}
				return
			default:
				return
			}
		}
	}
	if stream == "stderr" {
		state.ErrorMessage = trimmed
		return
	}
	if state.FinalMessage == "" {
		state.FinalMessage = trimmed
	} else {
		state.FinalMessage += "\n" + trimmed
	}
}

func extractStreamText(line string) string {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "{") {
		return line + "\n"
	}
	var obj map[string]any
	if json.Unmarshal([]byte(trimmed), &obj) != nil {
		return line + "\n"
	}
	// Ignore non-assistant control/echo events so empty assistant turns do not look completed.
	if evType, _ := obj["type"].(string); evType != "" {
		switch strings.ToLower(strings.TrimSpace(evType)) {
		case "ping", "heartbeat", "session_meta", "turn_started", "task_started", "user_message", "user":
			return ""
		}
	}
	// Unwrap nested DSH / ACP event envelopes: { "event": { "type": ..., "data": { ... } } }
	if ev, ok := obj["event"].(map[string]any); ok {
		if evType, _ := ev["type"].(string); evType != "" {
			switch strings.ToLower(strings.TrimSpace(evType)) {
			case "ping", "heartbeat", "turn_started", "task_started", "user", "user_message":
				return ""
			}
		}
		if data, ok := ev["data"].(map[string]any); ok {
			obj = data
		} else {
			obj = ev
		}
	}
	if role, _ := obj["role"].(string); strings.EqualFold(strings.TrimSpace(role), "user") {
		return ""
	}
	// Claude / Gemini / Codex / OpenCode / Doubao / DSH / MiMo / ACP JSONL event normalization
	if delta, ok := obj["delta"].(map[string]any); ok {
		if t, ok := delta["text"].(string); ok && t != "" {
			return t
		}
	}
	if t, ok := obj["text"].(string); ok && t != "" {
		return t + "\n"
	}
	if t, ok := obj["result"].(string); ok && t != "" {
		return t + "\n"
	}
	if msg, ok := obj["message"].(map[string]any); ok {
		if role, _ := msg["role"].(string); strings.EqualFold(strings.TrimSpace(role), "user") {
			return ""
		}
		if s, ok := msg["content"].(string); ok && s != "" {
			return s + "\n"
		}
		if arr, ok := msg["content"].([]any); ok {
			var sb strings.Builder
			for _, item := range arr {
				if m, ok := item.(map[string]any); ok {
					if t, ok := m["text"].(string); ok {
						sb.WriteString(t)
					}
				}
			}
			if sb.Len() > 0 {
				return sb.String() + "\n"
			}
		}
	}
	if item, ok := obj["item"].(map[string]any); ok {
		if t, ok := item["text"].(string); ok && t != "" {
			return t + "\n"
		}
	}
	return ""
}

func runEngineCommand(ctx context.Context, engine, cwd, prompt, sessionID, model string, newSession, hideTaskWindows bool, onChunk func(string)) (string, string, error) {
	var bin string
	var args []string
	var extraEnv map[string]string
	jsonStream := false
	cursorStream := false
	codeBuddyStream := false
	switch engine {
	case "claude":
		bin = lookBinary("claude")
		args = []string{"-p", prompt, "--output-format", "stream-json", "--verbose"}
		jsonStream = true
		if !newSession && sessionID != "" && !strings.HasPrefix(sessionID, "task_") {
			args = append(args, "--resume", sessionID)
		}
		if model != "" {
			args = append(args, "--model", model)
		}
	case "codex":
		bin = ResolvePreferredNativeCodexBin(lookBinary("codex"), os.Getenv, runtime.GOOS, runtime.GOARCH)
		args = []string{"exec", "--json", prompt}
		jsonStream = true
		if model != "" {
			args = append(args, "--model", model)
		}
	case "opencode":
		home, _ := os.UserHomeDir()
		bin = FindOpenCodeBinary(home, os.Getenv, runtime.GOOS)
		args = []string{"run", "--format", "json", prompt}
		jsonStream = true
		if model != "" {
			args = append(args, "-m", model)
		}
	case "cursor":
		bin = lookBinary("cursor-agent", "cursor")
		args = []string{"-p", prompt, "--output-format", "stream-json"}
		cursorStream = true
		if !newSession && sessionID != "" && !strings.HasPrefix(sessionID, "task_") {
			args = append(args, "--resume", sessionID)
		}
		if model != "" {
			args = append(args, "--model", model)
		}
	case "gemini":
		bin = lookBinary("gemini")
		args = []string{"-p", prompt, "--output-format", "stream-json"}
		jsonStream = true
		if model != "" {
			args = append(args, "-m", model)
		}
	case "workbuddy", "codebuddy":
		bin = lookBinary("codebuddy", "workbuddy")
		home, _ := os.UserHomeDir()
		resuming := !newSession && sessionID != "" && !strings.HasPrefix(sessionID, "task_")
		var wbFallbackModel string
		if resuming {
			if wbCtx := FindWorkBuddySessionContext(home, sessionID, os.Getenv); wbCtx != nil {
				extraEnv = wbCtx.Env
				wbFallbackModel = wbCtx.Model
				if cwd == "" && wbCtx.Cwd != "" {
					cwd = wbCtx.Cwd
				}
			}
		}
		args = []string{"-p", "--output-format", "stream-json"}
		if resuming {
			args = append(args, "--resume", sessionID)
		} else if cwd != "" {
			args = append(args, "--add-dir", cwd)
		}
		if effectiveModel := NormalizeWorkBuddyCLIModel(model, wbFallbackModel); effectiveModel != "" {
			args = append(args, "--model", effectiveModel)
		}
		args = append(args, prompt)
		codeBuddyStream = true
	case "zcode":
		bin = lookBinary("zcode")
		args = []string{"-p", prompt}
	case "kimi":
		bin = lookBinary("kimi")
		args = []string{"-p", prompt}
	case "pi":
		bin = lookBinary("pi")
		args = []string{"-p", prompt}
		if model != "" {
			args = append(args, "--model", model)
		}
	case "dsh":
		bin = lookBinary("dsh")
		if bin == "" {
			home, _ := os.UserHomeDir()
			bin = findWindowsDshBinary(home)
		}
		args = []string{"-p", prompt}
	case "mimo":
		home, _ := os.UserHomeDir()
		bin = findMimoBinary(home)
		args = []string{"run", "--format", "json", prompt}
		jsonStream = true
		if !newSession && sessionID != "" && !strings.HasPrefix(sessionID, "task_") {
			args = append(args, "--session", sessionID)
		}
		if model != "" {
			args = append(args, "--model", model)
		}
	case "antigravity":
		bin = lookBinary("agy")
		args = []string{"chat", "--prompt", prompt}
		if normModel := NormalizeAntigravityModelID(model); normModel != "" {
			args = append(args, "--model", normModel)
		}
	case "doubao":
		home, _ := os.UserHomeDir()
		bin = ResolvePreferredNativeDoubaoBin(lookBinary("doubao"), home, os.Getenv, runtime.GOOS)
		safePrompt := prompt
		if strings.TrimSpace(safePrompt) == "-" {
			safePrompt = " -"
		}
		args = []string{"-p", safePrompt, "--output-format", "stream-json"}
		jsonStream = true
		if !newSession && sessionID != "" && !strings.HasPrefix(sessionID, "task_") {
			args = append(args, "--resume", sessionID)
		}
		if model != "" {
			args = append(args, "--model", model)
		}
	case "qoder":
		bin = lookBinary("qodercli", "qoder")
		args = []string{"-p", prompt}
	default:
		return "", "", fmt.Errorf("unsupported agent engine %q", engine)
	}
	if bin == "" {
		return "", "", fmt.Errorf("engine %q CLI binary not found in PATH", engine)
	}
	var (
		cmd    *exec.Cmd
		hidden *core.HiddenProcess
		pt     *core.ProcTree
		stdout io.ReadCloser
		stderr io.ReadCloser
		err    error
	)
	childEnv := core.BuildSilentCLIEnv(core.MergeChildEnvironment(extraEnv))
	if hideTaskWindows {
		if hp, used, herr := core.StartHiddenProcess(bin, args, cwd, childEnv, false); used {
			if herr != nil {
				return "", "", herr
			}
			hidden = hp
			stdout = hp.Stdout
			stderr = hp.Stderr
		}
	}
	if hidden == nil {
		cmd = exec.Command(bin, args...)
		core.PrepareProcTree(cmd)
		if hideTaskWindows {
			core.HideWindow(cmd)
		}
		cmd.Dir = cwd
		cmd.Env = childEnv
		stdout, _ = cmd.StdoutPipe()
		stderr, _ = cmd.StderrPipe()
		if err = cmd.Start(); err != nil {
			return "", "", err
		}
		pt = core.AttachProcTree(cmd)
	}
	cancelStop := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			if hidden != nil {
				_ = hidden.Kill()
			} else {
				if pt != nil {
					pt.Kill()
				}
				if cmd != nil && cmd.Process != nil {
					_ = cmd.Process.Kill()
				}
			}
		case <-cancelStop:
		}
	}()
	var all strings.Builder
	var cursorState CursorStreamState
	var buddyState CodeBuddyStreamState
	var outMu sync.Mutex
	readPipe := func(r io.Reader, isJSON bool, streamName string) {
		if r == nil {
			return
		}
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 4*1024), 4*1024*1024)
		for sc.Scan() {
			line := sc.Text()
			if cursorStream {
				outMu.Lock()
				prevMsg := cursorState.FinalMessage
				ParseCursorStreamLine(line, &cursorState, streamName)
				nextMsg := cursorState.FinalMessage
				outMu.Unlock()
				if nextMsg != "" && nextMsg != prevMsg && onChunk != nil {
					onChunk(nextMsg + "\n")
				}
				continue
			}
			if codeBuddyStream && streamName == "stdout" {
				outMu.Lock()
				prevMsg := buddyState.FinalMessage
				ParseCodeBuddyLine(line, &buddyState)
				nextMsg := buddyState.FinalMessage
				outMu.Unlock()
				if nextMsg != "" && nextMsg != prevMsg && onChunk != nil {
					onChunk(nextMsg + "\n")
				}
				continue
			}
			chunk := line + "\n"
			if isJSON {
				chunk = extractStreamText(line)
			}
			if chunk == "" {
				continue
			}
			outMu.Lock()
			all.WriteString(chunk)
			outMu.Unlock()
			if onChunk != nil {
				onChunk(chunk)
			}
		}
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); readPipe(stdout, jsonStream, "stdout") }()
	go func() { defer wg.Done(); readPipe(stderr, false, "stderr") }()
	if hidden != nil {
		_, err = hidden.Wait()
	} else {
		err = cmd.Wait()
		if pt != nil {
			if ctx.Err() != nil {
				pt.Kill()
			} else {
				pt.Close()
			}
		}
	}
	close(cancelStop)
	wgDone := make(chan struct{})
	go func() {
		wg.Wait()
		close(wgDone)
	}()
	select {
	case <-wgDone:
	case <-time.After(300 * time.Millisecond):
		// Forcibly close inherited stdout/stderr pipes if any background descendant survived,
		// preventing readPipe scanners from hanging forever after process exit or cancellation.
		if stdout != nil {
			_ = stdout.Close()
		}
		if stderr != nil {
			_ = stderr.Close()
		}
		<-wgDone
	}
	if cursorStream {
		if cursorState.AbortError != "" {
			return cursorState.FinalMessage, cursorState.SessionID, fmt.Errorf("%s", cursorState.AbortError)
		}
		if err != nil && cursorState.ErrorMessage != "" {
			return cursorState.FinalMessage, cursorState.SessionID, fmt.Errorf("%v: %s", err, cursorState.ErrorMessage)
		}
		return cursorState.FinalMessage, cursorState.SessionID, err
	}
	if codeBuddyStream {
		if buddyState.AbortError != "" {
			return buddyState.FinalMessage, buddyState.SessionID, fmt.Errorf("%s", buddyState.AbortError)
		}
		return buddyState.FinalMessage, buddyState.SessionID, err
	}
	return all.String(), "", err
}

// GetOrUpdateTask implements agent_result (get, cancel, complete, fail, input_required).
func (h *Hub) GetOrUpdateTask(taskID, action, resultText, message string, outputCursor, maxChars int) (map[string]any, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	task, ok := h.tasks[taskID]
	if !ok {
		return nil, fmt.Errorf("task not found: %s", taskID)
	}
	switch action {
	case "cancel":
		if task.cancelFn != nil {
			task.cancelFn()
		}
		task.Status = "cancelled"
		task.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		h.emitEventLocked(HubEvent{Kind: "task_done", TaskID: task.TaskID, SessionID: task.SessionID, Status: task.Status})
	case "complete":
		task.Status = "completed"
		if resultText != "" {
			task.Output = resultText
		}
		task.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		h.emitEventLocked(HubEvent{Kind: "task_done", TaskID: task.TaskID, SessionID: task.SessionID, Status: task.Status})
	case "fail":
		task.Status = "failed"
		task.Error = message
		task.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		h.emitEventLocked(HubEvent{Kind: "task_done", TaskID: task.TaskID, SessionID: task.SessionID, Status: task.Status})
	case "input_required":
		task.Status = "input_required"
		if message != "" {
			task.Output += "\n" + message
		}
		task.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		h.emitEventLocked(HubEvent{Kind: "task_done", TaskID: task.TaskID, SessionID: task.SessionID, Status: task.Status})
	}

	out := task.Output
	if outputCursor > 0 && outputCursor < len(out) {
		for outputCursor < len(out) && !utf8.RuneStart(out[outputCursor]) {
			outputCursor++
		}
		out = out[outputCursor:]
	} else if outputCursor >= len(out) {
		out = ""
	}
	if maxChars > 0 {
		out, _ = core.TruncateUTF8Bytes(out, maxChars)
	}
	return map[string]any{
		"ok":           true,
		"taskId":       task.TaskID,
		"engine":       task.Engine,
		"status":       task.Status,
		"sessionId":    task.SessionID,
		"output":       out,
		"outputLength": len(task.Output),
		"error":        task.Error,
		"updatedAt":    task.UpdatedAt,
	}, nil
}

// NotifyOptions configures NotifySendWithOptions (including self-notification loop protection and optional Codex Desktop UIA steer).
type NotifyOptions struct {
	FromAgent    string
	FromSession  string
	ToAgent      string
	Engine       string
	TaskID       string
	Title        string
	Message      string
	DeliveryMode string
	Headless     bool
	Caller       *CallerIdentity
	WaitMs       int
	AfterSeq     uint64
}

// NotifyResult captures the outcome of NotifySendWithOptions.
type NotifyResult struct {
	Skipped    bool              `json:"skipped,omitempty"`
	ToAgent    string            `json:"toAgent,omitempty"`
	SessionID  string            `json:"sessionId,omitempty"`
	Delivery   string            `json:"delivery,omitempty"`
	Reason     string            `json:"reason,omitempty"`
	Message    InboxMessage      `json:"message"`
	Events     []HubEvent        `json:"events,omitempty"`
	AfterSeq   uint64            `json:"after_seq"`
	NextPollMs int               `json:"next_poll_ms"`
	Steer      *CodexSteerResult `json:"steer,omitempty"`
}

// NotifySend appends a message to the cross-agent inbox and emits a wake event.
func (h *Hub) NotifySend(fromAgent, toAgent, taskID, title, message string) InboxMessage {
	msg, _, _, _ := h.NotifySendWithWait(fromAgent, toAgent, taskID, title, message, 0, 0)
	return msg
}

// NotifySendWithWait appends a message and optionally short-waits (wait_ms 0..20000ms) for a reply event after afterSeq.
func (h *Hub) NotifySendWithWait(fromAgent, toAgent, taskID, title, message string, waitMs int, afterSeq uint64) (InboxMessage, []HubEvent, uint64, int) {
	res := h.NotifySendWithOptions(NotifyOptions{
		FromAgent: fromAgent,
		ToAgent:   toAgent,
		TaskID:    taskID,
		Title:     title,
		Message:   message,
		WaitMs:    waitMs,
		AfterSeq:  afterSeq,
	})
	return res.Message, res.Events, res.AfterSeq, res.NextPollMs
}

// NotifySendWithOptions delivers a cross-agent notification while blocking same-session self-notifications
// (`delivery: "skipped_self"`) and optionally steering queued Codex Desktop messages when `delivery_mode="steer"`.
func (h *Hub) NotifySendWithOptions(opts NotifyOptions) NotifyResult {
	cleanTo := strings.TrimSpace(opts.ToAgent)
	pushEngine := strings.TrimSpace(opts.Engine)
	pushTargetID := ""
	if parsedEng, parsedSID, ok := ParseEngineSessionTarget(cleanTo); ok {
		if pushEngine == "" {
			pushEngine = parsedEng
		}
		pushTargetID = parsedSID
	}

	origin := ResolveCallerOrigin(opts.FromAgent, opts.FromSession, "", "", opts.Caller)
	if origin.ResolvedFromAgent == "" && origin.ResolvedFromSession == "" {
		if envEng, envSID := core.DetectCallerSessionID(os.Getenv); envEng != "" && envSID != "" {
			origin.ResolvedFromAgent = envEng + ":" + envSID
			origin.ResolvedFromSession = envSID
		}
	}

	h.mu.RLock()
	var regTarget *RegisteredAgent
	if cleanTo != "" {
		for _, ag := range h.registeredAgents {
			if strings.EqualFold(ag.AgentID, cleanTo) {
				cp := *ag
				regTarget = &cp
				break
			}
			for _, al := range ag.Aliases {
				if strings.EqualFold(al, cleanTo) {
					cp := *ag
					regTarget = &cp
					break
				}
			}
			if regTarget != nil {
				break
			}
		}
	}
	curSeqSnap := h.eventSeq
	h.mu.RUnlock()

	if IsSameAgentNotifyTarget(SameAgentNotifyCheckParams{
		ResolvedFromAgent:   origin.ResolvedFromAgent,
		ResolvedFromSession: origin.ResolvedFromSession,
		Caller:              opts.Caller,
		CleanTo:             cleanTo,
		PushEngine:          pushEngine,
		PushTargetID:        pushTargetID,
		RegisteredTarget:    regTarget,
	}) {
		selfTo := cleanTo
		if regTarget != nil && regTarget.AgentID != "" {
			selfTo = regTarget.AgentID
		}
		return NotifyResult{
			Skipped:   true,
			ToAgent:   selfTo,
			SessionID: pushTargetID,
			Delivery:  "skipped_self",
			Reason:    "self_notify_blocked",
			AfterSeq:  curSeqSnap,
		}
	}

	effectiveFrom := origin.ResolvedFromAgent
	if effectiveFrom == "" {
		effectiveFrom = opts.FromAgent
	}
	msg := InboxMessage{
		ID:        newID("msg"),
		FromAgent: effectiveFrom,
		ToAgent:   cleanTo,
		TaskID:    opts.TaskID,
		Title:     opts.Title,
		Message:   opts.Message,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	h.mu.Lock()
	h.inbox = append(h.inbox, msg)
	if len(h.inbox) > 500 {
		h.inbox = h.inbox[len(h.inbox)-500:]
	}
	h.emitEventLocked(HubEvent{
		Kind:      "notify",
		TaskID:    opts.TaskID,
		FromAgent: effectiveFrom,
		ToAgent:   cleanTo,
		Message:   opts.Message,
		CreatedAt: msg.CreatedAt,
	})
	selfSeq := h.eventSeq
	h.saveStateLocked()
	h.mu.Unlock()

	var steerOut *CodexSteerResult
	if normalizeCanonicalEngineName(pushEngine) == "codex" && strings.EqualFold(opts.DeliveryMode, "steer") {
		headless := opts.Headless
		if h.config != nil && !h.config.State().AllowGui {
			headless = true
		}
		sr := SteerQueuedCodexDesktopMessage(context.Background(), CodexSteerOptions{
			ThreadID:     pushTargetID,
			Prompt:       opts.Message,
			DeliveryMode: opts.DeliveryMode,
			Headless:     headless,
		})
		if sr.Attempted || strings.EqualFold(opts.DeliveryMode, "steer") {
			steerOut = &sr
		}
	}

	if opts.WaitMs <= 0 {
		return NotifyResult{
			Message:  msg,
			AfterSeq: selfSeq,
			Steer:    steerOut,
		}
	}
	cursor := opts.AfterSeq
	if cursor == 0 {
		cursor = selfSeq
	}
	matched, curSeq := h.WaitForEvents(opts.WaitMs, cursor, func(ev HubEvent) bool {
		if ev.Seq == selfSeq {
			return false
		}
		if opts.TaskID != "" && ev.TaskID == opts.TaskID {
			return true
		}
		if effectiveFrom != "" && ev.Kind == "notify" && strings.EqualFold(ev.ToAgent, effectiveFrom) {
			return true
		}
		return false
	})
	nextPollMs := 0
	if len(matched) == 0 {
		nextPollMs = 2000
	}
	return NotifyResult{
		Message:    msg,
		Events:     matched,
		AfterSeq:   curSeq,
		NextPollMs: nextPollMs,
		Steer:      steerOut,
	}
}

// NotifyInbox reads messages for toAgent.
func (h *Hub) NotifyInbox(toAgent string, includeRead, markRead bool, limit int) []InboxMessage {
	if limit <= 0 {
		limit = 50
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]InboxMessage, 0)
	for i := range h.inbox {
		m := &h.inbox[i]
		if toAgent != "" && m.ToAgent != "" && m.ToAgent != toAgent {
			continue
		}
		if !includeRead && m.Read {
			continue
		}
		out = append(out, *m)
		if markRead {
			m.Read = true
		}
		if len(out) >= limit {
			break
		}
	}
	if markRead {
		h.saveStateLocked()
	}
	return out
}

// ReadSession resolves a session reference (deep link, <engine>:<id>, alias prefix, or bare ID)
// and returns clean paginated user/assistant turns without tool/thinking noise.
func (h *Hub) ReadSession(target, engine string, limit, before int) (sessions.SessionReadResult, error) {
	if h.sessionIndex == nil {
		return sessions.SessionReadResult{}, fmt.Errorf("session index is not initialized")
	}
	return h.sessionIndex.ResolveAndReadSession(target, engine, limit, before)
}
