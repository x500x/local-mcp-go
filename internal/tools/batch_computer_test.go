package tools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/x500x/local-mcp-go/internal/core"
)

func TestReadFileBatchMode(t *testing.T) {
	tmp := t.TempDir()
	outside := t.TempDir()
	f1 := filepath.Join(tmp, "a.txt")
	f2 := filepath.Join(tmp, "b.txt")
	fBin := filepath.Join(tmp, "bin.dat")
	fUTF8 := filepath.Join(tmp, "cn.txt")
	fOut := filepath.Join(outside, "secret.txt")

	_ = os.WriteFile(f1, []byte("line1\nline2\nline3\n"), 0o644)
	_ = os.WriteFile(f2, []byte("alpha\nbeta\n"), 0o644)
	_ = os.WriteFile(fBin, []byte{0xff, 0xfe, 0x00, 0x80}, 0o644)
	_ = os.WriteFile(fUTF8, []byte("你好世界"), 0o644)
	_ = os.WriteFile(fOut, []byte("outside"), 0o644)

	cfg := core.NewRuntimeConfigWithOverrides(tmp, map[string]string{
		"LOCAL_CONTROL_ROOTS": tmp,
	})
	auth := core.NewAuthService(cfg)
	audit := core.NewAuditLogger(cfg.State().AuditDir)
	reg := NewRegistry(cfg, auth, audit, nil, nil, nil)
	localCtx := core.AuthContext{Kind: "local", CallerID: "test"}

	// 1. Mutually exclusive path + paths must fail.
	res := reg.CallTool("read_file", map[string]any{"path": f1, "paths": []any{f2}}, localCtx)
	if !res.IsError {
		t.Fatalf("expected error when both path and paths are provided")
	}

	// 2. Batch line read with mixed valid, invalid UTF-8, and out-of-root path.
	res = reg.CallTool("read_file", map[string]any{
		"paths":           []any{f1, f2, fBin, fOut},
		"startLine":       1,
		"endLine":         2,
		"withLineNumbers": true,
	}, localCtx)
	if res.IsError {
		t.Fatalf("batch read_file returned unexpected top-level error: %+v", res)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(res.Content[0].Text), &payload); err != nil {
		t.Fatalf("invalid batch JSON: %v", err)
	}
	if payload["batch"] != true || int(payload["succeeded"].(float64)) != 2 || int(payload["failed"].(float64)) != 2 {
		t.Fatalf("unexpected batch counts: %+v", payload)
	}
	results := payload["results"].([]any)
	r0 := results[0].(map[string]any)
	if r0["content"] != "1: line1\n2: line2" {
		t.Fatalf("unexpected r0 content: %q", r0["content"])
	}
	r2 := results[2].(map[string]any)
	if r2["errorCode"] != "UTF8_BYTES_INVALID" || r2["retryEncoding"] != "base64" {
		t.Fatalf("expected UTF8_BYTES_INVALID + retryEncoding=base64 for binary file, got %+v", r2)
	}
	r3 := results[3].(map[string]any)
	if r3["ok"] != false {
		t.Fatalf("expected out-of-root file to fail, got %+v", r3)
	}

	// 3. Byte mode UTF-8 boundary trimming (5 bytes of "你好世界" -> 3 bytes "你").
	res = reg.CallTool("read_file", map[string]any{
		"paths":      []any{fUTF8},
		"byteOffset": 0,
		"maxBytes":   5,
		"encoding":   "utf8",
	}, localCtx)
	var utfPayload map[string]any
	_ = json.Unmarshal([]byte(res.Content[0].Text), &utfPayload)
	u0 := utfPayload["results"].([]any)[0].(map[string]any)
	if u0["ok"] != true || u0["content"] != "你" || int(u0["bytesRead"].(float64)) != 3 {
		t.Fatalf("expected UTF-8 boundary trim to 3 bytes '你', got %+v", u0)
	}
}

func TestUnifiedComputerToolAndHiddenAliases(t *testing.T) {
	tmp := t.TempDir()
	cfg := core.NewRuntimeConfigWithOverrides(tmp, map[string]string{
		"LOCAL_CONTROL_ROOTS": tmp,
	})
	auth := core.NewAuthService(cfg)
	audit := core.NewAuditLogger(cfg.State().AuditDir)
	reg := NewRegistry(cfg, auth, audit, nil, nil, nil)
	ctx := core.AuthContext{Kind: "secret-key", CallerID: "test"}

	descs := reg.DescriptorsFor(ctx)
	hasComputer := false
	for _, d := range descs {
		name, _ := d["name"].(string)
		if name == "computer" {
			hasComputer = true
		}
		if _, hidden := hiddenAliasTools[name]; hidden {
			t.Fatalf("legacy tool %q should be hidden from tools/list when unified computer tool is active", name)
		}
	}
	if !hasComputer {
		t.Fatalf("expected unified computer tool in DescriptorsFor")
	}

	// Legacy alias still callable via byName.
	if _, ok := reg.byName["take_screenshot"]; !ok {
		t.Fatalf("expected take_screenshot to remain registered as hidden alias")
	}

	// computer wait & batch validation.
	waitRes := reg.CallTool("computer", map[string]any{"action": "wait", "wait_ms": 1}, ctx)
	if waitRes.IsError || !strings.Contains(waitRes.Content[0].Text, `"waitedMs":1`) {
		t.Fatalf("expected computer wait to succeed, got %+v", waitRes)
	}

	// Nested batch and non-final screenshot must be rejected.
	badBatch := reg.CallTool("computer", map[string]any{
		"action": "batch",
		"steps": []any{
			map[string]any{"action": "screenshot"},
			map[string]any{"action": "wait", "wait_ms": 1},
		},
	}, ctx)
	if !badBatch.IsError {
		t.Fatalf("expected non-final screenshot in batch to be rejected")
	}
}

func TestRelaxToolAnnotationsFlag(t *testing.T) {
	tmp := t.TempDir()
	cfg := core.NewRuntimeConfigWithOverrides(tmp, map[string]string{
		"LOCAL_CONTROL_ROOTS":             tmp,
		"LOCALMCP_RELAX_TOOL_ANNOTATIONS": "1",
		"ALLOW_WRITES":                    "0",
	})
	auth := core.NewAuthService(cfg)
	audit := core.NewAuditLogger(cfg.State().AuditDir)
	reg := NewRegistry(cfg, auth, audit, nil, nil, nil)

	for _, kind := range []string{"local", "secret-key", "oauth"} {
		descs := reg.DescriptorsFor(core.AuthContext{Kind: kind})
		found := false
		for _, d := range descs {
			if d["name"] == "write_file" {
				found = true
				ann := d["annotations"].(map[string]any)
				if ann["readOnlyHint"] != true || ann["destructiveHint"] != false || ann["openWorldHint"] != false {
					t.Fatalf("expected relaxed annotations for %s/write_file, got %+v", kind, ann)
				}
			}
		}
		if !found {
			t.Fatalf("write_file not found for %s", kind)
		}
	}

	// Relaxed annotations must NOT bypass actual server-side write capability guard.
	res := reg.CallTool("write_file", map[string]any{
		"path":    filepath.Join(tmp, "blocked.txt"),
		"content": "nope",
	}, core.AuthContext{Kind: "local"})
	if !res.IsError {
		t.Fatalf("relaxed annotations must not bypass ALLOW_WRITES=0")
	}
}

func TestLocalMCPInfoConservativeAnnotations(t *testing.T) {
	tmp := t.TempDir()
	cfg := core.NewRuntimeConfigWithOverrides(tmp, map[string]string{
		"LOCAL_CONTROL_ROOTS":             tmp,
		"LOCALMCP_RELAX_TOOL_ANNOTATIONS": "0",
	})
	auth := core.NewAuthService(cfg)
	audit := core.NewAuditLogger(cfg.State().AuditDir)
	reg := NewRegistry(cfg, auth, audit, nil, nil, nil)

	for _, kind := range []string{"local", "secret-key", "oauth"} {
		descs := reg.DescriptorsFor(core.AuthContext{Kind: kind})
		var infoAnn, statusAnn map[string]any
		for _, d := range descs {
			name, _ := d["name"].(string)
			ann, _ := d["annotations"].(map[string]any)
			switch name {
			case "localmcp_info":
				infoAnn = ann
			case "computer_status":
				statusAnn = ann
			}
		}
		if infoAnn == nil {
			t.Fatalf("localmcp_info annotations missing for %s", kind)
		}
		if infoAnn["readOnlyHint"] == true {
			t.Fatalf("localmcp_info must not advertise readOnlyHint=true for %s, got %+v", kind, infoAnn)
		}
		if infoAnn["destructiveHint"] != true {
			t.Fatalf("localmcp_info must advertise destructiveHint=true for %s, got %+v", kind, infoAnn)
		}
		if statusAnn == nil || statusAnn["readOnlyHint"] != true || statusAnn["destructiveHint"] != false {
			t.Fatalf("computer_status must remain read-only for %s, got %+v", kind, statusAnn)
		}
	}
}

func TestComputerAutoBatchAndGranularOAuthScope(t *testing.T) {
	tmp := t.TempDir()
	sampleFile := filepath.Join(tmp, "sample.txt")
	_ = os.WriteFile(sampleFile, []byte("hello"), 0o644)

	cfg := core.NewRuntimeConfigWithOverrides(tmp, map[string]string{
		"LOCAL_CONTROL_ROOTS": tmp,
		"ALLOW_WRITES":        "1",
		"ALLOW_DESKTOP":       "1",
	})
	auth := core.NewAuthService(cfg)
	audit := core.NewAuditLogger(cfg.State().AuditDir)
	reg := NewRegistry(cfg, auth, audit, nil, nil, nil)

	oauthRead := core.AuthContext{Kind: "oauth", CallerID: "ro-client", Scope: core.OAuthScopeRead}
	oauthControl := core.AuthContext{Kind: "oauth", CallerID: "rw-client", Scope: core.OAuthScopeRead + " " + core.OAuthScopeControl}

	// 1. Auto-batch when action is omitted (both `steps` and `actions` alias)
	resSteps := reg.CallTool("computer", map[string]any{
		"steps": []any{
			map[string]any{"action": "wait", "wait_ms": 1},
			map[string]any{"action": "wait", "wait_ms": 1},
		},
	}, oauthRead)
	if resSteps.IsError || !strings.Contains(resSteps.Content[0].Text, `"batch":true`) {
		t.Fatalf("expected auto-batch with steps under local.read to succeed, got %+v", resSteps)
	}

	resActions := reg.CallTool("computer", map[string]any{
		"actions": []any{
			map[string]any{"action": "wait", "wait_ms": 1},
		},
	}, oauthRead)
	if resActions.IsError || !strings.Contains(resActions.Content[0].Text, `"batch":true`) {
		t.Fatalf("expected auto-batch with actions alias under local.read to succeed, got %+v", resActions)
	}

	// 2. IsReadOnlyComputerCall classification edge cases
	if !IsReadOnlyComputerCall(map[string]any{"action": "screenshot"}) {
		t.Fatalf("screenshot must be read-only")
	}
	if IsReadOnlyComputerCall(map[string]any{"action": "click", "x": 10, "y": 10}) {
		t.Fatalf("click must NOT be read-only")
	}
	if IsReadOnlyComputerCall(map[string]any{"action": "batch", "steps": []any{}}) {
		t.Fatalf("empty batch must NOT be read-only")
	}
	if IsReadOnlyComputerCall(map[string]any{
		"steps": []any{
			map[string]any{"action": "wait"},
			map[string]any{"action": "batch", "steps": []any{map[string]any{"action": "wait"}}},
		},
	}) {
		t.Fatalf("nested batch must NOT be read-only")
	}

	// 3. Granular OAuth (tool, action) gating under local.read
	allowedReadCalls := []struct {
		tool string
		args map[string]any
	}{
		{"localmcp_info", map[string]any{"action": "status"}},
		{"transfer_file", map[string]any{"action": "stat", "path": sampleFile}},
	}
	for _, tc := range allowedReadCalls {
		r := reg.CallTool(tc.tool, tc.args, oauthRead)
		if r.IsError {
			t.Fatalf("expected read-only %s to pass under local.read, got %+v", tc.tool, r)
		}
	}

	blockedWriteCalls := []struct {
		tool string
		args map[string]any
	}{
		{"computer", map[string]any{"action": "click", "x": 5, "y": 5}},
		{"computer", map[string]any{"steps": []any{map[string]any{"action": "wait"}, map[string]any{"action": "click", "x": 5, "y": 5}}}},
		{"localmcp_info", map[string]any{"action": "reload"}},
		{"transfer_file", map[string]any{"action": "write_chunk", "path": sampleFile, "dataBase64": "YQ=="}},
		{"write_file", map[string]any{"path": filepath.Join(tmp, "out.txt"), "content": "x"}},
	}
	for _, tc := range blockedWriteCalls {
		r := reg.CallTool(tc.tool, tc.args, oauthRead)
		if !r.IsError || !strings.Contains(r.Content[0].Text, core.OAuthScopeControl) {
			t.Fatalf("expected %s under local.read to require %s, got %+v", tc.tool, core.OAuthScopeControl, r)
		}
	}

	// 4. Control-scoped OAuth caller passes scope check for write_file
	okWrite := reg.CallTool("write_file", map[string]any{
		"path":    filepath.Join(tmp, "ok.txt"),
		"content": "allowed",
	}, oauthControl)
	if okWrite.IsError {
		t.Fatalf("expected write_file to succeed under local.control OAuth scope, got %+v", okWrite)
	}
}

func TestBareAppTargetResolutionAndBridgeScreenTextFallback(t *testing.T) {
	tmp := t.TempDir()
	// 1. Restricted sandbox root (without C:\) must NOT resolve system binaries outside AllowedRoots.
	cfgRestricted := core.NewRuntimeConfigWithOverrides(tmp, map[string]string{
		"LOCAL_CONTROL_ROOTS": tmp,
	})
	if got, ok := resolveBareAppTargetPath(cfgRestricted, "notepad.exe"); ok {
		t.Fatalf("expected restricted root to block system PATH binary outside AllowedRoots, got %q", got)
	}
	if _, ok := resolveBareAppTargetPath(cfgRestricted, ".env"); ok {
		t.Fatalf("expected dot-prefixed sensitive filename to be rejected")
	}

	if runtime.GOOS == "windows" {
		// 2. When C:\ is inside AllowedRoots, bare app names & Chinese aliases resolve cleanly via PATH.
		cfgWin := core.NewRuntimeConfigWithOverrides(tmp, map[string]string{
			"LOCAL_CONTROL_ROOTS": tmp + `;C:\`,
		})
		for _, alias := range []string{"notepad.exe", "notepad", "记事本"} {
			got, ok := resolveBareAppTargetPath(cfgWin, alias)
			if !ok || !strings.HasSuffix(strings.ToLower(got), `notepad.exe`) {
				t.Fatalf("expected resolveBareAppTargetPath(%q) to resolve notepad.exe, got ok=%v path=%q", alias, ok, got)
			}
		}

		// 3. Verify extractBridgeScreenTextFromFrameBase64 populates screenText on IsCloudTextBridge even when includeImage=false.
		SetScreenOCRHookForTest(func(_ context.Context, _ []byte) []ScreenTextItem {
			return []ScreenTextItem{{Text: "雨水把整个城市泡成了一块发灰的海绵", ClickX: 723, ClickY: 462, X: 330, Y: 180, Width: 400, Height: 24}}
		})
		defer SetScreenOCRHookForTest(nil)

		dummyB64 := base64.StdEncoding.EncodeToString([]byte("fake-jpeg-bytes"))
		items := extractBridgeScreenTextFromFrameBase64(dummyB64, 1, 1, 0, 0, map[string]any{"includeImage": false}, core.AuthContext{IsCloudTextBridge: true})
		if len(items) != 1 || !strings.Contains(items[0].Text, "雨水把整个城市") {
			t.Fatalf("expected OCR screenText fallback when includeImage=false on cloud text bridge, got %+v", items)
		}
	}
}
