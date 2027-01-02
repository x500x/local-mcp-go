package skydive

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestHybridWebMCPCoPilotFastLocalReflexAndComplexEscalation(t *testing.T) {
	mgr := NewManager(t.TempDir(), func() Settings {
		return Settings{HUD: false}
	}, nil)
	defer mgr.Close()

	b := &box{grants: [3]Grant{Granted, Granted, Granted}}
	mgr.mu.Lock()
	eng := mgr.ensureEngineLocked()
	eng.Host = b
	mgr.host = b
	mgr.directVoice = true
	mgr.mu.Unlock()

	mgr.SetScreenPerception(&ScreenPerception{
		AllowAction: func() bool { return true },
		CaptureUI: func() (ReflexUISnapshot, error) {
			return ReflexUISnapshot{
				ScreenWidth:  1920,
				ScreenHeight: 1080,
				Controls: []ReflexControl{
					{
						Role:    "button",
						Text:    "发送",
						Enabled: true,
						Bounds:  ReflexBounds{X: 780, Y: 580, Width: 80, Height: 36, ClickX: 820, ClickY: 598},
					},
				},
			}, nil
		},
	})

	// Pin a previous Gemini Web reply on the HUD whisper platter; local hybrid reflexes MUST preserve it.
	mgr.SetHUDModelReply("已经帮你整理好了大纲。", false)

	// Start an active Web MCP ListenDirectVoice waiter with LocalReflex=true (default for Gemini Web).
	trTrue := true
	lrTrue := true
	listenDone := make(chan DirectListenResult, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		r, err := mgr.ListenDirectVoice(ctx, DirectListenOptions{
			Timeout:       2500 * time.Millisecond,
			KeepListening: true,
			Transcribe:    &trTrue,
			LocalReflex:   &lrTrue,
		})
		if err != nil {
			t.Errorf("ListenDirectVoice err: %v", err)
		}
		listenDone <- r
	}()
	time.Sleep(40 * time.Millisecond)

	fakePCM := make([]byte, 16000)
	_ = b.desk.take()

	// 1. Deterministic single-step commands ("往下滚", "点击发送") MUST execute locally (<50ms)
	//    WITHOUT waking/stalling the Web MCP cloud turn, AND preserve the pinned whisper platter reply!
	mgr.commitDirectUtteranceInternal(fakePCM, "往下滚", "sherpa-onnx:dual", 0.99)
	mgr.commitDirectUtteranceInternal(fakePCM, "点击发送", "sherpa-onnx:dual", 0.99)
	time.Sleep(50 * time.Millisecond)

	select {
	case early := <-listenDone:
		t.Fatalf("expected deterministic reflexes NOT to waste a Web MCP round-trip, got early wake: %+v", early)
	default:
	}

	deskLog := b.desk.take()
	if !strings.Contains(deskLog, "scroll") || !strings.Contains(deskLog, "820") {
		t.Fatalf("expected immediate local scroll + UIA-backed click(820,598), got desk log: %q", deskLog)
	}
	if gotReply := mgr.HUDStatus().ModelReply; gotReply != "已经帮你整理好了大纲。" {
		t.Fatalf("expected pinned HUD reply preserved during local hybrid reflexes, got %q", gotReply)
	}

	// 2. Complex/semantic instruction ("帮我根据屏幕上这段报错分析原因") MUST immediately wake Web MCP
	//    AND attach both recentLocalActions so Gemini Web retains complete memory!
	mgr.commitDirectUtteranceInternal(fakePCM, "帮我根据屏幕上这段报错分析原因", "sherpa-onnx:dual", 0.99)

	select {
	case res := <-listenDone:
		if !res.Heard || res.Utterance == nil || !res.HybridLocalReflex {
			t.Fatalf("expected Web MCP wake with Heard=true HybridLocalReflex=true, got %+v", res)
		}
		if !strings.Contains(res.Utterance.Transcript, "分析原因") {
			t.Fatalf("unexpected escalated transcript: %q", res.Utterance.Transcript)
		}
		if len(res.RecentLocalActions) != 2 {
			t.Fatalf("expected 2 recentLocalActions attached for Gemini Web continuity, got %d: %+v", len(res.RecentLocalActions), res.RecentLocalActions)
		}
		if res.RecentLocalActions[0].Action != "scroll_down" || res.RecentLocalActions[1].Action != "click_target" {
			t.Fatalf("unexpected recentLocalActions order/actions: %+v", res.RecentLocalActions)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("timed out waiting for complex instruction to wake Web MCP")
	}

	// 3. Frustrated compound stop phrase ("算了算了算了，停了停了吧。") MUST immediately cut off voice in 0ms!
	if !isStopListeningReflexCommand("算了算了算了，停了停了吧。", "算了算了算了，停了停了吧", true) {
		t.Fatal("expected '算了算了算了，停了停了吧。' to trigger instant stop-listening reflex")
	}
}
