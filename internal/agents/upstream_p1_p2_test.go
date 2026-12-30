package agents

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/x500x/local-mcp-go/internal/core"
)

func TestResolveNpmCodexNativeBin(t *testing.T) {
	// 1. Nested @openai/codex/node_modules/@openai/codex-win32-x64/vendor/x86_64-pc-windows-msvc/bin/codex.exe
	dir := t.TempDir()
	binDir := filepath.Join(dir, "npm")
	pkgRoot := filepath.Join(binDir, "node_modules", "@openai", "codex")
	entryJS := filepath.Join(pkgRoot, "bin", "codex.js")
	nativeExe := filepath.Join(pkgRoot, "node_modules", "@openai", "codex-win32-x64", "vendor", "x86_64-pc-windows-msvc", "bin", "codex.exe")
	cmdShim := filepath.Join(binDir, "codex.cmd")

	for _, d := range []string{filepath.Dir(entryJS), filepath.Dir(nativeExe)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(pkgRoot, "package.json"), []byte(`{"name":"@openai/codex","version":"0.177.3"}`), 0o644)
	_ = os.WriteFile(entryJS, []byte(`#!/usr/bin/env node`), 0o644)
	_ = os.WriteFile(nativeExe, []byte("stub-x64"), 0o755)
	_ = os.WriteFile(cmdShim, []byte("@ECHO off\r\n\"%~dp0\\node.exe\" \"%~dp0\\node_modules\\@openai\\codex\\bin\\codex.js\" %*\r\n"), 0o644)

	if got := ResolveNpmCodexNativeBin(cmdShim, "windows", "amd64"); got != nativeExe {
		t.Fatalf("nested x64 resolution mismatch: got %q, want %q", got, nativeExe)
	}
	if got := ResolveNpmCodexNativeBin(cmdShim, "linux", "amd64"); got != "" {
		t.Fatalf("expected non-windows to return empty, got %q", got)
	}

	// 2. Hoisted arm64 layout: node_modules/@openai/codex-win32-arm64/vendor/aarch64-pc-windows-msvc/codex/codex.exe
	dir2 := t.TempDir()
	pkgRoot2 := filepath.Join(dir2, "node_modules", "@openai", "codex")
	entryJS2 := filepath.Join(pkgRoot2, "bin", "codex.js")
	armExe := filepath.Join(dir2, "node_modules", "@openai", "codex-win32-arm64", "vendor", "aarch64-pc-windows-msvc", "codex", "codex.exe")
	_ = os.MkdirAll(filepath.Dir(entryJS2), 0o755)
	_ = os.MkdirAll(filepath.Dir(armExe), 0o755)
	_ = os.WriteFile(filepath.Join(pkgRoot2, "package.json"), []byte(`{"name":"@openai/codex"}`), 0o644)
	_ = os.WriteFile(entryJS2, []byte("// entry"), 0o644)
	_ = os.WriteFile(armExe, []byte("stub-arm64"), 0o755)

	if got := ResolveNpmCodexNativeBin(entryJS2, "windows", "arm64"); got != armExe {
		t.Fatalf("hoisted arm64 resolution mismatch: got %q, want %q", got, armExe)
	}

	// 3. Fallback when native binary is absent
	_ = os.Remove(armExe)
	if got := ResolvePreferredNativeCodexBin(entryJS2, func(string) string { return "" }, "windows", "arm64"); got != entryJS2 {
		t.Fatalf("expected graceful fallback to %q, got %q", entryJS2, got)
	}
}

func TestWorkBuddyIsolationAndModelNormalization(t *testing.T) {
	if got := NormalizeWorkBuddyModelID("hy4.1-flash-free", ""); got != "hy4.1-flash" {
		t.Fatalf("expected hy4.1-flash, got %q", got)
	}
	if got := NormalizeWorkBuddyModelID("deepseek-r1-free", ""); got != "deepseek-r1" {
		t.Fatalf("expected deepseek-r1, got %q", got)
	}
	if got := NormalizeWorkBuddyCLIModel("fast-model", ""); got != "" {
		t.Fatalf("expected tier placeholder fast-model stripped, got %q", got)
	}
	if got := NormalizeWorkBuddyCLIModel("", "qwen-coder-plus-free"); got != "qwen-coder-plus" {
		t.Fatalf("expected fallback model normalized to qwen-coder-plus, got %q", got)
	}

	// Session context discovery in ~/.workbuddy/projects/<slug>/<sid>.jsonl
	home := t.TempDir()
	workDir := filepath.Join(home, "workspace-demo")
	_ = os.MkdirAll(workDir, 0o755)
	wbProj := filepath.Join(home, ".workbuddy", "projects", "demo-proj")
	_ = os.MkdirAll(wbProj, 0o755)
	sid := "wb-sess-001"
	jsonl := `{"type":"meta","cwd":` + `"` + strings.ReplaceAll(workDir, `\`, `\\`) + `"` + `,"providerData":{"model":"hy4.1-flash-free"}}` + "\n"
	_ = os.WriteFile(filepath.Join(wbProj, sid+".jsonl"), []byte(jsonl), 0o644)

	ctx := FindWorkBuddySessionContext(home, sid, func(string) string { return "" })
	if ctx == nil {
		t.Fatalf("expected WorkBuddySessionContext for %s", sid)
	}
	wantCfg := filepath.Join(home, ".workbuddy")
	if ctx.Env["CODEBUDDY_CONFIG_DIR"] != wantCfg || ctx.Model != "hy4.1-flash" || ctx.Cwd != workDir {
		t.Fatalf("unexpected WorkBuddySessionContext: %+v", ctx)
	}

	// Stream parser catches type=error and is_error=true result
	var st CodeBuddyStreamState
	ParseCodeBuddyLine(`{"session_id":"wb-1","type":"assistant","message":{"content":[{"type":"text","text":"Working..."}]}}`, &st)
	ParseCodeBuddyLine(`{"type":"result","is_error":true,"error":{"message":"400 service info not found"}}`, &st)
	if st.SessionID != "wb-1" || st.AbortError != "400 service info not found" {
		t.Fatalf("unexpected CodeBuddyStreamState: %+v", st)
	}
}

func TestTaskDeliveryEnvelopeAndSelfNotifyGuard(t *testing.T) {
	// 1. External MCP caller passing from_agent="web-ui" cannot bypass envelope and gets (via Claude Desktop)
	extCaller := &CallerIdentity{
		ID:           "client_1",
		ClientName:   "Claude Desktop",
		SessionID:    "mcp_sess_99",
		MCPSessionID: "mcp_sess_99",
		Channel:      "oauth",
		Explicit:     true,
	}
	origin := ResolveCallerOrigin("web-ui", "", "ag:12345678", "", extCaller)
	if origin.ResolvedSender != "web-ui (via Claude Desktop)" {
		t.Fatalf("expected anti-spoofing sender suffix, got %q", origin.ResolvedSender)
	}
	env := FormatTaskDeliveryEnvelope(TaskEnvelopeParams{
		TaskID:      "task_abc123",
		Prompt:      "Run unit tests",
		Sender:      origin.ResolvedSender,
		FromAgent:   origin.ResolvedFromAgent,
		FromSession: origin.ResolvedFromSession,
		ReplyTo:     origin.ResolvedReplyTo,
		Caller:      extCaller,
		TargetKind:  "engine",
	})
	wantEnv := "[Task task_abc123 | from: web-ui (via Claude Desktop) | reply_to: ag:12345678]\nRun unit tests\n[/Task]"
	if env != wantEnv {
		t.Fatalf("envelope mismatch:\ngot:  %q\nwant: %q", env, wantEnv)
	}
	// Idempotent on second wrap
	if env2 := FormatTaskDeliveryEnvelope(TaskEnvelopeParams{
		TaskID:  "task_abc123",
		Prompt:  env,
		Sender:  origin.ResolvedSender,
		ReplyTo: origin.ResolvedReplyTo,
		Caller:  extCaller,
	}); env2 != wantEnv {
		t.Fatalf("expected idempotent envelope, got %q", env2)
	}
	// StripTaskDeliveryEnvelope strips paired wrapper only
	if inner, ok := StripTaskDeliveryEnvelope(env); !ok || inner != "Run unit tests" {
		t.Fatalf("StripTaskDeliveryEnvelope failed: ok=%v inner=%q", ok, inner)
	}
	if inner, ok := StripTaskDeliveryEnvelope("Normal message mentioning [/Task] inline"); ok || inner == "" {
		t.Fatalf("StripTaskDeliveryEnvelope should not strip non-enveloped text")
	}

	// Genuine direct web-ui human message (caller == nil, no replyTo, non-registered) stays unwrapped
	humanPrompt := FormatTaskDeliveryEnvelope(TaskEnvelopeParams{
		TaskID:     "task_human",
		Prompt:     "Hello world",
		FromAgent:  "web-ui",
		TargetKind: "session",
	})
	if humanPrompt != "Hello world" {
		t.Fatalf("expected human web-ui prompt untouched, got %q", humanPrompt)
	}

	// 2. Self-notification loop block in Hub.NotifySendWithOptions
	root := t.TempDir()
	t.Setenv("LOCAL_CONTROL_ROOTS", root)
	cfg := core.NewRuntimeConfig(root)
	hub := NewHub(cfg, nil)

	fullUUID := "01a28d39-6e99-7603-8519-b456d225d502"
	// Alias prefix `ag:01a28d39` notifying full `antigravity:01a28d39-6e99-...`
	skipRes := hub.NotifySendWithOptions(NotifyOptions{
		FromAgent: "ag:01a28d39",
		ToAgent:   "antigravity:" + fullUUID,
		Message:   "merge complete",
	})
	if !skipRes.Skipped || skipRes.Delivery != "skipped_self" || skipRes.Reason != "self_notify_blocked" {
		t.Fatalf("expected self-notification blocked, got %+v", skipRes)
	}
	if msgs := hub.NotifyInbox("", true, false, 10); len(msgs) != 0 {
		t.Fatalf("expected 0 inbox messages after skipped_self, got %d", len(msgs))
	}

	// Cross-session notification succeeds normally
	okRes := hub.NotifySendWithOptions(NotifyOptions{
		FromAgent: "ag:01a28d39",
		ToAgent:   "codex:99999999-1111-2222-3333-444444444444",
		Message:   "please review PR",
	})
	if okRes.Skipped || okRes.Message.ID == "" {
		t.Fatalf("expected cross-session notification delivered, got %+v", okRes)
	}
}

func TestCodexDesktopSteerPairingAndHeadless(t *testing.T) {
	// 1. Strict pairing check: requires BOTH Steer/引导 AND Delete-from-queue button + prompt needle
	prompt := "[Task task_steer42 | from: orchestrator]\nFix flaky Windows test\n[/Task]"
	needles := ExtractSteerPromptNeedles(prompt)
	if len(needles) < 2 || needles[0] != "task_steer42" {
		t.Fatalf("unexpected needles: %+v", needles)
	}
	if _, _, ok := IsPairedCodexSteerRow("task_steer42 Fix flaky Windows test", []string{"引导"}, needles); ok {
		t.Fatalf("must reject row lacking paired delete-queued button")
	}
	if btn, matched, ok := IsPairedCodexSteerRow("队列 #1: task_steer42 Fix flaky Windows test", []string{"引导", "删除队列中第 1 条消息"}, needles); !ok || btn != "引导" || matched != "task_steer42" {
		t.Fatalf("expected paired Chinese steer row match, got ok=%v btn=%q matched=%q", ok, btn, matched)
	}

	// 2. Headless mode strictly respected without invoking UIA runner
	var runnerCalls atomic.Int32
	headlessRes := SteerQueuedCodexDesktopMessage(context.Background(), CodexSteerOptions{
		ThreadID:     "thread_1",
		Prompt:       prompt,
		DeliveryMode: "steer",
		Headless:     true,
		Runner: func(ctx context.Context, threadID string, needles []string) (CodexSteerResult, error) {
			runnerCalls.Add(1)
			return CodexSteerResult{Steered: true}, nil
		},
	})
	if headlessRes.Attempted || headlessRes.Steered || headlessRes.Reason != "headless_mode_respected" || runnerCalls.Load() != 0 {
		t.Fatalf("expected headless mode respected with 0 UIA calls, got %+v", headlessRes)
	}

	// 3. Concurrent steer serialization via codexSteerMu + config.toml followUpQueueMode = "steer"
	home := t.TempDir()
	_ = os.MkdirAll(filepath.Join(home, ".codex"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte("follow_up_queue_mode = \"steer\"\n"), 0o644)
	if mode := ReadCodexDesktopFollowUpMode(home); mode != "steer" {
		t.Fatalf("expected followUpQueueMode=steer, got %q", mode)
	}

	var active, maxConcurrent atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res := SteerQueuedCodexDesktopMessage(context.Background(), CodexSteerOptions{
				ThreadID:     "thread_1",
				Prompt:       prompt,
				DeliveryMode: "auto",
				HomeDir:      home,
				Runner: func(ctx context.Context, threadID string, nd []string) (CodexSteerResult, error) {
					cur := active.Add(1)
					for {
						prev := maxConcurrent.Load()
						if cur <= prev || maxConcurrent.CompareAndSwap(prev, cur) {
							break
						}
					}
					time.Sleep(15 * time.Millisecond)
					active.Add(-1)
					return CodexSteerResult{Steered: true, ButtonName: "Steer", MatchedNeedle: nd[0]}, nil
				},
			})
			if !res.Steered {
				t.Errorf("expected steered=true, got %+v", res)
			}
		}()
	}
	wg.Wait()
	if maxConcurrent.Load() != 1 {
		t.Fatalf("expected codexSteerMu to serialize UIA steer calls (maxConcurrent=1), got %d", maxConcurrent.Load())
	}
}
