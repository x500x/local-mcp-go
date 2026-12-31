//go:build windows

package skydive

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	wWinMM = syscall.NewLazyDLL("winmm.dll")

	pWaveInGetNumDevs      = wWinMM.NewProc("waveInGetNumDevs")
	pWaveInOpen            = wWinMM.NewProc("waveInOpen")
	pWaveInPrepareHeader   = wWinMM.NewProc("waveInPrepareHeader")
	pWaveInAddBuffer       = wWinMM.NewProc("waveInAddBuffer")
	pWaveInStart           = wWinMM.NewProc("waveInStart")
	pWaveInReset           = wWinMM.NewProc("waveInReset")
	pWaveInUnprepareHeader = wWinMM.NewProc("waveInUnprepareHeader")
	pWaveInClose           = wWinMM.NewProc("waveInClose")

	pWaveOutGetNumDevs      = wWinMM.NewProc("waveOutGetNumDevs")
	pWaveOutOpen            = wWinMM.NewProc("waveOutOpen")
	pWaveOutPrepareHeader   = wWinMM.NewProc("waveOutPrepareHeader")
	pWaveOutWrite           = wWinMM.NewProc("waveOutWrite")
	pWaveOutReset           = wWinMM.NewProc("waveOutReset")
	pWaveOutUnprepareHeader = wWinMM.NewProc("waveOutUnprepareHeader")
	pWaveOutClose           = wWinMM.NewProc("waveOutClose")

	pCreateEventW        = sdKernel32.NewProc("CreateEventW")
	pSetEvent            = sdKernel32.NewProc("SetEvent")
	pWaitForSingleObject = sdKernel32.NewProc("WaitForSingleObject")
	pCloseHandle         = sdKernel32.NewProc("CloseHandle")
)

const (
	winWaveMapper    uintptr = 0xFFFFFFFF
	winWaveFormatPCM uint16  = 1
	winCallbackEvent uintptr = 0x00050000
	winWhdrDone      uint32  = 0x00000001
	winWhdrPrepared  uint32  = 0x00000002
	winNoWindow      uint32  = 0x08000000

	winMicSampleRate   = 48000
	winMicFrameSamples = 960 // 20ms @ 48 kHz
	winMicFrameBytes   = winMicFrameSamples * 2
	winMicRingCount    = 8
)

type wWaveFormatEx struct {
	WFormatTag      uint16
	NChannels       uint16
	NSamplesPerSec  uint32
	NAvgBytesPerSec uint32
	NBlockAlign     uint16
	WBitsPerSample  uint16
	CbSize          uint16
}

// wWaveHdr matches Win32 WAVEHDR on both 64-bit (48 bytes) and 32-bit (32 bytes) Windows.
type wWaveHdr struct {
	LpData          uintptr
	DwBufferLength  uint32
	DwBytesRecorded uint32
	DwUser          uintptr
	DwFlags         uint32
	DwLoops         uint32
	LpNext          uintptr
	Reserved        uintptr
}

func waveInDeviceCount() int {
	if pWaveInGetNumDevs.Find() != nil {
		return 0
	}
	r, _, _ := pWaveInGetNumDevs.Call()
	return int(uint32(r))
}

func (h *winHost) permissionWin(p Permission) Grant {
	if p == Microphone {
		mh := inspectHostMicHealth()
		if mh.DeviceCount <= 0 || !mh.PrivacyAllowed {
			return Denied
		}
		return Granted
	}
	return Granted
}

func (h *winHost) startWinMic() error {
	h.stopWinMic()
	mh := inspectHostMicHealth()
	if mh.DeviceCount <= 0 {
		return errors.New("no audio recording device (microphone) detected on Windows")
	}
	if !mh.PrivacyAllowed {
		return errors.New("Windows microphone privacy permission is denied (Settings -> Privacy & security -> Microphone)")
	}
	if mh.Supported && (mh.EndpointMuted || mh.EndpointVolume < 0.05) {
		if after, uerr := unmuteHostMicrophone(); uerr != nil && after.EndpointMuted {
			return uerr
		}
	}

	ev, _, err := pCreateEventW.Call(0, 0, 0, 0)
	if ev == 0 {
		return fmt.Errorf("CreateEventW failed: %v", err)
	}

	_, prefDevID, _ := listWaveInDevices()
	tryDevs := []uintptr{prefDevID}
	if prefDevID != winWaveMapper {
		tryDevs = append(tryDevs, winWaveMapper)
	}

	var hwi uintptr
	var openedCh uint16
	var lastMMR uintptr
	for _, devID := range tryDevs {
		for _, ch := range []uint16{2, 1} {
			blockAlign := ch * 2
			wfx := wWaveFormatEx{
				WFormatTag:      winWaveFormatPCM,
				NChannels:       ch,
				NSamplesPerSec:  winMicSampleRate,
				NAvgBytesPerSec: winMicSampleRate * uint32(blockAlign),
				NBlockAlign:     blockAlign,
				WBitsPerSample:  16,
				CbSize:          0,
			}
			mmr, _, _ := pWaveInOpen.Call(
				uintptr(unsafe.Pointer(&hwi)),
				devID,
				uintptr(unsafe.Pointer(&wfx)),
				ev,
				0,
				winCallbackEvent,
			)
			if mmr == 0 && hwi != 0 {
				openedCh = ch
				break
			}
			lastMMR = mmr
			hwi = 0
		}
		if hwi != 0 {
			break
		}
	}
	if hwi == 0 {
		_, _, _ = pCloseHandle.Call(ev)
		return fmt.Errorf("waveInOpen failed (MMRESULT=%d); check Windows microphone privacy permissions", lastMMR)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	h.micMu.Lock()
	h.micCancel = cancel
	h.micDone = done
	h.micEvent = ev
	h.micMu.Unlock()

	go h.winMicCaptureLoop(ctx, done, hwi, ev, openedCh)
	return nil
}

func (h *winHost) stopWinMic() {
	h.micMu.Lock()
	cancel := h.micCancel
	done := h.micDone
	ev := h.micEvent
	h.micCancel = nil
	h.micDone = nil
	h.micEvent = 0
	h.micMu.Unlock()

	if cancel != nil {
		cancel()
		if ev != 0 {
			_, _, _ = pSetEvent.Call(ev)
		}
		if done != nil {
			<-done
		}
	}
}

func (h *winHost) winMicCaptureLoop(ctx context.Context, done chan struct{}, hwi, ev uintptr, channels uint16) {
	defer close(done)
	defer pCloseHandle.Call(ev)

	if channels < 1 {
		channels = 1
	}
	frameBytes := uint32(winMicFrameBytes) * uint32(channels)
	bufs := make([][]byte, winMicRingCount)
	hdrs := make([]wWaveHdr, winMicRingCount)
	hdrSize := uintptr(unsafe.Sizeof(hdrs[0]))

	cleanupWaveIn := func() {
		_, _, _ = pWaveInReset.Call(hwi)
		for i := range hdrs {
			if hdrs[i].DwFlags&winWhdrPrepared != 0 {
				_, _, _ = pWaveInUnprepareHeader.Call(hwi, uintptr(unsafe.Pointer(&hdrs[i])), hdrSize)
			}
		}
		_, _, _ = pWaveInClose.Call(hwi)
		runtime.KeepAlive(bufs)
		runtime.KeepAlive(hdrs)
	}
	defer cleanupWaveIn()

	for i := 0; i < winMicRingCount; i++ {
		bufs[i] = make([]byte, frameBytes)
		hdrs[i] = wWaveHdr{
			LpData:         uintptr(unsafe.Pointer(&bufs[i][0])),
			DwBufferLength: frameBytes,
		}
		if mmr, _, _ := pWaveInPrepareHeader.Call(hwi, uintptr(unsafe.Pointer(&hdrs[i])), hdrSize); mmr != 0 {
			if h.eng != nil {
				go h.eng.Failed(2, fmt.Sprintf("waveInPrepareHeader failed (%d)", mmr))
			}
			return
		}
		if mmr, _, _ := pWaveInAddBuffer.Call(hwi, uintptr(unsafe.Pointer(&hdrs[i])), hdrSize); mmr != 0 {
			if h.eng != nil {
				go h.eng.Failed(2, fmt.Sprintf("waveInAddBuffer failed (%d)", mmr))
			}
			return
		}
	}

	if mmr, _, _ := pWaveInStart.Call(hwi); mmr != 0 {
		if h.eng != nil {
			go h.eng.Failed(2, fmt.Sprintf("waveInStart failed (%d)", mmr))
		}
		return
	}

	// Lazy FFmpeg libopus encoder used only when Engine is in WebRTC (!IsStills) mode.
	var opusIn io.WriteCloser
	var opusCmd *exec.Cmd
	stopOpusEnc := func() {
		if opusIn != nil {
			_ = opusIn.Close()
			opusIn = nil
		}
		if opusCmd != nil && opusCmd.Process != nil {
			_ = opusCmd.Process.Kill()
			_ = opusCmd.Wait()
			opusCmd = nil
		}
	}
	defer stopOpusEnc()

	ensureOpusEncoder := func() io.WriteCloser {
		if opusIn != nil {
			return opusIn
		}
		ffmpegPath, err := exec.LookPath("ffmpeg")
		if err != nil {
			return nil
		}
		cmd := exec.CommandContext(ctx, ffmpegPath,
			"-loglevel", "error",
			"-fflags", "nobuffer",
			"-flags", "low_delay",
			"-f", "s16le",
			"-ar", "48000",
			"-ac", "1",
			"-i", "pipe:0",
			"-c:a", "libopus",
			"-b:a", "32k",
			"-vbr", "on",
			"-application", "voip",
			"-frame_duration", "20",
			"-page_duration", "20000",
			"-flush_packets", "1",
			"-f", "ogg",
			"pipe:1",
		)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: winNoWindow}
		inPipe, ierr := cmd.StdinPipe()
		outPipe, oerr := cmd.StdoutPipe()
		if ierr != nil || oerr != nil || cmd.Start() != nil {
			return nil
		}
		opusCmd = cmd
		opusIn = inPipe
		go func() {
			_ = readOggOpusPackets(outPipe, func(pkt []byte) {
				if ctx.Err() == nil && h.eng != nil {
					h.eng.Sound(pkt, time.Now())
				}
			})
		}()
		return opusIn
	}

	nextIdx := 0
	for ctx.Err() == nil {
		_, _, _ = pWaitForSingleObject.Call(ev, 20)
		if ctx.Err() != nil {
			return
		}
		for checked := 0; checked < winMicRingCount; checked++ {
			hdr := &hdrs[nextIdx]
			if hdr.DwFlags&winWhdrDone == 0 {
				break
			}
			nBytes := int(hdr.DwBytesRecorded)
			if nBytes > 0 && nBytes <= len(bufs[nextIdx]) {
				pcm48k := bytes.Clone(bufs[nextIdx][:nBytes])
				if channels == 2 {
					pcm48k = downmixStereoS16LEPhaseSafe(pcm48k)
				}
				at := time.Now()
				if h.eng != nil {
					stills := h.eng.IsStills()
					pcm16k := downsample48kTo16kS16LE(pcm48k)
					rms, out16k, rtcFrames := h.eng.AudioGuard.ObserveMicFrame(pcm48k, pcm16k, h.eng.IsReadingTTS(), stills)
					h.eng.Loud(rms)
					if stills {
						if len(out16k) > 0 {
							h.eng.Sound(out16k, at)
						}
					} else if w := ensureOpusEncoder(); w != nil {
						for _, fr := range rtcFrames {
							if len(fr) > 0 {
								_, _ = w.Write(fr)
							}
						}
					}
				}
			}
			hdr.DwBytesRecorded = 0
			hdr.DwFlags &^= winWhdrDone
			if ctx.Err() == nil {
				_, _, _ = pWaveInAddBuffer.Call(hwi, uintptr(unsafe.Pointer(hdr)), hdrSize)
			}
			nextIdx = (nextIdx + 1) % winMicRingCount
		}
	}
}

// Persistent warm PowerShell System.Speech synthesizer worker so turn-by-turn TTS starts in ~35ms.
type winTTSDaemon struct {
	mu     sync.Mutex
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
}

var sharedWinTTS winTTSDaemon

const psTTSWorkerScript = `
[Console]::InputEncoding = [System.Text.Encoding]::UTF8
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
Add-Type -AssemblyName System.Speech
$synth = New-Object System.Speech.Synthesis.SpeechSynthesizer
$voices = @($synth.GetInstalledVoices() | Where-Object { $_.Enabled } | ForEach-Object { $_.VoiceInfo })
$zhVoice = ($voices | Where-Object { $_.Name -match 'Xiaoxiao|Yunxi|Xiaoyi|Huihui' -or $_.Culture.Name -like 'zh*' } | Select-Object -First 1)
$enVoice = ($voices | Where-Object { $_.Name -match 'Ava|Aria|Jenny|Andrew|Zira' -or $_.Culture.Name -like 'en*' } | Select-Object -First 1)

while ($null -ne ($line = [Console]::In.ReadLine())) {
  if ($line -eq '') { continue }
  try {
    $parts = $line.Split('|', 2)
    $lang = $parts[0]
    $txt = [System.Text.Encoding]::UTF8.GetString([System.Convert]::FromBase64String($parts[1]))
    if ($lang -eq 'zh' -and $null -ne $zhVoice) {
      $synth.SelectVoice($zhVoice.Name)
    } elseif ($lang -eq 'en' -and $null -ne $enVoice) {
      $synth.SelectVoice($enVoice.Name)
    }
    $ms = New-Object System.IO.MemoryStream
    $synth.SetOutputToWaveStream($ms)
    $synth.Speak($txt)
    $synth.SetOutputToNull()
    $b64 = [System.Convert]::ToBase64String($ms.ToArray())
    $ms.Dispose()
    [Console]::Out.WriteLine('OK:' + $b64)
    [Console]::Out.Flush()
  } catch {
    $msg = ($_.Exception.Message -replace '[\r\n]+', ' ')
    [Console]::Out.WriteLine('ERR:' + $msg)
    [Console]::Out.Flush()
  }
}
`

func (d *winTTSDaemon) ensureStartedLocked() error {
	if d.cmd != nil && d.stdin != nil && d.stdout != nil {
		return nil
	}
	ps, err := exec.LookPath("powershell.exe")
	if err != nil {
		return err
	}
	cmd := exec.Command(ps, "-NoProfile", "-NonInteractive", "-Command", psTTSWorkerScript)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: winNoWindow}
	inPipe, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	outPipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	d.cmd = cmd
	d.stdin = inPipe
	d.stdout = bufio.NewReaderSize(outPipe, 512*1024)
	return nil
}

func (d *winTTSDaemon) resetLocked() {
	if d.stdin != nil {
		_ = d.stdin.Close()
		d.stdin = nil
	}
	if d.cmd != nil && d.cmd.Process != nil {
		_ = d.cmd.Process.Kill()
		_ = d.cmd.Wait()
	}
	d.cmd = nil
	d.stdout = nil
}

func prewarmHostTTS() {
	sharedWinTTS.mu.Lock()
	defer sharedWinTTS.mu.Unlock()
	_ = sharedWinTTS.ensureStartedLocked()
}

func closeHostTTS() {
	sharedWinTTS.mu.Lock()
	defer sharedWinTTS.mu.Unlock()
	sharedWinTTS.resetLocked()
}

func (d *winTTSDaemon) synthesize(ctx context.Context, text string) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if err := d.ensureStartedLocked(); err != nil {
		return nil, err
	}
	resetLocked := d.resetLocked

	lang := "en"
	if containsCJK(text) {
		lang = "zh"
	}
	reqLine := lang + "|" + base64.StdEncoding.EncodeToString([]byte(text)) + "\n"

	type res struct {
		line string
		err  error
	}
	ch := make(chan res, 1)
	if _, err := io.WriteString(d.stdin, reqLine); err != nil {
		resetLocked()
		return nil, err
	}
	rd := d.stdout
	go func() {
		line, rerr := rd.ReadString('\n')
		ch <- res{line: strings.TrimSpace(line), err: rerr}
	}()

	select {
	case <-ctx.Done():
		resetLocked()
		return nil, ctx.Err()
	case <-time.After(12 * time.Second):
		resetLocked()
		return nil, errors.New("Windows TTS synthesis timed out")
	case r := <-ch:
		if r.err != nil {
			resetLocked()
			return nil, r.err
		}
		if errMsg, ok := strings.CutPrefix(r.line, "ERR:"); ok {
			return nil, errors.New(errMsg)
		}
		b64, ok := strings.CutPrefix(r.line, "OK:")
		if !ok {
			return nil, errors.New("unexpected TTS worker response")
		}
		return base64.StdEncoding.DecodeString(b64)
	}
}

// speakWin starts reading text asynchronously so Engine.reader is released immediately for <5ms barge-in,
// feeding real-time playback RMS to Engine.Played(rms) and Engine.Spoken(n) upon natural completion.
// Multi-clause replies synthesize clause #1 immediately (~45ms TTFA) while pipelining subsequent clauses
// into a single open WinMM waveOut ring buffer with zero inter-sentence gap.
func (h *winHost) speakWin(n int, text string) error {
	h.hushWin()
	text = strings.TrimSpace(text)
	if text == "" {
		if h.eng != nil {
			go h.eng.Spoken(n)
		}
		return nil
	}
	if _, err := exec.LookPath("powershell.exe"); err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(context.Background())
	h.ttsMu.Lock()
	h.ttsGen++
	gen := h.ttsGen
	h.ttsCancel = cancel
	h.ttsMu.Unlock()

	clauses := splitSpeechClauses(text)
	if len(clauses) <= 1 {
		go func() {
			wav, err := sharedWinTTS.synthesize(ctx, text)
			if ctx.Err() != nil {
				return // hushed before playback started: report nothing per Host.Speak contract
			}
			if err != nil {
				if h.eng != nil {
					h.eng.Spoken(n)
				}
				return
			}
			completed := h.playWAVWithRMS(ctx, gen, wav)
			if completed && ctx.Err() == nil && h.eng != nil {
				h.eng.Spoken(n)
			}
		}()
		return nil
	}

	go func() {
		wavCh := make(chan []byte, 2)
		go func() {
			defer close(wavCh)
			for _, cl := range clauses {
				if ctx.Err() != nil {
					return
				}
				wav, err := sharedWinTTS.synthesize(ctx, cl)
				if ctx.Err() != nil {
					return
				}
				if err != nil || len(wav) == 0 {
					continue
				}
				select {
				case wavCh <- wav:
				case <-ctx.Done():
					return
				}
			}
		}()
		completed := h.playWAVStreamWithRMS(ctx, gen, wavCh)
		if completed && ctx.Err() == nil && h.eng != nil {
			h.eng.Spoken(n)
		}
	}()
	return nil
}

func (h *winHost) hushWin() {
	h.ttsMu.Lock()
	cancel := h.ttsCancel
	hwo := h.ttsHWO
	ev := h.ttsEvent
	h.ttsCancel = nil
	h.ttsMu.Unlock()

	if cancel != nil {
		cancel()
	}
	if hwo != 0 {
		_, _, _ = pWaveOutReset.Call(hwo)
	}
	if ev != 0 {
		_, _, _ = pSetEvent.Call(ev)
	}
	h.flushStreamPCMWin()
}

func (h *winHost) playWAVStreamWithRMS(ctx context.Context, gen uint64, wavCh <-chan []byte) bool {
	var firstWAV []byte
	select {
	case <-ctx.Done():
		return false
	case w, ok := <-wavCh:
		if !ok || len(w) == 0 {
			return ctx.Err() == nil
		}
		firstWAV = w
	}

	firstPCM, sampleRate, channels, bitsPerSample, err := parseWAVPCM16(firstWAV)
	if err != nil || len(firstPCM) == 0 || sampleRate <= 0 || channels <= 0 || bitsPerSample != 16 {
		return true
	}

	ev, _, _ := pCreateEventW.Call(0, 0, 0, 0)
	if ev == 0 {
		return true
	}
	defer pCloseHandle.Call(ev)

	blockAlign := uint16(channels * 2)
	wfx := wWaveFormatEx{
		WFormatTag:      winWaveFormatPCM,
		NChannels:       uint16(channels),
		NSamplesPerSec:  uint32(sampleRate),
		NAvgBytesPerSec: uint32(sampleRate) * uint32(blockAlign),
		NBlockAlign:     blockAlign,
		WBitsPerSample:  16,
	}

	var hwo uintptr
	mmr, _, _ := pWaveOutOpen.Call(
		uintptr(unsafe.Pointer(&hwo)),
		winWaveMapper,
		uintptr(unsafe.Pointer(&wfx)),
		ev,
		0,
		winCallbackEvent,
	)
	if mmr != 0 || hwo == 0 {
		return true
	}

	h.ttsMu.Lock()
	if h.ttsGen != gen || ctx.Err() != nil {
		h.ttsMu.Unlock()
		_, _, _ = pWaveOutClose.Call(hwo)
		return false
	}
	h.ttsHWO = hwo
	h.ttsEvent = ev
	h.ttsMu.Unlock()

	chunkBytes := (sampleRate * int(blockAlign) * 30) / 1000
	if rem := chunkBytes % int(blockAlign); rem != 0 {
		chunkBytes += int(blockAlign) - rem
	}
	if chunkBytes < int(blockAlign)*64 {
		chunkBytes = int(blockAlign) * 64
	}

	const outSlots = 8
	slotBufs := make([][]byte, outSlots)
	slotHdrs := make([]wWaveHdr, outSlots)
	slotBusy := make([]bool, outSlots)
	hdrSize := uintptr(unsafe.Sizeof(slotHdrs[0]))
	for i := 0; i < outSlots; i++ {
		slotBufs[i] = make([]byte, chunkBytes)
	}

	defer func() {
		h.ttsMu.Lock()
		if h.ttsHWO == hwo {
			h.ttsHWO = 0
			h.ttsEvent = 0
		}
		h.ttsMu.Unlock()
		_, _, _ = pWaveOutReset.Call(hwo)
		for i := range slotHdrs {
			if slotHdrs[i].DwFlags&winWhdrPrepared != 0 {
				_, _, _ = pWaveOutUnprepareHeader.Call(hwo, uintptr(unsafe.Pointer(&slotHdrs[i])), hdrSize)
			}
		}
		_, _, _ = pWaveOutClose.Call(hwo)
		runtime.KeepAlive(slotBufs)
		runtime.KeepAlive(slotHdrs)
	}()

	var fifo bytes.Buffer
	_, _ = fifo.Write(firstPCM)
	chClosed := false
	inFlight := 0

	pullPendingWAVs := func(block bool) {
		for !chClosed && ctx.Err() == nil {
			if block {
				select {
				case <-ctx.Done():
					return
				case w, ok := <-wavCh:
					block = false
					if !ok {
						chClosed = true
						return
					}
					if pcm, sr, ch, bps, perr := parseWAVPCM16(w); perr == nil && len(pcm) > 0 && bps == 16 {
						if ch != channels && ch == 1 && channels == 2 {
							// Keep simple channel match; SAPI worker reuses identical voice format.
						} else if sr != sampleRate && ch == 1 && channels == 1 {
							pcm = resamplePCM16Mono(pcm, sr, sampleRate)
						}
						_, _ = fifo.Write(pcm)
					}
				}
			} else {
				select {
				case w, ok := <-wavCh:
					if !ok {
						chClosed = true
						return
					}
					if pcm, sr, ch, bps, perr := parseWAVPCM16(w); perr == nil && len(pcm) > 0 && bps == 16 {
						if sr != sampleRate && ch == 1 && channels == 1 {
							pcm = resamplePCM16Mono(pcm, sr, sampleRate)
						}
						_, _ = fifo.Write(pcm)
					}
				default:
					return
				}
			}
		}
	}

	for ctx.Err() == nil {
		pullPendingWAVs(false)
		for i := 0; i < outSlots; i++ {
			if slotBusy[i] && (slotHdrs[i].DwFlags&winWhdrDone != 0) {
				_, _, _ = pWaveOutUnprepareHeader.Call(hwo, uintptr(unsafe.Pointer(&slotHdrs[i])), hdrSize)
				slotHdrs[i] = wWaveHdr{}
				slotBusy[i] = false
				inFlight--
			}
		}
		progressed := false
		for i := 0; i < outSlots && fifo.Len() >= int(blockAlign) && ctx.Err() == nil; i++ {
			if slotBusy[i] {
				continue
			}
			take := min(chunkBytes, (fifo.Len()/int(blockAlign))*int(blockAlign))
			if take <= 0 {
				break
			}
			nRead, _ := fifo.Read(slotBufs[i][:take])
			if nRead <= 0 {
				break
			}
			slice := slotBufs[i][:nRead]
			slotHdrs[i] = wWaveHdr{
				LpData:         uintptr(unsafe.Pointer(&slotBufs[i][0])),
				DwBufferLength: uint32(nRead),
			}
			if mmr, _, _ := pWaveOutPrepareHeader.Call(hwo, uintptr(unsafe.Pointer(&slotHdrs[i])), hdrSize); mmr != 0 {
				return false
			}
			if mmr, _, _ := pWaveOutWrite.Call(hwo, uintptr(unsafe.Pointer(&slotHdrs[i])), hdrSize); mmr != 0 {
				_, _, _ = pWaveOutUnprepareHeader.Call(hwo, uintptr(unsafe.Pointer(&slotHdrs[i])), hdrSize)
				slotHdrs[i] = wWaveHdr{}
				return false
			}
			slotBusy[i] = true
			inFlight++
			progressed = true
			if h.eng != nil {
				h.eng.Played(pcm16RMS(slice))
			}
		}
		if fifo.Len() < int(blockAlign) && inFlight == 0 {
			if chClosed {
				break
			}
			pullPendingWAVs(true)
			continue
		}
		if !progressed || inFlight == outSlots || fifo.Len() < int(blockAlign) {
			_, _, _ = pWaitForSingleObject.Call(ev, 30)
		}
	}
	return ctx.Err() == nil
}

// winStreamPlayer maintains an open low-latency 16-slot WinMM waveOut streaming ring buffer
// for full-duplex Gemini Live / OpenAI Realtime 24 kHz s16le PCM audio deltas (<20ms TTFA, <3ms barge-in reset).
type winStreamPlayer struct {
	eng        *Engine
	sampleRate int
	channels   int
	blockAlign int

	mu       sync.Mutex
	fifo     bytes.Buffer
	wakeCh   chan struct{}
	flushGen uint64
	hwo      uintptr
	ev       uintptr
	closed   bool
	doneCh   chan struct{}
}

func waveOutDeviceCount() int {
	if pWaveOutGetNumDevs.Find() != nil {
		return 0
	}
	r, _, _ := pWaveOutGetNumDevs.Call()
	return int(uint32(r))
}

func (h *winHost) playStreamPCMWin(pcm []byte, sampleRate, channels int) error {
	if len(pcm) == 0 {
		return nil
	}
	if sampleRate <= 0 {
		sampleRate = 24000
	}
	if channels <= 0 {
		channels = 1
	}

	h.streamMu.Lock()
	sp := h.streamOut
	if sp != nil {
		sp.mu.Lock()
		dead := sp.closed || sp.sampleRate != sampleRate || sp.channels != channels
		sp.mu.Unlock()
		if dead {
			sp.close()
			sp = nil
			h.streamOut = nil
		}
	}
	if sp == nil {
		var err error
		sp, err = newWinStreamPlayer(h.eng, sampleRate, channels)
		if err != nil {
			h.streamMu.Unlock()
			return err
		}
		h.streamOut = sp
	}
	h.streamMu.Unlock()

	sp.enqueue(pcm)
	return nil
}

func (h *winHost) flushStreamPCMWin() {
	h.streamMu.Lock()
	sp := h.streamOut
	h.streamMu.Unlock()
	if sp != nil {
		sp.flush()
	}
}

func newWinStreamPlayer(eng *Engine, sampleRate, channels int) (*winStreamPlayer, error) {
	if waveOutDeviceCount() <= 0 {
		return nil, errors.New("no audio output device detected on Windows")
	}
	ev, _, _ := pCreateEventW.Call(0, 0, 0, 0)
	if ev == 0 {
		return nil, errors.New("CreateEventW failed for streaming waveOut")
	}
	blockAlign := uint16(channels * 2)
	wfx := wWaveFormatEx{
		WFormatTag:      winWaveFormatPCM,
		NChannels:       uint16(channels),
		NSamplesPerSec:  uint32(sampleRate),
		NAvgBytesPerSec: uint32(sampleRate) * uint32(blockAlign),
		NBlockAlign:     blockAlign,
		WBitsPerSample:  16,
	}
	var hwo uintptr
	mmr, _, _ := pWaveOutOpen.Call(
		uintptr(unsafe.Pointer(&hwo)),
		winWaveMapper,
		uintptr(unsafe.Pointer(&wfx)),
		ev,
		0,
		winCallbackEvent,
	)
	if mmr != 0 || hwo == 0 {
		_, _, _ = pCloseHandle.Call(ev)
		return nil, fmt.Errorf("waveOutOpen failed (%d Hz, %d ch): mmr=%d", sampleRate, channels, mmr)
	}
	sp := &winStreamPlayer{
		eng:        eng,
		sampleRate: sampleRate,
		channels:   channels,
		blockAlign: int(blockAlign),
		wakeCh:     make(chan struct{}, 1),
		hwo:        hwo,
		ev:         ev,
		doneCh:     make(chan struct{}),
	}
	go sp.loop()
	return sp, nil
}

func (sp *winStreamPlayer) enqueue(pcm []byte) {
	sp.mu.Lock()
	if sp.closed {
		sp.mu.Unlock()
		return
	}
	_, _ = sp.fifo.Write(pcm)
	ev := sp.ev
	sp.mu.Unlock()

	select {
	case sp.wakeCh <- struct{}{}:
	default:
	}
	if ev != 0 {
		_, _, _ = pSetEvent.Call(ev)
	}
}

func (sp *winStreamPlayer) flush() {
	sp.mu.Lock()
	if sp.closed {
		sp.mu.Unlock()
		return
	}
	sp.flushGen++
	sp.fifo.Reset()
	hwo := sp.hwo
	ev := sp.ev
	sp.mu.Unlock()

	if hwo != 0 {
		_, _, _ = pWaveOutReset.Call(hwo)
	}
	select {
	case sp.wakeCh <- struct{}{}:
	default:
	}
	if ev != 0 {
		_, _, _ = pSetEvent.Call(ev)
	}
}

func (sp *winStreamPlayer) close() {
	sp.mu.Lock()
	if sp.closed {
		done := sp.doneCh
		sp.mu.Unlock()
		<-done
		return
	}
	sp.closed = true
	sp.fifo.Reset()
	hwo := sp.hwo
	ev := sp.ev
	done := sp.doneCh
	sp.mu.Unlock()

	if hwo != 0 {
		_, _, _ = pWaveOutReset.Call(hwo)
	}
	select {
	case sp.wakeCh <- struct{}{}:
	default:
	}
	if ev != 0 {
		_, _, _ = pSetEvent.Call(ev)
	}
	<-done
}

func (sp *winStreamPlayer) loop() {
	defer close(sp.doneCh)

	// 20ms low-latency ring slot granularity (960 bytes @ 24 kHz mono s16le).
	chunkBytes := (sp.sampleRate * sp.blockAlign * 20) / 1000
	if rem := chunkBytes % sp.blockAlign; rem != 0 {
		chunkBytes += sp.blockAlign - rem
	}
	if chunkBytes < sp.blockAlign*64 {
		chunkBytes = sp.blockAlign * 64
	}

	const streamSlots = 16
	slotBufs := make([][]byte, streamSlots)
	slotHdrs := make([]wWaveHdr, streamSlots)
	slotBusy := make([]bool, streamSlots)
	hdrSize := uintptr(unsafe.Sizeof(slotHdrs[0]))
	for i := 0; i < streamSlots; i++ {
		slotBufs[i] = make([]byte, chunkBytes)
	}

	defer func() {
		sp.mu.Lock()
		sp.closed = true
		hwo := sp.hwo
		ev := sp.ev
		sp.hwo = 0
		sp.ev = 0
		sp.mu.Unlock()

		if hwo != 0 {
			_, _, _ = pWaveOutReset.Call(hwo)
			for i := range slotHdrs {
				if slotHdrs[i].DwFlags&winWhdrPrepared != 0 {
					_, _, _ = pWaveOutUnprepareHeader.Call(hwo, uintptr(unsafe.Pointer(&slotHdrs[i])), hdrSize)
				}
			}
			_, _, _ = pWaveOutClose.Call(hwo)
		}
		if ev != 0 {
			_, _, _ = pCloseHandle.Call(ev)
		}
		runtime.KeepAlive(slotBufs)
		runtime.KeepAlive(slotHdrs)
	}()

	var seenGen uint64
	inFlight := 0
	wasPlaying := false

	for {
		sp.mu.Lock()
		if sp.closed {
			sp.mu.Unlock()
			return
		}
		curGen := sp.flushGen
		hwo := sp.hwo
		ev := sp.ev
		sp.mu.Unlock()

		if curGen != seenGen {
			seenGen = curGen
			_, _, _ = pWaveOutReset.Call(hwo)
			for i := 0; i < streamSlots; i++ {
				if slotBusy[i] {
					if slotHdrs[i].DwFlags&winWhdrPrepared != 0 {
						_, _, _ = pWaveOutUnprepareHeader.Call(hwo, uintptr(unsafe.Pointer(&slotHdrs[i])), hdrSize)
					}
					slotHdrs[i] = wWaveHdr{}
					slotBusy[i] = false
				}
			}
			inFlight = 0
			wasPlaying = false
		}

		for i := 0; i < streamSlots; i++ {
			if slotBusy[i] && (slotHdrs[i].DwFlags&winWhdrDone != 0) {
				_, _, _ = pWaveOutUnprepareHeader.Call(hwo, uintptr(unsafe.Pointer(&slotHdrs[i])), hdrSize)
				slotHdrs[i] = wWaveHdr{}
				slotBusy[i] = false
				inFlight--
			}
		}

		progressed := false
		for i := 0; i < streamSlots; i++ {
			if slotBusy[i] {
				continue
			}
			sp.mu.Lock()
			if sp.closed || sp.flushGen != seenGen || sp.fifo.Len() < sp.blockAlign {
				sp.mu.Unlock()
				break
			}
			take := min(chunkBytes, (sp.fifo.Len()/sp.blockAlign)*sp.blockAlign)
			nRead, _ := sp.fifo.Read(slotBufs[i][:take])
			sp.mu.Unlock()
			if nRead <= 0 {
				break
			}

			slice := slotBufs[i][:nRead]
			slotHdrs[i] = wWaveHdr{
				LpData:         uintptr(unsafe.Pointer(&slotBufs[i][0])),
				DwBufferLength: uint32(nRead),
			}
			if mmr, _, _ := pWaveOutPrepareHeader.Call(hwo, uintptr(unsafe.Pointer(&slotHdrs[i])), hdrSize); mmr != 0 {
				slotHdrs[i] = wWaveHdr{}
				break
			}
			if mmr, _, _ := pWaveOutWrite.Call(hwo, uintptr(unsafe.Pointer(&slotHdrs[i])), hdrSize); mmr != 0 {
				_, _, _ = pWaveOutUnprepareHeader.Call(hwo, uintptr(unsafe.Pointer(&slotHdrs[i])), hdrSize)
				slotHdrs[i] = wWaveHdr{}
				break
			}
			slotBusy[i] = true
			inFlight++
			wasPlaying = true
			progressed = true
			if sp.eng != nil {
				sp.eng.StreamPlayed(pcm16RMS(slice))
			}
		}

		sp.mu.Lock()
		remBytes := sp.fifo.Len()
		closedNow := sp.closed
		genChanged := sp.flushGen != seenGen
		sp.mu.Unlock()
		if closedNow {
			return
		}
		if genChanged {
			continue
		}

		if inFlight == 0 && remBytes < sp.blockAlign {
			if wasPlaying {
				wasPlaying = false
				if sp.eng != nil {
					go sp.eng.StreamDrained()
				}
			}
			// Release hardware audio endpoint automatically after 15s of inactivity.
			idleTimer := time.NewTimer(15 * time.Second)
			select {
			case <-sp.wakeCh:
				idleTimer.Stop()
			case <-idleTimer.C:
				sp.mu.Lock()
				if sp.fifo.Len() < sp.blockAlign {
					sp.closed = true
					sp.mu.Unlock()
					return
				}
				sp.mu.Unlock()
			}
			continue
		}

		if !progressed || inFlight == streamSlots || remBytes < sp.blockAlign {
			_, _, _ = pWaitForSingleObject.Call(ev, 20)
		}
	}
}

func (h *winHost) playWAVWithRMS(ctx context.Context, gen uint64, wav []byte) bool {
	pcm, sampleRate, channels, bitsPerSample, err := parseWAVPCM16(wav)
	if err != nil || len(pcm) == 0 || sampleRate <= 0 || channels <= 0 || bitsPerSample != 16 {
		return true
	}

	ev, _, _ := pCreateEventW.Call(0, 0, 0, 0)
	if ev == 0 {
		return true
	}
	defer pCloseHandle.Call(ev)

	blockAlign := uint16(channels * 2)
	wfx := wWaveFormatEx{
		WFormatTag:      winWaveFormatPCM,
		NChannels:       uint16(channels),
		NSamplesPerSec:  uint32(sampleRate),
		NAvgBytesPerSec: uint32(sampleRate) * uint32(blockAlign),
		NBlockAlign:     blockAlign,
		WBitsPerSample:  16,
	}

	var hwo uintptr
	mmr, _, _ := pWaveOutOpen.Call(
		uintptr(unsafe.Pointer(&hwo)),
		winWaveMapper,
		uintptr(unsafe.Pointer(&wfx)),
		ev,
		0,
		winCallbackEvent,
	)
	if mmr != 0 || hwo == 0 {
		return true
	}

	h.ttsMu.Lock()
	if h.ttsGen != gen || ctx.Err() != nil {
		h.ttsMu.Unlock()
		_, _, _ = pWaveOutClose.Call(hwo)
		return false
	}
	h.ttsHWO = hwo
	h.ttsEvent = ev
	h.ttsMu.Unlock()

	// 40ms chunk size aligned to blockAlign
	chunkBytes := (sampleRate * int(blockAlign) * 40) / 1000
	if rem := chunkBytes % int(blockAlign); rem != 0 {
		chunkBytes += int(blockAlign) - rem
	}
	if chunkBytes < int(blockAlign)*64 {
		chunkBytes = int(blockAlign) * 64
	}

	const outSlots = 4
	slotBufs := make([][]byte, outSlots)
	slotHdrs := make([]wWaveHdr, outSlots)
	slotBusy := make([]bool, outSlots)
	hdrSize := uintptr(unsafe.Sizeof(slotHdrs[0]))
	for i := 0; i < outSlots; i++ {
		slotBufs[i] = make([]byte, chunkBytes)
	}

	defer func() {
		h.ttsMu.Lock()
		if h.ttsHWO == hwo {
			h.ttsHWO = 0
			h.ttsEvent = 0
		}
		h.ttsMu.Unlock()
		_, _, _ = pWaveOutReset.Call(hwo)
		for i := range slotHdrs {
			if slotHdrs[i].DwFlags&winWhdrPrepared != 0 {
				_, _, _ = pWaveOutUnprepareHeader.Call(hwo, uintptr(unsafe.Pointer(&slotHdrs[i])), hdrSize)
			}
		}
		_, _, _ = pWaveOutClose.Call(hwo)
		runtime.KeepAlive(slotBufs)
		runtime.KeepAlive(slotHdrs)
	}()

	offset := 0
	inFlight := 0
	for ctx.Err() == nil && (offset < len(pcm) || inFlight > 0) {
		// Reclaim completed output slots
		for i := 0; i < outSlots; i++ {
			if slotBusy[i] && (slotHdrs[i].DwFlags&winWhdrDone != 0) {
				_, _, _ = pWaveOutUnprepareHeader.Call(hwo, uintptr(unsafe.Pointer(&slotHdrs[i])), hdrSize)
				slotHdrs[i] = wWaveHdr{}
				slotBusy[i] = false
				inFlight--
			}
		}
		// Fill free slots while PCM remains
		progressed := false
		for i := 0; i < outSlots && offset < len(pcm) && ctx.Err() == nil; i++ {
			if slotBusy[i] {
				continue
			}
			end := min(offset+chunkBytes, len(pcm))
			slice := pcm[offset:end]
			copy(slotBufs[i], slice)
			slotHdrs[i] = wWaveHdr{
				LpData:         uintptr(unsafe.Pointer(&slotBufs[i][0])),
				DwBufferLength: uint32(len(slice)),
			}
			if mmr, _, _ := pWaveOutPrepareHeader.Call(hwo, uintptr(unsafe.Pointer(&slotHdrs[i])), hdrSize); mmr != 0 {
				return false
			}
			if mmr, _, _ := pWaveOutWrite.Call(hwo, uintptr(unsafe.Pointer(&slotHdrs[i])), hdrSize); mmr != 0 {
				_, _, _ = pWaveOutUnprepareHeader.Call(hwo, uintptr(unsafe.Pointer(&slotHdrs[i])), hdrSize)
				slotHdrs[i] = wWaveHdr{}
				return false
			}
			slotBusy[i] = true
			inFlight++
			offset = end
			progressed = true
			if h.eng != nil {
				h.eng.Played(pcm16RMS(slice))
			}
		}
		if offset >= len(pcm) && inFlight == 0 {
			break
		}
		if !progressed || inFlight == outSlots || offset >= len(pcm) {
			_, _, _ = pWaitForSingleObject.Call(ev, 45)
		}
	}
	return ctx.Err() == nil
}

// localOfflineTranscribeWAV transcribes a 16 kHz PCM WAV using built-in Sherpa-ONNX neural models first
// (or legacy Windows System.Speech.Recognition only as a last-resort fallback).
func localOfflineTranscribeWAV(ctx context.Context, wav []byte, language string) (string, error) {
	if IsLocalNeuralASRReady() {
		if pcm, sr, ch, bps, err := parseWAVPCM16(wav); err == nil && sr > 0 && ch == 1 && bps == 16 {
			if txt, _, _ := sherpaRecognizePCM16K(pcm, sr); txt != "" {
				return txt, nil
			}
		}
	}
	ps, err := exec.LookPath("powershell.exe")
	if err != nil {
		return "", err
	}
	tmpFile, err := os.CreateTemp("", "skydive-stt-*.wav")
	if err != nil {
		return "", err
	}
	tmpPath := filepath.Clean(tmpFile.Name())
	_, werr := tmpFile.Write(wav)
	_ = tmpFile.Close()
	defer os.Remove(tmpPath)
	if werr != nil {
		return "", werr
	}

	script := `
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
Add-Type -AssemblyName System.Speech
$want = $env:SKYDIVE_STT_LANG
$recs = @([System.Speech.Recognition.SpeechRecognitionEngine]::InstalledRecognizers())
if ($recs.Count -eq 0) { exit 2 }
$chosen = $null
if ($want -ne '') {
  $chosen = ($recs | Where-Object { $_.Culture.Name -like "$want*" } | Select-Object -First 1)
}
if ($null -eq $chosen) {
  $chosen = ($recs | Where-Object { $_.Culture.Name -like 'zh*' } | Select-Object -First 1)
}
if ($null -eq $chosen) { $chosen = $recs[0] }
$eng = New-Object System.Speech.Recognition.SpeechRecognitionEngine($chosen)
$eng.LoadGrammar((New-Object System.Speech.Recognition.DictationGrammar))
$eng.SetInputToWaveFile($env:SKYDIVE_STT_WAV)
$res = $eng.Recognize()
$eng.Dispose()
if ($null -ne $res -and $res.Text) {
  [Console]::Out.Write($res.Text)
}
`
	cmd := exec.CommandContext(ctx, ps, "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: winNoWindow}
	cmd.Env = append(os.Environ(),
		"SKYDIVE_STT_WAV="+tmpPath,
		"SKYDIVE_STT_LANG="+strings.TrimSpace(language),
	)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}
