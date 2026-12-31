package server_test

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/server"
	"github.com/x500x/local-mcp-go/internal/skydive"
	"github.com/x500x/local-mcp-go/internal/ui"
)

func TestSkydiveSubsystemComputerFusionGuardsAndAdminOpsPanel(t *testing.T) {
	mockMagpie := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"auto/qwen4-vl-test","magpie_label":"Qwen4 VL Test","owned_by":"magpie","tool_call":true,"modalities":{"input":["text","image"]}},{"id":"text-only-model","tool_call":true,"modalities":{"input":["text"]}}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer mockMagpie.Close()

	tmp := t.TempDir()
	t.Setenv("LOCAL_CONTROL_ROOTS", tmp)
	t.Setenv("ALLOW_GUI", "0")
	t.Setenv("ALLOW_SCREENSHOT", "1")
	t.Setenv("ALLOW_AGENTS", "1")
	t.Setenv("SECRET_KEY", "test-secret-skydive")
	t.Setenv("LOCAL_CONTROL_PIN", "246810")
	t.Setenv("CONNECTION_MODE", "tunnel")

	srv := server.New(core.NewRuntimeConfig(tmp))
	defer srv.Close()

	// 0. Verify SkydiveHideWindows is independent of HideTaskWindows and defaults to false (not hidden)
	st0 := srv.Config.State()
	if !st0.HideTaskWindows {
		t.Fatalf("expected global HideTaskWindows default true")
	}
	if st0.SkydiveHideWindows {
		t.Fatalf("expected dedicated SkydiveHideWindows default false (not hidden)")
	}
	if !srv.Skydive.EffectiveHideWindows(st0.HideTaskWindows) {
		t.Fatalf("expected EffectiveHideWindows to preserve global HideTaskWindows when Skydive is idle")
	}

	secretCtx := core.AuthContext{Kind: "secret-key", CallerID: "test"}
	oauthReadCtx := core.AuthContext{Kind: "oauth", CallerID: "oauth-ro", Scope: core.OAuthScopeRead}
	oauthCtrlCtx := core.AuthContext{Kind: "oauth", CallerID: "oauth-rw", Scope: core.OAuthScopeRead + " " + core.OAuthScopeControl}

	// 1. Verify `computer` integrates Skydive chassis primitives AND `skydive` prunes bloated config/admin actions
	descs := srv.Registry.DescriptorsFor(secretCtx)
	var skydiveDesc, computerDesc map[string]any
	for _, d := range descs {
		switch d["name"] {
		case "skydive":
			skydiveDesc = d
		case "computer":
			computerDesc = d
		}
	}
	if skydiveDesc == nil || computerDesc == nil {
		t.Fatalf("expected both computer and skydive tools in MCP descriptors")
	}

	compProps := computerDesc["inputSchema"].(map[string]any)["properties"].(map[string]any)
	compActions := toStringSlice(compProps["action"].(map[string]any)["enum"])
	for _, wantAct := range []string{"displays", "wait_still", "ink", "clear_ink", "drag", "scroll", "exec", "delegate"} {
		if !slices.Contains(compActions, wantAct) {
			t.Fatalf("expected computer action enum to include Skydive chassis action %q, got %v", wantAct, compActions)
		}
	}
	for _, wantProp := range []string{"include_strip", "wait_still", "yield_on_human", "shape", "color"} {
		if _, ok := compProps[wantProp]; !ok {
			t.Fatalf("expected computer schema to expose %q", wantProp)
		}
	}

	sdProps := skydiveDesc["inputSchema"].(map[string]any)["properties"].(map[string]any)
	sdActions := toStringSlice(sdProps["action"].(map[string]any)["enum"])
	for _, bloatedAct := range []string{"voice_enroll", "voice_clear", "voice_guard", "models", "hide_windows", "forget"} {
		if slices.Contains(sdActions, bloatedAct) {
			t.Fatalf("expected bloated admin/config action %q to be pruned from skydive MCP schema", bloatedAct)
		}
		res := srv.Registry.CallTool("skydive", map[string]any{"action": bloatedAct}, secretCtx)
		if !res.IsError {
			t.Fatalf("expected pruned action %q to be rejected by skydive MCP handler", bloatedAct)
		}
	}
	for _, bloatedProp := range []string{"base_url", "account", "transcribe_model", "voice_lock", "voice_threshold", "system_audio_guard", "wav_base64", "enroll_seconds", "hide_windows"} {
		if _, exists := sdProps[bloatedProp]; exists {
			t.Fatalf("expected bloated config property %q to be pruned from skydive MCP schema", bloatedProp)
		}
	}

	// 2. Read-only actions work under read-only OAuth without PIN (both computer(displays) and skydive(status/diagnostics))
	dispRes := srv.Registry.CallTool("computer", map[string]any{"action": "displays"}, oauthReadCtx)
	if dispRes.IsError || !strings.Contains(dispRes.Content[0].Text, `"subsystem":"skydive"`) {
		t.Fatalf("expected computer(displays) to succeed under read-only OAuth, got: %+v", dispRes)
	}
	for _, act := range []string{"status", "diagnostics"} {
		res := srv.Registry.CallTool("skydive", map[string]any{"action": act}, oauthReadCtx)
		if res.IsError {
			t.Fatalf("expected skydive(%s) to succeed under read-only OAuth, got: %+v", act, res)
		}
		if act == "status" && !strings.Contains(res.Content[0].Text, `"hideWindows":false`) {
			t.Fatalf("expected status to report hideWindows:false by default, got: %s", res.Content[0].Text)
		}
	}

	// 3. Human-takeover yield & emergency circuit breaker protect direct `computer` calls
	srv.Config.UpdateState(func(cs *core.ConfigState) { cs.AllowGui = true })
	// Simulate physical user moving the mouse -> mouse actions yield, but yield_on_human=false bypasses yield
	srv.Skydive.RecordSimUserInput(skydive.UserInput{Kind: skydive.UserMoved, X: 100, Y: 100})
	yieldClick := srv.Registry.CallTool("computer", map[string]any{
		"action": "click",
		"x":      120,
		"y":      120,
	}, secretCtx)
	if !yieldClick.IsError || !strings.Contains(yieldClick.Content[0].Text, "HUMAN_TAKEOVER_YIELD") {
		t.Fatalf("expected computer(click) to yield during simulated physical mouse movement, got: %+v", yieldClick)
	}
	// Clear user input via UserLetGo
	srv.Skydive.RecordSimUserInput(skydive.UserInput{Kind: skydive.UserLetGo})

	// Trip circuit breaker and verify `computer` mutations & `skydive(start)` are blocked until cleared
	srv.Skydive.SetCircuitBreaker(true, "unit_test_trip")
	cbClick := srv.Registry.CallTool("computer", map[string]any{"action": "click", "x": 50, "y": 50}, secretCtx)
	if !cbClick.IsError || !strings.Contains(cbClick.Content[0].Text, "SKYDIVE_CIRCUIT_BREAKER") {
		t.Fatalf("expected circuit breaker to block computer(click), got: %+v", cbClick)
	}
	cbInk := srv.Registry.CallTool("computer", map[string]any{"action": "ink", "shape": "circle", "x": 80, "y": 80}, secretCtx)
	if !cbInk.IsError || !strings.Contains(cbInk.Content[0].Text, "SKYDIVE_CIRCUIT_BREAKER") {
		t.Fatalf("expected circuit breaker to block computer(ink), got: %+v", cbInk)
	}
	srv.Skydive.SetCircuitBreaker(false, "")
	srv.Config.UpdateState(func(cs *core.ConfigState) { cs.AllowGui = false })

	// 4. Mutating actions block read-only OAuth, require control_pin for control OAuth, and enforce ALLOW_GUI=1
	roStart := srv.Registry.CallTool("skydive", map[string]any{"action": "start", "prompt": "click button"}, oauthReadCtx)
	if !roStart.IsError || !strings.Contains(roStart.Content[0].Text, core.OAuthScopeControl) {
		t.Fatalf("expected read-only OAuth to be rejected on skydive(start), got: %+v", roStart)
	}
	noPinClear := srv.Registry.CallTool("skydive", map[string]any{"action": "clear_drawings"}, oauthCtrlCtx)
	if !noPinClear.IsError || !strings.Contains(noPinClear.Content[0].Text, "control_pin") {
		t.Fatalf("expected OAuth without control_pin to fail on skydive(clear_drawings), got: %+v", noPinClear)
	}
	noGuiStart := srv.Registry.CallTool("skydive", map[string]any{"action": "start", "prompt": "click button"}, secretCtx)
	if !noGuiStart.IsError || !strings.Contains(noGuiStart.Content[0].Text, "ALLOW_GUI=0") {
		t.Fatalf("expected ALLOW_GUI=0 to block skydive(start), got: %+v", noGuiStart)
	}

	// 5. Verify /admin HTML IA: Skydive moved out of 权限与隐私 into 扩展与运维, chatbox removed, pure ops/circuit-breaker rendered
	adminHTML := ui.RenderAdminConsoleHTML("LocalMCP", "test", "auto", "zh")
	extGroupIdx := strings.Index(adminHTML, `<div class="nav-group">扩展与运维</div>`)
	skydiveNavIdx := strings.Index(adminHTML, `<button class="nav-btn" data-sec="skydive">`)
	if extGroupIdx < 0 || skydiveNavIdx < extGroupIdx {
		t.Fatalf("expected data-sec=\"skydive\" nav button to be placed under 扩展与运维 (after %d), got %d", extGroupIdx, skydiveNavIdx)
	}
	for _, removedChatID := range []string{"skydivePromptInput", "startSkydiveTask(", "sendSkydiveSay(", "toggleSkydiveLiveVoice("} {
		if strings.Contains(adminHTML, removedChatID) {
			t.Fatalf("expected web chat element/handler %q to be removed from /admin console", removedChatID)
		}
	}
	for _, requiredOpsID := range []string{"skydiveCircuitBtn", "skydiveHwDisplays", "skydiveHwGrants", "skydiveHwGuards", "skydiveHwRuntime"} {
		if !strings.Contains(adminHTML, requiredOpsID) {
			t.Fatalf("expected ops/self-check element %q in /admin console", requiredOpsID)
		}
	}

	// 6. Verify UI /api/ui/skydive/* endpoints, circuit breaker toggle, removal of web chat launcher, and .env persistence
	h := srv.Handler()
	loginReq := httptest.NewRequest(http.MethodPost, "/api/ui/login", strings.NewReader(`{"key":"test-secret-skydive"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK || len(loginRec.Result().Cookies()) == 0 {
		t.Fatalf("UI login failed: %d", loginRec.Code)
	}
	cookie := loginRec.Result().Cookies()[0]

	// Web chat launcher /api/ui/skydive/start and order(do=text) must be rejected
	chatStartReq := httptest.NewRequest(http.MethodPost, "/api/ui/skydive/start", strings.NewReader(`{"prompt":"hello"}`))
	chatStartReq.Header.Set("Content-Type", "application/json")
	chatStartReq.AddCookie(cookie)
	chatStartRec := httptest.NewRecorder()
	h.ServeHTTP(chatStartRec, chatStartReq)
	if chatStartRec.Code != http.StatusBadRequest {
		t.Fatalf("expected /api/ui/skydive/start web chat launcher to return 400, got %d", chatStartRec.Code)
	}
	chatOrderReq := httptest.NewRequest(http.MethodPost, "/api/ui/skydive/order", strings.NewReader(`{"do":"text","text":"hello"}`))
	chatOrderReq.Header.Set("Content-Type", "application/json")
	chatOrderReq.AddCookie(cookie)
	chatOrderRec := httptest.NewRecorder()
	h.ServeHTTP(chatOrderRec, chatOrderReq)
	if chatOrderRec.Code != http.StatusBadRequest {
		t.Fatalf("expected /api/ui/skydive/order(do=text) to return 400, got %d", chatOrderRec.Code)
	}

	// Circuit breaker UI API trip & clear
	tripReq := httptest.NewRequest(http.MethodPost, "/api/ui/skydive/circuit", strings.NewReader(`{"tripped":true,"reason":"ui_test"}`))
	tripReq.Header.Set("Content-Type", "application/json")
	tripReq.AddCookie(cookie)
	tripRec := httptest.NewRecorder()
	h.ServeHTTP(tripRec, tripReq)
	if tripRec.Code != http.StatusOK || !strings.Contains(tripRec.Body.String(), `"circuitBreaker":true`) {
		t.Fatalf("POST /api/ui/skydive/circuit(true) failed: %d %s", tripRec.Code, tripRec.Body.String())
	}
	untripReq := httptest.NewRequest(http.MethodPost, "/api/ui/skydive/circuit", strings.NewReader(`{"tripped":false}`))
	untripReq.Header.Set("Content-Type", "application/json")
	untripReq.AddCookie(cookie)
	untripRec := httptest.NewRecorder()
	h.ServeHTTP(untripRec, untripReq)
	if untripRec.Code != http.StatusOK || !strings.Contains(untripRec.Body.String(), `"circuitBreaker":false`) {
		t.Fatalf("POST /api/ui/skydive/circuit(false) failed: %d %s", untripRec.Code, untripRec.Body.String())
	}

	cfgPayload, _ := json.Marshal(map[string]any{
		"baseUrl":          mockMagpie.URL,
		"model":            "auto/qwen4-vl-test",
		"transcribeModel":  "workbuddy/workbuddy-transcribe",
		"mode":             "direct",
		"speed":            "fast",
		"display":          0,
		"voice":            true,
		"voiceTranscribe":  true,
		"voiceLock":        true,
		"voiceThreshold":   0.83,
		"systemAudioGuard": false,
		"remember":         false,
		"hideWindows":      true,
		"instructions":     "Prefer keyboard shortcuts",
	})
	cfgReq := httptest.NewRequest(http.MethodPost, "/api/ui/skydive/config", bytes.NewReader(cfgPayload))
	cfgReq.Header.Set("Content-Type", "application/json")
	cfgReq.AddCookie(cookie)
	cfgRec := httptest.NewRecorder()
	h.ServeHTTP(cfgRec, cfgReq)
	if cfgRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ui/skydive/config failed: %d %s", cfgRec.Code, cfgRec.Body.String())
	}
	stCfg := srv.Config.State()
	if !stCfg.SkydiveHideWindows || !stCfg.SkydiveVoice || !stCfg.SkydiveVoiceTranscribe || stCfg.SkydiveVoiceThreshold != 0.83 || stCfg.SkydiveSystemAudioGuard || stCfg.SkydiveTranscribeModel != "workbuddy/workbuddy-transcribe" {
		t.Fatalf("unexpected state after /api/ui/skydive/config: %+v", stCfg)
	}

	envBytes, err := os.ReadFile(filepath.Join(tmp, ".env"))
	if err != nil {
		t.Fatalf("read .env: %v", err)
	}
	envText := string(envBytes)
	for _, want := range []string{
		"SKYDIVE_MODEL=auto/qwen4-vl-test",
		"SKYDIVE_TRANSCRIBE_MODEL=workbuddy/workbuddy-transcribe",
		"SKYDIVE_MODE=direct",
		"SKYDIVE_SPEED=fast",
		"SKYDIVE_MEMORY=0",
		"SKYDIVE_VOICE=1",
		"SKYDIVE_VOICE_TRANSCRIBE=1",
		"SKYDIVE_HIDE_WINDOWS=1",
		"SKYDIVE_VOICE_THRESHOLD=0.83",
		"SKYDIVE_SYSTEM_AUDIO_GUARD=0",
	} {
		if !strings.Contains(envText, want) {
			t.Fatalf("expected .env to contain %q, got:\n%s", want, envText)
		}
	}

	// Reset hideWindows & voice back to default false
	resetPayload, _ := json.Marshal(map[string]any{"hideWindows": false, "voice": false})
	resetReq := httptest.NewRequest(http.MethodPost, "/api/ui/skydive/config", bytes.NewReader(resetPayload))
	resetReq.Header.Set("Content-Type", "application/json")
	resetReq.AddCookie(cookie)
	resetRec := httptest.NewRecorder()
	h.ServeHTTP(resetRec, resetReq)
	if resetRec.Code != http.StatusOK || srv.Config.State().SkydiveHideWindows {
		t.Fatalf("expected SkydiveHideWindows=false after reset, code=%d", resetRec.Code)
	}

	for _, ep := range []struct {
		method string
		path   string
		check  string
	}{
		{http.MethodGet, "/api/ui/skydive/state", `"topology"`},
		{http.MethodGet, "/api/ui/skydive/models?baseUrl=" + mockMagpie.URL, "auto/qwen4-vl-test"},
		{http.MethodGet, "/api/ui/skydive/report", "LocalMCP Skydive Diagnostic Report"},
		{http.MethodPost, "/api/ui/skydive/forget", `"forgotten":true`},
	} {
		var body *strings.Reader
		if ep.method == http.MethodPost {
			body = strings.NewReader(`{}`)
		} else {
			body = strings.NewReader("")
		}
		req := httptest.NewRequest(ep.method, ep.path, body)
		if ep.method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
		}
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), ep.check) {
			t.Fatalf("%s %s unexpected (%d): %s", ep.method, ep.path, rec.Code, rec.Body.String())
		}
	}

	// Verify /api/ui/skydive/voiceprint/enroll & clear via Admin Ops API
	synthEnrollWAV := buildTestVoicedWAV16K(1.8, 130.0)
	enrollBody, _ := json.Marshal(map[string]any{
		"mode":         "wav",
		"wavBase64":    base64.StdEncoding.EncodeToString(synthEnrollWAV),
		"appendSample": false,
		"enableLock":   true,
	})
	enrollReq := httptest.NewRequest(http.MethodPost, "/api/ui/skydive/voiceprint/enroll", bytes.NewReader(enrollBody))
	enrollReq.Header.Set("Content-Type", "application/json")
	enrollReq.AddCookie(cookie)
	enrollRec := httptest.NewRecorder()
	h.ServeHTTP(enrollRec, enrollReq)
	if enrollRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ui/skydive/voiceprint/enroll failed (%d): %s", enrollRec.Code, enrollRec.Body.String())
	}
	if !srv.Config.State().SkydiveVoiceLock || !srv.Skydive.VoiceprintStatus().Enrolled {
		t.Fatalf("expected SkydiveVoiceLock=true and voiceprint enrolled after enroll")
	}

	verifyBody, _ := json.Marshal(map[string]any{
		"mode":      "wav",
		"wavBase64": base64.StdEncoding.EncodeToString(synthEnrollWAV),
	})
	verifyReq := httptest.NewRequest(http.MethodPost, "/api/ui/skydive/voiceprint/verify", bytes.NewReader(verifyBody))
	verifyReq.Header.Set("Content-Type", "application/json")
	verifyReq.AddCookie(cookie)
	verifyRec := httptest.NewRecorder()
	h.ServeHTTP(verifyRec, verifyReq)
	if verifyRec.Code != http.StatusOK || !strings.Contains(verifyRec.Body.String(), `"passed":true`) {
		t.Fatalf("POST /api/ui/skydive/voiceprint/verify failed (%d): %s", verifyRec.Code, verifyRec.Body.String())
	}

	clearReq := httptest.NewRequest(http.MethodPost, "/api/ui/skydive/voiceprint/clear", strings.NewReader(`{}`))
	clearReq.Header.Set("Content-Type", "application/json")
	clearReq.AddCookie(cookie)
	clearRec := httptest.NewRecorder()
	h.ServeHTTP(clearRec, clearReq)
	if clearRec.Code != http.StatusOK || srv.Skydive.VoiceprintStatus().Enrolled || srv.Config.State().SkydiveVoiceLock {
		t.Fatalf("expected cleared voiceprint & SkydiveVoiceLock=false, code=%d", clearRec.Code)
	}
}

func toStringSlice(v any) []string {
	switch arr := v.(type) {
	case []string:
		return arr
	case []any:
		out := make([]string, 0, len(arr))
		for _, item := range arr {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func buildTestVoicedWAV16K(sec float64, f0 float64) []byte {
	const sr = 16000
	n := int(sec * sr)
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+n*2))
	buf.WriteString("WAVEfmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sr))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sr*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(n*2))
	for i := 0; i < n; i++ {
		tm := float64(i) / sr
		var v float64
		for h := 1; h <= 14; h++ {
			v += math.Sin(2*math.Pi*f0*float64(h)*tm) / float64(h)
		}
		s := int16(max(-32767.0, min(32767.0, v*9000.0)))
		_ = binary.Write(&buf, binary.LittleEndian, s)
	}
	return buf.Bytes()
}
