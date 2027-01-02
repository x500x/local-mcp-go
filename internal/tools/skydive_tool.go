package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/skydive"
)

const maxSkydiveWaitMs = 180000

// IsReadOnlySkydiveCall reports whether a skydive subsystem tool invocation is strictly read-only.
func IsReadOnlySkydiveCall(args map[string]any) bool {
	if stepHasSavePath(args) {
		return false
	}
	action := strings.ToLower(strings.TrimSpace(strArg(args, "action")))
	if action == "" {
		action = "status"
	}
	if action == "listen" && (strings.TrimSpace(strArg(args, "speak_text")) != "" || strings.TrimSpace(strArg(args, "text")) != "") {
		return false
	}
	switch action {
	case "status", "diagnostics", "wait", "listen":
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
		Description: "Audio-First Zero-Magpie Direct Skydive Co-Pilot (Gemini Web & native-audio MCP models hear 16 kHz audio/wav blocks directly with zero ASR stall or mishearing; supports Streamable HTTP SSE keepalive up to 180s): call action='voice' (voice=true, listen_after=true, wait_ms=45000, includeAudio=true, include_ui_context=true) to start listening. STRICT CONTINUOUS-TURN RULE: while listening=true, NEVER output normal chat text and NEVER end your turn (chat text terminates the voice session!). Whenever listen returns heard=false (keepListeningRequired=true), stay 100% silent and immediately call action='listen' (after_seq=latestUtteranceSeq, wait_ms=45000, includeAudio=true, include_ui_context=true). SILENCE & RELEVANCE RULE (like OpenAI Skydive): listen to the attached audio/wav directly; if it is ambient sound, video audio, self-muttering, or side-talk not addressed to you, stay 100% SILENT and immediately call action='listen' with after_seq=utteranceSeq. Act silently (tts=false) on desktop commands in 1 batched computer(action='batch', ..., listen_next_ms=45000) call; answer direct spoken Q&A aloud via action='speak' (tts=true, listen_after=true, wait_ms=45000) instead of chat text.",
		Destructive: true,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action": map[string]any{
					"type": "string",
					"enum": []string{
						"status", "wait", "diagnostics",
						"listen", "speak", "hush", "voice", "mute", "hud",
						"exec", "clear_drawings",
						"start", "delegate", "say",
						"pause", "resume", "stop", "end",
						"approve", "reject",
					},
				},
				"prompt":             map[string]any{"type": "string", "description": "Task prompt for optional local VLM sub-loop (action=start/delegate) or spoken text fallback (action=speak)."},
				"text":               map[string]any{"type": "string", "description": "Text to speak aloud on host speakers (action=speak), follow-up sub-loop instruction (action=say), or stop/reject reason."},
				"model":              map[string]any{"type": "string", "description": "Optional local VLM model override (only used by action=start/delegate; not needed for MCP direct voice/listen/speak)."},
				"mode":               map[string]any{"type": "string", "enum": []string{"auto", "direct", "live", "webrtc"}},
				"speed":              map[string]any{"type": "string", "enum": []string{"deliberate", "balanced", "fast"}},
				"display":            map[string]any{"type": "integer", "minimum": 0},
				"voice":              map[string]any{"type": "boolean", "description": "Enable or disable zero-config MCP direct live voice listening (or toggle voice on an active sub-loop)."},
				"muted":              map[string]any{"type": "boolean", "description": "Mute or unmute microphone during active voice mode."},
				"keep_listening":     map[string]any{"type": "boolean", "description": "Keep background VAD & voiceprint listener active across turns after action=listen (default true)."},
				"local_reflex":       map[string]any{"type": "boolean", "description": "Optional legacy host-side regex command shortcut while waiting in listen/listen_after (defaults to false so the MCP decision model owns all semantic decisions cleanly)."},
				"transcribe":         map[string]any{"type": "boolean", "description": "Optional host ASR transcription on action=listen (defaults to SKYDIVE_VOICE_TRANSCRIBE=false so audio-capable models like Gemini Web receive lossless 16 kHz audio/wav directly with 0ms ASR delay)."},
				"include_ocr":        map[string]any{"type": "boolean", "description": "Extract ~38ms local WinRT OCR visible text phrases with 1:1 desktop click coordinates into screenText (auto-enabled on text-only cloud MCP connectors)."},
				"tts":                map[string]any{"type": "boolean", "description": "Explicitly force audible host speaker TTS on action=speak (default false; Skydive acts silently like OpenAI Skydive unless SKYDIVE_VOICE_SPEAK=1 or tts=true)."},
				"silence_ms":         map[string]any{"type": "integer", "minimum": 120, "maximum": 3000, "description": "Optional trailing-silence threshold in ms before VAD commits a spoken utterance on action=listen (default adaptive 320-380ms)."},
				"hud_visible":        map[string]any{"type": "boolean", "description": "Show or hide the desktop Skydive top-center floating pill (action=hud; pass text to display a brief visual note)."},
				"hud_compact":        map[string]any{"type": "boolean", "description": "Hide (true) or show (false) the detached whisper note platter below the Skydive top-center floating pill (action=hud)."},
				"speak_text":         map[string]any{"type": "string", "description": "Optional brief visual note shown silently on the Skydive floating bar (no speaker TTS unless SKYDIVE_VOICE_SPEAK=1 or tts=true)."},
				"listen_after":       map[string]any{"type": "boolean", "description": "On action=speak or action=voice, immediately wait for the user's next spoken command and return [audio/wav, screenshot, uiContext] in the same single MCP call."},
				"listen_next_ms":     map[string]any{"type": "integer", "minimum": 0, "maximum": maxSkydiveWaitMs, "description": "On action=speak or action=voice, wait up to listen_next_ms for the user's next spoken reply in the same single MCP call."},
				"include_ui_context": map[string]any{"type": "boolean", "description": "Bundle <2ms pure-Go Win32 foreground window & control coordinates snapshot on listen (default true when ALLOW_GUI=1)."},
				"includeImage":       map[string]any{"type": "boolean", "description": "Include bundled 1:1 desktop screenshot image block on listen (default true when ALLOW_GUI=1 && ALLOW_SCREENSHOT=1)."},
				"includeAudio":       map[string]any{"type": "boolean", "description": "Include native MCP audio/wav block in action=listen response (default true)."},
				"includeBase64":      map[string]any{"type": "boolean", "description": "Also include raw WAV dataBase64 in JSON metadata for text-only MCP channels (default false)."},
				"savePath":           map[string]any{"type": "string", "description": "Optional path inside allowed roots to save the captured spoken WAV (action=listen)."},
				"instructions":       map[string]any{"type": "string"},
				"folder":             map[string]any{"type": "string"},
				"new_session":        map[string]any{"type": "boolean"},
				"wait_ms":            map[string]any{"type": "integer", "minimum": 0, "maximum": maxSkydiveWaitMs},
				"after_seq":          map[string]any{"type": "integer", "minimum": 0},
				"wait_turn_done":     map[string]any{"type": "boolean"},
				"capture_still":      map[string]any{"type": "boolean"},
				"yield_on_human":     map[string]any{"type": "boolean"},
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
				ctx, cancel := context.WithTimeout(callParentContext(authCtx), time.Duration(waitMs)*time.Millisecond)
				defer cancel()
				snap := mgr.Wait(ctx, afterSeq, waitTurn)
				return core.JSONResult(map[string]any{"ok": true, "skydive": snap})

			case "listen":
				return runDirectVoiceListenToolCall(cfg, auth, mgr, args, strArg(args, "control_pin"), authCtx, "")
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
			case "start", "delegate":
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
				var voicePtr *bool
				if _, hasV := args["voice"]; hasV {
					vv := boolArg(args, "voice", false)
					voicePtr = &vv
				}
				prompt := cmp.Or(strings.TrimSpace(strArg(args, "prompt")), strings.TrimSpace(strArg(args, "text")))
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				snap, err := mgr.Start(ctx, skydive.StartRequest{
					Prompt:       prompt,
					Model:        strArg(args, "model"),
					Mode:         strArg(args, "mode"),
					Speed:        speed,
					Display:      dispPtr,
					Voice:        voicePtr,
					Muted:        boolArg(args, "muted", false),
					Instructions: strArg(args, "instructions"),
					Folder:       folder,
					NewSession:   boolArg(args, "new_session", false),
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
				if err := mgr.CheckDirectGuard(0, false); err != nil {
					return core.ErrorResult(err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				snap := mgr.Order(ctx, skydive.Order{Do: action})
				return core.JSONResult(map[string]any{"ok": true, "skydive": snap})

			case "pause", "reject":
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				snap := mgr.Order(ctx, skydive.Order{Do: action, Reason: strArg(args, "text")})
				return core.JSONResult(map[string]any{"ok": true, "skydive": snap})

			case "stop", "end":
				mgr.CancelActiveSemanticTask()
				mgr.HushDirectVoice()
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				snap := mgr.Order(ctx, skydive.Order{Do: action, Reason: strArg(args, "text")})
				if snap.DirectVoice {
					if stoppedSnap, serr := mgr.SetDirectVoice(false); serr == nil {
						snap = stoppedSnap
					}
				}
				return core.JSONResult(map[string]any{"ok": true, "skydive": snap})

			case "clear_drawings":
				snap := mgr.ClearInk()
				return core.JSONResult(map[string]any{"ok": true, "skydive": snap})

			case "voice":
				on := boolArg(args, "voice", true)
				snap, err := mgr.SetDirectVoice(on)
				if err != nil {
					return core.ErrorResult(err)
				}
				spoken := ""
				if on {
					if greet := cmp.Or(strings.TrimSpace(strArg(args, "speak_text")), strings.TrimSpace(strArg(args, "text"))); greet != "" {
						if err := mgr.CheckDirectGuard(0, false); err != nil {
							return core.ErrorResult(err)
						}
						if st.SkydiveVoiceSpeak || boolArg(args, "tts", false) {
							if serr := mgr.SpeakDirectVoice(greet); serr != nil {
								return core.ErrorResult(serr)
							}
						} else {
							mgr.SetHUDModelReply(greet, true)
						}
						spoken = greet
					}
					listenMs := cmp.Or(intArg(args, "listen_next_ms", 0), intArg(args, "wait_ms", 0))
					if boolArg(args, "listen_after", false) && listenMs <= 0 {
						listenMs = 45000
					}
					if listenMs > 0 {
						largs := make(map[string]any, len(args)+1)
						for k, v := range args {
							if k != "text" && k != "speak_text" {
								largs[k] = v
							}
						}
						largs["wait_ms"] = listenMs
						return runDirectVoiceListenToolCall(cfg, auth, mgr, largs, strArg(args, "control_pin"), authCtx, spoken)
					}
				}
				out := map[string]any{"ok": true, "voice": snap.Voice, "directVoice": snap.DirectVoice, "skydive": snap}
				if spoken != "" {
					out["spoken"] = spoken
				}
				if on && snap.DirectVoice {
					out["keepListeningRequired"] = true
					out["nextAction"] = fmt.Sprintf("SILENT_CONTINUE_LISTENING: Microphone is now live. Do NOT output chat text and do NOT end your turn — immediately call skydive(action='listen', after_seq=%d, wait_ms=45000, includeAudio=true, include_ui_context=true) silently.", snap.LatestUtteranceSeq)
				}
				return core.JSONResult(out)

			case "mute":
				on := boolArg(args, "muted", true)
				snap, err := mgr.SetDirectMute(on)
				if err != nil {
					return core.ErrorResult(err)
				}
				return core.JSONResult(map[string]any{"ok": true, "muted": snap.Muted, "skydive": snap})

			case "speak":
				mgr.TouchMCPBrainLease()
				txt := cmp.Or(strings.TrimSpace(strArg(args, "text")), strings.TrimSpace(strArg(args, "speak_text")), strings.TrimSpace(strArg(args, "prompt")))
				if txt == "" {
					return core.ErrorResult(fmt.Errorf("text or prompt is required for action=speak"))
				}
				if err := mgr.CheckDirectGuard(0, false); err != nil {
					return core.ErrorResult(err)
				}
				if st.SkydiveVoiceSpeak || boolArg(args, "tts", false) {
					if err := mgr.SpeakDirectVoice(txt); err != nil {
						return core.ErrorResult(err)
					}
				} else {
					mgr.SetHUDModelReply(txt, true)
				}
				listenMs := cmp.Or(intArg(args, "listen_next_ms", 0), intArg(args, "wait_ms", 0))
				if boolArg(args, "listen_after", false) && listenMs <= 0 {
					listenMs = 45000
				}
				if listenMs > 0 {
					largs := make(map[string]any, len(args)+1)
					for k, v := range args {
						if k != "text" && k != "speak_text" && k != "prompt" {
							largs[k] = v
						}
					}
					largs["wait_ms"] = listenMs
					return runDirectVoiceListenToolCall(cfg, auth, mgr, largs, strArg(args, "control_pin"), authCtx, txt)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				snap := mgr.Status(ctx)
				out := map[string]any{"ok": true, "spoken": txt, "skydive": snap}
				if snap.DirectVoice {
					out["keepListeningRequired"] = true
					out["nextAction"] = fmt.Sprintf("SILENT_CONTINUE_LISTENING: Microphone is still live. Do NOT output chat text and do NOT end your turn — immediately call skydive(action='listen', after_seq=%d, wait_ms=45000, includeAudio=true, include_ui_context=true) silently.", snap.LatestUtteranceSeq)
				}
				return core.JSONResult(out)

			case "hush":
				mgr.HushDirectVoice()
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				return core.JSONResult(map[string]any{"ok": true, "skydive": mgr.Status(ctx)})

			case "hud":
				mgr.TouchMCPBrainLease()
				var upd skydive.HUDUpdate
				if _, hasTxt := args["text"]; hasTxt {
					txt := strArg(args, "text")
					upd.Reply = &txt
				} else if pr := strings.TrimSpace(strArg(args, "prompt")); pr != "" {
					upd.Reply = &pr
				}
				if _, hasVis := args["hud_visible"]; hasVis {
					v := boolArg(args, "hud_visible", true)
					upd.Visible = &v
				} else if upd.Reply != nil {
					v := true
					upd.Visible = &v
				}
				if _, hasComp := args["hud_compact"]; hasComp {
					c := boolArg(args, "hud_compact", false)
					upd.Compact = &c
				}
				snap, err := mgr.SetHUD(upd)
				if err != nil {
					return core.ErrorResult(err)
				}
				return core.JSONResult(map[string]any{"ok": true, "hud": snap.HUD, "skydive": snap})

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
				yieldOnHuman := boolArg(args, "yield_on_human", true)
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				res, err := mgr.ExecCommandsWithYield(ctx, rawCmds, speed, disp, captureStill, yieldOnHuman)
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

			default:
				return core.ErrorResult(fmt.Errorf("unsupported skydive action %q (admin/voiceprint/config mutations belong in /admin -> Skydive 子系统)", action))
			}
		},
	}
}
