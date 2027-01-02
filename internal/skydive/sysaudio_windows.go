//go:build windows

package skydive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

var (
	wOle32            = syscall.NewLazyDLL("ole32.dll")
	pCoInitializeEx   = wOle32.NewProc("CoInitializeEx")
	pCoUninitialize   = wOle32.NewProc("CoUninitialize")
	pCoCreateInstance = wOle32.NewProc("CoCreateInstance")
	pWaveInGetDevCaps = wWinMM.NewProc("waveInGetDevCapsW")

	clsidMMDeviceEnumerator = winGUID{0xBCDE0395, 0xE52F, 0x467C, [8]byte{0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E}}
	iidIMMDeviceEnumerator  = winGUID{0xA95664D2, 0x9614, 0x4F35, [8]byte{0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6}}
	iidIAudioMeterInfo      = winGUID{0xC02216F6, 0x8C67, 0x4B5B, [8]byte{0x9D, 0x00, 0xD0, 0x08, 0xE7, 0x3E, 0x00, 0x64}}
	iidIAudioEndpointVolume = winGUID{0x5CDF2C82, 0x841E, 0x4546, [8]byte{0x97, 0x22, 0x0C, 0xF7, 0x40, 0x78, 0x22, 0x9A}}

	sysAudioPoller winRenderPeakPoller
)

type winGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

type wWaveInCapsW struct {
	Mid           uint16
	Pid           uint16
	DriverVersion uint32
	Pname         [32]uint16
	Formats       uint32
	Channels      uint16
	Reserved1     uint16
}

const (
	coinitMultithreaded   = 0x0
	clsctxAll             = 0x17
	eRenderDataFlow       = 0
	eCaptureDataFlow      = 1
	eConsoleRole          = 0
	eMultimediaRole       = 1
	eCommunicationsRole   = 2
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
	vtbl *[24]uintptr
}

func comRelease(obj *comObject) {
	if obj == nil || obj.vtbl == nil {
		return
	}
	_, _, _ = syscall.SyscallN(obj.vtbl[2], uintptr(unsafe.Pointer(obj)))
}

func openRenderMeterForRole(enumerator *comObject, role uintptr) *comObject {
	if enumerator == nil || enumerator.vtbl == nil {
		return nil
	}
	getDefFn := enumerator.vtbl[4]
	var dev *comObject
	hr, _, _ := syscall.SyscallN(getDefFn, uintptr(unsafe.Pointer(enumerator)), eRenderDataFlow, role, uintptr(unsafe.Pointer(&dev)))
	if hr != 0 || dev == nil {
		return nil
	}
	defer comRelease(dev)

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

func openDefaultRenderMeters(enumerator *comObject) []*comObject {
	var out []*comObject
	for _, role := range []uintptr{eMultimediaRole, eConsoleRole, eCommunicationsRole} {
		if m := openRenderMeterForRole(enumerator, role); m != nil {
			out = append(out, m)
		}
	}
	return out
}

func readMaxMeterPeak(meters []*comObject) (float64, bool) {
	var maxPk float64
	var anyOK bool
	for _, m := range meters {
		if pk, ok := readMeterPeak(m); ok {
			anyOK = true
			if pk > maxPk {
				maxPk = pk
			}
		}
	}
	return maxPk, anyOK
}

func readMeterPeak(meter *comObject) (float64, bool) {
	if meter == nil || meter.vtbl == nil {
		return 0, false
	}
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

	releaseMeters := func(ms []*comObject) {
		for _, m := range ms {
			if m != nil {
				comRelease(m)
			}
		}
	}
	meters := openDefaultRenderMeters(enumerator)
	defer func() {
		releaseMeters(meters)
	}()

	if len(meters) > 0 {
		if pk, ok := readMaxMeterPeak(meters); ok {
			p.supported.Store(true)
			p.peakBits.Store(math.Float64bits(pk))
		}
	}
	markReady()

	lastRefresh := time.Now()
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()

	for now := range ticker.C {
		if now.UnixNano()-p.lastPollNs.Load() > int64(4*time.Second) {
			return
		}
		if len(meters) == 0 || now.Sub(lastRefresh) >= 3*time.Second {
			releaseMeters(meters)
			meters = openDefaultRenderMeters(enumerator)
			lastRefresh = now
		}
		if len(meters) == 0 {
			p.peakBits.Store(math.Float64bits(0))
			continue
		}
		if pk, ok := readMaxMeterPeak(meters); ok {
			p.supported.Store(true)
			p.peakBits.Store(math.Float64bits(pk))
		} else {
			releaseMeters(meters)
			meters = nil
			p.peakBits.Store(math.Float64bits(0))
		}
	}
}

func isVirtualOrLoopbackMicName(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	for _, kw := range []string{"todesk", "virtual", "vb-audio", "cable", "stereo mix", "立体声混音", "loopback", "spacedesk", "parsec", "steam streaming"} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

// listWaveInDevices enumerates Windows waveIn recording devices and picks the preferred physical microphone ID.
func listWaveInDevices() (count int, preferredID uintptr, preferredName string) {
	count = waveInDeviceCount()
	preferredID = winWaveMapper
	if count <= 0 || pWaveInGetDevCaps.Find() != nil {
		return count, preferredID, ""
	}
	firstName := ""
	for i := 0; i < count; i++ {
		var caps wWaveInCapsW
		mmr, _, _ := pWaveInGetDevCaps.Call(uintptr(i), uintptr(unsafe.Pointer(&caps)), unsafe.Sizeof(caps))
		if mmr != 0 {
			continue
		}
		name := strings.TrimSpace(syscall.UTF16ToString(caps.Pname[:]))
		if firstName == "" {
			firstName = name
		}
		if name != "" && !isVirtualOrLoopbackMicName(name) && preferredName == "" {
			preferredID = uintptr(i)
			preferredName = name
		}
	}
	if preferredName == "" {
		preferredName = firstName
	}
	return count, preferredID, preferredName
}

func isWindowsMicPrivacyAllowed() bool {
	for _, root := range []registry.Key{registry.LOCAL_MACHINE, registry.CURRENT_USER} {
		for _, sub := range []string{
			`Software\Microsoft\Windows\CurrentVersion\CapabilityAccessManager\ConsentStore\microphone`,
			`Software\Microsoft\Windows\CurrentVersion\CapabilityAccessManager\ConsentStore\microphone\NonPackaged`,
		} {
			k, err := registry.OpenKey(root, sub, registry.QUERY_VALUE)
			if err != nil {
				continue
			}
			val, _, verr := k.GetStringValue("Value")
			_ = k.Close()
			if verr == nil && strings.EqualFold(strings.TrimSpace(val), "Deny") {
				return false
			}
		}
	}
	return true
}

func queryOrUnmuteCaptureEndpoint(unmute bool) (supported bool, muted bool, volume float64) {
	if pCoInitializeEx.Find() != nil || pCoCreateInstance.Find() != nil {
		return false, false, 1.0
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hr, _, _ := pCoInitializeEx.Call(0, coinitMultithreaded)
	needUninit := hr == 0 || hr == 1
	if !needUninit && uint32(hr) != 0x80010106 {
		return false, false, 1.0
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
		return false, false, 1.0
	}
	defer comRelease(enumerator)

	roles := []uintptr{eConsoleRole, eMultimediaRole, eCommunicationsRole}
	volume = 1.0
	for idx, role := range roles {
		var dev *comObject
		hrD, _, _ := syscall.SyscallN(enumerator.vtbl[4], uintptr(unsafe.Pointer(enumerator)), eCaptureDataFlow, role, uintptr(unsafe.Pointer(&dev)))
		if hrD != 0 || dev == nil {
			continue
		}
		var epVol *comObject
		hrV, _, _ := syscall.SyscallN(dev.vtbl[3], uintptr(unsafe.Pointer(dev)), uintptr(unsafe.Pointer(&iidIAudioEndpointVolume)), clsctxAll, 0, uintptr(unsafe.Pointer(&epVol)))
		if hrV == 0 && epVol != nil {
			var m int32
			var sc float32
			// IAudioEndpointVolume: SetMasterVolumeLevelScalar=slot 7, GetMasterVolumeLevelScalar=slot 9, SetMute=slot 14, GetMute=slot 15
			_, _, _ = syscall.SyscallN(epVol.vtbl[15], uintptr(unsafe.Pointer(epVol)), uintptr(unsafe.Pointer(&m)))
			_, _, _ = syscall.SyscallN(epVol.vtbl[9], uintptr(unsafe.Pointer(epVol)), uintptr(unsafe.Pointer(&sc)))
			if unmute {
				if m != 0 {
					_, _, _ = syscall.SyscallN(epVol.vtbl[14], uintptr(unsafe.Pointer(epVol)), 0, 0)
				}
				if sc < 0.15 {
					targetVol := float32(0.85)
					_, _, _ = syscall.SyscallN(epVol.vtbl[7], uintptr(unsafe.Pointer(epVol)), uintptr(math.Float32bits(targetVol)), 0)
				}
				_, _, _ = syscall.SyscallN(epVol.vtbl[15], uintptr(unsafe.Pointer(epVol)), uintptr(unsafe.Pointer(&m)))
				_, _, _ = syscall.SyscallN(epVol.vtbl[9], uintptr(unsafe.Pointer(epVol)), uintptr(unsafe.Pointer(&sc)))
			}
			if idx == 0 || !supported {
				supported = true
				muted = m != 0
				volume = math.Round(float64(sc)*1000) / 1000
			} else if m != 0 {
				muted = true
			}
			comRelease(epVol)
		}
		comRelease(dev)
	}
	return supported, muted, volume
}

var (
	hostMicHealthCacheMu sync.Mutex
	hostMicHealthCached  MicHardwareHealth
	hostMicHealthAt      time.Time
)

func inspectHostMicHealthFresh() MicHardwareHealth {
	cnt, _, devName := listWaveInDevices()
	priv := isWindowsMicPrivacyAllowed()
	sup, muted, vol := queryOrUnmuteCaptureEndpoint(false)
	h := MicHardwareHealth{
		Supported:      sup,
		DeviceCount:    cnt,
		DeviceName:     devName,
		PrivacyAllowed: priv,
		EndpointMuted:  muted,
		EndpointVolume: vol,
	}
	switch {
	case cnt <= 0:
		h.Issue = "未检测到 Windows 麦克风录音设备"
	case !priv:
		h.Issue = "Windows 麦克风隐私权限已关闭（系统设置 -> 隐私和安全性 -> 麦克风）"
	case sup && muted:
		h.Issue = "Windows 系统麦克风处于静音状态（点击「解除系统麦克风静音」或按键盘麦克风静音键恢复）"
	case sup && vol < 0.05:
		h.Issue = fmt.Sprintf("Windows 系统麦克风输入音量过低 (%.0f%%)", vol*100)
	}
	hostMicHealthCacheMu.Lock()
	hostMicHealthCached = h
	hostMicHealthAt = time.Now()
	hostMicHealthCacheMu.Unlock()
	return h
}

// inspectHostMicHealth inspects Windows microphone device count, privacy consent, and WASAPI endpoint mute/gain
// with a short 5s TTL cache so Status() / Permission() / displays return in <0.5ms instead of ~90ms WASAPI COM round-trips.
func inspectHostMicHealth() MicHardwareHealth {
	hostMicHealthCacheMu.Lock()
	if !hostMicHealthAt.IsZero() && time.Since(hostMicHealthAt) < 5*time.Second {
		cached := hostMicHealthCached
		hostMicHealthCacheMu.Unlock()
		return cached
	}
	hostMicHealthCacheMu.Unlock()
	return inspectHostMicHealthFresh()
}

// unmuteHostMicrophone unmutes Windows' default capture endpoints via WASAPI IAudioEndpointVolume and ensures usable input gain.
func unmuteHostMicrophone() (MicHardwareHealth, error) {
	cnt, _, _ := listWaveInDevices()
	if cnt <= 0 {
		return inspectHostMicHealthFresh(), errors.New("未检测到 Windows 麦克风录音设备")
	}
	if !isWindowsMicPrivacyAllowed() {
		return inspectHostMicHealthFresh(), errors.New("Windows 麦克风隐私权限已关闭，请在「系统设置 -> 隐私和安全性 -> 麦克风」中允许桌面应用访问麦克风")
	}
	_, _, _ = queryOrUnmuteCaptureEndpoint(true)
	after := inspectHostMicHealthFresh()
	if after.Supported && after.EndpointMuted {
		return after, errors.New("Windows 系统麦克风仍处于硬件静音锁定状态，请按键盘麦克风静音键（如 Fn+F4）或在系统声音设置中取消静音")
	}
	return after, nil
}

func captureWaveInRawPCM(ctx context.Context, devID uintptr, sr uint32, channels uint16, duration time.Duration) ([]byte, error) {
	ev, _, err := pCreateEventW.Call(0, 0, 0, 0)
	if ev == 0 {
		return nil, fmt.Errorf("CreateEventW failed: %v", err)
	}
	defer pCloseHandle.Call(ev)

	blockAlign := channels * 2
	frameBytes := uint32(sr/50) * uint32(blockAlign) // 20ms frame
	const ringN = 8

	wfx := wWaveFormatEx{
		WFormatTag:      winWaveFormatPCM,
		NChannels:       channels,
		NSamplesPerSec:  sr,
		NAvgBytesPerSec: sr * uint32(blockAlign),
		NBlockAlign:     blockAlign,
		WBitsPerSample:  16,
	}

	var hwi uintptr
	mmr, _, _ := pWaveInOpen.Call(
		uintptr(unsafe.Pointer(&hwi)),
		devID,
		uintptr(unsafe.Pointer(&wfx)),
		ev,
		0,
		winCallbackEvent,
	)
	if mmr != 0 || hwi == 0 {
		return nil, fmt.Errorf("waveInOpen 失败 (MMRESULT=%d)，请检查 Windows 麦克风隐私权限与设备连接", mmr)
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

	targetBytes := int(duration.Seconds()*float64(sr)) * int(blockAlign)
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

// captureStandaloneHostMicPCM16K records 16 kHz mono s16le PCM directly from Windows' physical/default microphone
// with automatic WASAPI endpoint unmute, virtual-audio device avoidance, and stereo DMIC phase-cancellation protection.
func captureStandaloneHostMicPCM16K(ctx context.Context, duration time.Duration) ([]byte, error) {
	health := inspectHostMicHealth()
	if health.DeviceCount <= 0 {
		return nil, errors.New("未检测到 Windows 麦克风录音设备")
	}
	if !health.PrivacyAllowed {
		return nil, errors.New("Windows 麦克风隐私权限已关闭，请在「系统设置 -> 隐私和安全性 -> 麦克风」中允许桌面应用访问麦克风")
	}
	if health.Supported && (health.EndpointMuted || health.EndpointVolume < 0.05) {
		var uerr error
		health, uerr = unmuteHostMicrophone()
		if uerr != nil {
			return nil, uerr
		}
	}

	if duration < 1500*time.Millisecond {
		duration = 4 * time.Second
	}
	if duration > 12*time.Second {
		duration = 12 * time.Second
	}

	_, prefDevID, _ := listWaveInDevices()
	// Prefer non-virtual physical hardware device when multiple devices exist (avoids ToDesk Virtual Audio / Stereo Mix silence),
	// falling back to WAVE_MAPPER if direct device open fails.
	tryDevs := []uintptr{prefDevID}
	if prefDevID != winWaveMapper {
		tryDevs = append(tryDevs, winWaveMapper)
	}

	var lastErr error
	for _, devID := range tryDevs {
		// Capture in 2-channel stereo first to prevent winmm's naive (L+R)/2 sum from cancelling out-of-phase Intel SST DMIC arrays.
		if rawStereo, err := captureWaveInRawPCM(ctx, devID, 16000, 2, duration); err == nil && len(rawStereo) > 0 {
			mono := downmixStereoS16LEPhaseSafe(rawStereo)
			if len(mono) > 0 {
				return mono, nil
			}
		} else if err != nil {
			lastErr = err
		}
		if rawMono, err := captureWaveInRawPCM(ctx, devID, 16000, 1, duration); err == nil && len(rawMono) > 0 {
			return rawMono, nil
		} else if err != nil {
			lastErr = err
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("未能从 Windows 麦克风采集到音频数据")
}
