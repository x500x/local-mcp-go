package skydive

import (
	"context"
	"encoding/binary"
	"math"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

// synthFormantSpeechPCM16 generates a synthetic human-like voiced speech waveform by passing a
// band-limited glottal harmonic pulse train (fundamental f0Hz with slight vibrato) through three
// resonant 2nd-order formant filters (F1, F2, F3) with time-varying vowel movement and syllable pauses.
func synthFormantSpeechPCM16(sr int, durationSec float64, f0Hz float64, f1a, f1b, f2a, f2b, f3Hz, gain float64, syllableRate float64) []byte {
	n := int(float64(sr) * durationSec)
	samples := make([]float64, n)

	// Resonator states for 3 cascaded/parallel vocal-tract formants
	var y1_1, y1_2, y2_1, y2_2, y3_1, y3_2 float64
	phase := 0.0

	for i := 0; i < n; i++ {
		t := float64(i) / float64(sr)
		prog := float64(i) / float64(max(1, n-1))

		// Syllable envelope with brief natural inter-word dips
		env := 0.65 + 0.35*math.Sin(2*math.Pi*syllableRate*t)
		if math.Sin(2*math.Pi*(syllableRate*0.5)*t) < -0.78 {
			env = 0.04 // brief consonant/pause gap
		}

		instF0 := f0Hz * (1.0 + 0.025*math.Sin(2*math.Pi*4.3*t))
		phase += instF0 / float64(sr)
		if phase >= 1.0 {
			phase -= 1.0
		}

		// Glottal excitation with -12 dB/oct natural spectral tilt across harmonics
		var exc float64
		maxH := min(28, int(float64(sr)*0.46/instF0))
		for h := 1; h <= maxH; h++ {
			hf := float64(h)
			exc += math.Sin(2*math.Pi*hf*phase) / (hf * MathPow12(hf))
		}

		// Time-varying vowel trajectory
		vowel := 0.5 + 0.5*math.Sin(2*math.Pi*(1.1+0.4*prog)*t+prog*2.1)
		f1 := f1a + (f1b-f1a)*vowel
		f2 := f2a + (f2b-f2a)*vowel
		f3 := f3Hz * (0.97 + 0.06*vowel)

		stepResonator := func(x, freq, bw float64, s1, s2 *float64) float64 {
			r := math.Exp(-math.Pi * bw / float64(sr))
			c1 := 2.0 * r * math.Cos(2*math.Pi*freq/float64(sr))
			c2 := -r * r
			y := (1.0-r)*x + c1*(*s1) + c2*(*s2)
			*s2 = *s1
			*s1 = y
			return y
		}

		// Parallel-plus-cascade vocal tract sum
		o1 := stepResonator(exc, f1, 75, &y1_1, &y1_2)
		o2 := stepResonator(exc, f2, 110, &y2_1, &y2_2)
		o3 := stepResonator(exc, f3, 150, &y3_1, &y3_2)
		samples[i] = env * (1.0*o1 + 0.72*o2 + 0.45*o3)
	}

	// Normalize peak before applying requested gain
	var peak float64
	for _, v := range samples {
		if a := math.Abs(v); a > peak {
			peak = a
		}
	}
	if peak < 1e-9 {
		peak = 1
	}

	out := make([]byte, n*2)
	for i, v := range samples {
		norm := (v / peak) * gain
		s := clampInt16(norm * 32767.0)
		binary.LittleEndian.PutUint16(out[i*2:i*2+2], uint16(s))
	}
	return out
}

func MathPow12(x float64) float64 {
	return math.Pow(x, 0.25)
}

func TestVoiceprintGainInvarianceAndSpeakerSeparation(t *testing.T) {
	// Owner (Speaker A): baritone male F0=120 Hz, warm mid formants
	ownerEnroll := synthFormantSpeechPCM16(16000, 2.2, 120, 480, 680, 1320, 1580, 2480, 0.65, 2.8)
	// Same Owner speaking a different utterance (different vowel trajectory & cadence) at much quieter gain (0.18)
	ownerQuiet := synthFormantSpeechPCM16(16000, 1.5, 123, 510, 650, 1360, 1520, 2510, 0.18, 3.7)
	// Exact same utterance at 4x louder amplitude to prove mathematical gain invariance
	ownerLoud := synthFormantSpeechPCM16(16000, 1.5, 123, 510, 650, 1360, 1520, 2510, 0.82, 3.7)

	// Impostor B: female voice F0=218 Hz, higher vocal-tract formants
	impostorFemale := synthFormantSpeechPCM16(16000, 1.6, 218, 660, 860, 1950, 2380, 3050, 0.60, 3.1)
	// Impostor C: another male speaker with brighter/nasal tenor vocal tract (F0=158 Hz, high F2/F3)
	impostorTenor := synthFormantSpeechPCM16(16000, 1.6, 158, 340, 410, 2050, 2320, 3320, 0.60, 3.0)

	dir := t.TempDir()
	store := NewVoiceprintStore(dir)
	st, err := store.EnrollPCM16K(ownerEnroll, false)
	if err != nil {
		t.Fatalf("EnrollPCM16K failed: %v", err)
	}
	if !st.Enrolled || st.SampleCount != 1 {
		t.Fatalf("unexpected voiceprint status: %+v", st)
	}

	simQuiet, ok1 := store.MatchPCM16K(ownerQuiet)
	simLoud, ok2 := store.MatchPCM16K(ownerLoud)
	if !ok1 || !ok2 {
		t.Fatalf("expected owner clips to evaluate cleanly")
	}
	if math.Abs(simQuiet-simLoud) > 0.02 {
		t.Fatalf("expected gain invariance between quiet (%.4f) and loud (%.4f) clips", simQuiet, simLoud)
	}
	if simQuiet < DefaultVoiceThreshold {
		t.Fatalf("expected same-speaker utterance similarity >= %.2f, got %.4f", DefaultVoiceThreshold, simQuiet)
	}

	simFemale, okF := store.MatchPCM16K(impostorFemale)
	simTenor, okT := store.MatchPCM16K(impostorTenor)
	if !okF || !okT {
		t.Fatalf("expected impostor clips to evaluate cleanly")
	}
	if simFemale >= DefaultVoiceThreshold {
		t.Fatalf("expected female impostor to score below %.2f, got %.4f", DefaultVoiceThreshold, simFemale)
	}
	if simTenor >= DefaultVoiceThreshold {
		t.Fatalf("expected tenor impostor to score below %.2f, got %.4f", DefaultVoiceThreshold, simTenor)
	}
	t.Logf("Speaker similarities => ownerQuiet=%.3f ownerLoud=%.3f impostorFemale=%.3f impostorTenor=%.3f",
		simQuiet, simLoud, simFemale, simTenor)

	// Verify 48kHz stereo WAV enrollment & disk reload persistence
	pcm48kMono := synthFormantSpeechPCM16(48000, 1.8, 121, 490, 670, 1340, 1560, 2490, 0.55, 3.2)
	pcm48kStereo := make([]byte, len(pcm48kMono)*2)
	for i := 0; i+1 < len(pcm48kMono); i += 2 {
		pcm48kStereo[i*2] = pcm48kMono[i]
		pcm48kStereo[i*2+1] = pcm48kMono[i+1]
		pcm48kStereo[i*2+2] = pcm48kMono[i]
		pcm48kStereo[i*2+3] = pcm48kMono[i+1]
	}
	wav48k := encodePCM16WAV(pcm48kStereo, 48000, 2)
	st2, err := store.EnrollWAV(wav48k, true)
	if err != nil {
		t.Fatalf("EnrollWAV (48kHz stereo append) failed: %v", err)
	}
	if st2.SampleCount != 2 {
		t.Fatalf("expected SampleCount=2 after append, got %d", st2.SampleCount)
	}

	reloaded := NewVoiceprintStore(dir)
	if !reloaded.Status().Enrolled || reloaded.Status().SampleCount != 2 {
		t.Fatalf("reloaded store status mismatch: %+v", reloaded.Status())
	}
	if err := reloaded.Clear(); err != nil {
		t.Fatalf("Clear failed: %v", err)
	}
	if reloaded.Status().Enrolled {
		t.Fatalf("expected cleared voiceprint store to be unenrolled")
	}
}

func TestAudioGuardSystemAudioBleedAndDirectLinkRejection(t *testing.T) {
	dir := t.TempDir()
	store := NewVoiceprintStore(dir)
	ownerEnroll := synthFormantSpeechPCM16(16000, 2.2, 118, 470, 660, 1310, 1550, 2460, 0.65, 2.9)
	if _, err := store.EnrollPCM16K(ownerEnroll, false); err != nil {
		t.Fatalf("enroll owner: %v", err)
	}

	var fakeRenderPeak atomic.Uint64
	fakeRenderPeak.Store(math.Float64bits(0.45)) // Simulate third-party video playing at 45% peak

	guard := NewAudioGuard(store, func() AudioGuardConfig {
		return AudioGuardConfig{
			VoiceLock:        true,
			VoiceThreshold:   DefaultVoiceThreshold,
			SystemAudioGuard: true,
		}
	}, nil)
	guard.renderPeak = func() (float64, bool) {
		return math.Float64frombits(fakeRenderPeak.Load()), true
	}

	// 1) Open-speaker video bleed: steady speaker bleed into mic (RMS ~0.025 while renderPeak=0.45) should be suppressed
	bleed48k := makeSinePCM16LE(48000, 20, 320, 0.035) // RMS ~ 0.0247
	bleed16k := downsample48kTo16kS16LE(bleed48k)
	var suppressed int
	for i := 0; i < 15; i++ {
		effRMS, _, _ := guard.ObserveMicFrame(bleed48k, bleed16k, false, true)
		if effRMS == 0 {
			suppressed++
		}
	}
	if suppressed == 0 {
		t.Fatalf("expected open-speaker external playback bleed to be suppressed")
	}

	// 2) Direct-mode voiceTranscriber blocks impostor BEFORE calling /v1/audio/transcriptions, and allows enrolled owner
	var asrCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"test-asr","kind":"transcription"}]}`))
			return
		}
		if r.URL.Path == "/v1/audio/transcriptions" {
			asrCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"text":"打开记事本"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	fakeRenderPeak.Store(math.Float64bits(0)) // Turn off fake system video
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	heardCh := make(chan string, 4)
	vt := newVoiceTranscriber(ctx, srv.URL+"/v1", "test", "", "test-asr", "zh", srv.Client(), nil, guard, func(txt string) {
		heardCh <- txt
	})
	defer vt.Close()

	feedClip := func(pcm16k []byte) {
		const frameBytes = 320 * 2 // 20ms @ 16kHz
		for off := 0; off+frameBytes <= len(pcm16k); off += frameBytes {
			vt.PushPCM16K(pcm16k[off : off+frameBytes])
		}
		silence := make([]byte, frameBytes)
		for i := 0; i < 40; i++ {
			vt.PushPCM16K(silence)
		}
	}

	// Feed female impostor clip -> must be blocked locally with 0 ASR HTTP requests!
	impostorClip := synthFormantSpeechPCM16(16000, 1.4, 225, 680, 880, 2020, 2420, 3100, 0.55, 3.0)
	feedClip(impostorClip)
	time.Sleep(180 * time.Millisecond)
	if got := asrCalls.Load(); got != 0 {
		t.Fatalf("expected 0 ASR calls for rejected impostor voice, got %d", got)
	}
	tele := guard.Telemetry()
	if tele.RejectedUtterances != 1 {
		t.Fatalf("expected RejectedUtterances=1, got %+v", tele)
	}

	// Feed enrolled owner clip -> must pass voiceprint lock and reach ASR!
	ownerClip := synthFormantSpeechPCM16(16000, 1.4, 119, 475, 655, 1320, 1545, 2470, 0.55, 3.3)
	feedClip(ownerClip)
	select {
	case txt := <-heardCh:
		if txt != "打开记事本" {
			t.Fatalf("unexpected transcript: %q", txt)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for accepted owner transcript (asrCalls=%d, tele=%+v)", asrCalls.Load(), guard.Telemetry())
	}
}

func TestWindowsSystemRenderPeakCOM(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-only Core Audio COM test")
	}
	pk, supported := systemRenderPeak()
	t.Logf("Windows Core Audio IAudioMeterInformation => supported=%v peak=%.4f", supported, pk)
	if pk < 0 || pk > 1 {
		t.Fatalf("peak out of [0,1] bounds: %v", pk)
	}
}
