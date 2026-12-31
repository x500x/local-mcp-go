package ui

import (
	"cmp"
	"context"
	"encoding/base64"
	"net/http"
	"strings"
	"time"

	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/skydive"
)

// SetSkydive attaches the Skydive desktop subsystem manager to the UI router.
func (u *Router) SetSkydive(m *skydive.Manager) {
	u.skydive = m
}

func (u *Router) handleSkydiveAPI(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path
	if !strings.HasPrefix(p, "/api/ui/skydive/") {
		return false
	}
	if u.skydive == nil {
		core.SendJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "skydive subsystem not initialized"}, nil)
		return true
	}
	st := u.config.State()

	switch {
	case r.Method == http.MethodGet && p == "/api/ui/skydive/state":
		ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
		defer cancel()
		core.SendJSON(w, http.StatusOK, map[string]any{
			"ok":              true,
			"skydive":         u.skydive.Status(ctx),
			"topology":        u.skydive.SubsystemTopology(ctx),
			"allowGui":        st.AllowGui,
			"allowScreenshot": st.AllowScreenshot,
		}, nil)
		return true

	case r.Method == http.MethodGet && p == "/api/ui/skydive/models":
		baseURL := cmp.Or(strings.TrimSpace(r.URL.Query().Get("baseUrl")), st.SkydiveBaseURL, skydive.DefaultMagpieGateway)
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		gwOK, plugOK, visionModels, transModels, err := u.skydive.DiscoverModels(ctx, baseURL, st.SkydiveAPIKey)
		errStr := ""
		if err != nil {
			errStr = err.Error()
		}
		if visionModels == nil {
			visionModels = []skydive.ModelOption{}
		}
		if transModels == nil {
			transModels = []skydive.ModelOption{}
		}
		snap := u.skydive.Status(ctx)
		core.SendJSON(w, http.StatusOK, map[string]any{
			"ok":               true,
			"baseUrl":          baseURL,
			"reachable":        gwOK || plugOK,
			"gatewayReachable": gwOK,
			"pluginReady":      plugOK,
			"pluginProviders":  snap.PluginProviders,
			"standaloneMode":   snap.StandaloneMode,
			"models":           visionModels,
			"transcribeModels": transModels,
			"error":            errStr,
		}, nil)
		return true

	case r.Method == http.MethodPost && p == "/api/ui/skydive/config":
		var body struct {
			BaseURL          *string  `json:"baseUrl"`
			APIKey           *string  `json:"apiKey"`
			ClearAPIKey      bool     `json:"clearApiKey"`
			Account          *string  `json:"account"`
			Model            *string  `json:"model"`
			TranscribeModel  *string  `json:"transcribeModel"`
			Mode             *string  `json:"mode"`
			Speed            *string  `json:"speed"`
			Display          *int     `json:"display"`
			Voice            *bool    `json:"voice"`
			VoiceSpeak       *bool    `json:"voiceSpeak"`
			VoiceTranscribe  *bool    `json:"voiceTranscribe"`
			VoiceLock        *bool    `json:"voiceLock"`
			VoiceThreshold   *float64 `json:"voiceThreshold"`
			SystemAudioGuard *bool    `json:"systemAudioGuard"`
			Remember         *bool    `json:"remember"`
			HideWindows      *bool    `json:"hideWindows"`
			HUD              *bool    `json:"hud"`
			Instructions     *string  `json:"instructions"`
		}
		if err := readJSONBody(r, &body); err != nil {
			core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
			return true
		}
		u.config.UpdateState(func(cs *core.ConfigState) {
			if body.BaseURL != nil {
				cs.SkydiveBaseURL = cmp.Or(strings.TrimSpace(*body.BaseURL), skydive.DefaultMagpieGateway)
			}
			if body.ClearAPIKey {
				cs.SkydiveAPIKey = ""
			} else if body.APIKey != nil && strings.TrimSpace(*body.APIKey) != "" {
				cs.SkydiveAPIKey = strings.TrimSpace(*body.APIKey)
			}
			if body.Account != nil {
				cs.SkydiveAccount = strings.TrimSpace(*body.Account)
			}
			if body.Model != nil {
				cs.SkydiveModel = strings.TrimSpace(*body.Model)
			}
			if body.TranscribeModel != nil {
				cs.SkydiveTranscribeModel = strings.TrimSpace(*body.TranscribeModel)
			}
			if body.Mode != nil {
				m := strings.ToLower(strings.TrimSpace(*body.Mode))
				if m == "realtime" || m == "gemini-live" || m == "openai-realtime" {
					m = "live"
				}
				if m == "auto" || m == "direct" || m == "live" || m == "webrtc" {
					cs.SkydiveMode = m
				}
			}
			if body.Speed != nil {
				sp := strings.ToLower(strings.TrimSpace(*body.Speed))
				if sp == "deliberate" || sp == "balanced" || sp == "fast" {
					cs.SkydiveSpeed = sp
				}
			}
			if body.Display != nil && *body.Display >= 0 {
				cs.SkydiveDisplay = *body.Display
			}
			if body.Voice != nil {
				cs.SkydiveVoice = *body.Voice
			}
			if body.VoiceSpeak != nil {
				cs.SkydiveVoiceSpeak = *body.VoiceSpeak
			}
			if body.VoiceTranscribe != nil {
				cs.SkydiveVoiceTranscribe = *body.VoiceTranscribe
			}
			if body.VoiceLock != nil {
				cs.SkydiveVoiceLock = *body.VoiceLock
			}
			if body.VoiceThreshold != nil {
				cs.SkydiveVoiceThreshold = skydive.NormalizeVoiceThreshold(*body.VoiceThreshold)
			}
			if body.SystemAudioGuard != nil {
				cs.SkydiveSystemAudioGuard = *body.SystemAudioGuard
			}
			if body.Remember != nil {
				cs.SkydiveRemember = *body.Remember
			}
			if body.HideWindows != nil {
				cs.SkydiveHideWindows = *body.HideWindows
			}
			if body.HUD != nil {
				cs.SkydiveHUD = *body.HUD
			}
			if body.Instructions != nil {
				cs.SkydiveInstructions = strings.TrimSpace(*body.Instructions)
			}
		})
		if body.HideWindows != nil {
			u.skydive.SetActiveHideWindows(*body.HideWindows)
		}
		if body.HUD != nil {
			_, _ = u.skydive.SetHUD(skydive.HUDUpdate{})
		}
		if body.Voice != nil && u.skydive.IsActive() {
			vctx, vcancel := context.WithTimeout(r.Context(), 2*time.Second)
			u.skydive.Order(vctx, skydive.Order{Do: "voice", On: *body.Voice})
			vcancel()
		}
		if err := u.config.PersistToEnv(); err != nil {
			core.SendJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()}, nil)
			return true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		core.SendJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"savedAt":  time.Now().Format(time.RFC3339),
			"skydive":  u.skydive.Status(ctx),
			"topology": u.skydive.SubsystemTopology(ctx),
		}, nil)
		return true

	case r.Method == http.MethodPost && p == "/api/ui/skydive/hud":
		var body struct {
			Visible         *bool   `json:"visible"`
			Compact         *bool   `json:"compact"`
			Reply           *string `json:"reply"`
			Status          *string `json:"status"`
			ToggleRecording bool    `json:"toggleRecording"`
		}
		if err := readJSONBody(r, &body); err != nil {
			core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
			return true
		}
		snap, err := u.skydive.SetHUD(skydive.HUDUpdate{
			Visible:         body.Visible,
			Compact:         body.Compact,
			Reply:           body.Reply,
			Status:          body.Status,
			ToggleRecording: body.ToggleRecording,
		})
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if err != nil {
			core.SendJSON(w, http.StatusBadRequest, map[string]any{
				"ok":       false,
				"error":    err.Error(),
				"hud":      snap.HUD,
				"skydive":  snap,
				"topology": u.skydive.SubsystemTopology(ctx),
			}, nil)
			return true
		}
		core.SendJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"hud":      snap.HUD,
			"skydive":  snap,
			"topology": u.skydive.SubsystemTopology(ctx),
		}, nil)
		return true

	case r.Method == http.MethodPost && p == "/api/ui/skydive/circuit":
		var body struct {
			Tripped bool   `json:"tripped"`
			Reason  string `json:"reason"`
		}
		if err := readJSONBody(r, &body); err != nil {
			core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
			return true
		}
		snap := u.skydive.SetCircuitBreaker(body.Tripped, body.Reason)
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		core.SendJSON(w, http.StatusOK, map[string]any{
			"ok":             true,
			"circuitBreaker": snap.CircuitBreaker,
			"skydive":        snap,
			"topology":       u.skydive.SubsystemTopology(ctx),
		}, nil)
		return true

	case r.Method == http.MethodPost && p == "/api/ui/skydive/start":
		core.SendJSON(w, http.StatusBadRequest, map[string]any{
			"ok":    false,
			"error": "web chat task launcher has been removed: Skydive is an MCP desktop subsystem driven via MCP tool 'computer'",
		}, nil)
		return true

	case r.Method == http.MethodPost && p == "/api/ui/skydive/order":
		var body skydive.Order
		if err := readJSONBody(r, &body); err != nil {
			core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
			return true
		}
		do := strings.ToLower(strings.TrimSpace(body.Do))
		switch do {
		case "resume", "approve":
			if !st.AllowGui || !st.AllowScreenshot {
				core.SendJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "ALLOW_GUI=1 and ALLOW_SCREENSHOT=1 are required"}, nil)
				return true
			}
		case "voice", "mute", "pause", "stop", "end", "reject", "clear", "speed", "display", "letgo":
		default:
			core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "unsupported subsystem ops order (chat text injection is disabled in /admin)"}, nil)
			return true
		}
		body.Do = do
		ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
		defer cancel()
		var snap skydive.Snapshot
		if !u.skydive.IsSubloopActive() && (do == "voice" || do == "mute" || do == "stop" || do == "end") {
			var oerr error
			switch do {
			case "voice":
				snap, oerr = u.skydive.SetDirectVoice(body.On)
			case "mute":
				snap, oerr = u.skydive.SetDirectMute(body.On)
			case "stop", "end":
				u.skydive.HushDirectVoice()
				snap, oerr = u.skydive.SetDirectVoice(false)
			}
			if oerr != nil {
				core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": oerr.Error(), "skydive": snap}, nil)
				return true
			}
		} else {
			snap = u.skydive.Order(ctx, body)
		}
		core.SendJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"skydive":  snap,
			"topology": u.skydive.SubsystemTopology(ctx),
		}, nil)
		return true

	case r.Method == http.MethodPost && p == "/api/ui/skydive/mic/unmute":
		mh, err := u.skydive.UnmuteMicrophone()
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if err != nil {
			core.SendJSON(w, http.StatusBadRequest, map[string]any{
				"ok":        false,
				"error":     err.Error(),
				"micHealth": mh,
				"skydive":   u.skydive.Status(ctx),
				"topology":  u.skydive.SubsystemTopology(ctx),
			}, nil)
			return true
		}
		core.SendJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"micHealth": mh,
			"skydive":   u.skydive.Status(ctx),
			"topology":  u.skydive.SubsystemTopology(ctx),
		}, nil)
		return true

	case r.Method == http.MethodPost && p == "/api/ui/skydive/voiceprint/enroll":
		var body struct {
			Mode         string  `json:"mode"` // "host_mic" (default) or "wav"
			Seconds      float64 `json:"seconds"`
			WAVBase64    string  `json:"wavBase64"`
			AppendSample bool    `json:"appendSample"`
			EnableLock   *bool   `json:"enableLock"`
		}
		if err := readJSONBody(r, &body); err != nil {
			core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
			return true
		}
		var vp skydive.VoiceprintStatus
		var err error
		if strings.TrimSpace(body.WAVBase64) != "" || strings.EqualFold(strings.TrimSpace(body.Mode), "wav") {
			rawB64 := strings.TrimSpace(body.WAVBase64)
			if idx := strings.Index(rawB64, ","); idx >= 0 && strings.HasPrefix(rawB64, "data:") {
				rawB64 = rawB64[idx+1:]
			}
			wavBytes, derr := base64.StdEncoding.DecodeString(rawB64)
			if derr != nil || len(wavBytes) == 0 {
				core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "无效的 WAV Base64 音频数据"}, nil)
				return true
			}
			vp, err = u.skydive.EnrollVoiceFromWAV(wavBytes, body.AppendSample)
		} else {
			sec := body.Seconds
			if sec < 2 {
				sec = 4
			}
			if sec > 12 {
				sec = 12
			}
			ctx, cancel := context.WithTimeout(r.Context(), time.Duration((sec+4)*float64(time.Second)))
			defer cancel()
			vp, err = u.skydive.EnrollVoiceFromHostMic(ctx, time.Duration(sec*float64(time.Second)), body.AppendSample)
		}
		if err != nil {
			core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error(), "voiceprint": vp}, nil)
			return true
		}
		enableLock := true
		if body.EnableLock != nil {
			enableLock = *body.EnableLock
		}
		if enableLock {
			u.config.UpdateState(func(cs *core.ConfigState) {
				cs.SkydiveVoiceLock = true
			})
			_ = u.config.PersistToEnv()
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		core.SendJSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"voiceprint": vp,
			"skydive":    u.skydive.Status(ctx),
			"topology":   u.skydive.SubsystemTopology(ctx),
		}, nil)
		return true

	case r.Method == http.MethodPost && p == "/api/ui/skydive/voiceprint/verify":
		var body struct {
			Mode      string  `json:"mode"` // "host_mic" (default) or "wav"
			Seconds   float64 `json:"seconds"`
			WAVBase64 string  `json:"wavBase64"`
		}
		if err := readJSONBody(r, &body); err != nil {
			core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
			return true
		}
		var res skydive.VoiceprintVerifyResult
		var err error
		if strings.TrimSpace(body.WAVBase64) != "" || strings.EqualFold(strings.TrimSpace(body.Mode), "wav") {
			rawB64 := strings.TrimSpace(body.WAVBase64)
			if idx := strings.Index(rawB64, ","); idx >= 0 && strings.HasPrefix(rawB64, "data:") {
				rawB64 = rawB64[idx+1:]
			}
			wavBytes, derr := base64.StdEncoding.DecodeString(rawB64)
			if derr != nil || len(wavBytes) == 0 {
				core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "无效的 WAV Base64 音频数据"}, nil)
				return true
			}
			res, err = u.skydive.VerifyVoiceFromWAV(wavBytes)
		} else {
			sec := body.Seconds
			if sec < 1.5 {
				sec = 3
			}
			if sec > 8 {
				sec = 8
			}
			ctx, cancel := context.WithTimeout(r.Context(), time.Duration((sec+4)*float64(time.Second)))
			defer cancel()
			res, err = u.skydive.VerifyVoiceFromHostMic(ctx, time.Duration(sec*float64(time.Second)))
		}
		if err != nil && !res.OK {
			core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error(), "verify": res}, nil)
			return true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		core.SendJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"verify":   res,
			"skydive":  u.skydive.Status(ctx),
			"topology": u.skydive.SubsystemTopology(ctx),
		}, nil)
		return true

	case r.Method == http.MethodPost && p == "/api/ui/skydive/voiceprint/clear":
		if err := u.skydive.ClearVoiceprint(); err != nil {
			core.SendJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()}, nil)
			return true
		}
		u.config.UpdateState(func(cs *core.ConfigState) {
			cs.SkydiveVoiceLock = false
		})
		_ = u.config.PersistToEnv()
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		core.SendJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"cleared": true,
			"skydive": u.skydive.Status(ctx),
		}, nil)
		return true

	case r.Method == http.MethodPost && p == "/api/ui/skydive/forget":
		if err := u.skydive.Forget(); err != nil {
			core.SendJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()}, nil)
			return true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		core.SendJSON(w, http.StatusOK, map[string]any{"ok": true, "forgotten": true, "skydive": u.skydive.Status(ctx)}, nil)
		return true

	case r.Method == http.MethodGet && p == "/api/ui/skydive/asr":
		core.SendJSON(w, http.StatusOK, map[string]any{
			"ok":  true,
			"asr": skydive.GetLocalNeuralASRStatus(),
		}, nil)
		return true

	case r.Method == http.MethodPost && p == "/api/ui/skydive/asr":
		var body struct {
			Action    string `json:"action"` // "install" | "prewarm" | "benchmark"
			Preset    string `json:"preset"` // "dual" | "streaming" | "sensevoice" | "speaker"
			WAVBase64 string `json:"wavBase64"`
		}
		if err := readJSONBody(r, &body); err != nil {
			core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
			return true
		}
		act := cmp.Or(strings.ToLower(strings.TrimSpace(body.Action)), "benchmark")
		switch act {
		case "install":
			if err := skydive.StartInstallLocalNeuralASR(body.Preset); err != nil {
				core.SendJSON(w, http.StatusBadRequest, map[string]any{
					"ok":    false,
					"error": err.Error(),
					"asr":   skydive.GetLocalNeuralASRStatus(),
				}, nil)
				return true
			}
			core.SendJSON(w, http.StatusOK, map[string]any{
				"ok":  true,
				"asr": skydive.GetLocalNeuralASRStatus(),
			}, nil)
			return true
		case "prewarm":
			skydive.PrewarmLocalNeuralASR()
			time.Sleep(120 * time.Millisecond)
			core.SendJSON(w, http.StatusOK, map[string]any{
				"ok":  true,
				"asr": skydive.GetLocalNeuralASRStatus(),
			}, nil)
			return true
		case "benchmark":
			var wavBytes []byte
			if rawB64 := strings.TrimSpace(body.WAVBase64); rawB64 != "" {
				if idx := strings.Index(rawB64, ","); idx >= 0 && strings.HasPrefix(rawB64, "data:") {
					rawB64 = rawB64[idx+1:]
				}
				if dec, err := base64.StdEncoding.DecodeString(rawB64); err == nil {
					wavBytes = dec
				}
			}
			bench := skydive.BenchmarkLocalNeuralASR(wavBytes)
			status := http.StatusOK
			if !bench.OK {
				status = http.StatusBadRequest
			}
			core.SendJSON(w, status, map[string]any{
				"ok":        bench.OK,
				"error":     bench.Error,
				"benchmark": bench,
				"asr":       skydive.GetLocalNeuralASRStatus(),
			}, nil)
			return true
		default:
			core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "unsupported asr action"}, nil)
			return true
		}

	case r.Method == http.MethodGet && p == "/api/ui/skydive/report":
		core.SendJSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"report": u.skydive.DiagnosticReport(st.Version),
		}, nil)
		return true
	}
	return false
}
