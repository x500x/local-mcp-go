package agents

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/sessions"
)

func TestResolvePreferredNativeDoubaoBin(t *testing.T) {
	localApp := t.TempDir()
	bundledExe := filepath.Join(localApp, "doubao_cli", "app", "current", "doubao.exe")
	if err := os.MkdirAll(filepath.Dir(bundledExe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bundledExe, []byte("MZ"), 0o755); err != nil {
		t.Fatal(err)
	}
	customExe := filepath.Join(localApp, "custom-doubao.exe")
	if err := os.WriteFile(customExe, []byte("MZ"), 0o755); err != nil {
		t.Fatal(err)
	}

	envMap := map[string]string{"LOCALAPPDATA": localApp}
	lookup := func(k string) string { return envMap[k] }

	// 1. Windows .cmd shim upgrades to bundled native doubao.exe
	got := ResolvePreferredNativeDoubaoBin(`C:\Users\dev\AppData\Roaming\npm\doubao.cmd`, localApp, lookup, "windows")
	if got != bundledExe {
		t.Fatalf("expected bundled native doubao.exe %q, got %q", bundledExe, got)
	}

	// 2. Explicit DOUBAO_BIN takes highest precedence
	envMap["DOUBAO_BIN"] = customExe
	got = ResolvePreferredNativeDoubaoBin(`C:\npm\doubao.cmd`, localApp, lookup, "windows")
	if got != customExe {
		t.Fatalf("expected DOUBAO_BIN override %q, got %q", customExe, got)
	}
	delete(envMap, "DOUBAO_BIN")

	// 3. Native PATH .exe is kept directly without replacing
	got = ResolvePreferredNativeDoubaoBin(customExe, localApp, lookup, "windows")
	if got != customExe {
		t.Fatalf("expected native PATH exe %q to be preserved, got %q", customExe, got)
	}

	// 4. Non-Windows keeps original path untouched
	got = ResolvePreferredNativeDoubaoBin("/usr/local/bin/doubao", localApp, lookup, "linux")
	if got != "/usr/local/bin/doubao" {
		t.Fatalf("expected linux path preserved, got %q", got)
	}
}

func TestFindOpenCodeCandidatesSemverOrder(t *testing.T) {
	appData := t.TempDir()
	localApp := t.TempDir()
	cliRoot := filepath.Join(appData, "rune-opencode.stable", "cli")
	for _, ver := range []string{"2.1.9", "2.1.12", "2.10.0"} {
		dir := filepath.Join(cliRoot, ver)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "opencode-cli.exe"), []byte("MZ"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	desktopBin := filepath.Join(localApp, "Programs", "@opencode-aidesktop", "opencode-cli.exe")
	if err := os.MkdirAll(filepath.Dir(desktopBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(desktopBin, []byte("MZ"), 0o755); err != nil {
		t.Fatal(err)
	}

	env := map[string]string{
		"APPDATA":      appData,
		"LOCALAPPDATA": localApp,
	}
	cands := FindOpenCodeCandidates(t.TempDir(), func(k string) string { return env[k] }, "windows")
	if len(cands) < 4 {
		t.Fatalf("expected >=4 OpenCode candidates, got %v", cands)
	}
	wantFirst := filepath.Join(cliRoot, "2.10.0", "opencode-cli.exe")
	wantSecond := filepath.Join(cliRoot, "2.1.12", "opencode-cli.exe")
	wantThird := filepath.Join(cliRoot, "2.1.9", "opencode-cli.exe")
	if cands[0] != wantFirst || cands[1] != wantSecond || cands[2] != wantThird {
		t.Fatalf("expected numeric semver descending order [%s, %s, %s], got %v", wantFirst, wantSecond, wantThird, cands[:3])
	}
	if cands[3] != desktopBin {
		t.Fatalf("expected @opencode-aidesktop candidate %q at index 3, got %q", desktopBin, cands[3])
	}
}

func TestParseCursorStreamLine(t *testing.T) {
	var st CursorStreamState
	ParseCursorStreamLine(`{"type":"system","session_id":"cur-sess-42"}`, &st, "stdout")
	ParseCursorStreamLine(`{"type":"assistant","message":{"content":[{"type":"text","text":"Working on it"}]}}`, &st, "stdout")
	ParseCursorStreamLine("noisy warning on stderr", &st, "stderr")
	ParseCursorStreamLine(`{"type":"result","subtype":"success","result":"All tests passed."}`, &st, "stdout")

	if st.SessionID != "cur-sess-42" {
		t.Fatalf("expected SessionID=cur-sess-42, got %q", st.SessionID)
	}
	if st.FinalMessage != "All tests passed." {
		t.Fatalf("expected FinalMessage='All tests passed.', got %q", st.FinalMessage)
	}
	if st.AbortError != "" {
		t.Fatalf("expected no AbortError on success, got %q", st.AbortError)
	}

	// Verify stderr never leaks into FinalMessage and is_error:true sets AbortError
	var errSt CursorStreamState
	ParseCursorStreamLine("stderr diagnostic only", &errSt, "stderr")
	if errSt.FinalMessage != "" {
		t.Fatalf("stderr must not populate FinalMessage, got %q", errSt.FinalMessage)
	}
	ParseCursorStreamLine(`{"type":"result","is_error":true,"error":"quota exceeded"}`, &errSt, "stdout")
	if errSt.AbortError != "quota exceeded" || errSt.ErrorMessage != "quota exceeded" {
		t.Fatalf("expected AbortError='quota exceeded', got %+v", errSt)
	}
}

func TestHubEventDrivenWaitAndCursor(t *testing.T) {
	tmp := t.TempDir()
	cfg := core.NewRuntimeConfigWithOverrides(tmp, map[string]string{
		"LOCAL_CONTROL_ROOTS": tmp,
		"ALLOW_AGENTS":        "1",
	})
	idx := sessions.NewIndex(cfg.State().ArtifactDir)
	hub := NewHub(cfg, idx)

	// 1. Timeout returns current cursor without blocking excessively.
	start := time.Now()
	evs, cursor := hub.WaitForEvents(40, 0, nil)
	if len(evs) != 0 || time.Since(start) > 2*time.Second {
		t.Fatalf("expected empty timeout result quickly, got len=%d elapsed=%v", len(evs), time.Since(start))
	}

	// 2. NotifySendWithWait ignores its own sent event and wakes immediately on another agent's reply.
	done := make(chan struct{})
	var gotEvents []HubEvent
	var nextCursor uint64
	var nextPollMs int
	go func() {
		_, gotEvents, nextCursor, nextPollMs = hub.NotifySendWithWait("agent-a", "agent-b", "", "ping", "hello", 1500, cursor)
		close(done)
	}()

	time.Sleep(60 * time.Millisecond)
	hub.NotifySend("agent-b", "agent-a", "", "pong", "reply from b")

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("NotifySendWithWait did not wake up on reply event")
	}
	if len(gotEvents) == 0 || nextCursor <= cursor || nextPollMs < 0 {
		t.Fatalf("expected wakeup event and advancing cursor (>%d), got evs=%+v cursor=%d nextPollMs=%d", cursor, gotEvents, nextCursor, nextPollMs)
	}
	for _, ev := range gotEvents {
		if ev.FromAgent == "agent-a" && ev.ToAgent == "agent-b" {
			t.Fatalf("NotifySendWithWait must ignore its own self-sent event, got %+v", ev)
		}
	}
}
