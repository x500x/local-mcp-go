package agents

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/x500x/local-mcp-go/internal/core"
)

// codexSteerMu serializes all Codex Desktop UIA steer interactions so concurrent
// agent_dispatch / agent_notify steer requests never race or misclick across threads.
var codexSteerMu sync.Mutex

var (
	codexSteerButtonLabelRe = regexp.MustCompile(`(?i)^(?:引导|引導|steer|guide|今すぐ誘導|지금\s*유도)$`)
	codexDeleteQueueLabelRe = regexp.MustCompile(`(?i)(?:删除队列|刪除佇列|delete\s+queued|remove\s+from\s+queue|remove\s+queued|キューから削除|대기열에서\s*삭제|eliminar\s+de\s+la\s+cola|supprimer\s+de\s+la\s+file|aus\s+der\s+warteschlange)`)
	codexFollowUpModeRe     = regexp.MustCompile(`(?im)^\s*follow_?up_?queue_?mode\s*=\s*["']([a-zA-Z_-]+)["']`)
	taskHeaderNeedleRe      = regexp.MustCompile(`\[Task\s+(task_[a-zA-Z0-9_-]+)`)
)

// CodexQueueUIARow describes one candidate row of text + action buttons inspected in Codex Desktop's queue strip.
type CodexQueueUIARow struct {
	RowText       string   `json:"rowText"`
	ButtonNames   []string `json:"buttonNames"`
	SteerButton   string   `json:"steerButton,omitempty"`
	HasDeletePair bool     `json:"hasDeletePair"`
}

// CodexSteerOptions configures a live UIA steer attempt on a queued Codex Desktop message.
type CodexSteerOptions struct {
	ThreadID     string
	Prompt       string
	DeliveryMode string
	Headless     bool
	HomeDir      string
	Runner       func(ctx context.Context, threadID string, needles []string) (CodexSteerResult, error)
}

// CodexSteerResult reports whether a queued Codex Desktop message was safely steered.
type CodexSteerResult struct {
	Attempted     bool   `json:"attempted"`
	Steered       bool   `json:"steered"`
	Reason        string `json:"reason,omitempty"`
	MatchedNeedle string `json:"matchedNeedle,omitempty"`
	ButtonName    string `json:"buttonName,omitempty"`
}

// ReadCodexDesktopFollowUpMode inspects ~/.codex/config.toml (and desktop state JSON)
// to check whether the user configured `followUpQueueMode = "steer"`.
func ReadCodexDesktopFollowUpMode(homeDir string) string {
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	if homeDir == "" {
		return "queue"
	}
	if raw, err := os.ReadFile(filepath.Join(homeDir, ".codex", "config.toml")); err == nil {
		if m := codexFollowUpModeRe.FindStringSubmatch(string(raw)); len(m) >= 2 {
			mode := strings.ToLower(strings.TrimSpace(m[1]))
			if mode == "steer" || mode == "queue" {
				return mode
			}
		}
	}
	for _, rel := range [][]string{
		{".codex", "desktop-settings.json"},
		{"AppData", "Roaming", "Codex", "Preferences"},
		{"Library", "Application Support", "Codex", "Preferences"},
	} {
		p := filepath.Join(append([]string{homeDir}, rel...)...)
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var obj map[string]any
		if json.Unmarshal(raw, &obj) == nil {
			if v, ok := obj["followUpQueueMode"].(string); ok && strings.EqualFold(strings.TrimSpace(v), "steer") {
				return "steer"
			}
		}
	}
	return "queue"
}

// ExtractSteerPromptNeedles extracts high-specificity text needles (Task ID first, then clean body snippet)
// so UIA steering matches only the exact queued entry belonging to this dispatch.
func ExtractSteerPromptNeedles(prompt string) []string {
	var needles []string
	if m := taskHeaderNeedleRe.FindStringSubmatch(prompt); len(m) >= 2 {
		needles = append(needles, m[1])
	}
	body := prompt
	if inner, ok := StripTaskDeliveryEnvelope(prompt); ok {
		body = inner
	}
	for _, line := range strings.Split(body, "\n") {
		clean := strings.TrimSpace(line)
		if clean == "" || strings.HasPrefix(clean, "[Task ") || clean == TaskDeliveryEndTag {
			continue
		}
		runes := []rune(clean)
		if len(runes) > 36 {
			clean = string(runes[:36])
		}
		if len(runes) >= 4 {
			needles = append(needles, clean)
			break
		}
	}
	return needles
}

// IsPairedCodexSteerRow verifies that a UIA container row holds BOTH a Steer/引导 button AND a paired
// "delete queued message" button, plus matches at least one prompt needle (when needles are provided).
// This prevents accidental clicks on the main composer button or another thread's queue item.
func IsPairedCodexSteerRow(rowText string, buttonNames []string, needles []string) (steerButton string, matchedNeedle string, ok bool) {
	hasDelete := false
	for _, btn := range buttonNames {
		trimmed := strings.TrimSpace(btn)
		if trimmed == "" {
			continue
		}
		if steerButton == "" && codexSteerButtonLabelRe.MatchString(trimmed) {
			steerButton = trimmed
		}
		if codexDeleteQueueLabelRe.MatchString(trimmed) {
			hasDelete = true
		}
	}
	if steerButton == "" || !hasDelete {
		return "", "", false
	}
	if len(needles) == 0 {
		return steerButton, "", true
	}
	lowRow := strings.ToLower(rowText)
	for _, nd := range needles {
		clean := strings.TrimSpace(nd)
		if clean != "" && strings.Contains(lowRow, strings.ToLower(clean)) {
			return steerButton, clean, true
		}
	}
	return "", "", false
}

// ShouldAttemptCodexDesktopSteer reports whether a dispatch/notify should attempt live UIA queue steering.
func ShouldAttemptCodexDesktopSteer(opts CodexSteerOptions) (bool, string) {
	if opts.Headless {
		return false, "headless_mode_respected"
	}
	mode := strings.ToLower(strings.TrimSpace(opts.DeliveryMode))
	switch mode {
	case "steer":
		return true, ""
	case "", "auto":
		if ReadCodexDesktopFollowUpMode(opts.HomeDir) == "steer" {
			return true, ""
		}
		return false, "follow_up_mode_not_steer"
	default:
		return false, "delivery_mode_" + mode
	}
}

// SteerQueuedCodexDesktopMessage safely triggers the paired "Steer / 引导" button on a queued
// Codex Desktop message in a thread-serialized critical section while strictly honoring headless mode.
func SteerQueuedCodexDesktopMessage(ctx context.Context, opts CodexSteerOptions) CodexSteerResult {
	should, skipReason := ShouldAttemptCodexDesktopSteer(opts)
	if !should {
		return CodexSteerResult{Attempted: false, Steered: false, Reason: skipReason}
	}
	if opts.Runner == nil && runtime.GOOS != "windows" {
		return CodexSteerResult{Attempted: false, Steered: false, Reason: "uia_steer_windows_only"}
	}

	codexSteerMu.Lock()
	defer codexSteerMu.Unlock()

	// Re-check context after acquiring the steer mutex so cancelled tasks never click late.
	if ctx.Err() != nil {
		return CodexSteerResult{Attempted: false, Steered: false, Reason: "context_cancelled"}
	}
	needles := ExtractSteerPromptNeedles(opts.Prompt)
	if len(needles) == 0 {
		return CodexSteerResult{Attempted: false, Steered: false, Reason: "missing_prompt_needles"}
	}

	if opts.Runner != nil {
		res, err := opts.Runner(ctx, opts.ThreadID, needles)
		if err != nil {
			return CodexSteerResult{Attempted: true, Steered: false, Reason: err.Error()}
		}
		res.Attempted = true
		return res
	}

	return invokeWindowsCodexQueueSteerUIA(ctx, needles)
}

func invokeWindowsCodexQueueSteerUIA(ctx context.Context, needles []string) CodexSteerResult {
	needlesJSON, _ := json.Marshal(needles)
	b64Needles := base64.StdEncoding.EncodeToString(needlesJSON)

	ps := fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes
$needles = [System.Text.Encoding]::UTF8.GetString([System.Convert]::FromBase64String('%s')) | ConvertFrom-Json
$root = [System.Windows.Automation.AutomationElement]::RootElement
$wins = $root.FindAll([System.Windows.Automation.TreeScope]::Children, [System.Windows.Automation.Condition]::TrueCondition)
$codexWin = $null
foreach ($w in $wins) {
  try {
    $proc = (Get-Process -Id $w.Current.ProcessId -ErrorAction SilentlyContinue).ProcessName
    if ($proc -match '^(?i)codex$') { $codexWin = $w; break }
  } catch {}
}
if ($null -eq $codexWin) {
  @{ steered = $false; reason = 'codex_desktop_window_not_found' } | ConvertTo-Json -Compress
  exit 0
}
$btnCond = New-Object System.Windows.Automation.PropertyCondition([System.Windows.Automation.AutomationElement]::ControlTypeProperty, [System.Windows.Automation.ControlType]::Button)
$buttons = $codexWin.FindAll([System.Windows.Automation.TreeScope]::Descendants, $btnCond)
$walker = [System.Windows.Automation.TreeWalker]::ControlViewWalker
foreach ($btn in $buttons) {
  try {
    $bName = [string]$btn.Current.Name
    if ($bName -notmatch '^(?i)(引导|引導|Steer|Guide|今すぐ誘導|지금\s*유도)$') { continue }
    $row = $walker.GetParent($btn)
    if ($null -eq $row) { continue }
    $sibBtns = $row.FindAll([System.Windows.Automation.TreeScope]::Descendants, $btnCond)
    $hasDel = $false
    foreach ($sb in $sibBtns) {
      $sn = [string]$sb.Current.Name
      if ($sn -match '(?i)(删除队列|刪除佇列|Delete queued|Remove from queue|Remove queued|キューから削除|대기열에서\s*삭제)') { $hasDel = $true; break }
    }
    if (-not $hasDel) { continue }
    $allEls = $row.FindAll([System.Windows.Automation.TreeScope]::Descendants, [System.Windows.Automation.Condition]::TrueCondition)
    $texts = @([string]$row.Current.Name)
    foreach ($el in $allEls) {
      $n = [string]$el.Current.Name
      if ($n) { $texts += $n }
    }
    $joined = ($texts -join ' ').ToLower()
    $matched = ''
    foreach ($nd in $needles) {
      $ndl = ([string]$nd).ToLower()
      if ($ndl -and $joined.Contains($ndl)) { $matched = [string]$nd; break }
    }
    if (-not $matched) { continue }
    $inv = $null
    if ($btn.TryGetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern, [ref]$inv)) {
      $inv.Invoke()
      @{ steered = $true; buttonName = $bName; matchedNeedle = $matched } | ConvertTo-Json -Compress
      exit 0
    }
  } catch {}
}
@{ steered = $false; reason = 'paired_steer_row_not_found' } | ConvertTo-Json -Compress
`, b64Needles)

	tctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	cmd := exec.CommandContext(tctx, "powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", ps)
	core.PrepareProcTree(cmd)
	core.HideWindow(cmd)
	cmd.Env = core.BuildSilentCLIEnv(nil)
	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	if err := cmd.Start(); err != nil {
		return CodexSteerResult{Attempted: true, Steered: false, Reason: err.Error()}
	}
	pt := core.AttachProcTree(cmd)
	err := cmd.Wait()
	if pt != nil {
		if tctx.Err() != nil {
			pt.Kill()
		} else {
			pt.Close()
		}
	}
	if err != nil {
		return CodexSteerResult{Attempted: true, Steered: false, Reason: err.Error()}
	}
	var parsed struct {
		Steered       bool   `json:"steered"`
		Reason        string `json:"reason"`
		ButtonName    string `json:"buttonName"`
		MatchedNeedle string `json:"matchedNeedle"`
	}
	if json.Unmarshal(bytes.TrimSpace(outBuf.Bytes()), &parsed) != nil {
		return CodexSteerResult{Attempted: true, Steered: false, Reason: "invalid_uia_json"}
	}
	return CodexSteerResult{
		Attempted:     true,
		Steered:       parsed.Steered,
		Reason:        parsed.Reason,
		ButtonName:    parsed.ButtonName,
		MatchedNeedle: parsed.MatchedNeedle,
	}
}
