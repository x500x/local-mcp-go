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
	"strings"
	"testing"

	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/server"
)

func TestSkydiveMCPGuardsModelsAndUIConfig(t *testing.T) {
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

	// 1. Verify skydive is exposed in DescriptorsFor
	descs := srv.Registry.DescriptorsFor(secretCtx)
	foundSkydive := false
	for _, d := range descs {
		if d["name"] == "skydive" {
			foundSkydive = true
			break
		}
	}
	if !foundSkydive {
		t.Fatalf("expected skydive tool in MCP descriptors")
	}

	// 2. Read-only actions (status, diagnostics, models) work under read-only OAuth without PIN
	for _, act := range []string{"status", "diagnostics"} {
		res := srv.Registry.CallTool("skydive", map[string]any{"action": act}, oauthReadCtx)
		if res.IsError {
			t.Fatalf("expected skydive(%s) to succeed under read-only OAuth, got: %+v", act, res)
		}
		if act == "status" && !strings.Contains(res.Content[0].Text, `"hideWindows":false`) {
			t.Fatalf("expected status to report hideWindows:false by default, got: %s", res.Content[0].Text)
		}
	}
	modRes := srv.Registry.CallTool("skydive", map[string]any{
		"action":   "models",
		"base_url": mockMagpie.URL,
	}, oauthReadCtx)
	if modRes.IsError || !strings.Contains(modRes.Content[0].Text, "auto/qwen4-vl-test") || strings.Contains(modRes.Content[0].Text, "text-only-model") {
		t.Fatalf("expected vision+tool model filtering from mock Magpie gateway, got: %+v", modRes)
	}

	// 3. Mutating actions block read-only OAuth, require control_pin for control OAuth, and enforce ALLOW_GUI=1
	roStart := srv.Registry.CallTool("skydive", map[string]any{"action": "start", "prompt": "click button"}, oauthReadCtx)
	if !roStart.IsError || !strings.Contains(roStart.Content[0].Text, core.OAuthScopeControl) {
		t.Fatalf("expected read-only OAuth to be rejected on skydive(start), got: %+v", roStart)
	}
	noPinStart := srv.Registry.CallTool("skydive", map[string]any{"action": "forget"}, oauthCtrlCtx)
	if !noPinStart.IsError || !strings.Contains(noPinStart.Content[0].Text, "control_pin") {
		t.Fatalf("expected OAuth without control_pin to fail on skydive(forget), got: %+v", noPinStart)
	}
	noGuiStart := srv.Registry.CallTool("skydive", map[string]any{"action": "start", "prompt": "click button"}, secretCtx)
	if !noGuiStart.IsError || !strings.Contains(noGuiStart.Content[0].Text, "ALLOW_GUI=0") {
		t.Fatalf("expected ALLOW_GUI=0 to block skydive(start), got: %+v", noGuiStart)
	}

	// 4. Verify UI /api/ui/skydive/* endpoints and .env persistence (including SKYDIVE_HIDE_WINDOWS)
	h := srv.Handler()
	loginReq := httptest.NewRequest(http.MethodPost, "/api/ui/login", strings.NewReader(`{"key":"test-secret-skydive"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK || len(loginRec.Result().Cookies()) == 0 {
		t.Fatalf("UI login failed: %d", loginRec.Code)
	}
	cookie := loginRec.Result().Cookies()[0]

	cfgPayload, _ := json.Marshal(map[string]any{
		"baseUrl":         mockMagpie.URL,
		"model":           "auto/qwen4-vl-test",
		"transcribeModel": "workbuddy/workbuddy-transcribe",
		"mode":            "direct",
		"speed":           "fast",
		"display":         0,
		"voice":           true,
		"remember":        false,
		"hideWindows":     true,
		"instructions":    "Prefer keyboard shortcuts",
	})
	cfgReq := httptest.NewRequest(http.MethodPost, "/api/ui/skydive/config", bytes.NewReader(cfgPayload))
	cfgReq.Header.Set("Content-Type", "application/json")
	cfgReq.AddCookie(cookie)
	cfgRec := httptest.NewRecorder()
	h.ServeHTTP(cfgRec, cfgReq)
	if cfgRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ui/skydive/config failed: %d %s", cfgRec.Code, cfgRec.Body.String())
	}
	if !srv.Config.State().SkydiveHideWindows || !srv.Config.State().SkydiveVoice || srv.Config.State().SkydiveTranscribeModel != "workbuddy/workbuddy-transcribe" {
		t.Fatalf("expected SkydiveHideWindows=true, SkydiveVoice=true, SkydiveTranscribeModel set after config update")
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
		"SKYDIVE_HIDE_WINDOWS=1",
	} {
		if !strings.Contains(envText, want) {
			t.Fatalf("expected .env to contain %q, got:\n%s", want, envText)
		}
	}

	// Reset hideWindows & voice back to default false and verify SKYDIVE_HIDE_WINDOWS=0 / SKYDIVE_VOICE=0 persist
	resetPayload, _ := json.Marshal(map[string]any{"hideWindows": false, "voice": false})
	resetReq := httptest.NewRequest(http.MethodPost, "/api/ui/skydive/config", bytes.NewReader(resetPayload))
	resetReq.Header.Set("Content-Type", "application/json")
	resetReq.AddCookie(cookie)
	resetRec := httptest.NewRecorder()
	h.ServeHTTP(resetRec, resetReq)
	if resetRec.Code != http.StatusOK || srv.Config.State().SkydiveHideWindows {
		t.Fatalf("expected SkydiveHideWindows=false after reset, code=%d", resetRec.Code)
	}
	envBytes2, _ := os.ReadFile(filepath.Join(tmp, ".env"))
	if !strings.Contains(string(envBytes2), "SKYDIVE_HIDE_WINDOWS=0") {
		t.Fatalf("expected .env to contain SKYDIVE_HIDE_WINDOWS=0 after reset, got:\n%s", string(envBytes2))
	}

	for _, ep := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/ui/skydive/state"},
		{http.MethodGet, "/api/ui/skydive/models"},
		{http.MethodGet, "/api/ui/skydive/report"},
		{http.MethodPost, "/api/ui/skydive/forget"},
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
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s returned %d: %s", ep.method, ep.path, rec.Code, rec.Body.String())
		}
	}

	// Verify /api/ui/skydive/voiceprint/enroll, adjustable threshold, systemAudioGuard, and MCP voice_guard / voice_clear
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

	// Update voiceThreshold + systemAudioGuard via MCP tool action=voice_guard
	vgRes := srv.Registry.CallTool("skydive", map[string]any{
		"action":             "voice_guard",
		"voice_lock":         true,
		"voice_threshold":    0.83,
		"system_audio_guard": false,
		"control_pin":        "246810",
	}, oauthCtrlCtx)
	if vgRes.IsError {
		t.Fatalf("skydive action=voice_guard failed: %v", vgRes.Content)
	}
	if srv.Config.State().SkydiveVoiceThreshold != 0.83 || srv.Config.State().SkydiveSystemAudioGuard {
		t.Fatalf("unexpected guard state after voice_guard: thresh=%.2f sysGuard=%v",
			srv.Config.State().SkydiveVoiceThreshold, srv.Config.State().SkydiveSystemAudioGuard)
	}

	// Clear voiceprint via /api/ui/skydive/voiceprint/clear
	clearReq := httptest.NewRequest(http.MethodPost, "/api/ui/skydive/voiceprint/clear", strings.NewReader(`{}`))
	clearReq.Header.Set("Content-Type", "application/json")
	clearReq.AddCookie(cookie)
	clearRec := httptest.NewRecorder()
	h.ServeHTTP(clearRec, clearReq)
	if clearRec.Code != http.StatusOK || srv.Skydive.VoiceprintStatus().Enrolled || srv.Config.State().SkydiveVoiceLock {
		t.Fatalf("expected cleared voiceprint & SkydiveVoiceLock=false, code=%d", clearRec.Code)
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
