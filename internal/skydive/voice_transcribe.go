package skydive

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/x500x/local-mcp-go/internal/skydive/turn"
)

const (
	vadSampleRate      = 16000
	vadPreRollFrames   = 18  // 360ms pre-roll at 20ms/frame
	vadStartFrames     = 5   // 100ms speech onset confirmation
	vadSilenceFrames   = 32  // 640ms trailing silence before utterance commits
	vadMinVoicedFrames = 10  // 200ms minimum voiced energy to ignore clicks/knocks
	vadMaxFrames       = 900 // 18s maximum single utterance segment
)

// utteranceVAD segments a continuous 16 kHz mono s16le PCM stream (20ms frames) into discrete spoken utterances.
type utteranceVAD struct {
	noiseRMS            float64
	preRoll             [][]byte
	active              bool
	onset               int
	silence             int
	voiced              int
	frames              int
	startFrames         int
	minVoicedFrames     int
	customSilenceFrames int
	adaptiveFast        bool
	buf                 bytes.Buffer
}

func newUtteranceVAD() *utteranceVAD {
	return &utteranceVAD{
		noiseRMS:        0.003,
		startFrames:     vadStartFrames,
		minVoicedFrames: vadMinVoicedFrames,
	}
}

// newFastDirectUtteranceVAD returns a low-latency VAD tuned for live MCP Direct Voice commands:
// 80ms speech onset (4 frames), 160ms minimum voiced energy (8 frames), and adaptive 320ms-380ms trailing silence.
func newFastDirectUtteranceVAD() *utteranceVAD {
	return &utteranceVAD{
		noiseRMS:        0.003,
		startFrames:     4,
		minVoicedFrames: 8,
		adaptiveFast:    true,
	}
}

func (v *utteranceVAD) setSilenceMs(ms int) {
	if v == nil {
		return
	}
	if ms <= 0 {
		v.customSilenceFrames = 0
		return
	}
	ms = max(120, min(3000, ms))
	v.customSilenceFrames = max(6, (ms+10)/20)
}

func (v *utteranceVAD) targetSilenceFrames() int {
	if v.customSilenceFrames > 0 {
		return v.customSilenceFrames
	}
	if v.adaptiveFast {
		if v.voiced >= 14 {
			return 16 // 320ms once >=280ms of clear speech is heard
		}
		return 19 // 380ms for very short 1-2 syllable commands
	}
	return vadSilenceFrames
}

func (v *utteranceVAD) startThreshold() float64 {
	return max(0.011, min(v.noiseRMS*2.6, 0.045))
}

func (v *utteranceVAD) keepThreshold() float64 {
	return max(0.008, min(v.noiseRMS*1.8, 0.032))
}

func (v *utteranceVAD) feed(pcm16k []byte, rms float64) (utterance []byte, ready bool) {
	if len(pcm16k) == 0 {
		return nil, false
	}
	if !v.active {
		if rms >= v.startThreshold() {
			v.onset++
			v.preRoll = append(v.preRoll, slices.Clone(pcm16k))
			if len(v.preRoll) > vadPreRollFrames {
				v.preRoll = v.preRoll[len(v.preRoll)-vadPreRollFrames:]
			}
			startNeed := v.startFrames
			if startNeed <= 0 {
				startNeed = vadStartFrames
			}
			if v.onset >= startNeed {
				v.active = true
				v.silence = 0
				v.voiced = v.onset
				v.frames = len(v.preRoll)
				v.buf.Reset()
				for _, f := range v.preRoll {
					_, _ = v.buf.Write(f)
				}
				v.preRoll = nil
				v.onset = 0
			}
		} else {
			v.onset = 0
			// Adapt ambient noise floor slowly during quiet frames.
			v.noiseRMS = max(0.001, min(0.015, v.noiseRMS*0.97+rms*0.03))
			v.preRoll = append(v.preRoll, slices.Clone(pcm16k))
			if len(v.preRoll) > vadPreRollFrames {
				v.preRoll = v.preRoll[len(v.preRoll)-vadPreRollFrames:]
			}
		}
		return nil, false
	}

	_, _ = v.buf.Write(pcm16k)
	v.frames++
	if rms >= v.keepThreshold() {
		v.voiced++
		v.silence = 0
	} else {
		v.silence++
	}

	if v.silence >= v.targetSilenceFrames() || v.frames >= vadMaxFrames {
		return v.commit()
	}
	return nil, false
}

func (v *utteranceVAD) flush() ([]byte, bool) {
	if !v.active {
		return nil, false
	}
	return v.commit()
}

func (v *utteranceVAD) commit() ([]byte, bool) {
	voiced := v.voiced
	out := bytes.Clone(v.buf.Bytes())
	v.buf.Reset()
	v.active = false
	v.onset = 0
	v.silence = 0
	v.voiced = 0
	v.frames = 0
	minVoiced := v.minVoicedFrames
	if minVoiced <= 0 {
		minVoiced = vadMinVoicedFrames
	}
	if voiced < minVoiced || len(out) == 0 {
		return nil, false
	}
	return out, true
}

// voiceTranscriber turns DirectLink's echo-gated 16 kHz PCM stream into spoken Skydive turns.
type voiceTranscriber struct {
	ctx             context.Context
	baseURL         string
	apiKey          string
	account         string
	configuredModel string
	language        string
	client          *http.Client
	pluginGW        PluginGateway
	guard           *AudioGuard
	onPartial       func(text string)
	onTranscribed   func(text string)

	mu            sync.Mutex
	vad           *utteranceVAD
	sherpaStream  *sherpaStreamSession
	resolvedModel string
	modelProbed   bool
	queue         chan []byte
	wg            sync.WaitGroup
}

func newVoiceTranscriber(
	ctx context.Context,
	baseURL, apiKey, account, configuredModel, language string,
	client *http.Client,
	pluginGW PluginGateway,
	guard *AudioGuard,
	onTranscribed func(text string),
) *voiceTranscriber {
	return newVoiceTranscriberWithPartial(ctx, baseURL, apiKey, account, configuredModel, language, client, pluginGW, guard, nil, onTranscribed)
}

func newVoiceTranscriberWithPartial(
	ctx context.Context,
	baseURL, apiKey, account, configuredModel, language string,
	client *http.Client,
	pluginGW PluginGateway,
	guard *AudioGuard,
	onPartial func(text string),
	onTranscribed func(text string),
) *voiceTranscriber {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	vt := &voiceTranscriber{
		ctx:             ctx,
		baseURL:         baseURL,
		apiKey:          apiKey,
		account:         account,
		configuredModel: strings.TrimSpace(configuredModel),
		language:        strings.TrimSpace(language),
		client:          client,
		pluginGW:        pluginGW,
		guard:           guard,
		onPartial:       onPartial,
		onTranscribed:   onTranscribed,
		vad:             newFastDirectUtteranceVAD(),
		queue:           make(chan []byte, 8),
	}
	explicitSherpa := strings.HasPrefix(strings.ToLower(vt.configuredModel), "sherpa-onnx")
	customExternalGateway := strings.TrimSpace(vt.baseURL) != "" &&
		!strings.EqualFold(strings.TrimRight(strings.TrimSpace(vt.baseURL), "/"), strings.TrimRight(DefaultMagpieGateway, "/"))
	if (explicitSherpa || (vt.configuredModel == "" && !customExternalGateway)) && !hasOfflineTranscribeHookForTest() && IsLocalNeuralASRReady() {
		vt.sherpaStream = newSherpaStreamSession(
			func(partial string) {
				if vt.onPartial != nil {
					vt.onPartial(partial)
				}
			},
			func(pcm16k []byte, text, _, _ string, _ float64) {
				if vt.ctx.Err() != nil {
					return
				}
				if vt.guard != nil {
					if allowed, _, _ := vt.guard.VerifyUtterancePCM16K(pcm16k); !allowed {
						return
					}
				}
				clean := cleanTranscribedText(text)
				if clean != "" && vt.onTranscribed != nil {
					vt.onTranscribed(clean)
				}
			},
		)
	}
	vt.wg.Add(1)
	go vt.worker()
	return vt
}

func (vt *voiceTranscriber) PushPCM16K(pcm16k []byte) {
	if vt == nil || len(pcm16k) == 0 {
		return
	}
	rms := pcm16RMS(pcm16k)
	if vt.sherpaStream != nil {
		vt.sherpaStream.PushPCM16K(pcm16k, rms)
		return
	}
	vt.mu.Lock()
	utt, ok := vt.vad.feed(pcm16k, rms)
	vt.mu.Unlock()
	if ok {
		vt.enqueue(utt)
	}
}

func (vt *voiceTranscriber) enqueue(pcm16k []byte) {
	select {
	case vt.queue <- pcm16k:
	default:
		// Drop oldest queued segment if recognizer falls behind.
		select {
		case <-vt.queue:
		default:
		}
		select {
		case vt.queue <- pcm16k:
		default:
		}
	}
}

func (vt *voiceTranscriber) Close() {
	if vt == nil {
		return
	}
	if vt.sherpaStream != nil {
		vt.sherpaStream.Close()
	}
	close(vt.queue)
	vt.wg.Wait()
}

func (vt *voiceTranscriber) worker() {
	defer vt.wg.Done()
	for pcm16k := range vt.queue {
		if vt.ctx.Err() != nil {
			return
		}
		if vt.guard != nil {
			if allowed, _, _ := vt.guard.VerifyUtterancePCM16K(pcm16k); !allowed {
				continue
			}
		}
		wav := encodePCM16WAV(pcm16k, vadSampleRate, 1)
		tctx, cancel := context.WithTimeout(vt.ctx, 20*time.Second)
		text, err := vt.transcribeWAV(tctx, wav)
		cancel()
		if err != nil {
			continue
		}
		text = cleanTranscribedText(text)
		if text == "" {
			continue
		}
		if vt.onTranscribed != nil {
			vt.onTranscribed(text)
		}
	}
}

func cleanTranscribedText(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	hasWord := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			hasWord = true
			break
		}
	}
	if !hasWord {
		return ""
	}
	return s
}

func (vt *voiceTranscriber) resolveTranscriptionModel(ctx context.Context) string {
	if vt.configuredModel != "" {
		return vt.configuredModel
	}
	vt.mu.Lock()
	if vt.modelProbed {
		m := vt.resolvedModel
		vt.mu.Unlock()
		return m
	}
	vt.mu.Unlock()

	v1 := normalizeV1BaseURL(cmp.Or(strings.TrimSpace(vt.baseURL), DefaultMagpieGateway))
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	discovered := ""
	if req, err := http.NewRequestWithContext(pctx, http.MethodGet, v1+"/models?kind=transcription", nil); err == nil {
		key := strings.TrimSpace(vt.apiKey)
		if key == "" && strings.Contains(v1, "127.0.0.1:3425") {
			key = "magpie"
		}
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		if resp, err := vt.client.Do(req); err == nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				var parsed struct {
					Data []struct {
						ID   string `json:"id"`
						Kind string `json:"kind"`
					} `json:"data"`
				}
				if json.Unmarshal(body, &parsed) == nil {
					for _, item := range parsed.Data {
						id := strings.TrimSpace(item.ID)
						if id == "" {
							continue
						}
						if item.Kind == "transcription" || strings.Contains(strings.ToLower(id), "transcri") || strings.Contains(strings.ToLower(id), "whisper") || strings.Contains(strings.ToLower(id), "asr") {
							discovered = id
							break
						}
					}
				}
			}
		}
	}
	if discovered == "" {
		discovered = "whisper-1"
	}

	vt.mu.Lock()
	vt.resolvedModel = discovered
	vt.modelProbed = true
	vt.mu.Unlock()
	return discovered
}

func (vt *voiceTranscriber) transcribePluginModelName() string {
	if vt == nil || vt.pluginGW == nil {
		return ""
	}
	if vt.configuredModel != "" && vt.pluginGW.ServesModel(vt.configuredModel) {
		return vt.configuredModel
	}
	if vt.configuredModel == "" {
		return vt.pluginGW.Summary().DefaultASRModel
	}
	return ""
}

func (vt *voiceTranscriber) transcribeWAV(ctx context.Context, wav []byte) (string, error) {
	explicitSherpa := strings.HasPrefix(strings.ToLower(vt.configuredModel), "sherpa-onnx")
	customExternalGateway := strings.TrimSpace(vt.baseURL) != "" &&
		!strings.EqualFold(strings.TrimRight(strings.TrimSpace(vt.baseURL), "/"), strings.TrimRight(DefaultMagpieGateway, "/"))
	if (explicitSherpa || (vt.configuredModel == "" && !customExternalGateway)) && !hasOfflineTranscribeHookForTest() && IsLocalNeuralASRReady() {
		if localText, lerr := localOfflineTranscribeWAV(ctx, wav, vt.language); lerr == nil && strings.TrimSpace(localText) != "" {
			return localText, nil
		}
	}
	if plugModel := vt.transcribePluginModelName(); plugModel != "" {
		if text, perr := vt.pluginGW.AudioTranscriptions(ctx, plugModel, vt.language, vt.account, wav); perr == nil && strings.TrimSpace(text) != "" {
			return text, nil
		}
	}
	text, err := vt.transcribeViaGateway(ctx, wav)
	if err == nil && strings.TrimSpace(text) != "" {
		return text, nil
	}
	// Fallback to local OS offline speech recognition (e.g. Windows System.Speech.Recognition).
	if localText, lerr := localOfflineTranscribeWAV(ctx, wav, vt.language); lerr == nil && strings.TrimSpace(localText) != "" {
		return localText, nil
	}
	if err != nil {
		return "", err
	}
	return "", errors.New("empty transcription")
}

func (vt *voiceTranscriber) transcribeViaGateway(ctx context.Context, wav []byte) (string, error) {
	v1 := normalizeV1BaseURL(cmp.Or(strings.TrimSpace(vt.baseURL), DefaultMagpieGateway))
	model := vt.resolveTranscriptionModel(ctx)

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", "speech.wav")
	if err != nil {
		return "", err
	}
	if _, err := fw.Write(wav); err != nil {
		return "", err
	}
	_ = mw.WriteField("model", model)
	if lang := strings.TrimSpace(vt.language); lang != "" {
		// OpenAI /v1/audio/transcriptions accepts ISO-639-1 two-letter language code (e.g. "zh", "en").
		short := strings.SplitN(lang, "-", 2)[0]
		if len(short) == 2 {
			_ = mw.WriteField("language", strings.ToLower(short))
		}
	}
	if err := mw.Close(); err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, v1+"/audio/transcriptions", &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	key := strings.TrimSpace(vt.apiKey)
	if key == "" && strings.Contains(v1, "127.0.0.1:3425") {
		key = "magpie"
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if acc := strings.TrimSpace(vt.account); acc != "" {
		req.Header.Set("X-Magpie-Account", acc)
	}

	resp, err := vt.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d from /audio/transcriptions: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var parsed struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return strings.TrimSpace(string(raw)), nil
	}
	return strings.TrimSpace(parsed.Text), nil
}

// buildHeardEventJSON formats an input.audio.transcribed event for Engine.message().
func buildHeardEventJSON(text string) []byte {
	b, _ := json.Marshal(map[string]any{
		"type": turn.HeardEvent,
		"text": text,
	})
	return b
}

// buildSpokenAppendJSON formats an input.text.append event marked with source="spoken" for driver.Driver.Hear().
func buildSpokenAppendJSON(text string) []byte {
	b, _ := json.Marshal(map[string]any{
		"type":   "input.text.append",
		"text":   text,
		"source": turn.Spoken,
	})
	return b
}
