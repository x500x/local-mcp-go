package core

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPreLoginServiceBuilders(t *testing.T) {
	plist := BuildMacOSPreLoginPlist("/usr/local/bin/localmcp", "/Users/alice/work", "alice")
	for _, want := range []string{
		macOSPreLoginLabel,
		"<key>UserName</key><string>alice</string>",
		"<string>/usr/local/bin/localmcp</string>",
		"<string>--no-tray</string>",
		"<string>--no-open</string>",
		"<string>--resume</string>",
		"<key>RunAtLoad</key><true/>",
	} {
		if !strings.Contains(plist, want) {
			t.Fatalf("macOS plist missing %q:\n%s", want, plist)
		}
	}

	unit := BuildLinuxPreLoginUnit("/usr/local/bin/localmcp", "/home/alice/work", "alice")
	for _, want := range []string{
		"User=alice",
		`WorkingDirectory="/home/alice/work"`,
		`ExecStart="/usr/local/bin/localmcp" start --no-tray --no-open --resume`,
		"WantedBy=multi-user.target",
	} {
		if !strings.Contains(unit, want) {
			t.Fatalf("Linux unit missing %q:\n%s", want, unit)
		}
	}
}

func TestInitializeIncludesWebsiteURLAndFeedbackInstructions(t *testing.T) {
	tmp := t.TempDir()
	rc := NewRuntimeConfigWithOverrides(tmp, map[string]string{
		"LOCAL_CONTROL_ROOTS": tmp,
	})
	auth := NewAuthService(rc)
	h := stubMCPHandler{}

	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","clientInfo":{"name":"test-client","version":"1.0"}}}`
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	HandleMCPRPC(rec, req, h, auth, AuthContext{Kind: "local", CallerID: "test"})

	var rpc struct {
		Result struct {
			ServerInfo struct {
				WebsiteURL string `json:"websiteUrl"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rpc); err != nil {
		t.Fatalf("unmarshal initialize response: %v", err)
	}
	if rpc.Result.ServerInfo.WebsiteURL != MCPServerWebsiteURL {
		t.Fatalf("expected serverInfo.websiteUrl=%q, got %q", MCPServerWebsiteURL, rpc.Result.ServerInfo.WebsiteURL)
	}

	instr := BuildServerInstructions(rc)
	if !strings.Contains(instr, MCPServerWebsiteURL) || !strings.Contains(instr, MCPServerIssuesURL) {
		t.Fatalf("expected BuildServerInstructions to include repo and issues URLs, got:\n%s", instr)
	}
}

func TestValidateToolEnvLimits(t *testing.T) {
	okEnv, err := ValidateToolEnv(map[string]any{"FOO_BAR": "baz"})
	if err != nil || okEnv["FOO_BAR"] != "baz" {
		t.Fatalf("expected valid env, got %v err=%v", okEnv, err)
	}
	if _, err := ValidateToolEnv(map[string]any{"SECRET_KEY": "x"}); err == nil {
		t.Fatalf("expected SECRET_KEY to be rejected")
	}
	if _, err := ValidateToolEnv(map[string]any{"BAD-KEY": "x"}); err == nil {
		t.Fatalf("expected BAD-KEY to be rejected")
	}
	if _, err := ValidateToolEnv(map[string]any{"BIG": strings.Repeat("a", maxToolEnvValueBytes+1)}); err == nil {
		t.Fatalf("expected oversized value to be rejected")
	}
}
