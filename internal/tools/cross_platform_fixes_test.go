package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/x500x/local-mcp-go/internal/agents"
	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/sessions"
)

func TestParseDesktopJXAOutputPropagatesFailures(t *testing.T) {
	_, err := parseDesktopJXAOutput([]byte(`{"ok":false,"error":"Target window not found"}`), nil)
	if err == nil || !strings.Contains(err.Error(), "Target window not found") {
		t.Fatalf("expected error from ok:false JXA output, got %v", err)
	}

	res, err := parseDesktopJXAOutput([]byte(`{"ok":true,"action":"close","process":"Safari"}`), nil)
	if err != nil {
		t.Fatalf("unexpected error on ok:true JXA output: %v", err)
	}
	m, _ := res.(map[string]any)
	if m["process"] != "Safari" {
		t.Fatalf("unexpected parsed result: %+v", res)
	}
}

func TestFormatWmctrlHexID(t *testing.T) {
	if got := formatWmctrlHexID("41943045"); got != "0x2800005" {
		t.Fatalf("formatWmctrlHexID(41943045) = %q, want 0x2800005", got)
	}
	if got := formatWmctrlHexID("0x2800005"); got != "0x2800005" {
		t.Fatalf("formatWmctrlHexID(0x2800005) = %q, want 0x2800005", got)
	}
}

func TestShizukuEnvAndStrictWrapping(t *testing.T) {
	wrapped := wrapShizukuArgvWithEnv([]string{"sh", "-c", "echo hi"}, map[string]string{
		"Z_VAR": "last",
		"A_VAR": "first",
	})
	want := []string{"/system/bin/env", "A_VAR=first", "Z_VAR=last", "sh", "-c", "echo hi"}
	if !reflect.DeepEqual(wrapped, want) {
		t.Fatalf("wrapShizukuArgvWithEnv = %v, want %v", wrapped, want)
	}
	if s := buildShizukuShellScript("echo ok", true); !strings.HasPrefix(s, "set -eu\n") {
		t.Fatalf("expected set -eu prefix when strict=true, got %q", s)
	}
	if s := buildShizukuShellScript("echo ok", false); s != "echo ok" {
		t.Fatalf("expected unmodified script when strict=false, got %q", s)
	}

	// Verify run_shell & run_command forward env + strict through Android Shizuku bridge
	var lastShizukuCmd []string
	var lastShizukuEnv map[string]string
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(`{"ok":true,"shizuku":true,"shizukuGranted":true,"shizukuUid":2000}`))
		case "/shizuku/exec":
			var body struct {
				Command []string          `json:"command"`
				Env     map[string]string `json:"env"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			lastShizukuCmd = body.Command
			lastShizukuEnv = body.Env
			_, _ = w.Write([]byte(`{"ok":true,"uid":2000,"exitCode":0,"stdout":"done","stderr":""}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer bridge.Close()

	workDir := t.TempDir()
	t.Setenv("LOCALMCP_ANDROID_BRIDGE", bridge.URL)
	cfg := core.NewRuntimeConfigWithOverrides(workDir, map[string]string{
		"LOCAL_CONTROL_ROOTS": workDir,
		"ALLOW_SHELL":         "1",
		"ALLOW_UNSAFE_SHELL":  "1",
		"ALLOW_WRITES":        "1",
	})
	auth := core.NewAuthService(cfg)
	audit := core.NewAuditLogger(cfg.State().ArtifactDir)
	idx := sessions.NewIndex(cfg.State().ArtifactDir)
	hub := agents.NewHub(cfg, idx)
	sysTools := buildSystemTools(cfg, auth, audit, hub, nil, nil)
	toolMap := map[string]ToolDef{}
	for _, td := range sysTools {
		toolMap[td.Name] = td
	}

	res := toolMap["run_shell"].Handler(map[string]any{
		"command": "echo $FOO",
		"strict":  true,
		"env":     map[string]any{"FOO": "bar_val"},
	}, core.AuthContext{Kind: "local", CallerID: "test"})
	if res.IsError {
		t.Fatalf("run_shell Shizuku returned error: %+v", res)
	}
	if len(lastShizukuCmd) < 5 || lastShizukuCmd[0] != "/system/bin/env" || lastShizukuCmd[1] != "FOO=bar_val" || !strings.HasPrefix(lastShizukuCmd[4], "set -eu\n") {
		t.Fatalf("expected Shizuku run_shell to wrap /system/bin/env + set -eu, got %v", lastShizukuCmd)
	}
	if lastShizukuEnv["FOO"] != "bar_val" {
		t.Fatalf("expected Shizuku payload env FOO=bar_val, got %+v", lastShizukuEnv)
	}

	lastShizukuCmd = nil
	resCmd := toolMap["run_command"].Handler(map[string]any{
		"command": []any{"id"},
		"env":     map[string]any{"CUSTOM_TOKEN": "123"},
	}, core.AuthContext{Kind: "local", CallerID: "test"})
	if resCmd.IsError {
		t.Fatalf("run_command Shizuku returned error: %+v", resCmd)
	}
	if len(lastShizukuCmd) != 3 || lastShizukuCmd[0] != "/system/bin/env" || lastShizukuCmd[1] != "CUSTOM_TOKEN=123" || lastShizukuCmd[2] != "id" {
		t.Fatalf("expected Shizuku run_command to wrap /system/bin/env, got %v", lastShizukuCmd)
	}
}

func TestProcessTreeTimeoutKillsGrandchildrenAndDrainsPipes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 450*time.Millisecond)
	defer cancel()

	start := time.Now()
	var exe string
	var argv []string
	if runtime.GOOS == "windows" {
		p, err := exec.LookPath("powershell.exe")
		if err != nil {
			t.Skip("powershell.exe unavailable")
		}
		exe = p
		// Spawn a background child inheriting stdout/stderr and block parent so timeout triggers tree kill.
		argv = []string{"-NoLogo", "-NoProfile", "-Command", "ping.exe -n 30 127.0.0.1"}
	} else {
		exe = "/bin/sh"
		argv = []string{"-c", "sleep 30 & wait"}
	}

	_, _, code, timedOut := runExecOnCurrentDesktop(ctx, exe, argv, t.TempDir(), true, core.ChildEnvironment())
	elapsed := time.Since(start)
	if !timedOut || code != 124 {
		t.Fatalf("expected timedOut=true exitCode=124, got timedOut=%v code=%d", timedOut, code)
	}
	if elapsed > 6*time.Second {
		t.Fatalf("process tree timeout hung waiting for child pipes (%v)", elapsed)
	}
}
