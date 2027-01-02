package skydive

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// ReflexBounds holds 1:1 desktop pixel bounds and center click point for a UI control or window.
type ReflexBounds struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
	ClickX int `json:"clickX"`
	ClickY int `json:"clickY"`
}

// ReflexWindow describes a visible top-level OS window for sub-5ms window switching.
type ReflexWindow struct {
	HWND      int64        `json:"hwnd"`
	PID       uint32       `json:"pid"`
	Process   string       `json:"process,omitempty"`
	Title     string       `json:"title,omitempty"`
	ClassName string       `json:"className,omitempty"`
	Bounds    ReflexBounds `json:"bounds"`
}

// ReflexControl describes a labeled/interactive UI element inside the foreground window.
type ReflexControl struct {
	HWND         int64        `json:"hwnd"`
	Role         string       `json:"role,omitempty"`
	ClassName    string       `json:"className,omitempty"`
	Text         string       `json:"text,omitempty"`
	TextLength   int          `json:"textLength,omitempty"`
	ValuePreview string       `json:"valuePreview,omitempty"`
	Enabled      bool         `json:"enabled"`
	Bounds       ReflexBounds `json:"bounds"`
}

// ReflexOCRItem describes a visible on-screen text phrase extracted via local WinRT OCR with 1:1 desktop click coordinates.
type ReflexOCRItem struct {
	Text   string `json:"text"`
	ClickX int    `json:"clickX"`
	ClickY int    `json:"clickY"`
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// ReflexUISnapshot captures live desktop windows and foreground controls in <2ms without PowerShell.
type ReflexUISnapshot struct {
	ScreenWidth    int
	ScreenHeight   int
	Cursor         [2]int
	ActiveWindow   *ReflexWindow
	FocusedControl *ReflexControl
	Controls       []ReflexControl
	TopWindows     []ReflexWindow
}

// ScreenPerception connects LocalMCP's sub-2ms Win32 UI inspector and ~38ms warm WinRT Screen OCR
// to Skydive's in-process event-driven local reflex loop without circular package imports.
type ScreenPerception struct {
	AllowAction func() bool
	CaptureUI   func() (ReflexUISnapshot, error)
	CaptureOCR  func(ctx context.Context) ([]ReflexOCRItem, error)
}

// ReflexResult reports the outcome and wall-clock execution time of a local sub-second desktop reflex action.
type ReflexResult struct {
	Handled   bool   `json:"handled"`
	Action    string `json:"action,omitempty"`
	Target    string `json:"target,omitempty"`
	X         int    `json:"x,omitempty"`
	Y         int    `json:"y,omitempty"`
	Summary   string `json:"summary,omitempty"`
	ElapsedMs int64  `json:"elapsedMs"`
}

type reflexScreenCache struct {
	mu         sync.Mutex
	inflight   bool
	lastAt     time.Time
	ocrItems   []ReflexOCRItem
	ocrAt      time.Time
	perception *ScreenPerception
}

// SetScreenPerception attaches live desktop UI + OCR perception hooks for sub-second local command execution.
func (m *Manager) SetScreenPerception(sp *ScreenPerception) {
	if m == nil {
		return
	}
	m.reflexCache.mu.Lock()
	m.reflexCache.perception = sp
	m.reflexCache.mu.Unlock()
}

// PreindexScreenAsync speculatively captures warm WinRT Screen OCR in the background while the user is mid-sentence
// (triggered as soon as Streaming Zipformer emits the first partial word), reducing post-speech vision latency to 0ms.
func (m *Manager) PreindexScreenAsync() {
	if m == nil {
		return
	}
	m.reflexCache.mu.Lock()
	sp := m.reflexCache.perception
	if sp == nil || sp.CaptureOCR == nil || m.reflexCache.inflight || time.Since(m.reflexCache.lastAt) < 850*time.Millisecond {
		m.reflexCache.mu.Unlock()
		return
	}
	if sp.AllowAction != nil && !sp.AllowAction() {
		m.reflexCache.mu.Unlock()
		return
	}
	m.reflexCache.inflight = true
	m.reflexCache.lastAt = time.Now()
	m.reflexCache.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		items, err := sp.CaptureOCR(ctx)
		cancel()
		m.reflexCache.mu.Lock()
		m.reflexCache.inflight = false
		if err == nil && len(items) > 0 {
			m.reflexCache.ocrItems = items
			m.reflexCache.ocrAt = time.Now()
		}
		m.reflexCache.mu.Unlock()
	}()
}

func (m *Manager) getPerceptionSnapshot(ctx context.Context, needOCR bool) (ReflexUISnapshot, []ReflexOCRItem) {
	m.reflexCache.mu.Lock()
	sp := m.reflexCache.perception
	cachedOCR := m.reflexCache.ocrItems
	ocrFresh := !m.reflexCache.ocrAt.IsZero() && time.Since(m.reflexCache.ocrAt) < 2800*time.Millisecond
	m.reflexCache.mu.Unlock()

	var ui ReflexUISnapshot
	if sp != nil && sp.CaptureUI != nil {
		if snap, err := sp.CaptureUI(); err == nil {
			ui = snap
		}
	}
	if ui.ScreenWidth <= 0 || ui.ScreenHeight <= 0 {
		m.mu.Lock()
		_ = m.ensureEngineLocked()
		host := m.host
		m.mu.Unlock()
		if host != nil {
			if ds := host.Displays(); len(ds) > 0 {
				ui.ScreenWidth = max(1, int(ds[0].Rect.W))
				ui.ScreenHeight = max(1, int(ds[0].Rect.H))
			}
		}
		if ui.ScreenWidth <= 0 {
			ui.ScreenWidth, ui.ScreenHeight = 1920, 1080
		}
	}
	if !needOCR || sp == nil || sp.CaptureOCR == nil {
		if ocrFresh {
			return ui, cachedOCR
		}
		return ui, nil
	}
	if ocrFresh && len(cachedOCR) > 0 {
		return ui, cachedOCR
	}
	octx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	items, err := sp.CaptureOCR(octx)
	cancel()
	if err == nil && len(items) > 0 {
		m.reflexCache.mu.Lock()
		m.reflexCache.ocrItems = items
		m.reflexCache.ocrAt = time.Now()
		m.reflexCache.mu.Unlock()
		return ui, items
	}
	return ui, cachedOCR
}

type spatialZone struct {
	horiz int // -1 left, 0 any, +1 right
	vert  int // -1 top, 0 any, +1 bottom
}

func stripPunctAndSpace(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func trimCommandPolitePrefix(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimRight(s, "。，！？.!?,;；、~～ ")
	if s == "" {
		return ""
	}
	// If the user spoke a conversational lead-in ("这样子来，我们试一下，帮我打开一下计算器"),
	// pick the last clause containing an actionable desktop command verb unless multi-step chaining ("然后"/"接着") is used.
	lowAll := strings.ToLower(s)
	hasChain := false
	for _, ch := range []string{"然后", "接着", "再把", "并且", "之后"} {
		if strings.Contains(lowAll, ch) {
			hasChain = true
			break
		}
	}
	if !hasChain && strings.ContainsAny(s, "，,。！？;；") {
		clauses := strings.FieldsFunc(s, func(r rune) bool {
			return strings.ContainsRune("，,。！？;；", r)
		})
		actionKws := []string{
			"打开", "启动", "运行", "点击", "点一下", "点开", "双击", "右键", "右击", "按一下", "选择",
			"往下", "向下", "往上", "向上", "滚到", "拉到", "滑到", "回到", "下一页", "上一页", "后退", "返回", "前进", "刷新",
			"输入", "打字", "键入", "搜索", "查找", "切换到", "切到", "聚焦", "最小化", "最大化", "关闭", "关掉", "新建",
			"复制", "粘贴", "全选", "撤销", "重做", "保存", "回车", "确认", "取消", "显示桌面",
			"可以停了", "停止监听", "关闭监听", "退出监听", "关闭语音", "退出语音", "停止语音", "关闭麦克风", "关掉麦克风", "停止录音", "别听了", "不用听了", "不要听了", "停一下", "别写了", "不要写了", "打住",
			"open ", "click ", "scroll", "type ", "search ", "switch to ", "stop listening",
		}
		for i := len(clauses) - 1; i >= 0; i-- {
			cl := strings.TrimSpace(clauses[i])
			clLow := strings.ToLower(cl)
			for _, kw := range actionKws {
				if strings.Contains(clLow, kw) {
					s = cl
					i = -1
					break
				}
			}
		}
	}
	for round := 0; round < 6; round++ {
		changed := false
		for _, p := range []string{
			"这样子来", "这样子", "那我们", "我们来", "我们试一下", "试一下", "试试看", "先试一下",
			"请帮我", "麻烦帮我", "你帮我", "给我把", "帮我把", "请把", "你把", "给我", "帮我", "麻烦",
			"你先", "请你", "你给我", "你", "先", "来", "那", "好", "喂", "诶", "立即", "马上", "现在", "please ",
		} {
			if strings.HasPrefix(strings.ToLower(s), p) {
				s = strings.TrimSpace(s[len(p):])
				changed = true
				break
			}
		}
		if !changed {
			break
		}
	}
	// Strip trailing conversational particles (except for literal "输入 ..." dictation payloads)
	lowS := strings.ToLower(s)
	if !strings.HasPrefix(lowS, "输入") && !strings.HasPrefix(lowS, "打字") && !strings.HasPrefix(lowS, "type ") {
		for _, suf := range []string{"看看吧", "试试吧", "好不好", "可以吗", "行不行", "看看", "试试", "一下吧", "一下", "一点", "吧", "呢", "啊", "呀", "哦", "呗"} {
			if len([]rune(s)) > len([]rune(suf))+1 && strings.HasSuffix(s, suf) {
				s = strings.TrimSpace(strings.TrimSuffix(s, suf))
			}
		}
	}
	// Normalize common Mandarin "把 X <action>" patterns
	if strings.HasPrefix(s, "把") && len([]rune(s)) >= 4 {
		rest := strings.TrimPrefix(s, "把")
		rest = strings.TrimPrefix(rest, "这个")
		rest = strings.TrimPrefix(rest, "当前")
		switch {
		case strings.HasSuffix(rest, "最小化"):
			return "最小化"
		case strings.HasSuffix(rest, "最大化"):
			return "最大化"
		case strings.HasSuffix(rest, "关掉") || strings.HasSuffix(rest, "关闭"):
			target := strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(rest, "关掉"), "关闭"))
			if strings.Contains(target, "标签") {
				return "关闭标签页"
			}
			if target == "" || strings.Contains(target, "窗口") {
				return "关闭窗口"
			}
			return "关闭" + target
		case strings.HasSuffix(rest, "打开"):
			target := strings.TrimSpace(strings.TrimSuffix(rest, "打开"))
			if target != "" {
				return "打开" + target
			}
		}
	}
	return strings.TrimSpace(s)
}

func isDictationReflexCandidate(s string) bool {
	t := strings.ToLower(trimCommandPolitePrefix(s))
	return strings.HasPrefix(t, "输入") || strings.HasPrefix(t, "打字") || strings.HasPrefix(t, "键入") || strings.HasPrefix(t, "type ")
}

func extractSpatialAndCleanTarget(raw string) (target string, zone spatialZone) {
	t := strings.TrimSpace(raw)
	spatialTokens := []struct {
		kw string
		h  int
		v  int
	}{
		{"右上角", 1, -1}, {"右上方", 1, -1}, {"右上", 1, -1},
		{"左上角", -1, -1}, {"左上方", -1, -1}, {"左上", -1, -1},
		{"右下角", 1, 1}, {"右下方", 1, 1}, {"右下", 1, 1},
		{"左下角", -1, 1}, {"左下方", -1, 1}, {"左下", -1, 1},
		{"顶部", 0, -1}, {"最上面", 0, -1}, {"上面", 0, -1}, {"上方", 0, -1},
		{"底部", 0, 1}, {"最下面", 0, 1}, {"下面", 0, 1}, {"下方", 0, 1},
		{"左边", -1, 0}, {"左侧", -1, 0}, {"最左边", -1, 0},
		{"右边", 1, 0}, {"右侧", 1, 0}, {"最右边", 1, 0},
	}
	for _, sp := range spatialTokens {
		if strings.Contains(t, sp.kw) {
			if zone.horiz == 0 {
				zone.horiz = sp.h
			}
			if zone.vert == 0 {
				zone.vert = sp.v
			}
			t = strings.ReplaceAll(t, sp.kw, " ")
		}
	}
	t = strings.TrimSpace(t)
	for _, pre := range []string{"一下", "这个", "那个", "当前", "窗口里的", "页面上的", "页面里的", "屏幕上的", "里的", "上的", "中的", "的"} {
		t = strings.TrimSpace(strings.TrimPrefix(t, pre))
	}
	for _, suf := range []string{"按钮", "图标", "菜单", "选项", "标签页", "标签", "链接", "入口", "控件", "区域", "框", "button", "icon", "tab", "link", "menu"} {
		if len([]rune(t)) > len([]rune(suf)) {
			if strings.HasSuffix(strings.ToLower(t), suf) {
				t = strings.TrimSpace(t[:len(t)-len(suf)])
			}
		}
	}
	t = strings.Trim(t, " “”\"'「」『』()（）[]")
	return strings.TrimSpace(t), zone
}

func isComplexOrUnsafeForReflex(raw string) bool {
	low := strings.ToLower(raw)
	// Explicit typing/dictation prefix is safe as long as it's just typing text
	for _, tp := range []string{"输入", "打字", "键入", "type "} {
		if strings.HasPrefix(low, tp) {
			return false
		}
	}
	if utf8.RuneCountInString(raw) > 36 {
		return true
	}
	// Multi-step chaining or open-ended reasoning requests belong in Tier-2 VLM sub-loop
	for _, multi := range []string{"然后", "接着", "再把", "并且", "之后", "为什么", "怎么回事", "分析", "总结", "看看报错", "解释一下", "帮我查", "对比"} {
		if strings.Contains(low, multi) {
			return true
		}
	}
	// Destructive / high-risk mutations should never fire unconfirmed via Tier-1 reflex
	for _, risky := range []string{"删除", "格式化", "卸载", "清空", "关机", "重启电脑", "转账", "付款", "支付", "购买", "下单", "发送邮件", "提交代码"} {
		if strings.Contains(low, risky) {
			return true
		}
	}
	return false
}

func scoreScreenLabelMatch(wantNorm, candRaw string, x, y, screenW, screenH int, zone spatialZone) float64 {
	candNorm := stripPunctAndSpace(candRaw)
	if wantNorm == "" || candNorm == "" {
		return 0
	}
	var base float64
	switch {
	case candNorm == wantNorm:
		base = 100
	case strings.HasPrefix(candNorm, wantNorm) || strings.HasSuffix(candNorm, wantNorm):
		ratio := float64(len([]rune(wantNorm))) / float64(max(1, len([]rune(candNorm))))
		base = 82 + 12*ratio
	case strings.Contains(candNorm, wantNorm):
		ratio := float64(len([]rune(wantNorm))) / float64(max(1, len([]rune(candNorm))))
		base = 70 + 14*ratio
	case len([]rune(wantNorm)) >= 2 && len([]rune(candNorm)) >= 2 && strings.Contains(wantNorm, candNorm):
		ratio := float64(len([]rune(candNorm))) / float64(max(1, len([]rune(wantNorm))))
		if ratio >= 0.6 {
			base = 64 + 10*ratio
		}
	}
	if base <= 0 {
		return 0
	}
	if screenW > 0 && zone.horiz != 0 {
		nx := float64(x) / float64(screenW)
		if (zone.horiz < 0 && nx <= 0.45) || (zone.horiz > 0 && nx >= 0.55) {
			base += 14
		} else {
			base -= 18
		}
	}
	if screenH > 0 && zone.vert != 0 {
		ny := float64(y) / float64(screenH)
		if (zone.vert < 0 && ny <= 0.40) || (zone.vert > 0 && ny >= 0.60) {
			base += 14
		} else {
			base -= 18
		}
	}
	return base
}

func findBestScreenTarget(ctx context.Context, m *Manager, rawTarget string) (x, y int, matchedLabel string, ok bool) {
	target, zone := extractSpatialAndCleanTarget(rawTarget)
	wantNorm := stripPunctAndSpace(target)
	if wantNorm == "" {
		return 0, 0, "", false
	}

	// Pass A: <2ms Win32 UI control tree
	ui, cachedOCR := m.getPerceptionSnapshot(ctx, false)
	bestScore := 0.0
	bestX, bestY := 0, 0
	bestText := ""

	for _, c := range ui.Controls {
		if !c.Enabled || c.Bounds.Width <= 2 || c.Bounds.Height <= 2 {
			continue
		}
		sc := scoreScreenLabelMatch(wantNorm, c.Text, c.Bounds.ClickX, c.Bounds.ClickY, ui.ScreenWidth, ui.ScreenHeight, zone)
		if sc > bestScore {
			bestScore = sc
			bestX, bestY = c.Bounds.ClickX, c.Bounds.ClickY
			bestText = strings.TrimSpace(c.Text)
		}
	}
	if bestScore >= 92 {
		return bestX, bestY, bestText, true
	}

	// Pass B: Pre-indexed (0ms) or live (~38ms) WinRT Screen OCR
	ocrList := cachedOCR
	if len(ocrList) == 0 {
		_, ocrList = m.getPerceptionSnapshot(ctx, true)
	}
	for _, it := range ocrList {
		if it.Width <= 1 || it.Height <= 1 {
			continue
		}
		sc := scoreScreenLabelMatch(wantNorm, it.Text, it.ClickX, it.ClickY, ui.ScreenWidth, ui.ScreenHeight, zone)
		if sc > bestScore {
			bestScore = sc
			bestX, bestY = it.ClickX, it.ClickY
			bestText = strings.TrimSpace(it.Text)
		}
	}
	if bestScore >= 64 {
		return bestX, bestY, bestText, true
	}
	return 0, 0, "", false
}

func reflexKey(name string) Key {
	if code, ok := namedKeys[name]; ok {
		return Key{Code: code}
	}
	if len(name) == 1 {
		if code, ok := usKeys[rune(name[0])]; ok {
			return Key{Code: code}
		}
	}
	return Key{}
}

func isStopListeningReflexCommand(raw, clean string, hasActiveTask bool) bool {
	lowRaw := strings.ToLower(strings.TrimSpace(raw))
	for _, listenStop := range []string{"别听了", "不用听了", "不要听了", "不需要听了"} {
		if strings.Contains(lowRaw, listenStop) {
			return true
		}
	}
	for _, neg := range []string{"不要停", "别停", "不用停", "先别停", "不能停", "不准停", "don't stop", "do not stop"} {
		if strings.Contains(lowRaw, neg) {
			return false
		}
	}
	for _, s := range []string{lowRaw, strings.ToLower(strings.TrimSpace(clean))} {
		for _, kw := range []string{
			"你可以停了", "可以停了", "先停了吧", "停下来吧", "算了停了", "算了停了吧", "停了停了吧",
			"停止监听", "结束监听", "关闭监听", "退出监听",
			"关闭语音", "退出语音", "停止语音", "关掉语音", "结束语音",
			"关闭麦克风", "关掉麦克风", "停止录音", "关闭录音",
			"关闭skydive", "关掉skydive", "退出skydive",
			"stop listening", "turn off voice", "stop voice",
		} {
			if strings.Contains(s, kw) {
				return true
			}
		}
	}
	if !hasActiveTask {
		norm := stripPunctAndSpace(clean)
		switch norm {
		case "停了", "停吧", "退下", "退下吧", "闭嘴":
			return true
		}
	}
	return false
}

func isInterruptTaskReflexCommand(clean string) bool {
	norm := stripPunctAndSpace(clean)
	switch norm {
	case "停", "停下", "停一下", "停停", "停停停", "够了", "别写了", "不要写了", "不用写了", "别动", "别动了", "打住", "算了", "中止", "停止", "stop":
		return true
	}
	return false
}

// ExecuteLocalReflex parses and immediately executes single-step spoken or HUD-typed desktop instructions
// in-process (<50ms after ASR; <350-450ms total from end of speech), completely eliminating cloud MCP listen timeouts.
func (m *Manager) ExecuteLocalReflex(ctx context.Context, rawTranscript string) ReflexResult {
	started := time.Now()
	if m == nil {
		return ReflexResult{}
	}
	m.reflexCache.mu.Lock()
	sp := m.reflexCache.perception
	m.reflexCache.mu.Unlock()
	if sp != nil && sp.AllowAction != nil && !sp.AllowAction() {
		return ReflexResult{}
	}

	finish := func(action, target, summary string, x, y int) ReflexResult {
		ms := max(1, time.Since(started).Milliseconds())
		return ReflexResult{
			Handled:   true,
			Action:    action,
			Target:    target,
			X:         x,
			Y:         y,
			Summary:   fmt.Sprintf("%s (%dms)", summary, ms),
			ElapsedMs: ms,
		}
	}

	clean := trimCommandPolitePrefix(rawTranscript)
	hasActiveTask := m.IsSemanticTaskActive() || m.IsSubloopActive()

	// 0a. Instant spoken voice-stop command ("我已经发现问题了，你可以停了。" / "停止监听" / "关闭语音")
	if isStopListeningReflexCommand(rawTranscript, clean, hasActiveTask) {
		m.CancelActiveSemanticTask()
		m.HushDirectVoice()
		if m.IsSubloopActive() {
			go func() {
				sctx, scancel := context.WithTimeout(context.Background(), 2*time.Second)
				_ = m.Order(sctx, Order{Do: "end", Reason: "voice_stop"})
				scancel()
			}()
		}
		// Stop directVoice asynchronously (25ms) so waveIn callback goroutines never self-deadlock on close.
		time.AfterFunc(25*time.Millisecond, func() {
			_, _ = m.SetDirectVoice(false)
			m.SetHUDModelReply("✓ 已按语音指令停止监听", false)
		})
		return finish("stop_voice", "", "✓ 已停止语音监听", 0, 0)
	}

	// 0b. Instant spoken mid-task interrupt ("停" / "停一下" / "别写了" / "够了") while Tier-2 Ghostwriter or VLM is active
	if hasActiveTask && isInterruptTaskReflexCommand(clean) {
		m.CancelActiveSemanticTask()
		m.HushDirectVoice()
		if m.IsSubloopActive() {
			go func() {
				sctx, scancel := context.WithTimeout(context.Background(), 2*time.Second)
				_ = m.Order(sctx, Order{Do: "stop", Reason: "voice_interrupt"})
				scancel()
			}()
		}
		return finish("cancel_task", "", "✓ 已中止当前动作", 0, 0)
	}

	if clean == "" || isComplexOrUnsafeForReflex(clean) {
		return ReflexResult{}
	}

	m.mu.Lock()
	_ = m.ensureEngineLocked()
	host := m.host
	m.mu.Unlock()
	if host == nil {
		return ReflexResult{}
	}

	norm := stripPunctAndSpace(clean)
	low := strings.ToLower(clean)

	// 1. Direct text input ("输入 XXX" / "打字 XXX" / "type XXX")
	for _, p := range []string{"输入文字", "输入内容", "输入", "打字", "键入", "type "} {
		if strings.HasPrefix(low, p) {
			payload := strings.TrimSpace(clean[len(p):])
			payload = strings.TrimPrefix(payload, "：")
			payload = strings.TrimPrefix(payload, ":")
			payload = strings.TrimSpace(payload)
			if payload != "" {
				if m.CheckDirectGuard(OnKeys, true) != nil {
					return ReflexResult{}
				}
				if err := host.Type(payload); err == nil {
					return finish("type", payload, "✓ 已输入: "+truncateRunes(payload, 18), 0, 0)
				}
			}
		}
	}

	// 2. Search intent ("搜索 XXX" / "查找 XXX" / "search XXX")
	for _, p := range []string{"搜索一下", "搜索", "查找一下", "查找", "search for ", "search "} {
		if strings.HasPrefix(low, p) {
			query := strings.TrimSpace(clean[len(p):])
			query = strings.Trim(query, "：: “”\"'")
			if query != "" {
				if m.CheckDirectGuard(OnMouse|OnKeys, true) != nil {
					return ReflexResult{}
				}
				ui, _ := m.getPerceptionSnapshot(ctx, false)
				focusedIsEdit := ui.FocusedControl != nil && (strings.Contains(strings.ToLower(ui.FocusedControl.Role), "edit") ||
					strings.Contains(strings.ToLower(ui.FocusedControl.ClassName), "edit"))
				if !focusedIsEdit {
					if sx, sy, _, ok := findBestScreenTarget(ctx, m, "搜索"); ok {
						_ = host.Move(float64(sx), float64(sy), "", 0)
						_ = host.Button("left", true, float64(sx), float64(sy), 1, 0)
						_ = host.Button("left", false, float64(sx), float64(sy), 1, 0)
						time.Sleep(25 * time.Millisecond)
					} else {
						_ = host.Press(reflexKey("f"), ModControl, "")
						time.Sleep(25 * time.Millisecond)
					}
				}
				_ = host.Type(query)
				_ = host.Press(reflexKey("return"), 0, "")
				return finish("search", query, "✓ 已搜索: "+truncateRunes(query, 18), 0, 0)
			}
		}
	}

	// 3. Zero-argument instant scrolling, navigation & editing reflexes
	switch norm {
	case "往下滚", "向下滚", "往下滑", "向下滑", "往下拉", "向下翻", "往下翻", "下一页", "scrolldown", "pagedown":
		if m.CheckDirectGuard(OnMouse, true) != nil {
			return ReflexResult{}
		}
		_ = host.Scroll(0, -540, 0)
		return finish("scroll_down", "", "✓ 向下滚动", 0, 0)

	case "往上滚", "向上滚", "往上滑", "向上滑", "往上拉", "向上翻", "往上翻", "上一页", "scrollup", "pageup":
		if m.CheckDirectGuard(OnMouse, true) != nil {
			return ReflexResult{}
		}
		_ = host.Scroll(0, 540, 0)
		return finish("scroll_up", "", "✓ 向上滚动", 0, 0)

	case "滚到底", "拉到底", "滑到底", "到底部", "跳到底部", "scrolltobottom":
		if m.CheckDirectGuard(OnKeys, true) != nil {
			return ReflexResult{}
		}
		_ = host.Press(reflexKey("end"), ModControl, "")
		return finish("scroll_bottom", "", "✓ 已跳至底部", 0, 0)

	case "回到顶部", "滚到顶", "滑到顶", "到顶部", "跳到顶部", "scrolltotop":
		if m.CheckDirectGuard(OnKeys, true) != nil {
			return ReflexResult{}
		}
		_ = host.Press(reflexKey("home"), ModControl, "")
		return finish("scroll_top", "", "✓ 已回到顶部", 0, 0)

	case "返回", "后退", "返回上一页", "goback", "back":
		if m.CheckDirectGuard(OnKeys, true) != nil {
			return ReflexResult{}
		}
		_ = host.Press(reflexKey("left"), ModOption, "")
		return finish("nav_back", "", "✓ 已后退", 0, 0)

	case "前进", "下一页前进", "goforward", "forward":
		if m.CheckDirectGuard(OnKeys, true) != nil {
			return ReflexResult{}
		}
		_ = host.Press(reflexKey("right"), ModOption, "")
		return finish("nav_forward", "", "✓ 已前进", 0, 0)

	case "刷新", "刷新页面", "刷新一下", "refresh", "reload":
		if m.CheckDirectGuard(OnKeys, true) != nil {
			return ReflexResult{}
		}
		_ = host.Press(reflexKey("f5"), 0, "")
		return finish("refresh", "", "✓ 已刷新", 0, 0)

	case "复制", "复制一下", "copy":
		if m.CheckDirectGuard(OnKeys, true) != nil {
			return ReflexResult{}
		}
		_ = host.Press(reflexKey("c"), ModControl, "")
		return finish("copy", "", "✓ 已复制 (Ctrl+C)", 0, 0)

	case "粘贴", "粘贴一下", "paste":
		if m.CheckDirectGuard(OnKeys, true) != nil {
			return ReflexResult{}
		}
		_ = host.Press(reflexKey("v"), ModControl, "")
		return finish("paste", "", "✓ 已粘贴 (Ctrl+V)", 0, 0)

	case "全选", "全部选中", "selectall":
		if m.CheckDirectGuard(OnKeys, true) != nil {
			return ReflexResult{}
		}
		_ = host.Press(reflexKey("a"), ModControl, "")
		return finish("select_all", "", "✓ 已全选 (Ctrl+A)", 0, 0)

	case "撤销", "撤回", "undo":
		if m.CheckDirectGuard(OnKeys, true) != nil {
			return ReflexResult{}
		}
		_ = host.Press(reflexKey("z"), ModControl, "")
		return finish("undo", "", "✓ 已撤销 (Ctrl+Z)", 0, 0)

	case "重做", "恢复撤销", "redo":
		if m.CheckDirectGuard(OnKeys, true) != nil {
			return ReflexResult{}
		}
		_ = host.Press(reflexKey("y"), ModControl, "")
		return finish("redo", "", "✓ 已重做 (Ctrl+Y)", 0, 0)

	case "保存", "保存文件", "保存一下", "save":
		if m.CheckDirectGuard(OnKeys, true) != nil {
			return ReflexResult{}
		}
		_ = host.Press(reflexKey("s"), ModControl, "")
		return finish("save", "", "✓ 已保存 (Ctrl+S)", 0, 0)

	case "回车", "按回车", "确认", "enter":
		if m.CheckDirectGuard(OnKeys, true) != nil {
			return ReflexResult{}
		}
		_ = host.Press(reflexKey("return"), 0, "")
		return finish("enter", "", "✓ 已按回车", 0, 0)

	case "取消", "按esc", "退出全屏", "escape":
		if m.CheckDirectGuard(OnKeys, true) != nil {
			return ReflexResult{}
		}
		_ = host.Press(reflexKey("escape"), 0, "")
		return finish("escape", "", "✓ 已按 Esc", 0, 0)

	case "新建标签页", "新建标签", "新开标签页", "newtab":
		if m.CheckDirectGuard(OnKeys, true) != nil {
			return ReflexResult{}
		}
		_ = host.Press(reflexKey("t"), ModControl, "")
		return finish("new_tab", "", "✓ 已新建标签页", 0, 0)

	case "关闭标签页", "关闭当前标签页", "关闭标签", "关掉这个标签", "closetab":
		if m.CheckDirectGuard(OnKeys, true) != nil {
			return ReflexResult{}
		}
		_ = host.Press(reflexKey("w"), ModControl, "")
		return finish("close_tab", "", "✓ 已关闭标签页", 0, 0)

	case "关闭窗口", "关掉当前窗口", "关闭当前窗口", "closewindow":
		if m.CheckDirectGuard(OnKeys, true) != nil {
			return ReflexResult{}
		}
		if !reflexCloseForegroundWindow() {
			_ = host.Press(reflexKey("f4"), ModOption, "")
		}
		return finish("close_window", "", "✓ 已关闭当前窗口", 0, 0)

	case "最小化", "最小化窗口", "最小化当前窗口", "minimize":
		if m.CheckDirectGuard(OnMouse|OnKeys, true) != nil {
			return ReflexResult{}
		}
		if reflexWindowShowState("minimize") {
			return finish("minimize", "", "✓ 已最小化窗口", 0, 0)
		}

	case "最大化", "最大化窗口", "全屏窗口", "maximize":
		if m.CheckDirectGuard(OnMouse|OnKeys, true) != nil {
			return ReflexResult{}
		}
		if reflexWindowShowState("maximize") {
			return finish("maximize", "", "✓ 已最大化窗口", 0, 0)
		}

	case "显示桌面", "回到桌面", "返回桌面", "showdesktop":
		if m.CheckDirectGuard(OnKeys, true) != nil {
			return ReflexResult{}
		}
		_ = host.Press(reflexKey("d"), ModCmd, "")
		return finish("show_desktop", "", "✓ 已切换显示桌面", 0, 0)

	case "切换窗口", "切一下窗口", "下一个窗口", "switchwindow":
		if m.CheckDirectGuard(OnKeys, true) != nil {
			return ReflexResult{}
		}
		_ = host.Press(reflexKey("tab"), ModOption, "")
		return finish("alt_tab", "", "✓ 已切换窗口", 0, 0)
	}

	// 4. Switch to or Close named open window ("切换到 XXX" / "关闭 XXX" / "关掉计算器")
	for _, p := range []string{"切换到", "切到", "切换至", "聚焦到", "激活窗口", "switch to "} {
		if strings.HasPrefix(low, p) {
			winQuery := strings.TrimSpace(clean[len(p):])
			winQuery = strings.TrimSuffix(winQuery, "窗口")
			winQuery = strings.TrimSpace(winQuery)
			if winQuery != "" {
				if m.CheckDirectGuard(OnMouse|OnKeys, true) != nil {
					return ReflexResult{}
				}
				ui, _ := m.getPerceptionSnapshot(ctx, false)
				if title, ok := reflexActivateMatchingWindow(ui.TopWindows, winQuery); ok {
					m.noteOpenedApp(title)
					return finish("focus_window", title, "✓ 已切换到: "+truncateRunes(title, 20), 0, 0)
				}
			}
		}
	}
	for _, p := range []string{"关闭", "关掉", "退出", "close "} {
		if strings.HasPrefix(low, p) {
			winQuery := strings.TrimSpace(clean[len(p):])
			for _, pre := range []string{"刚才打开的", "刚才的", "这个", "那个", "当前", "一下"} {
				winQuery = strings.TrimSpace(strings.TrimPrefix(winQuery, pre))
			}
			winQuery = strings.TrimSuffix(winQuery, "窗口")
			winQuery = strings.TrimSpace(winQuery)
			if winQuery != "" && !strings.Contains(winQuery, "标签") && winQuery != "当前" {
				if m.CheckDirectGuard(OnMouse|OnKeys, true) != nil {
					return ReflexResult{}
				}
				ui, _ := m.getPerceptionSnapshot(ctx, false)
				if title, ok := reflexCloseMatchingWindow(ui.TopWindows, winQuery); ok {
					return finish("close_named_window", title, "✓ 已关闭: "+truncateRunes(title, 20), 0, 0)
				}
			}
		}
	}

	// 5. Coordinate Click / Double-Click / Right-Click / Hover ("点击 XXX", "双击 XXX", "右键 XXX")
	type clickVerb struct {
		prefix string
		btn    string
		clicks int
		move   bool
		verbZh string
	}
	verbs := []clickVerb{
		{"双击一下", "left", 2, false, "双击"},
		{"双击", "left", 2, false, "双击"},
		{"double click ", "left", 2, false, "双击"},
		{"右键点击", "right", 1, false, "右键"},
		{"右键一下", "right", 1, false, "右键"},
		{"右键", "right", 1, false, "右键"},
		{"右击", "right", 1, false, "右键"},
		{"right click ", "right", 1, false, "右键"},
		{"点击一下", "left", 1, false, "点击"},
		{"点击", "left", 1, false, "点击"},
		{"点一下", "left", 1, false, "点击"},
		{"点开", "left", 1, false, "点击"},
		{"按一下", "left", 1, false, "点击"},
		{"按下", "left", 1, false, "点击"},
		{"选择", "left", 1, false, "点击"},
		{"点", "left", 1, false, "点击"},
		{"click on ", "left", 1, false, "点击"},
		{"click ", "left", 1, false, "点击"},
		{"鼠标移到", "", 0, true, "移至"},
		{"移到", "", 0, true, "移至"},
		{"悬停在", "", 0, true, "移至"},
		{"悬停", "", 0, true, "移至"},
	}
	for _, vb := range verbs {
		if strings.HasPrefix(low, vb.prefix) {
			rest := strings.TrimSpace(clean[len(vb.prefix):])
			if rest == "" {
				if !vb.move && m.CheckDirectGuard(OnMouse, true) == nil {
					cx, cy := host.Cursor()
					_ = host.Button(cmp.Or(vb.btn, "left"), true, cx, cy, max(1, vb.clicks), 0)
					_ = host.Button(cmp.Or(vb.btn, "left"), false, cx, cy, max(1, vb.clicks), 0)
					return finish("click_here", "", "✓ 已"+vb.verbZh+"当前位置", int(cx), int(cy))
				}
				continue
			}
			if m.CheckDirectGuard(OnMouse, true) != nil {
				return ReflexResult{}
			}
			if tx, ty, lbl, ok := findBestScreenTarget(ctx, m, rest); ok {
				_ = host.Move(float64(tx), float64(ty), "", 0)
				if !vb.move {
					_ = host.Button(vb.btn, true, float64(tx), float64(ty), vb.clicks, 0)
					_ = host.Button(vb.btn, false, float64(tx), float64(ty), vb.clicks, 0)
				}
				m.flashReflexTargetRing(tx, ty)
				return finish("click_target", lbl, fmt.Sprintf("✓ 已%s: %s", vb.verbZh, truncateRunes(lbl, 16)), tx, ty)
			}
			return ReflexResult{}
		}
	}

	// 6. Open / Launch App, Window, URL, or On-Screen Entry ("打开 XXX" / "启动 XXX" / "open XXX")
	for _, p := range []string{"打开一下", "打开", "启动", "运行", "open "} {
		if strings.HasPrefix(low, p) {
			rest := strings.TrimSpace(clean[len(p):])
			if rest == "" {
				continue
			}
			if m.CheckDirectGuard(OnMouse|OnKeys, true) != nil {
				return ReflexResult{}
			}
			// (a) Known Windows apps & popular sites launch instantaneously (<20ms)
			if launchedLabel, ok := reflexLaunchKnownTarget(rest); ok {
				m.noteOpenedApp(launchedLabel)
				return finish("open_target", launchedLabel, "✓ 已打开: "+launchedLabel, 0, 0)
			}
			// (b) Already-open desktop window matching name
			ui, _ := m.getPerceptionSnapshot(ctx, false)
			if title, ok := reflexActivateMatchingWindow(ui.TopWindows, rest); ok {
				m.noteOpenedApp(title)
				return finish("focus_window", title, "✓ 已切换到: "+truncateRunes(title, 20), 0, 0)
			}
			// (c) On-screen menu/tab/button matching "打开 XXX" (e.g., "打开设置", "打开文件")
			if tx, ty, lbl, ok := findBestScreenTarget(ctx, m, rest); ok {
				_ = host.Move(float64(tx), float64(ty), "", 0)
				_ = host.Button("left", true, float64(tx), float64(ty), 1, 0)
				_ = host.Button("left", false, float64(tx), float64(ty), 1, 0)
				m.flashReflexTargetRing(tx, ty)
				return finish("open_click", lbl, "✓ 已打开: "+truncateRunes(lbl, 16), tx, ty)
			}
			return ReflexResult{}
		}
	}

	return ReflexResult{}
}

// FocusWindowByQuery brings an already-open desktop window matching query to foreground without launching a new instance.
func (m *Manager) FocusWindowByQuery(ctx context.Context, query string) (string, bool) {
	if m == nil || strings.TrimSpace(query) == "" {
		return "", false
	}
	ui, _ := m.getPerceptionSnapshot(ctx, false)
	if title, ok := reflexActivateMatchingWindow(ui.TopWindows, query); ok {
		m.noteOpenedApp(title)
		return title, true
	}
	return "", false
}

// CloseWindowByQuery closes an open desktop window matching query (supports Win11 XAML/UWP windows cleanly).
func (m *Manager) CloseWindowByQuery(ctx context.Context, query string) (string, bool) {
	if m == nil || strings.TrimSpace(query) == "" {
		return "", false
	}
	ui, _ := m.getPerceptionSnapshot(ctx, false)
	return reflexCloseMatchingWindow(ui.TopWindows, query)
}

func truncateRunes(s string, limit int) string {
	rs := []rune(strings.TrimSpace(s))
	if len(rs) <= limit {
		return string(rs)
	}
	return string(rs[:limit]) + "…"
}

func (m *Manager) flashReflexTargetRing(desktopX, desktopY int) {
	if m == nil {
		return
	}
	m.mu.Lock()
	host := m.host
	m.mu.Unlock()
	if host == nil {
		return
	}
	ds := host.Displays()
	if len(ds) == 0 {
		return
	}
	d := ds[0]
	for _, cand := range ds {
		if float64(desktopX) >= cand.Rect.X && float64(desktopX) < cand.Rect.X+cand.Rect.W &&
			float64(desktopY) >= cand.Rect.Y && float64(desktopY) < cand.Rect.Y+cand.Rect.H {
			d = cand
			break
		}
	}
	f := FrameFor(d.Rect)
	if d.Rect.W <= 0 || d.Rect.H <= 0 {
		return
	}
	fx := ((float64(desktopX) - d.Rect.X) / d.Rect.W) * float64(f.wide())
	fy := ((float64(desktopY) - d.Rect.Y) / d.Rect.H) * float64(f.H)
	raw, err := json.Marshal(map[string]any{
		"type":       "circle",
		"x":          fx,
		"y":          fy,
		"radius":     20,
		"color":      "#22c55e",
		"line_width": 3,
	})
	if err == nil {
		if cmd, perr := ParseCommand(raw); perr == nil {
			_ = host.Draw(cmd, f)
			time.AfterFunc(420*time.Millisecond, func() {
				if !m.IsSubloopActive() {
					host.ClearDrawings()
				}
			})
		}
	}
}
