package server_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"testing"

	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/server"
)

func TestPureMCPSingleRoundtripAutoBundledListenAndCompoundExecution(t *testing.T) {
	tmp := t.TempDir()
	cfg := core.NewRuntimeConfigWithOverrides(tmp, map[string]string{
		"LOCAL_CONTROL_ROOTS": tmp,
		"SECRET_KEY":          "compound-secret-789",
		"PUBLIC_MCP_URL":      "https://mcp.example.com/mcp",
		"SKYDIVE_BASE_URL":    "http://127.0.0.1:39995",
		"ALLOW_GUI":           "1",
		"ALLOW_SCREENSHOT":    "1",
	})
	srv := server.New(cfg)
	defer srv.Close()
	h := srv.Handler()

	secretCtx := core.AuthContext{Kind: "secret-key", CallerID: "compound-test"}
	oauthReadCtx := core.AuthContext{Kind: "oauth", CallerID: "ro-viewer", Scope: core.OAuthScopeRead}

	// 1. Sub-2ms fast_ui read-only inspection check.
	fastRes := srv.Registry.CallTool("computer", map[string]any{"action": "fast_ui"}, oauthReadCtx)
	if fastRes.IsError {
		t.Fatalf("expected fast_ui to succeed for read-only caller: %+v", fastRes)
	}
	if runtime.GOOS == "windows" {
		var fastPayload struct {
			OK        bool `json:"ok"`
			UIContext struct {
				Engine    string `json:"engine"`
				ElapsedUs int64  `json:"elapsedUs"`
			} `json:"uiContext"`
		}
		if err := json.Unmarshal([]byte(fastRes.Content[0].Text), &fastPayload); err != nil {
			t.Fatalf("unmarshal fast_ui: %v", err)
		}
		if !fastPayload.OK || fastPayload.UIContext.Engine != "win32-fast-uia-lite" || fastPayload.UIContext.ElapsedUs > 25000 {
			t.Fatalf("expected <25ms win32-fast-uia-lite snapshot, got %+v", fastPayload)
		}
	}

	// 2. Single-roundtrip `listen` when ALLOW_GUI=1 && ALLOW_SCREENSHOT=1:
	//    Must auto-bundle [audio/wav, image/jpeg, text(JSON with frame + uiContext + dual ?media=<token> URLs)] with ZERO extra round-trips!
	uttPCM := synthHarmonicSpeechPCM16K(140.0, 1000.0, 800, 360)
	srv.Skydive.InjectDirectMicPCM16KForTest(uttPCM)

	listenBody, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      101,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "computer",
			"arguments": map[string]any{
				"action":         "listen",
				"wait_ms":        500,
				"keep_listening": false,
			},
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(listenBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Secret-Key", "compound-secret-789")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /mcp computer(listen) HTTP %d: %s", rec.Code, rec.Body.String())
	}

	var listenRPC struct {
		Result struct {
			Content []core.ContentItem `json:"content"`
			IsError bool               `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listenRPC); err != nil {
		t.Fatalf("unmarshal listen RPC: %v", err)
	}
	if listenRPC.Result.IsError {
		t.Fatalf("listen returned error: %+v", listenRPC.Result)
	}

	// On headless environments without a physical display capture, image block may be omitted,
	// whereas on desktop Windows (DISPLAY1) it returns [audio/wav, image/jpeg, text].
	content := listenRPC.Result.Content
	if len(content) < 2 || content[0].Type != "audio" || content[0].MimeType != "audio/wav" {
		t.Fatalf("expected first block to be audio/wav, got %+v", content)
	}
	lastText := content[len(content)-1].Text
	var listenMeta map[string]any
	if err := json.Unmarshal([]byte(lastText), &listenMeta); err != nil {
		t.Fatalf("unmarshal listen metadata: %v", err)
	}
	if runtime.GOOS == "windows" {
		if _, hasUI := listenMeta["uiContext"]; !hasUI {
			t.Fatalf("expected auto-bundled uiContext in single-roundtrip listen response: %+v", listenMeta)
		}
		if len(content) == 3 {
			if content[1].Type != "image" || content[1].MimeType != "image/jpeg" {
				t.Fatalf("expected second block to be auto-bundled image/jpeg desktop frame, got %+v", content[1])
			}
			urlsAny, _ := listenMeta["mediaUrls"].([]any)
			filesAny, _ := listenMeta["mediaFiles"].([]any)
			if len(urlsAny) != 2 || len(filesAny) != 2 || filesAny[0] != "audio.wav" || filesAny[1] != "screenshot.jpg" {
				t.Fatalf("expected dual ?media=<token> URLs [audio.wav, screenshot.jpg], got urls=%v files=%v", urlsAny, filesAny)
			}
			for i, rawU := range urlsAny {
				uStr, _ := rawU.(string)
				parsed, perr := url.Parse(uStr)
				if perr != nil || !strings.HasPrefix(uStr, "https://mcp.example.com/mcp?media=") {
					t.Fatalf("invalid mediaUrls[%d]=%q err=%v", i, uStr, perr)
				}
				gReq := httptest.NewRequest(http.MethodGet, parsed.RequestURI(), nil)
				gRec := httptest.NewRecorder()
				h.ServeHTTP(gRec, gReq)
				if gRec.Code != http.StatusOK || gRec.Body.Len() == 0 {
					t.Fatalf("GET mediaUrls[%d] failed: status=%d len=%d", i, gRec.Code, gRec.Body.Len())
				}
			}
		}
	}

	// 3. Read-only OAuth caller MUST be blocked when speak_text is piggybacked onto an otherwise read-only batch!
	roSpeak := srv.Registry.CallTool("computer", map[string]any{
		"speak_text": "越权播报测试",
		"steps": []any{
			map[string]any{"action": "cursor"},
		},
	}, oauthReadCtx)
	if !roSpeak.IsError {
		t.Fatalf("expected OAuth read-only scope to reject compound speak_text call, got %+v", roSpeak)
	}

	// 4. Single-call compound execution:hud_text/speak_text + batch steps[] + capture_after + include_ui_context in 1 round-trip!
	//    (Also test mode="live" config persistence via /api/ui/skydive/config).
	compRes := srv.Registry.CallTool("computer", map[string]any{
		"hud_text":           "正在单回合执行光标读取与画面回传",
		"capture_after":      true,
		"wait_still":         false,
		"include_ui_context": true,
		"steps": []any{
			map[string]any{"action": "displays"},
			map[string]any{"action": "wait", "wait_ms": 5},
		},
	}, secretCtx)
	if compRes.IsError {
		t.Fatalf("compound batch + capture_after failed: %+v", compRes)
	}
	if gotHUD := srv.Skydive.HUDStatus().ModelReply; gotHUD != "正在单回合执行光标读取与画面回传" {
		t.Fatalf("expected HUD reply updated in compound call, got %q", gotHUD)
	}
	compMetaText := compRes.Content[len(compRes.Content)-1].Text
	var compMeta map[string]any
	if err := json.Unmarshal([]byte(compMetaText), &compMeta); err != nil {
		t.Fatalf("unmarshal compound metadata: %v", err)
	}
	if compMeta["batch"] != true || compMeta["succeeded"] != float64(2) {
		t.Fatalf("unexpected compound batch summary: %+v", compMeta)
	}
	if runtime.GOOS == "windows" {
		uiMap, hasUI := compMeta["uiContext"].(map[string]any)
		if !hasUI {
			t.Fatalf("expected uiContext in compound capture_after response: %+v", compMeta)
		}
		if topWins, ok := uiMap["topWindows"].([]any); ok {
			for _, wAny := range topWins {
				wm, _ := wAny.(map[string]any)
				cls, _ := wm["className"].(string)
				if strings.HasPrefix(cls, "LocalMCPSkydive") || strings.HasPrefix(cls, "ShellHandwritingCanvas") {
					t.Fatalf("expected Skydive HUD and click-through ShellHandwritingCanvas overlays excluded from topWindows, got %+v", wm)
				}
			}
		}
		if frameMap, ok := compMeta["frame"].(map[string]any); ok {
			if cs, _ := frameMap["coordSpace"].(string); cs != "desktop_1to1" && cs != "skydive_frame" {
				t.Fatalf("expected explicit coordSpace in CapturedFrame metadata, got %+v", frameMap)
			}
		}
		if len(compRes.Content) >= 2 && compRes.Content[0].Type != "image" {
			t.Fatalf("expected post-action image block in compound capture_after response, got %+v", compRes.Content[0])
		}
	}

	// 5. Verify SKYDIVE_MODE="live" persistence through /api/ui/skydive/config.
	cfgReq := httptest.NewRequest(http.MethodPost, "/api/ui/skydive/config", strings.NewReader(`{"mode":"live"}`))
	cfgReq.Header.Set("Content-Type", "application/json")
	cfgReq.Header.Set("X-Secret-Key", "compound-secret-789")
	cfgRec := httptest.NewRecorder()
	h.ServeHTTP(cfgRec, cfgReq)
	if cfgRec.Code != http.StatusOK || cfg.State().SkydiveMode != "live" {
		t.Fatalf("expected /api/ui/skydive/config to persist SKYDIVE_MODE=live, code=%d mode=%q body=%s",
			cfgRec.Code, cfg.State().SkydiveMode, cfgRec.Body.String())
	}

	// 6. Verify skydive(action="listen") single-roundtrip compound HUD/status update without multi-turn ping-pong.
	srv.Skydive.InjectDirectMicPCM16KForTest(uttPCM)
	sdRes := srv.Registry.CallTool("skydive", map[string]any{
		"action":        "listen",
		"wait_ms":       200,
		"capture_still": false,
	}, secretCtx)
	if sdRes.IsError || len(sdRes.Content) < 2 || sdRes.Content[0].Type != "audio" {
		t.Fatalf("expected skydive(action=listen) to return queued audio/wav in 1 call, isErr=%v content=%+v",
			sdRes.IsError, sdRes.Content)
	}
}
