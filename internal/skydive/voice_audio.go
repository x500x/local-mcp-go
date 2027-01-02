package skydive

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"unicode"
)

// MicHardwareHealth reports real-time OS microphone device, privacy consent, and endpoint mute/gain health.
type MicHardwareHealth struct {
	Supported      bool    `json:"supported"`
	DeviceCount    int     `json:"deviceCount"`
	DeviceName     string  `json:"deviceName,omitempty"`
	PrivacyAllowed bool    `json:"privacyAllowed"`
	EndpointMuted  bool    `json:"endpointMuted"`
	EndpointVolume float64 `json:"endpointVolume"`
	Issue          string  `json:"issue,omitempty"`
}

// IsStills reports lock-freely whether the current Engine session runs in turn-based stills or zero-config
// MCP direct voice mode (streaming 16 kHz PCM) rather than continuous H.264/Opus WebRTC mode.
func (e *Engine) IsStills() bool {
	if e == nil {
		return false
	}
	return e.stillsAtomic.Load()
}

// IsReadingTTS reports lock-freely whether Skydive is currently reading TTS aloud (or inside its post-TTS echo tail).
func (e *Engine) IsReadingTTS() bool {
	if e == nil {
		return false
	}
	st := e.aloudStateAtomic.Load()
	return st == reading || st == readOut
}

// IsSpeakingAloud reports lock-freely (zero mutexes acquired — safe from any Manager/HUD lock context)
// whether Skydive is actively playing TTS/streamed speech right now (excluding post-speech echo tail).
func (e *Engine) IsSpeakingAloud() bool {
	if e == nil {
		return false
	}
	return e.aloudStateAtomic.Load() == reading
}

// SpeakingLevel returns the instantaneous [0, 1] output loudness of active TTS/streamed playback without acquiring any mutex.
func (e *Engine) SpeakingLevel() float64 {
	if e == nil || e.aloudStateAtomic.Load() != reading {
		return 0
	}
	return math.Float64frombits(e.speakLevelBits.Load())
}

// pcm16RMS computes the normalized root mean square [0, 1] of little-endian 16-bit signed PCM samples.
func pcm16RMS(pcm []byte) float64 {
	n := len(pcm) / 2
	if n == 0 {
		return 0
	}
	var sum float64
	for i := 0; i+1 < len(pcm); i += 2 {
		s := int16(uint16(pcm[i]) | uint16(pcm[i+1])<<8)
		v := float64(s) / 32768.0
		sum += v * v
	}
	return math.Sqrt(sum / float64(n))
}

// downmixChannelsPhaseSafe downmixes multi-channel s16le PCM to mono float64 samples [-32768, 32767]
// while guarding against stereo DMIC phase inversion (R = -L, common on Intel SST / Realtek arrays)
// and single-dead-channel -6 dB attenuation.
func downmixChannelsPhaseSafe(pcm []byte, channels int) []float64 {
	if channels <= 0 {
		return nil
	}
	frameBytes := channels * 2
	totalFrames := len(pcm) / frameBytes
	if totalFrames <= 0 {
		return nil
	}
	if channels == 1 {
		out := make([]float64, totalFrames)
		for i := 0; i < totalFrames; i++ {
			out[i] = float64(int16(binary.LittleEndian.Uint16(pcm[i*2 : i*2+2])))
		}
		return out
	}
	if channels == 2 {
		var sumL2, sumR2, sumPlus2, sumMinus2 float64
		for i := 0; i < totalFrames; i++ {
			off := i * 4
			l := float64(int16(binary.LittleEndian.Uint16(pcm[off : off+2])))
			r := float64(int16(binary.LittleEndian.Uint16(pcm[off+2 : off+4])))
			p := 0.5 * (l + r)
			m := 0.5 * (l - r)
			sumL2 += l * l
			sumR2 += r * r
			sumPlus2 += p * p
			sumMinus2 += m * m
		}
		rmsL := math.Sqrt(sumL2 / float64(totalFrames))
		rmsR := math.Sqrt(sumR2 / float64(totalFrames))
		rmsPlus := math.Sqrt(sumPlus2 / float64(totalFrames))
		rmsMinus := math.Sqrt(sumMinus2 / float64(totalFrames))
		maxCh := max(rmsL, rmsR)

		out := make([]float64, totalFrames)
		switch {
		case maxCh > 0 && min(rmsL, rmsR) < 0.12*maxCh:
			// One channel is silent/disconnected: take the active channel directly without halving gain.
			pickRight := rmsR > rmsL
			for i := 0; i < totalFrames; i++ {
				off := i * 4
				if pickRight {
					off += 2
				}
				out[i] = float64(int16(binary.LittleEndian.Uint16(pcm[off : off+2])))
			}
		case maxCh > 0 && rmsPlus < 0.45*maxCh && rmsMinus > rmsPlus*1.5:
			// Out-of-phase stereo DMIC array (R ≈ -L): use differential (L - R) / 2 so speech does not cancel to zero.
			for i := 0; i < totalFrames; i++ {
				off := i * 4
				l := float64(int16(binary.LittleEndian.Uint16(pcm[off : off+2])))
				r := float64(int16(binary.LittleEndian.Uint16(pcm[off+2 : off+4])))
				out[i] = 0.5 * (l - r)
			}
		default:
			for i := 0; i < totalFrames; i++ {
				off := i * 4
				l := float64(int16(binary.LittleEndian.Uint16(pcm[off : off+2])))
				r := float64(int16(binary.LittleEndian.Uint16(pcm[off+2 : off+4])))
				out[i] = 0.5 * (l + r)
			}
		}
		return out
	}

	out := make([]float64, totalFrames)
	for i := 0; i < totalFrames; i++ {
		var acc float64
		base := i * frameBytes
		for c := 0; c < channels; c++ {
			off := base + c*2
			acc += float64(int16(binary.LittleEndian.Uint16(pcm[off : off+2])))
		}
		out[i] = acc / float64(channels)
	}
	return out
}

// downmixStereoS16LEPhaseSafe converts 2-channel stereo s16le PCM bytes to 1-channel mono s16le PCM bytes
// without cancelling phase-inverted DMIC channels.
func downmixStereoS16LEPhaseSafe(stereoPCM []byte) []byte {
	mono := downmixChannelsPhaseSafe(stereoPCM, 2)
	if len(mono) == 0 {
		return nil
	}
	out := make([]byte, len(mono)*2)
	for i, v := range mono {
		s := int16(max(-32768.0, min(32767.0, math.Round(v))))
		binary.LittleEndian.PutUint16(out[i*2:i*2+2], uint16(s))
	}
	return out
}

// downsample48kTo16kS16LE decimates mono 48 kHz s16le PCM to mono 16 kHz s16le PCM using a 3-tap box filter.
func downsample48kTo16kS16LE(pcm48k []byte) []byte {
	samplesIn := len(pcm48k) / 2
	samplesOut := samplesIn / 3
	if samplesOut <= 0 {
		return nil
	}
	out := make([]byte, samplesOut*2)
	for i := 0; i < samplesOut; i++ {
		base := i * 6
		s0 := int32(int16(uint16(pcm48k[base]) | uint16(pcm48k[base+1])<<8))
		s1 := int32(int16(uint16(pcm48k[base+2]) | uint16(pcm48k[base+3])<<8))
		s2 := int32(int16(uint16(pcm48k[base+4]) | uint16(pcm48k[base+5])<<8))
		avg := int16((s0 + s1 + s2) / 3)
		out[i*2] = byte(uint16(avg))
		out[i*2+1] = byte(uint16(avg) >> 8)
	}
	return out
}

// encodePCM16WAV wraps raw 16-bit little-endian PCM bytes in a standard 44-byte RIFF WAVE header.
func encodePCM16WAV(pcm []byte, sampleRate, channels int) []byte {
	if sampleRate <= 0 {
		sampleRate = 16000
	}
	if channels <= 0 {
		channels = 1
	}
	blockAlign := channels * 2
	byteRate := sampleRate * blockAlign
	dataLen := uint32(len(pcm))
	out := make([]byte, 44+len(pcm))
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], 36+dataLen)
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16)
	binary.LittleEndian.PutUint16(out[20:22], 1) // WAVE_FORMAT_PCM
	binary.LittleEndian.PutUint16(out[22:24], uint16(channels))
	binary.LittleEndian.PutUint32(out[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(out[28:32], uint32(byteRate))
	binary.LittleEndian.PutUint16(out[32:34], uint16(blockAlign))
	binary.LittleEndian.PutUint16(out[34:36], 16)
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], dataLen)
	copy(out[44:], pcm)
	return out
}

// concatPCM16WAV concatenates multiple 16-bit mono PCM WAV streams (resampling if needed to 16 kHz)
// separated by gapMs of silence so multi-breath utterances spoken while the upstream MCP model is busy
// arrive as one seamless audio/wav without losing earlier audio.
func concatPCM16WAV(wavs [][]byte, gapMs int) []byte {
	const (
		targetRate = 16000
		maxPCM     = targetRate * 2 * 30 // cap coalesced clip at 30s
	)
	if len(wavs) == 0 {
		return nil
	}
	if len(wavs) == 1 {
		return wavs[0]
	}
	var gap []byte
	if gapMs > 0 {
		gap = make([]byte, (targetRate*gapMs/1000)*2)
	}
	var merged []byte
	for _, w := range wavs {
		if len(w) <= 44 {
			continue
		}
		pcm, sr, ch, bps, err := parseWAVPCM16(w)
		if err != nil || len(pcm) == 0 || bps != 16 {
			continue
		}
		if ch > 1 {
			monoF := downmixChannelsPhaseSafe(pcm, ch)
			mono := make([]byte, len(monoF)*2)
			for i, v := range monoF {
				s := int16(max(-32768.0, min(32767.0, math.Round(v))))
				binary.LittleEndian.PutUint16(mono[i*2:i*2+2], uint16(s))
			}
			pcm = mono
		}
		if sr > 0 && sr != targetRate {
			pcm = resamplePCM16Mono(pcm, sr, targetRate)
		}
		if len(pcm) == 0 {
			continue
		}
		if len(merged) > 0 && len(gap) > 0 {
			if len(merged)+len(gap) >= maxPCM {
				break
			}
			merged = append(merged, gap...)
		}
		rem := maxPCM - len(merged)
		if rem <= 0 {
			break
		}
		if len(pcm) > rem {
			pcm = pcm[:(rem/2)*2]
		}
		merged = append(merged, pcm...)
	}
	if len(merged) == 0 {
		return wavs[len(wavs)-1]
	}
	return encodePCM16WAV(merged, targetRate, 1)
}

// parseWAVPCM16 extracts PCM payload and format metadata from a RIFF WAVE stream.
func parseWAVPCM16(wav []byte) (pcm []byte, sampleRate, channels, bitsPerSample int, err error) {
	if len(wav) < 44 || string(wav[0:4]) != "RIFF" || string(wav[8:12]) != "WAVE" {
		return nil, 0, 0, 0, errors.New("invalid RIFF WAVE header")
	}
	pos := 12
	var gotFmt bool
	for pos+8 <= len(wav) {
		chunkID := string(wav[pos : pos+4])
		chunkLen := int(binary.LittleEndian.Uint32(wav[pos+4 : pos+8]))
		pos += 8
		if chunkLen < 0 || pos+chunkLen > len(wav) {
			if chunkID == "data" && gotFmt && pos < len(wav) {
				pcm = wav[pos:]
				return pcm, sampleRate, channels, bitsPerSample, nil
			}
			break
		}
		switch chunkID {
		case "fmt ":
			if chunkLen < 16 {
				return nil, 0, 0, 0, errors.New("truncated WAV fmt chunk")
			}
			audioFmt := binary.LittleEndian.Uint16(wav[pos : pos+2])
			if audioFmt != 1 {
				return nil, 0, 0, 0, errors.New("unsupported non-PCM WAV format")
			}
			channels = int(binary.LittleEndian.Uint16(wav[pos+2 : pos+4]))
			sampleRate = int(binary.LittleEndian.Uint32(wav[pos+4 : pos+8]))
			bitsPerSample = int(binary.LittleEndian.Uint16(wav[pos+14 : pos+16]))
			gotFmt = true
		case "data":
			if !gotFmt {
				return nil, 0, 0, 0, errors.New("WAV data chunk preceded fmt chunk")
			}
			return wav[pos : pos+chunkLen], sampleRate, channels, bitsPerSample, nil
		}
		pos += chunkLen
		if chunkLen%2 == 1 && pos < len(wav) {
			pos++ // RIFF word alignment padding
		}
	}
	return nil, 0, 0, 0, errors.New("no PCM data chunk in WAV")
}

// readOggOpusPackets parses an RFC 3533 Ogg stream containing Opus packets, skips OpusHead/OpusTags headers,
// and invokes onPacket for each raw RFC 6716 Opus audio frame.
func readOggOpusPackets(r io.Reader, onPacket func(opus []byte)) error {
	var hdr [27]byte
	var segTable [255]byte
	var carry []byte

	for {
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil
			}
			return err
		}
		if string(hdr[0:4]) != "OggS" {
			return errors.New("invalid OggS page capture pattern")
		}
		numSegs := int(hdr[26])
		if numSegs > 0 {
			if _, err := io.ReadFull(r, segTable[:numSegs]); err != nil {
				return err
			}
		}
		bodyLen := 0
		for i := 0; i < numSegs; i++ {
			bodyLen += int(segTable[i])
		}
		body := make([]byte, bodyLen)
		if bodyLen > 0 {
			if _, err := io.ReadFull(r, body); err != nil {
				return err
			}
		}
		offset := 0
		for i := 0; i < numSegs; i++ {
			segLen := int(segTable[i])
			carry = append(carry, body[offset:offset+segLen]...)
			offset += segLen
			if segLen < 255 {
				pkt := carry
				carry = nil
				if len(pkt) == 0 || bytes.HasPrefix(pkt, []byte("OpusHead")) || bytes.HasPrefix(pkt, []byte("OpusTags")) {
					continue
				}
				if onPacket != nil {
					onPacket(bytes.Clone(pkt))
				}
			}
		}
	}
}

func containsCJK(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			return true
		}
	}
	return false
}

// StreamAudioPlayer is an optional low-latency streaming PCM16 audio output capability implemented by Host
// (e.g. Windows WinMM 16-slot waveOut ring player). It starts playing within <25ms of the first PCM chunk
// and flushes hardware buffers in <5ms on barge-in.
type StreamAudioPlayer interface {
	PlayStreamPCM(pcm []byte, sampleRate, channels int) error
	FlushStreamPCM()
}

// BargeInNotifiable is an optional Link hook invoked when local acoustic barge-in halts active model audio output.
type BargeInNotifiable interface {
	OnUserBargeIn()
}

// NativeAudioLink is an optional Link marker indicating the session streams native neural voice audio
// directly to StreamAudioPlayer so Engine.finished should not trigger redundant local SAPI TTS.
type NativeAudioLink interface {
	NativeAudioOutput() bool
}

// upsample16kTo24kS16LE converts mono 16 kHz s16le PCM to mono 24 kHz s16le PCM (exact 2:3 polyphase linear interpolation)
// for OpenAI Realtime /v1/realtime input_audio_buffer.append.
func upsample16kTo24kS16LE(pcm16k []byte) []byte {
	nIn := len(pcm16k) / 2
	if nIn <= 0 {
		return nil
	}
	// Every 2 input samples produce 3 output samples; handle odd tail sample cleanly.
	nOut := (nIn * 3) / 2
	if nOut <= 0 {
		nOut = 1
	}
	out := make([]byte, nOut*2)
	readSample := func(idx int) int32 {
		if idx >= nIn {
			idx = nIn - 1
		}
		return int32(int16(binary.LittleEndian.Uint16(pcm16k[idx*2 : idx*2+2])))
	}
	outIdx := 0
	for inIdx := 0; inIdx < nIn && outIdx < nOut; inIdx += 2 {
		s0 := readSample(inIdx)
		s1 := readSample(inIdx + 1)
		s2 := readSample(inIdx + 2)

		// y[0] = s0 (t = 0.0)
		binary.LittleEndian.PutUint16(out[outIdx*2:outIdx*2+2], uint16(int16(s0)))
		outIdx++
		if outIdx >= nOut {
			break
		}
		// y[1] = 1/3 s0 + 2/3 s1 (t = 2/3)
		y1 := (s0 + 2*s1) / 3
		binary.LittleEndian.PutUint16(out[outIdx*2:outIdx*2+2], uint16(int16(y1)))
		outIdx++
		if outIdx >= nOut {
			break
		}
		// y[2] = 2/3 s1 + 1/3 s2 (t = 4/3)
		y2 := (2*s1 + s2) / 3
		binary.LittleEndian.PutUint16(out[outIdx*2:outIdx*2+2], uint16(int16(y2)))
		outIdx++
	}
	return out[:outIdx*2]
}

// resamplePCM16Mono linearly resamples mono s16le PCM from srcRate to dstRate.
func resamplePCM16Mono(pcm []byte, srcRate, dstRate int) []byte {
	if len(pcm) < 2 || srcRate <= 0 || dstRate <= 0 {
		return nil
	}
	if srcRate == dstRate {
		return bytes.Clone(pcm[:(len(pcm)/2)*2])
	}
	if srcRate == 16000 && dstRate == 24000 {
		return upsample16kTo24kS16LE(pcm)
	}
	if srcRate == 48000 && dstRate == 16000 {
		return downsample48kTo16kS16LE(pcm)
	}
	nIn := len(pcm) / 2
	ratio := float64(srcRate) / float64(dstRate)
	nOut := max(1, int(math.Round(float64(nIn)/ratio)))
	out := make([]byte, nOut*2)
	for i := 0; i < nOut; i++ {
		pos := float64(i) * ratio
		idx := int(pos)
		frac := pos - float64(idx)
		i0 := min(idx, nIn-1)
		i1 := min(idx+1, nIn-1)
		s0 := float64(int16(binary.LittleEndian.Uint16(pcm[i0*2 : i0*2+2])))
		s1 := float64(int16(binary.LittleEndian.Uint16(pcm[i1*2 : i1*2+2])))
		v := int16(max(-32768.0, min(32767.0, math.Round(s0+frac*(s1-s0)))))
		binary.LittleEndian.PutUint16(out[i*2:i*2+2], uint16(v))
	}
	return out
}

// splitSpeechClauses splits spoken reply text on natural sentence/clause boundaries so clause #1
// synthesizes and begins playing in ~45ms while remaining clauses synthesize in pipeline without gaps.
func splitSpeechClauses(text string) []string {
	var clauses []string
	var cur []rune
	flush := func() {
		s := bytes.TrimSpace([]byte(string(cur)))
		if len(s) > 0 {
			clauses = append(clauses, string(s))
		}
		cur = cur[:0]
	}
	runes := []rune(text)
	for i, r := range runes {
		cur = append(cur, r)
		isHardBreak := r == '。' || r == '！' || r == '？' || r == '；' || r == '\n' || r == '!' || r == '?' || r == ';'
		if !isHardBreak && r == '.' {
			// Avoid splitting decimal numbers like "2.5" or abbreviations without trailing space/end.
			prevDigit := i > 0 && unicode.IsDigit(runes[i-1])
			nextDigit := i+1 < len(runes) && unicode.IsDigit(runes[i+1])
			if !prevDigit || !nextDigit {
				if i+1 == len(runes) || unicode.IsSpace(runes[i+1]) {
					isHardBreak = true
				}
			}
		}
		// Allow splitting the VERY FIRST clause early on a comma once >= 10 runes exist for ultra-fast TTFA.
		isFirstEarlyComma := len(clauses) == 0 && len(cur) >= 10 && (r == '，' || r == ',')
		if (isHardBreak && len(cur) >= 4) || isFirstEarlyComma {
			flush()
		}
	}
	flush()
	return clauses
}
