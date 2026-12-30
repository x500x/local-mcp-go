//go:build (linux && !android) || (darwin && (!cgo || nogui))

package skydive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/png"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Available reports whether this platform provides a Skydive Host engine.
const Available = true

// PlatformName returns the human-readable OS name for Skydive prompts.
func PlatformName() string {
	if runtime.GOOS == "darwin" {
		return "macOS"
	}
	return "Linux"
}

type unixHost struct {
	eng *Engine

	mu        sync.Mutex
	canvas    Canvas
	capturing bool
	capCancel context.CancelFunc
	capDone   chan struct{}
	activeD   Display
	activeF   Frame
	beside    []Thumb
	thumbs    map[uint32]*image.RGBA
	still     stillness
	cursorX   float64
	cursorY   float64

	micMu     sync.Mutex
	micCancel context.CancelFunc
	micDone   chan struct{}

	ttsMu     sync.Mutex
	ttsCancel context.CancelFunc
}

// NewHost creates a pure-Go Unix (Linux X11/Wayland or non-CGo macOS) Skydive Host.
func NewHost(eng *Engine) Host {
	return &unixHost{
		eng:    eng,
		thumbs: make(map[uint32]*image.RGBA),
	}
}

func (h *unixHost) Permission(_ Permission, _ bool) Grant { return Granted }

var xrandrMonRe = regexp.MustCompile(`(\S+)\s+connected(?:\s+(primary))?\s+(\d+)x(\d+)\+([+-]?\d+)\+([+-]?\d+)`)

func (h *unixHost) Displays() []Display {
	if runtime.GOOS == "linux" {
		if xrandr, err := exec.LookPath("xrandr"); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			out, err := exec.CommandContext(ctx, xrandr, "--current").Output()
			cancel()
			if err == nil {
				var list []Display
				var idx uint32
				for _, m := range xrandrMonRe.FindAllStringSubmatch(string(out), -1) {
					w, _ := strconv.ParseFloat(m[3], 64)
					ht, _ := strconv.ParseFloat(m[4], 64)
					x, _ := strconv.ParseFloat(m[5], 64)
					y, _ := strconv.ParseFloat(m[6], 64)
					if w > 0 && ht > 0 {
						idx++
						list = append(list, Display{
							ID:     idx,
							Name:   m[1],
							Main:   m[2] == "primary" || idx == 1,
							Rect:   Rect{X: x, Y: y, W: w, H: ht},
							Pixels: 1.0,
						})
					}
				}
				if len(list) > 0 {
					return list
				}
			}
		}
	}
	return []Display{{
		ID:     1,
		Name:   "Display 1",
		Main:   true,
		Rect:   Rect{X: 0, Y: 0, W: 1920, H: 1080},
		Pixels: 1.0,
	}}
}

func captureUnixScreenRGBA(ctx context.Context, r Rect) (*image.RGBA, error) {
	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("localmcp-skydive-%d.png", time.Now().UnixNano()))
	defer os.Remove(tmp)

	var captured bool
	if runtime.GOOS == "darwin" {
		args := []string{"-x", "-t", "png"}
		if r.W > 0 && r.H > 0 {
			args = append(args, "-R", fmt.Sprintf("%.0f,%.0f,%.0f,%.0f", r.X, r.Y, r.W, r.H))
		}
		args = append(args, tmp)
		if exec.CommandContext(ctx, "screencapture", args...).Run() == nil {
			captured = true
		}
	} else {
		geom := fmt.Sprintf("%.0f,%.0f %.0fx%.0f", r.X, r.Y, r.W, r.H)
		if bin, err := exec.LookPath("grim"); err == nil && os.Getenv("WAYLAND_DISPLAY") != "" {
			args := []string{tmp}
			if r.W > 0 && r.H > 0 {
				args = []string{"-g", geom, tmp}
			}
			if exec.CommandContext(ctx, bin, args...).Run() == nil {
				captured = true
			}
		}
		if !captured {
			if bin, err := exec.LookPath("scrot"); err == nil {
				if exec.CommandContext(ctx, bin, "-o", tmp).Run() == nil {
					captured = true
				}
			}
		}
		if !captured {
			if bin, err := exec.LookPath("import"); err == nil {
				if exec.CommandContext(ctx, bin, "-window", "root", tmp).Run() == nil {
					captured = true
				}
			}
		}
		if !captured {
			if bin, err := exec.LookPath("gnome-screenshot"); err == nil {
				if exec.CommandContext(ctx, bin, "-f", tmp).Run() == nil {
					captured = true
				}
			}
		}
	}
	if !captured {
		return nil, errors.New("no screen capture utility succeeded (install grim, scrot, ImageMagick import, or gnome-screenshot)")
	}
	raw, err := os.ReadFile(tmp)
	if err != nil {
		return nil, err
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	rgba := ImageToRGBA(img)
	// Crop to display rect on X11 root captures when display is a sub-rectangle
	if runtime.GOOS != "darwin" && rgba != nil && r.W > 0 && r.H > 0 {
		sub := image.Rect(int(r.X), int(r.Y), int(r.X+r.W), int(r.Y+r.H)).Intersect(rgba.Bounds())
		if !sub.Empty() && sub != rgba.Bounds() {
			cropped := image.NewRGBA(image.Rect(0, 0, sub.Dx(), sub.Dy()))
			ScaleRGBAInto(cropped, cropped.Bounds(), &image.RGBA{
				Pix:    rgba.Pix,
				Stride: rgba.Stride,
				Rect:   rgba.Rect,
			})
		}
	}
	return rgba, nil
}

func (h *unixHost) StartScreen(d Display, f Frame, beside []Thumb, _, _ int, _ []uint32) error {
	h.StopScreen()
	pctx, pcancel := context.WithTimeout(context.Background(), 5*time.Second)
	raw, err := captureUnixScreenRGBA(pctx, d.Rect)
	pcancel()
	if err != nil {
		return err
	}
	now := time.Now()
	if d.W != float64(raw.Bounds().Dx()) && len(beside) == 0 {
		d.W = float64(raw.Bounds().Dx())
		d.H = float64(raw.Bounds().Dy())
	}

	h.mu.Lock()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	h.capturing = true
	h.capCancel = cancel
	h.capDone = done
	h.activeD = d
	h.activeF = f
	h.beside = slices.Clone(beside)
	h.still.forget()
	composed := ComposeFrameRGBA(raw, d, f, beside, nil, h.canvas.Shapes())
	if composed != nil {
		h.still.frame(composed.Pix, composed.Stride, f.W, f.H, now)
	}
	h.mu.Unlock()

	if h.eng != nil {
		h.eng.Picture(nil, true, now)
	}
	go func() {
		defer close(done)
		t := time.NewTicker(180 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				cctx, ccancel := context.WithTimeout(ctx, 3*time.Second)
				img, cerr := captureUnixScreenRGBA(cctx, d.Rect)
				ccancel()
				if cerr != nil {
					continue
				}
				at := time.Now()
				h.mu.Lock()
				comp := ComposeFrameRGBA(img, h.activeD, h.activeF, h.beside, h.thumbs, h.canvas.Shapes())
				if comp != nil {
					h.still.frame(comp.Pix, comp.Stride, h.activeF.W, h.activeF.H, at)
				}
				h.mu.Unlock()
			}
		}
	}()
	return nil
}

func (h *unixHost) StopScreen() {
	h.mu.Lock()
	cancel, done, on := h.capCancel, h.capDone, h.capturing
	h.capturing, h.capCancel, h.capDone = false, nil, nil
	h.mu.Unlock()
	if on && cancel != nil {
		cancel()
		if done != nil {
			<-done
		}
	}
}

func (h *unixHost) Keyframe()       {}
func (h *unixHost) Bitrate(_ int)   {}
func (h *unixHost) Hide(_ []uint32) {}
func (h *unixHost) StartMic() error {
	h.StopMic()
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		return errors.New("ffmpeg is required for microphone capture in pure-Go Unix mode")
	}
	var inArgs []string
	if runtime.GOOS == "darwin" {
		inArgs = []string{"-f", "avfoundation", "-i", ":0"}
	} else {
		inArgs = []string{"-f", "pulse", "-i", "default"}
	}
	ctx, cancel := context.WithCancel(context.Background())
	args := append([]string{"-loglevel", "error", "-fflags", "nobuffer", "-flags", "low_delay"}, inArgs...)
	args = append(args, "-f", "s16le", "-ar", "48000", "-ac", "1", "pipe:1")
	cmd := exec.CommandContext(ctx, ffmpegPath, args...)
	outPipe, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return err
	}
	done := make(chan struct{})
	h.micMu.Lock()
	h.micCancel = cancel
	h.micDone = done
	h.micMu.Unlock()

	go func() {
		defer close(done)
		defer func() {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			_ = cmd.Wait()
		}()
		var opusIn io.WriteCloser
		var opusCmd *exec.Cmd
		defer func() {
			if opusIn != nil {
				_ = opusIn.Close()
			}
			if opusCmd != nil && opusCmd.Process != nil {
				_ = opusCmd.Process.Kill()
				_ = opusCmd.Wait()
			}
		}()
		buf := make([]byte, 960*2) // 20ms @ 48 kHz mono s16le
		for ctx.Err() == nil {
			if _, rerr := io.ReadFull(outPipe, buf); rerr != nil {
				return
			}
			at := time.Now()
			if h.eng == nil {
				continue
			}
			stills := h.eng.IsStills()
			pcm16k := downsample48kTo16kS16LE(buf)
			rms, out16k, rtcFrames := h.eng.AudioGuard.ObserveMicFrame(bytes.Clone(buf), pcm16k, h.eng.IsReadingTTS(), stills)
			h.eng.Loud(rms)
			if stills {
				if len(out16k) > 0 {
					h.eng.Sound(out16k, at)
				}
				continue
			}
			if opusIn == nil {
				ec := exec.CommandContext(ctx, ffmpegPath,
					"-loglevel", "error", "-fflags", "nobuffer", "-flags", "low_delay",
					"-f", "s16le", "-ar", "48000", "-ac", "1", "-i", "pipe:0",
					"-c:a", "libopus", "-b:a", "32k", "-application", "voip",
					"-frame_duration", "20", "-page_duration", "20000", "-flush_packets", "1",
					"-f", "ogg", "pipe:1",
				)
				ip, ierr := ec.StdinPipe()
				op, oerr := ec.StdoutPipe()
				if ierr == nil && oerr == nil && ec.Start() == nil {
					opusCmd, opusIn = ec, ip
					go func() {
						_ = readOggOpusPackets(op, func(pkt []byte) {
							if ctx.Err() == nil && h.eng != nil {
								h.eng.Sound(pkt, time.Now())
							}
						})
					}()
				}
			}
			if opusIn != nil {
				for _, fr := range rtcFrames {
					if len(fr) > 0 {
						_, _ = opusIn.Write(fr)
					}
				}
			}
		}
	}()
	return nil
}

func (h *unixHost) StopMic() {
	h.micMu.Lock()
	cancel, done := h.micCancel, h.micDone
	h.micCancel, h.micDone = nil, nil
	h.micMu.Unlock()
	if cancel != nil {
		cancel()
		if done != nil {
			<-done
		}
	}
}

func (h *unixHost) Speak(n int, text string) error {
	h.Hush()
	text = strings.TrimSpace(text)
	if text == "" {
		if h.eng != nil {
			go h.eng.Spoken(n)
		}
		return nil
	}
	var bin string
	var args []string
	if runtime.GOOS == "darwin" {
		if p, err := exec.LookPath("say"); err == nil {
			bin, args = p, []string{text}
		}
	} else {
		if p, err := exec.LookPath("spd-say"); err == nil {
			bin, args = p, []string{"--wait", text}
		} else if p, err := exec.LookPath("espeak-ng"); err == nil {
			bin, args = p, []string{text}
		}
	}
	if bin == "" {
		return errors.New("no system TTS binary (say / spd-say / espeak-ng) found")
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.ttsMu.Lock()
	h.ttsCancel = cancel
	h.ttsMu.Unlock()
	go func() {
		cmd := exec.CommandContext(ctx, bin, args...)
		done := make(chan error, 1)
		go func() { done <- cmd.Run() }()
		tk := time.NewTicker(100 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tk.C:
				if h.eng != nil {
					h.eng.Played(0.08)
				}
			case <-done:
				if ctx.Err() == nil && h.eng != nil {
					h.eng.Spoken(n)
				}
				return
			}
		}
	}()
	return nil
}

func (h *unixHost) Hush() {
	h.ttsMu.Lock()
	cancel := h.ttsCancel
	h.ttsCancel = nil
	h.ttsMu.Unlock()
	if cancel != nil {
		cancel()
	}
}
func (h *unixHost) StartTap() error                     { return nil }
func (h *unixHost) StopTap()                            {}
func (h *unixHost) Over(_, _ float64, _ []uint32) bool  { return false }
func (h *unixHost) Under(_, _ float64, _ []uint32) bool { return false }
func (h *unixHost) LetGo()                              {}

func (h *unixHost) Still(ctx context.Context, quiet, most time.Duration) ([]byte, time.Time, error) {
	if quiet > 0 || most > 0 {
		_ = settled(ctx, quiet, most, h.still.since)
	}
	h.mu.Lock()
	d, f, beside := h.activeD, h.activeF, slices.Clone(h.beside)
	shapes := h.canvas.Shapes()
	h.mu.Unlock()
	if f.W <= 0 || f.H <= 0 {
		ds := h.Displays()
		d = ds[0]
		f = FrameFor(d.Rect)
	}
	raw, err := captureUnixScreenRGBA(ctx, d.Rect)
	if err != nil {
		return nil, time.Time{}, err
	}
	at := time.Now()
	comp := ComposeFrameRGBA(raw, d, f, beside, nil, shapes)
	jpg, err := EncodeFrameJPEG(comp)
	return jpg, at, err
}

func (h *unixHost) Inspect(_ Frame, _ []Thumb) ([]byte, time.Time, error) {
	return nil, time.Time{}, errors.New("H.264 inspect unsupported in pure-Go Unix fallback")
}

func (h *unixHost) Cursor() (float64, float64) {
	if runtime.GOOS == "linux" {
		if bin, err := exec.LookPath("xdotool"); err == nil {
			out, err := exec.Command(bin, "getmouselocation", "--shell").Output()
			if err == nil {
				var x, y float64
				for _, line := range strings.Split(string(out), "\n") {
					if v, ok := strings.CutPrefix(line, "X="); ok {
						x, _ = strconv.ParseFloat(strings.TrimSpace(v), 64)
					} else if v, ok := strings.CutPrefix(line, "Y="); ok {
						y, _ = strconv.ParseFloat(strings.TrimSpace(v), 64)
					}
				}
				return x, y
			}
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cursorX, h.cursorY
}

func (h *unixHost) Move(x, y float64, _ string, _ Mod) error {
	h.mu.Lock()
	h.cursorX, h.cursorY = x, y
	h.mu.Unlock()
	if runtime.GOOS == "linux" {
		if bin, err := exec.LookPath("xdotool"); err == nil {
			return exec.Command(bin, "mousemove", strconv.Itoa(int(math.Round(x))), strconv.Itoa(int(math.Round(y)))).Run()
		}
	}
	return nil
}

func (h *unixHost) Button(button string, down bool, x, y float64, _ int, _ Mod) error {
	_ = h.Move(x, y, "", 0)
	if runtime.GOOS == "linux" {
		if bin, err := exec.LookPath("xdotool"); err == nil {
			b := "1"
			if button == "middle" {
				b = "2"
			} else if button == "right" {
				b = "3"
			}
			act := "mouseup"
			if down {
				act = "mousedown"
			}
			return exec.Command(bin, act, b).Run()
		}
	}
	return nil
}

func (h *unixHost) Scroll(_, dy float64, _ Mod) error {
	if runtime.GOOS == "linux" {
		if bin, err := exec.LookPath("xdotool"); err == nil {
			b := "5"
			if dy < 0 {
				b = "4"
			}
			return exec.Command(bin, "click", b).Run()
		}
	}
	return nil
}

func (h *unixHost) Key(k Key, down bool, _ Mod) error {
	if runtime.GOOS == "linux" {
		if bin, err := exec.LookPath("xdotool"); err == nil {
			name := x11KeyName(k.Code)
			if name == "" {
				return nil
			}
			act := "keyup"
			if down {
				act = "keydown"
			}
			return exec.Command(bin, act, name).Run()
		}
	}
	return nil
}

func (h *unixHost) Press(k Key, _ Mod, text string) error {
	if text != "" {
		return h.Type(text)
	}
	if err := h.Key(k, true, 0); err != nil {
		return err
	}
	time.Sleep(pressed)
	return h.Key(k, false, 0)
}

func (h *unixHost) Type(text string) error {
	if runtime.GOOS == "linux" {
		if bin, err := exec.LookPath("xdotool"); err == nil {
			return exec.Command(bin, "type", "--clearmodifiers", "--delay", "2", "--", text).Run()
		}
	} else if runtime.GOOS == "darwin" {
		escaped := strings.ReplaceAll(strings.ReplaceAll(text, `\`, `\\`), `"`, `\"`)
		return exec.Command("osascript", "-e", fmt.Sprintf(`tell application "System Events" to keystroke "%s"`, escaped)).Run()
	}
	return nil
}

func (h *unixHost) Layout(_ rune) (uint16, bool, bool) { return 0, false, false }
func (h *unixHost) CmdQ(code uint16) bool              { return code == 12 }

func (h *unixHost) Draw(c Command, f Frame) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.canvas.Do(c, f)
}

func (h *unixHost) ClearDrawings() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.canvas.Clear()
}

func x11KeyName(code uint16) string {
	switch code {
	case 36, 76:
		return "Return"
	case 48:
		return "Tab"
	case 49:
		return "space"
	case 51:
		return "BackSpace"
	case 53:
		return "Escape"
	case 55, 59:
		return "Control_L"
	case 56:
		return "Shift_L"
	case 58:
		return "Alt_L"
	case 115:
		return "Home"
	case 116:
		return "Prior"
	case 117:
		return "Delete"
	case 119:
		return "End"
	case 121:
		return "Next"
	case 123:
		return "Left"
	case 124:
		return "Right"
	case 125:
		return "Down"
	case 126:
		return "Up"
	}
	for r, c := range usKeys {
		if c == code && ((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')) {
			return string(r)
		}
	}
	return ""
}
