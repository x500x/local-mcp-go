//go:build windows

package skydive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

var (
	wOle32            = syscall.NewLazyDLL("ole32.dll")
	pCoInitializeEx   = wOle32.NewProc("CoInitializeEx")
	pCoUninitialize   = wOle32.NewProc("CoUninitialize")
	pCoCreateInstance = wOle32.NewProc("CoCreateInstance")

	clsidMMDeviceEnumerator = winGUID{0xBCDE0395, 0xE52F, 0x467C, [8]byte{0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E}}
	iidIMMDeviceEnumerator  = winGUID{0xA95664D2, 0x9614, 0x4F35, [8]byte{0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6}}
	iidIAudioMeterInfo      = winGUID{0xC02216F6, 0x8C67, 0x4B5B, [8]byte{0x9D, 0x00, 0xD0, 0x08, 0xE7, 0x3E, 0x00, 0x64}}

	sysAudioPoller winRenderPeakPoller
)

type winGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

const (
	coinitMultithreaded = 0x0
	clsctxAll           = 0x17
	eRenderDataFlow     = 0
	eConsoleRole        = 0
	eMultimediaRole     = 1
)

type winRenderPeakPoller struct {
	mu          sync.Mutex
	running     bool
	peakBits    atomic.Uint64
	supported   atomic.Bool
	initialized atomic.Bool
	readyCh     chan struct{}
	lastPollNs  atomic.Int64
}

// systemRenderPeak returns the instantaneous [0, 1] peak output level of Windows' default audio render endpoint
// using Core Audio COM IAudioMeterInformation (zero CGo, lock-free on the real-time microphone hot path).
func systemRenderPeak() (peak float64, supported bool) {
	nowNs := time.Now().UnixNano()
	sysAudioPoller.lastPollNs.Store(nowNs)

	if !sysAudioPoller.initialized.Load() {
		sysAudioPoller.ensureRunning(true)
	} else {
		sysAudioPoller.ensureRunning(false)
	}

	p := math.Float64frombits(sysAudioPoller.peakBits.Load())
	return p, sysAudioPoller.supported.Load()
}

func (p *winRenderPeakPoller) ensureRunning(waitFirstSample bool) {
	p.mu.Lock()
	if p.running {
		ch := p.readyCh
		p.mu.Unlock()
		if waitFirstSample && ch != nil {
			select {
			case <-ch:
			case <-time.After(250 * time.Millisecond):
			}
		}
		return
	}
	if pCoInitializeEx.Find() != nil || pCoCreateInstance.Find() != nil {
		p.initialized.Store(true)
		p.mu.Unlock()
		return
	}
	p.running = true
	ready := make(chan struct{})
	p.readyCh = ready
	p.mu.Unlock()

	go p.loop(ready)
	if waitFirstSample {
		select {
		case <-ready:
		case <-time.After(250 * time.Millisecond):
		}
	}
}

type comObject struct {
	vtbl *[8]uintptr
}

func comRelease(obj *comObject) {
	if obj == nil || obj.vtbl == nil {
		return
	}
	_, _, _ = syscall.SyscallN(obj.vtbl[2], uintptr(unsafe.Pointer(obj)))
}

func openDefaultRenderMeter(enumerator *comObject) *comObject {
	if enumerator == nil || enumerator.vtbl == nil {
		return nil
	}
	// IMMDeviceEnumerator::GetDefaultAudioEndpoint is slot 4
	getDefFn := enumerator.vtbl[4]

	var dev *comObject
	hr, _, _ := syscall.SyscallN(getDefFn, uintptr(unsafe.Pointer(enumerator)), eRenderDataFlow, eMultimediaRole, uintptr(unsafe.Pointer(&dev)))
	if hr != 0 || dev == nil {
		dev = nil
		hr, _, _ = syscall.SyscallN(getDefFn, uintptr(unsafe.Pointer(enumerator)), eRenderDataFlow, eConsoleRole, uintptr(unsafe.Pointer(&dev)))
		if hr != 0 || dev == nil {
			return nil
		}
	}
	defer comRelease(dev)

	// IMMDevice::Activate is slot 3
	activateFn := dev.vtbl[3]
	var meter *comObject
	hr, _, _ = syscall.SyscallN(
		activateFn,
		uintptr(unsafe.Pointer(dev)),
		uintptr(unsafe.Pointer(&iidIAudioMeterInfo)),
		clsctxAll,
		0,
		uintptr(unsafe.Pointer(&meter)),
	)
	if hr != 0 || meter == nil {
		return nil
	}
	return meter
}

func readMeterPeak(meter *comObject) (float64, bool) {
	if meter == nil || meter.vtbl == nil {
		return 0, false
	}
	// IAudioMeterInformation::GetPeakValue is slot 3
	getPeakFn := meter.vtbl[3]
	var val float32
	hr, _, _ := syscall.SyscallN(getPeakFn, uintptr(unsafe.Pointer(meter)), uintptr(unsafe.Pointer(&val)))
	if hr != 0 {
		return 0, false
	}
	v := float64(val)
	if math.IsNaN(v) || v < 0 {
		v = 0
	}
	if v > 1 {
		v = 1
	}
	return v, true
}

func (p *winRenderPeakPoller) loop(ready chan struct{}) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	var readyOnce sync.Once
	markReady := func() {
		p.initialized.Store(true)
		readyOnce.Do(func() { close(ready) })
	}

	defer func() {
		markReady()
		p.peakBits.Store(math.Float64bits(0))
		p.mu.Lock()
		p.running = false
		p.readyCh = nil
		p.mu.Unlock()
	}()

	hr, _, _ := pCoInitializeEx.Call(0, coinitMultithreaded)
	// S_OK (0), S_FALSE (1), or RPC_E_CHANGED_MODE (0x80010106)
	needUninit := hr == 0 || hr == 1
	if !needUninit && uint32(hr) != 0x80010106 {
		return
	}
	if needUninit {
		defer pCoUninitialize.Call()
	}

	var enumerator *comObject
	hr, _, _ = pCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)),
		0,
		clsctxAll,
		uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)),
		uintptr(unsafe.Pointer(&enumerator)),
	)
	if hr != 0 || enumerator == nil {
		return
	}
	defer comRelease(enumerator)

	meter := openDefaultRenderMeter(enumerator)
	defer func() {
		if meter != nil {
			comRelease(meter)
		}
	}()

	if meter != nil {
		if pk, ok := readMeterPeak(meter); ok {
			p.supported.Store(true)
			p.peakBits.Store(math.Float64bits(pk))
		}
	}
	markReady()

	lastRefresh := time.Now()
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()

	for now := range ticker.C {
		// Auto-park thread when nobody has polled systemRenderPeak for 4 seconds.
		if now.UnixNano()-p.lastPollNs.Load() > int64(4*time.Second) {
			return
		}
		if meter == nil || now.Sub(lastRefresh) >= 3*time.Second {
			if meter != nil {
				comRelease(meter)
			}
			meter = openDefaultRenderMeter(enumerator)
			lastRefresh = now
		}
		if meter == nil {
			p.peakBits.Store(math.Float64bits(0))
			continue
		}
		if pk, ok := readMeterPeak(meter); ok {
			p.supported.Store(true)
			p.peakBits.Store(math.Float64bits(pk))
		} else {
			comRelease(meter)
			meter = nil
			p.peakBits.Store(math.Float64bits(0))
		}
	}
}

// captureStandaloneHostMicPCM16K records 16 kHz mono s16le PCM directly from Windows' default microphone
// when no Skydive session is currently holding waveInOpen.
func captureStandaloneHostMicPCM16K(ctx context.Context, duration time.Duration) ([]byte, error) {
	if waveInDeviceCount() <= 0 {
		return nil, errors.New("未检测到 Windows 麦克风录音设备")
	}
	if duration < 1500*time.Millisecond {
		duration = 4 * time.Second
	}
	if duration > 12*time.Second {
		duration = 12 * time.Second
	}

	ev, _, err := pCreateEventW.Call(0, 0, 0, 0)
	if ev == 0 {
		return nil, fmt.Errorf("CreateEventW failed: %v", err)
	}
	defer pCloseHandle.Call(ev)

	const sr = 16000
	const frameBytes = 320 * 2 // 20ms @ 16 kHz
	const ringN = 8

	wfx := wWaveFormatEx{
		WFormatTag:      winWaveFormatPCM,
		NChannels:       1,
		NSamplesPerSec:  sr,
		NAvgBytesPerSec: sr * 2,
		NBlockAlign:     2,
		WBitsPerSample:  16,
	}

	var hwi uintptr
	mmr, _, _ := pWaveInOpen.Call(
		uintptr(unsafe.Pointer(&hwi)),
		winWaveMapper,
		uintptr(unsafe.Pointer(&wfx)),
		ev,
		0,
		winCallbackEvent,
	)
	if mmr != 0 || hwi == 0 {
		return nil, fmt.Errorf("waveInOpen 失败 (MMRESULT=%d)，请检查 Windows 麦克风隐私权限", mmr)
	}

	bufs := make([][]byte, ringN)
	hdrs := make([]wWaveHdr, ringN)
	hdrSize := uintptr(unsafe.Sizeof(hdrs[0]))
	defer func() {
		_, _, _ = pWaveInReset.Call(hwi)
		for i := range hdrs {
			if hdrs[i].DwFlags&winWhdrPrepared != 0 {
				_, _, _ = pWaveInUnprepareHeader.Call(hwi, uintptr(unsafe.Pointer(&hdrs[i])), hdrSize)
			}
		}
		_, _, _ = pWaveInClose.Call(hwi)
		runtime.KeepAlive(bufs)
		runtime.KeepAlive(hdrs)
	}()

	for i := 0; i < ringN; i++ {
		bufs[i] = make([]byte, frameBytes)
		hdrs[i] = wWaveHdr{
			LpData:         uintptr(unsafe.Pointer(&bufs[i][0])),
			DwBufferLength: frameBytes,
		}
		if mmr, _, _ := pWaveInPrepareHeader.Call(hwi, uintptr(unsafe.Pointer(&hdrs[i])), hdrSize); mmr != 0 {
			return nil, fmt.Errorf("waveInPrepareHeader failed (%d)", mmr)
		}
		if mmr, _, _ := pWaveInAddBuffer.Call(hwi, uintptr(unsafe.Pointer(&hdrs[i])), hdrSize); mmr != 0 {
			return nil, fmt.Errorf("waveInAddBuffer failed (%d)", mmr)
		}
	}
	if mmr, _, _ := pWaveInStart.Call(hwi); mmr != 0 {
		return nil, fmt.Errorf("waveInStart failed (%d)", mmr)
	}

	targetBytes := int(duration.Seconds()*float64(sr)) * 2
	var out bytes.Buffer
	deadline := time.Now().Add(duration + 800*time.Millisecond)
	nextIdx := 0

	for out.Len() < targetBytes && time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		_, _, _ = pWaitForSingleObject.Call(ev, 40)
		for checked := 0; checked < ringN; checked++ {
			hdr := &hdrs[nextIdx]
			if hdr.DwFlags&winWhdrDone == 0 {
				break
			}
			nBytes := int(hdr.DwBytesRecorded)
			if nBytes > 0 && nBytes <= len(bufs[nextIdx]) {
				_, _ = out.Write(bufs[nextIdx][:nBytes])
			}
			hdr.DwBytesRecorded = 0
			hdr.DwFlags &^= winWhdrDone
			if out.Len() < targetBytes && ctx.Err() == nil {
				_, _, _ = pWaveInAddBuffer.Call(hwi, uintptr(unsafe.Pointer(hdr)), hdrSize)
			}
			nextIdx = (nextIdx + 1) % ringN
		}
	}
	return out.Bytes(), nil
}
