//go:build windows

package skydive

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

var (
	offlineTranscribeHookMu sync.RWMutex
	offlineTranscribeHook   func(ctx context.Context, wav []byte) (string, string, float64)
)

// SetOfflineTranscribeHookForTest overrides zero-config local offline WAV speech recognition in unit tests.
func SetOfflineTranscribeHookForTest(fn func(ctx context.Context, wav []byte) (string, string, float64)) {
	offlineTranscribeHookMu.Lock()
	offlineTranscribeHook = fn
	offlineTranscribeHookMu.Unlock()
}

func hasOfflineTranscribeHookForTest() bool {
	offlineTranscribeHookMu.RLock()
	has := offlineTranscribeHook != nil
	offlineTranscribeHookMu.RUnlock()
	return has
}

type winASRDaemon struct {
	mu          sync.Mutex
	cmd         *exec.Cmd
	stdin       io.WriteCloser
	stdout      *bufio.Reader
	unavailable bool
}

var sharedWinASR winASRDaemon

const psASRWorkerScript = `
[Console]::InputEncoding = [System.Text.Encoding]::UTF8
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
try {
  Add-Type -AssemblyName System.Speech
  $installed = @([System.Speech.Recognition.SpeechRecognitionEngine]::InstalledRecognizers())
  if ($installed.Count -eq 0) {
    [Console]::Out.WriteLine('NONE')
    [Console]::Out.Flush()
    exit 0
  }
  $chosen = ($installed | Where-Object { $_.Culture.Name -like 'zh*' } | Select-Object -First 1)
  if ($null -eq $chosen) {
    $chosen = ($installed | Where-Object { $_.Culture.Name -eq [System.Globalization.CultureInfo]::CurrentUICulture.Name } | Select-Object -First 1)
  }
  if ($null -eq $chosen) {
    $chosen = $installed[0]
  }
  $rec = New-Object System.Speech.Recognition.SpeechRecognitionEngine($chosen.Id)
  $rec.LoadGrammar((New-Object System.Speech.Recognition.DictationGrammar))
  $culture = $chosen.Culture.Name
  [Console]::Out.WriteLine('READY:' + $culture)
  [Console]::Out.Flush()
} catch {
  [Console]::Out.WriteLine('NONE')
  [Console]::Out.Flush()
  exit 0
}

while ($null -ne ($line = [Console]::In.ReadLine())) {
  if ($line -eq '') { continue }
  try {
    $bytes = [System.Convert]::FromBase64String($line)
    $ms = New-Object System.IO.MemoryStream(,$bytes)
    $rec.SetInputToWaveStream($ms)
    $res = $rec.Recognize()
    $rec.SetInputToNull()
    $ms.Dispose()
    if ($null -eq $res -or [string]::IsNullOrWhiteSpace($res.Text)) {
      [Console]::Out.WriteLine('EMPTY')
    } else {
      $tb64 = [System.Convert]::ToBase64String([System.Text.Encoding]::UTF8.GetBytes($res.Text))
      $conf = $res.Confidence.ToString('F3', [System.Globalization.CultureInfo]::InvariantCulture)
      [Console]::Out.WriteLine('OK:' + $culture + '|' + $conf + '|' + $tb64)
    }
    [Console]::Out.Flush()
  } catch {
    try { $rec.SetInputToNull() } catch {}
    [Console]::Out.WriteLine('EMPTY')
    [Console]::Out.Flush()
  }
}
`

func (d *winASRDaemon) close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.resetLocked()
}

func (d *winASRDaemon) resetLocked() {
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

func (d *winASRDaemon) recognize(ctx context.Context, wav []byte) (string, string, float64, error) {
	if len(wav) <= 44 {
		return "", "", 0, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.unavailable {
		return "", "", 0, nil
	}

	if d.cmd == nil || d.stdin == nil || d.stdout == nil {
		ps, err := exec.LookPath("powershell.exe")
		if err != nil {
			d.unavailable = true
			return "", "", 0, err
		}
		cmd := exec.Command(ps, "-NoProfile", "-NonInteractive", "-Command", psASRWorkerScript)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: winNoWindow}
		cmd.Stderr = io.Discard
		inPipe, err := cmd.StdinPipe()
		if err != nil {
			return "", "", 0, err
		}
		outPipe, err := cmd.StdoutPipe()
		if err != nil {
			return "", "", 0, err
		}
		if err := cmd.Start(); err != nil {
			return "", "", 0, err
		}
		rd := bufio.NewReaderSize(outPipe, 64*1024)
		readyCh := make(chan string, 1)
		go func() {
			line, rerr := rd.ReadString('\n')
			if rerr != nil {
				readyCh <- "NONE"
				return
			}
			readyCh <- strings.TrimSpace(line)
		}()
		select {
		case <-ctx.Done():
			_ = inPipe.Close()
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
			return "", "", 0, ctx.Err()
		case <-time.After(6 * time.Second):
			_ = inPipe.Close()
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
			return "", "", 0, errors.New("Windows offline speech recognizer startup timed out")
		case status := <-readyCh:
			if !strings.HasPrefix(status, "READY:") {
				_ = inPipe.Close()
				if cmd.Process != nil {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}
				d.unavailable = true
				return "", "", 0, nil
			}
		}
		d.cmd = cmd
		d.stdin = inPipe
		d.stdout = rd
	}

	reqLine := base64.StdEncoding.EncodeToString(wav) + "\n"
	if _, err := io.WriteString(d.stdin, reqLine); err != nil {
		d.resetLocked()
		return "", "", 0, err
	}
	type resp struct {
		line string
		err  error
	}
	ch := make(chan resp, 1)
	rd := d.stdout
	go func() {
		line, rerr := rd.ReadString('\n')
		ch <- resp{line: strings.TrimSpace(line), err: rerr}
	}()

	select {
	case <-ctx.Done():
		d.resetLocked()
		return "", "", 0, ctx.Err()
	case <-time.After(6 * time.Second):
		d.resetLocked()
		return "", "", 0, errors.New("Windows offline speech recognition timed out")
	case r := <-ch:
		if r.err != nil {
			d.resetLocked()
			return "", "", 0, r.err
		}
		payload, ok := strings.CutPrefix(r.line, "OK:")
		if !ok {
			return "", "", 0, nil
		}
		parts := strings.SplitN(payload, "|", 3)
		if len(parts) != 3 {
			return "", "", 0, nil
		}
		culture := strings.TrimSpace(parts[0])
		conf, _ := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
		txtBytes, err := base64.StdEncoding.DecodeString(parts[2])
		if err != nil {
			return "", "", 0, nil
		}
		cleaned := cleanTranscribedText(string(txtBytes))
		if cleaned == "" {
			return "", "", 0, nil
		}
		engName := "windows-sapi"
		if culture != "" {
			engName += "-" + culture
		}
		return cleaned, engName, conf, nil
	}
}

func transcribeOfflineLocalWAV(ctx context.Context, wav []byte) (string, string, float64) {
	offlineTranscribeHookMu.RLock()
	hook := offlineTranscribeHook
	offlineTranscribeHookMu.RUnlock()
	if hook != nil {
		return hook(ctx, wav)
	}
	if IsLocalNeuralASRReady() {
		if pcm, sr, ch, bps, err := parseWAVPCM16(wav); err == nil && sr > 0 && ch == 1 && bps == 16 {
			if txt, eng, conf := sherpaRecognizePCM16K(pcm, sr); txt != "" {
				return txt, eng, conf
			}
		}
	}
	txt, eng, conf, _ := sharedWinASR.recognize(ctx, wav)
	return txt, eng, conf
}

func closeOfflineLocalASR() {
	sharedWinASR.close()
}

func isRealDesktopAudioHost(h Host) bool {
	if h == nil {
		return true
	}
	_, ok := h.(*winHost)
	return ok
}
