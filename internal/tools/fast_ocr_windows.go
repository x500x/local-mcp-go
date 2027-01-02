//go:build windows

package tools

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/x500x/local-mcp-go/internal/core"
)

const winOCRNoWindow = 0x08000000

// ScreenTextItem represents one visible phrase or control label extracted via local WinRT OCR
// with 1:1 desktop click coordinates for text-only cloud MCP bridges that strip binary image blocks.
type ScreenTextItem struct {
	Text   string `json:"text"`
	ClickX int    `json:"clickX"`
	ClickY int    `json:"clickY"`
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

var (
	screenOCRHookMu sync.RWMutex
	screenOCRHook   func(ctx context.Context, imgBytes []byte) []ScreenTextItem
)

// SetScreenOCRHookForTest overrides local WinRT screen OCR in deterministic unit tests.
func SetScreenOCRHookForTest(fn func(ctx context.Context, imgBytes []byte) []ScreenTextItem) {
	screenOCRHookMu.Lock()
	screenOCRHook = fn
	screenOCRHookMu.Unlock()
}

// PrewarmScreenOCR asynchronously boots the persistent Windows WinRT OCR daemon in the background
// so the very first screenshot or voice turn with include_ocr=true completes in ~40-120ms instead of cold-starting.
func PrewarmScreenOCR() {
	sharedWinOCR.mu.Lock()
	sharedWinOCR.kickStartLocked()
	sharedWinOCR.mu.Unlock()
}

// CloseScreenOCR terminates any warm background WinRT OCR worker process.
func CloseScreenOCR() {
	sharedWinOCR.mu.Lock()
	sharedWinOCR.resetLocked()
	sharedWinOCR.mu.Unlock()
}

type winOCRDaemon struct {
	mu          sync.Mutex
	cmd         *exec.Cmd
	stdin       io.WriteCloser
	stdout      *bufio.Reader
	starting    bool
	readyCh     chan struct{}
	gen         uint64
	unavailable bool
}

var sharedWinOCR winOCRDaemon

const psWinRTOCRWorkerScript = `
[Console]::InputEncoding = [System.Text.Encoding]::UTF8
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
try {
  Add-Type -AssemblyName System.Runtime.WindowsRuntime
  $asTaskGeneric = ([System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {
    $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncOperation` + "`" + `1'
  })[0]
  function Await-Op($op, [Type]$resType) {
    $m = $asTaskGeneric.MakeGenericMethod($resType)
    $t = $m.Invoke($null, @($op))
    $t.Wait()
    return $t.Result
  }
  $null = [Windows.Media.Ocr.OcrEngine, Windows.Foundation, ContentType = WindowsRuntime]
  $null = [Windows.Graphics.Imaging.BitmapDecoder, Windows.Foundation, ContentType = WindowsRuntime]
  $null = [Windows.Storage.Streams.InMemoryRandomAccessStream, Windows.Foundation, ContentType = WindowsRuntime]
  $null = [Windows.Storage.Streams.DataWriter, Windows.Foundation, ContentType = WindowsRuntime]
  $eng = [Windows.Media.Ocr.OcrEngine]::TryCreateFromUserProfileLanguages()
  if ($null -eq $eng) {
    $langs = @([Windows.Media.Ocr.OcrEngine]::AvailableRecognizerLanguages)
    if ($langs.Count -gt 0) {
      $eng = [Windows.Media.Ocr.OcrEngine]::TryCreateFromLanguage($langs[0])
    }
  }
  if ($null -eq $eng) {
    [Console]::Out.WriteLine('NONE')
    [Console]::Out.Flush()
    exit 0
  }
  [Console]::Out.WriteLine('READY')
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
    $ras = New-Object Windows.Storage.Streams.InMemoryRandomAccessStream
    $dw = New-Object Windows.Storage.Streams.DataWriter($ras)
    $dw.WriteBytes($bytes)
    $null = Await-Op ($dw.StoreAsync()) ([uint32])
    $null = $ras.Seek(0)
    $dec = Await-Op ([Windows.Graphics.Imaging.BitmapDecoder]::CreateAsync($ras)) ([Windows.Graphics.Imaging.BitmapDecoder])
    $sbmp = Await-Op ($dec.GetSoftwareBitmapAsync()) ([Windows.Graphics.Imaging.SoftwareBitmap])
    $res = Await-Op ($eng.RecognizeAsync($sbmp)) ([Windows.Media.Ocr.OcrResult])
    $sbmp.Dispose()
    $ras.Dispose()

    $outParts = New-Object System.Collections.Generic.List[string]
    foreach ($ln in @($res.Lines)) {
      $words = @($ln.Words)
      if ($words.Count -eq 0) { continue }
      $gx0 = [double]$words[0].BoundingRect.X
      $gy0 = [double]$words[0].BoundingRect.Y
      $gx1 = $gx0 + [double]$words[0].BoundingRect.Width
      $gy1 = $gy0 + [double]$words[0].BoundingRect.Height
      $sb = New-Object System.Text.StringBuilder
      $null = $sb.Append($words[0].Text)
      for ($wi = 1; $wi -lt $words.Count; $wi++) {
        $r = $words[$wi].BoundingRect
        $wx0 = [double]$r.X
        $wy0 = [double]$r.Y
        $wx1 = $wx0 + [double]$r.Width
        $wy1 = $wy0 + [double]$r.Height
        $avgH = (($gy1 - $gy0) + ($wy1 - $wy0)) * 0.5
        $gap = $wx0 - $gx1
        if ($gap -le [Math]::Max(14.0, $avgH * 0.85)) {
          $prevTxt = $words[$wi - 1].Text
          $curTxt = $words[$wi].Text
          if ($prevTxt -match '[A-Za-z0-9]$' -and $curTxt -match '^[A-Za-z0-9]') {
            $null = $sb.Append(' ')
          }
          $null = $sb.Append($curTxt)
          if ($wx0 -lt $gx0) { $gx0 = $wx0 }
          if ($wy0 -lt $gy0) { $gy0 = $wy0 }
          if ($wx1 -gt $gx1) { $gx1 = $wx1 }
          if ($wy1 -gt $gy1) { $gy1 = $wy1 }
        } else {
          $txt = $sb.ToString().Trim()
          if ($txt.Length -gt 0) {
            $tb64 = [System.Convert]::ToBase64String([System.Text.Encoding]::UTF8.GetBytes($txt))
            $outParts.Add(([int][Math]::Round($gx0)).ToString() + '|' + ([int][Math]::Round($gy0)).ToString() + '|' + ([int][Math]::Max(1, [Math]::Round($gx1 - $gx0))).ToString() + '|' + ([int][Math]::Max(1, [Math]::Round($gy1 - $gy0))).ToString() + '|' + $tb64)
          }
          $gx0 = $wx0; $gy0 = $wy0; $gx1 = $wx1; $gy1 = $wy1
          $null = $sb.Clear()
          $null = $sb.Append($words[$wi].Text)
        }
      }
      $txtLast = $sb.ToString().Trim()
      if ($txtLast.Length -gt 0) {
        $tb64Last = [System.Convert]::ToBase64String([System.Text.Encoding]::UTF8.GetBytes($txtLast))
        $outParts.Add(([int][Math]::Round($gx0)).ToString() + '|' + ([int][Math]::Round($gy0)).ToString() + '|' + ([int][Math]::Max(1, [Math]::Round($gx1 - $gx0))).ToString() + '|' + ([int][Math]::Max(1, [Math]::Round($gy1 - $gy0))).ToString() + '|' + $tb64Last)
      }
      if ($outParts.Count -ge 180) { break }
    }
    if ($outParts.Count -eq 0) {
      [Console]::Out.WriteLine('EMPTY')
    } else {
      [Console]::Out.WriteLine('OK:' + ($outParts -join "` + "\t" + `"))
    }
    [Console]::Out.Flush()
  } catch {
    [Console]::Out.WriteLine('EMPTY')
    [Console]::Out.Flush()
  }
}
`

func (d *winOCRDaemon) resetLocked() {
	if d.stdin != nil {
		_ = d.stdin.Close()
		d.stdin = nil
	}
	if d.cmd != nil && d.cmd.Process != nil {
		_ = d.cmd.Process.Kill()
		_, _ = d.cmd.Process.Wait()
	}
	d.cmd = nil
	d.stdout = nil
	d.starting = false
	d.readyCh = nil
	d.gen++
}

func materializeWinRTOCRWorkerScript() (string, error) {
	sum := sha256.Sum256([]byte(psWinRTOCRWorkerScript))
	name := "localmcp-winrt-ocr-" + hex.EncodeToString(sum[:8]) + ".ps1"
	p := filepath.Join(os.TempDir(), name)
	if st, err := os.Stat(p); err == nil && st.Size() == int64(len(psWinRTOCRWorkerScript)) {
		return p, nil
	}
	if err := os.WriteFile(p, []byte(psWinRTOCRWorkerScript), 0o600); err != nil {
		return "", err
	}
	return p, nil
}

// kickStartLocked starts one background boot goroutine decoupled from short per-request contexts
// so a 2-3s caller timeout NEVER kills the PowerShell WinRT OCR worker mid-initialization.
func (d *winOCRDaemon) kickStartLocked() chan struct{} {
	if d.unavailable || (d.cmd != nil && d.stdin != nil && d.stdout != nil) {
		return nil
	}
	if d.starting && d.readyCh != nil {
		return d.readyCh
	}
	d.starting = true
	ch := make(chan struct{})
	d.readyCh = ch
	myGen := d.gen
	go func() {
		defer close(ch)
		ps, err := exec.LookPath("powershell.exe")
		if err != nil {
			d.mu.Lock()
			if d.gen == myGen {
				d.unavailable = true
				d.starting = false
			}
			d.mu.Unlock()
			return
		}
		var cmd *exec.Cmd
		if scriptPath, serr := materializeWinRTOCRWorkerScript(); serr == nil && scriptPath != "" {
			cmd = exec.Command(ps, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", scriptPath)
		} else {
			cmd = exec.Command(ps, "-NoProfile", "-NonInteractive", "-Command", psWinRTOCRWorkerScript)
		}
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: winOCRNoWindow}
		cmd.Stderr = io.Discard
		inPipe, err := cmd.StdinPipe()
		if err != nil {
			d.mu.Lock()
			if d.gen == myGen {
				d.starting = false
			}
			d.mu.Unlock()
			return
		}
		outPipe, err := cmd.StdoutPipe()
		if err != nil {
			_ = inPipe.Close()
			d.mu.Lock()
			if d.gen == myGen {
				d.starting = false
			}
			d.mu.Unlock()
			return
		}
		if err := cmd.Start(); err != nil {
			_ = inPipe.Close()
			d.mu.Lock()
			if d.gen == myGen {
				d.starting = false
			}
			d.mu.Unlock()
			return
		}
		rd := bufio.NewReaderSize(outPipe, 128*1024)
		readyLineCh := make(chan string, 1)
		go func() {
			line, rerr := rd.ReadString('\n')
			if rerr != nil {
				readyLineCh <- "NONE"
				return
			}
			readyLineCh <- strings.TrimSpace(line)
		}()
		select {
		case <-time.After(15 * time.Second):
			_ = inPipe.Close()
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
				_, _ = cmd.Process.Wait()
			}
			d.mu.Lock()
			if d.gen == myGen {
				d.starting = false
			}
			d.mu.Unlock()
		case st := <-readyLineCh:
			if st != "READY" {
				_ = inPipe.Close()
				if cmd.Process != nil {
					_ = cmd.Process.Kill()
					_, _ = cmd.Process.Wait()
				}
				d.mu.Lock()
				if d.gen == myGen {
					d.unavailable = true
					d.starting = false
				}
				d.mu.Unlock()
				return
			}
			d.mu.Lock()
			if d.gen != myGen {
				d.mu.Unlock()
				_ = inPipe.Close()
				if cmd.Process != nil {
					_ = cmd.Process.Kill()
					_, _ = cmd.Process.Wait()
				}
				return
			}
			d.cmd = cmd
			d.stdin = inPipe
			d.stdout = rd
			d.starting = false
			d.mu.Unlock()
		}
	}()
	return ch
}

func (d *winOCRDaemon) recognize(ctx context.Context, imgBytes []byte) ([]ScreenTextItem, error) {
	if len(imgBytes) == 0 {
		return nil, nil
	}
	d.mu.Lock()
	if d.unavailable {
		d.mu.Unlock()
		return nil, nil
	}
	if d.cmd == nil || d.stdin == nil || d.stdout == nil {
		waitCh := d.kickStartLocked()
		d.mu.Unlock()
		if waitCh != nil {
			select {
			case <-waitCh:
			case <-ctx.Done():
				// Do NOT kill the booting OCR daemon on a short per-request deadline!
				return nil, ctx.Err()
			}
		}
		d.mu.Lock()
	}
	if d.unavailable || d.cmd == nil || d.stdin == nil || d.stdout == nil {
		d.mu.Unlock()
		return nil, errors.New("WinRT screen OCR daemon not ready")
	}
	defer d.mu.Unlock()

	reqLine := base64.StdEncoding.EncodeToString(imgBytes) + "\n"
	if _, err := io.WriteString(d.stdin, reqLine); err != nil {
		d.resetLocked()
		return nil, err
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
		// Give the warm worker brief grace to finish writing its line cleanly so we don't kill it on tight deadlines.
		select {
		case r := <-ch:
			if r.err != nil {
				d.resetLocked()
			}
		case <-time.After(350 * time.Millisecond):
			d.resetLocked()
		}
		return nil, ctx.Err()
	case <-time.After(3500 * time.Millisecond):
		d.resetLocked()
		return nil, errors.New("WinRT screen OCR recognition timed out")
	case r := <-ch:
		if r.err != nil {
			d.resetLocked()
			return nil, r.err
		}
		payload, ok := strings.CutPrefix(r.line, "OK:")
		if !ok || payload == "" {
			return nil, nil
		}
		chunks := strings.Split(payload, "\t")
		items := make([]ScreenTextItem, 0, min(160, len(chunks)))
		for _, ck := range chunks {
			if len(items) >= 160 {
				break
			}
			parts := strings.SplitN(ck, "|", 5)
			if len(parts) != 5 {
				continue
			}
			x, _ := strconv.Atoi(parts[0])
			y, _ := strconv.Atoi(parts[1])
			w, _ := strconv.Atoi(parts[2])
			h, _ := strconv.Atoi(parts[3])
			tb, err := base64.StdEncoding.DecodeString(parts[4])
			if err != nil {
				continue
			}
			txt := strings.TrimSpace(string(tb))
			if txt == "" {
				continue
			}
			if runes := []rune(txt); len(runes) > 96 {
				txt = string(runes[:93]) + "..."
			}
			items = append(items, ScreenTextItem{
				Text:   txt,
				ClickX: x + max(1, w)/2,
				ClickY: y + max(1, h)/2,
				X:      x,
				Y:      y,
				Width:  max(1, w),
				Height: max(1, h),
			})
		}
		return items, nil
	}
}

func extractScreenTextItems(ctx context.Context, imgBytes []byte, scaleX, scaleY, offX, offY float64) []ScreenTextItem {
	if len(imgBytes) == 0 {
		return nil
	}
	screenOCRHookMu.RLock()
	hook := screenOCRHook
	screenOCRHookMu.RUnlock()

	var raw []ScreenTextItem
	if hook != nil {
		raw = hook(ctx, imgBytes)
	} else {
		raw, _ = sharedWinOCR.recognize(ctx, imgBytes)
	}
	if len(raw) == 0 {
		return nil
	}
	if scaleX <= 0 {
		scaleX = 1.0
	}
	if scaleY <= 0 {
		scaleY = 1.0
	}
	if scaleX == 1.0 && scaleY == 1.0 && offX == 0 && offY == 0 {
		return raw
	}
	mapped := make([]ScreenTextItem, len(raw))
	for i, it := range raw {
		dx := int(math.Round(offX + float64(it.X)*scaleX))
		dy := int(math.Round(offY + float64(it.Y)*scaleY))
		dw := max(1, int(math.Round(float64(it.Width)*scaleX)))
		dh := max(1, int(math.Round(float64(it.Height)*scaleY)))
		mapped[i] = ScreenTextItem{
			Text:   it.Text,
			ClickX: dx + dw/2,
			ClickY: dy + dh/2,
			X:      dx,
			Y:      dy,
			Width:  dw,
			Height: dh,
		}
	}
	return mapped
}

func extractBridgeScreenTextFromFrameBase64(imgB64 string, scaleX, scaleY, offX, offY float64, args map[string]any, authCtx core.AuthContext) []ScreenTextItem {
	if imgB64 == "" || (!authCtx.IsCloudTextBridge && !boolArg(args, "include_ocr", false)) {
		return nil
	}
	imgBytes, err := base64.StdEncoding.DecodeString(imgB64)
	if err != nil || len(imgBytes) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3500*time.Millisecond)
	defer cancel()
	return extractScreenTextItems(ctx, imgBytes, scaleX, scaleY, offX, offY)
}

// enrichResultWithBridgeScreenText extracts ~38ms local WinRT OCR click targets into the text metadata block
// whenever a cloud text-only MCP proxy (e.g. Gemini Web) strips binary image attachments or caller sets include_ocr=true.
func enrichResultWithBridgeScreenText(res core.ToolResult, args map[string]any, authCtx core.AuthContext) core.ToolResult {
	if res.IsError || (!authCtx.IsCloudTextBridge && !boolArg(args, "include_ocr", false)) {
		return res
	}
	imgB64 := ""
	textIdx := -1
	for i, item := range res.Content {
		if item.Type == "image" && item.Data != "" && imgB64 == "" {
			imgB64 = item.Data
		} else if item.Type == "text" && textIdx == -1 {
			textIdx = i
		}
	}
	if imgB64 == "" || textIdx < 0 {
		return res
	}
	var meta map[string]any
	if json.Unmarshal([]byte(res.Content[textIdx].Text), &meta) != nil || meta == nil {
		return res
	}
	if _, already := meta["screenText"]; already {
		return res
	}
	imgBytes, err := base64.StdEncoding.DecodeString(imgB64)
	if err != nil || len(imgBytes) == 0 {
		return res
	}

	scaleX, scaleY := 1.0, 1.0
	offX, offY := 0.0, 0.0
	if frameObj, ok := meta["frame"].(map[string]any); ok {
		if sx, ok := frameObj["scaleToDesktopX"].(float64); ok && sx > 0 {
			scaleX = sx
		}
		if sy, ok := frameObj["scaleToDesktopY"].(float64); ok && sy > 0 {
			scaleY = sy
		}
		if dr, ok := frameObj["desktopRect"].(map[string]any); ok {
			if rx, ok := dr["x"].(float64); ok {
				offX = rx
			}
			if ry, ok := dr["y"].(float64); ok {
				offY = ry
			}
		}
	} else {
		w, _ := meta["width"].(float64)
		h, _ := meta["height"].(float64)
		ow, _ := meta["originalWidth"].(float64)
		oh, _ := meta["originalHeight"].(float64)
		if w > 0 && ow > 0 {
			scaleX = ow / w
		}
		if h > 0 && oh > 0 {
			scaleY = oh / h
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3500*time.Millisecond)
	items := extractScreenTextItems(ctx, imgBytes, scaleX, scaleY, offX, offY)
	cancel()
	if len(items) == 0 {
		return res
	}
	// Prioritize active-window OCR items first so background windows/taskbar never starve the active app,
	// and also populate compact deduplicated desktopView.extraOCR when desktopView is present.
	var ax, ay, aw, ah int
	if dv, ok := meta["desktopView"].(map[string]any); ok {
		if awMap, ok := dv["activeWindow"].(map[string]any); ok {
			if bArr, ok := awMap["bounds"].([]any); ok && len(bArr) == 4 {
				ax, _ = toIntLoose(bArr[0])
				ay, _ = toIntLoose(bArr[1])
				aw, _ = toIntLoose(bArr[2])
				ah, _ = toIntLoose(bArr[3])
			}
		}
		var uiaElems []FastUIAElement
		if snap := GetLastFastUIASnapshot(); snap != nil && snap.OK {
			uiaElems = snap.Elements
		}
		dedup := PrioritizeAndDedupScreenText(items, ax, ay, aw, ah, uiaElems, 45)
		if len(dedup) > 0 {
			extra := make([]string, 0, len(dedup))
			for _, it := range dedup {
				extra = append(extra, cleanPipeField(it.Text, 48)+" @"+strconv.Itoa(it.ClickX)+","+strconv.Itoa(it.ClickY))
			}
			dv["extraOCR"] = extra
		}
		items = PrioritizeAndDedupScreenText(items, ax, ay, aw, ah, nil, 90)
	}
	meta["screenText"] = items
	if b, merr := json.Marshal(meta); merr == nil {
		cp := make([]core.ContentItem, len(res.Content))
		copy(cp, res.Content)
		cp[textIdx].Text = string(b)
		res.Content = cp
	}
	return res
}

func toIntLoose(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	default:
		return 0, false
	}
}
