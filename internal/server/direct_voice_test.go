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
	"testing"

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
	skydive.SetOfflineTranscribeHookForTest(func(_ context.Context, wav []byte) (string, string, float64) {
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
		"SKYDIVE_BASE_URL":         "",
		"SKYDIVE_MODEL":            "",
		"SKYDIVE_API_KEY":          "",
		"SKYDIVE_VOICE_LOCK":       "1",
		"SKYDIVE_VOICE_THRESHOLD":  "0.78",
		"SKYDIVE_SYS_AUDIO_GUARD":  "1",
		"ALLOW_GUI":                "0",
		"ALLOW_SCREENSHOT":         "1",
	})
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

	ownerUtt := synthHarmonicSpeechPCM16K(135.0, 950.0, 950, 750)
	srv.Skydive.InjectDirectMicPCM16KForTest(ownerUtt)

	afterOwner := srv.Skydive.Status(context.Background())
	if afterOwner.QueuedUtterances != 1 || afterOwner.AudioGuard.AcceptedUtterances < 1 {
		t.Fatalf("expected owner voice to pass voiceprint lock and queue 1 utterance, got queued=%d tele=%+v",
			afterOwner.QueuedUtterances, afterOwner.AudioGuard)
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
	if meta["heard"] != true || meta["voiceprintVerified"] != true || meta["transcript"] != "帮我打开记事本" {
		t.Fatalf("unexpected listen metadata: %+v", meta)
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
