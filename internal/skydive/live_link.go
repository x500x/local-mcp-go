package skydive

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/x500x/local-mcp-go/internal/skydive/driver"
	"github.com/x500x/local-mcp-go/internal/skydive/turn"
)

// LiveFlavor identifies the full-duplex realtime multimodal WebSocket wire protocol.
type LiveFlavor string

const (
	LiveFlavorGemini LiveFlavor = "gemini_live"
	LiveFlavorOpenAI LiveFlavor = "openai_realtime"

	defaultGeminiLiveEndpoint = "wss://generativelanguage.googleapis.com/ws/google.ai.generativelanguage.v1beta.GenerativeService.BidiGenerateContent"
	defaultOpenAIRealtimeWS   = "wss://api.openai.com/v1/realtime"

	liveScreenTickInterval      = 650 * time.Millisecond // ~1.5 FPS incremental screen scan
	liveGeminiHeartbeatInterval = 4 * time.Second        // periodic keep-warm frame for Gemini Live when static
	livePostActionFrameDelay    = 140 * time.Millisecond // quick post-click/type visual confirmation push
)

// LiveLinkOptions configures a native full-duplex realtime multimodal streaming session
// (Gemini Live BidiGenerateContent or OpenAI Realtime /v1/realtime).
type LiveLinkOptions struct {
	BaseURL      string
	APIKey       string
	Account      string
	Model        string
	VoiceName    string // optional voice override (e.g. "Aoede"/"Puck" for Gemini, "alloy"/"marin" for OpenAI)
	SilentVoice  bool   // authentic Skydive silent mode: act directly without generating spoken TTS audio
	Instructions string
	Platform     string
	Privacy      *PrivacyHook
	AudioGuard   *AudioGuard

	PlayAudio    func(pcm []byte, sampleRate, channels int) error
	FlushAudio   func()
	OnHeard      func(text string)
	OnReplyDelta func(fullText string, done bool)
	OnStep       func(driver.Step)
}

// IsLiveRealtimeModel reports whether a model ID or mode naturally targets a full-duplex Live / Realtime WebSocket.
func IsLiveRealtimeModel(model string) bool {
	low := strings.ToLower(strings.TrimSpace(model))
	if low == "" || strings.HasPrefix(low, "sd-") {
		return false
	}
	return strings.Contains(low, "realtime") ||
		strings.Contains(low, "-live") ||
		strings.Contains(low, "live-") ||
		strings.Contains(low, "native-audio")
}

// DetectLiveFlavor selects Gemini Live BidiGenerateContent vs OpenAI Realtime /v1/realtime
// from the configured gateway URL, model ID, and API key prefix.
func DetectLiveFlavor(baseURL, model, apiKey string) LiveFlavor {
	u := strings.ToLower(strings.TrimSpace(baseURL))
	m := strings.ToLower(strings.TrimSpace(model))
	k := strings.TrimSpace(apiKey)

	if strings.Contains(u, "bidigeneratecontent") || strings.Contains(u, "generativelanguage.googleapis.com") || strings.Contains(u, "aiplatform.googleapis.com") {
		return LiveFlavorGemini
	}
	if strings.Contains(u, "/v1/realtime") || strings.Contains(u, "api.openai.com") || strings.Contains(u, "dashscope.aliyuncs.com") {
		return LiveFlavorOpenAI
	}
	if strings.HasPrefix(m, "gemini-") || strings.HasPrefix(m, "models/gemini-") {
		return LiveFlavorGemini
	}
	if strings.HasPrefix(k, "AIza") && (m == "" || strings.Contains(m, "gemini")) {
		return LiveFlavorGemini
	}
	return LiveFlavorOpenAI
}

func resolveLiveAPIKey(explicit string, flavor LiveFlavor) string {
	if k := strings.TrimSpace(explicit); k != "" {
		return k
	}
	if flavor == LiveFlavorGemini {
		for _, env := range []string{"GEMINI_API_KEY", "GOOGLE_API_KEY", "SKYDIVE_API_KEY"} {
			if v := strings.TrimSpace(os.Getenv(env)); v != "" {
				return v
			}
		}
	} else {
		for _, env := range []string{"OPENAI_API_KEY", "DASHSCOPE_API_KEY", "SKYDIVE_API_KEY"} {
			if v := strings.TrimSpace(os.Getenv(env)); v != "" {
				return v
			}
		}
	}
	return ""
}

func isLocalPortOpenFast(hostPort string, timeout time.Duration) bool {
	c, err := net.DialTimeout("tcp", hostPort, timeout)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func resolveLiveEndpointAndHeaders(baseURL, model, apiKey, account string, flavor LiveFlavor) (wsURL string, headers http.Header, normModel string, err error) {
	headers = make(http.Header)
	rawBase := strings.TrimSpace(baseURL)
	key := resolveLiveAPIKey(apiKey, flavor)
	normModel = strings.TrimSpace(model)

	if flavor == LiveFlavorGemini {
		if normModel == "" {
			normModel = "models/gemini-2.5-flash-native-audio-preview-12-2025"
		} else if !strings.HasPrefix(normModel, "models/") && !strings.Contains(normModel, "/") {
			normModel = "models/" + normModel
		}

		// Use Google's official BidiGenerateContent WS when BaseURL is empty, googleapis, or DefaultMagpieGateway without a local listener when an AIza key is present.
		useOfficialGoogle := rawBase == "" ||
			strings.Contains(strings.ToLower(rawBase), "generativelanguage.googleapis.com") ||
			(rawBase == DefaultMagpieGateway && (strings.HasPrefix(key, "AIza") || !isLocalPortOpenFast("127.0.0.1:3425", 35*time.Millisecond)))

		if useOfficialGoogle && !strings.HasPrefix(strings.ToLower(rawBase), "ws://") && !strings.HasPrefix(strings.ToLower(rawBase), "wss://") {
			wsURL = defaultGeminiLiveEndpoint
		} else {
			u, perr := url.Parse(rawBase)
			if perr != nil {
				return "", nil, "", perr
			}
			switch strings.ToLower(u.Scheme) {
			case "http":
				u.Scheme = "ws"
			case "https":
				u.Scheme = "wss"
			case "ws", "wss":
			default:
				return "", nil, "", fmt.Errorf("unsupported live gateway URL scheme %q", u.Scheme)
			}
			p := strings.TrimRight(u.Path, "/")
			if p == "" || p == "/v1" || p == "/v1beta" {
				u.Path = "/ws/google.ai.generativelanguage.v1beta.GenerativeService.BidiGenerateContent"
			}
			wsURL = u.String()
		}

		if key != "" {
			u, perr := url.Parse(wsURL)
			if perr == nil {
				q := u.Query()
				if q.Get("key") == "" && strings.Contains(strings.ToLower(u.Host), "googleapis.com") {
					q.Set("key", key)
					u.RawQuery = q.Encode()
					wsURL = u.String()
				}
			}
			headers.Set("x-goog-api-key", key)
			if !strings.Contains(strings.ToLower(wsURL), "googleapis.com") {
				headers.Set("Authorization", "Bearer "+key)
			}
		}
		if acc := strings.TrimSpace(account); acc != "" {
			headers.Set("X-Magpie-Account", acc)
		}
		return wsURL, headers, normModel, nil
	}

	// OpenAI Realtime /v1/realtime (compatible with OpenAI, Qwen-Omni Realtime, Magpie Realtime WS)
	if normModel == "" {
		normModel = "gpt-4o-realtime-preview"
	}
	useOfficialOpenAI := rawBase == "" ||
		(rawBase == DefaultMagpieGateway && !isLocalPortOpenFast("127.0.0.1:3425", 35*time.Millisecond) && key != "")
	if useOfficialOpenAI {
		wsURL = defaultOpenAIRealtimeWS
	} else {
		if rawBase == "" {
			rawBase = DefaultMagpieGateway
		}
		u, perr := url.Parse(rawBase)
		if perr != nil {
			return "", nil, "", perr
		}
		switch strings.ToLower(u.Scheme) {
		case "http":
			u.Scheme = "ws"
		case "https":
			u.Scheme = "wss"
		case "ws", "wss":
		default:
			return "", nil, "", fmt.Errorf("unsupported realtime URL scheme %q", u.Scheme)
		}
		p := strings.TrimRight(u.Path, "/")
		switch {
		case p == "":
			u.Path = "/v1/realtime"
		case p == "/v1":
			u.Path = "/v1/realtime"
		case strings.HasSuffix(p, "/chat/completions"):
			u.Path = strings.TrimSuffix(p, "/chat/completions") + "/realtime"
		}
		wsURL = u.String()
	}

	u, perr := url.Parse(wsURL)
	if perr != nil {
		return "", nil, "", perr
	}
	q := u.Query()
	if q.Get("model") == "" && normModel != "" {
		q.Set("model", normModel)
		u.RawQuery = q.Encode()
	}
	wsURL = u.String()

	if key == "" && strings.Contains(wsURL, "127.0.0.1:3425") {
		key = "magpie"
	}
	if key != "" {
		headers.Set("Authorization", "Bearer "+key)
	}
	headers.Set("OpenAI-Beta", "realtime=v1")
	if acc := strings.TrimSpace(account); acc != "" {
		headers.Set("X-Magpie-Account", acc)
	}
	return wsURL, headers, normModel, nil
}

type liveLink struct {
	opts      LiveLinkOptions
	on        LinkEvents
	sessionID string
	flavor    LiveFlavor

	mu           sync.Mutex
	ctx          context.Context
	cancel       context.CancelFunc
	ws           *liveWSConn
	offerContext string
	normModel    string
	closed       bool

	setupReadyCh chan struct{}
	setupOnce    sync.Once
	setupErr     error

	audioCh     chan []byte
	forceShotCh chan struct{}

	joinerMu     sync.Mutex
	joiner       turn.Joiner
	stillWaiters map[string]chan *turn.Still

	cmdMu       sync.Mutex
	cmdSeq      atomic.Int64
	cmdWaiters  map[string]chan Result
	lastFrameW  int
	lastFrameH  int
	lastFrameAt time.Time

	replyMu        sync.Mutex
	replyBuf       strings.Builder
	heardBuf       strings.Builder
	stepNum        int
	turnAudioStart time.Time
	modelSpeaking  atomic.Bool

	oaiFrameItemIDs []string
}

// NewLiveLink creates a full-duplex realtime multimodal Link implementing Skydive's Link,
// BargeInNotifiable, and NativeAudioLink interfaces.
func NewLiveLink(opts LiveLinkOptions, on LinkEvents) (Link, string) {
	ctx, cancel := context.WithCancel(context.Background())
	sid := "sd_live_" + newID()
	if opts.Platform == "" {
		opts.Platform = PlatformName()
	}
	flavor := DetectLiveFlavor(opts.BaseURL, opts.Model, opts.APIKey)
	return &liveLink{
		opts:         opts,
		on:           on,
		sessionID:    sid,
		flavor:       flavor,
		ctx:          ctx,
		cancel:       cancel,
		setupReadyCh: make(chan struct{}),
		audioCh:      make(chan []byte, 64),
		forceShotCh:  make(chan struct{}, 1),
		stillWaiters: make(map[string]chan *turn.Still),
		cmdWaiters:   make(map[string]chan Result),
		lastFrameW:   1280,
		lastFrameH:   720,
	}, sid
}

func (l *liveLink) NativeAudioOutput() bool {
	return true
}

func (l *liveLink) Offer(_ context.Context) (string, error) {
	return activeAudioSDP, nil
}

// BindOffer connects the WebSocket, sends the initial Gemini Live setup / OpenAI Realtime session.update
// handshake with native desktop tool declarations, and waits for setupComplete / session.created.
func (l *liveLink) BindOffer(offerBody string) (statusCode int, answerBody string) {
	var parsed struct {
		Session struct {
			Model   string `json:"model"`
			Context string `json:"context"`
		} `json:"session"`
	}
	_ = json.Unmarshal([]byte(offerBody), &parsed)

	model := cmp.Or(strings.TrimSpace(l.opts.Model), strings.TrimSpace(parsed.Session.Model))
	l.flavor = DetectLiveFlavor(l.opts.BaseURL, model, l.opts.APIKey)

	wsURL, headers, normModel, err := resolveLiveEndpointAndHeaders(
		l.opts.BaseURL,
		model,
		l.opts.APIKey,
		l.opts.Account,
		l.flavor,
	)
	if err != nil {
		return http.StatusBadRequest, fmt.Sprintf(`{"error":{"message":%q}}`, err.Error())
	}

	dctx, cancel := context.WithTimeout(l.ctx, 20*time.Second)
	defer cancel()
	ws, err := dialLiveWS(dctx, wsURL, headers)
	if err != nil {
		return http.StatusBadGateway, fmt.Sprintf(`{"error":{"message":%q}}`, err.Error())
	}

	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		_ = ws.Close()
		return http.StatusGone, `{"error":{"message":"session closed"}}`
	}
	l.ws = ws
	l.normModel = normModel
	l.offerContext = parsed.Session.Context
	l.mu.Unlock()

	sysPrompt := l.buildLiveSystemInstruction(parsed.Session.Context)
	if err := l.sendInitialSetup(ws, normModel, sysPrompt); err != nil {
		_ = ws.Close()
		return http.StatusBadGateway, fmt.Sprintf(`{"error":{"message":%q}}`, err.Error())
	}

	go l.readLoop(ws)

	// Wait up to 12s for setupComplete (Gemini Live) or session.created / session.updated (OpenAI Realtime).
	select {
	case <-l.setupReadyCh:
		if l.setupErr != nil {
			_ = ws.Close()
			return http.StatusBadGateway, fmt.Sprintf(`{"error":{"message":%q}}`, l.setupErr.Error())
		}
	case <-dctx.Done():
		_ = ws.Close()
		return http.StatusGatewayTimeout, `{"error":{"message":"timed out waiting for realtime WebSocket session handshake"}}`
	}

	go l.audioUplinkLoop(ws)
	go l.screenStreamLoop(ws)

	ans, _ := json.Marshal(map[string]any{
		"session":   map[string]any{"id": l.sessionID, "model": normModel, "flavor": string(l.flavor)},
		"transport": map[string]any{"type": "webrtc", "sdp": activeAudioSDP},
	})
	return http.StatusCreated, string(ans)
}

func (l *liveLink) Answer(_ string) error {
	if l.on.Open != nil {
		go l.on.Open()
	}
	created, _ := json.Marshal(map[string]any{
		"type":    "session.created",
		"session": map[string]any{"id": l.sessionID},
	})
	if l.on.Message != nil {
		go l.on.Message(created)
	}
	l.requestImmediateScreenPush()
	return nil
}

func (l *liveLink) markSetupDone(err error) {
	l.setupOnce.Do(func() {
		l.setupErr = err
		close(l.setupReadyCh)
	})
}

func (l *liveLink) buildLiveSystemInstruction(engineContext string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are Skydive, a real-time desktop computer-use agent running on %s.\n", l.opts.Platform)
	if l.opts.SilentVoice {
		b.WriteString("You continuously receive live desktop screen frames and the user's live microphone voice, and you execute desktop actions silently and immediately with your tools (matching OpenAI Skydive: no conversational chatter or narration; use draw_ink on screen or a brief 1-line note only when answering a direct question).\n")
	} else {
		b.WriteString("You continuously receive live desktop screen frames and the user's live microphone voice, and you speak back naturally and concisely while operating the desktop immediately with your tools.\n")
	}
	b.WriteString("Coordinate system: All tool x, y, x1, y1, x2, y2 coordinates use a normalized 0..1000 grid across the latest screenshot frame (0,0 = top-left corner, 1000,1000 = bottom-right corner). If a black multi-display thumbnail strip is visible along the right edge, clicking a monitor thumbnail there switches to that display.\n")
	if !l.opts.SilentVoice {
		b.WriteString("Keep spoken responses brief, natural, and conversational (1-2 short sentences) while acting directly when asked.\n")
	}
	if ctxTxt := strings.TrimSpace(engineContext); ctxTxt != "" {
		b.WriteString("\nSession environment:\n")
		b.WriteString(ctxTxt)
		b.WriteString("\n")
	}
	if extra := strings.TrimSpace(l.opts.Instructions); extra != "" {
		b.WriteString("\nAdditional user instructions:\n")
		b.WriteString(extra)
		b.WriteString("\n")
	}
	return b.String()
}

func (l *liveLink) sendInitialSetup(ws *liveWSConn, normModel, sysPrompt string) error {
	decls := buildLiveToolSchemas()
	if l.flavor == LiveFlavorGemini {
		respMods := []string{"AUDIO"}
		if l.opts.SilentVoice {
			respMods = []string{"TEXT"}
		}
		genCfg := map[string]any{
			"responseModalities": respMods,
		}
		if !l.opts.SilentVoice {
			if v := strings.TrimSpace(l.opts.VoiceName); v != "" {
				genCfg["speechConfig"] = map[string]any{
					"voiceConfig": map[string]any{
						"prebuiltVoiceConfig": map[string]any{"voiceName": v},
					},
				}
			}
		}
		setupObj := map[string]any{
			"model":                   normModel,
			"generationConfig":        genCfg,
			"systemInstruction":       map[string]any{"parts": []map[string]any{{"text": sysPrompt}}},
			"inputAudioTranscription": map[string]any{},
			"tools": []map[string]any{
				{"functionDeclarations": decls},
			},
		}
		if !l.opts.SilentVoice {
			setupObj["outputAudioTranscription"] = map[string]any{}
		}
		return ws.WriteJSON(map[string]any{"setup": setupObj})
	}

	// OpenAI Realtime session.update
	oaiTools := make([]map[string]any, 0, len(decls))
	for _, d := range decls {
		oaiTools = append(oaiTools, map[string]any{
			"type":        "function",
			"name":        d["name"],
			"description": d["description"],
			"parameters":  d["parameters"],
		})
	}
	mods := []string{"text", "audio"}
	if l.opts.SilentVoice {
		mods = []string{"text"}
	}
	voice := cmp.Or(strings.TrimSpace(l.opts.VoiceName), "alloy")
	upd := map[string]any{
		"type": "session.update",
		"session": map[string]any{
			"modalities":          mods,
			"instructions":        sysPrompt,
			"voice":               voice,
			"input_audio_format":  "pcm16",
			"output_audio_format": "pcm16",
			"turn_detection": map[string]any{
				"type":                "server_vad",
				"threshold":           0.5,
				"prefix_padding_ms":   200,
				"silence_duration_ms": 280,
			},
			"tools":       oaiTools,
			"tool_choice": "auto",
		},
	}
	return ws.WriteJSON(upd)
}

func buildLiveToolSchemas() []map[string]any {
	return []map[string]any{
		{
			"name":        "mouse_click",
			"description": "Click on the desktop at normalized 0..1000 coordinates (x, y).",
			"parameters": map[string]any{
				"type":     "object",
				"required": []string{"x", "y"},
				"properties": map[string]any{
					"x":      map[string]any{"type": "number", "description": "Horizontal position 0..1000 across the screenshot."},
					"y":      map[string]any{"type": "number", "description": "Vertical position 0..1000 across the screenshot."},
					"button": map[string]any{"type": "string", "enum": []string{"left", "right", "middle"}},
					"clicks": map[string]any{"type": "integer", "description": "1 for single click, 2 for double click."},
				},
			},
		},
		{
			"name":        "mouse_move",
			"description": "Move the mouse cursor to normalized 0..1000 coordinates (x, y).",
			"parameters": map[string]any{
				"type":     "object",
				"required": []string{"x", "y"},
				"properties": map[string]any{
					"x": map[string]any{"type": "number"},
					"y": map[string]any{"type": "number"},
				},
			},
		},
		{
			"name":        "mouse_drag",
			"description": "Drag from (x1, y1) to (x2, y2) in normalized 0..1000 coordinates.",
			"parameters": map[string]any{
				"type":     "object",
				"required": []string{"x1", "y1", "x2", "y2"},
				"properties": map[string]any{
					"x1":     map[string]any{"type": "number"},
					"y1":     map[string]any{"type": "number"},
					"x2":     map[string]any{"type": "number"},
					"y2":     map[string]any{"type": "number"},
					"button": map[string]any{"type": "string", "enum": []string{"left", "right", "middle"}},
				},
			},
		},
		{
			"name":        "mouse_scroll",
			"description": "Scroll wheel at normalized 0..1000 coordinates (x, y). Positive dy scrolls down, negative dy scrolls up.",
			"parameters": map[string]any{
				"type":     "object",
				"required": []string{"dy"},
				"properties": map[string]any{
					"x":  map[string]any{"type": "number"},
					"y":  map[string]any{"type": "number"},
					"dx": map[string]any{"type": "number"},
					"dy": map[string]any{"type": "number"},
				},
			},
		},
		{
			"name":        "type_text",
			"description": "Type UTF-8 text into the currently focused desktop input.",
			"parameters": map[string]any{
				"type":     "object",
				"required": []string{"text"},
				"properties": map[string]any{
					"text":        map[string]any{"type": "string"},
					"press_enter": map[string]any{"type": "boolean"},
				},
			},
		},
		{
			"name":        "press_keys",
			"description": "Press a key or keyboard shortcut chord (e.g. [\"ctrl\",\"l\"], [\"alt\",\"tab\"], [\"enter\"], [\"escape\"]).",
			"parameters": map[string]any{
				"type":     "object",
				"required": []string{"keys"},
				"properties": map[string]any{
					"keys": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
			},
		},
		{
			"name":        "annotate_screen",
			"description": "Draw a non-intrusive transparent visual highlight or callout label on the user's screen.",
			"parameters": map[string]any{
				"type":     "object",
				"required": []string{"shape", "x", "y"},
				"properties": map[string]any{
					"shape": map[string]any{"type": "string", "enum": []string{"circle", "rect", "line", "platter"}},
					"x":     map[string]any{"type": "number"},
					"y":     map[string]any{"type": "number"},
					"x2":    map[string]any{"type": "number"},
					"y2":    map[string]any{"type": "number"},
					"text":  map[string]any{"type": "string"},
					"color": map[string]any{"type": "string"},
				},
			},
		},
		{
			"name":        "clear_annotations",
			"description": "Clear all on-screen visual annotations.",
			"parameters": map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			"name":        "wait_ms",
			"description": "Pause briefly for an app animation or page load (50..5000 ms).",
			"parameters": map[string]any{
				"type":     "object",
				"required": []string{"ms"},
				"properties": map[string]any{
					"ms": map[string]any{"type": "integer"},
				},
			},
		},
	}
}

// OnUserBargeIn is called by Engine when local acoustic barge-in detects the user speaking over model playback.
func (l *liveLink) OnUserBargeIn() {
	if l.opts.FlushAudio != nil {
		l.opts.FlushAudio()
	}
	wasSpeaking := l.modelSpeaking.Swap(false)
	l.mu.Lock()
	ws := l.ws
	closed := l.closed
	l.mu.Unlock()
	if !closed && ws != nil && wasSpeaking && l.flavor == LiveFlavorOpenAI {
		_ = ws.WriteJSON(map[string]any{"type": "response.cancel"})
	}
}

func (l *liveLink) Video(_ []byte, _ time.Time) bool { return true }

// Audio receives continuous 20ms 16 kHz mono s16le microphone frames from Engine.Sound,
// runs rolling speaker-lock verification via AudioGuard, and enqueues for non-blocking WS uplink.
func (l *liveLink) Audio(pcm16k []byte, at time.Time) {
	if len(pcm16k) == 0 {
		return
	}
	l.mu.Lock()
	closed := l.closed
	l.mu.Unlock()
	if closed {
		return
	}

	var frames [][]byte
	if l.opts.AudioGuard != nil {
		frames = l.opts.AudioGuard.FilterLiveStream16K(pcm16k, at)
	} else {
		frames = [][]byte{pcm16k}
	}
	for _, fr := range frames {
		if len(fr) == 0 {
			continue
		}
		cp := bytes.Clone(fr)
		select {
		case l.audioCh <- cp:
		default:
			// Drop oldest 20ms packet on extreme backpressure so latency never accumulates.
			select {
			case <-l.audioCh:
			default:
			}
			select {
			case l.audioCh <- cp:
			default:
			}
		}
	}
}

func (l *liveLink) audioUplinkLoop(ws *liveWSConn) {
	for {
		select {
		case <-l.ctx.Done():
			return
		case first := <-l.audioCh:
			// Coalesce up to 3 immediately queued 20ms frames (max 60ms) into one WebSocket write if backlogged.
			buf := first
			for i := 0; i < 2; i++ {
				select {
				case next := <-l.audioCh:
					buf = append(buf, next...)
				default:
					i = 2
				}
			}
			if l.flavor == LiveFlavorGemini {
				b64 := base64.StdEncoding.EncodeToString(buf)
				_ = ws.WriteJSON(map[string]any{
					"realtimeInput": map[string]any{
						"audio": map[string]any{
							"mimeType": "audio/pcm;rate=16000",
							"data":     b64,
						},
					},
				})
			} else {
				pcm24k := upsample16kTo24kS16LE(buf)
				if len(pcm24k) > 0 {
					b64 := base64.StdEncoding.EncodeToString(pcm24k)
					_ = ws.WriteJSON(map[string]any{
						"type":  "input_audio_buffer.append",
						"audio": b64,
					})
				}
			}
		}
	}
}

func (l *liveLink) requestImmediateScreenPush() {
	select {
	case l.forceShotCh <- struct{}{}:
	default:
	}
}

func (l *liveLink) requestEngineStill(ctx context.Context) (*turn.Still, error) {
	if l.on.Message == nil {
		return nil, errors.New("engine link callback nil")
	}
	reqID := "ls_" + newID()
	waitCh := make(chan *turn.Still, 1)
	l.joinerMu.Lock()
	l.stillWaiters[reqID] = waitCh
	l.joinerMu.Unlock()
	defer func() {
		l.joinerMu.Lock()
		delete(l.stillWaiters, reqID)
		l.joinerMu.Unlock()
	}()

	reqBytes := (turn.Request{ID: reqID, Quiet: 0, Most: 0}).JSON()
	go l.on.Message(reqBytes)

	tctx, cancel := context.WithTimeout(ctx, 1800*time.Millisecond)
	defer cancel()
	select {
	case <-tctx.Done():
		return nil, tctx.Err()
	case st := <-waitCh:
		if st == nil {
			return nil, errors.New("nil still")
		}
		if st.Code != "" {
			return nil, fmt.Errorf("%s: %s", st.Code, st.Message)
		}
		return st, nil
	}
}

const liveGridW, liveGridH = 24, 14

type screenGridSig [liveGridW * liveGridH][3]uint8

func computeJPEGGridSignature(jpegBytes []byte) (sig screenGridSig, ok bool) {
	img, err := decodeJPEGFast(jpegBytes)
	if err != nil || img == nil {
		return sig, false
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < liveGridW || h < liveGridH {
		return sig, false
	}
	idx := 0
	for gy := 0; gy < liveGridH; gy++ {
		py := b.Min.Y + ((gy*2+1)*h)/(liveGridH*2)
		for gx := 0; gx < liveGridW; gx++ {
			px := b.Min.X + ((gx*2+1)*w)/(liveGridW*2)
			r, g, bl, _ := img.At(px, py).RGBA()
			sig[idx] = [3]uint8{uint8(r >> 8), uint8(g >> 8), uint8(bl >> 8)}
			idx++
		}
	}
	return sig, true
}

func decodeJPEGFast(jpegBytes []byte) (image.Image, error) {
	img, _, err := image.Decode(bytes.NewReader(jpegBytes))
	return img, err
}

func screenGridChanged(prev, cur screenGridSig) bool {
	var totalDiff float64
	var maxPatch float64
	for i := range cur {
		dr := math.Abs(float64(cur[i][0]) - float64(prev[i][0]))
		dg := math.Abs(float64(cur[i][1]) - float64(prev[i][1]))
		db := math.Abs(float64(cur[i][2]) - float64(prev[i][2]))
		patch := (dr + dg + db) / 3.0
		totalDiff += patch
		if patch > maxPatch {
			maxPatch = patch
		}
	}
	meanDiff := totalDiff / float64(len(cur))
	return meanDiff >= 2.2 || maxPatch >= 18.0
}

func (l *liveLink) screenStreamLoop(ws *liveWSConn) {
	tk := time.NewTicker(liveScreenTickInterval)
	defer tk.Stop()

	var haveSig bool
	var lastSig screenGridSig
	var lastSentAt time.Time

	pushOnce := func(forced bool) {
		st, err := l.requestEngineStill(l.ctx)
		if err != nil || st == nil || len(st.Data) == 0 {
			return
		}
		jpg := st.Data
		if p := l.opts.Privacy; p != nil && p.Enabled != nil && p.Enabled() && p.MaskJPEG != nil {
			jpg = p.MaskJPEG(jpg)
		}

		l.cmdMu.Lock()
		if st.Width > 0 && st.Height > 0 {
			l.lastFrameW = st.Width
			l.lastFrameH = st.Height
		}
		if !st.At.IsZero() {
			l.lastFrameAt = st.At
		} else {
			l.lastFrameAt = time.Now()
		}
		l.cmdMu.Unlock()

		sig, sigOK := computeJPEGGridSignature(jpg)
		changed := !haveSig || forced || !sigOK || screenGridChanged(lastSig, sig)
		if !changed {
			if l.flavor == LiveFlavorGemini && time.Since(lastSentAt) >= liveGeminiHeartbeatInterval {
				changed = true
			}
		}
		if !changed {
			return
		}
		if sigOK {
			lastSig = sig
			haveSig = true
		}
		lastSentAt = time.Now()

		b64 := base64.StdEncoding.EncodeToString(jpg)
		if l.flavor == LiveFlavorGemini {
			_ = ws.WriteJSON(map[string]any{
				"realtimeInput": map[string]any{
					"video": map[string]any{
						"mimeType": "image/jpeg",
						"data":     b64,
					},
				},
			})
			return
		}

		// OpenAI Realtime incremental desktop frame item with rolling window pruning (keep latest 3 frames).
		itemID := "sdframe_" + strings.ReplaceAll(newID(), "-", "")[:20]
		_ = ws.WriteJSON(map[string]any{
			"type": "conversation.item.create",
			"item": map[string]any{
				"id":   itemID,
				"type": "message",
				"role": "user",
				"content": []map[string]any{
					{
						"type":      "input_image",
						"image_url": "data:image/jpeg;base64," + b64,
					},
				},
			},
		})
		l.mu.Lock()
		l.oaiFrameItemIDs = append(l.oaiFrameItemIDs, itemID)
		var evict []string
		for len(l.oaiFrameItemIDs) > 3 {
			evict = append(evict, l.oaiFrameItemIDs[0])
			l.oaiFrameItemIDs = l.oaiFrameItemIDs[1:]
		}
		l.mu.Unlock()
		for _, oldID := range evict {
			_ = ws.WriteJSON(map[string]any{
				"type":    "conversation.item.delete",
				"item_id": oldID,
			})
		}
	}

	for {
		select {
		case <-l.ctx.Done():
			return
		case <-l.forceShotCh:
			pushOnce(true)
		case <-tk.C:
			pushOnce(false)
		}
	}
}

// Send handles events emitted by Skydive's Engine back to the Link:
// - computer.still (reassembled via turn.Joiner for screenStreamLoop)
// - computer.command.results (unblocks pending closed-loop desktop tool calls)
// - input.text.append (sends user typed instructions into the active Live/Realtime session)
// - session.close
func (l *liveLink) Send(b []byte) error {
	var hdr struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(b, &hdr) != nil {
		return nil
	}

	switch hdr.Type {
	case "session.close":
		return nil

	case turn.StillEvent:
		l.joinerMu.Lock()
		st, err := l.joiner.Add(b)
		var ch chan *turn.Still
		if st != nil {
			ch = l.stillWaiters[st.ID]
		}
		l.joinerMu.Unlock()
		if err == nil && st != nil && ch != nil {
			select {
			case ch <- st:
			default:
			}
		}
		return nil

	case "computer.command.results":
		var parsed struct {
			Results []Result `json:"results"`
		}
		if json.Unmarshal(b, &parsed) == nil {
			l.cmdMu.Lock()
			for _, r := range parsed.Results {
				if ch, ok := l.cmdWaiters[r.ID]; ok {
					select {
					case ch <- r:
					default:
					}
				}
			}
			l.cmdMu.Unlock()
		}
		return nil

	case "input.text.append":
		var parsed struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(b, &parsed) != nil {
			return nil
		}
		txt := strings.TrimSpace(parsed.Text)
		if txt == "" {
			return nil
		}
		if txt == turn.StopText {
			l.OnUserBargeIn()
			return nil
		}
		if p := l.opts.Privacy; p != nil && p.Enabled != nil && p.Enabled() && p.MaskText != nil {
			txt = p.MaskText(txt)
		}
		l.requestImmediateScreenPush()

		l.mu.Lock()
		ws := l.ws
		closed := l.closed
		l.mu.Unlock()
		if closed || ws == nil {
			return nil
		}
		if l.flavor == LiveFlavorGemini {
			return ws.WriteJSON(map[string]any{
				"clientContent": map[string]any{
					"turns": []map[string]any{
						{
							"role":  "user",
							"parts": []map[string]any{{"text": txt}},
						},
					},
					"turnComplete": true,
				},
			})
		}
		if err := ws.WriteJSON(map[string]any{
			"type": "conversation.item.create",
			"item": map[string]any{
				"type": "message",
				"role": "user",
				"content": []map[string]any{
					{"type": "input_text", "text": txt},
				},
			},
		}); err != nil {
			return err
		}
		return ws.WriteJSON(map[string]any{"type": "response.create"})
	}
	return nil
}

func (l *liveLink) readLoop(ws *liveWSConn) {
	for {
		_, payload, err := ws.ReadMessage()
		if err != nil {
			l.markSetupDone(err)
			l.mu.Lock()
			wasClosed := l.closed
			l.mu.Unlock()
			if !wasClosed && !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				if l.on.Down != nil {
					go l.on.Down(err.Error())
				}
			}
			return
		}
		if len(payload) == 0 {
			continue
		}
		if l.flavor == LiveFlavorGemini {
			l.handleGeminiMessage(ws, payload)
		} else {
			l.handleOpenAIMessage(ws, payload)
		}
	}
}

func parsePCMRateFromMime(mime string, fallback int) int {
	for _, part := range strings.Split(strings.ToLower(mime), ";") {
		part = strings.TrimSpace(part)
		if val, ok := strings.CutPrefix(part, "rate="); ok {
			if r, err := strconv.Atoi(strings.TrimSpace(val)); err == nil && r >= 8000 && r <= 96000 {
				return r
			}
		}
	}
	return fallback
}

func (l *liveLink) handleGeminiMessage(ws *liveWSConn, raw []byte) {
	var msg struct {
		SetupComplete json.RawMessage `json:"setupComplete"`
		Error         *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Status  string `json:"status"`
		} `json:"error"`
		ServerContent *struct {
			Interrupted  bool `json:"interrupted"`
			TurnComplete bool `json:"turnComplete"`
			ModelTurn    *struct {
				Parts []struct {
					Text       string `json:"text"`
					Thought    bool   `json:"thought"`
					InlineData *struct {
						MimeType string `json:"mimeType"`
						Data     string `json:"data"`
					} `json:"inlineData"`
				} `json:"parts"`
			} `json:"modelTurn"`
			InputTranscription *struct {
				Text string `json:"text"`
			} `json:"inputTranscription"`
			OutputTranscription *struct {
				Text string `json:"text"`
			} `json:"outputTranscription"`
		} `json:"serverContent"`
		ToolCall *struct {
			FunctionCalls []struct {
				ID   string         `json:"id"`
				Name string         `json:"name"`
				Args map[string]any `json:"args"`
			} `json:"functionCalls"`
		} `json:"toolCall"`
		ToolCallCancellation *struct {
			IDs []string `json:"ids"`
		} `json:"toolCallCancellation"`
	}
	if json.Unmarshal(raw, &msg) != nil {
		return
	}

	if msg.Error != nil && msg.Error.Message != "" {
		err := fmt.Errorf("Gemini Live error (%s/%d): %s", msg.Error.Status, msg.Error.Code, msg.Error.Message)
		l.markSetupDone(err)
		if l.on.Down != nil {
			go l.on.Down(err.Error())
		}
		return
	}
	if len(msg.SetupComplete) > 0 {
		l.markSetupDone(nil)
		return
	}

	if sc := msg.ServerContent; sc != nil {
		if sc.Interrupted {
			l.modelSpeaking.Store(false)
			if l.opts.FlushAudio != nil {
				l.opts.FlushAudio()
			}
			l.replyMu.Lock()
			l.replyBuf.Reset()
			l.replyMu.Unlock()
		}

		if sc.InputTranscription != nil && sc.InputTranscription.Text != "" {
			l.replyMu.Lock()
			l.heardBuf.WriteString(sc.InputTranscription.Text)
			curHeard := strings.TrimSpace(l.heardBuf.String())
			l.replyMu.Unlock()
			if curHeard != "" && l.opts.OnHeard != nil {
				l.opts.OnHeard(curHeard)
			}
		}

		if sc.OutputTranscription != nil && sc.OutputTranscription.Text != "" {
			l.appendReplyDelta(sc.OutputTranscription.Text)
		}

		if sc.ModelTurn != nil {
			for _, p := range sc.ModelTurn.Parts {
				if p.InlineData != nil && p.InlineData.Data != "" && strings.HasPrefix(strings.ToLower(p.InlineData.MimeType), "audio/pcm") {
					pcm, err := base64.StdEncoding.DecodeString(p.InlineData.Data)
					if err == nil && len(pcm) > 0 {
						rate := parsePCMRateFromMime(p.InlineData.MimeType, 24000)
						l.modelSpeaking.Store(true)
						if l.opts.PlayAudio != nil {
							_ = l.opts.PlayAudio(pcm, rate, 1)
						}
					}
				} else if p.Text != "" && !p.Thought && sc.OutputTranscription == nil {
					l.appendReplyDelta(p.Text)
				}
			}
		}

		if sc.TurnComplete {
			l.finalizeTurnReply()
		}
	}

	if tc := msg.ToolCall; tc != nil && len(tc.FunctionCalls) > 0 {
		calls := tc.FunctionCalls
		go func() {
			started := time.Now()
			responses := make([]map[string]any, 0, len(calls))
			var did []string
			for _, fc := range calls {
				resMap, summary := l.executeLiveToolCall(fc.Name, fc.Args)
				if summary != "" {
					did = append(did, summary)
				}
				respItem := map[string]any{
					"name":     fc.Name,
					"response": map[string]any{"result": resMap},
				}
				if fc.ID != "" {
					respItem["id"] = fc.ID
				}
				responses = append(responses, respItem)
			}
			_ = ws.WriteJSON(map[string]any{
				"toolResponse": map[string]any{
					"functionResponses": responses,
				},
			})
			l.recordLiveToolStep(did, time.Since(started))
			time.AfterFunc(livePostActionFrameDelay, l.requestImmediateScreenPush)
		}()
	}
}

func (l *liveLink) handleOpenAIMessage(ws *liveWSConn, raw []byte) {
	var base struct {
		Type       string `json:"type"`
		Delta      string `json:"delta"`
		Transcript string `json:"transcript"`
		CallID     string `json:"call_id"`
		Name       string `json:"name"`
		Arguments  string `json:"arguments"`
		Error      *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &base) != nil {
		return
	}

	switch base.Type {
	case "session.created", "session.updated":
		l.markSetupDone(nil)

	case "error":
		msg := "realtime API error"
		if base.Error != nil && base.Error.Message != "" {
			msg = base.Error.Message
		}
		l.markSetupDone(errors.New(msg))
		if l.on.Message != nil {
			errEv, _ := json.Marshal(map[string]any{"type": "error", "code": "realtime_error", "message": msg})
			go l.on.Message(errEv)
		}

	case "input_audio_buffer.speech_started":
		wasSpeaking := l.modelSpeaking.Swap(false)
		if l.opts.FlushAudio != nil {
			l.opts.FlushAudio()
		}
		l.replyMu.Lock()
		l.replyBuf.Reset()
		l.heardBuf.Reset()
		l.replyMu.Unlock()
		if wasSpeaking {
			_ = ws.WriteJSON(map[string]any{"type": "response.cancel"})
		}

	case "conversation.item.input_audio_transcription.completed":
		txt := strings.TrimSpace(base.Transcript)
		if txt != "" {
			if l.opts.OnHeard != nil {
				l.opts.OnHeard(txt)
			}
			if l.on.Message != nil {
				go l.on.Message(buildHeardEventJSON(txt))
			}
		}

	case "response.audio.delta", "response.output_audio.delta":
		if base.Delta != "" {
			pcm, err := base64.StdEncoding.DecodeString(base.Delta)
			if err == nil && len(pcm) > 0 {
				l.modelSpeaking.Store(true)
				if l.opts.PlayAudio != nil {
					_ = l.opts.PlayAudio(pcm, 24000, 1)
				}
			}
		}

	case "response.audio_transcript.delta", "response.output_audio_transcript.delta", "response.text.delta", "response.output_text.delta":
		if base.Delta != "" {
			l.appendReplyDelta(base.Delta)
		}

	case "response.function_call_arguments.done":
		callID := base.CallID
		fnName := base.Name
		rawArgs := base.Arguments
		go func() {
			var args map[string]any
			if strings.TrimSpace(rawArgs) != "" {
				_ = json.Unmarshal([]byte(rawArgs), &args)
			}
			if args == nil {
				args = map[string]any{}
			}
			started := time.Now()
			resMap, summary := l.executeLiveToolCall(fnName, args)
			outBytes, _ := json.Marshal(resMap)
			_ = ws.WriteJSON(map[string]any{
				"type": "conversation.item.create",
				"item": map[string]any{
					"type":    "function_call_output",
					"call_id": callID,
					"output":  string(outBytes),
				},
			})
			_ = ws.WriteJSON(map[string]any{"type": "response.create"})
			if summary != "" {
				l.recordLiveToolStep([]string{summary}, time.Since(started))
			}
			time.AfterFunc(livePostActionFrameDelay, l.requestImmediateScreenPush)
		}()

	case "response.done":
		l.finalizeTurnReply()
	}
}

func (l *liveLink) appendReplyDelta(delta string) {
	if delta == "" {
		return
	}
	l.replyMu.Lock()
	if l.replyBuf.Len() == 0 {
		l.turnAudioStart = time.Now()
		l.heardBuf.Reset()
	}
	l.replyBuf.WriteString(delta)
	cur := strings.TrimSpace(l.replyBuf.String())
	l.replyMu.Unlock()

	if cur != "" && l.opts.OnReplyDelta != nil {
		l.opts.OnReplyDelta(cur, false)
	}
}

func (l *liveLink) finalizeTurnReply() {
	l.modelSpeaking.Store(false)
	l.replyMu.Lock()
	finalTxt := strings.TrimSpace(l.replyBuf.String())
	thinkDur := time.Duration(0)
	if !l.turnAudioStart.IsZero() {
		thinkDur = time.Since(l.turnAudioStart)
	}
	l.replyBuf.Reset()
	l.heardBuf.Reset()
	l.turnAudioStart = time.Time{}
	if finalTxt != "" {
		l.stepNum++
	}
	n := l.stepNum
	l.replyMu.Unlock()

	if finalTxt != "" {
		if l.opts.OnReplyDelta != nil {
			l.opts.OnReplyDelta(finalTxt, true)
		}
		if l.opts.OnStep != nil {
			l.opts.OnStep(driver.Step{
				N:     n,
				Think: thinkDur,
				Say:   finalTxt,
			})
		}
	}
	if l.on.Message != nil {
		go l.on.Message(turn.Finished("fin_"+newID(), finalTxt))
	}
}

func (l *liveLink) recordLiveToolStep(did []string, actDur time.Duration) {
	if len(did) == 0 || l.opts.OnStep == nil {
		return
	}
	l.replyMu.Lock()
	l.stepNum++
	n := l.stepNum
	say := strings.TrimSpace(l.replyBuf.String())
	l.replyMu.Unlock()

	l.opts.OnStep(driver.Step{
		N:   n,
		Act: actDur,
		Did: did,
		Say: say,
	})
}

func numArg(m map[string]any, key string, def float64) float64 {
	v, ok := m[key]
	if !ok || v == nil {
		return def
	}
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case json.Number:
		if f, err := n.Float64(); err == nil {
			return f
		}
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(n), 64); err == nil {
			return f
		}
	}
	return def
}

func strField(m map[string]any, key, def string) string {
	if v, ok := m[key]; ok && v != nil {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return def
}

func boolField(m map[string]any, key string, def bool) bool {
	if v, ok := m[key]; ok && v != nil {
		if b, ok := v.(bool); ok {
			return b
		}
	}
	return def
}

func (l *liveLink) normToFrameXY(nx, ny float64) (int, int) {
	l.cmdMu.Lock()
	fw, fh := l.lastFrameW, l.lastFrameH
	l.cmdMu.Unlock()
	if fw <= 0 {
		fw = 1280
	}
	if fh <= 0 {
		fh = 720
	}
	// If coordinates are inside 0..1000 normalized grid, map to frame pixels; if model already gave >1000 raw pixels, clamp to frame.
	px := nx
	py := ny
	if nx >= 0 && nx <= 1000 && ny >= 0 && ny <= 1000 {
		px = math.Round(nx * float64(fw) / 1000.0)
		py = math.Round(ny * float64(fh) / 1000.0)
	}
	ix := max(0, min(fw-1, int(px)))
	iy := max(0, min(fh-1, int(py)))
	return ix, iy
}

func (l *liveLink) executeLiveToolCall(name string, args map[string]any) (result map[string]any, summary string) {
	var cmds []map[string]any

	switch strings.ToLower(strings.TrimSpace(name)) {
	case "mouse_click":
		x, y := l.normToFrameXY(numArg(args, "x", 500), numArg(args, "y", 500))
		btn := strings.ToLower(strField(args, "button", "left"))
		clicks := max(1, min(3, int(numArg(args, "clicks", 1))))
		for i := 0; i < clicks; i++ {
			cmds = append(cmds, map[string]any{
				"type":   "computer.click",
				"x":      x,
				"y":      y,
				"button": btn,
			})
		}
		summary = fmt.Sprintf("click(%s x%d @ %d,%d)", btn, clicks, x, y)

	case "mouse_move":
		x, y := l.normToFrameXY(numArg(args, "x", 500), numArg(args, "y", 500))
		cmds = append(cmds, map[string]any{"type": "computer.move", "x": x, "y": y})
		summary = fmt.Sprintf("move(%d,%d)", x, y)

	case "mouse_drag":
		x1, y1 := l.normToFrameXY(numArg(args, "x1", 500), numArg(args, "y1", 500))
		x2, y2 := l.normToFrameXY(numArg(args, "x2", 500), numArg(args, "y2", 500))
		btn := strings.ToLower(strField(args, "button", "left"))
		cmds = append(cmds,
			map[string]any{"type": "computer.move", "x": x1, "y": y1},
			map[string]any{"type": "computer.drag", "x": x2, "y": y2, "button": btn},
		)
		summary = fmt.Sprintf("drag(%d,%d -> %d,%d)", x1, y1, x2, y2)

	case "mouse_scroll":
		dx := int(math.Round(numArg(args, "dx", 0)))
		dy := int(math.Round(numArg(args, "dy", 0)))
		if dx == 0 && dy == 0 {
			dy = 300
		}
		cmd := map[string]any{"type": "computer.scroll", "dx": dx, "dy": dy}
		if _, hasX := args["x"]; hasX {
			x, y := l.normToFrameXY(numArg(args, "x", 500), numArg(args, "y", 500))
			cmd["x"] = x
			cmd["y"] = y
		}
		cmds = append(cmds, cmd)
		summary = fmt.Sprintf("scroll(dx=%d,dy=%d)", dx, dy)

	case "type_text":
		txt := ""
		if v, ok := args["text"].(string); ok {
			txt = v
		}
		if txt == "" {
			return map[string]any{"ok": false, "error": "text is required"}, ""
		}
		cmds = append(cmds, map[string]any{"type": "computer.type", "text": txt})
		if boolField(args, "press_enter", false) {
			cmds = append(cmds, map[string]any{"type": "computer.key", "key": "Return"})
		}
		summary = fmt.Sprintf("type(%d chars)", len([]rune(txt)))

	case "press_keys":
		var keys []string
		if rawArr, ok := args["keys"].([]any); ok {
			for _, item := range rawArr {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
					keys = append(keys, normalizeLiveKeyName(s))
				}
			}
		}
		if len(keys) == 0 {
			return map[string]any{"ok": false, "error": "keys array is required"}, ""
		}
		if len(keys) == 1 {
			cmds = append(cmds, map[string]any{"type": "computer.key", "key": keys[0]})
		} else {
			cmds = append(cmds, map[string]any{"type": "computer.hotkey", "keys": keys})
		}
		summary = "keys(" + strings.Join(keys, "+") + ")"

	case "annotate_screen":
		shape := strings.ToLower(strField(args, "shape", "circle"))
		x, y := l.normToFrameXY(numArg(args, "x", 500), numArg(args, "y", 500))
		color := strField(args, "color", "red")
		obj := map[string]any{
			"type":       "computer." + shape,
			"stroke":     color,
			"line_width": 3,
		}
		if txt := strField(args, "text", ""); txt != "" {
			obj["text"] = txt
		}
		if shape == "rect" || shape == "line" {
			x2, y2 := l.normToFrameXY(numArg(args, "x2", float64(x)+80), numArg(args, "y2", float64(y)+40))
			obj["x1"], obj["y1"], obj["x2"], obj["y2"] = x, y, x2, y2
		} else {
			obj["x"], obj["y"] = x, y
			if shape == "circle" {
				obj["radius"] = 30
			}
		}
		cmds = append(cmds, obj)
		summary = fmt.Sprintf("annotate(%s @ %d,%d)", shape, x, y)

	case "clear_annotations":
		cmds = append(cmds, map[string]any{"type": "computer.annotations.clear"})
		summary = "clear_annotations"

	case "wait_ms":
		ms := max(20, min(5000, int(numArg(args, "ms", 250))))
		cmds = append(cmds, map[string]any{"type": "computer.sleep", "ms": ms})
		summary = fmt.Sprintf("wait(%dms)", ms)

	default:
		return map[string]any{"ok": false, "error": "unknown tool " + name}, ""
	}

	res, err := l.dispatchEngineCommands(cmds)
	if err != nil {
		return map[string]any{"ok": false, "error": err.Error()}, summary
	}
	return res, summary
}

func normalizeLiveKeyName(k string) string {
	low := strings.ToLower(strings.TrimSpace(k))
	switch low {
	case "ctrl", "control":
		return "Control"
	case "alt", "option":
		return "Alt"
	case "shift":
		return "Shift"
	case "win", "meta", "cmd", "command", "super":
		return "Meta"
	case "enter", "return":
		return "Return"
	case "esc", "escape":
		return "Escape"
	case "tab":
		return "Tab"
	case "space", "spacebar":
		return "Space"
	case "backspace":
		return "Backspace"
	case "del", "delete":
		return "Delete"
	case "up", "arrowup":
		return "ArrowUp"
	case "down", "arrowdown":
		return "ArrowDown"
	case "left", "arrowleft":
		return "ArrowLeft"
	case "right", "arrowright":
		return "ArrowRight"
	default:
		return strings.TrimSpace(k)
	}
}

func (l *liveLink) dispatchEngineCommands(cmds []map[string]any) (map[string]any, error) {
	if l.on.Message == nil {
		return nil, errors.New("engine link not connected")
	}

	l.cmdMu.Lock()
	seenAt := l.lastFrameAt
	l.cmdMu.Unlock()
	if seenAt.IsZero() {
		seenAt = time.Now()
	}
	ntpMs := turn.NTP(seenAt)

	type pending struct {
		id string
		ch chan Result
	}
	waitList := make([]pending, 0, len(cmds))
	updates := make([]map[string]any, 0, len(cmds))

	for _, c := range cmds {
		id := fmt.Sprintf("lc_%d", l.cmdSeq.Add(1))
		ch := make(chan Result, 1)
		l.cmdMu.Lock()
		l.cmdWaiters[id] = ch
		l.cmdMu.Unlock()
		waitList = append(waitList, pending{id: id, ch: ch})

		rawCmd, _ := json.Marshal(c)
		if p := l.opts.Privacy; p != nil && p.Enabled != nil && p.Enabled() && p.RestoreJSON != nil {
			rawCmd = p.RestoreJSON(rawCmd)
		}
		updates = append(updates, map[string]any{
			"op":                         "ready",
			"command_id":                 id,
			"input_video_capture_ntp_ms": ntpMs,
			"command":                    json.RawMessage(rawCmd),
		})
	}
	defer func() {
		l.cmdMu.Lock()
		for _, w := range waitList {
			delete(l.cmdWaiters, w.id)
		}
		l.cmdMu.Unlock()
	}()

	evBytes, _ := json.Marshal(map[string]any{
		"type":      "computer.commands",
		"batch_seq": l.cmdSeq.Load(),
		"updates":   updates,
	})
	go l.on.Message(evBytes)

	tctx, cancel := context.WithTimeout(l.ctx, 8*time.Second)
	defer cancel()

	var lastStatus = "succeeded"
	var failCode string
	for _, w := range waitList {
		select {
		case <-tctx.Done():
			return nil, errors.New("desktop command execution timed out")
		case r := <-w.ch:
			if r.Status != "succeeded" {
				lastStatus = r.Status
				failCode = r.Code
			}
		}
	}
	if lastStatus != "succeeded" {
		return map[string]any{
			"ok":     false,
			"status": lastStatus,
			"code":   failCode,
		}, nil
	}
	return map[string]any{
		"ok":     true,
		"status": "succeeded",
	}, nil
}

func (l *liveLink) Close() {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	l.closed = true
	ws := l.ws
	l.ws = nil
	l.cancel()
	l.mu.Unlock()

	l.markSetupDone(errors.New("session closed"))
	if l.opts.FlushAudio != nil {
		l.opts.FlushAudio()
	}
	if ws != nil {
		_ = ws.Close()
	}
}
