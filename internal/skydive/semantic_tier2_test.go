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

func TestMCPBrainLeaseNoUtteranceStealingCoalesceRewriteAndInstantStop(t *testing.T) {
	var localTier2Hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"auto/deepseek-v4.1-flash","tool_call":true,"reasoning_levels":["none"],"native_endpoints":["/v1/chat/completions"],"modalities":{"input":["text"]}}]}`))
		case "/v1/chat/completions":
			localTier2Hits.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"全新的小说段落\"}}]}\n\ndata: [DONE]\n\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mgr := NewManager(t.TempDir(), func() Settings {
		return Settings{BaseURL: srv.URL, HUD: false}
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
				ActiveWindow: &ReflexWindow{HWND: 2001, Process: "Notepad.exe", Title: "*旧内容 - Notepad", ClassName: "Notepad"},
				FocusedControl: &ReflexControl{
					HWND:         2002,
					Role:         "textbox",
					ClassName:    "RichEditD2DPT",
					TextLength:   42,
					ValuePreview: "之前没删掉的旧小说内容",
					Enabled:      true,
				},
			}, nil
		},
	})

	// 1. Standalone Ghostwriter rewrite with existing editor content (TextLength > 0):
	//    MUST send Ctrl+A (key 0 with ModControl) + Backspace (key 51) before typing new text!
	_ = b.desk.take()
	mgr.dispatchLocalDesktopEvent("重新换写一段小说", 0)
	deadline := time.Now().Add(2 * time.Second)
	var rwLog string
	for time.Now().Before(deadline) {
		rwLog += b.desk.take()
		if !mgr.IsSemanticTaskActive() && strings.Contains(rwLog, "全新的小说段落") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	idxClear := strings.Index(rwLog, "51(") // macOS key 51 = Backspace
	idxType := strings.Index(rwLog, "全新的小说段落")
	if idxClear < 0 || idxType < 0 || idxClear > idxType {
		t.Fatalf("expected Ghostwriter to clear existing editor content (Ctrl+A + Backspace) before typing new text, got desk log: %q", rwLog)
	}
	localTier2Hits.Store(0)

	// 2. Activate MCP Brain Lease via ListenDirectVoice returning Utterance #1, then simulate 2 utterances
	//    arriving during the cloud model's inter-call thinking gap (when len(waiters) == 0!).
	//    Local Tier-1/Tier-2 MUST NOT hijack or consume them, and the next ListenDirectVoice(afterSeq=1)
	//    MUST coalesce both multi-breath utterances cleanly!
	fakePCM := make([]byte, 16000) // 0.5s @ 16 kHz
	mgr.commitDirectUtteranceInternal(fakePCM, "打开记事本。", "sherpa-onnx:dual", 0.99)
	ctx1, cancel1 := context.WithTimeout(context.Background(), 300*time.Millisecond)
	res1, err1 := mgr.ListenDirectVoice(ctx1, DirectListenOptions{Timeout: 100 * time.Millisecond, KeepListening: true})
	cancel1()
	if err1 != nil || !res1.Heard || res1.Utterance == nil || res1.Utterance.Seq != 1 {
		t.Fatalf("expected ListenDirectVoice to return seq=1, got res=%+v err=%v", res1, err1)
	}

	// Pin a model reply in the HUD whisper platter; verify inter-call utterancesneither steal nor wipe it.
	mgr.SetHUDModelReply("刚才是因为路径原因，现已补打开。", false)

	// Now len(waiters) == 0 (inter-call gap), while MCP Brain Lease is active!
	mgr.commitDirectUtteranceInternal(fakePCM, "之前的内容没删掉啊。", "sherpa-onnx:dual", 0.99)
	mgr.commitDirectUtteranceInternal(fakePCM, "帮我换写一段。", "sherpa-onnx:dual", 0.99)
	time.Sleep(60 * time.Millisecond)
	if localTier2Hits.Load() != 0 {
		t.Fatalf("expected 0 local Tier-2 hijack hits while MCP Brain Lease is active, got %d", localTier2Hits.Load())
	}
	if mgr.HUDStatus().ModelReply != "刚才是因为路径原因，现已补打开。" {
		t.Fatalf("expected pinned HUD whisper platter reply to remain intact, got %q", mgr.HUDStatus().ModelReply)
	}

	trTrue := true
	ctx2, cancel2 := context.WithTimeout(context.Background(), 300*time.Millisecond)
	res2, err2 := mgr.ListenDirectVoice(ctx2, DirectListenOptions{AfterSeq: 1, Timeout: 100 * time.Millisecond, KeepListening: true, Transcribe: &trTrue})
	cancel2()
	if err2 != nil || !res2.Heard || res2.Utterance == nil {
		t.Fatalf("expected coalesced utterance on follow-up ListenDirectVoice, got res=%+v err=%v", res2, err2)
	}
	if res2.Utterance.Seq != 3 || res2.Utterance.Transcript != "之前的内容没删掉啊。 帮我换写一段。" {
		t.Fatalf("expected coalesced seq=3 transcript, got seq=%d transcript=%q", res2.Utterance.Seq, res2.Utterance.Transcript)
	}

	// 3. Compound conversational stop command ("我觉得你可以停了，因为我发现了一些问题那。") MUST cut off
	//    directVoice in 0ms EVEN WHILE an MCP ListenDirectVoice waiter is actively waiting, whereas negation
	//    ("先别停，继续听我说") MUST NOT stop!
	if isStopListeningReflexCommand("先别停，继续听我说", "先别停", false) {
		t.Fatalf("expected negation '先别停' NOT to trigger stop-listening")
	}

	waitDone := make(chan DirectListenResult, 1)
	go func() {
		lctx, lcancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer lcancel()
		r, _ := mgr.ListenDirectVoice(lctx, DirectListenOptions{AfterSeq: 3, Timeout: 1500 * time.Millisecond, KeepListening: true, Transcribe: &trTrue})
		waitDone <- r
	}()
	time.Sleep(35 * time.Millisecond) // ensure waiter is registered
	mgr.commitDirectUtteranceInternal(fakePCM, "我觉得你可以停了，因为我发现了一些问题那。", "sherpa-onnx:dual", 0.99)

	select {
	case rStop := <-waitDone:
		if !rStop.Heard || rStop.Listening || rStop.Utterance == nil || !strings.Contains(rStop.Utterance.Transcript, "你可以停了") {
			t.Fatalf("expected immediate wakeup with Heard=true Listening=false on compound stop command, got %+v", rStop)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("timed out waiting for ListenDirectVoice to wake on compound stop command")
	}
}

