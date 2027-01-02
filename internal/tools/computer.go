package tools

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/skydive"
)

const (
	maxComputerBatchSteps     = 20
	maxComputerWaitMs         = 10000
	maxComputerStillTimeoutMs = 15000
	maxComputerDelegateWaitMs = 180000
	maxComputerTextBytes      = 16000
)

func callParentContext(authCtx core.AuthContext) context.Context {
	if authCtx.Ctx != nil {
		return authCtx.Ctx
	}
	return context.Background()
}

func buildAudioFirstHint(seq int64, listening bool) string {
	if !listening {
		return "listening=false (stopped by spoken command or user). Acknowledge briefly in 1 line and stop listening."
	}
	return fmt.Sprintf("Audio-First continuous mode: listen directly to the attached 16 kHz audio/wav block. NEVER output normal chat text while listening=true (chat text ends your turn!). SILENCE RULE (OpenAI Skydive): if the audio is ambient sound, video playback, side-talk, or self-muttering not directed at you, output NO text and immediately call skydive(action='listen', after_seq=%d, wait_ms=45000, includeAudio=true, include_ui_context=true) silently. For desktop commands, act in 1 batched computer(action='batch', steps=[...], after_seq=%d, listen_next_ms=45000, includeAudio=true, include_ui_context=true, hud_text='✓ ...') call silently (tts=false). For direct spoken Q&A, NEVER reply in chat text — reply aloud via skydive(action='speak', text='<1-2 concise sentences>', tts=true, after_seq=%d, listen_after=true, wait_ms=45000, includeAudio=true, include_ui_context=true). End your turn ONLY when listening=false or the user explicitly asks to stop.", seq, seq, seq)
}

var readonlyComputerActions = map[string]struct{}{
	"windows":      {},
	"list_apps":    {},
	"window_state": {},
	"ui_tree":      {},
	"fast_ui":      {},
	"cua_tools":    {},
	"screenshot":   {},
	"displays":     {},
	"wait_still":   {},
	"wait_until":   {},
	"listen":       {},
	"cursor":       {},
	"wait":         {},
}

var computerInspectActionMap = map[string]string{
	"windows":      "windows",
	"list_apps":    "apps",
	"window_state": "window_state",
	"ui_tree":      "tree",
	"cua_tools":    "tools",
}

var computerCoreFields = []string{
	"pid", "window_id", "app", "target", "title", "background",
	"element_id", "query", "role", "press_enter", "timeout_ms", "launch", "clicks", "local_reflex",
	"x", "y", "x2", "y2", "dx", "dy", "w", "h", "radius", "button", "coord_space",
	"text", "clear", "keys", "key", "holdMs",
	"restoreClipboard", "tool", "wait_ms",
	"includeImage", "includeAudio", "includeBase64", "includeUiTree", "include_ui_context", "include_ocr", "maxWidth", "savePath",
	"voice", "muted", "after_seq", "keep_listening", "transcribe", "silence_ms", "listen_next_ms", "speak_text", "tts",
	"hud_text", "hud_visible", "hud_status",
	"display", "include_strip", "wait_still", "still_quiet_ms", "still_timeout_ms", "capture", "capture_still", "capture_after",
	"shape", "points", "color", "stroke", "fill", "line_width", "commands",
	"speed", "yield_on_human",
	"prompt", "model", "mode", "folder", "instructions", "new_session", "wait_turn_done",
}

func isReadOnlyComputerAction(action string) bool {
	_, ok := readonlyComputerActions[action]
	return ok
}

func computerHandsForAction(action string) skydive.Hands {
	switch action {
	case "move", "click", "right_click", "double_click", "middle_click", "drag", "scroll":
		return skydive.OnMouse
	case "type", "key", "fill_element", "focus_window", "close_window":
		return skydive.OnKeys
	case "cua_act", "exec", "click_element":
		return skydive.OnMouse | skydive.OnKeys
	default:
		return 0
	}
}

// ResolveComputerBatchSteps extracts the step list from args["steps"] or args["actions"].
func ResolveComputerBatchSteps(args map[string]any) ([]any, bool) {
	if args == nil {
		return nil, false
	}
	if raw, ok := args["steps"].([]any); ok && len(raw) > 0 {
		return raw, true
	}
	if raw, ok := args["actions"].([]any); ok && len(raw) > 0 {
		return raw, true
	}
	return nil, false
}

func stepHasSavePath(m map[string]any) bool {
	if m == nil {
		return false
	}
	if strings.TrimSpace(strArg(m, "savePath")) != "" {
		return true
	}
	if extra, ok := m["arguments"].(map[string]any); ok && strings.TrimSpace(strArg(extra, "savePath")) != "" {
		return true
	}
	return false
}

func stepHasWriteModifier(m map[string]any) bool {
	if stepHasSavePath(m) {
		return true
	}
	if strings.TrimSpace(strArg(m, "speak_text")) != "" {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(strArg(m, "action")), "listen") && strings.TrimSpace(strArg(m, "text")) != "" {
		return true
	}
	if extra, ok := m["arguments"].(map[string]any); ok {
		if strings.TrimSpace(strArg(extra, "speak_text")) != "" {
			return true
		}
		if strings.EqualFold(strings.TrimSpace(strArg(m, "action")), "listen") && strings.TrimSpace(strArg(extra, "text")) != "" {
			return true
		}
	}
	return false
}

// IsReadOnlyComputerCall reports whether a computer tool invocation (single action or batch)
// performs strictly read-only operations. Rejects write, unknown, empty, oversized, or nested batches.
func IsReadOnlyComputerCall(args map[string]any) bool {
	if args == nil || stepHasWriteModifier(args) {
		return false
	}
	action := strings.TrimSpace(strArg(args, "action"))
	rawSteps, hasSteps := ResolveComputerBatchSteps(args)
	if action == "" && hasSteps {
		action = "batch"
	}
	if action == "batch" {
		if !hasSteps || len(rawSteps) == 0 || len(rawSteps) > maxComputerBatchSteps {
			return false
		}
		for _, item := range rawSteps {
			stepMap, ok := item.(map[string]any)
			if !ok || stepHasWriteModifier(stepMap) {
				return false
			}
			if _, nestedSteps := stepMap["steps"]; nestedSteps {
				return false
			}
			if _, nestedActions := stepMap["actions"]; nestedActions {
				return false
			}
			stepAction := strings.TrimSpace(strArg(stepMap, "action"))
			if stepAction == "" || stepAction == "batch" || !isReadOnlyComputerAction(stepAction) {
				return false
			}
		}
		return true
	}
	return isReadOnlyComputerAction(action)
}

func mergeComputerArgs(args map[string]any) (map[string]any, error) {
	merged := make(map[string]any, len(args))
	if rawExtra, exists := args["arguments"]; exists && rawExtra != nil {
		extra, ok := rawExtra.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("arguments must be a plain object")
		}
		for k, v := range extra {
			merged[k] = v
		}
	}
	for _, k := range computerCoreFields {
		if v, exists := args[k]; exists && v != nil {
			merged[k] = v
		}
	}
	return merged, nil
}

func validateComputerMergedArgs(merged map[string]any) error {
	for _, coord := range []string{"x", "y", "x2", "y2", "dx", "dy"} {
		if _, exists := merged[coord]; exists {
			v := intArg(merged, coord, 0)
			if v < -32768 || v > 32767 {
				return fmt.Errorf("invalid screen coordinate %s=%d", coord, v)
			}
		}
	}
	if rawText, exists := merged["text"]; exists && rawText != nil {
		s, ok := rawText.(string)
		if !ok {
			return fmt.Errorf("text must be a string")
		}
		if len(s) > maxComputerTextBytes {
			return fmt.Errorf("text exceeds %d bytes", maxComputerTextBytes)
		}
	}
	if rawKeys, exists := merged["keys"]; exists && rawKeys != nil {
		arr, ok := rawKeys.([]any)
		if !ok || len(arr) < 1 || len(arr) > 8 {
			return fmt.Errorf("keys must be an array of 1-8 non-empty strings")
		}
		for _, item := range arr {
			if ks, ok := item.(string); !ok || strings.TrimSpace(ks) == "" {
				return fmt.Errorf("keys must contain non-empty strings")
			}
		}
	}
	if _, exists := merged["wait_ms"]; exists {
		w := intArg(merged, "wait_ms", -1)
		// Allow up to maxComputerDelegateWaitMs when action=delegate uses wait_ms; individual wait action enforces maxComputerWaitMs.
		if w < 0 || w > maxComputerDelegateWaitMs {
			return fmt.Errorf("wait_ms must be between 0 and %d", maxComputerDelegateWaitMs)
		}
	}
	if _, exists := merged["still_timeout_ms"]; exists {
		st := intArg(merged, "still_timeout_ms", -1)
		if st < 0 || st > maxComputerStillTimeoutMs {
			return fmt.Errorf("still_timeout_ms must be between 0 and %d", maxComputerStillTimeoutMs)
		}
	}
	if _, exists := merged["maxWidth"]; exists {
		mw := intArg(merged, "maxWidth", -1)
		if mw != 0 && (mw < 320 || mw > 4096) {
			return fmt.Errorf("maxWidth must be between 320 and 4096")
		}
	}
	if _, exists := merged["silence_ms"]; exists {
		sm := intArg(merged, "silence_ms", -1)
		if sm != 0 && (sm < 120 || sm > 3000) {
			return fmt.Errorf("silence_ms must be between 120 and 3000")
		}
	}
	if rawSpeak, exists := merged["speak_text"]; exists && rawSpeak != nil {
		s, ok := rawSpeak.(string)
		if !ok {
			return fmt.Errorf("speak_text must be a string")
		}
		if len(s) > maxComputerTextBytes {
			return fmt.Errorf("speak_text exceeds %d bytes", maxComputerTextBytes)
		}
	}
	if _, exists := merged["listen_next_ms"]; exists {
		ln := intArg(merged, "listen_next_ms", -1)
		if ln < 0 || ln > maxComputerDelegateWaitMs {
			return fmt.Errorf("listen_next_ms must be between 0 and %d", maxComputerDelegateWaitMs)
		}
	}
	return nil
}

func formatComputerMediaResult(mimeType, imgB64 string, metaObj any, merged map[string]any, savedPath string) core.ToolResult {
	includeImage := boolArg(merged, "includeImage", true)
	includeBase64 := boolArg(merged, "includeBase64", false)
	rawBytes, _ := base64.StdEncoding.DecodeString(imgB64)
	metaMap := map[string]any{}
	if b, err := json.Marshal(metaObj); err == nil {
		_ = json.Unmarshal(b, &metaMap)
	}
	if mimeType != "" {
		metaMap["mimeType"] = mimeType
	}
	if len(rawBytes) > 0 {
		metaMap["imageBytes"] = len(rawBytes)
	}
	if savedPath != "" {
		metaMap["savedPath"] = savedPath
	}
	if includeBase64 && imgB64 != "" {
		metaMap["dataBase64"] = imgB64
	}
	metaBytes, _ := json.Marshal(metaMap)
	if !includeImage {
		return core.TextResult(string(metaBytes))
	}
	return core.ImageResult(mimeType, imgB64, string(metaBytes))
}

func runDirectVoiceListenToolCall(
	cfg *core.RuntimeConfig,
	auth *core.AuthService,
	mgr *skydive.Manager,
	args map[string]any,
	controlPin string,
	authCtx core.AuthContext,
	preSpoken string,
) core.ToolResult {
	if mgr == nil {
		return core.ErrorResult(fmt.Errorf("skydive desktop subsystem is disabled or unavailable"))
	}
	spoken := strings.TrimSpace(preSpoken)
	if spoken == "" {
		spoken = cmp.Or(strings.TrimSpace(strArg(args, "speak_text")), strings.TrimSpace(strArg(args, "text")))
		if spoken != "" {
			if err := auth.VerifyControlPin(authCtx, controlPin); err != nil {
				return core.ErrorResult(err)
			}
			if err := mgr.CheckDirectGuard(0, false); err != nil {
				return core.ErrorResult(err)
			}
			if cfg.State().SkydiveVoiceSpeak || boolArg(args, "tts", false) {
				if err := mgr.SpeakDirectVoice(spoken); err != nil {
					return core.ErrorResult(err)
				}
			} else {
				mgr.SetHUDModelReply(spoken, true)
			}
		}
	}
	rawSave := strings.TrimSpace(strArg(args, "savePath"))
	var saveTarget string
	if rawSave != "" {
		if !cfg.State().AllowWrites {
			return core.ErrorResult(fmt.Errorf("writes are disabled (ALLOW_WRITES=0)"))
		}
		if err := auth.VerifyControlPin(authCtx, controlPin); err != nil {
			return core.ErrorResult(err)
		}
		resolved, perr := cfg.ResolveAllowedPath(rawSave, false, "write")
		if perr != nil {
			return core.ErrorResult(perr)
		}
		saveTarget = resolved
	}
	st := cfg.State()
	// Auto-bundle warm desktop frame on listen when interactive desktop control (ALLOW_GUI=1 && ALLOW_SCREENSHOT=1) is enabled,
	// unless caller explicitly overrides capture_still / capture_after OR disables both includeImage and include_ocr.
	wantListenImg := boolArg(args, "includeImage", true)
	wantListenOCR := boolArg(args, "include_ocr", false) || authCtx.IsCloudTextBridge
	defaultBundleStill := st.AllowGui && st.AllowScreenshot && androidBridgeURL() == "" && (wantListenImg || wantListenOCR)
	captureStill := defaultBundleStill
	if _, hasCS := args["capture_still"]; hasCS {
		captureStill = boolArg(args, "capture_still", false)
	} else if _, hasCA := args["capture_after"]; hasCA {
		captureStill = boolArg(args, "capture_after", false)
	}
	if captureStill && !st.AllowScreenshot {
		return core.ErrorResult(fmt.Errorf("screenshots are disabled (ALLOW_SCREENSHOT=0)"))
	}
	includeUI := boolArg(args, "include_ui_context", st.AllowGui && androidBridgeURL() == "")

	var stripPtr *bool
	if _, hasStrip := args["include_strip"]; hasStrip {
		v := boolArg(args, "include_strip", false)
		stripPtr = &v
	}
	disp := uint32(max(0, intArg(args, "display", 0)))
	nativeScale := intArg(args, "maxWidth", 0) == 0
	if captureStill {
		go mgr.PrewarmScreen(disp, stripPtr, nativeScale)
	}

	waitMs := intArg(args, "wait_ms", 45000)
	if waitMs < 0 {
		waitMs = 0
	}
	if waitMs > maxComputerDelegateWaitMs {
		waitMs = maxComputerDelegateWaitMs
	}
	timeout := time.Duration(waitMs) * time.Millisecond
	if waitMs == 0 {
		timeout = 60 * time.Millisecond
	}
	afterSeq := int64(max(0, intArg(args, "after_seq", 0)))
	keepListening := boolArg(args, "keep_listening", true)
	includeAudio := boolArg(args, "includeAudio", true)
	includeBase64 := boolArg(args, "includeBase64", false)
	silenceMs := max(0, intArg(args, "silence_ms", 0))
	var transcribePtr *bool
	if _, hasTr := args["transcribe"]; hasTr {
		v := boolArg(args, "transcribe", false)
		transcribePtr = &v
	}
	var localReflexPtr *bool
	if _, hasLR := args["local_reflex"]; hasLR {
		v := boolArg(args, "local_reflex", false)
		localReflexPtr = &v
	} else {
		// Default false so the MCP decision model owns all semantic decisions cleanly without host regex hijacking.
		v := false
		localReflexPtr = &v
	}

	ctx, cancel := context.WithTimeout(callParentContext(authCtx), timeout+8*time.Second)
	defer cancel()
	res, err := mgr.ListenDirectVoice(ctx, skydive.DirectListenOptions{
		AfterSeq:      afterSeq,
		Timeout:       timeout,
		KeepListening: keepListening,
		Transcribe:    transcribePtr,
		SilenceMs:     silenceMs,
		LocalReflex:   localReflexPtr,
	})
	if err != nil {
		return core.ErrorResult(err)
	}
	if !res.Heard || res.Utterance == nil {
		if spoken != "" {
			out := map[string]any{
				"ok":                   res.OK,
				"heard":                false,
				"timedOut":             res.TimedOut,
				"listening":            res.Listening,
				"localEventLoopActive": res.LocalEventLoopActive,
				"hybridLocalReflex":    res.HybridLocalReflex,
				"muted":                res.Muted,
				"spoken":               spoken,
				"audioPrimary":         res.AudioPrimary,
				"transcribeEnabled":    res.TranscribeEnabled,
				"latestUtteranceSeq":   res.LatestSeq,
				"queuedUtterances":     res.QueuedUtterances,
				"micLevel":              res.MicLevel,
				"recentMicPeak":         res.RecentMicPeak,
				"micStreamHealthy":      res.MicStreamHealthy,
				"keepListeningRequired": res.KeepListeningRequired,
				"nextAction":            res.NextAction,
				"note":                  res.Note,
			}
			if len(res.RecentLocalActions) > 0 {
				out["recentLocalActions"] = res.RecentLocalActions
			}
			return core.JSONResult(out)
		}
		return core.JSONResult(res)
	}

	utt := res.Utterance
	savedPath := ""
	if saveTarget != "" {
		if err := os.MkdirAll(filepath.Dir(saveTarget), 0o755); err != nil {
			return core.ErrorResult(err)
		}
		if err := os.WriteFile(saveTarget, utt.WAVBytes, 0o644); err != nil {
			return core.ErrorResult(err)
		}
		savedPath = saveTarget
	}

	wavB64 := base64.StdEncoding.EncodeToString(utt.WAVBytes)
	meta := map[string]any{
		"ok":                   true,
		"action":               "listen",
		"heard":                true,
		"listening":            res.Listening,
		"hybridLocalReflex":    res.HybridLocalReflex,
		"latestUtteranceSeq":   res.LatestSeq,
		"queuedUtterances":     res.QueuedUtterances,
		"utteranceSeq":         utt.Seq,
		"timestamp":            utt.Timestamp,
		"durationMs":           utt.DurationMs,
		"sampleRate":           utt.SampleRate,
		"mimeType":             "audio/wav",
		"audioBytes":           utt.AudioBytes,
		"rms":                  utt.RMS,
		"audioPrimary":         res.AudioPrimary,
		"transcribeEnabled":    res.TranscribeEnabled,
		"voiceLockActive":      utt.VoiceLockActive,
		"voiceprintVerified":   utt.VoiceprintVerified,
		"voiceprintSimilarity": utt.VoiceprintSimilarity,
	}
	if len(res.RecentLocalActions) > 0 {
		meta["recentLocalActions"] = res.RecentLocalActions
	}
	if utt.Typed {
		meta["typed"] = true
	}
	if res.AudioPrimary {
		meta["audioHint"] = buildAudioFirstHint(utt.Seq, res.Listening)
	}
	if spoken != "" {
		meta["spoken"] = spoken
	}
	if utt.Transcript != "" {
		meta["transcript"] = utt.Transcript
		meta["transcriptEngine"] = utt.TranscriptEngine
		if utt.TranscriptConfidence > 0 {
			meta["transcriptConfidence"] = utt.TranscriptConfidence
		}
	}
	if utt.StreamingTranscript != "" && utt.StreamingTranscript != utt.Transcript {
		meta["streamingTranscript"] = utt.StreamingTranscript
	}
	if savedPath != "" {
		meta["savedPath"] = savedPath
	}
	if includeBase64 {
		meta["dataBase64"] = wavB64
	}

	// Capture warm UIA element tree concurrently with screenshot so total perception stays ~45ms!
	var uiCtx *FastUIContext
	var uiaCh chan *FastUIASnapshot
	if includeUI {
		uiCtx = captureFastDesktopUIContext()
		uiaCh = make(chan *FastUIASnapshot, 1)
		var fgHWND int64
		_, _, _, _, aw, _, _ := extractWindowBoundsFromUI(uiCtx)
		if aw != nil {
			fgHWND = aw.HWND
		}
		go func(h int64) {
			uCtx, uCancel := context.WithTimeout(context.Background(), 900*time.Millisecond)
			uiaCh <- CaptureFastUIAWindow(uCtx, h, 68)
			uCancel()
		}(fgHWND)
	}

	var extraMedia []core.ContentItem
	var rawOCR []ScreenTextItem
	if captureStill {
		// Use instant warm-tap frame by default (WaitStill=false, ~15ms) so listen returns with 0 stillness stall
		// unless caller explicitly asked for wait_still=true.
		wantWaitStill := boolArg(args, "wait_still", false)
		fctx, fcancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
		frame, ferr := mgr.CaptureStillFrame(fctx, skydive.CaptureFrameOptions{
			DisplayID:          disp,
			IncludeStrip:       stripPtr,
			NativeDesktopScale: nativeScale,
			WaitStill:          wantWaitStill,
			Quiet:              60 * time.Millisecond,
			Timeout:            450 * time.Millisecond,
		})
		fcancel()
		if ferr == nil && frame.ImageBase64 != "" {
			rawFrameB64 := frame.ImageBase64
			meta["frame"] = frame
			if boolArg(args, "includeImage", true) {
				extraMedia = append(extraMedia, core.ContentItem{
					Type:     "image",
					MimeType: frame.MimeType,
					Data:     rawFrameB64,
				})
			} else if ocrItems := extractBridgeScreenTextFromFrameBase64(rawFrameB64, frame.ScaleToDesktopX, frame.ScaleToDesktopY, frame.DesktopRect.X, frame.DesktopRect.Y, args, authCtx); len(ocrItems) > 0 {
				rawOCR = ocrItems
				meta["screenText"] = ocrItems
			}
		}
	}

	var uiaSnap *FastUIASnapshot
	if uiaCh != nil {
		uiaSnap = <-uiaCh
	}
	if includeUI {
		hasUIA := uiaSnap != nil && uiaSnap.OK && len(uiaSnap.Elements) > 0
		if dView := buildCompactDesktopView(uiCtx, uiaSnap, rawOCR, res.RecentLocalActions); dView != nil {
			meta["desktopView"] = dView
		}
		if uiCtx != nil {
			if authCtx.IsCloudTextBridge {
				if !hasUIA {
					meta["uiContext"] = compactUIContextForCloudBridge(uiCtx, false)
				}
			} else {
				meta["uiContext"] = uiCtx
			}
		}
	}

	metaBytes, _ := json.Marshal(meta)
	// Always deliver native 16 kHz audio/wav blocks (including to Gemini Web, which hears MCP audio blocks natively!)
	// unless caller explicitly passed includeAudio=false.
	hasWAV := includeAudio && len(utt.WAVBytes) > 44
	if !hasWAV && len(extraMedia) == 0 {
		return core.TextResult(string(metaBytes))
	}
	items := make([]core.ContentItem, 0, 2+len(extraMedia))
	if hasWAV {
		items = append(items, core.ContentItem{
			Type:     "audio",
			MimeType: "audio/wav",
			Data:     wavB64,
		})
	}
	items = append(items, extraMedia...)
	items = append(items, core.ContentItem{
		Type: "text",
		Text: string(metaBytes),
	})
	return enrichResultWithBridgeScreenText(core.ToolResult{Content: items}, args, authCtx)
}

func shouldUseSkydiveCapture(merged map[string]any) bool {
	if androidBridgeURL() != "" {
		return false
	}
	if _, hasPID := merged["pid"]; hasPID {
		return false
	}
	if _, hasWin := merged["window_id"]; hasWin {
		return false
	}
	if boolArg(merged, "wait_still", false) {
		return true
	}
	for _, k := range []string{"include_strip", "display", "still_quiet_ms", "still_timeout_ms"} {
		if _, ok := merged[k]; ok {
			return true
		}
	}
	return false
}

func buildErgonomicInkCommands(merged map[string]any) ([]json.RawMessage, error) {
	if rawArr, ok := merged["commands"].([]any); ok && len(rawArr) > 0 {
		if len(rawArr) > 32 {
			return nil, fmt.Errorf("commands supports at most 32 drawing objects")
		}
		out := make([]json.RawMessage, 0, len(rawArr))
		for i, item := range rawArr {
			b, err := json.Marshal(item)
			if err != nil {
				return nil, fmt.Errorf("commands[%d]: %w", i, err)
			}
			out = append(out, b)
		}
		return out, nil
	}

	shape := strings.ToLower(strings.TrimSpace(strArg(merged, "shape")))
	txt := strings.TrimSpace(strArg(merged, "text"))
	_, hasX2 := merged["x2"]
	_, hasY2 := merged["y2"]
	_, hasW := merged["w"]
	_, hasH := merged["h"]
	_, hasPts := merged["points"]

	if shape == "" {
		switch {
		case hasPts:
			shape = "polyline"
		case hasW || hasH:
			shape = "rect"
		case txt != "":
			shape = "label"
		case hasX2 && hasY2:
			shape = "line"
		default:
			shape = "circle"
		}
	}
	if shape == "ink" && hasPts {
		shape = "polyline"
	}

	cmdObj := map[string]any{
		"type": "computer." + strings.TrimPrefix(shape, "computer."),
	}
	color := cmp.Or(strings.TrimSpace(strArg(merged, "stroke")), strings.TrimSpace(strArg(merged, "color")), "red")
	cmdObj["stroke"] = color
	if fill := strings.TrimSpace(strArg(merged, "fill")); fill != "" {
		cmdObj["fill"] = fill
	}
	if lw := intArg(merged, "line_width", 0); lw > 0 {
		cmdObj["line_width"] = lw
	} else {
		cmdObj["line_width"] = 3
	}
	if txt != "" {
		cmdObj["text"] = txt
	}
	if hasPts {
		cmdObj["points"] = merged["points"]
	}
	_, hasX := merged["x"]
	_, hasY := merged["y"]
	if hasX && hasY {
		x := intArg(merged, "x", 0)
		y := intArg(merged, "y", 0)
		if (shape == "rect" || shape == "box" || shape == "rectangle") && (hasW || hasH) {
			w := max(4, intArg(merged, "w", 80))
			h := max(4, intArg(merged, "h", 40))
			cmdObj["x1"] = x
			cmdObj["y1"] = y
			cmdObj["x2"] = x + w
			cmdObj["y2"] = y + h
		} else if hasX2 && hasY2 {
			cmdObj["x1"] = x
			cmdObj["y1"] = y
			cmdObj["x2"] = intArg(merged, "x2", x)
			cmdObj["y2"] = intArg(merged, "y2", y)
		} else {
			cmdObj["x"] = x
			cmdObj["y"] = y
		}
	}
	if shape == "circle" {
		r := intArg(merged, "radius", 28)
		if r <= 0 {
			r = 28
		}
		cmdObj["radius"] = r
	}
	b, err := json.Marshal(cmdObj)
	if err != nil {
		return nil, err
	}
	return []json.RawMessage{b}, nil
}

func buildComputerTool(cfg *core.RuntimeConfig, auth *core.AuthService, byName map[string]ToolDef, getSkydive func() *skydive.Manager) ToolDef {
	checkSubsystemGuard := func(action string, merged map[string]any) error {
		if getSkydive == nil || androidBridgeURL() != "" {
			return nil
		}
		mgr := getSkydive()
		if mgr == nil {
			return nil
		}
		hands := computerHandsForAction(action)
		if hands == 0 && action != "ink" && action != "delegate" {
			return nil
		}
		yieldOnHuman := boolArg(merged, "yield_on_human", true)
		return mgr.CheckDirectGuard(hands, yieldOnHuman && hands != 0)
	}

	dispatch := func(action string, merged map[string]any, controlPin string, authCtx core.AuthContext) core.ToolResult {
		withPin := func(m map[string]any) map[string]any {
			if controlPin != "" {
				m["control_pin"] = controlPin
			}
			return m
		}
		callLegacy := func(name string, payload map[string]any) core.ToolResult {
			t, ok := byName[name]
			if !ok {
				return core.ErrorResult(fmt.Errorf("computer action %q is unavailable on platform %s", action, cfg.State().Platform))
			}
			return t.Handler(payload, authCtx)
		}
		requireDesktopSubsystem := func() (*skydive.Manager, error) {
			if getSkydive == nil {
				return nil, fmt.Errorf("skydive desktop subsystem is disabled or unavailable")
			}
			mgr := getSkydive()
			if mgr == nil {
				return nil, fmt.Errorf("skydive desktop subsystem is disabled (enable built-in plugin 'skydive')")
			}
			if macDesktopReaderOverride != nil && androidBridgeURL() == "" {
				if err := RequireMacDesktop(); err != nil {
					return nil, err
				}
			}
			return mgr, nil
		}

		if mode, ok := computerInspectActionMap[action]; ok {
			payload := make(map[string]any, len(merged)+1)
			for k, v := range merged {
				payload[k] = v
			}
			payload["mode"] = mode
			if _, hasApp := payload["appName"]; !hasApp {
				if app := strArg(merged, "app"); app != "" {
					payload["appName"] = app
				}
			}
			return callLegacy("desktop_inspect", payload)
		}

		if err := checkSubsystemGuard(action, merged); err != nil {
			return core.ErrorResult(err)
		}
		if hudTxt := strings.TrimSpace(strArg(merged, "hud_text")); hudTxt != "" && action != "hud" && getSkydive != nil {
			if auth.VerifyControlPin(authCtx, controlPin) == nil {
				if mgr := getSkydive(); mgr != nil {
					mgr.SetHUDModelReply(hudTxt, true)
				}
			}
		}

		resolveDesktopXY := func() (int, int) {
			rx := intArg(merged, "x", 0)
			ry := intArg(merged, "y", 0)
			cs := strings.ToLower(strings.TrimSpace(strArg(merged, "coord_space")))
			if (cs == "frame" || cs == "image" || cs == "normalized_1000" || cs == "norm1000" || cs == "normalized") && getSkydive != nil {
				if mgr := getSkydive(); mgr != nil {
					var sp *bool
					if _, hasS := merged["include_strip"]; hasS {
						v := boolArg(merged, "include_strip", false)
						sp = &v
					}
					d := uint32(max(0, intArg(merged, "display", 0)))
					mx, my, ok := mgr.MapPointToDesktop(d, sp, cs != "frame" && cs != "image", cs, float64(rx), float64(ry))
					if ok {
						return mx, my
					}
				}
			}
			return rx, ry
		}

		switch action {
		case "fast_ui":
			uiCtx := captureFastDesktopUIContext()
			var fgHWND int64
			_, _, _, _, aw, _, _ := extractWindowBoundsFromUI(uiCtx)
			if aw != nil {
				fgHWND = aw.HWND
			}
			uCtx, uCancel := context.WithTimeout(context.Background(), 900*time.Millisecond)
			uiaSnap := CaptureFastUIAWindow(uCtx, fgHWND, 72)
			uCancel()
			var recent []skydive.LocalReflexRecord
			if getSkydive != nil {
				if mgr := getSkydive(); mgr != nil {
					recent = mgr.DrainRecentLocalActions()
				}
			}
			out := map[string]any{
				"ok":        true,
				"action":    "fast_ui",
				"uiContext": uiCtx,
			}
			if dView := buildCompactDesktopView(uiCtx, uiaSnap, nil, recent); dView != nil {
				out["desktopView"] = dView
			}
			return core.JSONResult(out)

		case "click_element":
			if err := auth.VerifyControlPin(authCtx, controlPin); err != nil {
				return core.ErrorResult(err)
			}
			var mgr *skydive.Manager
			if getSkydive != nil {
				mgr = getSkydive()
			}
			return executeSemanticClickElement(cfg, mgr, callLegacy, withPin, merged)

		case "fill_element":
			if err := auth.VerifyControlPin(authCtx, controlPin); err != nil {
				return core.ErrorResult(err)
			}
			return executeSemanticFillElement(cfg, callLegacy, withPin, merged)

		case "focus_window":
			if err := auth.VerifyControlPin(authCtx, controlPin); err != nil {
				return core.ErrorResult(err)
			}
			var mgr *skydive.Manager
			if getSkydive != nil {
				mgr = getSkydive()
			}
			return executeSemanticFocusWindow(cfg, mgr, merged)

		case "close_window":
			if err := auth.VerifyControlPin(authCtx, controlPin); err != nil {
				return core.ErrorResult(err)
			}
			var mgr *skydive.Manager
			if getSkydive != nil {
				mgr = getSkydive()
			}
			return executeSemanticCloseWindow(cfg, mgr, merged)

		case "wait_until":
			return executeSemanticWaitUntil(merged)

		case "displays":
			mgr, err := requireDesktopSubsystem()
			if err != nil {
				return core.ErrorResult(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			topo := mgr.SubsystemTopology(ctx)
			return core.JSONResult(map[string]any{
				"ok":        true,
				"action":    "displays",
				"subsystem": "skydive",
				"topology":  topo,
			})

		case "wait_still":
			mgr, err := requireDesktopSubsystem()
			if err != nil {
				return core.ErrorResult(err)
			}
			wantCapture := boolArg(merged, "capture", false)
			if wantCapture && !cfg.State().AllowScreenshot {
				return core.ErrorResult(fmt.Errorf("screenshots are disabled (ALLOW_SCREENSHOT=0)"))
			}
			var stripPtr *bool
			if _, hasStrip := merged["include_strip"]; hasStrip {
				v := boolArg(merged, "include_strip", false)
				stripPtr = &v
			}
			disp := uint32(max(0, intArg(merged, "display", 0)))
			quietMs := intArg(merged, "still_quiet_ms", 80)
			timeoutMs := intArg(merged, "still_timeout_ms", 900)
			ctx, cancel := context.WithTimeout(context.Background(), time.Duration(max(timeoutMs, 500)+2000)*time.Millisecond)
			defer cancel()
			frame, err := mgr.CaptureStillFrame(ctx, skydive.CaptureFrameOptions{
				DisplayID:          disp,
				IncludeStrip:       stripPtr,
				NativeDesktopScale: intArg(merged, "maxWidth", 0) == 0,
				WaitStill:          true,
				Quiet:              time.Duration(max(quietMs, 20)) * time.Millisecond,
				Timeout:            time.Duration(max(timeoutMs, 100)) * time.Millisecond,
			})
			if err != nil {
				return core.ErrorResult(err)
			}
			if wantCapture {
				return formatComputerMediaResult(frame.MimeType, frame.ImageBase64, frame, merged, "")
			}
			return core.JSONResult(map[string]any{
				"ok":            true,
				"action":        "wait_still",
				"display":       frame.Display,
				"frameWidth":    frame.FrameWidth,
				"frameHeight":   frame.FrameHeight,
				"contentWidth":  frame.ContentWidth,
				"stripWidth":    frame.StripWidth,
				"waitedStillMs": frame.WaitedStillMs,
			})

		case "screenshot":
			if shouldUseSkydiveCapture(merged) {
				if mgr, err := requireDesktopSubsystem(); err == nil {
					if !cfg.State().AllowScreenshot {
						return core.ErrorResult(fmt.Errorf("screenshots are disabled (ALLOW_SCREENSHOT=0)"))
					}
					var stripPtr *bool
					if _, hasStrip := merged["include_strip"]; hasStrip {
						v := boolArg(merged, "include_strip", false)
						stripPtr = &v
					}
					disp := uint32(max(0, intArg(merged, "display", 0)))
					waitStill := boolArg(merged, "wait_still", true)
					quietMs := intArg(merged, "still_quiet_ms", 80)
					timeoutMs := intArg(merged, "still_timeout_ms", 900)
					ctx, cancel := context.WithTimeout(context.Background(), time.Duration(max(timeoutMs, 500)+2000)*time.Millisecond)
					defer cancel()
					frame, cerr := mgr.CaptureStillFrame(ctx, skydive.CaptureFrameOptions{
						DisplayID:          disp,
						IncludeStrip:       stripPtr,
						NativeDesktopScale: intArg(merged, "maxWidth", 0) == 0,
						WaitStill:          waitStill,
						Quiet:              time.Duration(max(quietMs, 20)) * time.Millisecond,
						Timeout:            time.Duration(max(timeoutMs, 100)) * time.Millisecond,
					})
					if cerr != nil {
						return core.ErrorResult(cerr)
					}
					savedPath := ""
					if rawSave := strings.TrimSpace(strArg(merged, "savePath")); rawSave != "" {
						if !cfg.State().AllowWrites {
							return core.ErrorResult(fmt.Errorf("writes are disabled (ALLOW_WRITES=0)"))
						}
						if err := auth.VerifyControlPin(authCtx, controlPin); err != nil {
							return core.ErrorResult(err)
						}
						target, perr := cfg.ResolveAllowedPath(rawSave, false, "write")
						if perr != nil {
							return core.ErrorResult(perr)
						}
						imgBytes, derr := base64.StdEncoding.DecodeString(frame.ImageBase64)
						if derr != nil {
							return core.ErrorResult(fmt.Errorf("decode captured frame: %w", derr))
						}
						if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
							return core.ErrorResult(err)
						}
						if err := os.WriteFile(target, imgBytes, 0o644); err != nil {
							return core.ErrorResult(err)
						}
						savedPath = target
					}
					return formatComputerMediaResult(frame.MimeType, frame.ImageBase64, frame, merged, savedPath)
				}
			}
			payload := make(map[string]any, len(merged))
			for k, v := range merged {
				payload[k] = v
			}
			return callLegacy("take_screenshot", payload)

		case "ink":
			if err := auth.VerifyControlPin(authCtx, controlPin); err != nil {
				return core.ErrorResult(err)
			}
			if !cfg.State().AllowGui {
				return core.ErrorResult(fmt.Errorf("GUI automation is disabled (ALLOW_GUI=0)"))
			}
			mgr, err := requireDesktopSubsystem()
			if err != nil {
				return core.ErrorResult(err)
			}
			rawCmds, err := buildErgonomicInkCommands(merged)
			if err != nil {
				return core.ErrorResult(err)
			}
			disp := uint32(max(0, intArg(merged, "display", 0)))
			coordSpace := strings.TrimSpace(strArg(merged, "coord_space"))
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			res, err := mgr.DrawInkInCoordSpace(ctx, rawCmds, disp, coordSpace)
			if err != nil {
				return core.ErrorResult(err)
			}
			return core.JSONResult(res)

		case "clear_ink":
			if err := auth.VerifyControlPin(authCtx, controlPin); err != nil {
				return core.ErrorResult(err)
			}
			mgr, err := requireDesktopSubsystem()
			if err != nil {
				return core.ErrorResult(err)
			}
			snap := mgr.ClearInk()
			return core.JSONResult(map[string]any{
				"ok":            true,
				"action":        "clear_ink",
				"showsDrawings": snap.ShowsDrawings,
			})

		case "drag", "scroll", "exec":
			if err := auth.VerifyControlPin(authCtx, controlPin); err != nil {
				return core.ErrorResult(err)
			}
			st := cfg.State()
			if !st.AllowGui {
				return core.ErrorResult(fmt.Errorf("GUI automation is disabled (ALLOW_GUI=0)"))
			}
			captureStill := boolArg(merged, "capture_still", false)
			if captureStill && !st.AllowScreenshot {
				return core.ErrorResult(fmt.Errorf("screenshots are disabled (ALLOW_SCREENSHOT=0)"))
			}
			mgr, err := requireDesktopSubsystem()
			if err != nil {
				return core.ErrorResult(err)
			}
			var rawCmds []json.RawMessage
			switch action {
			case "drag":
				_, hasX := merged["x"]
				_, hasY := merged["y"]
				_, hasX2 := merged["x2"]
				_, hasY2 := merged["y2"]
				if !hasX || !hasY || !hasX2 || !hasY2 {
					return core.ErrorResult(fmt.Errorf("x, y, x2, and y2 are required for action=drag"))
				}
				btn := cmp.Or(strings.TrimSpace(strArg(merged, "button")), "left")
				c1, _ := json.Marshal(map[string]any{"type": "computer.move", "x": intArg(merged, "x", 0), "y": intArg(merged, "y", 0)})
				c2, _ := json.Marshal(map[string]any{"type": "computer.drag", "x": intArg(merged, "x2", 0), "y": intArg(merged, "y2", 0), "button": btn})
				rawCmds = []json.RawMessage{c1, c2}
			case "scroll":
				dx := intArg(merged, "dx", 0)
				dy := intArg(merged, "dy", 0)
				if dx == 0 && dy == 0 {
					return core.ErrorResult(fmt.Errorf("dx or dy (non-zero) is required for action=scroll"))
				}
				cmdMap := map[string]any{"type": "computer.scroll", "dx": dx, "dy": dy}
				if _, hasX := merged["x"]; hasX {
					cmdMap["x"] = intArg(merged, "x", 0)
				}
				if _, hasY := merged["y"]; hasY {
					cmdMap["y"] = intArg(merged, "y", 0)
				}
				c1, _ := json.Marshal(cmdMap)
				rawCmds = []json.RawMessage{c1}
			case "exec":
				rawArr, ok := merged["commands"].([]any)
				if !ok || len(rawArr) == 0 || len(rawArr) > 32 {
					return core.ErrorResult(fmt.Errorf("commands must be an array of 1-32 Skydive computer.* command objects"))
				}
				rawCmds = make([]json.RawMessage, 0, len(rawArr))
				for i, item := range rawArr {
					b, merr := json.Marshal(item)
					if merr != nil {
						return core.ErrorResult(fmt.Errorf("commands[%d]: %w", i, merr))
					}
					rawCmds = append(rawCmds, b)
				}
			}
			speed, serr := parseSkydiveSpeed(strArg(merged, "speed"))
			if serr != nil {
				return core.ErrorResult(serr)
			}
			if speed == "" {
				speed = skydive.Fast
			}
			disp := uint32(max(0, intArg(merged, "display", 0)))
			yieldOnHuman := boolArg(merged, "yield_on_human", true)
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
				return formatComputerMediaResult(mime, imgB64, res, merged, "")
			}
			return core.JSONResult(res)

		case "delegate":
			if err := auth.VerifyControlPin(authCtx, controlPin); err != nil {
				return core.ErrorResult(err)
			}
			st := cfg.State()
			if !st.AllowGui {
				return core.ErrorResult(fmt.Errorf("GUI automation is disabled (ALLOW_GUI=0)"))
			}
			if !st.AllowScreenshot {
				return core.ErrorResult(fmt.Errorf("screenshots are disabled (ALLOW_SCREENSHOT=0)"))
			}
			mgr, err := requireDesktopSubsystem()
			if err != nil {
				return core.ErrorResult(err)
			}
			prompt := cmp.Or(strings.TrimSpace(strArg(merged, "prompt")), strings.TrimSpace(strArg(merged, "text")))
			if prompt == "" {
				return core.ErrorResult(fmt.Errorf("prompt is required for action=delegate (optional local VLM sub-loop)"))
			}
			speed, serr := parseSkydiveSpeed(strArg(merged, "speed"))
			if serr != nil {
				return core.ErrorResult(serr)
			}
			var folder string
			if rawFolder := strings.TrimSpace(strArg(merged, "folder")); rawFolder != "" {
				resolved, rerr := cfg.ResolveAllowedPath(rawFolder, true, "read")
				if rerr != nil {
					return core.ErrorResult(rerr)
				}
				folder = resolved
			}
			var dispPtr *uint32
			if _, hasDisp := merged["display"]; hasDisp {
				d := max(0, intArg(merged, "display", 0))
				u := uint32(d)
				dispPtr = &u
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			snap, err := mgr.Start(ctx, skydive.StartRequest{
				Prompt:       prompt,
				Model:        strArg(merged, "model"),
				Mode:         strArg(merged, "mode"),
				Speed:        speed,
				Display:      dispPtr,
				Instructions: strArg(merged, "instructions"),
				Folder:       folder,
				NewSession:   boolArg(merged, "new_session", false),
			})
			if err != nil {
				return core.ErrorResult(fmt.Errorf("local VLM sub-loop unavailable (%w); drive computer directly via action=screenshot (wait_still=true, include_strip=true) + click/drag/type/key/ink/exec", err))
			}
			if waitMs := intArg(merged, "wait_ms", 0); waitMs > 0 {
				if waitMs > maxComputerDelegateWaitMs {
					waitMs = maxComputerDelegateWaitMs
				}
				wctx, wcancel := context.WithTimeout(context.Background(), time.Duration(waitMs)*time.Millisecond)
				snap = mgr.Wait(wctx, snap.Seq, boolArg(merged, "wait_turn_done", true))
				wcancel()
			}
			return core.JSONResult(map[string]any{"ok": true, "action": "delegate", "skydive": snap})

		case "cua_act":
			payload := make(map[string]any, len(merged)+2)
			for k, v := range merged {
				payload[k] = v
			}
			if _, hasAct := payload["action"]; !hasAct {
				if tool := strArg(merged, "tool"); tool != "" {
					payload["action"] = tool
				}
			}
			if _, hasApp := payload["appName"]; !hasApp {
				if app := strArg(merged, "app"); app != "" {
					payload["appName"] = app
				}
			}
			return callLegacy("desktop_act", withPin(payload))

		case "cursor":
			if macDesktopReaderOverride != nil && androidBridgeURL() == "" {
				if err := RequireMacDesktop(); err != nil {
					return core.ErrorResult(err)
				}
			}
			return callLegacy("get_cursor_position", map[string]any{})

		case "open":
			if mgr := getSkydive(); mgr != nil && boolArg(merged, "yield_on_human", true) {
				mgr.WaitForActiveUserSpeech(900 * time.Millisecond)
			}
			payload := map[string]any{
				"target": cmp.Or(strArg(merged, "target"), strArg(merged, "app")),
			}
			if _, ok := merged["background"]; ok {
				payload["background"] = boolArg(merged, "background", false)
			}
			return callLegacy("open_target", withPin(payload))

		case "move":
			mx, my := resolveDesktopXY()
			if _, ok := byName["move_mouse"]; ok {
				return callLegacy("move_mouse", withPin(map[string]any{
					"x": mx,
					"y": my,
				}))
			}
			return callLegacy("desktop_act", withPin(map[string]any{
				"action": "move",
				"x":      mx,
				"y":      my,
			}))

		case "click", "right_click", "double_click", "middle_click":
			mx, my := resolveDesktopXY()
			if _, ok := byName["mouse_click"]; ok {
				btn := "left"
				clicks := 1
				switch action {
				case "right_click":
					btn = "right"
				case "double_click":
					clicks = 2
				case "middle_click":
					btn = "middle"
				}
				payload := map[string]any{
					"button": btn,
					"clicks": clicks,
				}
				if _, hasX := merged["x"]; hasX {
					payload["x"] = mx
				}
				if _, hasY := merged["y"]; hasY {
					payload["y"] = my
				}
				return callLegacy("mouse_click", withPin(payload))
			}
			payload := map[string]any{"action": action}
			if _, hasX := merged["x"]; hasX {
				payload["x"] = intArg(merged, "x", 0)
			}
			if _, hasY := merged["y"]; hasY {
				payload["y"] = intArg(merged, "y", 0)
			}
			return callLegacy("desktop_act", withPin(payload))

		case "type":
			if _, ok := byName["type_text"]; ok {
				payload := map[string]any{"text": strArg(merged, "text")}
				if app := strings.TrimSpace(cmp.Or(strArg(merged, "app"), strArg(merged, "target"))); app != "" {
					payload["app"] = app
				}
				if _, hasClr := merged["clear"]; hasClr {
					payload["clear"] = boolArg(merged, "clear", false)
				}
				if _, hasRC := merged["restoreClipboard"]; hasRC {
					payload["restoreClipboard"] = boolArg(merged, "restoreClipboard", true)
				}
				return callLegacy("type_text", withPin(payload))
			}
			return callLegacy("desktop_act", withPin(map[string]any{
				"action": "type_text",
				"text":   strArg(merged, "text"),
			}))

		case "key":
			keys := strSliceArg(merged, "keys")
			if len(keys) == 0 {
				if single := strings.TrimSpace(strArg(merged, "key")); single != "" {
					keys = []string{single}
				}
			}
			if len(keys) == 0 {
				return core.ErrorResult(fmt.Errorf("key or keys is required for action=key"))
			}
			if _, ok := byName["press_keys"]; ok {
				anyKeys := make([]any, len(keys))
				for i, k := range keys {
					anyKeys[i] = k
				}
				payload := map[string]any{"keys": anyKeys}
				if _, hasHold := merged["holdMs"]; hasHold {
					payload["holdMs"] = intArg(merged, "holdMs", 25)
				}
				return callLegacy("press_keys", withPin(payload))
			}
			return callLegacy("desktop_act", withPin(map[string]any{
				"action": "key",
				"key":    strings.Join(keys, "+"),
			}))

		case "wait":
			if err := auth.VerifyControlPin(authCtx, controlPin); err != nil {
				return core.ErrorResult(err)
			}
			ms := intArg(merged, "wait_ms", 200)
			if ms < 0 || ms > maxComputerWaitMs {
				return core.ErrorResult(fmt.Errorf("wait_ms must be between 0 and %d", maxComputerWaitMs))
			}
			if ms > 0 {
				time.Sleep(time.Duration(ms) * time.Millisecond)
			}
			return core.JSONResult(map[string]any{"ok": true, "action": "wait", "waitedMs": ms})

		case "listen":
			mgr, err := requireDesktopSubsystem()
			if err != nil {
				return core.ErrorResult(err)
			}
			preSpoken := strings.TrimSpace(strArg(merged, "speak_text"))
			return runDirectVoiceListenToolCall(cfg, auth, mgr, merged, controlPin, authCtx, preSpoken)

		case "voice":
			if err := auth.VerifyControlPin(authCtx, controlPin); err != nil {
				return core.ErrorResult(err)
			}
			mgr, err := requireDesktopSubsystem()
			if err != nil {
				return core.ErrorResult(err)
			}
			on := boolArg(merged, "voice", true)
			snap, err := mgr.SetDirectVoice(on)
			if err != nil {
				return core.ErrorResult(err)
			}
			return core.JSONResult(map[string]any{
				"ok":          true,
				"action":      "voice",
				"voice":       snap.Voice,
				"directVoice": snap.DirectVoice,
				"state":       snap.State,
				"modeHint":    snap.ModeHint,
				"micHealth":   snap.MicHealth,
				"voiceprint":  snap.Voiceprint,
				"audioGuard":  snap.AudioGuard,
			})

		case "mute":
			if err := auth.VerifyControlPin(authCtx, controlPin); err != nil {
				return core.ErrorResult(err)
			}
			mgr, err := requireDesktopSubsystem()
			if err != nil {
				return core.ErrorResult(err)
			}
			muted := boolArg(merged, "muted", true)
			snap, err := mgr.SetDirectMute(muted)
			if err != nil {
				return core.ErrorResult(err)
			}
			return core.JSONResult(map[string]any{
				"ok":     true,
				"action": "mute",
				"muted":  snap.Muted,
				"voice":  snap.Voice,
				"state":  snap.State,
			})

		case "speak":
			if err := auth.VerifyControlPin(authCtx, controlPin); err != nil {
				return core.ErrorResult(err)
			}
			mgr, err := requireDesktopSubsystem()
			if err != nil {
				return core.ErrorResult(err)
			}
			txt := cmp.Or(strings.TrimSpace(strArg(merged, "text")), strings.TrimSpace(strArg(merged, "prompt")))
			if txt == "" {
				return core.ErrorResult(fmt.Errorf("text is required for action=speak"))
			}
			if err := mgr.CheckDirectGuard(0, false); err != nil {
				return core.ErrorResult(err)
			}
			if cfg.State().SkydiveVoiceSpeak || boolArg(merged, "tts", false) {
				if err := mgr.SpeakDirectVoice(txt); err != nil {
					return core.ErrorResult(err)
				}
			} else {
				mgr.SetHUDModelReply(txt, true)
			}
			return core.JSONResult(map[string]any{
				"ok":     true,
				"action": "speak",
				"spoken": txt,
				"silent": !cfg.State().SkydiveVoiceSpeak && !boolArg(merged, "tts", false),
			})

		case "hush":
			if err := auth.VerifyControlPin(authCtx, controlPin); err != nil {
				return core.ErrorResult(err)
			}
			mgr, err := requireDesktopSubsystem()
			if err != nil {
				return core.ErrorResult(err)
			}
			mgr.HushDirectVoice()
			return core.JSONResult(map[string]any{"ok": true, "action": "hush"})

		case "hud":
			if err := auth.VerifyControlPin(authCtx, controlPin); err != nil {
				return core.ErrorResult(err)
			}
			mgr, err := requireDesktopSubsystem()
			if err != nil {
				return core.ErrorResult(err)
			}
			var upd skydive.HUDUpdate
			if rawReply, hasText := merged["text"]; hasText && rawReply != nil {
				txt := strArg(merged, "text")
				upd.Reply = &txt
			} else if hudTxt := strings.TrimSpace(strArg(merged, "hud_text")); hudTxt != "" {
				upd.Reply = &hudTxt
			} else if pr := strings.TrimSpace(strArg(merged, "prompt")); pr != "" {
				upd.Reply = &pr
			}
			if _, hasSt := merged["hud_status"]; hasSt {
				stTxt := strArg(merged, "hud_status")
				upd.Status = &stTxt
			}
			if _, hasVis := merged["hud_visible"]; hasVis {
				v := boolArg(merged, "hud_visible", true)
				upd.Visible = &v
			} else if upd.Reply != nil {
				v := true
				upd.Visible = &v
			}
			snap, err := mgr.SetHUD(upd)
			if err != nil {
				return core.ErrorResult(err)
			}
			return core.JSONResult(map[string]any{
				"ok":          true,
				"action":      "hud",
				"hud":         snap.HUD,
				"voice":       snap.Voice,
				"directVoice": snap.DirectVoice,
				"state":       snap.State,
			})

		default:
			return core.ErrorResult(fmt.Errorf("unsupported computer action %q", action))
		}
	}

	return ToolDef{
		Name:        "computer",
		Description: "Unified desktop/mobile computer-use tool powered by the Skydive subsystem (hybrid <300ms local reflex + high-accuracy semantic UIA execution): provides live <45ms Windows UIA element trees (desktopView with IDs e1..eN covering Chrome/Edge/Electron/WinUI3/WeChat/Win32), semantic self-verifying actions (click_element, fill_element, focus_window, close_window, wait_until), atomic batch steps[], active-window-prioritized OCR + 1:1 screenshots, transparent screen ink callouts (ink / clear_ink), and hybrid live voice listening (listen / voice / mute / hud).",
		Destructive: true,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action": map[string]any{
					"type": "string",
					"enum": []string{
						"windows", "list_apps", "window_state", "ui_tree", "fast_ui", "cua_tools", "cua_act",
						"displays", "screenshot", "wait_still", "wait_until", "cursor", "open",
						"click_element", "fill_element", "focus_window", "close_window",
						"listen", "speak", "hush", "voice", "mute", "hud",
						"click", "right_click", "double_click", "middle_click",
						"move", "drag", "scroll", "type", "key",
						"ink", "clear_ink", "exec", "delegate", "wait", "batch",
					},
				},
				"pid":                map[string]any{"type": "integer", "minimum": 1},
				"window_id":          map[string]any{"type": "integer", "minimum": 1},
				"app":                map[string]any{"type": "string", "minLength": 1},
				"target":             map[string]any{"type": "string", "minLength": 1},
				"title":              map[string]any{"type": "string", "minLength": 1},
				"element_id":         map[string]any{"type": "string", "description": "Short UIA element ID from desktopView.elements (e.g. 'e4') for zero-guess click_element or fill_element."},
				"query":              map[string]any{"type": "string", "description": "Semantic label/name query for click_element, fill_element, or wait_until."},
				"role":               map[string]any{"type": "string", "description": "Optional UIA role filter (button, edit, link, tab, menuitem, checkbox, combobox, listitem) for click_element, fill_element, or wait_until."},
				"press_enter":        map[string]any{"type": "boolean", "description": "Press Enter immediately after writing text in action=fill_element."},
				"timeout_ms":         map[string]any{"type": "integer", "minimum": 100, "maximum": maxComputerWaitMs, "description": "Wait timeout in ms for action=wait_until (default 4000)."},
				"launch":             map[string]any{"type": "boolean", "description": "Launch app if no matching window is open in action=focus_window (default true)."},
				"clicks":             map[string]any{"type": "integer", "minimum": 1, "maximum": 3, "description": "Click count (1 or 2) for action=click_element."},
				"local_reflex":       map[string]any{"type": "boolean", "description": "Optional legacy host-side regex command shortcut while waiting in listen/listen_next_ms (defaults to false so the MCP decision model owns all semantic decisions cleanly)."},
				"background":         map[string]any{"type": "boolean"},
				"x":                  map[string]any{"type": "integer"},
				"y":                  map[string]any{"type": "integer"},
				"x2":                 map[string]any{"type": "integer"},
				"y2":                 map[string]any{"type": "integer"},
				"dx":                 map[string]any{"type": "integer"},
				"dy":                 map[string]any{"type": "integer"},
				"w":                  map[string]any{"type": "integer"},
				"h":                  map[string]any{"type": "integer"},
				"radius":             map[string]any{"type": "integer"},
				"button":             map[string]any{"type": "string"},
				"coord_space":        map[string]any{"type": "string", "enum": []string{"desktop", "frame", "normalized_1000"}, "description": "Coordinate space for x/y mouse actions: 'desktop' (default, 1:1 with native single-display screenshot & uiContext), 'frame' (scaled multi-display/4K Skydive frame pixels), or 'normalized_1000' (0..1000 grid)."},
				"text":               map[string]any{"type": "string"},
				"clear":              map[string]any{"type": "boolean", "description": "Clear existing text in the target/active editor before typing (action=type)."},
				"keys":               map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"key":                map[string]any{"type": "string"},
				"holdMs":             map[string]any{"type": "integer"},
				"restoreClipboard":   map[string]any{"type": "boolean"},
				"tool":               map[string]any{"type": "string"},
				"wait_ms":            map[string]any{"type": "integer"},
				"includeImage":       map[string]any{"type": "boolean", "description": "Include native MCP image block in screenshot response (default true)."},
				"includeAudio":       map[string]any{"type": "boolean", "description": "Include native MCP audio/wav block in action=listen response (default true)."},
				"includeBase64":      map[string]any{"type": "boolean", "description": "Also include raw media dataBase64 in JSON metadata for text-only MCP channels (default false)."},
				"includeUiTree":      map[string]any{"type": "boolean", "description": "On Android, include visible interactive UI elements with bounding boxes and tap coordinates (default true)."},
				"include_ui_context": map[string]any{"type": "boolean", "description": "Bundle <2ms pure-Go Win32 foreground window, caret, and interactive control coordinates snapshot (auto-enabled on listen when ALLOW_GUI=1 and on capture_after)."},
				"maxWidth":           map[string]any{"type": "integer", "minimum": 320, "maximum": 4096, "description": "Optional max width in pixels to downscale the returned screenshot."},
				"savePath":           map[string]any{"type": "string", "description": "Optional path inside allowed roots to save the captured screenshot or spoken WAV."},
				"voice":              map[string]any{"type": "boolean", "description": "Enable or disable zero-config MCP direct voice listening (action=voice; no local VLM/API key required)."},
				"muted":              map[string]any{"type": "boolean", "description": "Mute or unmute microphone during active voice listening (action=mute)."},
				"after_seq":          map[string]any{"type": "integer", "minimum": 0, "description": "Return next spoken utterance after utteranceSeq (action=listen)."},
				"keep_listening":     map[string]any{"type": "boolean", "description": "Keep background VAD & voiceprint listener active across turns after action=listen (default true)."},
				"transcribe":         map[string]any{"type": "boolean", "description": "Optional host ASR transcription on action=listen (defaults to SKYDIVE_VOICE_TRANSCRIBE=false so audio-capable models like Gemini Web receive lossless 16 kHz audio/wav directly with 0ms ASR delay)."},
				"include_ocr":        map[string]any{"type": "boolean", "description": "Extract ~38ms local WinRT OCR visible text phrases with 1:1 desktop click coordinates into screenText (auto-enabled on text-only cloud MCP connectors)."},
				"tts":                map[string]any{"type": "boolean", "description": "Explicitly force audible host speaker TTS on action=speak (default false; Skydive acts silently like OpenAI Skydive unless SKYDIVE_VOICE_SPEAK=1 or tts=true)."},
				"silence_ms":         map[string]any{"type": "integer", "minimum": 120, "maximum": 3000, "description": "Optional trailing-silence threshold in ms before VAD commits a spoken utterance on action=listen (default adaptive 320-380ms)."},
				"speak_text":         map[string]any{"type": "string", "description": "Optional brief visual status note displayed silently on the Skydive floating bar (no speaker TTS unless SKYDIVE_VOICE_SPEAK=1 or tts=true)."},
				"capture_after":      map[string]any{"type": "boolean", "description": "Compound single-roundtrip post-action vision: capture settled desktop frame (and <2ms Win32 UI snapshot) immediately after executing action or batch steps[]."},
				"listen_next_ms":     map[string]any{"type": "integer", "minimum": 0, "maximum": maxComputerDelegateWaitMs, "description": "Compound single-roundtrip follow-up listening: wait up to listen_next_ms after the action for the user's next spoken reply and return [audio/wav, image/jpeg, metadata] in the same call."},
				"hud_text":           map[string]any{"type": "string", "description": "Optional model reply or live progress note to display in the desktop Skydive floating HUD window (usable on action=hud or piggybacked onto any computer action)."},
				"hud_visible":        map[string]any{"type": "boolean", "description": "Show or hide the desktop Skydive floating HUD window on action=hud."},
				"hud_status":         map[string]any{"type": "string", "description": "Optional short status subtitle for the desktop Skydive floating HUD header on action=hud."},
				"display":            map[string]any{"type": "integer", "minimum": 0, "description": "Target display ID (0 = auto multi-display with right-edge thumbnail strip)."},
				"include_strip":      map[string]any{"type": "boolean", "description": "Include Skydive's 128px right-edge multi-display thumbnail strip in screenshot/wait_still."},
				"wait_still":         map[string]any{"type": "boolean", "description": "Wait for desktop frame stillness (ignoring cursor blink & spinners) before returning screenshot."},
				"still_quiet_ms":     map[string]any{"type": "integer", "minimum": 20, "maximum": 5000},
				"still_timeout_ms":   map[string]any{"type": "integer", "minimum": 100, "maximum": maxComputerStillTimeoutMs},
				"capture":            map[string]any{"type": "boolean", "description": "Return settled screenshot image when action=wait_still."},
				"capture_still":      map[string]any{"type": "boolean", "description": "Capture settled Skydive frame immediately after drag/scroll/exec."},
				"shape":              map[string]any{"type": "string", "enum": []string{"circle", "rect", "line", "polyline", "label", "platter"}, "description": "Annotation shape for action=ink."},
				"points":             map[string]any{"type": "array", "description": "Array of [x,y] points for action=ink (polyline)."},
				"color":              map[string]any{"type": "string", "description": "Ink stroke color (e.g. red, #22c55e) for action=ink."},
				"fill":               map[string]any{"type": "string"},
				"line_width":         map[string]any{"type": "integer", "minimum": 1, "maximum": 32},
				"speed":              map[string]any{"type": "string", "enum": []string{"deliberate", "balanced", "fast"}},
				"yield_on_human":     map[string]any{"type": "boolean", "description": "Yield immediately if physical human mouse/keyboard activity is detected (default true)."},
				"commands":           map[string]any{"type": "array", "minItems": 1, "maxItems": 32, "items": map[string]any{"type": "object"}},
				"prompt":             map[string]any{"type": "string", "description": "Task prompt for optional local VLM sub-loop (action=delegate)."},
				"model":              map[string]any{"type": "string"},
				"mode":               map[string]any{"type": "string", "enum": []string{"auto", "direct", "live", "webrtc"}},
				"folder":             map[string]any{"type": "string"},
				"instructions":       map[string]any{"type": "string"},
				"new_session":        map[string]any{"type": "boolean"},
				"wait_turn_done":     map[string]any{"type": "boolean"},
				"arguments":          map[string]any{"type": "object"},
				"steps": map[string]any{
					"type":     "array",
					"minItems": 1,
					"maxItems": maxComputerBatchSteps,
					"items": map[string]any{
						"type":     "object",
						"required": []string{"action"},
					},
				},
				"actions": map[string]any{
					"type":     "array",
					"minItems": 1,
					"maxItems": maxComputerBatchSteps,
					"items": map[string]any{
						"type":     "object",
						"required": []string{"action"},
					},
				},
				"stopOnError": map[string]any{"type": "boolean"},
				"control_pin": map[string]any{"type": "string"},
			},
		},
		Handler: func(args map[string]any, authCtx core.AuthContext) core.ToolResult {
			action := strings.TrimSpace(strArg(args, "action"))
			rawSteps, hasSteps := ResolveComputerBatchSteps(args)
			if action == "" && hasSteps {
				action = "batch"
			}
			if action == "" {
				return core.ErrorResult(fmt.Errorf("action is required (or pass steps[]/actions[] for batch)"))
			}
			controlPin := strArg(args, "control_pin")

			topMerged, err := mergeComputerArgs(args)
			if err != nil {
				return core.ErrorResult(err)
			}
			if err := validateComputerMergedArgs(topMerged); err != nil {
				return core.ErrorResult(err)
			}

			if getSkydive != nil && !isReadOnlyComputerAction(action) {
				if mgr := getSkydive(); mgr != nil {
					mgr.TouchMCPBrainLease()
				}
			}

			speakText := strings.TrimSpace(strArg(topMerged, "speak_text"))
			if speakText != "" && action != "speak" {
				if err := auth.VerifyControlPin(authCtx, controlPin); err != nil {
					return core.ErrorResult(err)
				}
				if getSkydive == nil || getSkydive() == nil {
					return core.ErrorResult(fmt.Errorf("skydive desktop subsystem is disabled or unavailable"))
				}
				if boolArg(topMerged, "capture_after", false) && !cfg.State().AllowScreenshot {
					return core.ErrorResult(fmt.Errorf("screenshots are disabled (ALLOW_SCREENSHOT=0)"))
				}
				if err := getSkydive().CheckDirectGuard(0, false); err != nil {
					return core.ErrorResult(err)
				}
				if cfg.State().SkydiveVoiceSpeak || boolArg(topMerged, "tts", false) {
					if err := getSkydive().SpeakDirectVoice(speakText); err != nil {
						return core.ErrorResult(err)
					}
				} else {
					getSkydive().SetHUDModelReply(speakText, true)
				}
			} else if hudTxt := strings.TrimSpace(strArg(topMerged, "hud_text")); hudTxt != "" && action == "batch" && getSkydive != nil {
				if auth.VerifyControlPin(authCtx, controlPin) == nil {
					if mgr := getSkydive(); mgr != nil {
						mgr.SetHUDModelReply(hudTxt, true)
					}
				}
			}

			var stripPtr *bool
			if _, hasStrip := topMerged["include_strip"]; hasStrip {
				v := boolArg(topMerged, "include_strip", false)
				stripPtr = &v
			}
			topDisp := uint32(max(0, intArg(topMerged, "display", 0)))
			topNativeScale := intArg(topMerged, "maxWidth", 0) == 0
			if boolArg(topMerged, "capture_after", false) && cfg.State().AllowScreenshot && getSkydive != nil {
				if mgr := getSkydive(); mgr != nil {
					go mgr.PrewarmScreen(topDisp, stripPtr, topNativeScale)
				}
			}

			var baseRes core.ToolResult
			if action == "batch" {
				if !hasSteps || len(rawSteps) == 0 {
					return core.ErrorResult(fmt.Errorf("steps or actions array (1-%d items) is required for action=batch", maxComputerBatchSteps))
				}
				if len(rawSteps) > maxComputerBatchSteps {
					return core.ErrorResult(fmt.Errorf("batch supports at most %d steps (got %d)", maxComputerBatchSteps, len(rawSteps)))
				}
				stopOnError := boolArg(args, "stopOnError", true)
				topYieldSet := false
				topYieldVal := true
				if _, ok := args["yield_on_human"]; ok {
					topYieldSet = true
					topYieldVal = boolArg(args, "yield_on_human", true)
				}
				// Pre-validate every step before executing any action.
				parsedSteps := make([]struct {
					action string
					merged map[string]any
				}, len(rawSteps))
				for i, raw := range rawSteps {
					stepMap, ok := raw.(map[string]any)
					if !ok {
						return core.ErrorResult(fmt.Errorf("steps[%d] must be an object", i))
					}
					if _, nestedSteps := stepMap["steps"]; nestedSteps {
						return core.ErrorResult(fmt.Errorf("steps[%d]: nested steps are not allowed", i))
					}
					if _, nestedActions := stepMap["actions"]; nestedActions {
						return core.ErrorResult(fmt.Errorf("steps[%d]: nested actions are not allowed", i))
					}
					if _, nestedPin := stepMap["control_pin"]; nestedPin {
						return core.ErrorResult(fmt.Errorf("steps[%d]: control_pin must be set at top level", i))
					}
					stepAction := strings.TrimSpace(strArg(stepMap, "action"))
					if stepAction == "" || stepAction == "batch" {
						return core.ErrorResult(fmt.Errorf("steps[%d]: invalid action %q", i, stepAction))
					}
					if stepAction == "screenshot" && i != len(rawSteps)-1 {
						return core.ErrorResult(fmt.Errorf("steps[%d]: screenshot is only allowed as the final step", i))
					}
					merged, serr := mergeComputerArgs(stepMap)
					if serr != nil {
						return core.ErrorResult(fmt.Errorf("steps[%d]: %w", i, serr))
					}
					if topYieldSet {
						if _, hasStepYield := merged["yield_on_human"]; !hasStepYield {
							merged["yield_on_human"] = topYieldVal
						}
					}
					if serr := validateComputerMergedArgs(merged); serr != nil {
						return core.ErrorResult(fmt.Errorf("steps[%d]: %w", i, serr))
					}
					parsedSteps[i].action = stepAction
					parsedSteps[i].merged = merged
				}

				results := make([]map[string]any, 0, len(parsedSteps))
				var finalMedia []core.ContentItem
				succeeded := 0
				failed := 0
				for i, st := range parsedSteps {
					res := dispatch(st.action, st.merged, controlPin, authCtx)
					entry := map[string]any{
						"index":  i,
						"action": st.action,
						"ok":     !res.IsError,
					}
					if len(res.Content) > 0 {
						for _, blk := range res.Content {
							if blk.Type == "image" || blk.Type == "audio" {
								finalMedia = append(finalMedia, blk)
							} else if blk.Text != "" {
								entry["output"] = blk.Text
							}
						}
					}
					results = append(results, entry)
					if res.IsError {
						failed++
						if stopOnError {
							break
						}
					} else {
						succeeded++
					}
				}
				summary := core.JSONResult(map[string]any{
					"ok":        failed == 0,
					"batch":     true,
					"total":     len(parsedSteps),
					"executed":  len(results),
					"succeeded": succeeded,
					"failed":    failed,
					"results":   results,
				})
				if len(finalMedia) > 0 {
					summary.Content = append(finalMedia, summary.Content...)
				}
				baseRes = summary
			} else {
				baseRes = dispatch(action, topMerged, controlPin, authCtx)
			}

			if baseRes.IsError || action == "listen" || action == "fast_ui" {
				return baseRes
			}

			alreadyHasImage := false
			for _, blk := range baseRes.Content {
				if blk.Type == "image" && blk.Data != "" {
					alreadyHasImage = true
					break
				}
			}
			wantCaptureAfter := boolArg(topMerged, "capture_after", false) ||
				(!alreadyHasImage && action != "wait_still" && action != "screenshot" && boolArg(topMerged, "capture_still", false))
			wantUI := false
			if _, explicitUI := topMerged["include_ui_context"]; explicitUI {
				wantUI = boolArg(topMerged, "include_ui_context", false)
			} else if (wantCaptureAfter || (action == "screenshot" && authCtx.IsCloudTextBridge)) && cfg.State().AllowGui && androidBridgeURL() == "" {
				wantUI = true
			}
			listenNextMs := intArg(topMerged, "listen_next_ms", 0)

			if speakText == "" && !wantCaptureAfter && !wantUI && listenNextMs <= 0 {
				return enrichResultWithBridgeScreenText(baseRes, topMerged, authCtx)
			}
			if wantCaptureAfter && !cfg.State().AllowScreenshot {
				return core.ErrorResult(fmt.Errorf("screenshots are disabled (ALLOW_SCREENSHOT=0)"))
			}

			var mediaBlocks []core.ContentItem
			metaMap := map[string]any{}
			for _, blk := range baseRes.Content {
				if blk.Type == "image" || blk.Type == "audio" || blk.Type == "resource" {
					mediaBlocks = append(mediaBlocks, blk)
				} else if blk.Type == "text" && strings.TrimSpace(blk.Text) != "" {
					if json.Unmarshal([]byte(blk.Text), &metaMap) != nil {
						metaMap["output"] = blk.Text
					}
				}
			}
			if speakText != "" && action != "speak" {
				metaMap["spoken"] = speakText
			}

			var mgr *skydive.Manager
			if getSkydive != nil {
				mgr = getSkydive()
			}
			includeImage := boolArg(topMerged, "includeImage", true)
			capturePostFrame := func(waitForStill bool) {
				if mgr == nil {
					return
				}
				quietMs := max(20, intArg(topMerged, "still_quiet_ms", 60))
				timeoutMs := max(100, intArg(topMerged, "still_timeout_ms", 480))
				fctx, fcancel := context.WithTimeout(context.Background(), time.Duration(timeoutMs+2000)*time.Millisecond)
				frame, ferr := mgr.CaptureStillFrame(fctx, skydive.CaptureFrameOptions{
					DisplayID:          topDisp,
					IncludeStrip:       stripPtr,
					NativeDesktopScale: topNativeScale,
					WaitStill:          waitForStill,
					Quiet:              time.Duration(quietMs) * time.Millisecond,
					Timeout:            time.Duration(timeoutMs) * time.Millisecond,
				})
				fcancel()
				if ferr == nil && frame.ImageBase64 != "" {
					rawFrameB64 := frame.ImageBase64
					metaMap["frame"] = frame
					if includeImage {
						// Replace any earlier post-action image block if refreshed after listen_next_ms
						filtered := mediaBlocks[:0]
						for _, mb := range mediaBlocks {
							if mb.Type != "image" || alreadyHasImage {
								filtered = append(filtered, mb)
							}
						}
						mediaBlocks = append(filtered, core.ContentItem{
							Type:     "image",
							MimeType: frame.MimeType,
							Data:     rawFrameB64,
						})
					} else if ocrItems := extractBridgeScreenTextFromFrameBase64(rawFrameB64, frame.ScaleToDesktopX, frame.ScaleToDesktopY, frame.DesktopRect.X, frame.DesktopRect.Y, topMerged, authCtx); len(ocrItems) > 0 {
						metaMap["screenText"] = ocrItems
					}
				}
			}

			captureUIAndDesktopView := func(recentLocal []skydive.LocalReflexRecord) {
				uiCtx := captureFastDesktopUIContext()
				var fgHWND int64
				_, _, _, _, aw, _, _ := extractWindowBoundsFromUI(uiCtx)
				if aw != nil {
					fgHWND = aw.HWND
				}
				uCtx, uCancel := context.WithTimeout(context.Background(), 900*time.Millisecond)
				uiaSnap := CaptureFastUIAWindow(uCtx, fgHWND, 68)
				uCancel()
				hasUIA := uiaSnap != nil && uiaSnap.OK && len(uiaSnap.Elements) > 0
				if dView := buildCompactDesktopView(uiCtx, uiaSnap, nil, recentLocal); dView != nil {
					metaMap["desktopView"] = dView
				}
				if uiCtx != nil {
					if authCtx.IsCloudTextBridge {
						if !hasUIA {
							metaMap["uiContext"] = compactUIContextForCloudBridge(uiCtx, false)
						}
					} else {
						metaMap["uiContext"] = uiCtx
					}
				}
			}

			if wantCaptureAfter {
				capturePostFrame(boolArg(topMerged, "wait_still", true))
			}
			if wantUI {
				var drained []skydive.LocalReflexRecord
				if mgr != nil && listenNextMs <= 0 {
					drained = mgr.DrainRecentLocalActions()
				}
				captureUIAndDesktopView(drained)
			}

			if listenNextMs > 0 && mgr != nil {
				var trPtr *bool
				if _, hasTr := topMerged["transcribe"]; hasTr {
					v := boolArg(topMerged, "transcribe", false)
					trPtr = &v
				}
				var lrPtr *bool
				if _, hasLR := topMerged["local_reflex"]; hasLR {
					v := boolArg(topMerged, "local_reflex", false)
					lrPtr = &v
				} else {
					v := false
					lrPtr = &v
				}
				dur := time.Duration(listenNextMs) * time.Millisecond
				lctx, lcancel := context.WithTimeout(callParentContext(authCtx), dur+8*time.Second)
				lres, lerr := mgr.ListenDirectVoice(lctx, skydive.DirectListenOptions{
					AfterSeq:      int64(max(0, intArg(topMerged, "after_seq", 0))),
					Timeout:       dur,
					KeepListening: boolArg(topMerged, "keep_listening", true),
					Transcribe:    trPtr,
					SilenceMs:     max(0, intArg(topMerged, "silence_ms", 0)),
					LocalReflex:   lrPtr,
				})
				lcancel()
				if lerr == nil {
					metaMap["listenNext"] = lres
					metaMap["listening"] = lres.Listening
					metaMap["latestUtteranceSeq"] = lres.LatestSeq
					if lres.Heard && lres.Utterance != nil {
						metaMap["utteranceSeq"] = lres.Utterance.Seq
						metaMap["audioPrimary"] = lres.AudioPrimary
						if lres.AudioPrimary {
							metaMap["audioHint"] = buildAudioFirstHint(lres.Utterance.Seq, lres.Listening)
						}
						if boolArg(topMerged, "includeAudio", true) && len(lres.Utterance.WAVBytes) > 44 {
							wavB64 := base64.StdEncoding.EncodeToString(lres.Utterance.WAVBytes)
							mediaBlocks = append([]core.ContentItem{{
								Type:     "audio",
								MimeType: "audio/wav",
								Data:     wavB64,
							}}, mediaBlocks...)
						}
						// Refresh instant warm frame & UIA desktopView right at utterance end so model sees current screen
						autoSnap := wantCaptureAfter || (cfg.State().AllowGui && cfg.State().AllowScreenshot && androidBridgeURL() == "" && boolArg(topMerged, "capture_after", true))
						if autoSnap {
							capturePostFrame(false)
						}
						if wantUI || (cfg.State().AllowGui && androidBridgeURL() == "" && boolArg(topMerged, "include_ui_context", true)) {
							captureUIAndDesktopView(lres.RecentLocalActions)
						}
					} else if lres.KeepListeningRequired {
						metaMap["keepListeningRequired"] = true
						metaMap["nextAction"] = lres.NextAction
					}
				}
			}

			if len(mediaBlocks) == 0 {
				return core.JSONResult(metaMap)
			}
			metaBytes, _ := json.Marshal(metaMap)
			items := make([]core.ContentItem, 0, len(mediaBlocks)+1)
			items = append(items, mediaBlocks...)
			items = append(items, core.ContentItem{
				Type: "text",
				Text: string(metaBytes),
			})
			return enrichResultWithBridgeScreenText(core.ToolResult{Content: items}, topMerged, authCtx)
		},
	}
}
