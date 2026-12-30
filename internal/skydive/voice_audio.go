package skydive

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"unicode"
)

// IsStills reports whether the current Engine session runs in turn-based stills mode (DirectLink)
// rather than continuous H.264/Opus WebRTC mode.
func (e *Engine) IsStills() bool {
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stills
}

// IsReadingTTS reports whether Skydive is currently reading TTS aloud (or inside its post-TTS echo tail).
func (e *Engine) IsReadingTTS() bool {
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.aloud.deaf()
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
