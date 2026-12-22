package tools

import (
	"runtime"
	"strings"
	"testing"

	"github.com/x500x/local-mcp-go/internal/core"
)

func TestRunShellConsolidationStrictModeAndEnv(t *testing.T) {
	tmp := t.TempDir()
	cfg := core.NewRuntimeConfigWithOverrides(tmp, map[string]string{
		"LOCAL_CONTROL_ROOTS": tmp,
		"ALLOW_SHELL":         "1",
		"ALLOW_UNSAFE_SHELL":  "1",
	})
	auth := core.NewAuthService(cfg)
	audit := core.NewAuditLogger(cfg.State().AuditDir)
	reg := NewRegistry(cfg, auth, audit, nil, nil, nil)
	ctx := core.AuthContext{Kind: "local", CallerID: "test"}

	// 1. run_powershell and run_applescript must be hidden from tools/list, while run_shell is visible.
	descs := reg.DescriptorsFor(ctx)
	visible := map[string]bool{}
	for _, d := range descs {
		if name, ok := d["name"].(string); ok {
			visible[name] = true
		}
	}
	if !visible["run_shell"] || !visible["run_command"] {
		t.Fatalf("expected run_shell and run_command to be visible")
	}
	if visible["run_powershell"] || visible["run_applescript"] {
		t.Fatalf("expected run_powershell and run_applescript to be hidden aliases, got visible=%v", visible)
	}

	// 2. env validation must reject reserved keys and invalid names.
	badRes := reg.CallTool("run_shell", map[string]any{
		"command": "echo hi",
		"env":     map[string]any{"LD_PRELOAD": "/tmp/evil.so"},
	}, ctx)
	if !badRes.IsError || !strings.Contains(badRes.Content[0].Text, "reserved") {
		t.Fatalf("expected reserved env key to be rejected, got %+v", badRes)
	}

	badName := reg.CallTool("run_shell", map[string]any{
		"command": "echo hi",
		"env":     map[string]any{"123BAD": "x"},
	}, ctx)
	if !badName.IsError {
		t.Fatalf("expected invalid env key name to be rejected, got %+v", badName)
	}

	// 3. shell=applescript on non-macOS must return a clear platform error.
	if runtime.GOOS != "darwin" {
		asRes := reg.CallTool("run_shell", map[string]any{
			"shell":   "applescript",
			"command": `return "hi"`,
		}, ctx)
		if !asRes.IsError || !strings.Contains(asRes.Content[0].Text, "macOS") {
			t.Fatalf("expected macOS-only error for shell=applescript, got %+v", asRes)
		}
	}

	// 4. Valid env + strict mode execution + hidden run_powershell alias (on Windows).
	if runtime.GOOS == "windows" {
		envRes := reg.CallTool("run_shell", map[string]any{
			"shell":   "powershell",
			"cwd":     tmp,
			"command": "Write-Output $env:LOCALMCP_TEST_VAR",
			"env":     map[string]any{"LOCALMCP_TEST_VAR": "hello-env-2026"},
		}, ctx)
		if envRes.IsError || !strings.Contains(envRes.Content[0].Text, "hello-env-2026") {
			t.Fatalf("expected run_shell to pass custom env, got %+v", envRes)
		}

		// Strict mode (default true) catches undefined variable access.
		strictFail := reg.CallTool("run_shell", map[string]any{
			"shell":   "powershell",
			"cwd":     tmp,
			"command": "Write-Output $neverDefinedVar123",
		}, ctx)
		if !strings.Contains(strictFail.Content[0].Text, `"exitCode":1`) && !strings.Contains(strictFail.Content[0].Text, "cannot be retrieved because it has not been set") {
			t.Fatalf("expected strict mode to fail on undefined variable, got %+v", strictFail)
		}

		// strict=false escape hatch allows undefined variable access.
		nonStrict := reg.CallTool("run_shell", map[string]any{
			"shell":   "powershell",
			"cwd":     tmp,
			"strict":  false,
			"command": "Write-Output \"ok:$neverDefinedVar123\"",
		}, ctx)
		if nonStrict.IsError || !strings.Contains(nonStrict.Content[0].Text, `"exitCode":0`) {
			t.Fatalf("expected strict=false to succeed, got %+v", nonStrict)
		}

		// Hidden run_powershell alias remains callable.
		aliasRes := reg.CallTool("run_powershell", map[string]any{
			"cwd":    tmp,
			"script": "Write-Output 'alias-ok'",
		}, ctx)
		if aliasRes.IsError || !strings.Contains(aliasRes.Content[0].Text, "alias-ok") {
			t.Fatalf("expected hidden run_powershell alias to work, got %+v", aliasRes)
		}
	}
}
