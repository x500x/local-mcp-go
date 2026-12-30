package skydive

import (
	"context"
	"encoding/json"
	"image"
	"image/color"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/x500x/local-mcp-go/internal/skydive/driver"
)

func TestDragWithoutPointHoldsButtonUntilRelease(t *testing.T) {
	d := &desk{x: 100, y: 100}
	ex := &Executor{
		Desk:  d,
		Frame: func(time.Time) Frame { return FrameFor(Rect{W: 1280, H: 800}) },
		Speed: func() Speed { return Fast },
	}
	now := time.Now()
	run := func(raw string) {
		t.Helper()
		cmd, err := ParseCommand(json.RawMessage(raw))
		if err != nil {
			t.Fatalf("ParseCommand(%s): %v", raw, err)
		}
		if err := ex.Run(context.Background(), Update{ID: "u", Seen: now, Got: now, Command: cmd}); err != nil {
			t.Fatalf("Run(%s): %v", raw, err)
		}
	}

	// Reproduce upstream Issue #11687 sequence: move -> drag(button, no point) -> move -> release
	run(`{"type":"computer.move","x":{"absolute":427},"y":{"absolute":300}}`)
	run(`{"type":"computer.drag","button":"right"}`)
	if got := ex.heldButton(); got != "right" {
		t.Fatalf("expected right button to stay held after point-less drag, got %q", got)
	}
	run(`{"type":"computer.move","x":{"absolute":520},"y":{"absolute":340}}`)
	if got := ex.heldButton(); got != "right" {
		t.Fatalf("expected right button to remain held during subsequent move, got %q", got)
	}
	run(`{"type":"computer.release"}`)
	if got := ex.heldButton(); got != "" {
		t.Fatalf("expected button to be released after computer.release, got %q", got)
	}
}

func TestComposeFrameRGBAWithStripAndCanvas(t *testing.T) {
	d1 := Display{ID: 1, Name: "Main", Main: true, Rect: Rect{X: 0, Y: 0, W: 1920, H: 1080}}
	d2 := Display{ID: 2, Name: "Side", Main: false, Rect: Rect{X: 1920, Y: 0, W: 1920, H: 1080}}
	sh, ok := shotOf([]Display{d1, d2}, 0, 1)
	if !ok {
		t.Fatal("shotOf failed")
	}
	src := image.NewRGBA(image.Rect(0, 0, 320, 180))
	for i := 0; i < len(src.Pix); i += 4 {
		src.Pix[i+0] = 30
		src.Pix[i+1] = 140
		src.Pix[i+2] = 60
		src.Pix[i+3] = 255
	}
	var c Canvas
	rawInk := json.RawMessage(`{"type":"computer.ink","tool":"pen","gesture":"stroke","color":"#007aff","size":8,"points":[[100,100],[300,200]]}`)
	cmd, err := ParseCommand(rawInk)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Do(cmd, sh.frame); err != nil {
		t.Fatal(err)
	}
	thumbs := sh.thumbs(sh.frame)
	if len(thumbs) != 2 {
		t.Fatalf("expected 2 strip thumbnails, got %d", len(thumbs))
	}
	out := ComposeFrameRGBA(src, d1, sh.frame, thumbs, nil, c.Shapes())
	if out == nil || out.Bounds().Dx() != sh.frame.W || out.Bounds().Dy() != sh.frame.H {
		t.Fatalf("unexpected composed bounds: %v vs %+v", out.Bounds(), sh.frame)
	}
	borderPx := out.RGBAAt(thumbs[0].X-1, thumbs[0].Y-1)
	wantRed := color.RGBA{255, 59, 48, 255}
	if borderPx != wantRed {
		t.Fatalf("expected active thumbnail red border %v, got %v", wantRed, borderPx)
	}
	jpg, err := EncodeFrameJPEG(out)
	if err != nil || len(jpg) < 512 {
		t.Fatalf("EncodeFrameJPEG failed: err=%v len=%d", err, len(jpg))
	}
}

func TestDirectLinkEndToEndWithMockVisionServer(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"qwen/qwen3.5-vl","tool_call":true,"modalities":{"input":["text","image"]}}]}`))
			return
		}
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		step := calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if step == 1 {
			_, _ = w.Write([]byte(`{
				"choices": [{
					"message": {
						"content": "Clicking search box and typing masked token",
						"tool_calls": [{
							"id": "call_1",
							"type": "function",
							"function": {
								"name": "act",
								"arguments": "{\"actions\":[{\"do\":\"click\",\"x\":500,\"y\":500},{\"do\":\"type\",\"text\":\"{{TOKEN_1}}\"}]}"
							}
						}]
					}
				}]
			}`))
			return
		}
		_, _ = w.Write([]byte(`{
			"choices": [{
				"message": {
					"content": "",
					"tool_calls": [{
						"id": "call_2",
						"type": "function",
						"function": {
							"name": "done",
							"arguments": "{\"say\":\"Task finished cleanly.\"}"
						}
					}]
				}
			}]
		}`))
	}))
	defer srv.Close()

	ok, models, err := ProbeLocalMagpie(context.Background(), srv.URL, "test-key")
	if err != nil || !ok || len(models) == 0 || models[0].ID != "qwen/qwen3.5-vl" {
		t.Fatalf("ProbeLocalMagpie failed: ok=%v models=%+v err=%v", ok, models, err)
	}

	b := &box{
		grants:   [3]Grant{Granted, Granted, Granted},
		arranged: []Display{{ID: 1, Name: "Main", Main: true, Rect: Rect{0, 0, 1280, 800}}},
		still: func() ([]byte, time.Time, error) {
			img := image.NewRGBA(image.Rect(0, 0, 64, 64))
			jpg, jerr := EncodeFrameJPEG(img)
			return jpg, time.Now(), jerr
		},
	}

	var dl *directLink
	privacy := &PrivacyHook{
		Enabled: func() bool { return true },
		RestoreJSON: func(raw json.RawMessage) json.RawMessage {
			return json.RawMessage(strings.ReplaceAll(string(raw), "{{TOKEN_1}}", "real_secret_val"))
		},
	}

	doneCh := make(chan string, 1)
	var eng *Engine
	eng = &Engine{
		Host: b,
		Tell: func(n Note) {
			if n.Note == "offer" && dl != nil {
				code, ans := dl.BindOffer(n.Body)
				go eng.Do(Order{Do: "answer", Status: code, Body: ans})
			}
			if n.Note == "state" && n.State == Ready && n.Label == "Task finished cleanly." {
				select {
				case doneCh <- n.Label:
				default:
				}
			}
		},
		NewLink: func(on LinkEvents) (Link, error) {
			l, _ := NewDirectLink(DirectLinkOptions{
				BaseURL:  srv.URL,
				APIKey:   "test-key",
				Model:    "qwen/qwen3.5-vl",
				Platform: "Windows",
				Privacy:  privacy,
				OnStep:   func(driver.Step) {},
			}, on)
			dl = l.(*directLink)
			return l, nil
		},
	}
	b.picture = eng.Picture
	defer eng.Do(Order{Do: "end"})

	eng.Do(Order{Do: "start", Config: &Config{Model: "qwen/qwen3.5-vl", Speed: Fast}})
	eng.Do(Order{Do: "text", Text: "Fill the token box"})

	select {
	case label := <-doneCh:
		if label != "Task finished cleanly." {
			t.Fatalf("unexpected finish label: %q", label)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("timed out waiting for DirectLink turn completion")
	}

	logged := b.take()
	if !strings.Contains(logged, "type(real_secret_val)") {
		t.Fatalf("expected privacy-restored typed text in desk log, got: %s", logged)
	}
}

func TestEffectiveHideWindowsDefaultUnHiddenDuringActiveSession(t *testing.T) {
	mgr := NewManager(t.TempDir(), func() Settings {
		return Settings{
			Mode:     "auto",
			Speed:    Balanced,
			Remember: true,
			// HideWindows omitted -> defaults to false (not hidden)
		}
	}, nil)

	// 1. When idle, EffectiveHideWindows preserves global HIDE_TASK_WINDOWS (true).
	if !mgr.EffectiveHideWindows(true) {
		t.Fatal("expected EffectiveHideWindows(true) == true while Skydive is idle")
	}

	// 2. While a Skydive session is active, default HideWindows is false (windows stay visible).
	mgr.mu.Lock()
	mgr.state = Working
	mgr.activeHideWin = false
	mgr.mu.Unlock()
	if mgr.EffectiveHideWindows(true) {
		t.Fatal("expected EffectiveHideWindows(true) == false (unhidden) while Skydive is active by default")
	}

	// 3. Toggling SetActiveHideWindows(true) opts into hiding windows during Skydive.
	mgr.SetActiveHideWindows(true)
	if !mgr.EffectiveHideWindows(false) {
		t.Fatal("expected EffectiveHideWindows(false) == true after SetActiveHideWindows(true)")
	}

	// 4. Once session ends, falls back to global setting again.
	mgr.mu.Lock()
	mgr.state = Ended
	mgr.mu.Unlock()
	if !mgr.EffectiveHideWindows(true) || mgr.EffectiveHideWindows(false) {
		t.Fatal("expected EffectiveHideWindows to fall back to global setting once session ended")
	}
}
