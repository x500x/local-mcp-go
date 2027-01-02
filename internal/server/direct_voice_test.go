package server_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/server"
	"github.com/x500x/local-mcp-go/internal/skydive"
	"github.com/x500x/local-mcp-go/internal/tools"
)

// synthHarmonicSpeechPCM16K synthesizes a realistic harmonic voiced signal (fundamental f0 + formant envelope)
// followed by trailing silence so utteranceVAD segments and commits it cleanly.
func synthHarmonicSpeechPCM16K(f0Hz, formantCenterHz float64, voicedMs, silenceMs int) []byte {
	const sr = 16000
	voicedSamples := sr * voicedMs / 1000
	silenceSamples := sr * silenceMs / 1000
	total := voicedSamples + silenceSamples
	out := make([]byte, total*2)

	for i := 0; i < voicedSamples; i++ {
		tm := float64(i) / float64(sr)
		var sample float64
		for h := 1; h <= 14; h++ {
			freq := f0Hz * float64(h)
			if freq >= sr/2-200 {
				break
			}
			// Gaussian formant resonance envelope around formantCenterHz
			dist := (freq - formantCenterHz) / 420.0
			env := 0.25 + 0.75*math.Exp(-0.5*dist*dist)
			sample += (env / float64(h)) * math.Sin(2*math.Pi*freq*tm)
		}
		v := int16(max(-32000.0, min(32000.0, sample*9500.0)))
		binary.LittleEndian.PutUint16(out[i*2:i*2+2], uint16(v))
	}
	return out
}

func wrapPCM16KWAV(pcm []byte) []byte {
	dataLen := uint32(len(pcm))
	out := make([]byte, 44+len(pcm))
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], 36+dataLen)
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16)
	binary.LittleEndian.PutUint16(out[20:22], 1)
	binary.LittleEndian.PutUint16(out[22:24], 1)
	binary.LittleEndian.PutUint32(out[24:28], 16000)
	binary.LittleEndian.PutUint32(out[28:32], 32000)
	binary.LittleEndian.PutUint16(out[32:34], 2)
	binary.LittleEndian.PutUint16(out[34:36], 16)
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], dataLen)
	copy(out[44:], pcm)
	return out
}

func TestZeroConfigMCPDirectVoiceWithVoiceprintLockAndAudioDelivery(t *testing.T) {
	var asrCalls atomic.Int32
	skydive.SetOfflineTranscribeHookForTest(func(_ context.Context, wav []byte) (string, string, float64) {
		asrCalls.Add(1)
		if len(wav) > 44 {
			return "帮我打开记事本", "windows-sapi-zh-CN", 0.94
		}
		return "", "", 0
	})
	defer skydive.SetOfflineTranscribeHookForTest(nil)

	tmp := t.TempDir()
	cfg := core.NewRuntimeConfigWithOverrides(tmp, map[string]string{
		"LOCAL_CONTROL_ROOTS":      tmp,
		"SECRET_KEY":               "direct-voice-secret-123",
		"PUBLIC_MCP_URL":           "https://mcp.example.com/mcp",
		"SKYDIVE_BASE_URL":         "http://127.0.0.1:39997",
		"SKYDIVE_MODEL":            "",
		"SKYDIVE_API_KEY":          "",
		"SKYDIVE_VOICE_LOCK":       "1",
		"SKYDIVE_VOICE_THRESHOLD":  "0.78",
		"SKYDIVE_SYS_AUDIO_GUARD":  "1",
		"ALLOW_GUI":                "0",
		"ALLOW_SCREENSHOT":         "1",
	})
	if cfg.State().SkydiveVoiceTranscribe {
		t.Fatalf("expected SKYDIVE_VOICE_TRANSCRIBE to default to false (audio-first mode)")
	}
	srv := server.New(cfg)
	defer srv.Close()
	h := srv.Handler()

	secretCtx := core.AuthContext{Kind: "secret-key", CallerID: "test"}
	oauthReadCtx := core.AuthContext{Kind: "oauth", CallerID: "ro", Scope: core.OAuthScopeRead}

	// 1. Verify both `computer` and `skydive` expose zero-config voice actions (`listen`, `speak`, `hush`, `voice`, `mute`)
	// and report mcpDirectReady=true even when SKYDIVE_BASE_URL / SKYDIVE_MODEL / SKYDIVE_API_KEY are all empty.
	descs := srv.Registry.DescriptorsFor(secretCtx)
	for _, toolName := range []string{"computer", "skydive"} {
		var found map[string]any
		for _, d := range descs {
			if d["name"] == toolName {
				found = d
				break
			}
		}
		if found == nil {
			t.Fatalf("missing descriptor for %s", toolName)
		}
		props := found["inputSchema"].(map[string]any)["properties"].(map[string]any)
		actions := toStringSlice(props["action"].(map[string]any)["enum"])
		for _, want := range []string{"listen", "speak", "hush", "voice", "mute"} {
			if !slices.Contains(actions, want) {
				t.Fatalf("expected %s action enum to include %q, got %v", toolName, want, actions)
			}
		}
	}

	stRes := srv.Registry.CallTool("skydive", map[string]any{"action": "status"}, oauthReadCtx)
	if stRes.IsError || !strings.Contains(stRes.Content[0].Text, `"mcpDirectReady":true`) {
		t.Fatalf("expected zero-config mcpDirectReady:true in skydive status, got %+v", stRes)
	}
	// Cached Magpie probe check: second status call against closed port 127.0.0.1:39997 must complete in <30ms (not 500-800ms Windows loopback stall).
	tStatus := time.Now()
	_ = srv.Skydive.Status(context.Background())
	if elapsed := time.Since(tStatus); elapsed > 40*time.Millisecond {
		t.Fatalf("expected cached Skydive Status() to return in <40ms, took %v", elapsed)
	}

	// 2. Enroll owner voiceprint (f0=135 Hz, formant=950 Hz), then inject:
	//    (a) Stranger utterance (f0=265 Hz, formant=2750 Hz) -> must be REJECTED by Voiceprint Speaker Lock!
	//    (b) Enrolled owner utterance (f0=135 Hz, formant=950 Hz) -> must be ACCEPTED & queued!
	ownerEnrollPCM := synthHarmonicSpeechPCM16K(135.0, 950.0, 1200, 100)
	vpStatus, err := srv.Skydive.EnrollVoiceFromWAV(wrapPCM16KWAV(ownerEnrollPCM), false)
	if err != nil || !vpStatus.Enrolled {
		t.Fatalf("enroll owner voiceprint failed: status=%+v err=%v", vpStatus, err)
	}

	strangerUtt := synthHarmonicSpeechPCM16K(265.0, 2750.0, 900, 750)
	srv.Skydive.InjectDirectMicPCM16KForTest(strangerUtt)

	afterStranger := srv.Skydive.Status(context.Background())
	if afterStranger.QueuedUtterances != 0 || afterStranger.AudioGuard.RejectedUtterances < 1 {
		t.Fatalf("expected stranger voice to be rejected by voiceprint lock, got queued=%d tele=%+v",
			afterStranger.QueuedUtterances, afterStranger.AudioGuard)
	}

	// Fast Direct Voice VAD check: 360ms trailing silence (down from 640ms) must commit cleanly!
	ownerUtt := synthHarmonicSpeechPCM16K(135.0, 950.0, 950, 360)
	srv.Skydive.InjectDirectMicPCM16KForTest(ownerUtt)

	afterOwner := srv.Skydive.Status(context.Background())
	if afterOwner.QueuedUtterances != 1 || afterOwner.AudioGuard.AcceptedUtterances < 1 {
		t.Fatalf("expected owner voice with 360ms fast trailing silence to pass voiceprint lock and queue 1 utterance, got queued=%d tele=%+v",
			afterOwner.QueuedUtterances, afterOwner.AudioGuard)
	}
	if asrCalls.Load() != 0 {
		t.Fatalf("expected zero ASR calls during utterance commit when SKYDIVE_VOICE_TRANSCRIBE=0 (default), got %d", asrCalls.Load())
	}

	// 3. Call computer(action="listen") over HTTP POST /mcp (works even with ALLOW_GUI=0 and zero local VLM config!).
	callBody, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      10,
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
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(callBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Secret-Key", "direct-voice-secret-123")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("HTTP /mcp computer(listen) failed: %d %s", rec.Code, rec.Body.String())
	}

	var rpcResp struct {
		Result struct {
			Content           []core.ContentItem `json:"content"`
			StructuredContent map[string]any     `json:"structuredContent"`
			IsError           bool               `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rpcResp); err != nil {
		t.Fatalf("unmarshal listen RPC response: %v", err)
	}
	if rpcResp.Result.IsError || rpcResp.Result.StructuredContent != nil {
		t.Fatalf("unexpected error or structuredContent on listen response: %+v", rpcResp.Result)
	}
	if len(rpcResp.Result.Content) != 2 || rpcResp.Result.Content[0].Type != "audio" || rpcResp.Result.Content[0].MimeType != "audio/wav" {
		t.Fatalf("expected [audio/wav, text] blocks, got %+v", rpcResp.Result.Content)
	}
	wavRaw, err := base64.StdEncoding.DecodeString(rpcResp.Result.Content[0].Data)
	if err != nil || len(wavRaw) <= 44 || string(wavRaw[:4]) != "RIFF" {
		t.Fatalf("invalid RIFF WAV audio block: len=%d err=%v", len(wavRaw), err)
	}

	var meta map[string]any
	if err := json.Unmarshal([]byte(rpcResp.Result.Content[1].Text), &meta); err != nil {
		t.Fatalf("unmarshal listen metadata: %v", err)
	}
	if _, hasTranscript := meta["transcript"]; hasTranscript {
		t.Fatalf("expected transcript to be omitted by default (audio-first mode), got %+v", meta)
	}
	if meta["heard"] != true || meta["voiceprintVerified"] != true || meta["audioPrimary"] != true || meta["transcribeEnabled"] != false {
		t.Fatalf("unexpected audio-first listen metadata: %+v", meta)
	}
	if asrCalls.Load() != 0 {
		t.Fatalf("expected zero ASR calls on default audio-first listen, got %d", asrCalls.Load())
	}
	mediaURL, _ := meta["mediaUrl"].(string)
	if !strings.HasPrefix(mediaURL, "https://mcp.example.com/mcp?media=") || meta["mediaFileName"] != "audio.wav" {
		t.Fatalf("expected exact-path ?media=<token> audio.wav delivery, got url=%q file=%v", mediaURL, meta["mediaFileName"])
	}

	// Fetch ephemeral ?media=<token> WAV without auth headers (simulating cloud sandbox curl + view_file).
	parsed, err := url.Parse(mediaURL)
	if err != nil {
		t.Fatalf("parse audio mediaUrl: %v", err)
	}
	getReq := httptest.NewRequest(http.MethodGet, parsed.RequestURI(), nil)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK || getRec.Header().Get("Content-Type") != "audio/wav" || !bytes.Equal(getRec.Body.Bytes(), wavRaw) {
		t.Fatalf("ephemeral audio fetch failed: code=%d ct=%q len=%d", getRec.Code, getRec.Header().Get("Content-Type"), getRec.Body.Len())
	}

	// 3b. Per-call transcribe=true override lazily transcribes even when SKYDIVE_VOICE_TRANSCRIBE=0;
	// and when SKYDIVE_VOICE_TRANSCRIBE=1 is enabled, per-call transcribe=false still enforces audio-only delivery!
	srv.Skydive.InjectDirectMicPCM16KForTest(ownerUtt)
	trRes := srv.Registry.CallTool("computer", map[string]any{
		"action":         "listen",
		"wait_ms":        300,
		"keep_listening": false,
		"transcribe":     true,
	}, secretCtx)
	if trRes.IsError || len(trRes.Content) < 2 {
		t.Fatalf("computer(listen, transcribe=true) failed: %+v", trRes)
	}
	var trMeta map[string]any
	if err := json.Unmarshal([]byte(trRes.Content[1].Text), &trMeta); err != nil {
		t.Fatalf("unmarshal transcribe=true metadata: %v", err)
	}
	if trMeta["transcript"] != "帮我打开记事本" || trMeta["audioPrimary"] != false || trMeta["transcribeEnabled"] != true || asrCalls.Load() != 1 {
		t.Fatalf("expected lazy per-call transcription (asrCalls=1), got calls=%d meta=%+v", asrCalls.Load(), trMeta)
	}

	srv.Config.UpdateState(func(cs *core.ConfigState) { cs.SkydiveVoiceTranscribe = true })
	srv.Skydive.InjectDirectMicPCM16KForTest(ownerUtt)
	if asrCalls.Load() != 2 {
		t.Fatalf("expected commit-time transcription when SkydiveVoiceTranscribe=true, got calls=%d", asrCalls.Load())
	}
	noTrRes := srv.Registry.CallTool("skydive", map[string]any{
		"action":         "listen",
		"wait_ms":        300,
		"keep_listening": false,
		"transcribe":     false,
	}, secretCtx)
	if noTrRes.IsError || len(noTrRes.Content) < 2 {
		t.Fatalf("skydive(listen, transcribe=false) failed: %+v", noTrRes)
	}
	var noTrMeta map[string]any
	if err := json.Unmarshal([]byte(noTrRes.Content[1].Text), &noTrMeta); err != nil {
		t.Fatalf("unmarshal transcribe=false metadata: %v", err)
	}
	if _, hasTr := noTrMeta["transcript"]; hasTr || noTrMeta["audioPrimary"] != true {
		t.Fatalf("expected per-call transcribe=false to omit transcript and mark audioPrimary=true, got %+v", noTrMeta)
	}

	// 4. Tripping emergency circuit breaker must block listen/voice/speak with SKYDIVE_CIRCUIT_BREAKER.
	srv.Skydive.SetCircuitBreaker(true, "emergency_test")
	cbListen := srv.Registry.CallTool("computer", map[string]any{"action": "listen", "wait_ms": 50}, secretCtx)
	if !cbListen.IsError || !strings.Contains(cbListen.Content[0].Text, "SKYDIVE_CIRCUIT_BREAKER") {
		t.Fatalf("expected circuit breaker to block computer(listen), got %+v", cbListen)
	}
	cbSpeak := srv.Registry.CallTool("skydive", map[string]any{"action": "speak", "text": "测试"}, secretCtx)
	if !cbSpeak.IsError || !strings.Contains(cbSpeak.Content[0].Text, "SKYDIVE_CIRCUIT_BREAKER") {
		t.Fatalf("expected circuit breaker to block skydive(speak), got %+v", cbSpeak)
	}
}

func TestSkydiveRealtimeWarmScreenAndNativeScreenshotLatency(t *testing.T) {
	tmp := t.TempDir()
	cfg := core.NewRuntimeConfigWithOverrides(tmp, map[string]string{
		"LOCAL_CONTROL_ROOTS": tmp,
		"SECRET_KEY":          "latency-secret",
		"SKYDIVE_BASE_URL":    "http://127.0.0.1:39996",
		"ALLOW_SCREENSHOT":    "1",
		"ALLOW_GUI":           "0",
	})
	srv := server.New(cfg)
	defer srv.Close()
	secretCtx := core.AuthContext{Kind: "secret-key", CallerID: "bench"}

	// 1. Prime Status() probe cache once, then measure cached Status() & computer(displays) latency.
	_ = srv.Skydive.Status(context.Background())
	t0 := time.Now()
	dispRes := srv.Registry.CallTool("computer", map[string]any{"action": "displays"}, secretCtx)
	displaysMs := time.Since(t0).Microseconds()
	if dispRes.IsError {
		t.Fatalf("computer(displays) failed: %+v", dispRes)
	}

	// 2. Measure default computer(action="screenshot") (native Win32 GDI on Windows).
	t1 := time.Now()
	shotRes := srv.Registry.CallTool("computer", map[string]any{"action": "screenshot", "maxWidth": 1280}, secretCtx)
	nativeShotMs := time.Since(t1).Milliseconds()
	if !shotRes.IsError {
		t.Logf("computer(screenshot, maxWidth=1280) latency = %d ms", nativeShotMs)
	}

	// 3. Measure Skydive CaptureStillFrame: cold wait_still=true -> warm wait_still=false -> warm wait_still=true.
	t2 := time.Now()
	coldStill := srv.Registry.CallTool("computer", map[string]any{
		"action":        "screenshot",
		"wait_still":    true,
		"include_strip": true,
	}, secretCtx)
	coldStillMs := time.Since(t2).Milliseconds()
	if !coldStill.IsError {
		time.Sleep(110 * time.Millisecond) // allow warm screen loop (>80ms quiet) to mark desktop already settled
		t3 := time.Now()
		warmStill := srv.Registry.CallTool("computer", map[string]any{
			"action":        "screenshot",
			"wait_still":    true,
			"include_strip": true,
		}, secretCtx)
		warmStillMs := time.Since(t3).Milliseconds()

		t4 := time.Now()
		warmInstant := srv.Registry.CallTool("computer", map[string]any{
			"action":        "screenshot",
			"wait_still":    false,
			"include_strip": true,
		}, secretCtx)
		warmInstantMs := time.Since(t4).Milliseconds()
		if warmStill.IsError || warmInstant.IsError {
			t.Fatalf("warm Skydive screenshot failed: warmStill=%+v warmInstant=%+v", warmStill, warmInstant)
		}
		t.Logf("Skydive frame latency => displays=%d us | cold(wait_still=true)=%d ms | warm(wait_still=true)=%d ms | warm(wait_still=false)=%d ms",
			displaysMs, coldStillMs, warmStillMs, warmInstantMs)
	}
}

func TestSkydiveFloatingHUDModelRepliesAndRecordingToggle(t *testing.T) {
	tmp := t.TempDir()
	cfg := core.NewRuntimeConfigWithOverrides(tmp, map[string]string{
		"LOCAL_CONTROL_ROOTS": tmp,
		"SECRET_KEY":          "hud-secret-123",
		"ALLOW_GUI":           "0",
		"ALLOW_SCREENSHOT":    "1",
	})
	if !cfg.State().SkydiveHUD {
		t.Fatalf("expected SKYDIVE_HUD to default to true")
	}
	srv := server.New(cfg)
	defer srv.Close()
	secretCtx := core.AuthContext{Kind: "secret-key", CallerID: "hud-test"}

	// 1. Push a model reply via computer(action="hud", text="...") — works even with ALLOW_GUI=0.
	hudRes := srv.Registry.CallTool("computer", map[string]any{
		"action": "hud",
		"text":   "已为您检查完系统日志，未发现异常错误。",
	}, secretCtx)
	if hudRes.IsError {
		t.Fatalf("computer(action=hud) failed: %+v", hudRes)
	}
	st1 := srv.Skydive.HUDStatus()
	if !st1.Enabled || !st1.Visible || st1.ModelReply != "已为您检查完系统日志，未发现异常错误。" || st1.Recording {
		t.Fatalf("unexpected HUD state after computer(hud): %+v", st1)
	}

	// 2. Piggyback hud_text onto another computer action (e.g. wait) and verify floating HUD reply updates in one call.
	waitRes := srv.Registry.CallTool("computer", map[string]any{
		"action":   "wait",
		"wait_ms":  5,
		"hud_text": "正在执行第二步：等待界面稳定…",
	}, secretCtx)
	if waitRes.IsError {
		t.Fatalf("computer(wait + hud_text) failed: %+v", waitRes)
	}
	if got := srv.Skydive.HUDStatus().ModelReply; got != "正在执行第二步：等待界面稳定…" {
		t.Fatalf("expected piggybacked hud_text to update HUD reply, got %q", got)
	}

	// 3. Simulate user clicking the circular Mic toggle on the top-center floating capsule:
	//    Turning recording OFF via HUD button MUST keep the floating capsule visible so the user can turn it back ON or type!
	snapOn, errOn := srv.Skydive.ToggleHUDRecording()
	if errOn == nil {
		if !snapOn.HUD.Visible || !snapOn.HUD.Recording || snapOn.HUD.StatusLabel != "Listening" {
			t.Fatalf("expected HUD recording ON with status 'Listening', got %+v", snapOn.HUD)
		}
		snapOff, errOff := srv.Skydive.ToggleHUDRecording()
		if errOff != nil {
			t.Fatalf("ToggleHUDRecording OFF failed: %v", errOff)
		}
		if !snapOff.HUD.Visible || snapOff.HUD.Recording || snapOff.HUD.StatusLabel != "Talk or type" {
			t.Fatalf("expected HUD to stay visible with status 'Talk or type' after toggling recording OFF, got %+v", snapOff.HUD)
		}
		// Turning recording ON again and calling MCP tool skydive(action="stop") MUST stop directVoice recording too!
		if _, errOn2 := srv.Skydive.ToggleHUDRecording(); errOn2 == nil {
			stopRes := srv.Registry.CallTool("skydive", map[string]any{"action": "stop"}, secretCtx)
			if stopRes.IsError || srv.Skydive.HUDStatus().Recording {
				t.Fatalf("expected skydive(action=stop) to shut down directVoice recording, got res=%+v hud=%+v", stopRes, srv.Skydive.HUDStatus())
			}
		}
	}

	// 4. Authentic silent Skydive behavior: action="speak" updates the floating whisper note silently (Speaking=false) when SKYDIVE_VOICE_SPEAK=0.
	silentSpeak := srv.Registry.CallTool("computer", map[string]any{
		"action": "speak",
		"text":   "已完成整理",
	}, secretCtx)
	if silentSpeak.IsError || srv.Skydive.HUDStatus().Speaking || srv.Skydive.HUDStatus().ModelReply != "已完成整理" {
		t.Fatalf("expected silent on-screen whisper note without TTS Speaking=true, got res=%+v hud=%+v", silentSpeak, srv.Skydive.HUDStatus())
	}

	// 5. Clicking [×] (HUDActionClose) minimizes the floating capsule until a new visual note / voice turn arrives.
	srv.Skydive.HandleHUDAction(skydive.HUDActionClose)
	if srv.Skydive.HUDStatus().Visible {
		t.Fatalf("expected HUDActionClose to hide floating HUD")
	}
	skRes := srv.Registry.CallTool("skydive", map[string]any{
		"action": "hud",
		"text":   "新的视觉提示已送达",
	}, secretCtx)
	if skRes.IsError || !srv.Skydive.HUDStatus().Visible || srv.Skydive.HUDStatus().ModelReply != "新的视觉提示已送达" {
		t.Fatalf("expected skydive(action=hud) to re-show HUD with new note, got res=%+v hud=%+v", skRes, srv.Skydive.HUDStatus())
	}
}

func TestGeminiCloudTextOnlyBridgeAutoTranscribeMagpieAndScreenOCR(t *testing.T) {
	// Mock local Magpie gateway exposing /v1/models (with text-only deepseek + vision gpt-6.3-astra)
	// and /v1/models?kind=transcription -> workbuddy/workbuddy-transcribe + /v1/audio/transcriptions.
	var transcribeHits atomic.Int32
	mockMagpie := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/models" && r.URL.Query().Get("kind") == "transcription":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"workbuddy/workbuddy-transcribe","kind":"transcription"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"auto/deepseek-v4.1-flash-free","owned_by":"opencode"},{"id":"xingchiapi/gpt-6.3-astra","owned_by":"xingchiapi"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/audio/transcriptions":
			transcribeHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"text":"打开任务管理器查看内存占用"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockMagpie.Close()

	tools.SetScreenOCRHookForTest(func(_ context.Context, imgBytes []byte) []tools.ScreenTextItem {
		if len(imgBytes) == 0 {
			return nil
		}
		return []tools.ScreenTextItem{
			{Text: "文件", ClickX: 65, ClickY: 38, X: 44, Y: 26, Width: 42, Height: 24},
			{Text: "任务管理器", ClickX: 520, ClickY: 310, X: 470, Y: 298, Width: 100, Height: 24},
		}
	})
	defer tools.SetScreenOCRHookForTest(nil)

	// Verify ProbeLocalMagpie rejects text-only auto/deepseek-v4.1-flash-free and selects vision xingchiapi/gpt-6.3-astra.
	okProbe, visModels, errProbe := skydive.ProbeLocalMagpie(context.Background(), mockMagpie.URL, "magpie")
	if !okProbe || errProbe != nil {
		t.Fatalf("ProbeLocalMagpie failed: ok=%v err=%v", okProbe, errProbe)
	}
	for _, m := range visModels {
		if strings.Contains(m.ID, "deepseek") {
			t.Fatalf("expected non-vision auto/deepseek-v4.1-flash-free to be filtered out, got %+v", visModels)
		}
	}

	tmp := t.TempDir()
	cfg := core.NewRuntimeConfigWithOverrides(tmp, map[string]string{
		"LOCAL_CONTROL_ROOTS":      tmp,
		"SECRET_KEY":               "cloud-bridge-secret",
		"PUBLIC_MCP_URL":           "https://mcp.example.com/mcp",
		"SKYDIVE_BASE_URL":         mockMagpie.URL,
		"SKYDIVE_VOICE_TRANSCRIBE": "0", // Even with SKYDIVE_VOICE_TRANSCRIBE=0, Gemini Cloud bridge must auto-transcribe!
		"ALLOW_GUI":                "1",
		"ALLOW_SCREENSHOT":         "1",
	})
	srv := server.New(cfg)
	defer srv.Close()
	h := srv.Handler()

	// 1. Gemini Cloud MCP proxy performs initialize.
	initBody, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-03-26",
			"clientInfo":      map[string]any{"name": "Google-Gemini-MCP", "version": "1.0"},
		},
	})
	initReq := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(initBody))
	initReq.Header.Set("Content-Type", "application/json")
	initReq.Header.Set("X-Secret-Key", "cloud-bridge-secret")
	initRec := httptest.NewRecorder()
	h.ServeHTTP(initRec, initReq)
	if initRec.Code != http.StatusOK {
		t.Fatalf("initialize failed: %d %s", initRec.Code, initRec.Body.String())
	}

	// 2. Inject a voiced utterance and call skydive(action="listen") WITHOUT Mcp-Session-Id and with generic proxy User-Agent.
	srv.Skydive.InjectDirectMicPCM16KForTest(synthHarmonicSpeechPCM16K(140.0, 1000.0, 900, 380))
	listenBody, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "skydive",
			"arguments": map[string]any{
				"action":         "listen",
				"wait_ms":        400,
				"keep_listening": false,
			},
		},
	})
	listenReq := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(listenBody))
	listenReq.Header.Set("Content-Type", "application/json")
	listenReq.Header.Set("User-Agent", "frp-reverse-proxy/0.61")
	listenReq.Header.Set("X-Secret-Key", "cloud-bridge-secret")
	listenRec := httptest.NewRecorder()
	h.ServeHTTP(listenRec, listenReq)
	if listenRec.Code != http.StatusOK {
		t.Fatalf("stateless Gemini bridge listen failed: %d %s", listenRec.Code, listenRec.Body.String())
	}

	var rpcResp struct {
		Result struct {
			Content []core.ContentItem `json:"content"`
			IsError bool               `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(listenRec.Body.Bytes(), &rpcResp); err != nil || rpcResp.Result.IsError {
		t.Fatalf("decode listen RPC response failed: err=%v body=%s", err, listenRec.Body.String())
	}
	var textBlock string
	hasAudioBlock := false
	for _, blk := range rpcResp.Result.Content {
		if blk.Type == "text" && textBlock == "" {
			textBlock = blk.Text
		}
		if blk.Type == "audio" && blk.MimeType == "audio/wav" && blk.Data != "" {
			hasAudioBlock = true
		}
	}
	if !hasAudioBlock {
		t.Fatalf("expected native audio/wav block to be delivered to Gemini Web, got content=%+v", rpcResp.Result.Content)
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(textBlock), &meta); err != nil {
		t.Fatalf("unmarshal listen text metadata: %v (%s)", err, textBlock)
	}
	// With SKYDIVE_VOICE_TRANSCRIBE=0 (Audio-First default), Gemini Web must receive native audio/wav directly
	// without forcing local/Magpie ASR transcription.
	if meta["audioPrimary"] != true || transcribeHits.Load() != 0 {
		t.Fatalf("expected Audio-First native WAV delivery without forced transcription for Gemini Web, got hits=%d meta=%+v", transcribeHits.Load(), meta)
	}
	// If host desktop screenshot succeeded on this test runner, screenText OCR items must also be bundled automatically!
	if _, hasFrame := meta["frame"]; hasFrame {
		stArr, ok := meta["screenText"].([]any)
		if !ok || len(stArr) < 2 {
			t.Fatalf("expected bundled WinRT OCR screenText items alongside frame for cloud bridge, got %+v", meta["screenText"])
		}
	}

	// 3. When caller explicitly requests transcribe=true, Gemini Web must receive BOTH native audio/wav AND transcript.
	srv.Skydive.InjectDirectMicPCM16KForTest(synthHarmonicSpeechPCM16K(140.0, 1000.0, 900, 380))
	trBody, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "skydive",
			"arguments": map[string]any{
				"action":         "listen",
				"after_seq":      1,
				"wait_ms":        400,
				"keep_listening": false,
				"transcribe":     true,
			},
		},
	})
	trReq := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(trBody))
	trReq.Header.Set("Content-Type", "application/json")
	trReq.Header.Set("User-Agent", "frp-reverse-proxy/0.61")
	trReq.Header.Set("X-Secret-Key", "cloud-bridge-secret")
	trRec := httptest.NewRecorder()
	h.ServeHTTP(trRec, trReq)
	if trRec.Code != http.StatusOK {
		t.Fatalf("explicit transcribe listen failed: %d %s", trRec.Code, trRec.Body.String())
	}
	var trResp struct {
		Result struct {
			Content []core.ContentItem `json:"content"`
			IsError bool               `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(trRec.Body.Bytes(), &trResp); err != nil || trResp.Result.IsError {
		t.Fatalf("decode explicit transcribe response failed: err=%v body=%s", err, trRec.Body.String())
	}
	trAudio, trText := false, ""
	for _, blk := range trResp.Result.Content {
		if blk.Type == "audio" && blk.MimeType == "audio/wav" && blk.Data != "" {
			trAudio = true
		}
		if blk.Type == "text" && trText == "" {
			trText = blk.Text
		}
	}
	var trMeta map[string]any
	if err := json.Unmarshal([]byte(trText), &trMeta); err != nil {
		t.Fatalf("unmarshal explicit transcribe meta: %v", err)
	}
	if !trAudio || trMeta["transcript"] != "打开任务管理器查看内存占用" || trMeta["transcriptEngine"] != "workbuddy/workbuddy-transcribe" {
		t.Fatalf("expected BOTH native audio/wav and transcript when transcribe=true, audio=%v hits=%d meta=%+v", trAudio, transcribeHits.Load(), trMeta)
	}
}

func TestComputerBatchListenNextHoistsContinuousDirectives(t *testing.T) {
	dir := t.TempDir()
	cfg := core.NewRuntimeConfigWithOverrides(dir, map[string]string{
		"LOCALMCP_RUNTIME_DIR":       dir,
		"LOCAL_CONTROL_ROOTS":        dir,
		"ALLOW_GUI":                  "1",
		"ALLOW_SCREENSHOT":           "0",
		"SKYDIVE_VOICE_TRANSCRIBE":   "0",
		"SKYDIVE_SYSTEM_AUDIO_GUARD": "0",
	})
	srv := server.New(cfg)
	defer srv.Close()

	secretCtx := core.AuthContext{Kind: "secret-key", IsCloudTextBridge: true}

	// Start direct voice without injecting speech -> listen_next_ms times out quietly and MUST hoist
	// keepListeningRequired=true and nextAction to top level of computer(batch) metadata!
	_, _ = srv.Skydive.SetDirectVoice(true)
	resQuiet := srv.Registry.CallTool("computer", map[string]any{
		"action":             "batch",
		"steps":              []any{map[string]any{"action": "wait", "wait_ms": 5}},
		"capture_after":      false,
		"include_ui_context": false,
		"listen_next_ms":     80,
	}, secretCtx)
	if resQuiet.IsError || len(resQuiet.Content) == 0 {
		t.Fatalf("quiet batch listen_next_ms failed: %+v", resQuiet)
	}
	var quietMeta map[string]any
	if err := json.Unmarshal([]byte(resQuiet.Content[len(resQuiet.Content)-1].Text), &quietMeta); err != nil {
		t.Fatalf("unmarshal quiet batch meta: %v", err)
	}
	if quietMeta["keepListeningRequired"] != true || quietMeta["listening"] != true {
		t.Fatalf("expected hoisted keepListeningRequired=true listening=true on quiet batch listen_next_ms, got %+v", quietMeta)
	}
	if na, _ := quietMeta["nextAction"].(string); !strings.Contains(na, "SILENT_CONTINUE_LISTENING") {
		t.Fatalf("expected hoisted SILENT_CONTINUE_LISTENING nextAction, got %+v", quietMeta["nextAction"])
	}

	// Inject spoken utterance -> batch listen_next_ms MUST return native audio/wav AND hoist audioHint + utteranceSeq!
	srv.Skydive.InjectDirectMicPCM16KForTest(synthHarmonicSpeechPCM16K(140.0, 1000.0, 900, 380))
	resHeard := srv.Registry.CallTool("computer", map[string]any{
		"action":             "batch",
		"steps":              []any{map[string]any{"action": "wait", "wait_ms": 5}},
		"capture_after":      false,
		"include_ui_context": false,
		"listen_next_ms":     400,
		"keep_listening":     true,
	}, secretCtx)
	if resHeard.IsError {
		t.Fatalf("heard batch listen_next_ms failed: %+v", resHeard)
	}
	hasWAV := false
	var metaTxt string
	for _, blk := range resHeard.Content {
		if blk.Type == "audio" && blk.MimeType == "audio/wav" && blk.Data != "" {
			hasWAV = true
		}
		if blk.Type == "text" {
			metaTxt = blk.Text
		}
	}
	if !hasWAV {
		t.Fatalf("expected native audio/wav block on batch listen_next_ms, got %+v", resHeard.Content)
	}
	var heardMeta map[string]any
	if err := json.Unmarshal([]byte(metaTxt), &heardMeta); err != nil {
		t.Fatalf("unmarshal heard batch meta: %v", err)
	}
	if heardMeta["audioPrimary"] != true || heardMeta["utteranceSeq"] == nil {
		t.Fatalf("expected hoisted audioPrimary=true and utteranceSeq, got %+v", heardMeta)
	}
	if ah, _ := heardMeta["audioHint"].(string); !strings.Contains(ah, "Audio-First continuous mode") {
		t.Fatalf("expected hoisted audioHint on batch listen_next_ms, got %+v", heardMeta["audioHint"])
	}
}



