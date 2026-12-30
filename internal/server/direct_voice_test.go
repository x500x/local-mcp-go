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

	// 3. Simulate user clicking [○ 开启录音] -> [● 关闭录音] on the desktop floating window:
	//    Turning recording OFF via HUD button MUST keep the floating window visible so the user can turn it back ON!
	snapOn, errOn := srv.Skydive.ToggleHUDRecording()
	if errOn == nil {
		if !snapOn.HUD.Visible || !snapOn.HUD.Recording || !strings.Contains(snapOn.HUD.StatusLabel, "录音中") {
			t.Fatalf("expected HUD recording ON and visible, got %+v", snapOn.HUD)
		}
		snapOff, errOff := srv.Skydive.ToggleHUDRecording()
		if errOff != nil {
			t.Fatalf("ToggleHUDRecording OFF failed: %v", errOff)
		}
		if !snapOff.HUD.Visible || snapOff.HUD.Recording || snapOff.HUD.StatusLabel != "录音已关闭" {
			t.Fatalf("expected HUD to stay visible with status '录音已关闭' after toggling recording OFF, got %+v", snapOff.HUD)
		}
	}

	// 4. Clicking [×] (HUDActionClose) dismisses the floating window until a new model reply / voice turn arrives.
	srv.Skydive.HandleHUDAction(skydive.HUDActionClose)
	if srv.Skydive.HUDStatus().Visible {
		t.Fatalf("expected HUDActionClose to hide floating HUD")
	}
	skRes := srv.Registry.CallTool("skydive", map[string]any{
		"action": "hud",
		"text":   "新的模型回复已送达",
	}, secretCtx)
	if skRes.IsError || !srv.Skydive.HUDStatus().Visible || srv.Skydive.HUDStatus().ModelReply != "新的模型回复已送达" {
		t.Fatalf("expected skydive(action=hud) to re-show HUD with new reply, got res=%+v hud=%+v", skRes, srv.Skydive.HUDStatus())
	}
}

