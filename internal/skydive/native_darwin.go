//go:build darwin && cgo && !nogui

package skydive

/*
#cgo CFLAGS: -fobjc-arc -Wno-deprecated-declarations
#cgo LDFLAGS: -framework Accelerate -framework Cocoa -framework ApplicationServices -framework Carbon -framework AVFoundation -framework AudioToolbox -framework CoreMedia -framework CoreVideo -framework NaturalLanguage -framework QuartzCore -weak_framework ScreenCaptureKit -framework VideoToolbox
#include <stdlib.h>
#include "native_darwin.h"
*/
import "C"

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

// hooks are what the native side calls back; set once before it starts.
type hooks struct {
	video  func(annexB []byte, key bool, at time.Time)
	watch  func() bool // the video is wanted
	audio  func(opus []byte, at time.Time)
	loud   func(rms float64) // of what the microphone heard
	played func(rms float64) // of what is read aloud
	spoken func(n int)       // reading n is over
	user   func(u UserInput)
	failed func(what int, why string)
	clear  func()
	moved  func() // the displays are others, or elsewhere
	away   func() // locked, asleep, or another user's
}

var native atomic.Pointer[hooks]

func unixTime(s float64) time.Time { return time.UnixMicro(int64(s * 1e6)) }

//export sdGoVideo
func sdGoVideo(data unsafe.Pointer, n C.int, key C.int, at C.double) {
	if h := native.Load(); h != nil && h.video != nil {
		h.video(C.GoBytes(data, n), key != 0, unixTime(float64(at)))
	}
}

//export sdGoWatched
func sdGoWatched() C.int {
	if h := native.Load(); h != nil && h.watch != nil && h.watch() {
		return 1
	}
	return 0
}

// screenStill is how long the picture has been still.
var screenStill stillness

//export sdGoFrame
func sdGoFrame(px unsafe.Pointer, stride, w, h C.int) {
	if px != nil && h > 0 && stride >= 4*w {
		screenStill.frame(unsafe.Slice((*byte)(px), int(stride)*int(h)), int(stride), int(w), int(h), time.Now())
	}
}

//export sdGoAudio
func sdGoAudio(data unsafe.Pointer, n C.int, at C.double) {
	if h := native.Load(); h != nil && h.audio != nil {
		h.audio(C.GoBytes(data, n), unixTime(float64(at)))
	}
}

//export sdGoLoud
func sdGoLoud(rms C.double) {
	if h := native.Load(); h != nil && h.loud != nil {
		h.loud(float64(rms))
	}
}

//export sdGoPlayed
func sdGoPlayed(rms C.double) {
	if h := native.Load(); h != nil {
		h.played(float64(rms))
	}
}

//export sdGoSpoken
func sdGoSpoken(n C.int) {
	if h := native.Load(); h != nil {
		h.spoken(int(n))
	}
}

//export sdGoUser
func sdGoUser(kind C.int, x, y C.double, code C.int, flags C.uint64_t) {
	if h := native.Load(); h != nil && h.user != nil {
		h.user(UserInput{Kind: UserKind(kind), X: float64(x), Y: float64(y), Code: uint16(code), Mods: modsOf(uint64(flags))})
	}
}

//export sdGoFailed
func sdGoFailed(what C.int, why *C.char) {
	if h := native.Load(); h != nil && h.failed != nil {
		h.failed(int(what), C.GoString(why))
	}
}

//export sdGoClear
func sdGoClear() {
	if h := native.Load(); h != nil && h.clear != nil {
		h.clear()
	}
}

//export sdGoMoved
func sdGoMoved() {
	if h := native.Load(); h != nil && h.moved != nil {
		h.moved()
	}
}

//export sdGoAway
func sdGoAway() {
	if h := native.Load(); h != nil && h.away != nil {
		h.away()
	}
}

func cErr(p *C.char) error {
	if p == nil {
		return nil
	}
	defer C.free(unsafe.Pointer(p))
	return errors.New(C.GoString(p))
}

// The event flags of the modifiers, with the bit of the left key each.
var modFlags = []struct {
	mod  Mod
	flag uint64
	dev  uint64
}{
	{ModShift, 1 << 17, 0x2}, {ModControl, 1 << 18, 0x1}, {ModOption, 1 << 19, 0x20}, {ModCmd, 1 << 20, 0x8}, {ModFn, 1 << 23, 0},
}

func flag(on bool) C.int {
	if on {
		return 1
	}
	return 0
}

func flagsOf(m Mod) C.uint64_t {
	var f uint64
	for _, x := range modFlags {
		if m&x.mod != 0 {
			f |= x.flag | x.dev
		}
	}
	return C.uint64_t(f)
}

func modsOf(f uint64) Mod {
	var m Mod
	for _, x := range modFlags {
		if f&x.flag != 0 {
			m |= x.mod
		}
	}
	return m
}

func windowIDs(ids []uint32) (*C.uint32_t, C.int) {
	if len(ids) == 0 {
		return nil, 0
	}
	return (*C.uint32_t)(unsafe.Pointer(&ids[0])), C.int(len(ids))
}

// mac is the Desktop, the screen and the microphone of this Mac.
type mac struct {
	eng       *Engine
	mu        sync.Mutex
	canvas    Canvas
	micMu     sync.Mutex
	micCancel context.CancelFunc
	micDone   chan struct{}
}

func (m *mac) Cursor() (float64, float64) {
	var x, y C.double
	C.sdCursor(&x, &y)
	return float64(x), float64(y)
}

func buttonNo(b string) C.int {
	switch b {
	case "left":
		return 0
	case "right":
		return 1
	case "middle":
		return 2
	}
	return -1
}

func (m *mac) Move(x, y float64, button string, mods Mod) error {
	C.sdMouse(0, C.double(x), C.double(y), buttonNo(button), 0, flagsOf(mods))
	return nil
}

func (m *mac) Button(button string, down bool, x, y float64, clicks int, mods Mod) error {
	t := C.int(2)
	if down {
		t = 1
	}
	C.sdMouse(t, C.double(x), C.double(y), buttonNo(button), C.int(clicks), flagsOf(mods))
	return nil
}

func (m *mac) Scroll(dx, dy float64, mods Mod) error {
	C.sdScroll(C.double(dx), C.double(dy), flagsOf(mods))
	return nil
}

func (m *mac) Key(k Key, down bool, mods Mod) error {
	d, mod := C.int(0), C.int(0)
	if down {
		d = 1
	}
	if k.Mod != 0 {
		mod = 1
	}
	C.sdKey(C.uint16_t(k.Code), d, flagsOf(mods), mod, nil, 0)
	return nil
}

// plainKeyboard keeps an input method from composing with what is typed.
func plainKeyboard(on bool) bool { return C.sdPlainKeyboard(flag(on)) != 0 }

func (m *mac) Press(k Key, mods Mod, text string) error {
	typeText(text, plainKeyboard, func(s keystroke) {
		p, n := s.units()
		u := (*C.uint16_t)(unsafe.Pointer(p))
		C.sdKey(C.uint16_t(k.Code), 1, flagsOf(mods), 0, u, C.int(n))
		time.Sleep(pressed)
		C.sdKey(C.uint16_t(k.Code), 0, flagsOf(mods), 0, u, C.int(n))
	}, time.Sleep)
	return nil
}

func (m *mac) Type(text string) error {
	typeText(text, plainKeyboard, func(k keystroke) {
		if k.key != "" {
			code := C.uint16_t(namedKeys[k.key])
			C.sdKey(code, 1, 0, 0, nil, 0)
			C.sdKey(code, 0, 0, 0, nil, 0)
		} else {
			p, n := k.units()
			C.sdType((*C.uint16_t)(unsafe.Pointer(p)), C.int(n))
		}
	}, time.Sleep)
	return nil
}

func (m *mac) Layout(r rune) (code uint16, shift, ok bool) {
	var s C.int
	c := C.sdKeyFor(C.uint32_t(r), &s)
	return uint16(c), s != 0, c >= 0
}

func (m *mac) CmdQ(code uint16) bool { return C.sdCmdQ(C.uint16_t(code)) != 0 }

func (m *mac) Draw(c Command, f Frame) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.canvas.Measure = written
	err := m.canvas.Do(c, f)
	m.show()
	return err
}

// written is how large the screen has a text.
func written(s Shape) (w, h float64) {
	p, font := C.CString(s.Text), C.CString(s.Font)
	defer C.free(unsafe.Pointer(p))
	defer C.free(unsafe.Pointer(font))
	var cw, ch C.double
	C.sdTextSize(p, font, C.double(s.Size), flag(s.Bold), C.double(s.Wrap), &cw, &ch)
	return float64(cw), float64(ch)
}

func (m *mac) ClearDrawings() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.canvas.Clear()
	m.show()
}

func (m *mac) show() {
	b, _ := json.Marshal(m.canvas.Shapes())
	p := C.CString(string(b))
	defer C.free(unsafe.Pointer(p))
	v := m.canvas.view
	C.sdDraw(p, C.double(v.X), C.double(v.Y), C.double(v.W), C.double(v.H))
}

func (m *mac) Displays() []Display {
	var ds [16]C.sdDisplay
	n := int(C.sdDisplays(&ds[0], 16))
	out := make([]Display, 0, n)
	for _, d := range ds[:n] {
		out = append(out, Display{ID: uint32(d.id), Name: C.GoString(&d.name[0]), Main: d.main != 0,
			Rect: Rect{float64(d.x), float64(d.y), float64(d.w), float64(d.h)}, Pixels: float64(d.pixels)})
	}
	return out
}

// Allowed says macOS allows p to this program itself, or to the one it
// answers to. It asks nobody.
func Allowed(p Permission) bool { return C.sdPermission(C.int(p), 0) == C.int(Granted) }

func (m *mac) Permission(p Permission, ask bool) Grant {
	a := C.int(0)
	if ask {
		a = 1
	}
	return Grant(C.sdPermission(C.int(p), a))
}

func (m *mac) StartScreen(d Display, f Frame, beside []Thumb, fps, bitrate int, hide []uint32) error {
	C.sdCaptureStop() // none of its pictures come after this
	screenStill.forget()
	p, n := windowIDs(hide)
	return cErr(C.sdCaptureStart(C.uint32_t(d.ID), shapeOf(f, beside), C.int(fps), C.int(bitrate), p, n))
}

// shapeOf is a picture's shape for the capture.
func shapeOf(f Frame, beside []Thumb) C.sdShape {
	s := C.sdShape{w: C.int(f.W), h: C.int(f.H), side: C.int(f.Side)}
	for _, t := range beside[:min(len(beside), len(s.thumbs))] {
		on := C.int(0)
		if t.On {
			on = 1
		}
		s.thumbs[s.n] = C.sdThumb{id: C.uint32_t(t.ID), x: C.int(t.X), y: C.int(t.Y), w: C.int(t.W), h: C.int(t.H), on: on}
		s.n++
	}
	return s
}

// stripTried is a picture of f, for the tests, which can't call C: BGRA, made
// of a green screen and, for all but the last of the others, a blue one.
func stripTried(f Frame, beside []Thumb, bgra bool) []byte {
	out, kind := make([]byte, 4*f.W*f.H), C.int(0)
	if bgra {
		kind = 1
	}
	if C.sdStripTried(shapeOf(f, beside), kind, (*C.uint8_t)(unsafe.Pointer(&out[0]))) == 0 {
		return nil
	}
	return out
}

func (m *mac) StopScreen()       { C.sdCaptureStop() }
func (m *mac) Keyframe()         { C.sdCaptureKeyframe() }
func (m *mac) Bitrate(b int)     { C.sdCaptureBitrate(C.int(b)) }
func (m *mac) Hide(ids []uint32) { p, n := windowIDs(ids); C.sdCaptureHide(p, n) }

func (m *mac) Inspect(f Frame, beside []Thumb) ([]byte, time.Time, error) {
	var n C.int
	var at C.double
	var why *C.char
	p := C.sdCaptureInspect(shapeOf(f, beside), &n, &at, &why)
	if p == nil {
		return nil, time.Time{}, cErr(why)
	}
	defer C.free(p)
	return C.GoBytes(p, n), unixTime(float64(at)), nil
}

func (m *mac) Still(ctx context.Context, quiet, most time.Duration) ([]byte, time.Time, error) {
	if err := settled(ctx, quiet, most, screenStill.since); err != nil {
		return nil, time.Time{}, err
	}
	var n C.int
	var at C.double
	p := C.sdCaptureStill(&n, &at)
	if p == nil {
		return nil, time.Time{}, errors.New("the screen gave no picture")
	}
	defer C.free(p)
	return C.GoBytes(p, n), unixTime(float64(at)), nil
}

func (m *mac) StartMic() error {
	m.StopMic()
	// When running in Direct turn-based mode (IsStills) or with Speaker Lock active,
	// route 48 kHz PCM through AudioGuard -> 16 kHz PCM (or gated Opus) when ffmpeg is available.
	needPCM := m.eng != nil && (m.eng.IsStills() || (m.eng.AudioGuard != nil && m.eng.AudioGuard.Telemetry().VoiceLockActive))
	if needPCM {
		if ffmpegPath, err := exec.LookPath("ffmpeg"); err == nil {
			ctx, cancel := context.WithCancel(context.Background())
			cmd := exec.CommandContext(ctx, ffmpegPath,
				"-loglevel", "error", "-fflags", "nobuffer", "-flags", "low_delay",
				"-f", "avfoundation", "-i", ":0",
				"-f", "s16le", "-ar", "48000", "-ac", "1", "pipe:1",
			)
			outPipe, perr := cmd.StdoutPipe()
			if perr == nil && cmd.Start() == nil {
				done := make(chan struct{})
				m.micMu.Lock()
				m.micCancel = cancel
				m.micDone = done
				m.micMu.Unlock()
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
					buf := make([]byte, 960*2)
					for ctx.Err() == nil {
						if _, rerr := io.ReadFull(outPipe, buf); rerr != nil {
							return
						}
						if m.eng == nil {
							continue
						}
						at := time.Now()
						stills := m.eng.IsStills()
						pcm16k := downsample48kTo16kS16LE(buf)
						rms, out16k, rtcFrames := m.eng.AudioGuard.ObserveMicFrame(bytes.Clone(buf), pcm16k, m.eng.IsReadingTTS(), stills)
						m.eng.Loud(rms)
						if stills {
							if len(out16k) > 0 {
								m.eng.Sound(out16k, at)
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
										if ctx.Err() == nil && m.eng != nil {
											m.eng.Sound(pkt, time.Now())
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
			cancel()
		}
		if m.eng != nil && m.eng.IsStills() {
			return errors.New("install ffmpeg on macOS for Direct-mode voice transcription (or switch to WebRTC /realtime/sd)")
		}
	}
	return cErr(C.sdMicStart())
}

func (m *mac) StopMic() {
	m.micMu.Lock()
	cancel, done := m.micCancel, m.micDone
	m.micCancel, m.micDone = nil, nil
	m.micMu.Unlock()
	if cancel != nil {
		cancel()
		if done != nil {
			<-done
		}
	}
	C.sdMicStop()
}

func (m *mac) Speak(n int, text string) error {
	s := C.CString(text)
	defer C.free(unsafe.Pointer(s))
	return cErr(C.sdSpeak(C.int(n), s))
}
func (m *mac) Hush()           { C.sdHush() }
func (m *mac) StartTap() error { return cErr(C.sdTapStart()) }
func (m *mac) StopTap()        { C.sdTapStop() }
func (m *mac) LetGo()          { C.sdLetGo() }
func (m *mac) Over(x, y float64, ids []uint32) bool {
	p, n := windowIDs(ids)
	return C.sdOverWindow(C.double(x), C.double(y), p, n) != 0
}
func (m *mac) Under(x, y float64, ids []uint32) bool {
	if at := uint32(C.sdWindowAt(C.double(x), C.double(y))); at != 0 {
		return slices.Contains(ids, at)
	}
	return m.Over(x, y, ids) // it isn't known
}

// runApp runs the main thread's loop, which the overlay and the keyboard's
// layout need, until stopApp.
func runApp()  { C.sdRunApp() }
func stopApp() { C.sdStopApp() }

// watch has the display changes and the user's leaving told, from the main
// thread before runApp.
func watch() { C.sdWatch() }

// Available reports whether this platform provides a native Skydive Host engine.
const Available = true

// PlatformName returns the human-readable OS name for Skydive prompts.
func PlatformName() string { return "macOS" }

// NewHost binds the native macOS ScreenCaptureKit + CGEvent Host to eng.
func NewHost(eng *Engine) Host {
	if eng != nil {
		native.Store(&hooks{
			video:  eng.Picture,
			watch:  eng.Watched,
			audio:  eng.Sound,
			loud:   eng.Loud,
			played: eng.Played,
			spoken: eng.Spoken,
			user:   eng.Input,
			failed: eng.Failed,
			clear:  eng.Cleared,
			moved:  func() { go eng.Arranged() },
			away:   eng.Away,
		})
	}
	return &mac{eng: eng}
}
