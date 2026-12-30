//go:build (linux && !android) || (darwin && (!cgo || nogui))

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

	mu          sync.Mutex
	canvas      Canvas
	capturing   bool
	capCancel   context.CancelFunc
	capDone     chan struct{}
	activeD     Display
	activeF     Frame
	beside      []Thumb
	thumbs      map[uint32]*image.RGBA
	still       stillness
	cursorX     float64
	cursorY     float64
	btnDown     string
	cachedDisps []Display
	dispsAt     time.Time

	micMu     sync.Mutex
	micCancel context.CancelFunc
	micDone   chan struct{}

	ttsMu     sync.Mutex
	ttsCancel context.CancelFunc
}

// NewHost creates a pure-Go Unix (Linux X11/Wayland or zero-CGo macOS) Skydive Host.
func NewHost(eng *Engine) Host {
	return &unixHost{
		eng:    eng,
		thumbs: make(map[uint32]*image.RGBA),
	}
}

func (h *unixHost) Permission(p Permission, _ bool) Grant {
	if p == Microphone {
		if _, err := exec.LookPath("ffmpeg"); err != nil {
			return Denied
		}
	}
	return Granted
}

var (
	xrandrMonRe   = regexp.MustCompile(`(\S+)\s+connected(?:\s+(primary))?\s+(\d+)x(\d+)\+([+-]?\d+)\+([+-]?\d+)`)
	wlrRandrHdrRe = regexp.MustCompile(`^(\S+)\s+"([^"]*)"`)
	wlrRandrCurRe = regexp.MustCompile(`^\s+(\d+)x(\d+)\s+px,.*current`)
	wlrRandrPosRe = regexp.MustCompile(`^\s+Position:\s*([+-]?\d+),([+-]?\d+)`)
)

func (h *unixHost) Displays() []Display {
	h.mu.Lock()
	if len(h.cachedDisps) > 0 && time.Since(h.dispsAt) < 2*time.Second {
		cp := slices.Clone(h.cachedDisps)
		h.mu.Unlock()
		return cp
	}
	h.mu.Unlock()

	var list []Display
	if runtime.GOOS == "darwin" {
		list = queryDarwinDisplaysJXA()
	} else if runtime.GOOS == "linux" {
		list = queryLinuxDisplays()
	}
	if len(list) == 0 {
		list = []Display{{
			ID:     1,
			Name:   "Display 1",
			Main:   true,
			Rect:   Rect{X: 0, Y: 0, W: 1920, H: 1080},
			Pixels: 1.0,
		}}
	}

	h.mu.Lock()
	h.cachedDisps = slices.Clone(list)
	h.dispsAt = time.Now()
	h.mu.Unlock()
	return list
}

func queryDarwinDisplaysJXA() []Display {
	if _, err := exec.LookPath("osascript"); err != nil {
		return nil
	}
	const jxa = `
ObjC.import('AppKit');
var screens = $.NSScreen.screens;
var n = screens.count;
var out = [];
var mainH = n > 0 ? screens.objectAtIndex(0).frame.size.height : 0;
for (var i = 0; i < n; i++) {
  var s = screens.objectAtIndex(i);
  var f = s.frame;
  var scale = s.backingScaleFactor || 1.0;
  var name = s.localizedName ? ObjC.unwrap(s.localizedName) : ('Display ' + (i + 1));
  out.push({
    id: i + 1,
    name: name,
    main: i === 0,
    x: f.origin.x,
    y: mainH - (f.origin.y + f.size.height),
    w: f.size.width,
    h: f.size.height,
    pixels: scale
  });
}
JSON.stringify(out);`
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, "osascript", "-l", "JavaScript", "-e", jxa).Output()
	if err != nil {
		return nil
	}
	var parsed []struct {
		ID     uint32  `json:"id"`
		Name   string  `json:"name"`
		Main   bool    `json:"main"`
		X      float64 `json:"x"`
		Y      float64 `json:"y"`
		W      float64 `json:"w"`
		H      float64 `json:"h"`
		Pixels float64 `json:"pixels"`
	}
	if json.Unmarshal(bytes.TrimSpace(raw), &parsed) != nil || len(parsed) == 0 {
		return nil
	}
	out := make([]Display, 0, len(parsed))
	for _, item := range parsed {
		if item.W > 0 && item.H > 0 {
			px := item.Pixels
			if px <= 0 {
				px = 1.0
			}
			out = append(out, Display{
				ID:     item.ID,
				Name:   item.Name,
				Main:   item.Main,
				Rect:   Rect{X: item.X, Y: item.Y, W: item.W, H: item.H},
				Pixels: px,
			})
		}
	}
	return out
}

func queryLinuxDisplays() []Display {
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
	// Wayland fallback via wlr-randr
	if wlr, err := exec.LookPath("wlr-randr"); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		out, err := exec.CommandContext(ctx, wlr).Output()
		cancel()
		if err == nil {
			var list []Display
			var cur *Display
			for _, line := range strings.Split(string(out), "\n") {
				if m := wlrRandrHdrRe.FindStringSubmatch(line); m != nil {
					if cur != nil && cur.W > 0 && cur.H > 0 {
						list = append(list, *cur)
					}
					id := uint32(len(list) + 1)
					cur = &Display{ID: id, Name: m[1], Main: id == 1, Pixels: 1.0}
					continue
				}
				if cur == nil {
					continue
				}
				if m := wlrRandrCurRe.FindStringSubmatch(line); m != nil {
					cur.W, _ = strconv.ParseFloat(m[1], 64)
					cur.H, _ = strconv.ParseFloat(m[2], 64)
				} else if m := wlrRandrPosRe.FindStringSubmatch(line); m != nil {
					cur.X, _ = strconv.ParseFloat(m[1], 64)
					cur.Y, _ = strconv.ParseFloat(m[2], 64)
				}
			}
			if cur != nil && cur.W > 0 && cur.H > 0 {
				list = append(list, *cur)
			}
			if len(list) > 0 {
				return list
			}
		}
	}
	return nil
}

func captureUnixScreenRGBA(ctx context.Context, r Rect) (*image.RGBA, error) {
	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("localmcp-skydive-%d.png", time.Now().UnixNano()))
	defer os.Remove(tmp)

	var captured bool
	var usedRegionCrop bool
	if runtime.GOOS == "darwin" {
		args := []string{"-x", "-t", "png"}
		if r.W > 0 && r.H > 0 {
			args = append(args, "-R", fmt.Sprintf("%.0f,%.0f,%.0f,%.0f", r.X, r.Y, r.W, r.H))
			usedRegionCrop = true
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
				usedRegionCrop = true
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
	// Crop to target display rect on full virtual-root X11 captures (scrot / import / gnome-screenshot).
	if !usedRegionCrop && runtime.GOOS != "darwin" && rgba != nil && r.W > 0 && r.H > 0 {
		sub := image.Rect(int(r.X), int(r.Y), int(r.X+r.W), int(r.Y+r.H)).Intersect(rgba.Bounds())
		if !sub.Empty() && sub != rgba.Bounds() {
			cropped := image.NewRGBA(image.Rect(0, 0, sub.Dx(), sub.Dy()))
			rowBytes := sub.Dx() * 4
			for y := 0; y < sub.Dy(); y++ {
				srcOff := (sub.Min.Y+y-rgba.Rect.Min.Y)*rgba.Stride + (sub.Min.X-rgba.Rect.Min.X)*4
				dstOff := y * cropped.Stride
				copy(cropped.Pix[dstOff:dstOff+rowBytes], rgba.Pix[srcOff:srcOff+rowBytes])
			}
			rgba = cropped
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
	if runtime.GOOS != "darwin" && d.W != float64(raw.Bounds().Dx()) && len(beside) == 0 {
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
func (h *unixHost) LetGo() {
	h.mu.Lock()
	btn := h.btnDown
	x, y := h.cursorX, h.cursorY
	h.btnDown = ""
	h.mu.Unlock()
	if btn != "" {
		_ = h.Button(btn, false, x, y, 1, 0)
	}
}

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

func darwinCGFlags(m Mod) uint64 {
	var f uint64
	if m&ModShift != 0 {
		f |= 1 << 17
	}
	if m&ModControl != 0 {
		f |= 1 << 18
	}
	if m&ModOption != 0 {
		f |= 1 << 19
	}
	if m&ModCmd != 0 {
		f |= 1 << 20
	}
	return f
}

func runDarwinJXA(script string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "osascript", "-l", "JavaScript", "-e", script).Output()
}

func (h *unixHost) Cursor() (float64, float64) {
	switch runtime.GOOS {
	case "darwin":
		out, err := runDarwinJXA(`ObjC.import('CoreGraphics'); var e = $.CGEventCreate(null); var p = $.CGEventGetLocation(e); JSON.stringify({x:p.x, y:p.y});`)
		if err == nil {
			var pt struct {
				X float64 `json:"x"`
				Y float64 `json:"y"`
			}
			if json.Unmarshal(bytes.TrimSpace(out), &pt) == nil {
				h.mu.Lock()
				h.cursorX, h.cursorY = pt.X, pt.Y
				h.mu.Unlock()
				return pt.X, pt.Y
			}
		}
	case "linux":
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

func (h *unixHost) Move(x, y float64, button string, mods Mod) error {
	h.mu.Lock()
	h.cursorX, h.cursorY = x, y
	held := button
	if held == "" {
		held = h.btnDown
	}
	h.mu.Unlock()

	ix, iy := int(math.Round(x)), int(math.Round(y))
	switch runtime.GOOS {
	case "darwin":
		evType, cgBtn := "kCGEventMouseMoved", "kCGMouseButtonLeft"
		switch held {
		case "left":
			evType, cgBtn = "kCGEventLeftMouseDragged", "kCGMouseButtonLeft"
		case "right":
			evType, cgBtn = "kCGEventRightMouseDragged", "kCGMouseButtonRight"
		case "middle":
			evType, cgBtn = "kCGEventOtherMouseDragged", "kCGMouseButtonCenter"
		}
		jxa := fmt.Sprintf(`ObjC.import('CoreGraphics'); var pt = $.CGPointMake(%d, %d); var ev = $.CGEventCreateMouseEvent(null, $.%s, pt, $.%s); $.CGEventSetFlags(ev, %d); $.CGEventPost($.kCGHIDEventTap, ev); "ok";`,
			ix, iy, evType, cgBtn, darwinCGFlags(mods))
		_, err := runDarwinJXA(jxa)
		return err
	case "linux":
		if bin, err := exec.LookPath("xdotool"); err == nil {
			return exec.Command(bin, "mousemove", strconv.Itoa(ix), strconv.Itoa(iy)).Run()
		}
		if bin, err := exec.LookPath("ydotool"); err == nil {
			return exec.Command(bin, "mousemove", "--absolute", "-x", strconv.Itoa(ix), "-y", strconv.Itoa(iy)).Run()
		}
	}
	return nil
}

func (h *unixHost) Button(button string, down bool, x, y float64, clicks int, mods Mod) error {
	if button == "" {
		button = "left"
	}
	if clicks < 1 {
		clicks = 1
	}
	h.mu.Lock()
	h.cursorX, h.cursorY = x, y
	if down {
		h.btnDown = button
	} else if h.btnDown == button {
		h.btnDown = ""
	}
	h.mu.Unlock()

	ix, iy := int(math.Round(x)), int(math.Round(y))
	switch runtime.GOOS {
	case "darwin":
		evType, cgBtn := "kCGEventLeftMouseUp", "kCGMouseButtonLeft"
		switch button {
		case "right":
			cgBtn = "kCGMouseButtonRight"
			if down {
				evType = "kCGEventRightMouseDown"
			} else {
				evType = "kCGEventRightMouseUp"
			}
		case "middle":
			cgBtn = "kCGMouseButtonCenter"
			if down {
				evType = "kCGEventOtherMouseDown"
			} else {
				evType = "kCGEventOtherMouseUp"
			}
		default:
			if down {
				evType = "kCGEventLeftMouseDown"
			}
		}
		jxa := fmt.Sprintf(`ObjC.import('CoreGraphics'); var pt = $.CGPointMake(%d, %d); var ev = $.CGEventCreateMouseEvent(null, $.%s, pt, $.%s); $.CGEventSetIntegerValueField(ev, $.kCGMouseEventClickState, %d); $.CGEventSetFlags(ev, %d); $.CGEventPost($.kCGHIDEventTap, ev); "ok";`,
			ix, iy, evType, cgBtn, clicks, darwinCGFlags(mods))
		_, err := runDarwinJXA(jxa)
		return err
	case "linux":
		if bin, err := exec.LookPath("xdotool"); err == nil {
			_ = exec.Command(bin, "mousemove", strconv.Itoa(ix), strconv.Itoa(iy)).Run()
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
		if bin, err := exec.LookPath("ydotool"); err == nil {
			_ = exec.Command(bin, "mousemove", "--absolute", "-x", strconv.Itoa(ix), "-y", strconv.Itoa(iy)).Run()
			// ydotool click bitmasks: 0x40 down, 0x80 up; 0x00 left, 0x01 right, 0x02 middle
			code := 0x00
			if button == "right" {
				code = 0x01
			} else if button == "middle" {
				code = 0x02
			}
			if down {
				code |= 0x40
			} else {
				code |= 0x80
			}
			return exec.Command(bin, "click", fmt.Sprintf("0x%02x", code)).Run()
		}
	}
	return nil
}

func (h *unixHost) Scroll(dx, dy float64, mods Mod) error {
	switch runtime.GOOS {
	case "darwin":
		wheelY := -int(math.Round(dy))
		wheelX := -int(math.Round(dx))
		jxa := fmt.Sprintf(`ObjC.import('CoreGraphics'); var ev = $.CGEventCreateScrollWheelEvent(null, $.kCGScrollEventUnitPixel, 2, %d, %d); $.CGEventSetFlags(ev, %d); $.CGEventPost($.kCGHIDEventTap, ev); "ok";`,
			wheelY, wheelX, darwinCGFlags(mods))
		_, err := runDarwinJXA(jxa)
		return err
	case "linux":
		if bin, err := exec.LookPath("xdotool"); err == nil {
			b := "5"
			if dy < 0 {
				b = "4"
			}
			return exec.Command(bin, "click", b).Run()
		}
		if bin, err := exec.LookPath("ydotool"); err == nil {
			steps := -int(math.Round(dy / 30.0))
			if steps == 0 {
				if dy < 0 {
					steps = 1
				} else {
					steps = -1
				}
			}
			return exec.Command(bin, "mousemove", "-w", "-y", strconv.Itoa(steps)).Run()
		}
	}
	return nil
}

func (h *unixHost) Key(k Key, down bool, mods Mod) error {
	switch runtime.GOOS {
	case "darwin":
		downBool := "false"
		if down {
			downBool = "true"
		}
		jxa := fmt.Sprintf(`ObjC.import('CoreGraphics'); var ev = $.CGEventCreateKeyboardEvent(null, %d, %s); $.CGEventSetFlags(ev, %d); $.CGEventPost($.kCGHIDEventTap, ev); "ok";`,
			k.Code, downBool, darwinCGFlags(mods|k.Mod))
		_, err := runDarwinJXA(jxa)
		return err
	case "linux":
		name := x11KeyName(k.Code)
		if name == "" {
			return nil
		}
		if bin, err := exec.LookPath("xdotool"); err == nil {
			act := "keyup"
			if down {
				act = "keydown"
			}
			return exec.Command(bin, act, name).Run()
		}
		if down && os.Getenv("WAYLAND_DISPLAY") != "" {
			if bin, err := exec.LookPath("wtype"); err == nil {
				return exec.Command(bin, "-k", name).Run()
			}
		}
	}
	return nil
}

func (h *unixHost) Press(k Key, mods Mod, text string) error {
	if text != "" && mods == 0 {
		return h.Type(text)
	}
	if err := h.Key(k, true, mods); err != nil {
		return err
	}
	time.Sleep(pressed)
	return h.Key(k, false, mods)
}

func (h *unixHost) Type(text string) error {
	if text == "" {
		return nil
	}
	switch runtime.GOOS {
	case "linux":
		if os.Getenv("WAYLAND_DISPLAY") != "" {
			if bin, err := exec.LookPath("wtype"); err == nil {
				if exec.Command(bin, "--", text).Run() == nil {
					return nil
				}
			}
		}
		if bin, err := exec.LookPath("xdotool"); err == nil {
			return exec.Command(bin, "type", "--clearmodifiers", "--delay", "2", "--", text).Run()
		}
	case "darwin":
		pureASCII := true
		for i := 0; i < len(text); i++ {
			c := text[i]
			if c < 0x20 || c >= 0x7f {
				pureASCII = false
				break
			}
		}
		if pureASCII {
			escaped := strings.ReplaceAll(strings.ReplaceAll(text, `\`, `\\`), `"`, `\"`)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return exec.CommandContext(ctx, "osascript", "-e", fmt.Sprintf(`tell application "System Events" to keystroke "%s"`, escaped)).Run()
		}
		// Full UTF-8 / CJK / multiline paste with clipboard preservation
		prevClip, prevErr := exec.Command("pbpaste").Output()
		cpCmd := exec.Command("pbcopy")
		cpCmd.Stdin = strings.NewReader(text)
		if err := cpCmd.Run(); err != nil {
			return err
		}
		// Cmd+V is macOS virtual keycode 9 with kCGEventFlagMaskCommand (1<<20)
		_, err := runDarwinJXA(`ObjC.import('CoreGraphics'); var d = $.CGEventCreateKeyboardEvent(null, 9, true); $.CGEventSetFlags(d, 1048576); $.CGEventPost($.kCGHIDEventTap, d); var u = $.CGEventCreateKeyboardEvent(null, 9, false); $.CGEventSetFlags(u, 1048576); $.CGEventPost($.kCGHIDEventTap, u); "ok";`)
		if prevErr == nil {
			time.AfterFunc(90*time.Millisecond, func() {
				rc := exec.Command("pbcopy")
				rc.Stdin = bytes.NewReader(prevClip)
				_ = rc.Run()
			})
		}
		return err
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
