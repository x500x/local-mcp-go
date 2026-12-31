package skydive

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type semanticTarget struct {
	usePlugin       bool
	baseURL         string
	apiKey          string
	account         string
	model           string
	vision          bool
	tools           bool
	reasoningEffort string // "none", "low", or ""
}

type semanticDiscoveryCache struct {
	at     time.Time
	key    string
	target semanticTarget
	ok     bool
}

// IsSemanticTaskActive reports lock-freely whether an in-place Tier-2 Ghostwriter or Vision-Action task is running.
func (m *Manager) IsSemanticTaskActive() bool {
	return m != nil && m.semanticActive.Load()
}

// CancelActiveSemanticTask immediately aborts any in-flight Tier-2 streaming write or vision-action loop.
func (m *Manager) CancelActiveSemanticTask() bool {
	if m == nil {
		return false
	}
	m.semanticMu.Lock()
	cancel := m.semanticCancel
	m.semanticCancel = nil
	wasActive := m.semanticActive.Swap(false)
	m.semanticMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if wasActive {
		m.mu.Lock()
		if strings.HasPrefix(m.hudCustomStatus, "✦") {
			m.hudCustomStatus = ""
		}
		m.notifyLocked()
		m.mu.Unlock()
		m.syncHUD(false)
		m.record.Add("Skydive in-place semantic task canceled")
	}
	return wasActive
}

// WaitForActiveUserSpeech yields briefly when an external MCP tool call arrives while the user is mid-sentence
// on the live local microphone, preventing dual-brain window focus collisions.
func (m *Manager) WaitForActiveUserSpeech(maxWait time.Duration) {
	if m == nil || maxWait <= 0 {
		return
	}
	deadline := time.Now().Add(min(maxWait, 1200*time.Millisecond))
	for time.Now().Before(deadline) {
		m.mu.Lock()
		speakingNow := m.directVoice && !m.directMuted &&
			(m.livePartial != "" || (!m.lastSpeechActivityAt.IsZero() && time.Since(m.lastSpeechActivityAt) < 460*time.Millisecond))
		m.mu.Unlock()
		if !speakingNow {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func (m *Manager) noteOpenedApp(label string) {
	if m == nil || strings.TrimSpace(label) == "" {
		return
	}
	m.semanticMu.Lock()
	m.lastOpenedApp = strings.TrimSpace(label)
	m.lastOpenedAt = time.Now()
	m.semanticMu.Unlock()
}

func (m *Manager) recentOpenedApp(maxAge time.Duration) string {
	if m == nil {
		return ""
	}
	m.semanticMu.Lock()
	app := m.lastOpenedApp
	at := m.lastOpenedAt
	m.semanticMu.Unlock()
	if app == "" || at.IsZero() || time.Since(at) > maxAge {
		return ""
	}
	return app
}

func (m *Manager) resolveFastSemanticTarget(ctx context.Context) (semanticTarget, bool) {
	if m == nil {
		return semanticTarget{}, false
	}
	cfg := m.currentSettings()
	baseURL := cmp.Or(strings.TrimSpace(cfg.BaseURL), DefaultMagpieGateway)
	apiKey := strings.TrimSpace(cfg.APIKey)
	account := strings.TrimSpace(cfg.Account)
	wantModel := strings.TrimSpace(cfg.Model)
	cacheKey := strings.Join([]string{baseURL, apiKey, account, wantModel}, "|")

	m.semanticMu.Lock()
	if !m.semanticCache.at.IsZero() && m.semanticCache.key == cacheKey && time.Since(m.semanticCache.at) < 20*time.Second {
		t := m.semanticCache.target
		ok := m.semanticCache.ok
		m.semanticMu.Unlock()
		return t, ok
	}
	m.semanticMu.Unlock()

	storeResult := func(t semanticTarget, ok bool) (semanticTarget, bool) {
		m.semanticMu.Lock()
		m.semanticCache = semanticDiscoveryCache{at: time.Now(), key: cacheKey, target: t, ok: ok}
		m.semanticMu.Unlock()
		m.semanticEndpointReady.Store(ok)
		return t, ok
	}

	pgw := m.pluginGateway()
	if wantModel != "" {
		if pgw != nil && pgw.ServesModel(wantModel) {
			return storeResult(semanticTarget{
				usePlugin: true,
				account:   account,
				model:     wantModel,
				vision:    true,
				tools:     true,
			}, true)
		}
		return storeResult(semanticTarget{
			baseURL: baseURL,
			apiKey:  apiKey,
			account: account,
			model:   wantModel,
			vision:  true,
			tools:   true,
		}, true)
	}

	if pgw != nil {
		if pModels, _ := pgw.Models(ctx, false); len(pModels) > 0 {
			bestScore := -1
			var best PluginModelInfo
			for _, pm := range pModels {
				if pm.Kind != "chat" {
					continue
				}
				sc := 1
				if pm.Vision || looksLikeVisionModel(pm.ID) {
					sc += 3
				}
				if pm.Tools {
					sc += 2
				}
				if strings.Contains(strings.ToLower(pm.ID), "flash") {
					sc += 2
				}
				if sc > bestScore {
					bestScore = sc
					best = pm
				}
			}
			if bestScore >= 0 && best.ID != "" {
				return storeResult(semanticTarget{
					usePlugin: true,
					account:   account,
					model:     best.ID,
					vision:    best.Vision || looksLikeVisionModel(best.ID),
					tools:     best.Tools,
				}, true)
			}
		}
	}

	v1 := normalizeV1BaseURL(baseURL)
	pctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, v1+"/models", nil)
	if err != nil {
		return storeResult(semanticTarget{}, false)
	}
	effKey := apiKey
	if effKey == "" && strings.Contains(v1, "127.0.0.1:3425") {
		effKey = "magpie"
	}
	if effKey != "" {
		req.Header.Set("Authorization", "Bearer "+effKey)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return storeResult(semanticTarget{}, false)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return storeResult(semanticTarget{}, false)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return storeResult(semanticTarget{}, false)
	}

	var parsed struct {
		Data []struct {
			ID              string   `json:"id"`
			Free            bool     `json:"free"`
			ToolCall        *bool    `json:"tool_call"`
			ReasoningLevels []string `json:"reasoning_levels"`
			NativeEndpoints []string `json:"native_endpoints"`
			Modalities      struct {
				Input []string `json:"input"`
			} `json:"modalities"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &parsed) != nil || len(parsed.Data) == 0 {
		return storeResult(semanticTarget{}, false)
	}

	bestScore := -1
	var chosen semanticTarget
	for _, item := range parsed.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" || strings.HasPrefix(id, "sd-") || IsLiveRealtimeModel(id) {
			continue
		}
		low := strings.ToLower(id)
		for _, skip := range []string{"whisper", "transcribe", "tts", "embed", "rerank", "bge-"} {
			if strings.Contains(low, skip) {
				id = ""
				break
			}
		}
		if id == "" {
			continue
		}
		if len(item.NativeEndpoints) > 0 && !slices.Contains(item.NativeEndpoints, "/v1/chat/completions") {
			continue
		}
		hasTools := item.ToolCall == nil || *item.ToolCall
		hasVision := slices.Contains(item.Modalities.Input, "image") || (len(item.Modalities.Input) == 0 && looksLikeVisionModel(id))
		effort := ""
		if slices.Contains(item.ReasoningLevels, "none") {
			effort = "none"
		} else if slices.Contains(item.ReasoningLevels, "low") {
			effort = "low"
		}

		sc := 0
		if hasTools {
			sc += 5
		}
		if hasVision {
			sc += 4
		}
		if effort == "none" {
			sc += 4 // ~700ms TTFT with zero reasoning stall
		} else if effort == "low" {
			sc += 2
		}
		if strings.Contains(low, "flash") || strings.Contains(low, "efficient") {
			sc += 2
		}
		if strings.HasPrefix(low, "workbuddy/") || strings.HasPrefix(low, "auto/") {
			sc += 2
		}
		if item.Free {
			sc += 1
		}
		if sc > bestScore {
			bestScore = sc
			chosen = semanticTarget{
				baseURL:         baseURL,
				apiKey:          effKey,
				account:         account,
				model:           id,
				vision:          hasVision,
				tools:           hasTools,
				reasoningEffort: effort,
			}
		}
	}
	if bestScore < 0 || chosen.model == "" {
		return storeResult(semanticTarget{}, false)
	}
	return storeResult(chosen, true)
}

func isCasualSideChatter(clean string) bool {
	s := strings.TrimSpace(clean)
	if utf8.RuneCountInString(s) <= 1 {
		return true
	}
	for _, chatter := range []string{
		"有在听吗", "听得到吗", "能听到吗", "我没说", "你在瞎理解", "瞎理解什么",
		"什么鬼", "搞错了", "弄错了", "喂喂", "测试麦克风",
	} {
		if strings.Contains(s, chatter) {
			return true
		}
	}
	coreNorm := stripPunctAndSpace(trimCommandPolitePrefix(s))
	switch coreNorm {
	case "", "试一下", "是一下", "我们是一下", "我们先是一下", "先是一下", "试试", "试试看", "看一看",
		"好的", "好吧", "行吧", "可以", "嗯", "嗯嗯", "哦", "哦哦", "知道了", "没事", "没关系":
		return true
	}
	return false
}

func isEditorWindow(w *ReflexWindow) bool {
	if w == nil {
		return false
	}
	cls := strings.ToLower(w.ClassName)
	proc := strings.ToLower(w.Process)
	title := strings.ToLower(w.Title)
	for _, kw := range []string{
		"notepad", "记事本", "typora", "zed", "pebrel", "code", "cursor", "windsurf",
		"winword", "word", "sublime", "notepad++", "obsidian", "feishu", "lark", "dingtalk",
	} {
		if strings.Contains(cls, kw) || strings.Contains(proc, kw) || strings.Contains(title, kw) {
			return true
		}
	}
	return false
}

func isEditableControl(c *ReflexControl) bool {
	if c == nil {
		return false
	}
	role := strings.ToLower(c.Role)
	cls := strings.ToLower(c.ClassName)
	for _, kw := range []string{"textbox", "edit", "richedit", "document", "scintilla"} {
		if strings.Contains(role, kw) || strings.Contains(cls, kw) {
			return true
		}
	}
	return false
}

func hasGhostwriteVerb(low string) bool {
	for _, kw := range []string{
		"写点", "写一段", "写一篇", "写首", "写一首", "写个", "写一个", "写封", "写一封", "写两", "写几",
		"写篇", "写部", "写本", "写小说", "写故事", "写诗", "写文章",
		"随便写", "帮我写", "往里面写", "在里面写", "在这里写", "里面写",
		"编一个", "编一段", "来一段", "生成一段", "创作", "起草", "续写", "接着写", "继续写", "接着往下写",
	} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func extractExplicitEditorTarget(low string) string {
	switch {
	case strings.Contains(low, "记事本") || strings.Contains(low, "记实本") || strings.Contains(low, "计事本") || strings.Contains(low, "notepad"):
		return "记事本"
	case strings.Contains(low, "typora"):
		return "typora"
	default:
		return ""
	}
}

func isGhostwriteIntoEditorIntent(clean string) bool {
	low := strings.ToLower(strings.TrimSpace(clean))
	if !hasGhostwriteVerb(low) {
		return false
	}
	// Allow compound editor+write commands like "打开记事本写个小说" / "启动记事本随便写篇小说" directly in Ghostwriter,
	// while still routing non-editor navigation commands ("打开浏览器搜索...", "关闭...") to the multi-op vision agent.
	for _, nav := range []string{"搜索", "关闭", "关掉", "点击"} {
		if strings.HasPrefix(low, nav) {
			return false
		}
	}
	if strings.HasPrefix(low, "打开") || strings.HasPrefix(low, "启动") {
		return extractExplicitEditorTarget(low) != ""
	}
	return true
}

// ExecuteInPlaceSemanticTask runs an open-ended spoken or HUD-typed desktop instruction (such as "往里面随便写点小说",
// "把刚才打开的计算器关掉", or "打开记事本写首诗") in the background WITHOUT tearing down directVoice or Streaming Zipformer.
func (m *Manager) ExecuteInPlaceSemanticTask(rawInstruction string) {
	if m == nil {
		return
	}
	clean := strings.TrimSpace(rawInstruction)
	if clean == "" {
		return
	}
	if isCasualSideChatter(clean) {
		m.mu.Lock()
		m.hudCustomStatus = "正在倾听…"
		stamp := m.hudCustomStatus
		m.notifyLocked()
		m.mu.Unlock()
		m.syncHUD(false)
		time.AfterFunc(1500*time.Millisecond, func() {
			m.mu.Lock()
			if m.hudCustomStatus == stamp {
				m.hudCustomStatus = ""
			}
			m.mu.Unlock()
			m.syncHUD(false)
		})
		return
	}

	m.mu.Lock()
	if m.hasActiveMCPBrainLeaseLocked() {
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()

	// Cancel any prior in-flight Tier-2 semantic task before starting the new instruction.
	m.CancelActiveSemanticTask()

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	m.semanticMu.Lock()
	m.semanticCancel = cancel
	m.semanticActive.Store(true)
	m.semanticWG.Add(1)
	m.semanticMu.Unlock()

	m.mu.Lock()
	m.hudCustomStatus = "✦ 正在理解并执行…"
	m.hudReply = ""
	m.notifyLocked()
	m.mu.Unlock()
	m.syncHUD(false)

	go func() {
		defer func() {
			cancel()
			m.semanticMu.Lock()
			if m.semanticActive.Load() {
				m.semanticActive.Store(false)
				m.semanticCancel = nil
			}
			m.semanticMu.Unlock()
			m.mu.Lock()
			if strings.HasPrefix(m.hudCustomStatus, "✦") {
				m.hudCustomStatus = ""
			}
			m.notifyLocked()
			m.mu.Unlock()
			m.syncHUD(false)
			m.semanticWG.Done()
		}()

		target, ok := m.resolveFastSemanticTarget(ctx)
		if !ok {
			if ctx.Err() != nil {
				return
			}
			m.mu.Lock()
			leased := m.hasActiveMCPBrainLeaseLocked()
			m.mu.Unlock()
			if !leased {
				m.SetHUDModelReply("未检测到可用大模型（请在 /admin 登录内置插件或开启本地 Magpie 网关）", false)
			}
			return
		}

		ui, _ := m.getPerceptionSnapshot(ctx, false)
		if isGhostwriteIntoEditorIntent(clean) {
			if err := m.runStreamingGhostwriter(ctx, target, clean, ui); err != nil && !errors.Is(err, context.Canceled) {
				m.record.Add("Skydive ghostwriter error: %v", err)
				m.SetHUDModelReply("写入中断："+err.Error(), false)
			}
			return
		}

		if err := m.runInPlaceVisionAgent(ctx, target, clean); err != nil && !errors.Is(err, context.Canceled) {
			m.record.Add("Skydive semantic agent error: %v", err)
			m.SetHUDModelReply("执行失败："+err.Error(), false)
		}
	}()
}

func isLiveDesktopHost(h Host) bool {
	return isNativeDesktopHost(h)
}

func (m *Manager) ensureEditorFocusedForGhostwrite(ctx context.Context, clean string, ui ReflexUISnapshot) (string, uintptr, ReflexUISnapshot, error) {
	m.mu.Lock()
	_ = m.ensureEngineLocked()
	host := m.host
	m.mu.Unlock()
	if host == nil {
		return "", 0, ui, errors.New("desktop host unavailable")
	}
	liveHost := isLiveDesktopHost(host)

	low := strings.ToLower(clean)
	wantWin := extractExplicitEditorTarget(low)
	if wantWin == "" && !isEditorWindow(ui.ActiveWindow) && !isEditableControl(ui.FocusedControl) {
		if recent := m.recentOpenedApp(45 * time.Second); recent != "" {
			wantWin = recent
		} else {
			for _, w := range ui.TopWindows {
				wCopy := w
				if isEditorWindow(&wCopy) {
					wantWin = cmp.Or(w.Title, w.Process)
					break
				}
			}
		}
	}

	var targetHWND uintptr
	if wantWin != "" && liveHost {
		needFocusOrLaunch := !isEditorWindow(ui.ActiveWindow) ||
			(wantWin == "记事本" && (ui.ActiveWindow == nil || !strings.Contains(strings.ToLower(ui.ActiveWindow.Process), "notepad"))) ||
			strings.HasPrefix(low, "打开") || strings.HasPrefix(low, "启动")
		if needFocusOrLaunch {
			if h, lbl, ok := FocusOrLaunchWindow(wantWin); ok && h != 0 {
				targetHWND = h
				m.noteOpenedApp(cmp.Or(lbl, wantWin))
				time.Sleep(60 * time.Millisecond)
				ui, _ = m.getPerceptionSnapshot(ctx, false)
			} else if _, ok := reflexActivateMatchingWindow(ui.TopWindows, wantWin); ok {
				time.Sleep(80 * time.Millisecond)
				ui, _ = m.getPerceptionSnapshot(ctx, false)
			}
		}
	}
	if targetHWND == 0 && liveHost && ui.ActiveWindow != nil && ui.ActiveWindow.HWND != 0 {
		targetHWND = uintptr(ui.ActiveWindow.HWND)
	}

	// Click editable child area with a 25ms hold if window is active without a native UTF-16 edit control focused yet.
	if !isEditableControl(ui.FocusedControl) {
		for _, c := range ui.Controls {
			cCopy := c
			if c.Enabled && c.Bounds.Width > 40 && c.Bounds.Height > 24 && isEditableControl(&cCopy) {
				if m.CheckDirectGuard(OnMouse, true) == nil {
					cx := max(c.Bounds.X+24, min(c.Bounds.ClickX, c.Bounds.X+160))
					cy := max(c.Bounds.Y+24, min(c.Bounds.ClickY, c.Bounds.Y+120))
					_ = host.Move(float64(cx), float64(cy), "", 0)
					_ = host.Button("left", true, float64(cx), float64(cy), 1, 0)
					time.Sleep(25 * time.Millisecond)
					_ = host.Button("left", false, float64(cx), float64(cy), 1, 0)
					time.Sleep(35 * time.Millisecond)
					ui, _ = m.getPerceptionSnapshot(ctx, false)
				}
				break
			}
		}
	}

	winName := "当前编辑器"
	if ui.ActiveWindow != nil && strings.TrimSpace(ui.ActiveWindow.Title) != "" {
		winName = ui.ActiveWindow.Title
	}
	return winName, targetHWND, ui, nil
}

func (m *Manager) typeMultilineTextLive(ctx context.Context, text string) error {
	if text == "" {
		return nil
	}
	m.mu.Lock()
	_ = m.ensureEngineLocked()
	host := m.host
	m.mu.Unlock()
	if host == nil {
		return errors.New("desktop host unavailable")
	}

	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	parts := strings.Split(normalized, "\n")
	for i, part := range parts {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := m.CheckDirectGuard(OnKeys, true); err != nil {
			return err
		}
		if part != "" {
			// Slice long lines into 24-rune bursts so spoken "停" or physical mouse movement interrupts instantaneously.
			rs := []rune(part)
			for off := 0; off < len(rs); off += 24 {
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := m.CheckDirectGuard(OnKeys, true); err != nil {
					return err
				}
				end := min(off+24, len(rs))
				if err := host.Type(string(rs[off:end])); err != nil {
					return err
				}
			}
		}
		if i < len(parts)-1 {
			if err := host.Press(reflexKey("return"), 0, ""); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *Manager) runStreamingGhostwriter(ctx context.Context, target semanticTarget, instruction string, ui ReflexUISnapshot) error {
	started := time.Now()
	winName, winHWND, liveUI, err := m.ensureEditorFocusedForGhostwrite(ctx, instruction, ui)
	if err != nil {
		return err
	}

	m.semanticMu.Lock()
	prevExcerpt := m.lastGhostwriteText
	m.semanticMu.Unlock()

	isContinuation := false
	for _, kw := range []string{"继续", "接着", "续写", "追加", "后面加", "补充"} {
		if strings.Contains(instruction, kw) {
			isContinuation = true
			break
		}
	}
	isReplace := false
	for _, kw := range []string{"换", "重写", "重新", "改写", "重来", "清空", "删掉", "覆盖", "别的"} {
		if strings.Contains(instruction, kw) {
			isReplace = true
			break
		}
	}

	existingLen := 0
	if liveUI.FocusedControl != nil && liveUI.FocusedControl.TextLength > 0 {
		existingLen = liveUI.FocusedControl.TextLength
	} else {
		for _, c := range liveUI.Controls {
			cCopy := c
			if isEditableControl(&cCopy) && c.TextLength > 0 {
				existingLen = c.TextLength
				break
			}
		}
	}
	isNotepadTarget := (liveUI.ActiveWindow != nil && (strings.Contains(strings.ToLower(liveUI.ActiveWindow.Process), "notepad") || strings.EqualFold(liveUI.ActiveWindow.ClassName, "Notepad"))) ||
		strings.Contains(strings.ToLower(winName), "notepad") || strings.Contains(winName, "记事本")
	hasDirtyScratchTab := strings.HasPrefix(strings.TrimSpace(winName), "*") || isNotepadTarget
	shouldClear := !isContinuation && (isReplace || isNotepadTarget || prevExcerpt != "" || hasDirtyScratchTab)

	useDirectEdit := false
	if m.CheckDirectGuard(OnKeys, true) == nil {
		m.mu.Lock()
		host := m.host
		m.mu.Unlock()
		liveHost := isLiveDesktopHost(host)
		if shouldClear {
			if liveHost && winHWND != 0 {
				if _, ok := DirectWriteWindowEdit(winHWND, "", true, false); ok {
					useDirectEdit = true
				}
			}
			if !useDirectEdit && (existingLen > 0 || hasDirtyScratchTab || isReplace) && host != nil {
				_ = host.Press(reflexKey("a"), ModControl, "")
				time.Sleep(25 * time.Millisecond)
				_ = host.Press(reflexKey("backspace"), 0, "")
				time.Sleep(25 * time.Millisecond)
			}
		} else if existingLen > 0 {
			sep := "\n"
			if !isContinuation {
				sep = "\n\n"
			}
			if liveHost && winHWND != 0 {
				if _, ok := DirectWriteWindowEdit(winHWND, sep, false, true); ok {
					useDirectEdit = true
				}
			}
			if !useDirectEdit && host != nil {
				_ = host.Press(reflexKey("end"), ModControl, "")
				time.Sleep(15 * time.Millisecond)
				_ = host.Press(reflexKey("return"), 0, "")
				if !isContinuation {
					_ = host.Press(reflexKey("return"), 0, "")
				}
			}
		} else if liveHost && winHWND != 0 {
			if _, ok := DirectWriteWindowEdit(winHWND, "", false, true); ok {
				useDirectEdit = true
			}
		}
	}

	sysPrompt := fmt.Sprintf("你是桌面实时代笔助手，正在向用户的「%s」窗口直接打字写入内容。请严格遵守：1) 直接输出要写入的正文或代码本身，严禁输出“好的”、“没问题”、“以下是为您写的”等任何开场白、结尾说明或 Markdown ``` 围栏；2) 段落间用单个换行分隔，语言生动自然；3) 若用户说“随便写点小说”等开放指令，直接创作一段 180~280 字画面感极强的精彩小说片段。", winName)
	userMsg := instruction
	if prevExcerpt != "" && isContinuation {
		userMsg = "前文结尾如下：\n" + prevExcerpt + "\n\n请紧接前文自然续写（不要重复前文）：" + instruction
	}

	m.mu.Lock()
	m.hudCustomStatus = "✦ 正在写入: " + truncateRunes(instruction, 16) + "（说“停”可中止）"
	m.notifyLocked()
	m.mu.Unlock()
	m.syncHUD(false)

	var fullBuf strings.Builder
	var pending strings.Builder
	typedRunes := 0
	fenceStripped := false

	flushPending := func(force bool) error {
		if pending.Len() == 0 {
			return nil
		}
		s := pending.String()
		if !fenceStripped {
			if !force && utf8.RuneCountInString(s) < 8 && strings.HasPrefix(strings.TrimLeft(s, " \t\n"), "`") {
				return nil
			}
			fenceStripped = true
			trimmed := strings.TrimLeft(s, " \t")
			if strings.HasPrefix(trimmed, "```") {
				if nl := strings.IndexByte(trimmed, '\n'); nl >= 0 {
					s = trimmed[nl+1:]
				} else if force {
					s = ""
				} else {
					return nil
				}
			}
		}
		if force {
			s = strings.TrimSuffix(strings.TrimRight(s, " \t"), "```")
		}
		if !force && utf8.RuneCountInString(s) < 12 && !strings.ContainsAny(s, "，。！？；\n") {
			return nil
		}
		pending.Reset()
		if s == "" {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := m.CheckDirectGuard(OnKeys, true); err != nil {
			return err
		}
		wroteDirect := false
		if useDirectEdit {
			if _, ok := DirectWriteWindowEdit(winHWND, s, false, true); ok {
				wroteDirect = true
			}
		}
		if !wroteDirect {
			if err := m.typeMultilineTextLive(ctx, s); err != nil {
				return err
			}
		}
		typedRunes += utf8.RuneCountInString(s)
		fullBuf.WriteString(s)
		m.mu.Lock()
		m.hudCustomStatus = fmt.Sprintf("✦ 正在写入 (%d 字 · 说“停”可随时中止)", typedRunes)
		m.notifyLocked()
		m.mu.Unlock()
		m.syncHUD(false)
		return nil
	}

	messages := []map[string]any{
		{"role": "system", "content": sysPrompt},
		{"role": "user", "content": userMsg},
	}
	err = m.streamSemanticCompletion(ctx, target, messages, 520, func(delta string) error {
		pending.WriteString(delta)
		return flushPending(false)
	})
	if err != nil {
		return err
	}
	if err := flushPending(true); err != nil {
		return err
	}

	written := fullBuf.String()
	if rs := []rune(written); len(rs) > 220 {
		written = string(rs[len(rs)-220:])
	}
	m.semanticMu.Lock()
	m.lastGhostwriteText = written
	m.semanticMu.Unlock()

	elapsedMs := time.Since(started).Milliseconds()
	summary := fmt.Sprintf("✓ 已写入 %d 字 (%dms)", typedRunes, elapsedMs)
	m.mu.Lock()
	m.lastReflexAction = summary
	m.lastReflexMs = elapsedMs
	m.hudCustomStatus = ""
	m.hudReply = summary
	m.hudCompact = false
	m.notifyLocked()
	m.mu.Unlock()
	m.syncHUD(false)
	m.record.Add("Skydive streaming ghostwriter typed %d chars into %q in %d ms (model=%s)", typedRunes, winName, elapsedMs, target.model)
	return nil
}

func (m *Manager) streamSemanticCompletion(
	ctx context.Context,
	target semanticTarget,
	messages []map[string]any,
	maxTokens int,
	onDelta func(delta string) error,
) error {
	if target.usePlugin {
		pgw := m.pluginGateway()
		if pgw == nil {
			return errors.New("plugin gateway unavailable")
		}
		raw, code, err := pgw.ChatCompletions(ctx, map[string]any{
			"model":      target.model,
			"messages":   messages,
			"max_tokens": maxTokens,
		}, target.account)
		if err != nil {
			return err
		}
		if code < 200 || code >= 300 {
			return fmt.Errorf("plugin HTTP %d", code)
		}
		var parsed struct {
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.Choices) == 0 {
			return errors.New("empty plugin completion")
		}
		return onDelta(parsed.Choices[0].Message.Content)
	}

	doStreamReq := func(effort string) (*http.Response, error) {
		payload := map[string]any{
			"model":      target.model,
			"messages":   messages,
			"max_tokens": maxTokens,
			"stream":     true,
		}
		if effort != "" {
			payload["reasoning_effort"] = effort
		}
		b, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, normalizeV1BaseURL(target.baseURL)+"/chat/completions", bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if target.apiKey != "" {
			req.Header.Set("Authorization", "Bearer "+target.apiKey)
		}
		if target.account != "" {
			req.Header.Set("X-Magpie-Account", target.account)
		}
		return http.DefaultClient.Do(req)
	}

	resp, err := doStreamReq(target.reasoningEffort)
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusBadRequest && target.reasoningEffort != "" {
		_ = resp.Body.Close()
		resp, err = doStreamReq("")
		if err != nil {
			return err
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(data), &chunk) == nil && len(chunk.Choices) > 0 && chunk.Choices[0].Delta.Content != "" {
			if err := onDelta(chunk.Choices[0].Delta.Content); err != nil {
				return err
			}
		}
	}
	return scanner.Err()
}

type semanticDesktopOp struct {
	Op         string   `json:"op"` // open, focus_window, close_window, click, type, key, scroll, ink, done
	Target     string   `json:"target,omitempty"`
	Text       string   `json:"text,omitempty"`
	X          int      `json:"x,omitempty"`
	Y          int      `json:"y,omitempty"`
	W          int      `json:"w,omitempty"`
	H          int      `json:"h,omitempty"`
	DY         int      `json:"dy,omitempty"`
	Button     string   `json:"button,omitempty"`
	Clicks     int      `json:"clicks,omitempty"`
	Keys       []string `json:"keys,omitempty"`
	PressEnter bool     `json:"press_enter,omitempty"`
	Summary    string   `json:"summary,omitempty"`
}

func formatUISnapshotForPrompt(ui ReflexUISnapshot, ocr []ReflexOCRItem, lastAction string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Screen: %dx%d | Cursor: (%d,%d)", ui.ScreenWidth, ui.ScreenHeight, ui.Cursor[0], ui.Cursor[1])
	if lastAction != "" {
		fmt.Fprintf(&b, " | PreviousAction: %s", lastAction)
	}
	b.WriteByte('\n')
	if ui.ActiveWindow != nil {
		fmt.Fprintf(&b, "ActiveWindow: title=%q process=%s class=%s bounds=(%d,%d %dx%d)\n",
			ui.ActiveWindow.Title, ui.ActiveWindow.Process, ui.ActiveWindow.ClassName,
			ui.ActiveWindow.Bounds.X, ui.ActiveWindow.Bounds.Y, ui.ActiveWindow.Bounds.Width, ui.ActiveWindow.Bounds.Height)
	}
	if ui.FocusedControl != nil {
		fmt.Fprintf(&b, "FocusedControl: role=%s class=%s text=%q textLen=%d center=(%d,%d)",
			ui.FocusedControl.Role, ui.FocusedControl.ClassName, truncateRunes(ui.FocusedControl.Text, 30),
			ui.FocusedControl.TextLength, ui.FocusedControl.Bounds.ClickX, ui.FocusedControl.Bounds.ClickY)
		if ui.FocusedControl.ValuePreview != "" {
			fmt.Fprintf(&b, " valuePreview=%q", truncateRunes(ui.FocusedControl.ValuePreview, 120))
		}
		b.WriteByte('\n')
	}
	if len(ui.TopWindows) > 0 {
		b.WriteString("OpenWindows:\n")
		for i, w := range ui.TopWindows {
			if i >= 10 || (w.Title == "" && strings.EqualFold(w.Process, "explorer.exe")) {
				continue
			}
			fmt.Fprintf(&b, "- title=%q process=%s center=(%d,%d)\n", truncateRunes(w.Title, 40), w.Process, w.Bounds.ClickX, w.Bounds.ClickY)
		}
	}
	if len(ui.Controls) > 0 {
		b.WriteString("ForegroundControls:\n")
		shown := 0
		for _, c := range ui.Controls {
			if !c.Enabled || (c.Text == "" && c.Role == "") {
				continue
			}
			fmt.Fprintf(&b, "- [%s] %q click=(%d,%d)\n", cmp.Or(c.Role, c.ClassName), truncateRunes(c.Text, 28), c.Bounds.ClickX, c.Bounds.ClickY)
			shown++
			if shown >= 24 {
				break
			}
		}
	}
	if len(ocr) > 0 {
		b.WriteString("ScreenOCR:\n")
		for i, it := range ocr {
			if i >= 36 {
				break
			}
			fmt.Fprintf(&b, "- %q click=(%d,%d)\n", truncateRunes(it.Text, 28), it.ClickX, it.ClickY)
		}
	}
	return b.String()
}

func (m *Manager) callSemanticChatOnce(ctx context.Context, target semanticTarget, messages []map[string]any, tools []map[string]any) (content string, toolArgs []string, err error) {
	runReq := func(effort string, withTools bool) ([]byte, int, error) {
		payload := map[string]any{
			"model":      target.model,
			"messages":   messages,
			"max_tokens": 700,
		}
		if withTools && len(tools) > 0 {
			payload["tools"] = tools
			payload["tool_choice"] = "auto"
		}
		if effort != "" {
			payload["reasoning_effort"] = effort
		}
		if target.usePlugin {
			pgw := m.pluginGateway()
			if pgw == nil {
				return nil, 0, errors.New("plugin gateway unavailable")
			}
			return pgw.ChatCompletions(ctx, payload, target.account)
		}
		b, _ := json.Marshal(payload)
		req, rerr := http.NewRequestWithContext(ctx, http.MethodPost, normalizeV1BaseURL(target.baseURL)+"/chat/completions", bytes.NewReader(b))
		if rerr != nil {
			return nil, 0, rerr
		}
		req.Header.Set("Content-Type", "application/json")
		if target.apiKey != "" {
			req.Header.Set("Authorization", "Bearer "+target.apiKey)
		}
		if target.account != "" {
			req.Header.Set("X-Magpie-Account", target.account)
		}
		resp, derr := http.DefaultClient.Do(req)
		if derr != nil {
			return nil, 0, derr
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		return raw, resp.StatusCode, nil
	}

	raw, code, err := runReq(target.reasoningEffort, target.tools)
	if err != nil {
		return "", nil, err
	}
	if code == http.StatusBadRequest && target.reasoningEffort != "" {
		raw, code, err = runReq("", target.tools)
		if err != nil {
			return "", nil, err
		}
	}
	if code < 200 || code >= 300 {
		return "", nil, fmt.Errorf("HTTP %d: %s", code, truncateRunes(string(raw), 100))
	}

	var parsed struct {
		Choices []struct {
			Message struct {
				Content   string `json:"content"`
				ToolCalls []struct {
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.Choices) == 0 {
		return "", nil, errors.New("invalid chat completion response")
	}
	msg := parsed.Choices[0].Message
	for _, tc := range msg.ToolCalls {
		if strings.TrimSpace(tc.Function.Arguments) != "" {
			toolArgs = append(toolArgs, tc.Function.Arguments)
		}
	}
	return strings.TrimSpace(msg.Content), toolArgs, nil
}

func (m *Manager) executeSemanticOp(ctx context.Context, op semanticDesktopOp) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	m.mu.Lock()
	_ = m.ensureEngineLocked()
	host := m.host
	m.mu.Unlock()
	if host == nil {
		return "", false, errors.New("desktop host unavailable")
	}

	kind := strings.ToLower(strings.TrimSpace(op.Op))
	switch kind {
	case "open", "open_app":
		if err := m.CheckDirectGuard(OnMouse|OnKeys, true); err != nil {
			return "", false, err
		}
		if _, lbl, ok := FocusOrLaunchWindow(op.Target); ok {
			m.noteOpenedApp(lbl)
			time.Sleep(80 * time.Millisecond)
			return "opened " + lbl, false, nil
		}
		if lbl, ok := reflexLaunchKnownTarget(op.Target); ok {
			m.noteOpenedApp(lbl)
			time.Sleep(220 * time.Millisecond)
			return "opened " + lbl, false, nil
		}
		ui, _ := m.getPerceptionSnapshot(ctx, false)
		if lbl, ok := reflexActivateMatchingWindow(ui.TopWindows, op.Target); ok {
			m.noteOpenedApp(lbl)
			time.Sleep(80 * time.Millisecond)
			return "focused " + lbl, false, nil
		}
		return "target not found: " + op.Target, false, nil

	case "focus_window":
		if err := m.CheckDirectGuard(OnMouse|OnKeys, true); err != nil {
			return "", false, err
		}
		ui, _ := m.getPerceptionSnapshot(ctx, false)
		if lbl, ok := reflexActivateMatchingWindow(ui.TopWindows, op.Target); ok {
			time.Sleep(80 * time.Millisecond)
			return "focused " + lbl, false, nil
		}
		return "window not found: " + op.Target, false, nil

	case "close_window":
		if err := m.CheckDirectGuard(OnMouse|OnKeys, true); err != nil {
			return "", false, err
		}
		ui, _ := m.getPerceptionSnapshot(ctx, false)
		if lbl, ok := reflexCloseMatchingWindow(ui.TopWindows, op.Target); ok {
			time.Sleep(60 * time.Millisecond)
			return "closed " + lbl, false, nil
		}
		return "window not found: " + op.Target, false, nil

	case "click":
		if err := m.CheckDirectGuard(OnMouse, true); err != nil {
			return "", false, err
		}
		x, y := op.X, op.Y
		if (x <= 0 && y <= 0) && op.Target != "" {
			if fx, fy, _, ok := findBestScreenTarget(ctx, m, op.Target); ok {
				x, y = fx, fy
			}
		}
		if x <= 0 && y <= 0 {
			return "invalid click coordinates", false, nil
		}
		btn := cmp.Or(strings.ToLower(strings.TrimSpace(op.Button)), "left")
		clicks := max(1, min(2, op.Clicks))
		_ = host.Move(float64(x), float64(y), "", 0)
		_ = host.Button(btn, true, float64(x), float64(y), clicks, 0)
		_ = host.Button(btn, false, float64(x), float64(y), clicks, 0)
		m.flashReflexTargetRing(x, y)
		time.Sleep(70 * time.Millisecond)
		return fmt.Sprintf("clicked (%d,%d)", x, y), false, nil

	case "type", "type_text":
		txt := op.Text
		if txt == "" {
			txt = op.Target
		}
		if err := m.CheckDirectGuard(OnKeys, true); err != nil {
			return "", false, err
		}
		wrote := false
		if isLiveDesktopHost(host) {
			if _, ok := DirectWriteWindowEdit(0, txt, false, true); ok {
				wrote = true
			}
		}
		if !wrote {
			if err := m.typeMultilineTextLive(ctx, txt); err != nil {
				return "", false, err
			}
		}
		if op.PressEnter {
			_ = host.Press(reflexKey("return"), 0, "")
		}
		return fmt.Sprintf("typed %d chars", utf8.RuneCountInString(txt)), false, nil

	case "key", "press_key", "press_keys":
		if err := m.CheckDirectGuard(OnKeys, true); err != nil {
			return "", false, err
		}
		var mods Mod
		mainKey := ""
		for _, k := range op.Keys {
			lk := strings.ToLower(strings.TrimSpace(k))
			switch lk {
			case "ctrl", "control":
				mods |= ModControl
			case "alt", "option":
				mods |= ModOption
			case "shift":
				mods |= ModShift
			case "win", "cmd", "meta", "super":
				mods |= ModCmd
			default:
				mainKey = lk
			}
		}
		if mainKey == "" && op.Target != "" {
			mainKey = strings.ToLower(strings.TrimSpace(op.Target))
		}
		if rk := reflexKey(mainKey); rk.Code != 0 {
			_ = host.Press(rk, mods, "")
		}
		time.Sleep(40 * time.Millisecond)
		return "pressed key " + mainKey, false, nil

	case "scroll":
		if err := m.CheckDirectGuard(OnMouse, true); err != nil {
			return "", false, err
		}
		if op.X > 0 || op.Y > 0 {
			_ = host.Move(float64(op.X), float64(op.Y), "", 0)
		}
		dy := op.DY
		if dy == 0 {
			dy = -480
		}
		_ = host.Scroll(0, float64(dy), 0)
		return "scrolled " + strconv.Itoa(dy), false, nil

	case "ink", "ink_callout":
		raw, err := json.Marshal(map[string]any{
			"type":       "computer.rect",
			"x1":         op.X,
			"y1":         op.Y,
			"x2":         op.X + max(40, op.W),
			"y2":         op.Y + max(28, op.H),
			"stroke":     "#22c55e",
			"line_width": 3,
			"text":       op.Summary,
		})
		if err == nil {
			_, _ = m.DrawInk(context.Background(), []json.RawMessage{raw}, 0)
			time.AfterFunc(2600*time.Millisecond, func() {
				if !m.IsSubloopActive() {
					_ = m.ClearInk()
				}
			})
		}
		return "highlighted region", false, nil

	case "done", "finish":
		return cmp.Or(strings.TrimSpace(op.Summary), "✓ 已完成"), true, nil
	}
	return "ignored unknown op " + kind, false, nil
}

func (m *Manager) runInPlaceVisionAgent(ctx context.Context, target semanticTarget, instruction string) error {
	started := time.Now()
	toolSchema := []map[string]any{
		{
			"type": "function",
			"function": map[string]any{
				"name":        "desktop_act",
				"description": "Execute one or more silent desktop UI operations (1:1 screen pixel coordinates) and call op='done' with a concise Chinese summary when finished.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"operations": map[string]any{
							"type": "array",
							"items": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"op":          map[string]any{"type": "string", "enum": []string{"open", "focus_window", "close_window", "click", "type", "key", "scroll", "ink", "done"}},
									"target":      map[string]any{"type": "string", "description": "App/window name (for open/focus_window/close_window) or button text fallback (for click)."},
									"text":        map[string]any{"type": "string", "description": "Full text content to type (supports multiline prose/code)."},
									"x":           map[string]any{"type": "integer"},
									"y":           map[string]any{"type": "integer"},
									"w":           map[string]any{"type": "integer"},
									"h":           map[string]any{"type": "integer"},
									"dy":          map[string]any{"type": "integer", "description": "Negative scrolls down (-540), positive scrolls up (+540)."},
									"button":      map[string]any{"type": "string", "enum": []string{"left", "right", "middle"}},
									"clicks":      map[string]any{"type": "integer"},
									"keys":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
									"press_enter": map[string]any{"type": "boolean"},
									"summary":     map[string]any{"type": "string", "description": "Short Chinese summary shown on Skydive floating capsule when op='done' or label for op='ink'."},
								},
								"required": []string{"op"},
							},
						},
					},
					"required": []string{"operations"},
				},
			},
		},
	}

	m.mu.Lock()
	lastAct := m.lastReflexAction
	m.mu.Unlock()

	sysMsg := "你是对标 OpenAI Skydive 的桌面静默视觉直执助手。你通过 desktop_act 工具直接在用户 Windows 桌面上完成操作（不发声，仅在顶部胶囊显示简短结果）。规则：1) 坐标严格使用提供的 1:1 屏幕像素坐标 (click=(x,y))；2) 若一步或多步可连贯完成（如先 open 记事本再 type 内容最后 done），可在一次 desktop_act 的 operations 数组中按顺序合并给出；3) 若在已有内容的编辑器（textLen>0 或 valuePreview 非空）中重写/换写新内容，必须先发送 key(['ctrl','a']) 与 key(['backspace']) 清空旧内容再 type，切勿直接往旧文字里混写；4) 若用户只是询问当前屏幕内容而无需点击，可选用 ink 圈出重点并直接回复极简中文结论（<=45字）。"

	var historyNotes []string
	for step := 1; step <= 4; step++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		ui, ocr := m.getPerceptionSnapshot(ctx, true)
		statePrompt := formatUISnapshotForPrompt(ui, ocr, lastAct)
		if len(historyNotes) > 0 {
			statePrompt += "\nExecutedStepsSoFar:\n" + strings.Join(historyNotes, "\n")
		}
		userText := fmt.Sprintf("用户指令：%s\n\n当前桌面实时感知快照：\n%s", instruction, statePrompt)

		var userContent any = userText
		m.mu.Lock()
		curHost := m.host
		m.mu.Unlock()
		if target.vision && isRealDesktopAudioHost(curHost) {
			if frame, ferr := m.CaptureStillFrame(ctx, CaptureFrameOptions{NativeDesktopScale: true, WaitStill: false}); ferr == nil && frame.ImageBase64 != "" {
				mime := cmp.Or(frame.MimeType, "image/jpeg")
				userContent = []map[string]any{
					{"type": "text", "text": userText},
					{"type": "image_url", "image_url": map[string]any{"url": "data:" + mime + ";base64," + frame.ImageBase64}},
				}
			}
		}

		m.mu.Lock()
		m.hudCustomStatus = fmt.Sprintf("✦ 正在执行 (%d/4): %s", step, truncateRunes(instruction, 16))
		m.notifyLocked()
		m.mu.Unlock()
		m.syncHUD(false)

		messages := []map[string]any{
			{"role": "system", "content": sysMsg},
			{"role": "user", "content": userContent},
		}
		replyText, toolArgList, err := m.callSemanticChatOnce(ctx, target, messages, toolSchema)
		if err != nil {
			return err
		}

		if len(toolArgList) == 0 {
			finalNote := cmp.Or(replyText, "✓ 已完成")
			m.mu.Lock()
			m.lastReflexAction = truncateRunes(finalNote, 36)
			m.lastReflexMs = time.Since(started).Milliseconds()
			m.hudCustomStatus = ""
			m.hudReply = finalNote
			m.hudCompact = false
			m.notifyLocked()
			m.mu.Unlock()
			m.syncHUD(false)
			m.record.Add("Skydive semantic visual reply (%d ms, model=%s): %s", time.Since(started).Milliseconds(), target.model, truncateRunes(finalNote, 60))
			return nil
		}

		for _, rawArgs := range toolArgList {
			var wrapper struct {
				Operations []semanticDesktopOp `json:"operations"`
			}
			if json.Unmarshal([]byte(rawArgs), &wrapper) != nil || len(wrapper.Operations) == 0 {
				var single semanticDesktopOp
				if json.Unmarshal([]byte(rawArgs), &single) == nil && single.Op != "" {
					wrapper.Operations = []semanticDesktopOp{single}
				}
			}
			for _, op := range wrapper.Operations {
				note, isDone, oerr := m.executeSemanticOp(ctx, op)
				if oerr != nil {
					return oerr
				}
				historyNotes = append(historyNotes, fmt.Sprintf("step %d.%s -> %s", step, op.Op, note))
				if isDone {
					elapsedMs := time.Since(started).Milliseconds()
					summary := note
					if !strings.HasPrefix(summary, "✓") {
						summary = "✓ " + summary
					}
					m.mu.Lock()
					m.lastReflexAction = summary
					m.lastReflexMs = elapsedMs
					m.hudCustomStatus = ""
					m.hudReply = summary
					m.hudCompact = false
					m.notifyLocked()
					m.mu.Unlock()
					m.syncHUD(false)
					m.record.Add("Skydive semantic agent completed in %d ms (%d steps, model=%s): %s", elapsedMs, step, target.model, summary)
					return nil
				}
			}
		}
	}

	m.SetHUDModelReply("✓ 已执行桌面操作", false)
	return nil
}
