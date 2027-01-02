package core

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type slowTestMCPHandler struct {
	delay         time.Duration
	canceledCount atomic.Int32
}

func (h *slowTestMCPHandler) ServerInfo() (string, string)         { return "test-sse-mcp", "0.0.1" }
func (h *slowTestMCPHandler) GetInstructions() string              { return "test" }
func (h *slowTestMCPHandler) DescriptorsFor(AuthContext) []map[string]any { return nil }
func (h *slowTestMCPHandler) CallTool(name string, args map[string]any, authCtx AuthContext) ToolResult {
	d := h.delay
	if v, ok := args["delay_ms"].(float64); ok && v >= 0 {
		d = time.Duration(v) * time.Millisecond
	}
	if d <= 0 {
		return TextResult("fast:" + name)
	}
	ctx := authCtx.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return TextResult("slow:" + name)
	case <-ctx.Done():
		h.canceledCount.Add(1)
		return ErrorResult(ctx.Err())
	}
}

func TestHandleMCPRPCAdaptiveSSEKeepaliveAndProgress(t *testing.T) {
	origUpgrade := sseUpgradeDelay
	origInterval := sseKeepaliveInterval
	sseUpgradeDelay = 25 * time.Millisecond
	sseKeepaliveInterval = 25 * time.Millisecond
	defer func() {
		sseUpgradeDelay = origUpgrade
		sseKeepaliveInterval = origInterval
	}()

	dir := t.TempDir()
	cfg := NewRuntimeConfigWithOverrides(dir, map[string]string{
		"LOCALMCP_RUNTIME_DIR": dir,
		"LOCAL_CONTROL_ROOTS":  dir,
	})
	auth := NewAuthService(cfg)
	h := &slowTestMCPHandler{}

	// 1. Fast tool call (< sseUpgradeDelay) stays plain application/json even with Accept: text/event-stream.
	{
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"fast_ping","arguments":{"delay_ms":0}}}`
		req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(body))
		req.Header.Set("Accept", "application/json, text/event-stream")
		rec := httptest.NewRecorder()
		HandleMCPRPC(rec, req, h, auth, AuthContext{Kind: "secret-key"})
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
			t.Fatalf("expected fast call to stay application/json, got Content-Type=%q body=%s", ct, rec.Body.String())
		}
	}

	// 2. Long-running tool call with Accept: text/event-stream + _meta.progressToken upgrades to SSE,
	//    emits notifications/progress frames, and concludes with the final JSON-RPC response.
	{
		body := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"slow_listen","arguments":{"delay_ms":95},"_meta":{"progressToken":"tok-42"}}}`
		req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(body))
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Mcp-Session-Id", "sess-123")
		rec := httptest.NewRecorder()
		HandleMCPRPC(rec, req, h, auth, AuthContext{Kind: "secret-key"})
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
			t.Fatalf("expected SSE upgrade for long call, got Content-Type=%q", ct)
		}
		if sid := rec.Header().Get("Mcp-Session-Id"); sid != "sess-123" {
			t.Fatalf("expected Mcp-Session-Id preserved on SSE upgrade, got %q", sid)
		}
		raw := rec.Body.String()
		if !strings.Contains(raw, `"method":"notifications/progress"`) || !strings.Contains(raw, `"progressToken":"tok-42"`) {
			t.Fatalf("expected notifications/progress with progressToken in SSE stream, got:\n%s", raw)
		}
		if !strings.Contains(raw, `"text":"slow:slow_listen"`) {
			t.Fatalf("expected final JSON-RPC result in SSE stream, got:\n%s", raw)
		}
	}

	// 3. Long-running tool call with Accept: text/event-stream and NO progressToken emits : keepalive comments.
	{
		body := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"slow_listen","arguments":{"delay_ms":85}}}`
		req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(body))
		req.Header.Set("Accept", "text/event-stream")
		rec := httptest.NewRecorder()
		HandleMCPRPC(rec, req, h, auth, AuthContext{Kind: "secret-key"})
		raw := rec.Body.String()
		if !strings.Contains(raw, ": keepalive\n\n") || !strings.Contains(raw, `"text":"slow:slow_listen"`) {
			t.Fatalf("expected SSE keepalive + final result, got:\n%s", raw)
		}
	}

	// 4. Client disconnect cancels authCtx.Ctx inside CallTool immediately.
	{
		ctx, cancel := context.WithCancel(context.Background())
		body := `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"slow_listen","arguments":{"delay_ms":5000}}}`
		req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(body)).WithContext(ctx)
		req.Header.Set("Accept", "application/json, text/event-stream")
		rec := httptest.NewRecorder()
		done := make(chan struct{})
		go func() {
			HandleMCPRPC(rec, req, h, auth, AuthContext{Kind: "secret-key"})
			close(done)
		}()
		time.Sleep(45 * time.Millisecond)
		cancel()
		select {
		case <-done:
		case <-time.After(1 * time.Second):
			t.Fatal("HandleMCPRPC did not return promptly after client disconnect")
		}
		// Wait briefly for tool goroutine to record cancellation.
		deadline := time.Now().Add(500 * time.Millisecond)
		for h.canceledCount.Load() == 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if h.canceledCount.Load() == 0 {
			t.Fatal("expected tool CallTool authCtx.Ctx to be cancelled when HTTP client disconnected")
		}
	}

	// Verify extractProgressToken accepts numeric tokens too.
	if tok := extractProgressToken(json.RawMessage(`{"_meta":{"progressToken":99}}`)); string(tok) != "99" {
		t.Fatalf("expected numeric progressToken 99, got %q", string(tok))
	}
}
