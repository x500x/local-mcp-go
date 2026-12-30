package tools

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/skydive"
)

const maxSkydiveWaitMs = 25000

// IsReadOnlySkydiveCall reports whether a skydive tool invocation is strictly read-only.
func IsReadOnlySkydiveCall(args map[string]any) bool {
	action := strings.ToLower(strings.TrimSpace(strArg(args, "action")))
	if action == "" {
		action = "status"
	}
	switch action {
	case "status", "models", "diagnostics", "wait":
		return true
	default:
		return false
	}
}

func parseSkydiveSpeed(raw string) (skydive.Speed, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", nil
	case string(skydive.Deliberate):
		return skydive.Deliberate, nil
	case string(skydive.Balanced):
		return skydive.Balanced, nil
	case string(skydive.Fast):
		return skydive.Fast, nil
	default:
		return "", fmt.Errorf("speed must be deliberate, balanced, or fast (got %q)", raw)
	}
}

func buildSkydiveTool(cfg *core.RuntimeConfig, auth *core.AuthService, getMgr func() *skydive.Manager) ToolDef {
	return ToolDef{
		Name:        "skydive",
		Description: "Skydive visual desktop computer-use engine (yetone/magpie compatible): inspect status/displays/models, run autonomous vision-driven desktop tasks (Direct /v1/chat/completions or WebRTC /realtime/sd), control active sessions, execute Skydive computer.* commands (click/move/drag/type/hotkey/scroll/ink), manage 30-day task memory, and export zero-PII diagnostic reports.",
		Destructive: true,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action": map[string]any{
					"type": "string",
					"enum": []string{
						"status", "models", "start", "say", "wait",
						"pause", "resume", "stop", "end",
						"approve", "reject", "speed", "display", "hide_windows",
						"voice", "mute", "voice_enroll", "voice_clear", "voice_guard",
						"clear_drawings", "exec", "forget", "diagnostics",
					},
				},
				"prompt":             map[string]any{"type": "string"},
				"text":               map[string]any{"type": "string"},
				"model":              map[string]any{"type": "string"},
				"transcribe_model":   map[string]any{"type": "string", "description": "Optional /v1/audio/transcriptions model override for Direct-mode voice conversation."},
				"base_url":           map[string]any{"type": "string"},
				"account":            map[string]any{"type": "string"},
				"mode":               map[string]any{"type": "string", "enum": []string{"auto", "direct", "webrtc"}},
				"speed":              map[string]any{"type": "string", "enum": []string{"deliberate", "balanced", "fast"}},
				"display":            map[string]any{"type": "integer", "minimum": 0},
				"voice":              map[string]any{"type": "boolean", "description": "Enable two-way live voice conversation (host microphone + TTS read-aloud with barge-in)."},
				"muted":              map[string]any{"type": "boolean", "description": "Mute or unmute microphone while voice mode is active."},
				"voice_lock":         map[string]any{"type": "boolean", "description": "Enable or disable local Speaker Lock (only respond to enrolled voiceprint)."},
				"voice_threshold":    map[string]any{"type": "number", "minimum": 0.50, "maximum": 0.95, "description": "Voiceprint cosine similarity threshold (0.50-0.95, default 0.78)."},
				"system_audio_guard": map[string]any{"type": "boolean", "description": "Enable or disable external system playback bleed suppression (default true)."},
				"enroll_seconds":     map[string]any{"type": "integer", "minimum": 2, "maximum": 10, "description": "Host microphone recording duration in seconds for action=voice_enroll (default 4)."},
				"append_sample":      map[string]any{"type": "boolean", "description": "Append a calibration sample to the existing voiceprint instead of replacing it."},
				"wav_base64":         map[string]any{"type": "string", "description": "Optional 16-bit PCM WAV base64 audio for action=voice_enroll."},
				"instructions":       map[string]any{"type": "string"},
				"folder":             map[string]any{"type": "string"},
				"hide_windows":       map[string]any{"type": "boolean", "description": "Dedicated Skydive window-hiding toggle (defaults to SKYDIVE_HIDE_WINDOWS=false / not hidden)."},
				"new_session":        map[string]any{"type": "boolean"},
				"wait_ms":            map[string]any{"type": "integer", "minimum": 0, "maximum": maxSkydiveWaitMs},
				"after_seq":          map[string]any{"type": "integer", "minimum": 0},
				"wait_turn_done":     map[string]any{"type": "boolean"},
				"capture_still":      map[string]any{"type": "boolean"},
				"commands": map[string]any{
					"type":     "array",
					"minItems": 1,
					"maxItems": 32,
					"items":    map[string]any{"type": "object"},
				},
				"control_pin": map[string]any{"type": "string"},
			},
		},
		Handler: func(args map[string]any, authCtx core.AuthContext) core.ToolResult {
			mgr := getMgr()
			if mgr == nil {
				return core.ErrorResult(fmt.Errorf("skydive manager is not initialized"))
			}
			action := strings.ToLower(strings.TrimSpace(strArg(args, "action")))
			if action == "" {
				action = "status"
			}
			st := cfg.State()

			switch action {
			case "status":
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				snap := mgr.Status(ctx)
				return core.JSONResult(map[string]any{
					"ok":       true,
					"skydive":  snap,
					"allowGui": st.AllowGui,
				})

			case "models":
				baseURL := cmp.Or(strings.TrimSpace(strArg(args, "base_url")), st.SkydiveBaseURL, skydive.DefaultMagpieGateway)
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				reachable, models, err := skydive.ProbeLocalMagpie(ctx, baseURL, st.SkydiveAPIKey)
				errStr := ""
				if err != nil {
					errStr = err.Error()
				}
				if models == nil {
					models = []skydive.ModelOption{}
				}
				return core.JSONResult(map[string]any{
					"ok":        true,
					"baseUrl":   baseURL,
					"reachable": reachable,
					"models":    models,
					"count":     len(models),
					"error":     errStr,
				})

			case "diagnostics":
				return core.JSONResult(map[string]any{
					"ok":     true,
					"report": mgr.DiagnosticReport(st.Version),
				})

			case "wait":
				waitMs := intArg(args, "wait_ms", 5000)
				if waitMs < 0 {
					waitMs = 0
				}
				if waitMs > maxSkydiveWaitMs {
					waitMs = maxSkydiveWaitMs
				}
				afterSeq := int64(intArg(args, "after_seq", 0))
				waitTurn := boolArg(args, "wait_turn_done", true)
				ctx, cancel := context.WithTimeout(context.Background(), time.Duration(waitMs)*time.Millisecond)
				defer cancel()
				snap := mgr.Wait(ctx, afterSeq, waitTurn)
				return core.JSONResult(map[string]any{"ok": true, "skydive": snap})
			}

			if err := auth.VerifyControlPin(authCtx, strArg(args, "control_pin")); err != nil {
				return core.ErrorResult(err)
			}

			requireGuiAndScreen := func(needScreen bool) error {
				if !st.AllowGui {
					return fmt.Errorf("GUI automation is disabled (ALLOW_GUI=0)")
				}
				if needScreen && !st.AllowScreenshot {
					return fmt.Errorf("screenshots are disabled (ALLOW_SCREENSHOT=0)")
				}
				return nil
			}

			switch action {
			case "start":
				if err := requireGuiAndScreen(true); err != nil {
					return core.ErrorResult(err)
				}
				speed, err := parseSkydiveSpeed(strArg(args, "speed"))
				if err != nil {
					return core.ErrorResult(err)
				}
				var folder string
				if rawFolder := strings.TrimSpace(strArg(args, "folder")); rawFolder != "" {
					resolved, rerr := cfg.ResolveAllowedPath(rawFolder, true, "read")
					if rerr != nil {
						return core.ErrorResult(rerr)
					}
					folder = resolved
				}
				var dispPtr *uint32
				if _, hasDisp := args["display"]; hasDisp {
					d := intArg(args, "display", 0)
					if d < 0 {
						return core.ErrorResult(fmt.Errorf("display must be >= 0"))
					}
					u := uint32(d)
					dispPtr = &u
				}
				var hideWinPtr *bool
				if _, hasHW := args["hide_windows"]; hasHW {
					hw := boolArg(args, "hide_windows", false)
					hideWinPtr = &hw
				}
				var voicePtr *bool
				if _, hasV := args["voice"]; hasV {
					vv := boolArg(args, "voice", false)
					voicePtr = &vv
				}
				prompt := cmp.Or(strings.TrimSpace(strArg(args, "prompt")), strings.TrimSpace(strArg(args, "text")))
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				snap, err := mgr.Start(ctx, skydive.StartRequest{
					Prompt:          prompt,
					Model:           strArg(args, "model"),
					TranscribeModel: strArg(args, "transcribe_model"),
					BaseURL:         strArg(args, "base_url"),
					Account:         strArg(args, "account"),
					Mode:            strArg(args, "mode"),
					Speed:           speed,
					Display:         dispPtr,
					Voice:           voicePtr,
					Muted:           boolArg(args, "muted", false),
					Instructions:    strArg(args, "instructions"),
					Folder:          folder,
					HideWindows:     hideWinPtr,
					NewSession:      boolArg(args, "new_session", false),
				})
				if err != nil {
					return core.ErrorResult(err)
				}
				if waitMs := intArg(args, "wait_ms", 0); waitMs > 0 {
					if waitMs > maxSkydiveWaitMs {
						waitMs = maxSkydiveWaitMs
					}
					wctx, wcancel := context.WithTimeout(context.Background(), time.Duration(waitMs)*time.Millisecond)
					snap = mgr.Wait(wctx, snap.Seq, boolArg(args, "wait_turn_done", true))
					wcancel()
				}
				return core.JSONResult(map[string]any{"ok": true, "skydive": snap})

			case "say":
				if err := requireGuiAndScreen(true); err != nil {
					return core.ErrorResult(err)
				}
				txt := cmp.Or(strings.TrimSpace(strArg(args, "text")), strings.TrimSpace(strArg(args, "prompt")))
				if txt == "" {
					return core.ErrorResult(fmt.Errorf("text or prompt is required for action=say"))
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				snap := mgr.Order(ctx, skydive.Order{Do: "text", Text: txt})
				if waitMs := intArg(args, "wait_ms", 0); waitMs > 0 {
					if waitMs > maxSkydiveWaitMs {
						waitMs = maxSkydiveWaitMs
					}
					wctx, wcancel := context.WithTimeout(context.Background(), time.Duration(waitMs)*time.Millisecond)
					snap = mgr.Wait(wctx, snap.Seq, boolArg(args, "wait_turn_done", true))
					wcancel()
				}
				return core.JSONResult(map[string]any{"ok": true, "skydive": snap})

			case "resume", "approve":
				if err := requireGuiAndScreen(true); err != nil {
					return core.ErrorResult(err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				snap := mgr.Order(ctx, skydive.Order{Do: action})
				return core.JSONResult(map[string]any{"ok": true, "skydive": snap})

			case "pause", "stop", "end", "reject":
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				snap := mgr.Order(ctx, skydive.Order{Do: action, Reason: strArg(args, "text")})
				return core.JSONResult(map[string]any{"ok": true, "skydive": snap})

			case "clear_drawings":
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				snap := mgr.Order(ctx, skydive.Order{Do: "clear"})
				return core.JSONResult(map[string]any{"ok": true, "skydive": snap})

			case "speed":
				sp, err := parseSkydiveSpeed(strArg(args, "speed"))
				if err != nil || sp == "" {
					if err == nil {
						err = fmt.Errorf("speed is required for action=speed")
					}
					return core.ErrorResult(err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				snap := mgr.Order(ctx, skydive.Order{Do: "speed", Speed: sp})
				return core.JSONResult(map[string]any{"ok": true, "skydive": snap})

			case "hide_windows":
				hw := boolArg(args, "hide_windows", false)
				mgr.SetActiveHideWindows(hw)
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				return core.JSONResult(map[string]any{"ok": true, "hideWindows": hw, "skydive": mgr.Status(ctx)})

			case "voice":
				on := boolArg(args, "voice", true)
				if on {
					if err := requireGuiAndScreen(true); err != nil {
						return core.ErrorResult(err)
					}
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				snap := mgr.Order(ctx, skydive.Order{Do: "voice", On: on})
				return core.JSONResult(map[string]any{"ok": true, "voice": on, "skydive": snap})

			case "mute":
				on := boolArg(args, "muted", true)
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				snap := mgr.Order(ctx, skydive.Order{Do: "mute", On: on})
				return core.JSONResult(map[string]any{"ok": true, "muted": on, "skydive": snap})

			case "voice_enroll":
				appendSample := boolArg(args, "append_sample", false)
				var vp skydive.VoiceprintStatus
				var err error
				if rawB64 := strings.TrimSpace(strArg(args, "wav_base64")); rawB64 != "" {
					if idx := strings.Index(rawB64, ","); idx >= 0 && strings.HasPrefix(rawB64, "data:") {
						rawB64 = rawB64[idx+1:]
					}
					wavBytes, derr := base64.StdEncoding.DecodeString(rawB64)
					if derr != nil || len(wavBytes) == 0 {
						return core.ErrorResult(fmt.Errorf("invalid wav_base64 audio data"))
					}
					vp, err = mgr.EnrollVoiceFromWAV(wavBytes, appendSample)
				} else {
					sec := intArg(args, "enroll_seconds", 4)
					if sec < 2 {
						sec = 4
					}
					if sec > 10 {
						sec = 10
					}
					ctx, cancel := context.WithTimeout(context.Background(), time.Duration(sec+4)*time.Second)
					defer cancel()
					vp, err = mgr.EnrollVoiceFromHostMic(ctx, time.Duration(sec)*time.Second, appendSample)
				}
				if err != nil {
					return core.ErrorResult(err)
				}
				enableLock := boolArg(args, "voice_lock", true)
				cfg.UpdateState(func(cs *core.ConfigState) {
					if enableLock {
						cs.SkydiveVoiceLock = true
					}
					if rawT, hasT := args["voice_threshold"]; hasT {
						if tv, ok := parseAnyFloat(rawT); ok {
							cs.SkydiveVoiceThreshold = skydive.NormalizeVoiceThreshold(tv)
						}
					}
				})
				_ = cfg.PersistToEnv()
				sctx, scancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer scancel()
				return core.JSONResult(map[string]any{"ok": true, "voiceprint": vp, "skydive": mgr.Status(sctx)})

			case "voice_clear":
				if err := mgr.ClearVoiceprint(); err != nil {
					return core.ErrorResult(err)
				}
				cfg.UpdateState(func(cs *core.ConfigState) {
					cs.SkydiveVoiceLock = false
				})
				_ = cfg.PersistToEnv()
				sctx, scancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer scancel()
				return core.JSONResult(map[string]any{"ok": true, "cleared": true, "skydive": mgr.Status(sctx)})

			case "voice_guard":
				cfg.UpdateState(func(cs *core.ConfigState) {
					if _, hasVL := args["voice_lock"]; hasVL {
						cs.SkydiveVoiceLock = boolArg(args, "voice_lock", cs.SkydiveVoiceLock)
					}
					if rawT, hasT := args["voice_threshold"]; hasT {
						if tv, ok := parseAnyFloat(rawT); ok {
							cs.SkydiveVoiceThreshold = skydive.NormalizeVoiceThreshold(tv)
						}
					}
					if _, hasSG := args["system_audio_guard"]; hasSG {
						cs.SkydiveSystemAudioGuard = boolArg(args, "system_audio_guard", cs.SkydiveSystemAudioGuard)
					}
				})
				_ = cfg.PersistToEnv()
				sctx, scancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer scancel()
				return core.JSONResult(map[string]any{"ok": true, "skydive": mgr.Status(sctx)})

			case "display":
				d := intArg(args, "display", -1)
				if d < 0 {
					return core.ErrorResult(fmt.Errorf("display (>= 0) is required for action=display"))
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				snap := mgr.Order(ctx, skydive.Order{Do: "display", ID: uint32(d)})
				return core.JSONResult(map[string]any{"ok": true, "skydive": snap})

			case "exec":
				captureStill := boolArg(args, "capture_still", false)
				if err := requireGuiAndScreen(captureStill); err != nil {
					return core.ErrorResult(err)
				}
				rawArr, ok := args["commands"].([]any)
				if !ok || len(rawArr) == 0 || len(rawArr) > 32 {
					return core.ErrorResult(fmt.Errorf("commands must be an array of 1-32 Skydive command objects"))
				}
				rawCmds := make([]json.RawMessage, 0, len(rawArr))
				for i, item := range rawArr {
					b, err := json.Marshal(item)
					if err != nil {
						return core.ErrorResult(fmt.Errorf("commands[%d]: %w", i, err))
					}
					rawCmds = append(rawCmds, b)
				}
				speed, err := parseSkydiveSpeed(strArg(args, "speed"))
				if err != nil {
					return core.ErrorResult(err)
				}
				disp := uint32(max(0, intArg(args, "display", 0)))
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				res, err := mgr.ExecCommands(ctx, rawCmds, speed, disp, captureStill)
				if err != nil {
					return core.ErrorResult(err)
				}
				if captureStill && res.StillBase64 != "" {
					imgB64 := res.StillBase64
					mime := res.MimeType
					res.StillBase64 = ""
					metaBytes, _ := json.Marshal(res)
					return core.ImageResult(mime, imgB64, string(metaBytes))
				}
				return core.JSONResult(res)

			case "forget":
				if err := mgr.Forget(); err != nil {
					return core.ErrorResult(err)
				}
				return core.JSONResult(map[string]any{"ok": true, "forgotten": true})

			default:
				return core.ErrorResult(fmt.Errorf("unsupported skydive action %q", action))
			}
		},
	}
}

func parseAnyFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	default:
		return 0, false
	}
}
