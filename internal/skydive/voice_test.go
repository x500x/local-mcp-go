package skydive

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func makeSinePCM16LE(sampleRate int, durationMs int, freqHz float64, amp float64) []byte {
	samples := (sampleRate * durationMs) / 1000
	out := make([]byte, samples*2)
	for i := 0; i < samples; i++ {
		v := amp * math.Sin(2*math.Pi*freqHz*float64(i)/float64(sampleRate))
		s := int16(math.Round(v * 32767))
		binary.LittleEndian.PutUint16(out[i*2:i*2+2], uint16(s))
	}
	return out
}

func buildOggPage(serial uint32, pageSeq uint32, headerType byte, packets ...[]byte) []byte {
	var segs []byte
	var body bytes.Buffer
	for _, pkt := range packets {
		rem := len(pkt)
		for rem >= 255 {
			segs = append(segs, 255)
			rem -= 255
		}
		segs = append(segs, byte(rem))
		body.Write(pkt)
	}
	var out bytes.Buffer
	out.WriteString("OggS")
	out.WriteByte(0) // version
	out.WriteByte(headerType)
	var gran [8]byte
	out.Write(gran[:])
	_ = binary.Write(&out, binary.LittleEndian, serial)
	_ = binary.Write(&out, binary.LittleEndian, pageSeq)
	_ = binary.Write(&out, binary.LittleEndian, uint32(0)) // CRC ignored by packet reader
	out.WriteByte(byte(len(segs)))
	out.Write(segs)
	out.Write(body.Bytes())
	return out.Bytes()
}

func TestVoiceAudioHelpersAndOggDemux(t *testing.T) {
	pcm48k := makeSinePCM16LE(48000, 20, 440, 0.5)
	if len(pcm48k) != 960*2 {
		t.Fatalf("expected 1920 bytes for 20ms @ 48kHz, got %d", len(pcm48k))
	}
	rms := pcm16RMS(pcm48k)
	// Sine wave of amplitude 0.5 has RMS ~ 0.5 / sqrt(2) = 0.3535
	if rms < 0.33 || rms > 0.38 {
		t.Fatalf("unexpected sine RMS: %.4f", rms)
	}

	pcm16k := downsample48kTo16kS16LE(pcm48k)
	if len(pcm16k) != 320*2 {
		t.Fatalf("expected 640 bytes for 20ms @ 16kHz, got %d", len(pcm16k))
	}
	if rms16 := pcm16RMS(pcm16k); rms16 < 0.32 || rms16 > 0.38 {
		t.Fatalf("unexpected downsampled RMS: %.4f", rms16)
	}

	wav := encodePCM16WAV(pcm16k, 16000, 1)
	parsedPCM, sr, ch, bits, err := parseWAVPCM16(wav)
	if err != nil {
		t.Fatalf("parseWAVPCM16 failed: %v", err)
	}
	if sr != 16000 || ch != 1 || bits != 16 || !bytes.Equal(parsedPCM, pcm16k) {
		t.Fatalf("WAV roundtrip mismatch: sr=%d ch=%d bits=%d len=%d", sr, ch, bits, len(parsedPCM))
	}

	// Verify Ogg Opus packet demux skips OpusHead/OpusTags and reassembles >255 byte packets
	bigOpus := bytes.Repeat([]byte{0x78, 0x3a}, 160) // 320 bytes (>255 lacing continuation)
	smallOpus := []byte{0xf8, 0xff, 0xfe}
	var stream bytes.Buffer
	stream.Write(buildOggPage(1, 0, 0x02, []byte("OpusHead\x01\x01\x38\x01\x80\xbb\x00\x00\x00\x00\x00")))
	stream.Write(buildOggPage(1, 1, 0x00, []byte("OpusTags\x00\x00\x00\x00\x00\x00\x00\x00")))
	stream.Write(buildOggPage(1, 2, 0x00, bigOpus, smallOpus))

	var got [][]byte
	if err := readOggOpusPackets(&stream, func(pkt []byte) {
		got = append(got, pkt)
	}); err != nil {
		t.Fatalf("readOggOpusPackets failed: %v", err)
	}
	if len(got) != 2 || !bytes.Equal(got[0], bigOpus) || !bytes.Equal(got[1], smallOpus) {
		t.Fatalf("unexpected Ogg Opus packets: count=%d", len(got))
	}
}

func TestDirectLinkVoiceVADAndGatewayTranscription(t *testing.T) {
	var (
		mu             sync.Mutex
		probedKind     bool
		transcribeReqs int
		transcribeMod  string
		chatPrompts    []string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/models" && r.URL.Query().Get("kind") == "transcription":
			mu.Lock()
			probedKind = true
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"workbuddy/workbuddy-transcribe","kind":"transcription"}]}`))

		case r.Method == http.MethodPost && r.URL.Path == "/v1/audio/transcriptions":
			if err := r.ParseMultipartForm(4 << 20); err != nil {
				t.Errorf("ParseMultipartForm: %v", err)
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			f, _, err := r.FormFile("file")
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			wavBytes, _ := io.ReadAll(f)
			_ = f.Close()
			if _, sr, _, _, perr := parseWAVPCM16(wavBytes); perr != nil || sr != 16000 {
				http.Error(w, "invalid 16kHz WAV", http.StatusBadRequest)
				return
			}
			mu.Lock()
			transcribeReqs++
			transcribeMod = r.FormValue("model")
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"text":"帮我打开记事本"}`))

		case r.Method == http.MethodPost && r.URL.Path == "/v1/chat/completions":
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			chatPrompts = append(chatPrompts, string(raw))
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"好的，已经看到桌面。"}}]}`))

		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	heardCh := make(chan string, 2)
	eventCh := make(chan string, 16)

	var dl Link
	dl, _ = NewDirectLink(DirectLinkOptions{
		BaseURL:  srv.URL,
		Model:    "auto/qwen4-vl-test",
		Platform: "Windows",
		OnHeard: func(text string) {
			select {
			case heardCh <- text:
			default:
			}
		},
	}, LinkEvents{
		Message: func(b []byte) {
			s := string(b)
			select {
			case eventCh <- s:
			default:
			}
			// Reply to computer.still.request with a tiny synthetic JPEG so driver completes the spoken turn.
			if strings.Contains(s, `"computer.still.request"`) {
				req, err := parseTestStillID(b)
				if err == nil && req != "" {
					_ = dl.Send([]byte(`{"type":"computer.still","event_id":"ev1","still_id":"` + req + `","seq":0,"parts":1,"width":64,"height":64,"media_type":"image/jpeg","data":"` + "/9j/4AAQSkZJRgABAQEASABIAAD/2wBDAP//////////////////////////////////////////////////////////////////////////////////////wgALCAABAAEBAREA/8QAFBABAAAAAAAAAAAAAAAAAAAAAP/aAAgBAQABPxA=" + `"}`))
				}
			}
		},
	})
	defer dl.Close()

	code, ans := dl.(*directLink).BindOffer(`{"session":{"model":"auto/qwen4-vl-test","context":"Test","speech":{"language":"zh-CN"}}}`)
	if code != http.StatusCreated {
		t.Fatalf("BindOffer failed: %d %s", code, ans)
	}
	_ = dl.Answer("")

	// Feed 100ms quiet -> 360ms speech -> 740ms silence (20ms frames @ 16kHz)
	quietFrame := make([]byte, 320*2)
	speechFrame := makeSinePCM16LE(16000, 20, 320, 0.35)

	for i := 0; i < 5; i++ {
		dl.Audio(quietFrame, time.Now())
	}
	for i := 0; i < 18; i++ {
		dl.Audio(speechFrame, time.Now())
	}
	for i := 0; i < 37; i++ {
		dl.Audio(quietFrame, time.Now())
	}

	select {
	case got := <-heardCh:
		if got != "帮我打开记事本" {
			t.Fatalf("unexpected OnHeard text: %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for DirectLink voice VAD + gateway transcription")
	}

	// Wait for driver to receive spoken prompt and finish turn
	deadline := time.Now().Add(5 * time.Second)
	sawHeardEvent := false
	sawFinished := false
	for time.Now().Before(deadline) && (!sawHeardEvent || !sawFinished) {
		select {
		case ev := <-eventCh:
			if strings.Contains(ev, `"input.audio.transcribed"`) && strings.Contains(ev, "帮我打开记事本") {
				sawHeardEvent = true
			}
			if strings.Contains(ev, `"computer.turn.finished"`) {
				sawFinished = true
			}
		case <-time.After(50 * time.Millisecond):
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if !probedKind || transcribeReqs != 1 || transcribeMod != "workbuddy/workbuddy-transcribe" {
		t.Fatalf("expected auto-discovered transcription model workbuddy/workbuddy-transcribe, got probed=%v reqs=%d mod=%q", probedKind, transcribeReqs, transcribeMod)
	}
	if !sawHeardEvent || !sawFinished || len(chatPrompts) == 0 {
		t.Fatalf("expected spoken turn to complete end-to-end: heardEv=%v finished=%v chatCalls=%d", sawHeardEvent, sawFinished, len(chatPrompts))
	}
}

func parseTestStillID(b []byte) (string, error) {
	const key = `"still_id":"`
	s := string(b)
	idx := strings.Index(s, key)
	if idx < 0 {
		return "", nil
	}
	rest := s[idx+len(key):]
	end := strings.IndexByte(rest, '"')
	if end < 0 {
		return "", nil
	}
	return rest[:end], nil
}

func TestWindowsTTSWorkerSynthesizesValidWAV(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-only System.Speech WAV synthesis test")
	}
	// Quick check via NewHost + sharedWinTTS on Windows
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	wav, err := sharedWinTTS.synthesize(ctx, "你好，语音已就绪")
	if err != nil {
		t.Skipf("System.Speech synthesis unavailable in current environment: %v", err)
	}
	pcm, sr, ch, bits, perr := parseWAVPCM16(wav)
	if perr != nil || len(pcm) == 0 || sr <= 0 || ch <= 0 || bits != 16 {
		t.Fatalf("invalid synthesized WAV: err=%v pcmLen=%d sr=%d ch=%d bits=%d", perr, len(pcm), sr, ch, bits)
	}
}
