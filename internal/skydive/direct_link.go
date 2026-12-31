package skydive

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/x500x/local-mcp-go/internal/skydive/driver"
	"github.com/x500x/local-mcp-go/internal/skydive/memory"
	"github.com/x500x/local-mcp-go/internal/skydive/turn"
)

// PrivacyHook optionally masks outbound prompt text/screenshots and restores {{...}} placeholders in model tool calls.
type PrivacyHook struct {
	Enabled     func() bool
	MaskText    func(s string) string
	MaskJPEG    func(jpegBytes []byte) []byte
	RestoreJSON func(raw json.RawMessage) json.RawMessage
}

// DirectLinkOptions configures an in-process turn-based Skydive Link backed by driver.Driver.
type DirectLinkOptions struct {
	BaseURL         string // e.g. http://127.0.0.1:3425/v1
	APIKey          string
	Account         string // optional X-Magpie-Account header
	Model           string
	TranscribeModel string // optional /v1/audio/transcriptions model override
	Language        string // optional BCP-47 / ISO-639-1 hint (e.g. "zh-CN")
	Platform        string
	Memory          *memory.Tasks
	Keeps           func() bool
	Privacy         *PrivacyHook
	PluginGateway   PluginGateway
	AudioGuard      *AudioGuard
	OnStep          func(driver.Step)
	OnPartialHeard  func(text string)
	OnHeard         func(text string)
	Client          *http.Client
}

const (
	inactiveAudioSDP = "v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\nm=audio 0 UDP/TLS/RTP/SAVPF 111\r\na=inactive\r\n"
	activeAudioSDP   = "v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\nm=audio 9 UDP/TLS/RTP/SAVPF 111\r\na=sendrecv\r\n"
)

type directLink struct {
	opts      DirectLinkOptions
	on        LinkEvents
	sessionID string

	mu     sync.Mutex
	ctx    context.Context
	cancel context.CancelFunc
	drv    *driver.Driver
	vt     *voiceTranscriber
	closed bool
}

// NewDirectLink creates an in-process Link that connects Skydive's Engine directly to driver.Driver
// over any OpenAI-compatible /v1/chat/completions vision endpoint (including local Magpie gateway).
func NewDirectLink(opts DirectLinkOptions, on LinkEvents) (Link, string) {
	ctx, cancel := context.WithCancel(context.Background())
	sid := "sd_" + newID()
	if opts.Platform == "" {
		opts.Platform = PlatformName()
	}
	if opts.Client == nil {
		opts.Client = &http.Client{Timeout: 120 * time.Second}
	}
	return &directLink{
		opts:      opts,
		on:        on,
		sessionID: sid,
		ctx:       ctx,
		cancel:    cancel,
	}, sid
}

// Offer returns a minimal synthetic SDP and initializes the driver context from the Engine's Offer later.
func (l *directLink) Offer(_ context.Context) (string, error) {
	return activeAudioSDP, nil
}

// BindOffer parses the Engine's JSON Offer body to configure driver.Driver before Answer is called.
func (l *directLink) BindOffer(offerBody string) (statusCode int, answerBody string) {
	var parsed struct {
		Session struct {
			Model   string      `json:"model"`
			Context string      `json:"context"`
			Speech  turn.Speech `json:"speech"`
		} `json:"session"`
	}
	_ = json.Unmarshal([]byte(offerBody), &parsed)
	model := strings.TrimSpace(l.opts.Model)
	if model == "" {
		model = strings.TrimSpace(parsed.Session.Model)
	}
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return http.StatusGone, `{"error":{"message":"session closed"}}`
	}
	l.opts.Model = model
	if l.opts.Language == "" && strings.TrimSpace(parsed.Session.Speech.Language) != "" {
		l.opts.Language = strings.TrimSpace(parsed.Session.Speech.Language)
	}
	l.drv = driver.New(l.ctx, driver.Options{
		Context:  parsed.Session.Context,
		Platform: l.opts.Platform,
		Grid:     driver.GridOf(model),
		Model:    l.askVisionModel,
		Tell:     l.tellEngine,
		Note:     l.opts.OnStep,
		Memory:   l.opts.Memory,
		Keeps:    l.opts.Keeps,
	})
	l.mu.Unlock()

	ans, _ := json.Marshal(map[string]any{
		"session":   map[string]any{"id": l.sessionID, "model": model},
		"transport": map[string]any{"type": "webrtc", "sdp": activeAudioSDP},
	})
	return http.StatusCreated, string(ans)
}

func (l *directLink) Answer(_ string) error {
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
	return nil
}

func (l *directLink) Send(b []byte) error {
	if len(b) > MaxEvent {
		return errors.New("an event over 64 KiB")
	}
	l.mu.Lock()
	drv := l.drv
	closed := l.closed
	l.mu.Unlock()
	if closed || drv == nil {
		return nil
	}
	msg := bytes.Clone(b)
	// Handle session.close cleanly
	if bytes.Contains(msg, []byte(`"session.close"`)) {
		return nil
	}
	drv.Hear(msg)
	return nil
}

func (l *directLink) tellEngine(b []byte) error {
	l.mu.Lock()
	closed := l.closed
	l.mu.Unlock()
	if closed {
		return errors.New("connection closed")
	}
	msg := bytes.Clone(b)
	if l.opts.Privacy != nil && l.opts.Privacy.Enabled != nil && l.opts.Privacy.Enabled() && l.opts.Privacy.RestoreJSON != nil {
		// Restore masked placeholders inside computer.commands before Executor types them locally
		if bytes.Contains(msg, []byte(`"computer.commands"`)) {
			msg = l.opts.Privacy.RestoreJSON(msg)
		}
	}
	if l.on.Message != nil {
		go l.on.Message(msg)
	}
	return nil
}

func (l *directLink) Video(_ []byte, _ time.Time) bool { return true }

func (l *directLink) Audio(pcm16k []byte, _ time.Time) {
	if len(pcm16k) == 0 {
		return
	}
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	vt := l.vt
	if vt == nil {
		vt = newVoiceTranscriberWithPartial(
			l.ctx,
			l.opts.BaseURL,
			l.opts.APIKey,
			l.opts.Account,
			l.opts.TranscribeModel,
			l.opts.Language,
			l.opts.Client,
			l.opts.PluginGateway,
			l.opts.AudioGuard,
			l.opts.OnPartialHeard,
			l.handleSpokenTranscript,
		)
		l.vt = vt
	}
	l.mu.Unlock()
	vt.PushPCM16K(pcm16k)
}

func (l *directLink) handleSpokenTranscript(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	l.mu.Lock()
	closed := l.closed
	drv := l.drv
	l.mu.Unlock()
	if closed || drv == nil {
		return
	}
	if l.opts.OnHeard != nil {
		l.opts.OnHeard(text)
	}
	_ = l.tellEngine(buildHeardEventJSON(text))
	drv.Hear(buildSpokenAppendJSON(text))
}

func (l *directLink) Close() {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	l.closed = true
	drv := l.drv
	vt := l.vt
	l.drv = nil
	l.vt = nil
	l.cancel()
	l.mu.Unlock()
	if vt != nil {
		vt.Close()
	}
	if drv != nil {
		drv.Close()
	}
}

func normalizeV1BaseURL(raw string) string {
	u := strings.TrimRight(strings.TrimSpace(raw), "/")
	if u == "" {
		return "http://127.0.0.1:3425/v1"
	}
	if strings.HasSuffix(u, "/chat/completions") {
		return strings.TrimSuffix(u, "/chat/completions")
	}
	if !strings.HasSuffix(u, "/v1") && !strings.Contains(u, "/v1/") {
		return u + "/v1"
	}
	return u
}

func (l *directLink) askVisionModel(ctx context.Context, ask driver.Ask) (driver.Reply, error) {
	before := ask.Before
	after := ask.After
	pic := ask.Picture
	if p := l.opts.Privacy; p != nil && p.Enabled != nil && p.Enabled() {
		if p.MaskText != nil {
			before = p.MaskText(before)
			after = p.MaskText(after)
		}
		if p.MaskJPEG != nil && len(pic) > 0 {
			pic = p.MaskJPEG(pic)
		}
	}

	dataURI := "data:" + turn.StillType + ";base64," + base64.StdEncoding.EncodeToString(pic)
	toolsPayload := make([]map[string]any, 0, len(ask.Tools))
	for _, t := range ask.Tools {
		toolsPayload = append(toolsPayload, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        t.Name,
				"description": t.Description,
				"parameters":  t.Schema,
			},
		})
	}

	reqMap := map[string]any{
		"model": l.opts.Model,
		"messages": []map[string]any{
			{
				"role":    "system",
				"content": ask.System,
			},
			{
				"role": "user",
				"content": []map[string]any{
					{"type": "text", "text": before},
					{"type": "image_url", "image_url": map[string]any{"url": dataURI}},
					{"type": "text", "text": after},
				},
			},
		},
		"tools":       toolsPayload,
		"tool_choice": "auto",
		"max_tokens":  4096,
	}

	endpoint := normalizeV1BaseURL(l.opts.BaseURL) + "/chat/completions"
	respBody, status, err := l.postChatCompletions(ctx, endpoint, reqMap)
	if err != nil {
		return driver.Reply{}, err
	}
	// Retry once with max_completion_tokens if vendor rejects max_tokens (e.g. strict o-series endpoints)
	if status == http.StatusBadRequest && strings.Contains(string(respBody), "max_tokens") {
		delete(reqMap, "max_tokens")
		reqMap["max_completion_tokens"] = 4096
		respBody, status, err = l.postChatCompletions(ctx, endpoint, reqMap)
		if err != nil {
			return driver.Reply{}, err
		}
	}
	if status < 200 || status >= 300 {
		return driver.Reply{}, fmt.Errorf("%s", refusal(status, string(respBody)))
	}

	var completion struct {
		Choices []struct {
			Message struct {
				Content   any `json:"content"`
				ToolCalls []struct {
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(respBody, &completion); err != nil {
		return driver.Reply{}, fmt.Errorf("invalid chat completion response: %w", err)
	}
	if len(completion.Choices) == 0 {
		return driver.Reply{}, errors.New("model returned zero choices")
	}

	msg := completion.Choices[0].Message
	var out driver.Reply
	switch c := msg.Content.(type) {
	case string:
		out.Text = strings.TrimSpace(c)
	case []any:
		var parts []string
		for _, item := range c {
			if m, ok := item.(map[string]any); ok {
				if txt, _ := m["text"].(string); strings.TrimSpace(txt) != "" {
					parts = append(parts, strings.TrimSpace(txt))
				}
			}
		}
		out.Text = strings.Join(parts, "\n")
	}
	for _, tc := range msg.ToolCalls {
		name := strings.TrimSpace(tc.Function.Name)
		if name == "" {
			continue
		}
		rawArgs := strings.TrimSpace(tc.Function.Arguments)
		if rawArgs == "" {
			rawArgs = "{}"
		}
		out.Calls = append(out.Calls, driver.Call{
			Name: name,
			Args: json.RawMessage(rawArgs),
		})
	}
	return out, nil
}

func (l *directLink) postChatCompletions(ctx context.Context, endpoint string, payload map[string]any) ([]byte, int, error) {
	// Route directly through LocalMCP's standalone built-in Magpie provider plugin host when the model is served by a plugin!
	if pgw := l.opts.PluginGateway; pgw != nil && pgw.ServesModel(l.opts.Model) {
		return pgw.ChatCompletions(ctx, payload, l.opts.Account)
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &buf)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	apiKey := strings.TrimSpace(l.opts.APIKey)
	if apiKey == "" && strings.Contains(endpoint, "127.0.0.1:3425") {
		apiKey = "magpie"
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	if acc := strings.TrimSpace(l.opts.Account); acc != "" {
		req.Header.Set("X-Magpie-Account", acc)
	}
	resp, err := l.opts.Client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}
