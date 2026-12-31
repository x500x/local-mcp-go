package skydive

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStreamingGhostwriterInterruptAndVoiceStopReflex(t *testing.T) {
	var slowStream atomic.Bool
	var llmHits atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"workbuddy/deepseek-v4.1-flash","free":true,"tool_call":true,"reasoning_levels":["none","low"],"native_endpoints":["/v1/chat/completions"],"modalities":{"input":["text","image"]}}]}`))
			return
		case "/v1/chat/completions":
			llmHits.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			fl, _ := w.(http.Flusher)
			chunks := []string{"残阳如血，", "断崖之上寒风呼啸。\n", "少年缓缓拔出长剑。"}
			if slowStream.Load() {
				chunks = []string{"第一段开始写入，", "第二段还在慢慢写，", "第三段不应该被写完，", "第四段也不应该出现。"}
			}
			for _, ch := range chunks {
				if r.Context().Err() != nil {
					return
				}
				_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", ch)
				if fl != nil {
					fl.Flush()
				}
				if slowStream.Load() {
					time.Sleep(180 * time.Millisecond)
				} else {
					time.Sleep(10 * time.Millisecond)
				}
			}
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			if fl != nil {
				fl.Flush()
			}
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mgr := NewManager(t.TempDir(), func() Settings {
		return Settings{
			BaseURL: srv.URL,
			HUD:     false,
		}
	}, nil)
	defer mgr.Close()

	b := &box{
		grants: [3]Grant{Granted, Granted, Granted},
	}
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
				ActiveWindow: &ReflexWindow{
					HWND:      1001,
					Process:   "Notepad.exe",
					Title:     "无标题 - Notepad",
					ClassName: "Notepad",
					Bounds:    ReflexBounds{X: 300, Y: 100, Width: 800, Height: 600, ClickX: 700, ClickY: 400},
				},
				FocusedControl: &ReflexControl{
					HWND:      1002,
					Role:      "textbox",
					ClassName: "RichEditD2DPT",
					Enabled:   true,
					Bounds:    ReflexBounds{X: 310, Y: 150, Width: 780, Height: 520, ClickX: 700, ClickY: 410},
				},
			}, nil
		},
	})

	// 1. Casual complaint ("我没说计算器啊。" / "你在瞎理解什么？") MUST NOT trigger any LLM call or desktop typing
	mgr.dispatchLocalDesktopEvent("我没说计算器啊。", 0)
	mgr.dispatchLocalDesktopEvent("你在瞎理解什么？", 0)
	time.Sleep(60 * time.Millisecond)
	if llmHits.Load() != 0 {
		t.Fatalf("expected 0 LLM calls on casual side complaints, got %d", llmHits.Load())
	}

	// 2. Open-ended creative writing ("往里面随便写点小说。") streams live into Notepad while keeping directVoice=true!
	_ = b.desk.take()
	mgr.noteOpenedApp("记事本")
	mgr.dispatchLocalDesktopEvent("往里面随便写点小说。", 0)

	deadline := time.Now().Add(3 * time.Second)
	var actions string
	for time.Now().Before(deadline) {
		actions += b.desk.take()
		if !mgr.IsSemanticTaskActive() && strings.Contains(actions, "少年缓缓拔出长剑") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(actions, "残阳如血") || !strings.Contains(actions, "少年缓缓拔出长剑") || !strings.Contains(actions, "36(") {
		t.Fatalf("expected streamed multiline novel typed into Notepad, got desk log: %q", actions)
	}
	if !mgr.Status(context.Background()).DirectVoice {
		t.Fatalf("expected directVoice to remain active after streaming ghostwrite")
	}

	// 3. Mid-stream spoken interrupt ("别写了") cancels active streaming write within <80ms without turning off directVoice
	slowStream.Store(true)
	_ = b.desk.take()
	mgr.dispatchLocalDesktopEvent("继续往下写一段长篇小说。", 0)
	for i := 0; i < 30 && !mgr.IsSemanticTaskActive(); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(90 * time.Millisecond)
	resInterrupt := mgr.ExecuteLocalReflex(context.Background(), "够了，别写了")
	if !resInterrupt.Handled || resInterrupt.Action != "cancel_task" {
		t.Fatalf("expected cancel_task reflex on '别写了', got %+v", resInterrupt)
	}
	time.Sleep(40 * time.Millisecond)
	if mgr.IsSemanticTaskActive() {
		t.Fatalf("expected semantic task to be canceled immediately")
	}
	partialLog := b.desk.take()
	if strings.Contains(partialLog, "第四段也不应该出现") {
		t.Fatalf("expected streaming write to abort before trailing chunks, got %q", partialLog)
	}
	if !mgr.Status(context.Background()).DirectVoice {
		t.Fatalf("expected directVoice to stay active after mid-task interrupt")
	}

	// 4. Natural spoken stop-listening command ("我已经发现问题了，你可以停了。") shuts down directVoice cleanly
	resStop := mgr.ExecuteLocalReflex(context.Background(), "我已经发现问题了，你可以停了。")
	if !resStop.Handled || resStop.Action != "stop_voice" {
		t.Fatalf("expected stop_voice reflex on '我已经发现问题了，你可以停了。', got %+v", resStop)
	}
	for i := 0; i < 20; i++ {
		if !mgr.Status(context.Background()).DirectVoice {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if mgr.Status(context.Background()).DirectVoice {
		t.Fatalf("expected directVoice=false after spoken stop command")
	}
}

func TestInPlaceVisionAgentMultiStepToolOps(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"auto/glm-5.3-flash","tool_call":true,"reasoning_levels":["low"],"native_endpoints":["/v1/chat/completions"],"modalities":{"input":["text"]}}]}`))
			return
		case "/v1/chat/completions":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"name":"desktop_act","arguments":"{\"operations\":[{\"op\":\"click\",\"x\":520,\"y\":340},{\"op\":\"type\",\"text\":\"Hello Skydive\",\"press_enter\":true},{\"op\":\"done\",\"summary\":\"已完成点击并输入\"}]}"}}]}}]}`))
			return
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mgr := NewManager(t.TempDir(), func() Settings {
		return Settings{BaseURL: srv.URL, HUD: false}
	}, nil)
	defer mgr.Close()

	b := &box{
		grants: [3]Grant{Granted, Granted, Granted},
	}
	mgr.mu.Lock()
	eng := mgr.ensureEngineLocked()
	eng.Host = b
	mgr.host = b
	mgr.directVoice = true
	mgr.mu.Unlock()

	mgr.SetScreenPerception(&ScreenPerception{
		AllowAction: func() bool { return true },
		CaptureUI: func() (ReflexUISnapshot, error) {
			return ReflexUISnapshot{ScreenWidth: 1920, ScreenHeight: 1080}, nil
		},
	})

	mgr.dispatchLocalDesktopEvent("点一下输入框然后帮我填好并提交", 0)
	deadline := time.Now().Add(3 * time.Second)
	var actions string
	for time.Now().Before(deadline) {
		actions += b.desk.take()
		if !mgr.IsSemanticTaskActive() && strings.Contains(actions, "Hello Skydive") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(actions, "520") || !strings.Contains(actions, "Hello Skydive") {
		t.Fatalf("expected multi-op click + type execution, got %q", actions)
	}
	snap := mgr.Status(context.Background())
	if !snap.DirectVoice || !strings.Contains(snap.HUD.ModelReply, "已完成点击并输入") {
		t.Fatalf("expected directVoice=true and HUD summary updated, got DirectVoice=%v Reply=%q", snap.DirectVoice, snap.HUD.ModelReply)
	}
}
