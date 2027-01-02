package skydive

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/cmplx"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// DefaultVoiceThreshold is the default calibrated similarity threshold for Speaker Lock.
	DefaultVoiceThreshold = 0.78
	MinVoiceThreshold     = 0.50
	MaxVoiceThreshold     = 0.95

	SpeakerEngineCAMPlusPlus = "sherpa-onnx:3dspeaker-campplus-zh-16k"
	SpeakerEngineDSPMFCC68   = "dsp-mfcc-68"

	voiceprintVersionV1      = 1
	voiceprintVersion        = 2
	voiceprintSampleRate     = 16000
	voiceprintFrameSamples   = 400 // 25ms @ 16 kHz
	voiceprintHopSamples     = 160 // 10ms @ 16 kHz
	voiceprintFFTSize        = 512
	voiceprintMelBands       = 24
	voiceprintMFCCCount      = 20 // C1..C20 (C0 excluded for exact scalar gain invariance)
	voiceprintDeltaCount     = 12
	voiceprintSubbandCount   = 8
	voiceprintEmbeddingDim   = voiceprintMFCCCount*2 + voiceprintDeltaCount + 8 + voiceprintSubbandCount // 68 dims
	maxVoiceprintPrototypes  = 14
	minEnrollVoicedFrames    = 40 // ~400ms of clear voiced speech required per enrollment step
	minVerifyVoicedFrames    = 18 // ~180ms of voiced speech required for verification
	defaultEnrollDurationSec = 4.5
)

func speakerEngineDisplayLabel(engine string, dim int, neuralReady bool) string {
	switch engine {
	case SpeakerEngineCAMPlusPlus:
		if dim > 0 {
			return fmt.Sprintf("3D-Speaker CAM++ 深度声纹 (%d维 · 文本无关)", dim)
		}
		return "3D-Speaker CAM++ 深度声纹 (192维 · 文本无关)"
	case SpeakerEngineDSPMFCC68:
		return "传统 MFCC 频谱包络 (68维 · 建议重录升级 CAM++)"
	default:
		if neuralReady {
			return "3D-Speaker CAM++ 深度声纹引擎已就绪 (待录入)"
		}
		return "本地声纹引擎"
	}
}

// NormalizeVoiceThreshold clamps a configured voiceprint similarity threshold into [0.50, 0.95],
// returning DefaultVoiceThreshold (0.78) when raw <= 0 or NaN.
func NormalizeVoiceThreshold(raw float64) float64 {
	if math.IsNaN(raw) || math.IsInf(raw, 0) || raw <= 0 {
		return DefaultVoiceThreshold
	}
	if raw < MinVoiceThreshold {
		return MinVoiceThreshold
	}
	if raw > MaxVoiceThreshold {
		return MaxVoiceThreshold
	}
	return math.Round(raw*100) / 100
}

// VoiceprintStatus summarizes the persistent local speaker profile for UI, CLI, and MCP status responses.
type VoiceprintStatus struct {
	Enrolled       bool    `json:"enrolled"`
	Engine         string  `json:"engine,omitempty"`
	EngineLabel    string  `json:"engineLabel,omitempty"`
	EmbeddingDim   int     `json:"embeddingDim,omitempty"`
	PrototypeCount int     `json:"prototypeCount,omitempty"`
	LegacyProfile  bool    `json:"legacyProfile,omitempty"`
	NeuralReady    bool    `json:"neuralReady"`
	SampleCount    int     `json:"sampleCount"`
	TotalVoicedSec float64 `json:"totalVoicedSec,omitempty"`
	MeanPitchHz    float64 `json:"meanPitchHz,omitempty"`
	UpdatedAt      string  `json:"updatedAt,omitempty"`
}

// VoiceprintVerifyResult reports live one-shot speaker verification self-test metrics in /admin.
type VoiceprintVerifyResult struct {
	OK           bool    `json:"ok"`
	Enrolled     bool    `json:"enrolled"`
	Engine       string  `json:"engine"`
	EngineLabel  string  `json:"engineLabel"`
	EmbeddingDim int     `json:"embeddingDim"`
	Similarity   float64 `json:"similarity"`
	RawCosine    float64 `json:"rawCosine"`
	Threshold    float64 `json:"threshold"`
	Passed       bool    `json:"passed"`
	VoicedSec    float64 `json:"voicedSec"`
	InferMs      float64 `json:"inferMs"`
	Transcript   string  `json:"transcript,omitempty"`
	Message      string  `json:"message"`
}

// AudioGuardTelemetry exposes live Speaker Lock and System Audio Guard runtime metrics.
type AudioGuardTelemetry struct {
	VoiceLockEnabled      bool    `json:"voiceLockEnabled"`
	VoiceLockActive       bool    `json:"voiceLockActive"` // true when enabled AND enrolled
	VoiceThreshold        float64 `json:"voiceThreshold"`
	SystemAudioGuard      bool    `json:"systemAudioGuard"`
	SystemAudioSupported  bool    `json:"systemAudioSupported"`
	SystemAudioLevel      float64 `json:"systemAudioLevel"`
	SystemAudioSuppressed int64   `json:"systemAudioSuppressed"`
	LastSimilarity        float64 `json:"lastSimilarity,omitempty"`
	LastVerifiedPassed    *bool   `json:"lastVerifiedPassed,omitempty"`
	LastVerifyReason      string  `json:"lastVerifyReason,omitempty"`
	AcceptedUtterances    int64   `json:"acceptedUtterances"`
	RejectedUtterances    int64   `json:"rejectedUtterances"`
	FilteredAmbientCount  int64   `json:"filteredAmbientCount,omitempty"`
	LastFilteredReason    string  `json:"lastFilteredReason,omitempty"`
	LearnedSpeakerBleed   float64 `json:"learnedSpeakerBleed,omitempty"`
}

type persistedVoiceprint struct {
	Version        int         `json:"version"`
	Engine         string      `json:"engine,omitempty"`
	EmbeddingDim   int         `json:"embeddingDim,omitempty"`
	SampleCount    int         `json:"sampleCount"`
	TotalVoicedSec float64     `json:"totalVoicedSec"`
	MeanPitchHz    float64     `json:"meanPitchHz"`
	Centroid       []float64   `json:"centroid"`
	Prototypes     [][]float64 `json:"prototypes"`
	DSPCentroid    []float64   `json:"dspCentroid,omitempty"`
	DSPPrototypes  [][]float64 `json:"dspPrototypes,omitempty"`
	UpdatedAt      string      `json:"updatedAt"`
}

// VoiceprintStore manages the local speaker timbre profile on disk (<artifactDir>/skydive-voiceprint.json).
type VoiceprintStore struct {
	mu       sync.RWMutex
	path     string
	data     persistedVoiceprint
	enrolled atomic.Bool
}

// NewVoiceprintStore loads or initializes a VoiceprintStore under artifactDir.
func NewVoiceprintStore(artifactDir string) *VoiceprintStore {
	p := ""
	if artifactDir != "" {
		p = filepath.Join(artifactDir, "skydive-voiceprint.json")
	}
	s := &VoiceprintStore{path: p}
	s.load()
	return s
}

func (s *VoiceprintStore) load() {
	if s.path == "" {
		return
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	var pv persistedVoiceprint
	if json.Unmarshal(raw, &pv) != nil {
		return
	}
	switch pv.Version {
	case voiceprintVersionV1:
		if len(pv.Centroid) != voiceprintEmbeddingDim {
			return
		}
		pv.Engine = SpeakerEngineDSPMFCC68
		pv.EmbeddingDim = voiceprintEmbeddingDim
	case voiceprintVersion:
		if pv.EmbeddingDim <= 0 {
			pv.EmbeddingDim = len(pv.Centroid)
		}
		if pv.EmbeddingDim < 32 || len(pv.Centroid) != pv.EmbeddingDim {
			return
		}
		if pv.Engine == "" {
			if pv.EmbeddingDim == voiceprintEmbeddingDim {
				pv.Engine = SpeakerEngineDSPMFCC68
			} else {
				pv.Engine = SpeakerEngineCAMPlusPlus
			}
		}
	default:
		return
	}

	validProtos := make([][]float64, 0, len(pv.Prototypes))
	for _, pr := range pv.Prototypes {
		if len(pr) == pv.EmbeddingDim {
			validProtos = append(validProtos, l2Normalize(slices.Clone(pr)))
		}
	}
	pv.Centroid = l2Normalize(pv.Centroid)
	pv.Prototypes = validProtos

	if len(pv.DSPCentroid) == voiceprintEmbeddingDim {
		pv.DSPCentroid = l2Normalize(pv.DSPCentroid)
		validDSP := make([][]float64, 0, len(pv.DSPPrototypes))
		for _, dp := range pv.DSPPrototypes {
			if len(dp) == voiceprintEmbeddingDim {
				validDSP = append(validDSP, l2Normalize(slices.Clone(dp)))
			}
		}
		pv.DSPPrototypes = validDSP
	} else {
		pv.DSPCentroid = nil
		pv.DSPPrototypes = nil
	}

	if pv.SampleCount <= 0 {
		pv.SampleCount = max(1, len(validProtos))
	}
	s.mu.Lock()
	s.data = pv
	s.enrolled.Store(true)
	s.mu.Unlock()
}

func (s *VoiceprintStore) saveLocked() error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func (s *VoiceprintStore) statusLocked() VoiceprintStatus {
	neuralReady := IsLocalNeuralSpeakerReady()
	if len(s.data.Centroid) == 0 || s.data.EmbeddingDim <= 0 || len(s.data.Centroid) != s.data.EmbeddingDim {
		return VoiceprintStatus{
			Enrolled:    false,
			EngineLabel: speakerEngineDisplayLabel("", 0, neuralReady),
			NeuralReady: neuralReady,
		}
	}
	eng := s.data.Engine
	if eng == "" {
		eng = SpeakerEngineDSPMFCC68
	}
	return VoiceprintStatus{
		Enrolled:       true,
		Engine:         eng,
		EngineLabel:    speakerEngineDisplayLabel(eng, s.data.EmbeddingDim, neuralReady),
		EmbeddingDim:   s.data.EmbeddingDim,
		PrototypeCount: max(1, len(s.data.Prototypes)),
		LegacyProfile:  eng == SpeakerEngineDSPMFCC68 && neuralReady,
		NeuralReady:    neuralReady,
		SampleCount:    s.data.SampleCount,
		TotalVoicedSec: math.Round(s.data.TotalVoicedSec*100) / 100,
		MeanPitchHz:    math.Round(s.data.MeanPitchHz*10) / 10,
		UpdatedAt:      s.data.UpdatedAt,
	}
}

// Status returns the current speaker enrollment summary.
func (s *VoiceprintStore) Status() VoiceprintStatus {
	if s == nil {
		return VoiceprintStatus{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.statusLocked()
}

// IsEnrolled reports without acquiring any mutex whether an enrolled speaker voiceprint profile is loaded.
func (s *VoiceprintStore) IsEnrolled() bool {
	return s != nil && s.enrolled.Load()
}

// Clear removes the stored speaker voiceprint from memory and disk.
func (s *VoiceprintStore) Clear() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	s.data = persistedVoiceprint{}
	s.enrolled.Store(false)
	p := s.path
	s.mu.Unlock()
	if p != "" {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// compactActiveSpeechSamples16K removes DC offset, strips dead leading/trailing silence & steady fan noise
// via adaptive energy VAD (preserving +-1 adjacent collar frames around syllables), and normalizes active speech
// to fixed targetRMS=0.08 so neural speaker embeddings are strictly gain-invariant across whisper vs loud mics.
func compactActiveSpeechSamples16K(pcm16k []byte, minActiveMs int) ([]float32, float64, error) {
	nSamples := len(pcm16k) / 2
	const frameLen = 320 // 20ms @ 16 kHz
	if nSamples < frameLen*6 {
		return nil, 0, errors.New("未检测到足够长度的语音片段（请自然连续说话）")
	}
	raw := make([]float64, nSamples)
	var meanDC float64
	for i := 0; i < nSamples; i++ {
		v := float64(int16(binary.LittleEndian.Uint16(pcm16k[i*2:i*2+2]))) / 32768.0
		raw[i] = v
		meanDC += v
	}
	meanDC /= float64(nSamples)
	for i := range raw {
		raw[i] -= meanDC
	}

	nFrames := nSamples / frameLen
	rmsList := make([]float64, nFrames)
	for f := 0; f < nFrames; f++ {
		off := f * frameLen
		var sum float64
		for i := 0; i < frameLen; i++ {
			v := raw[off+i]
			sum += v * v
		}
		rmsList[f] = math.Sqrt(sum / float64(frameLen))
	}
	sorted := slices.Clone(rmsList)
	slices.Sort(sorted)
	p20 := sorted[len(sorted)/5]
	p85 := sorted[len(sorted)*85/100]
	if p85 < 0.005 {
		return nil, 0, errors.New("麦克风音量过低或未检测到有效人声，请靠近麦克风重试")
	}
	// Scale-homogeneous adaptive gate: strips leading/trailing silence & long (>=200ms) fan-noise pauses
	// while preserving natural <200ms intra-word consonant closures intact without splicing clicks.
	gate := max(p85*0.18, min(p20*1.65, p85*0.32))

	keep := make([]bool, nFrames)
	activeFrames := 0
	for f := 0; f < nFrames; f++ {
		if rmsList[f] >= gate {
			activeFrames++
			keep[f] = true
			if f > 0 {
				keep[f-1] = true
			}
			if f+1 < nFrames {
				keep[f+1] = true
			}
		}
	}
	// Bridge short internal consonant/syllable gaps (< 10 frames = 200ms) between active speech islands.
	prevActive := -1
	for f := 0; f < nFrames; f++ {
		if keep[f] {
			if prevActive >= 0 && f-prevActive <= 10 {
				for k := prevActive + 1; k < f; k++ {
					keep[k] = true
				}
			}
			prevActive = f
		}
	}
	voicedSec := float64(activeFrames) * 0.02
	if int(voicedSec*1000) < minActiveMs {
		return nil, voicedSec, fmt.Errorf("检测到的人声时长不足（有效语音 %.2f 秒），请自然连续说话", voicedSec)
	}

	compacted := make([]float64, 0, activeFrames*frameLen)
	var sqSum float64
	inSeg := false
	for f := 0; f < nFrames; f++ {
		if !keep[f] {
			inSeg = false
			continue
		}
		segStart := !inSeg
		segEnd := f+1 >= nFrames || !keep[f+1]
		inSeg = true
		off := f * frameLen
		for i := 0; i < frameLen; i++ {
			v := raw[off+i]
			if segStart && i < 32 {
				v *= float64(i) / 32.0
			}
			if segEnd && i >= frameLen-32 {
				v *= float64(frameLen-1-i) / 32.0
			}
			compacted = append(compacted, v)
			sqSum += v * v
		}
	}
	curRMS := math.Sqrt(sqSum / float64(max(1, len(compacted))))
	scale := 1.0
	if curRMS > 1e-6 {
		scale = 0.08 / curRMS
	}
	out := make([]float32, len(compacted))
	for i, v := range compacted {
		nv := v * scale
		if nv > 0.99 {
			nv = 0.99
		} else if nv < -0.99 {
			nv = -0.99
		}
		out[i] = float32(nv)
	}
	return out, voicedSec, nil
}

// calibrateCAMPlusPlusCosine maps raw 192-dim 3D-Speaker CAM++ ArcFace cosine similarity [-1, 1]
// onto LocalMCP's intuitive [0, 1] UI threshold scale (anchoring impostors < 54% and enrolled short/long speech at 83%-97%).
func calibrateCAMPlusPlusCosine(rawCos float64) float64 {
	type knot struct{ x, y float64 }
	knots := [...]knot{
		{-1.00, 0.00},
		{0.00, 0.04},
		{0.25, 0.32},
		{0.40, 0.54},
		{0.52, 0.71},
		{0.60, 0.86},
		{0.78, 0.96},
		{1.00, 1.00},
	}
	if rawCos <= knots[0].x {
		return knots[0].y
	}
	for i := 1; i < len(knots); i++ {
		if rawCos <= knots[i].x {
			t := (rawCos - knots[i-1].x) / (knots[i].x - knots[i-1].x)
			return knots[i-1].y + t*(knots[i].y-knots[i-1].y)
		}
	}
	return 1.0
}

func rawCosineSimilarity(a, b []float64) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += a[i] * b[i]
		na += a[i] * a[i]
		nb += b[i] * b[i]
	}
	if na <= 0 || nb <= 0 {
		return 0
	}
	cos := dot / math.Sqrt(na*nb)
	if math.IsNaN(cos) {
		return 0
	}
	return max(-1.0, min(1.0, cos))
}

func averageNormalizedCentroid(vecs [][]float64, dim int) []float64 {
	cent := make([]float64, dim)
	n := 0
	for _, v := range vecs {
		if len(v) != dim {
			continue
		}
		n++
		for i := range cent {
			cent[i] += v[i]
		}
	}
	if n == 0 {
		return nil
	}
	return l2Normalize(cent)
}

// EnrollWAV extracts speaker embeddings from any 16-bit PCM WAV stream and updates the voiceprint profile.
func (s *VoiceprintStore) EnrollWAV(wav []byte, appendSample bool) (VoiceprintStatus, error) {
	pcm16k, err := decodeWAVToMono16K(wav)
	if err != nil {
		return s.Status(), err
	}
	return s.EnrollPCM16K(pcm16k, appendSample)
}

// EnrollPCM16K extracts 3D-Speaker CAM++ neural prototypes (both full-utterance and 1.1s short-command sub-windows,
// falling back to 68-dim DSP only on platforms without Sherpa-ONNX) and saves or appends into the speaker profile.
func (s *VoiceprintStore) EnrollPCM16K(pcm16k []byte, appendSample bool) (VoiceprintStatus, error) {
	if s == nil {
		return VoiceprintStatus{}, errors.New("voiceprint store not initialized")
	}
	dspEmb, pitchHz, dspVoicedSec, dspErr := ExtractVoiceprintPCM16K(pcm16k, minEnrollVoicedFrames)
	if dspErr != nil && !IsLocalNeuralSpeakerReady() {
		return s.Status(), dspErr
	}

	activeF32, vadVoicedSec, vadErr := compactActiveSpeechSamples16K(pcm16k, 380)
	if vadErr != nil {
		if dspErr != nil {
			return s.Status(), dspErr
		}
		return s.Status(), vadErr
	}
	voicedSec := max(dspVoicedSec, vadVoicedSec)

	targetEngine := SpeakerEngineDSPMFCC68
	targetDim := voiceprintEmbeddingDim
	var newProtos [][]float64

	if IsLocalNeuralSpeakerReady() {
		mainEmb, dim, nerr := sherpaExtractSpeakerEmbedding16K(activeF32, voiceprintSampleRate)
		if nerr == nil && dim > 0 && len(mainEmb) == dim {
			targetEngine = SpeakerEngineCAMPlusPlus
			targetDim = dim
			newProtos = append(newProtos, mainEmb)

			// Multi-scale short-command sub-prototypes (~1.1s = 17,600 samples) so 0.8s-1.2s spoken commands
			// ("打开计算器", "往下滚") match same-duration statistical pooling prototypes without score drop!
			const shortWin = 17600
			if len(activeF32) >= shortWin+6400 {
				if sub1, _, e1 := sherpaExtractSpeakerEmbedding16K(activeF32[:shortWin], voiceprintSampleRate); e1 == nil && len(sub1) == dim {
					newProtos = append(newProtos, sub1)
				}
				if subEnd, _, e2 := sherpaExtractSpeakerEmbedding16K(activeF32[len(activeF32)-shortWin:], voiceprintSampleRate); e2 == nil && len(subEnd) == dim {
					newProtos = append(newProtos, subEnd)
				}
				if len(activeF32) >= shortWin*2+8000 {
					mid := (len(activeF32) - shortWin) / 2
					if subMid, _, e3 := sherpaExtractSpeakerEmbedding16K(activeF32[mid:mid+shortWin], voiceprintSampleRate); e3 == nil && len(subMid) == dim {
						newProtos = append(newProtos, subMid)
					}
				}
			}
		}
	}
	if len(newProtos) == 0 {
		if len(dspEmb) != voiceprintEmbeddingDim {
			return s.Status(), cmp.Or(dspErr, errors.New("无法提取有效声纹特征"))
		}
		targetEngine = SpeakerEngineDSPMFCC68
		targetDim = voiceprintEmbeddingDim
		newProtos = [][]float64{slices.Clone(dspEmb)}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	nowStr := time.Now().UTC().Format(time.RFC3339)
	compatibleAppend := appendSample &&
		s.data.Engine == targetEngine &&
		s.data.EmbeddingDim == targetDim &&
		len(s.data.Centroid) == targetDim

	if !compatibleAppend {
		var dspProtos [][]float64
		var dspCent []float64
		if len(dspEmb) == voiceprintEmbeddingDim {
			dspCent = slices.Clone(dspEmb)
			dspProtos = [][]float64{slices.Clone(dspEmb)}
		}
		s.data = persistedVoiceprint{
			Version:        voiceprintVersion,
			Engine:         targetEngine,
			EmbeddingDim:   targetDim,
			SampleCount:    1,
			TotalVoicedSec: voicedSec,
			MeanPitchHz:    pitchHz,
			Centroid:       averageNormalizedCentroid(newProtos, targetDim),
			Prototypes:     newProtos,
			DSPCentroid:    dspCent,
			DSPPrototypes:  dspProtos,
			UpdatedAt:      nowStr,
		}
	} else {
		protos := append(slices.Clone(s.data.Prototypes), newProtos...)
		if len(protos) > maxVoiceprintPrototypes {
			protos = protos[len(protos)-maxVoiceprintPrototypes:]
		}
		dspProtos := slices.Clone(s.data.DSPPrototypes)
		if len(dspEmb) == voiceprintEmbeddingDim {
			dspProtos = append(dspProtos, slices.Clone(dspEmb))
			if len(dspProtos) > 8 {
				dspProtos = dspProtos[len(dspProtos)-8:]
			}
		}
		prevCount := float64(max(1, s.data.SampleCount))
		nextCount := s.data.SampleCount + 1
		meanPitch := s.data.MeanPitchHz
		if pitchHz > 0 {
			if meanPitch > 0 {
				meanPitch = (meanPitch*prevCount + pitchHz) / float64(nextCount)
			} else {
				meanPitch = pitchHz
			}
		}
		s.data.Version = voiceprintVersion
		s.data.Engine = targetEngine
		s.data.EmbeddingDim = targetDim
		s.data.SampleCount = nextCount
		s.data.TotalVoicedSec += voicedSec
		s.data.MeanPitchHz = meanPitch
		s.data.Centroid = averageNormalizedCentroid(protos, targetDim)
		s.data.Prototypes = protos
		s.data.DSPCentroid = averageNormalizedCentroid(dspProtos, voiceprintEmbeddingDim)
		s.data.DSPPrototypes = dspProtos
		s.data.UpdatedAt = nowStr
	}

	if err := s.saveLocked(); err != nil {
		return VoiceprintStatus{}, err
	}
	s.enrolled.Store(true)
	return s.statusLocked(), nil
}

// MatchPCM16KDetailed evaluates pcm16k against the enrolled voiceprint and returns calibrated similarity [0, 1],
// raw cosine [-1, 1], active voiced duration, engine identifier, and embedding dimension.
func (s *VoiceprintStore) MatchPCM16KDetailed(pcm16k []byte) (similarity, rawCosine, voicedSec float64, engine string, dim int, evaluated bool) {
	if s == nil {
		return 0, 0, 0, "", 0, false
	}
	s.mu.RLock()
	eng := s.data.Engine
	embDim := s.data.EmbeddingDim
	enrolled := embDim > 0 && len(s.data.Centroid) == embDim
	var centroid []float64
	var protos [][]float64
	var dspCentroid []float64
	var dspProtos [][]float64
	if enrolled {
		centroid = slices.Clone(s.data.Centroid)
		protos = make([][]float64, len(s.data.Prototypes))
		for i, pr := range s.data.Prototypes {
			protos[i] = slices.Clone(pr)
		}
		if len(s.data.DSPCentroid) == voiceprintEmbeddingDim {
			dspCentroid = slices.Clone(s.data.DSPCentroid)
			dspProtos = make([][]float64, len(s.data.DSPPrototypes))
			for i, dp := range s.data.DSPPrototypes {
				dspProtos[i] = slices.Clone(dp)
			}
		}
	}
	s.mu.RUnlock()
	if !enrolled {
		return 0, 0, 0, "", 0, false
	}

	if eng == SpeakerEngineCAMPlusPlus && IsLocalNeuralSpeakerReady() {
		activeF32, vSec, err := compactActiveSpeechSamples16K(pcm16k, 160)
		if err != nil || len(activeF32) < 2400 {
			return 0, 0, vSec, eng, embDim, false
		}
		nEmb, nDim, nerr := sherpaExtractSpeakerEmbedding16K(activeF32, voiceprintSampleRate)
		if nerr == nil && nDim == embDim {
			bestRaw := rawCosineSimilarity(nEmb, centroid)
			for _, pr := range protos {
				if rc := rawCosineSimilarity(nEmb, pr); rc > bestRaw {
					bestRaw = rc
				}
			}
			cal := calibrateCAMPlusPlusCosine(bestRaw)
			sim := cal
			if len(dspCentroid) == voiceprintEmbeddingDim {
				if dEmb, _, _, derr := ExtractVoiceprintPCM16K(pcm16k, minVerifyVoicedFrames); derr == nil {
					bestDSP := VoiceprintSimilarity(dEmb, dspCentroid)
					for _, dp := range dspProtos {
						if ds := VoiceprintSimilarity(dEmb, dp); ds > bestDSP {
							bestDSP = ds
						}
					}
					sim = 0.90*cal + 0.10*bestDSP
				}
			}
			return max(0, min(1, sim)), bestRaw, vSec, eng, embDim, true
		}
	}

	// Legacy / non-Windows 68-dim DSP fallback (only valid when profile itself is 68-dim DSP)
	if embDim != voiceprintEmbeddingDim {
		return 0, 0, 0, eng, embDim, false
	}
	emb, _, vSec, err := ExtractVoiceprintPCM16K(pcm16k, minVerifyVoicedFrames)
	if err != nil {
		return 0, 0, 0, SpeakerEngineDSPMFCC68, voiceprintEmbeddingDim, false
	}
	best := VoiceprintSimilarity(emb, centroid)
	for _, pr := range protos {
		if sc := VoiceprintSimilarity(emb, pr); sc > best {
			best = sc
		}
	}
	return best, best, vSec, SpeakerEngineDSPMFCC68, voiceprintEmbeddingDim, true
}

// MatchPCM16K computes calibrated speaker similarity [0, 1] between pcm16k and the enrolled voiceprint.
func (s *VoiceprintStore) MatchPCM16K(pcm16k []byte) (similarity float64, evaluated bool) {
	sim, _, _, _, _, ok := s.MatchPCM16KDetailed(pcm16k)
	return sim, ok
}

// VerifySamplePCM16K runs an explicit speaker verification self-test on pcm16k against threshold without triggering desktop actions.
func (s *VoiceprintStore) VerifySamplePCM16K(pcm16k []byte, threshold float64) VoiceprintVerifyResult {
	thr := NormalizeVoiceThreshold(threshold)
	st := s.Status()
	if !st.Enrolled {
		return VoiceprintVerifyResult{
			OK:           false,
			Enrolled:     false,
			Engine:       st.Engine,
			EngineLabel:  st.EngineLabel,
			EmbeddingDim: st.EmbeddingDim,
			Threshold:    thr,
			Message:      "尚未录入本人声纹模板，请先完成引导式声纹录入",
		}
	}
	t0 := time.Now()
	sim, rawCos, vSec, eng, dim, ok := s.MatchPCM16KDetailed(pcm16k)
	inferMs := float64(time.Since(t0).Microseconds()) / 1000.0
	useEng := cmp.Or(eng, st.Engine)
	useDim := max(dim, st.EmbeddingDim)
	if !ok {
		return VoiceprintVerifyResult{
			OK:           false,
			Enrolled:     true,
			Engine:       useEng,
			EngineLabel:  speakerEngineDisplayLabel(useEng, useDim, st.NeuralReady),
			EmbeddingDim: useDim,
			Threshold:    thr,
			VoicedSec:    math.Round(vSec*100) / 100,
			InferMs:      math.Round(inferMs*100) / 100,
			Message:      "未检测到足够清晰的人声片段，请靠近麦克风自然连续说一句指令",
		}
	}
	passed := sim >= thr
	msg := fmt.Sprintf("本人音色校验通过：校准相似度 %.1f%% >= 阈值 %.0f%%（原始余弦 %.4f，有效人声 %.2fs，推理 %.1fms）",
		sim*100, thr*100, rawCos, vSec, inferMs)
	if !passed {
		msg = fmt.Sprintf("未达当前阈值：校准相似度 %.1f%% < 阈值 %.0f%%（原始余弦 %.4f；若确为本人请补录第 2/3 步短口令或微调阈值）",
			sim*100, thr*100, rawCos)
	}
	return VoiceprintVerifyResult{
		OK:           true,
		Enrolled:     true,
		Engine:       useEng,
		EngineLabel:  speakerEngineDisplayLabel(useEng, useDim, st.NeuralReady),
		EmbeddingDim: useDim,
		Similarity:   math.Round(sim*1000) / 1000,
		RawCosine:    math.Round(rawCos*10000) / 10000,
		Threshold:    thr,
		Passed:       passed,
		VoicedSec:    math.Round(vSec*100) / 100,
		InferMs:      math.Round(inferMs*100) / 100,
		Message:      msg,
	}
}

// VoiceprintSimilarity returns the cosine similarity clamped to [0, 1] between two L2-normalized voiceprint embeddings.
func VoiceprintSimilarity(a, b []float64) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += a[i] * b[i]
		na += a[i] * a[i]
		nb += b[i] * b[i]
	}
	if na <= 0 || nb <= 0 {
		return 0
	}
	cos := dot / math.Sqrt(na*nb)
	if math.IsNaN(cos) || cos < 0 {
		return 0
	}
	if cos > 1 {
		return 1
	}
	return cos
}

// AudioGuardConfig holds live user settings for Speaker Lock and System Audio Guard.
type AudioGuardConfig struct {
	VoiceLock        bool
	VoiceThreshold   float64
	SystemAudioGuard bool
}

type extPlaySample struct {
	at   time.Time
	peak float64
}

// AudioGuard coordinates real-time external system playback bleed suppression, live mic enrollment taps,
// WebRTC rolling speaker gating, and Direct-mode utterance voiceprint verification.
type AudioGuard struct {
	store      *VoiceprintStore
	cfgFn      func() AudioGuardConfig
	onEvent    func(reason string)
	renderPeak func() (float64, bool)

	mu            sync.Mutex
	tapCh         chan []byte
	tapActive     atomic.Bool
	extHistory    []extPlaySample
	bleedGain     float64
	lastSysLevel  float64
	sysSupported  bool
	sysSuppressed int64

	lastSim        float64
	lastSimBits    atomic.Uint64
	lastPassed     *bool
	lastReason     string
	acceptedCount  int64
	rejectedCount  int64
	filteredCount  int64
	lastFilterWhy  string
	lastTTSAt      time.Time
	recentExtBleed time.Time

	// WebRTC continuous rolling verification state
	rtcPreRoll   [][]byte
	rtcVoiced16K bytes.Buffer
	rtcFrames    int
	rtcHoldUntil time.Time

	// Full-duplex Live/Realtime 16 kHz continuous rolling verification state
	livePreRoll   [][]byte
	liveVoiced16K bytes.Buffer
	liveFrames    int
	liveHoldUntil time.Time
}

// NewAudioGuard creates an AudioGuard backed by store and cfgFn.
func NewAudioGuard(store *VoiceprintStore, cfgFn func() AudioGuardConfig, onEvent func(reason string)) *AudioGuard {
	_, sup := systemRenderPeak()
	return &AudioGuard{
		store:        store,
		cfgFn:        cfgFn,
		onEvent:      onEvent,
		renderPeak:   systemRenderPeak,
		bleedGain:    0.05,
		sysSupported: sup,
	}
}

// Store returns the underlying persistent VoiceprintStore.
func (g *AudioGuard) Store() *VoiceprintStore {
	if g == nil {
		return nil
	}
	return g.store
}

func (g *AudioGuard) currentConfig() AudioGuardConfig {
	if g != nil && g.cfgFn != nil {
		c := g.cfgFn()
		c.VoiceThreshold = NormalizeVoiceThreshold(c.VoiceThreshold)
		return c
	}
	return AudioGuardConfig{
		VoiceThreshold:   DefaultVoiceThreshold,
		SystemAudioGuard: true,
	}
}

// IsTapActive reports lock-freely whether /admin enrollment or voiceprint self-test is currently capturing the mic.
func (g *AudioGuard) IsTapActive() bool {
	return g != nil && g.tapActive.Load()
}

// IsVoiceLockActive reports lock-freely (zero mutexes, zero COM calls) whether Speaker Lock is both enabled and enrolled.
func (g *AudioGuard) IsVoiceLockActive() bool {
	if g == nil || g.store == nil || !g.store.IsEnrolled() {
		return false
	}
	return g.currentConfig().VoiceLock
}

// LastSimilarity returns the most recently evaluated voiceprint cosine similarity [0, 1] without acquiring any mutex.
func (g *AudioGuard) LastSimilarity() float64 {
	if g == nil {
		return 0
	}
	return math.Float64frombits(g.lastSimBits.Load())
}

// MatchBargeInPCM16K evaluates a short (~240ms+) voiced 16 kHz mono s16le probe during active TTS playback
// so an enrolled user's voice can interrupt speaker TTS immediately even before acoustic echoLearn finishes.
func (g *AudioGuard) MatchBargeInPCM16K(pcm16k []byte) (similarity float64, matched bool) {
	if !g.IsVoiceLockActive() || len(pcm16k) == 0 {
		return 0, false
	}
	cfg := g.currentConfig()
	sim, ok := g.store.MatchPCM16K(pcm16k)
	if !ok {
		return 0, false
	}
	need := max(0.72, cfg.VoiceThreshold)
	if sim < need {
		return sim, false
	}
	g.lastSimBits.Store(math.Float64bits(sim))
	return sim, true
}

// RecordFilteredAmbient increments telemetry when the directed-speech gate silently drops ambient noise/echo.
func (g *AudioGuard) RecordFilteredAmbient(reason string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.filteredCount++
	g.lastFilterWhy = reason
	g.mu.Unlock()
}

// Telemetry returns a thread-safe snapshot of Speaker Lock and System Audio Guard metrics.
func (g *AudioGuard) Telemetry() AudioGuardTelemetry {
	if g == nil {
		return AudioGuardTelemetry{VoiceThreshold: DefaultVoiceThreshold}
	}
	cfg := g.currentConfig()
	enrolled := g.store != nil && g.store.IsEnrolled()

	// Probe live system render level lightly when queried by UI.
	var liveSys float64
	var sup bool
	if g.renderPeak != nil {
		liveSys, sup = g.renderPeak()
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	sysLvl := max(liveSys, g.lastSysLevel)
	var passedCopy *bool
	if g.lastPassed != nil {
		v := *g.lastPassed
		passedCopy = &v
	}
	return AudioGuardTelemetry{
		VoiceLockEnabled:      cfg.VoiceLock,
		VoiceLockActive:       cfg.VoiceLock && enrolled,
		VoiceThreshold:        cfg.VoiceThreshold,
		SystemAudioGuard:      cfg.SystemAudioGuard,
		SystemAudioSupported:  sup || g.sysSupported,
		SystemAudioLevel:      math.Round(sysLvl*1000) / 1000,
		SystemAudioSuppressed: g.sysSuppressed,
		LastSimilarity:        math.Round(g.lastSim*1000) / 1000,
		LastVerifiedPassed:    passedCopy,
		LastVerifyReason:      g.lastReason,
		AcceptedUtterances:    g.acceptedCount,
		RejectedUtterances:    g.rejectedCount,
		FilteredAmbientCount:  g.filteredCount,
		LastFilteredReason:    g.lastFilterWhy,
		LearnedSpeakerBleed:   math.Round(g.bleedGain*1000) / 1000,
	}
}

// TapLiveMicPCM16K subscribes to an active Skydive microphone stream for duration without reopening the audio device.
// Returns (nil, false) immediately if no live mic frames arrive within 350ms so the caller can fall back to standalone capture.
func (g *AudioGuard) TapLiveMicPCM16K(ctx context.Context, duration time.Duration) ([]byte, bool) {
	if g == nil {
		return nil, false
	}
	ch := make(chan []byte, 64)
	g.mu.Lock()
	if g.tapCh != nil {
		g.mu.Unlock()
		return nil, false
	}
	g.tapCh = ch
	g.tapActive.Store(true)
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		if g.tapCh == ch {
			g.tapCh = nil
			g.tapActive.Store(false)
		}
		g.mu.Unlock()
	}()

	targetBytes := int(duration.Seconds()*float64(voiceprintSampleRate)) * 2
	if targetBytes < voiceprintSampleRate*2 {
		targetBytes = int(defaultEnrollDurationSec*float64(voiceprintSampleRate)) * 2
	}

	firstTimer := time.NewTimer(350 * time.Millisecond)
	defer firstTimer.Stop()

	var out bytes.Buffer
	select {
	case <-ctx.Done():
		return nil, false
	case <-firstTimer.C:
		return nil, false
	case first := <-ch:
		_, _ = out.Write(first)
	}

	deadline := time.NewTimer(duration + 500*time.Millisecond)
	defer deadline.Stop()
	for out.Len() < targetBytes {
		select {
		case <-ctx.Done():
			return out.Bytes(), out.Len() > 0
		case <-deadline.C:
			return out.Bytes(), out.Len() > 0
		case chunk := <-ch:
			_, _ = out.Write(chunk)
		}
	}
	return out.Bytes(), true
}

// ObserveMicFrame inspects one 20ms microphone frame (48 kHz + 16 kHz mono s16le), feeds any active live enrollment tap,
// applies adaptive external system-playback bleed suppression, and gates WebRTC frames when Speaker Lock is active.
func (g *AudioGuard) ObserveMicFrame(pcm48k, pcm16k []byte, isTTSReading, isStills bool) (effectiveRMS float64, stillsPCM16K []byte, webrtcFrames48K [][]byte) {
	rawRMS := pcm16RMS(pcm48k)
	if len(pcm16k) == 0 && len(pcm48k) > 0 {
		pcm16k = downsample48kTo16kS16LE(pcm48k)
	}
	if g == nil {
		if isStills {
			return rawRMS, pcm16k, nil
		}
		return rawRMS, nil, [][]byte{pcm48k}
	}

	cfg := g.currentConfig()
	now := time.Now()

	var sysPeak float64
	var sysSup bool
	if cfg.SystemAudioGuard && g.renderPeak != nil {
		sysPeak, sysSup = g.renderPeak()
	}

	g.mu.Lock()
	if g.tapCh != nil && len(pcm16k) > 0 {
		select {
		case g.tapCh <- bytes.Clone(pcm16k):
		default:
		}
	}
	if sysSup {
		g.sysSupported = true
	}

	suppressedBySysAudio := false
	if isTTSReading {
		g.lastTTSAt = now
	}
	inPostTTSTail := !g.lastTTSAt.IsZero() && now.Sub(g.lastTTSAt) <= 450*time.Millisecond
	if cfg.SystemAudioGuard {
		// Track render output continuously (including TTS playback) so speaker reverberation tail is measured.
		g.extHistory = append(g.extHistory, extPlaySample{at: now, peak: sysPeak})
		cutoff := now.Add(-650 * time.Millisecond)
		n := 0
		var recentMax float64
		for _, item := range g.extHistory {
			if !item.at.Before(cutoff) {
				g.extHistory[n] = item
				n++
				if item.peak > recentMax {
					recentMax = item.peak
				}
			}
		}
		g.extHistory = g.extHistory[:n]
		g.lastSysLevel = recentMax

		if inPostTTSTail && !isTTSReading {
			// Suppress post-TTS speaker reverberation tail while still permitting loud near-field user barge-in.
			tailFloor := max(0.032, recentMax*g.bleedGain*2.0)
			if rawRMS < tailFloor {
				suppressedBySysAudio = true
				g.sysSuppressed++
			}
		} else if !isTTSReading && recentMax >= 0.020 {
			g.recentExtBleed = now
			// Update speaker-to-mic acoustic coupling ratio conservatively.
			ratio := rawRMS / recentMax
			if ratio < g.bleedGain {
				// Fast downward adaptation so headphone users (tiny mic RMS during loud playback) are never penalized.
				g.bleedGain = max(0.004, g.bleedGain*0.90+ratio*0.10)
			} else if ratio < g.bleedGain*2.2 {
				// Gradual upward tracking on steady open-speaker bleed, ignoring sudden 3x+ near-field human speech bursts.
				g.bleedGain = min(0.65, g.bleedGain*0.96+ratio*0.04)
			}
			bleedFloor := recentMax * g.bleedGain * 1.85
			if bleedFloor >= 0.007 && rawRMS < bleedFloor {
				suppressedBySysAudio = true
				g.sysSuppressed++
			}
		}
	} else {
		g.lastSysLevel = 0
	}
	g.mu.Unlock()

	if suppressedBySysAudio {
		if isStills {
			// Emit zeroed silence so utteranceVAD advances its trailing-silence counter cleanly without ingesting speaker bleed.
			return 0, make([]byte, len(pcm16k)), nil
		}
		return 0, nil, [][]byte{make([]byte, len(pcm48k))}
	}

	if isStills {
		return rawRMS, pcm16k, nil
	}

	// WebRTC continuous mode: apply rolling voiceprint gate when Speaker Lock is active & enrolled.
	enrolled := g.store != nil && g.store.IsEnrolled()
	if !cfg.VoiceLock || !enrolled {
		return rawRMS, nil, [][]byte{pcm48k}
	}

	return rawRMS, nil, g.filterWebRTCFrame48K(pcm48k, pcm16k, rawRMS, cfg.VoiceThreshold, now)
}

func (g *AudioGuard) filterWebRTCFrame48K(pcm48k, pcm16k []byte, rms, threshold float64, now time.Time) [][]byte {
	g.mu.Lock()
	if now.Before(g.rtcHoldUntil) {
		var out [][]byte
		if len(g.rtcPreRoll) > 0 {
			out = append(out, g.rtcPreRoll...)
			g.rtcPreRoll = nil
		}
		out = append(out, pcm48k)
		g.mu.Unlock()
		return out
	}

	g.rtcPreRoll = append(g.rtcPreRoll, bytes.Clone(pcm48k))
	if len(g.rtcPreRoll) > 20 { // 400ms pre-roll
		g.rtcPreRoll = g.rtcPreRoll[len(g.rtcPreRoll)-20:]
	}
	if rms >= 0.009 && len(pcm16k) > 0 {
		_, _ = g.rtcVoiced16K.Write(pcm16k)
		// Keep rolling 1.2s voiced buffer (19200 samples * 2 = 38400 bytes)
		if g.rtcVoiced16K.Len() > 38400 {
			b := g.rtcVoiced16K.Bytes()
			tail := bytes.Clone(b[len(b)-38400:])
			g.rtcVoiced16K.Reset()
			_, _ = g.rtcVoiced16K.Write(tail)
		}
		g.rtcFrames++
	} else if rms < 0.005 {
		if g.rtcVoiced16K.Len() > 0 && g.rtcFrames == 0 {
			g.rtcVoiced16K.Reset()
		}
	}

	var probeBuf []byte
	if g.rtcFrames >= 10 && g.rtcVoiced16K.Len() >= voiceprintSampleRate { // test every 200ms once >= 0.5s voiced exists
		g.rtcFrames = 0
		probeBuf = bytes.Clone(g.rtcVoiced16K.Bytes())
	}
	g.mu.Unlock()

	if len(probeBuf) > 0 {
		sim, ok := g.store.MatchPCM16K(probeBuf)
		if ok {
			passed := sim >= threshold
			g.mu.Lock()
			g.lastSim = sim
			g.lastSimBits.Store(math.Float64bits(sim))
			g.lastPassed = &passed
			if passed {
				g.acceptedCount++
				g.lastReason = fmt.Sprintf("WebRTC 音色匹配通过 (%.0f%% >= %.0f%%)", sim*100, threshold*100)
				g.rtcHoldUntil = now.Add(1200 * time.Millisecond)
				flushed := slices.Clone(g.rtcPreRoll)
				g.rtcPreRoll = nil
				g.mu.Unlock()
				return flushed
			}
			g.rejectedCount++
			reason := fmt.Sprintf("已拦截非本人音色 (匹配度 %.0f%% < 阈值 %.0f%%)", sim*100, threshold*100)
			g.lastReason = reason
			g.rtcVoiced16K.Reset()
			g.mu.Unlock()
			if g.onEvent != nil {
				g.onEvent(reason)
			}
		}
	}

	return [][]byte{make([]byte, len(pcm48k))}
}

// FilterLiveStream16K gates continuous 20ms 16 kHz mono s16le microphone chunks for full-duplex
// Gemini Live / OpenAI Realtime WebSocket sessions. When Speaker Lock is disabled or unenrolled,
// chunks pass through with 0ms delay. When Speaker Lock is active & enrolled, it buffers a 400ms
// pre-roll, checks 68-dim speaker timbre every 200ms once >=0.5s of voiced speech arrives, flushes
// the pre-roll on match (holding open for 1.2s), and emits zeroed silence for unauthorized speakers.
func (g *AudioGuard) FilterLiveStream16K(pcm16k []byte, now time.Time) [][]byte {
	if len(pcm16k) == 0 {
		return nil
	}
	if g == nil || g.store == nil {
		return [][]byte{pcm16k}
	}
	cfg := g.currentConfig()
	if !cfg.VoiceLock || !g.store.IsEnrolled() {
		return [][]byte{pcm16k}
	}
	if now.IsZero() {
		now = time.Now()
	}
	rms := pcm16RMS(pcm16k)
	effThreshold := cfg.VoiceThreshold

	g.mu.Lock()
	if cfg.SystemAudioGuard && !g.recentExtBleed.IsZero() && now.Sub(g.recentExtBleed) < 1500*time.Millisecond {
		effThreshold = min(0.92, effThreshold+0.03)
	}
	if now.Before(g.liveHoldUntil) {
		var out [][]byte
		if len(g.livePreRoll) > 0 {
			out = append(out, g.livePreRoll...)
			g.livePreRoll = nil
		}
		out = append(out, pcm16k)
		if rms >= 0.009 {
			// Extend hold slightly during active verified speech so long sentences never re-gate mid-clause.
			if hold := now.Add(900 * time.Millisecond); hold.After(g.liveHoldUntil) {
				g.liveHoldUntil = hold
			}
		}
		g.mu.Unlock()
		return out
	}

	g.livePreRoll = append(g.livePreRoll, bytes.Clone(pcm16k))
	if len(g.livePreRoll) > 20 { // 400ms pre-roll @ 20ms chunks
		g.livePreRoll = g.livePreRoll[len(g.livePreRoll)-20:]
	}
	if rms >= 0.009 {
		_, _ = g.liveVoiced16K.Write(pcm16k)
		if g.liveVoiced16K.Len() > 38400 {
			b := g.liveVoiced16K.Bytes()
			tail := bytes.Clone(b[len(b)-38400:])
			g.liveVoiced16K.Reset()
			_, _ = g.liveVoiced16K.Write(tail)
		}
		g.liveFrames++
	} else if rms < 0.005 {
		if g.liveVoiced16K.Len() > 0 && g.liveFrames == 0 {
			g.liveVoiced16K.Reset()
		}
	}

	var probeBuf []byte
	if g.liveFrames >= 10 && g.liveVoiced16K.Len() >= voiceprintSampleRate {
		g.liveFrames = 0
		probeBuf = bytes.Clone(g.liveVoiced16K.Bytes())
	}
	g.mu.Unlock()

	if len(probeBuf) > 0 {
		sim, ok := g.store.MatchPCM16K(probeBuf)
		if ok {
			passed := sim >= effThreshold
			g.mu.Lock()
			g.lastSim = sim
			g.lastSimBits.Store(math.Float64bits(sim))
			g.lastPassed = &passed
			if passed {
				g.acceptedCount++
				g.lastReason = fmt.Sprintf("Live 流式音色匹配通过 (%.0f%% >= %.0f%%)", sim*100, effThreshold*100)
				g.liveHoldUntil = now.Add(1400 * time.Millisecond)
				flushed := slices.Clone(g.livePreRoll)
				g.livePreRoll = nil
				g.mu.Unlock()
				return flushed
			}
			g.rejectedCount++
			reason := fmt.Sprintf("Live 已拦截非本人音色 (匹配度 %.0f%% < 阈值 %.0f%%)", sim*100, effThreshold*100)
			g.lastReason = reason
			g.liveVoiced16K.Reset()
			g.livePreRoll = nil
			g.mu.Unlock()
			if g.onEvent != nil {
				g.onEvent(reason)
			}
		}
	}

	return [][]byte{make([]byte, len(pcm16k))}
}

// VerifyUtterancePCM16K checks a VAD-segmented 16 kHz mono s16le utterance before ASR transcription.
// Always updates LastSimilarity telemetry when enrolled, and blocks non-matching utterances when VoiceLock is enabled.
func (g *AudioGuard) VerifyUtterancePCM16K(pcm16k []byte) (allowed bool, similarity float64, reason string) {
	if g == nil || g.store == nil {
		return true, 0, ""
	}
	cfg := g.currentConfig()
	if !g.store.IsEnrolled() {
		return true, 0, ""
	}

	sim, _, voicedSec, engine, _, ok := g.store.MatchPCM16KDetailed(pcm16k)
	if !ok {
		if cfg.VoiceLock {
			return false, 0, "语音片段有效人声过短，已忽略"
		}
		return true, 0, ""
	}

	effThreshold := cfg.VoiceThreshold
	g.mu.Lock()
	extActive := cfg.SystemAudioGuard && !g.recentExtBleed.IsZero() && time.Since(g.recentExtBleed) < 1500*time.Millisecond
	if extActive {
		effThreshold = min(0.92, effThreshold+0.03)
	} else if engine == SpeakerEngineCAMPlusPlus {
		// Short 0.4s-1.35s spoken commands have higher statistical-pooling variance in CAM++ embeddings
		// while impostors stay below ~54%; gently relax the threshold so enrolled short commands aren't falsely dropped.
		if voicedSec > 0 && voicedSec < 0.85 {
			effThreshold = max(0.70, effThreshold-0.06)
		} else if voicedSec > 0 && voicedSec < 1.35 {
			effThreshold = max(0.72, effThreshold-0.04)
		}
	}
	passed := !cfg.VoiceLock || sim >= effThreshold
	g.lastSim = sim
	g.lastSimBits.Store(math.Float64bits(sim))
	g.lastPassed = &passed
	if passed {
		g.acceptedCount++
		if cfg.VoiceLock {
			reason = fmt.Sprintf("音色校验通过 (%.0f%% >= %.0f%%)", sim*100, effThreshold*100)
		} else {
			reason = fmt.Sprintf("音色参考匹配度 %.0f%% (声纹锁未开启)", sim*100)
		}
		g.lastReason = reason
		g.mu.Unlock()
		return true, sim, reason
	}

	g.rejectedCount++
	if extActive {
		reason = fmt.Sprintf("已过滤系统外放/非本人音色 (匹配度 %.0f%% < 外放增强阈值 %.0f%%)", sim*100, effThreshold*100)
	} else {
		reason = fmt.Sprintf("已过滤非本人音色 (匹配度 %.0f%% < 阈值 %.0f%%)", sim*100, effThreshold*100)
	}
	g.lastReason = reason
	g.mu.Unlock()
	if g.onEvent != nil {
		g.onEvent(reason)
	}
	return false, sim, reason
}

// ExtractVoiceprintWAV extracts a 68-dim L2-normalized speaker timbre vector from a 16-bit PCM WAV byte slice.
func ExtractVoiceprintWAV(wav []byte) (embedding []float64, meanPitchHz float64, voicedSec float64, err error) {
	pcm16k, err := decodeWAVToMono16K(wav)
	if err != nil {
		return nil, 0, 0, err
	}
	return ExtractVoiceprintPCM16K(pcm16k, minVerifyVoicedFrames)
}

func decodeWAVToMono16K(wav []byte) ([]byte, error) {
	pcm, sr, ch, bits, err := parseWAVPCM16(wav)
	if err != nil {
		return nil, err
	}
	if bits != 16 {
		return nil, fmt.Errorf("unsupported WAV bit depth %d (expected 16-bit PCM)", bits)
	}
	if ch <= 0 || sr < 8000 || sr > 192000 {
		return nil, fmt.Errorf("unsupported WAV format (%d Hz, %d channels)", sr, ch)
	}
	mono := downmixChannelsPhaseSafe(pcm, ch)
	if len(mono) == 0 {
		return nil, errors.New("empty WAV audio payload")
	}

	if sr == voiceprintSampleRate {
		out := make([]byte, len(mono)*2)
		for i, v := range mono {
			s := clampInt16(v)
			binary.LittleEndian.PutUint16(out[i*2:i*2+2], uint16(s))
		}
		return out, nil
	}

	ratio := float64(sr) / float64(voiceprintSampleRate)
	outLen := int(float64(len(mono)) / ratio)
	if outLen <= 0 {
		return nil, errors.New("WAV audio clip too short")
	}
	out := make([]byte, outLen*2)
	for i := 0; i < outLen; i++ {
		pos := float64(i) * ratio
		idx := int(pos)
		frac := pos - float64(idx)
		v0 := mono[min(idx, len(mono)-1)]
		v1 := mono[min(idx+1, len(mono)-1)]
		s := clampInt16(v0 + frac*(v1-v0))
		binary.LittleEndian.PutUint16(out[i*2:i*2+2], uint16(s))
	}
	return out, nil
}

func clampInt16(v float64) int16 {
	if v > 32767 {
		return 32767
	}
	if v < -32768 {
		return -32768
	}
	return int16(math.Round(v))
}

var (
	vpInitOnce    sync.Once
	vpHamming     [voiceprintFrameSamples]float64
	vpMelWeights  [voiceprintMelBands][]melBinWeight
	vpDCTMatrix   [voiceprintMFCCCount][voiceprintMelBands]float64
	vpSubbandBins [voiceprintSubbandCount][2]int
)

type melBinWeight struct {
	bin int
	w   float64
}

func initVoiceprintTables() {
	vpInitOnce.Do(func() {
		for i := 0; i < voiceprintFrameSamples; i++ {
			vpHamming[i] = 0.54 - 0.46*math.Cos(2*math.Pi*float64(i)/float64(voiceprintFrameSamples-1))
		}

		hzToMel := func(hz float64) float64 { return 2595.0 * math.Log10(1.0+hz/700.0) }
		melToHz := func(mel float64) float64 { return 700.0 * (math.Pow(10.0, mel/2595.0) - 1.0) }

		lowMel := hzToMel(80.0)
		highMel := hzToMel(7600.0)
		melPts := make([]float64, voiceprintMelBands+2)
		bins := make([]float64, voiceprintMelBands+2)
		for i := range melPts {
			melPts[i] = lowMel + float64(i)*(highMel-lowMel)/float64(voiceprintMelBands+1)
			hz := melToHz(melPts[i])
			bins[i] = hz * float64(voiceprintFFTSize) / float64(voiceprintSampleRate)
		}

		maxBin := voiceprintFFTSize / 2
		for m := 0; m < voiceprintMelBands; m++ {
			left, center, right := bins[m], bins[m+1], bins[m+2]
			var list []melBinWeight
			for k := 1; k <= maxBin; k++ {
				kf := float64(k)
				var w float64
				if kf >= left && kf <= center && center > left {
					w = (kf - left) / (center - left)
				} else if kf > center && kf <= right && right > center {
					w = (right - kf) / (right - center)
				}
				if w > 1e-4 {
					list = append(list, melBinWeight{bin: k, w: w})
				}
			}
			vpMelWeights[m] = list
		}

		// Orthogonal-scaled DCT-II basis for C1..C20 (skipping k=0 so uniform log-gain cancels identically).
		scale := math.Sqrt(2.0 / float64(voiceprintMelBands))
		for c := 0; c < voiceprintMFCCCount; c++ {
			k := float64(c + 1)
			for m := 0; m < voiceprintMelBands; m++ {
				vpDCTMatrix[c][m] = scale * math.Cos(math.Pi*k*(float64(m)+0.5)/float64(voiceprintMelBands))
			}
		}

		subHz := [voiceprintSubbandCount][2]float64{
			{80, 250},
			{250, 550},
			{550, 1100},
			{1100, 1900},
			{1900, 3000},
			{3000, 4400},
			{4400, 6000},
			{6000, 7600},
		}
		for i, rng := range subHz {
			b0 := max(1, int(math.Round(rng[0]*float64(voiceprintFFTSize)/float64(voiceprintSampleRate))))
			b1 := min(maxBin, max(b0+1, int(math.Round(rng[1]*float64(voiceprintFFTSize)/float64(voiceprintSampleRate)))))
			vpSubbandBins[i] = [2]int{b0, b1}
		}
	})
}

// ExtractVoiceprintPCM16K computes a 68-dim gain-invariant L2-normalized speaker timbre vector
// from 16 kHz mono s16le PCM audio.
func ExtractVoiceprintPCM16K(pcm16k []byte, minVoicedFrames int) (embedding []float64, meanPitchHz float64, voicedSec float64, err error) {
	initVoiceprintTables()
	nSamples := len(pcm16k) / 2
	if nSamples < voiceprintFrameSamples+voiceprintHopSamples*4 {
		return nil, 0, 0, errors.New("未检测到足够长度的语音片段（请自然朗读 3 秒左右）")
	}
	if minVoicedFrames <= 0 {
		minVoicedFrames = minVerifyVoicedFrames
	}

	raw := make([]float64, nSamples)
	var meanDC float64
	for i := 0; i < nSamples; i++ {
		s := int16(binary.LittleEndian.Uint16(pcm16k[i*2 : i*2+2]))
		v := float64(s) / 32768.0
		raw[i] = v
		meanDC += v
	}
	meanDC /= float64(nSamples)
	for i := range raw {
		raw[i] -= meanDC
	}

	// Pre-emphasized stream y[n] = x[n] - 0.97*x[n-1] for vocal-tract formant extraction.
	pre := make([]float64, nSamples)
	pre[0] = raw[0]
	for i := 1; i < nSamples; i++ {
		pre[i] = raw[i] - 0.97*raw[i-1]
	}

	totalFrames := 1 + (nSamples-voiceprintFrameSamples)/voiceprintHopSamples
	frameRMS := make([]float64, totalFrames)
	for f := 0; f < totalFrames; f++ {
		off := f * voiceprintHopSamples
		var sum float64
		for i := 0; i < voiceprintFrameSamples; i++ {
			v := raw[off+i]
			sum += v * v
		}
		frameRMS[f] = math.Sqrt(sum / float64(voiceprintFrameSamples))
	}

	sortedRMS := slices.Clone(frameRMS)
	slices.Sort(sortedRMS)
	p20 := sortedRMS[len(sortedRMS)/5]
	p85 := sortedRMS[len(sortedRMS)*85/100]
	if p85 < 0.005 {
		return nil, 0, 0, errors.New("麦克风音量过低或未检测到有效人声，请靠近麦克风重试")
	}
	// Scale-homogeneous ambient floor cap so continuous speech at any scalar gain selects the exact same frames.
	voiceGate := max(p85*0.18, min(p20*1.8, p85*0.34))

	var mfccFrames [][voiceprintMFCCCount]float64
	var subbandAcc [voiceprintSubbandCount]float64
	var pitches []float64
	var harmPeaks []float64
	var zcrs []float64

	fftBuf := make([]complex128, voiceprintFFTSize)
	powerSpec := make([]float64, voiceprintFFTSize/2+1)
	var logMel [voiceprintMelBands]float64

	for f := 0; f < totalFrames; f++ {
		if frameRMS[f] < voiceGate {
			continue
		}
		off := f * voiceprintHopSamples

		// Zero-crossing rate on raw frame
		var zc int
		for i := 1; i < voiceprintFrameSamples; i++ {
			if (raw[off+i] >= 0) != (raw[off+i-1] >= 0) {
				zc++
			}
		}
		zcr := float64(zc) / float64(voiceprintFrameSamples)
		if zcr > 0.42 {
			// Skip pure high-frequency hiss/clicks
			continue
		}
		zcrs = append(zcrs, zcr)

		// Normalized autocorrelation pitch & harmonicity on raw voiced frame (70 Hz..400 Hz => lag 40..228)
		f0, hPeak := estimateFramePitch16K(raw[off : off+voiceprintFrameSamples])
		if f0 > 0 {
			pitches = append(pitches, f0)
			harmPeaks = append(harmPeaks, hPeak)
		}

		// Windowed 512-pt FFT on pre-emphasized frame
		for i := 0; i < voiceprintFrameSamples; i++ {
			fftBuf[i] = complex(pre[off+i]*vpHamming[i], 0)
		}
		for i := voiceprintFrameSamples; i < voiceprintFFTSize; i++ {
			fftBuf[i] = 0
		}
		fft512InPlace(fftBuf)

		for k := 0; k <= voiceprintFFTSize/2; k++ {
			re, im := real(fftBuf[k]), imag(fftBuf[k])
			powerSpec[k] = (re*re + im*im) / float64(voiceprintFFTSize)
		}

		for m := 0; m < voiceprintMelBands; m++ {
			var e float64
			for _, bw := range vpMelWeights[m] {
				e += powerSpec[bw.bin] * bw.w
			}
			logMel[m] = math.Log(max(e, 1e-12))
		}

		var cep [voiceprintMFCCCount]float64
		for c := 0; c < voiceprintMFCCCount; c++ {
			var acc float64
			for m := 0; m < voiceprintMelBands; m++ {
				acc += vpDCTMatrix[c][m] * logMel[m]
			}
			// Liftering slightly boosts mid-order formant detail (C3..C14) without amplifying pitch ripple.
			lifter := 1.0 + 6.0*math.Sin(math.Pi*float64(c+1)/22.0)
			cep[c] = acc * lifter * 0.25
		}
		mfccFrames = append(mfccFrames, cep)

		// Gain-invariant physiological subband log energies
		var sbLog [voiceprintSubbandCount]float64
		var sbMean float64
		for sb, rng := range vpSubbandBins {
			var e float64
			for k := rng[0]; k <= rng[1]; k++ {
				e += powerSpec[k]
			}
			e /= float64(max(1, rng[1]-rng[0]+1))
			sbLog[sb] = math.Log(max(e, 1e-12))
			sbMean += sbLog[sb]
		}
		sbMean /= float64(voiceprintSubbandCount)
		for sb := 0; sb < voiceprintSubbandCount; sb++ {
			subbandAcc[sb] += sbLog[sb] - sbMean
		}
	}

	nVoiced := len(mfccFrames)
	if nVoiced < minVoicedFrames {
		return nil, 0, 0, fmt.Errorf("检测到的人声时长不足（有效语音 %.2f 秒），请连续说一句 3 秒左右的话", float64(nVoiced)*0.01)
	}
	voicedSec = float64(nVoiced) * float64(voiceprintHopSamples) / float64(voiceprintSampleRate)

	// 1. MFCC static mean (20 dims) & standard deviation (20 dims)
	var mfccMean [voiceprintMFCCCount]float64
	var mfccStd [voiceprintMFCCCount]float64
	for _, fr := range mfccFrames {
		for c := 0; c < voiceprintMFCCCount; c++ {
			mfccMean[c] += fr[c]
		}
	}
	for c := 0; c < voiceprintMFCCCount; c++ {
		mfccMean[c] /= float64(nVoiced)
	}
	for _, fr := range mfccFrames {
		for c := 0; c < voiceprintMFCCCount; c++ {
			d := fr[c] - mfccMean[c]
			mfccStd[c] += d * d
		}
	}
	for c := 0; c < voiceprintMFCCCount; c++ {
		mfccStd[c] = math.Sqrt(mfccStd[c] / float64(nVoiced))
	}

	// 2. Delta MFCC RMS (12 dims, +-2 frame regression)
	var deltaRMS [voiceprintDeltaCount]float64
	if nVoiced >= 5 {
		for t := 2; t < nVoiced-2; t++ {
			for c := 0; c < voiceprintDeltaCount; c++ {
				d := (2*(mfccFrames[t+2][c]-mfccFrames[t-2][c]) + (mfccFrames[t+1][c] - mfccFrames[t-1][c])) / 10.0
				deltaRMS[c] += d * d
			}
		}
		denom := float64(nVoiced - 4)
		for c := 0; c < voiceprintDeltaCount; c++ {
			deltaRMS[c] = math.Sqrt(deltaRMS[c] / denom)
		}
	}

	// 3. Glottal Pitch & Harmonicity stats (8 dims)
	var pitchFeat [8]float64
	if len(pitches) > 0 {
		slices.Sort(pitches)
		p25 := pitches[len(pitches)/4]
		p50 := pitches[len(pitches)/2]
		p75 := pitches[len(pitches)*3/4]
		meanPitchHz = p50
		// Anchor around 155 Hz in octaves so male (~110 Hz => -0.49) and female (~220 Hz => +0.51) separate cleanly.
		pitchFeat[0] = math.Log2(p50 / 155.0)
		pitchFeat[1] = math.Log2(p25 / 155.0)
		pitchFeat[2] = math.Log2(p75 / 155.0)
		pitchFeat[3] = math.Log2(max(p75, 1) / max(p25, 1))
		var hSum float64
		for _, h := range harmPeaks {
			hSum += h
		}
		pitchFeat[4] = (hSum/float64(len(harmPeaks)) - 0.65) * 2.0
		pitchFeat[5] = float64(len(pitches))/float64(nVoiced) - 0.5
	}
	if len(zcrs) > 0 {
		var zMean, zVar float64
		for _, z := range zcrs {
			zMean += z
		}
		zMean /= float64(len(zcrs))
		for _, z := range zcrs {
			d := z - zMean
			zVar += d * d
		}
		pitchFeat[6] = (zMean - 0.12) * 4.0
		pitchFeat[7] = math.Sqrt(zVar/float64(len(zcrs))) * 4.0
	}

	// Assemble weighted feature groups and L2-normalize each sub-block first so no single scale dominates,
	// then combine with calibrated speaker-discriminative group weights.
	bMean := l2Normalize(mfccMean[:])
	bStd := l2Normalize(mfccStd[:])
	bDelta := l2Normalize(deltaRMS[:])
	bPitch := l2Normalize(pitchFeat[:])
	sbSlice := make([]float64, voiceprintSubbandCount)
	for i := range sbSlice {
		sbSlice[i] = subbandAcc[i] / float64(nVoiced)
	}
	bSub := l2Normalize(sbSlice)

	vec := make([]float64, 0, voiceprintEmbeddingDim)
	appendScaled := func(src []float64, weight float64) {
		for _, v := range src {
			vec = append(vec, v*weight)
		}
	}
	appendScaled(bMean, 1.15)  // Static vocal-tract shape (primary speaker identity)
	appendScaled(bStd, 0.35)   // Formant modulation spread
	appendScaled(bDelta, 0.25) // Articulatory transition speed
	appendScaled(bPitch, 0.75) // Glottal F0 register & harmonic timbre
	appendScaled(bSub, 0.70)   // Long-term formant subband balance

	return l2Normalize(vec), meanPitchHz, voicedSec, nil
}

func estimateFramePitch16K(frame []float64) (f0Hz float64, peakCorr float64) {
	n := len(frame)
	const minLag = 40  // 400 Hz @ 16 kHz
	const maxLag = 228 // ~70 Hz @ 16 kHz
	if n <= maxLag+16 {
		return 0, 0
	}

	var bestLag int
	var bestCorr float64
	for lag := minLag; lag <= maxLag; lag++ {
		var cross, e0, e1 float64
		limit := n - lag
		for i := 0; i < limit; i += 2 { // stride 2 keeps autocorrelation <10us per frame
			a := frame[i]
			b := frame[i+lag]
			cross += a * b
			e0 += a * a
			e1 += b * b
		}
		denom := math.Sqrt(e0 * e1)
		if denom <= 1e-9 {
			continue
		}
		r := cross / denom
		if r > bestCorr {
			bestCorr = r
			bestLag = lag
		}
	}
	if bestCorr < 0.48 || bestLag <= 0 {
		return 0, 0
	}
	return float64(voiceprintSampleRate) / float64(bestLag), bestCorr
}

func l2Normalize(v []float64) []float64 {
	out := make([]float64, len(v))
	var sum float64
	for _, x := range v {
		if !math.IsNaN(x) && !math.IsInf(x, 0) {
			sum += x * x
		}
	}
	if sum <= 1e-18 {
		return out
	}
	inv := 1.0 / math.Sqrt(sum)
	for i, x := range v {
		if !math.IsNaN(x) && !math.IsInf(x, 0) {
			out[i] = x * inv
		}
	}
	return out
}

// fft512InPlace executes an in-place power-of-two Cooley-Tukey Radix-2 FFT.
func fft512InPlace(a []complex128) {
	n := len(a)
	j := 0
	for i := 1; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			a[i], a[j] = a[j], a[i]
		}
	}
	for length := 2; length <= n; length <<= 1 {
		ang := -2.0 * math.Pi / float64(length)
		wlen := cmplx.Rect(1, ang)
		half := length >> 1
		for i := 0; i < n; i += length {
			w := complex(1, 0)
			for k := 0; k < half; k++ {
				u := a[i+k]
				v := a[i+k+half] * w
				a[i+k] = u + v
				a[i+k+half] = u - v
				w *= wlen
			}
		}
	}
}
