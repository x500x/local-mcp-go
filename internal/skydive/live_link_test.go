package skydive

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/x500x/local-mcp-go/internal/skydive/driver"
)

// wsServerConn is a lightweight RFC 6455 server connection for deterministic full-duplex tests.
type wsServerConn struct {
	conn net.Conn
	rd   *bufio.Reader
	mu   sync.Mutex
}

func upgradeTestWS(t *testing.T, w http.ResponseWriter, r *http.Request) *wsServerConn {
	t.Helper()
	hj, ok := w.(http.Hijacker)
	if !ok {
		t.Fatalf("httptest ResponseWriter does not support Hijack")
	}
	key := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	if key == "" {
		t.Fatalf("missing Sec-WebSocket-Key")
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		t.Fatalf("hijack failed: %v", err)
	}
	accept := computeWSAccept(key)
	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"
	if _, err := rw.WriteString(resp); err != nil {
		t.Fatalf("write 101 failed: %v", err)
	}
	_ = rw.Flush()
	return &wsServerConn{conn: conn, rd: rw.Reader}
}

func (s *wsServerConn) writeServerFrame(opcode byte, payload []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var hdr [10]byte
	hdr[0] = 0x80 | (opcode & 0x0F)
	n := len(payload)
	hdrLen := 2
	switch {
	case n < 126:
		hdr[1] = byte(n)
	case n <= 65535:
		hdr[1] = 126
		binary.BigEndian.PutUint16(hdr[2:4], uint16(n))
		hdrLen = 4
	default:
		hdr[1] = 127
		binary.BigEndian.PutUint64(hdr[2:10], uint64(n))
		hdrLen = 10
	}
	if _, err := s.conn.Write(hdr[:hdrLen]); err != nil {
		return err
	}
	if n > 0 {
		_, err := s.conn.Write(payload)
		return err
	}
	return nil
}

func (s *wsServerConn) writeJSON(opcode byte, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.writeServerFrame(opcode, b)
}

func (s *wsServerConn) readClientJSON() (map[string]any, error) {
	for {
		var b2 [2]byte
		if _, err := io.ReadFull(s.rd, b2[:]); err != nil {
			return nil, err
		}
		op := b2[0] & 0x0F
		masked := (b2[1] & 0x80) != 0
		length := uint64(b2[1] & 0x7F)
		switch length {
		case 126:
			var ext [2]byte
			if _, err := io.ReadFull(s.rd, ext[:]); err != nil {
				return nil, err
			}
			length = uint64(binary.BigEndian.Uint16(ext[:]))
		case 127:
			var ext [8]byte
			if _, err := io.ReadFull(s.rd, ext[:]); err != nil {
				return nil, err
			}
			length = binary.BigEndian.Uint64(ext[:])
		}
		var mask [4]byte
		if masked {
			if _, err := io.ReadFull(s.rd, mask[:]); err != nil {
				return nil, err
			}
		}
		payload := make([]byte, int(length))
		if length > 0 {
			if _, err := io.ReadFull(s.rd, payload); err != nil {
				return nil, err
			}
			if masked {
				for i := range payload {
					payload[i] ^= mask[i&3]
				}
			}
		}
		if op == wsOpClose {
			return nil, io.EOF
		}
		if op == wsOpPing {
			_ = s.writeServerFrame(wsOpPong, payload)
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(payload, &m); err != nil {
			return nil, err
		}
		return m, nil
	}
}

func makeSolidTestJPEG(w, h int, c color.RGBA) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 75})
	return buf.Bytes()
}

func TestGeminiLiveBidiFullDuplexAudioScreenToolsAndBargeIn(t *testing.T) {
	var gotSetupModel string
	var gotAudioChunks atomic.Int32
	var gotVideoFrames atomic.Int32
	toolRespCh := make(chan map[string]any, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws := upgradeTestWS(t, w, r)
		defer ws.conn.Close()

		// 1. Read client setup message
		setupMsg, err := ws.readClientJSON()
		if err != nil {
			return
		}
		if setupObj, ok := setupMsg["setup"].(map[string]any); ok {
			gotSetupModel, _ = setupObj["model"].(string)
		}
		// Send setupComplete over a BINARY WebSocket frame (matching Google's live server behavior)
		_ = ws.writeJSON(wsOpBinary, map[string]any{"setupComplete": map[string]any{}})

		// Trigger a closed-loop desktop tool call + streamed 24 kHz audio + live output transcription
		go func() {
			time.Sleep(80 * time.Millisecond)
			pcm24k := make([]byte, 960) // 20ms @ 24 kHz s16le
			for i := 0; i < len(pcm24k); i += 2 {
				binary.LittleEndian.PutUint16(pcm24k[i:i+2], uint16(int16(6000)))
			}
			_ = ws.writeJSON(wsOpBinary, map[string]any{
				"serverContent": map[string]any{
					"inputTranscription":  map[string]any{"text": "点击中间并输入你好"},
					"outputTranscription": map[string]any{"text": "好的，马上点击并输入。"},
					"modelTurn": map[string]any{
						"parts": []map[string]any{
							{
								"inlineData": map[string]any{
									"mimeType": "audio/pcm;rate=24000",
									"data":     base64.StdEncoding.EncodeToString(pcm24k),
								},
							},
						},
					},
				},
			})
			_ = ws.writeJSON(wsOpBinary, map[string]any{
				"toolCall": map[string]any{
					"functionCalls": []map[string]any{
						{
							"id":   "call_click_1",
							"name": "mouse_click",
							"args": map[string]any{"x": 500.0, "y": 250.0, "button": "left", "clicks": 1},
						},
						{
							"id":   "call_type_2",
							"name": "type_text",
							"args": map[string]any{"text": "HelloLive"},
						},
					},
				},
			})
		}()

		for {
			m, rerr := ws.readClientJSON()
			if rerr != nil {
				return
			}
			if ri, ok := m["realtimeInput"].(map[string]any); ok {
				if _, hasAud := ri["audio"]; hasAud {
					gotAudioChunks.Add(1)
				}
				if _, hasVid := ri["video"]; hasVid {
					gotVideoFrames.Add(1)
				}
			}
			if tr, ok := m["toolResponse"].(map[string]any); ok {
				select {
				case toolRespCh <- tr:
				default:
				}
				// Also test server-side interruption flushing client audio queue
				_ = ws.writeJSON(wsOpBinary, map[string]any{
					"serverContent": map[string]any{"interrupted": true},
				})
			}
		}
	}))
	defer srv.Close()

	var frameColor atomic.Int32
	frameColor.Store(1)
	b := &box{
		grants:   [3]Grant{Granted, Granted, Granted},
		arranged: []Display{{ID: 1, Name: "Main", Main: true, Rect: Rect{0, 0, 1280, 720}}},
		still: func() ([]byte, time.Time, error) {
			if frameColor.Load() == 1 {
				return makeSolidTestJPEG(320, 180, color.RGBA{R: 20, G: 40, B: 80, A: 255}), time.Now(), nil
			}
			return makeSolidTestJPEG(320, 180, color.RGBA{R: 220, G: 90, B: 30, A: 255}), time.Now(), nil
		},
	}

	var playedBytes atomic.Int32
	var flushCount atomic.Int32
	var latestHUDReply atomic.Value
	var heardText atomic.Value
	var pending *liveLink

	var eng *Engine
	eng = &Engine{
		Host: b,
		Tell: func(n Note) {
			if n.Note == "offer" && pending != nil {
				body := n.Body
				p := pending
				go func() {
					code, ans := p.BindOffer(body)
					eng.Do(Order{Do: "answer", Status: code, Body: ans})
				}()
			}
		},
		NewLink: func(on LinkEvents) (Link, error) {
			wsBase := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/google.ai.generativelanguage.v1beta.GenerativeService.BidiGenerateContent"
			ll, _ := NewLiveLink(LiveLinkOptions{
				BaseURL: wsBase,
				APIKey:  "test-gemini-key",
				Model:   "gemini-2.5-flash-native-audio-preview-12-2025",
				PlayAudio: func(pcm []byte, sr, ch int) error {
					if sr == 24000 && ch == 1 {
						playedBytes.Add(int32(len(pcm)))
					}
					return nil
				},
				FlushAudio: func() {
					flushCount.Add(1)
				},
				OnHeard: func(txt string) {
					heardText.Store(txt)
				},
				OnReplyDelta: func(txt string, _ bool) {
					latestHUDReply.Store(txt)
				},
				OnStep: func(_ driver.Step) {},
			}, on)
			pending = ll.(*liveLink)
			return ll, nil
		},
	}

	eng.Do(Order{
		Do: "start",
		Config: &Config{
			Model: "gemini-2.5-flash-native-audio-preview-12-2025",
			Speed: Fast,
			Voice: true,
		},
	})
	defer eng.Do(Order{Do: "end"})

	// Wait for toolResponse round-trip
	var tr map[string]any
	select {
	case tr = <-toolRespCh:
	case <-time.After(4 * time.Second):
		t.Fatalf("timed out waiting for Gemini Live closed-loop desktop toolResponse")
	}

	if gotSetupModel != "models/gemini-2.5-flash-native-audio-preview-12-2025" {
		t.Fatalf("expected normalized models/ prefix in Gemini setup, got %q", gotSetupModel)
	}

	// Stream three 20ms 16 kHz microphone chunks through Engine.Sound -> LiveLink.Audio
	chunk20ms := make([]byte, 640)
	for i := 0; i < 3; i++ {
		eng.Sound(chunk20ms, time.Now())
	}
	// Trigger a visual delta on the screen and wait one tick
	frameColor.Store(2)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if gotAudioChunks.Load() >= 1 && gotVideoFrames.Load() >= 2 && flushCount.Load() >= 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	if playedBytes.Load() != 960 {
		t.Fatalf("expected 960 bytes of streamed 24 kHz PCM audio, got %d", playedBytes.Load())
	}
	if gotReply, _ := latestHUDReply.Load().(string); gotReply != "好的，马上点击并输入。" {
		t.Fatalf("expected live HUD transcript update, got %q", gotReply)
	}
	if gotHeard, _ := heardText.Load().(string); gotHeard != "点击中间并输入你好" {
		t.Fatalf("expected live input transcription update, got %q", gotHeard)
	}
	if gotAudioChunks.Load() < 1 {
		t.Fatalf("expected 20ms 16 kHz PCM audio uplink chunks, got %d", gotAudioChunks.Load())
	}
	if gotVideoFrames.Load() < 2 {
		t.Fatalf("expected initial + delta incremental JPEG screen pushes, got %d", gotVideoFrames.Load())
	}
	if flushCount.Load() < 1 {
		t.Fatalf("expected serverContent.interrupted to flush audio output immediately")
	}

	fResps, _ := tr["functionResponses"].([]any)
	if len(fResps) != 2 {
		t.Fatalf("expected 2 functionResponses, got %+v", tr)
	}
	deskLog := b.desk.take()
	if !strings.Contains(deskLog, "HelloLive") {
		t.Fatalf("expected closed-loop type_text to type 'HelloLive' on host desktop, got log %q", deskLog)
	}
}

func TestOpenAIRealtimeFullDuplexUpsampleFramePruneAndBargeIn(t *testing.T) {
	var gotBetaHdr string
	var gotAuthHdr string
	var got24kAudioBytes atomic.Int32
	var gotImageItems atomic.Int32
	var gotDeletedItems atomic.Int32
	var gotCancel atomic.Int32
	fnOutCh := make(chan string, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBetaHdr = r.Header.Get("OpenAI-Beta")
		gotAuthHdr = r.Header.Get("Authorization")
		ws := upgradeTestWS(t, w, r)
		defer ws.conn.Close()

		// Read session.update
		if _, err := ws.readClientJSON(); err != nil {
			return
		}
		_ = ws.writeJSON(wsOpText, map[string]any{
			"type":    "session.created",
			"session": map[string]any{"id": "sess_oai_1"},
		})

		go func() {
			time.Sleep(60 * time.Millisecond)
			pcm24k := make([]byte, 960)
			_ = ws.writeJSON(wsOpText, map[string]any{
				"type":  "response.audio.delta",
				"delta": base64.StdEncoding.EncodeToString(pcm24k),
			})
			_ = ws.writeJSON(wsOpText, map[string]any{
				"type":  "response.audio_transcript.delta",
				"delta": "正在按下快捷键",
			})
			time.Sleep(25 * time.Millisecond)
			// Simulate user speech barge-in while model is speaking -> must flush & emit response.cancel!
			_ = ws.writeJSON(wsOpText, map[string]any{
				"type": "input_audio_buffer.speech_started",
			})
			// Simulate function call
			_ = ws.writeJSON(wsOpText, map[string]any{
				"type":      "response.function_call_arguments.done",
				"call_id":   "fc_oai_99",
				"name":      "press_keys",
				"arguments": `{"keys":["ctrl","l"]}`,
			})
		}()

		for {
			m, err := ws.readClientJSON()
			if err != nil {
				return
			}
			switch m["type"] {
			case "input_audio_buffer.append":
				if b64, _ := m["audio"].(string); b64 != "" {
					if raw, derr := base64.StdEncoding.DecodeString(b64); derr == nil {
						got24kAudioBytes.Add(int32(len(raw)))
					}
				}
			case "conversation.item.create":
				if item, ok := m["item"].(map[string]any); ok {
					switch item["type"] {
					case "message":
						if content, ok := item["content"].([]any); ok && len(content) > 0 {
							if c0, ok := content[0].(map[string]any); ok && c0["type"] == "input_image" {
								gotImageItems.Add(1)
							}
						}
					case "function_call_output":
						if outStr, _ := item["output"].(string); outStr != "" {
							select {
							case fnOutCh <- outStr:
							default:
							}
						}
					}
				}
			case "conversation.item.delete":
				gotDeletedItems.Add(1)
			case "response.cancel":
				gotCancel.Add(1)
			}
		}
	}))
	defer srv.Close()

	var colorStep atomic.Int32
	b := &box{
		grants:   [3]Grant{Granted, Granted, Granted},
		arranged: []Display{{ID: 1, Name: "Main", Main: true, Rect: Rect{0, 0, 1280, 720}}},
		still: func() ([]byte, time.Time, error) {
			n := colorStep.Add(1)
			return makeSolidTestJPEG(320, 180, color.RGBA{R: uint8((n * 53) % 255), G: uint8((n * 97) % 255), B: 120, A: 255}), time.Now(), nil
		},
	}

	var flushCalls atomic.Int32
	var pending *liveLink
	var eng *Engine
	eng = &Engine{
		Host: b,
		Tell: func(n Note) {
			if n.Note == "offer" && pending != nil {
				body := n.Body
				p := pending
				go func() {
					code, ans := p.BindOffer(body)
					eng.Do(Order{Do: "answer", Status: code, Body: ans})
				}()
			}
		},
		NewLink: func(on LinkEvents) (Link, error) {
			ll, _ := NewLiveLink(LiveLinkOptions{
				BaseURL: srv.URL + "/v1",
				APIKey:  "sk-realtime-test",
				Model:   "gpt-4o-realtime-preview",
				PlayAudio: func(_ []byte, _, _ int) error {
					return nil
				},
				FlushAudio: func() {
					flushCalls.Add(1)
				},
			}, on)
			pending = ll.(*liveLink)
			return ll, nil
		},
	}

	eng.Do(Order{
		Do: "start",
		Config: &Config{
			Model: "gpt-4o-realtime-preview",
			Speed: Fast,
			Voice: true,
		},
	})
	defer eng.Do(Order{Do: "end"})

	select {
	case outStr := <-fnOutCh:
		if !strings.Contains(outStr, `"succeeded"`) {
			t.Fatalf("expected succeeded function_call_output, got %s", outStr)
		}
	case <-time.After(4 * time.Second):
		t.Fatalf("timed out waiting for OpenAI Realtime function_call_output")
	}

	// Push one exact 20ms 16 kHz PCM chunk (640 bytes) -> must upsample 2:3 to 960 bytes @ 24 kHz!
	eng.Sound(make([]byte, 640), time.Now())
	// Force 4 visual pushes to verify 3-frame rolling context pruning (conversation.item.delete)
	for i := 0; i < 4; i++ {
		time.Sleep(35 * time.Millisecond)
		if pending != nil {
			pending.requestImmediateScreenPush()
		}
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got24kAudioBytes.Load() >= 960 && gotDeletedItems.Load() >= 1 && gotCancel.Load() >= 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	if gotBetaHdr != "realtime=v1" || gotAuthHdr != "Bearer sk-realtime-test" {
		t.Fatalf("unexpected OpenAI Realtime headers: beta=%q auth=%q", gotBetaHdr, gotAuthHdr)
	}
	if got24kAudioBytes.Load() != 960 {
		t.Fatalf("expected 640B 16kHz chunk to upsample to exact 960B 24kHz PCM, got %d", got24kAudioBytes.Load())
	}
	if flushCalls.Load() < 1 || gotCancel.Load() < 1 {
		t.Fatalf("expected speech_started barge-in to flush local audio (%d) and send response.cancel (%d)", flushCalls.Load(), gotCancel.Load())
	}
	if gotImageItems.Load() < 4 || gotDeletedItems.Load() < 1 {
		t.Fatalf("expected >=4 pushed frames with rolling conversation.item.delete pruning, got created=%d deleted=%d", gotImageItems.Load(), gotDeletedItems.Load())
	}
}

func TestSplitSpeechClausesAndUpsamplerPrecision(t *testing.T) {
	clauses := splitSpeechClauses("已经为您打开了 v2.5.1 配置页，接下来正在检查麦克风状态。请稍候！")
	if len(clauses) != 3 {
		t.Fatalf("expected 3 pipelined clauses (early first-comma split + sentence split without breaking v2.5.1), got %d: %#v", len(clauses), clauses)
	}

	// Verify 16k -> 24k DC value preservation
	in := make([]byte, 640)
	for i := 0; i < len(in); i += 2 {
		binary.LittleEndian.PutUint16(in[i:i+2], uint16(int16(4200)))
	}
	out := upsample16kTo24kS16LE(in)
	if len(out) != 960 {
		t.Fatalf("expected 960 bytes output for 20ms @ 24kHz, got %d", len(out))
	}
	for i := 0; i < len(out); i += 2 {
		got := int16(binary.LittleEndian.Uint16(out[i : i+2]))
		if got != 4200 {
			t.Fatalf("expected DC sample 4200 at offset %d, got %d", i, got)
		}
	}
}

func TestDirectSpeakAcousticBargeInClearsOnSpeechCallback(t *testing.T) {
	nowDur := time.Duration(0)
	b := &box{grants: [3]Grant{Granted, Granted, Granted}}
	var speakingState atomic.Bool

	eng := &Engine{
		Host: b,
		Tell: func(Note) {},
		up:   func() time.Duration { return nowDur },
		OnSpeech: func(speaking bool, _ string) {
			speakingState.Store(speaking)
		},
	}
	eng.mu.Lock()
	eng.mic = true
	eng.mu.Unlock()

	if err := eng.DirectSpeak("实机联调抢话测试"); err != nil {
		t.Fatalf("DirectSpeak failed: %v", err)
	}
	if !speakingState.Load() || !eng.IsSpeakingAloud() {
		t.Fatalf("expected speakingState=true and IsSpeakingAloud=true right after DirectSpeak")
	}

	// Simulate 600ms of learned playback RMS followed by 280ms of loud near-field human speech barge-in.
	for i := 0; i < 15; i++ {
		nowDur += 40 * time.Millisecond
		eng.Played(0.04)
		eng.Loud(0.008)
	}
	for i := 0; i < 8; i++ {
		nowDur += 40 * time.Millisecond
		eng.Played(0.04)
		eng.Loud(0.28)
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if !speakingState.Load() && !eng.IsSpeakingAloud() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("expected acoustic barge-in stopReading() to clear speakingState (%v) and IsSpeakingAloud (%v)",
		speakingState.Load(), eng.IsSpeakingAloud())
}

// TestSpeakPlusLoudPlusQueuedUtteranceListenStatusNoDeadlock reproduces the exact real-world deadlock
// where active DirectSpeak (hudSpeaking=true) + concurrent Engine.Loud(rms) + queued voiceprint-verified
// utterance + ListenDirectVoice + Status previously caused a single-goroutine self-deadlock / AB-BA inversion
// between Engine.mu and Manager.mu.
func TestSpeakPlusLoudPlusQueuedUtteranceListenStatusNoDeadlock(t *testing.T) {
	mgr := NewManager(t.TempDir(), func() Settings {
		return Settings{
			BaseURL:          "http://127.0.0.1:39991",
			Mode:             "auto",
			Speed:            Fast,
			VoiceLock:        false,
			VoiceThreshold:   0.78,
			SystemAudioGuard: false,
			HUD:              true,
		}
	}, nil)
	defer mgr.Close()

	// Substitute synthetic box Host so no physical audio hardware is blocked during concurrent torture.
	b := &box{grants: [3]Grant{Granted, Granted, Granted}}
	mgr.mu.Lock()
	eng := mgr.ensureEngineLocked()
	eng.Host = b
	mgr.host = b
	mgr.directVoice = true
	mgr.hudVisible = true
	mgr.mu.Unlock()
	eng.mu.Lock()
	eng.mic = true
	eng.syncAtomicsLocked()
	eng.mu.Unlock()

	// Seed 1 voiced utterance (1.3s @ 16 kHz) so queuedUtterances == 1 when speak & listen collide.
	makeVoicedPCM := func() []byte {
		buf := make([]byte, 16000*2)
		for i := 0; i+1 < len(buf); i += 2 {
			v := int16(4800)
			if (i/64)%2 == 1 {
				v = -4800
			}
			binary.LittleEndian.PutUint16(buf[i:i+2], uint16(v))
		}
		// Append 500ms trailing silence so fast VAD commits cleanly.
		return append(buf, make([]byte, 8000*2)...)
	}
	mgr.InjectDirectMicPCM16KForTest(makeVoicedPCM())

	done := make(chan struct{})
	go func() {
		defer close(done)
		var wg sync.WaitGroup

		// 1. Continuous mic Loud + TTS Played stream (simulates 20ms waveIn / waveOut callbacks).
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 160; i++ {
				lvl := 0.02 + float64(i%7)*0.04
				eng.Played(0.06)
				eng.Loud(lvl)
				time.Sleep(time.Millisecond)
			}
		}()

		// 2. Concurrent SpeakDirectVoice + HushDirectVoice + HUD toggles.
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				_ = mgr.SpeakDirectVoice("Skydive 已开启，正在听你说话，请下达指令。")
				_ = mgr.HUDStatus()
				mgr.HandleHUDAction(HUDActionToggleCompact)
				if i%4 == 3 {
					mgr.HushDirectVoice()
				}
				time.Sleep(2 * time.Millisecond)
			}
		}()

		// 3. Concurrent ListenDirectVoice + utterance injection + Status queries.
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				if i%3 == 0 {
					mgr.InjectDirectMicPCM16KForTest(makeVoicedPCM())
				}
				ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
				_, _ = mgr.ListenDirectVoice(ctx, DirectListenOptions{
					Timeout:       15 * time.Millisecond,
					KeepListening: true,
				})
				cancel()
				sctx, scancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
				_ = mgr.Status(sctx)
				scancel()
			}
		}()

		wg.Wait()
	}()

	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("DEADLOCK DETECTED: concurrent SpeakDirectVoice + Engine.Loud + ListenDirectVoice + Status hung > 4s")
	}
}
