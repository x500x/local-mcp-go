//go:build !windows

package skydive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"time"
)

func systemRenderPeak() (peak float64, supported bool) {
	return 0, false
}

func inspectHostMicHealth() MicHardwareHealth {
	if runtime.GOOS == "android" {
		return MicHardwareHealth{
			Supported:      false,
			DeviceCount:    1,
			DeviceName:     "Android Microphone",
			PrivacyAllowed: true,
			EndpointVolume: 1.0,
		}
	}
	_, err := exec.LookPath("ffmpeg")
	h := MicHardwareHealth{
		Supported:      err == nil,
		DeviceCount:    1,
		DeviceName:     "Default System Microphone",
		PrivacyAllowed: true,
		EndpointVolume: 1.0,
	}
	if err != nil {
		h.Issue = "宿主机命令行录音依赖 ffmpeg（也可直接使用浏览器麦克风录入）"
	}
	return h
}

func unmuteHostMicrophone() (MicHardwareHealth, error) {
	return inspectHostMicHealth(), nil
}

func captureStandaloneHostMicPCM16K(ctx context.Context, duration time.Duration) ([]byte, error) {
	if runtime.GOOS == "android" {
		return nil, errors.New("Android 请使用 /admin 浏览器麦克风录入或 WAV 上传录入声纹")
	}
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, errors.New("当前平台录入宿主机麦克风需要安装 ffmpeg，或直接使用 /admin 浏览器麦克风录入")
	}
	if duration < 1500*time.Millisecond {
		duration = 4 * time.Second
	}
	if duration > 12*time.Second {
		duration = 12 * time.Second
	}

	var inArgs []string
	if runtime.GOOS == "darwin" {
		inArgs = []string{"-f", "avfoundation", "-i", ":0"}
	} else {
		inArgs = []string{"-f", "pulse", "-i", "default"}
	}

	cctx, cancel := context.WithTimeout(ctx, duration+2*time.Second)
	defer cancel()

	secStr := fmt.Sprintf("%.2f", duration.Seconds())
	args := append([]string{"-loglevel", "error"}, inArgs...)
	args = append(args, "-t", secStr, "-f", "s16le", "-ar", "16000", "-ac", "1", "pipe:1")
	cmd := exec.CommandContext(cctx, ffmpegPath, args...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, io.LimitReader(out, 16000*2*15))
	_ = cmd.Wait()
	if buf.Len() == 0 {
		return nil, errors.New("未从麦克风采集到音频数据")
	}
	return buf.Bytes(), nil
}
