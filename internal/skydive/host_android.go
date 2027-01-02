//go:build android

package skydive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/png"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Available reports whether this platform provides a Skydive Host engine.
const Available = true

// PlatformName returns the human-readable OS name for Skydive prompts.
func PlatformName() string { return "Android" }

type androidHost struct {
	eng *Engine

	mu       sync.Mutex
	canvas   Canvas
	activeD  Display
	activeF  Frame
	still    stillness
	cx, cy   float64
	downX    float64
	downY    float64
	buttonDn bool
}

// NewHost creates an Android Skydive Host backed by LocalMCP's Accessibility bridge or ADB/shell input.
func NewHost(eng *Engine) Host {
	return &androidHost{eng: eng}
}

func (h *androidHost) bridgeURL() string {
	for _, k := range []string{"LOCALMCP_ANDROID_BRIDGE", "LOCAL_MCP_ANDROID_BRIDGE_URL"} {
		if u := strings.TrimRight(strings.TrimSpace(os.Getenv(k)), "/"); u != "" {
			return u
		}
	}
	return ""
}

func (h *androidHost) bridgeToken() string {
	for _, k := range []string{"LOCALMCP_ANDROID_BRIDGE_TOKEN", "LOCAL_MCP_ANDROID_BRIDGE_TOKEN"} {
		if tok := strings.TrimSpace(os.Getenv(k)); tok != "" {
			return tok
		}
	}
	return ""
}

func (h *androidHost) Permission(p Permission, _ bool) Grant {
	if p == Microphone {
		return Denied
	}
	return Granted
}

func (h *androidHost) Displays() []Display {
	h.mu.Lock()
	d := h.activeD
	h.mu.Unlock()
	if d.W > 0 && d.H > 0 {
		return []Display{d}
	}
	return []Display{{
		ID:     1,
		Name:   "Android Screen",
		Main:   true,
		Rect:   Rect{X: 0, Y: 0, W: 1080, H: 2400},
		Pixels: 1.0,
	}}
}

func (h *androidHost) captureRGBA(ctx context.Context) (*image.RGBA, error) {
	if u := h.bridgeURL(); u != "" {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u+"/screenshot", nil)
		if err != nil {
			return nil, err
		}
		if tok := h.bridgeToken(); tok != "" {
			req.Header.Set("X-Bridge-Token", tok)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("android bridge screenshot request failed: %w", err)
		}
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
		resp.Body.Close()
		if rerr != nil {
			return nil, rerr
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("android bridge screenshot HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
		}
		img, _, derr := image.Decode(bytes.NewReader(data))
		if derr != nil {
			return nil, derr
		}
		return ImageToRGBA(img), nil
	}
	out, err := exec.CommandContext(ctx, "screencap", "-p").Output()
	if err != nil {
		return nil, fmt.Errorf("android screencap failed: %w", err)
	}
	img, _, err := image.Decode(bytes.NewReader(out))
	if err != nil {
		return nil, err
	}
	return ImageToRGBA(img), nil
}

func (h *androidHost) StartScreen(d Display, f Frame, _ []Thumb, _, _ int, _ []uint32) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	raw, err := h.captureRGBA(ctx)
	cancel()
	if err != nil {
		return err
	}
	d.W = float64(raw.Bounds().Dx())
	d.H = float64(raw.Bounds().Dy())
	f = FrameFor(d.Rect)
	now := time.Now()
	h.mu.Lock()
	h.activeD = d
	h.activeF = f
	h.still.forget()
	comp := ComposeFrameRGBA(raw, d, f, nil, nil, h.canvas.Shapes())
	if comp != nil {
		h.still.frame(comp.Pix, comp.Stride, f.W, f.H, now)
	}
	h.mu.Unlock()
	if h.eng != nil {
		h.eng.Picture(nil, true, now)
	}
	return nil
}

func (h *androidHost) StopScreen()     {}
func (h *androidHost) Keyframe()       {}
func (h *androidHost) Bitrate(_ int)   {}
func (h *androidHost) Hide(_ []uint32) {}
func (h *androidHost) StartMic() error { return errors.New("live Opus mic unsupported on Android") }
func (h *androidHost) StopMic()        {}
func (h *androidHost) Speak(_ int, _ string) error {
	return errors.New("speech unsupported on Android")
}
func (h *androidHost) Hush()                               {}
func (h *androidHost) StartTap() error                     { return nil }
func (h *androidHost) StopTap()                            {}
func (h *androidHost) Over(_, _ float64, _ []uint32) bool  { return false }
func (h *androidHost) Under(_, _ float64, _ []uint32) bool { return false }
func (h *androidHost) LetGo()                              {}

func (h *androidHost) Still(ctx context.Context, _, _ time.Duration) ([]byte, time.Time, error) {
	raw, err := h.captureRGBA(ctx)
	if err != nil {
		return nil, time.Time{}, err
	}
	at := time.Now()
	h.mu.Lock()
	h.activeD = Display{ID: 1, Name: "Android Screen", Main: true, Rect: Rect{W: float64(raw.Bounds().Dx()), H: float64(raw.Bounds().Dy())}, Pixels: 1.0}
	h.activeF = FrameFor(h.activeD.Rect)
	comp := ComposeFrameRGBA(raw, h.activeD, h.activeF, nil, nil, h.canvas.Shapes())
	if comp != nil {
		h.still.frame(comp.Pix, comp.Stride, h.activeF.W, h.activeF.H, at)
	}
	h.mu.Unlock()
	jpg, err := EncodeFrameJPEG(comp)
	return jpg, at, err
}

func (h *androidHost) Inspect(_ Frame, _ []Thumb) ([]byte, time.Time, error) {
	return nil, time.Time{}, errors.New("inspect unsupported on Android")
}

func (h *androidHost) bridgeAct(payload map[string]any) error {
	u := h.bridgeURL()
	if u == "" {
		return errors.New("no android bridge")
	}
	b, _ := json.Marshal(payload)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u+"/act", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if tok := h.bridgeToken(); tok != "" {
		req.Header.Set("X-Bridge-Token", tok)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(raw))
		if msg != "" {
			return fmt.Errorf("android bridge HTTP %d: %s", resp.StatusCode, msg)
		}
		return fmt.Errorf("android bridge HTTP %d", resp.StatusCode)
	}
	return nil
}

func (h *androidHost) Cursor() (float64, float64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cx, h.cy
}

func (h *androidHost) Move(x, y float64, _ string, _ Mod) error {
	h.mu.Lock()
	h.cx, h.cy = x, y
	h.mu.Unlock()
	return nil
}

func (h *androidHost) Button(_ string, down bool, x, y float64, _ int, _ Mod) error {
	h.mu.Lock()
	h.cx, h.cy = x, y
	if down {
		h.downX, h.downY, h.buttonDn = x, y, true
		h.mu.Unlock()
		return nil
	}
	wasDn, sx, sy := h.buttonDn, h.downX, h.downY
	h.buttonDn = false
	h.mu.Unlock()
	if wasDn && math.Hypot(x-sx, y-sy) >= 12 {
		if h.bridgeURL() != "" {
			return h.bridgeAct(map[string]any{"action": "swipe", "x": int(sx), "y": int(sy), "endX": int(x), "endY": int(y), "durationMs": 220})
		}
		return exec.Command("input", "swipe", strconv.Itoa(int(sx)), strconv.Itoa(int(sy)), strconv.Itoa(int(x)), strconv.Itoa(int(y)), "220").Run()
	}
	if h.bridgeURL() != "" {
		return h.bridgeAct(map[string]any{"action": "click", "x": int(x), "y": int(y)})
	}
	return exec.Command("input", "tap", strconv.Itoa(int(x)), strconv.Itoa(int(y))).Run()
}

func (h *androidHost) Scroll(dx, dy float64, _ Mod) error {
	x, y := h.Cursor()
	if x == 0 && y == 0 {
		d := h.Displays()[0]
		x, y = d.W/2, d.H/2
	}
	x2, y2 := x-dx, y-dy
	if h.bridgeURL() != "" {
		return h.bridgeAct(map[string]any{"action": "swipe", "x": int(x), "y": int(y), "endX": int(x2), "endY": int(y2), "durationMs": 250})
	}
	return exec.Command("input", "swipe", strconv.Itoa(int(x)), strconv.Itoa(int(y)), strconv.Itoa(int(x2)), strconv.Itoa(int(y2)), "250").Run()
}

func (h *androidHost) Key(k Key, down bool, _ Mod) error {
	if !down {
		return nil
	}
	switch k.Code {
	case 36:
		if h.bridgeURL() != "" {
			return h.bridgeAct(map[string]any{"action": "keyevent", "value": "KEYCODE_ENTER"})
		}
		return exec.Command("input", "keyevent", "66").Run()
	case 51:
		if h.bridgeURL() != "" {
			return h.bridgeAct(map[string]any{"action": "keyevent", "value": "KEYCODE_DEL"})
		}
		return exec.Command("input", "keyevent", "67").Run()
	case 53:
		if h.bridgeURL() != "" {
			return h.bridgeAct(map[string]any{"action": "back"})
		}
		return exec.Command("input", "keyevent", "4").Run()
	}
	return nil
}

func (h *androidHost) Press(k Key, _ Mod, text string) error {
	if text != "" {
		return h.Type(text)
	}
	return h.Key(k, true, 0)
}

func (h *androidHost) Type(text string) error {
	if h.bridgeURL() != "" {
		return h.bridgeAct(map[string]any{"action": "type", "value": text})
	}
	return exec.Command("input", "text", text).Run()
}

func (h *androidHost) Layout(_ rune) (uint16, bool, bool) { return 0, false, false }
func (h *androidHost) CmdQ(_ uint16) bool                 { return false }

func (h *androidHost) Draw(c Command, f Frame) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.canvas.Do(c, f)
}

func (h *androidHost) ClearDrawings() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.canvas.Clear()
}
