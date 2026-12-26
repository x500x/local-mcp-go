package core

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

func encodeUTF16(s string, bigEndian bool) []byte {
	u16 := utf16.Encode([]rune(s))
	out := make([]byte, 2+len(u16)*2)
	if bigEndian {
		out[0], out[1] = 0xFE, 0xFF
		for i, v := range u16 {
			binary.BigEndian.PutUint16(out[2+i*2:], v)
		}
	} else {
		out[0], out[1] = 0xFF, 0xFE
		for i, v := range u16 {
			binary.LittleEndian.PutUint16(out[2+i*2:], v)
		}
	}
	return out
}

func TestParseDotEnvBOMAndComments(t *testing.T) {
	dir := t.TempDir()

	// 1. UTF-8 BOM + inline comments + export with tabs + '#' inside tokens
	utf8BOM := append([]byte{0xEF, 0xBB, 0xBF}, []byte(
		"PORT=19001 # custom port\r\n"+
			"export\tALLOW_WRITES=true # enable writes\r\n"+
			"SECRET_KEY=tok#with#hash\r\n"+
			"MCP_SERVER_NAME=\"My # Node\" # trailing comment\r\n"+
			"SINGLE_Q='keep # literal' # comment\r\n",
	)...)
	pUTF8 := filepath.Join(dir, "utf8bom.env")
	if err := os.WriteFile(pUTF8, utf8BOM, 0o600); err != nil {
		t.Fatalf("write utf8bom.env: %v", err)
	}
	parsed, err := ParseDotEnv(pUTF8)
	if err != nil {
		t.Fatalf("ParseDotEnv utf8bom: %v", err)
	}
	if parsed["PORT"] != "19001" {
		t.Fatalf("PORT = %q, want 19001 (got map %+v)", parsed["PORT"], parsed)
	}
	if parsed["ALLOW_WRITES"] != "true" {
		t.Fatalf("ALLOW_WRITES = %q, want true", parsed["ALLOW_WRITES"])
	}
	if parsed["SECRET_KEY"] != "tok#with#hash" {
		t.Fatalf("SECRET_KEY = %q, want tok#with#hash", parsed["SECRET_KEY"])
	}
	if parsed["MCP_SERVER_NAME"] != "My # Node" {
		t.Fatalf("MCP_SERVER_NAME = %q, want My # Node", parsed["MCP_SERVER_NAME"])
	}
	if parsed["SINGLE_Q"] != "keep # literal" {
		t.Fatalf("SINGLE_Q = %q, want keep # literal", parsed["SINGLE_Q"])
	}

	// 2. UTF-16 LE BOM (e.g. PowerShell 5.1 redirection `> .env`) and UTF-16 BE BOM
	content := "PORT=19002\r\nALLOW_SHELL=yes\r\nSECRET_KEY=utf16-secret\r\n"
	for _, tc := range []struct {
		name string
		be   bool
	}{
		{"utf16le.env", false},
		{"utf16be.env", true},
	} {
		p := filepath.Join(dir, tc.name)
		if err := os.WriteFile(p, encodeUTF16(content, tc.be), 0o600); err != nil {
			t.Fatalf("write %s: %v", tc.name, err)
		}
		m, err := ParseDotEnv(p)
		if err != nil {
			t.Fatalf("ParseDotEnv %s: %v", tc.name, err)
		}
		if m["PORT"] != "19002" || m["ALLOW_SHELL"] != "yes" || m["SECRET_KEY"] != "utf16-secret" {
			t.Fatalf("%s parsed = %+v", tc.name, m)
		}
	}
}

func TestDotEnvPrecedenceAndBooleanFlags(t *testing.T) {
	dir := t.TempDir()
	// Simulate ambient OS environment variables that should NOT silently shadow .env.
	t.Setenv("PORT", "3000")
	t.Setenv("ALLOW_WRITES", "0")
	t.Setenv("SECRET_KEY", "os-env-secret")

	envPath := filepath.Join(dir, ".env")
	raw := strings.Join([]string{
		"PORT=18791",
		"ALLOW_WRITES=true",
		"ALLOW_SHELL=yes",
		"ALLOW_UNSAFE_SHELL=on",
		"ALLOW_SCREENSHOT=true",
		"ALLOW_OPEN=true",
		"ALLOW_GUI=true",
		"ALLOW_AGENTS=false",
		"OAUTH_REQUIRE_APPROVAL_PIN=true",
		"CONNECTION_MODE=LOCAL",
		"SECRET_KEY=dotenv-secret-key",
		"LOCALMCP_DEVICE_NAME=DotEnvBox",
		"LOCAL_MCP_CF_PROTOCOL=quic",
	}, "\n") + "\n"
	if err := os.WriteFile(envPath, []byte(raw), 0o600); err != nil {
		t.Fatalf("write .env: %v", err)
	}

	rc := NewRuntimeConfig(dir)
	st := rc.State()
	if st.Port != 18791 {
		t.Fatalf("expected .env PORT=18791 to override OS PORT=3000, got %d", st.Port)
	}
	if st.SecretKey != "dotenv-secret-key" {
		t.Fatalf("expected .env SECRET_KEY to win, got %q", st.SecretKey)
	}
	if !st.AllowWrites || !st.AllowShell || !st.AllowUnsafeShell || !st.AllowScreenshot || !st.AllowOpen || !st.AllowGui || st.AllowAgents || !st.RequireOAuthApprovalPin {
		t.Fatalf("boolean flags from .env not parsed properly: %+v", st)
	}
	if st.ConnectionMode != "local" {
		t.Fatalf("expected CONNECTION_MODE=LOCAL -> local, got %q", st.ConnectionMode)
	}
	if st.DeviceName != "DotEnvBox" {
		t.Fatalf("expected LOCALMCP_DEVICE_NAME from .env, got %q", st.DeviceName)
	}
	if got := cloudflareTunnelProtocolFor(rc); got != "quic" {
		t.Fatalf("expected LOCAL_MCP_CF_PROTOCOL=quic from .env, got %q", got)
	}

	// Explicit CLI overrides still beat .env until PersistToEnv.
	rcOv := NewRuntimeConfigWithOverrides(dir, map[string]string{
		"PORT":         "19999",
		"ALLOW_WRITES": "0",
	})
	if rcOv.State().Port != 19999 || rcOv.State().AllowWrites {
		t.Fatalf("expected CLI overrides to beat .env, got port=%d writes=%v", rcOv.State().Port, rcOv.State().AllowWrites)
	}
}

func TestReloadAndPersistToEnvCompletenessAndTunnelSync(t *testing.T) {
	defer SetDebugMode(false)
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")

	if err := WriteDotEnv(envPath, map[string]string{
		"PORT":                    "18791",
		"SECRET_KEY":              "init-secret",
		"TUNNEL_MODE":             "frp_custom",
		"FRP_SERVER_ADDR":         "1.1.1.1",
		"FRP_SERVER_PORT":         "7000",
		"FRP_CUSTOM_DOMAIN":       "old.example.com",
		"GEMINI_AUTO_RECONNECT":   "1",
		"GEMINI_CHECKPOINT_RELAY": "1",
		"DEBUG_MODE":              "1",
		"CUSTOM_USER_KEY":         "preserve-me",
	}); err != nil {
		t.Fatalf("WriteDotEnv initial: %v", err)
	}

	rc := NewRuntimeConfig(dir)
	tm := NewTunnelManager(rc)

	// Simulate a live connected tunnel setting PublicMcpURL (not stored in .env).
	rc.UpdateState(func(s *ConfigState) {
		s.PublicMcpURL = "https://live.example.com/mcp"
	})

	// Externally edit .env: change PORT, FRP_*, disable GEMINI_*, remove DEBUG_MODE, add model env.
	if err := WriteDotEnv(envPath, map[string]string{
		"PORT":                    "18792",
		"SECRET_KEY":              "init-secret",
		"TUNNEL_MODE":             "frp_custom",
		"FRP_SERVER_ADDR":         "2.2.2.2",
		"FRP_SERVER_PORT":         "7443",
		"FRP_CUSTOM_DOMAIN":       "new.example.com",
		"GEMINI_AUTO_RECONNECT":   "0",
		"GEMINI_CHECKPOINT_RELAY": "0",
		"SENSITIVE_PATH_GUARD":    "0",
		"DEFAULT_AGENT_MODELS":    "claude=sonnet",
		"CUSTOM_USER_KEY":         "preserve-me",
	}); err != nil {
		t.Fatalf("WriteDotEnv updated: %v", err)
	}

	if !rc.Reload(true) {
		t.Fatalf("expected Reload(true) to return true")
	}
	st := rc.State()
	if st.Port != 18792 {
		t.Fatalf("Reload missed PORT update: got %d, want 18792", st.Port)
	}
	if st.GeminiAutoReconnect || st.GeminiCheckpointRelay {
		t.Fatalf("Reload missed GEMINI_* updates: auto=%v relay=%v", st.GeminiAutoReconnect, st.GeminiCheckpointRelay)
	}
	if st.DebugMode {
		t.Fatalf("Reload should reset DebugMode=false when DEBUG_MODE/LOCAL_MCP_DEBUG removed")
	}
	if st.SensitivePathGuard {
		t.Fatalf("Reload missed SENSITIVE_PATH_GUARD=0")
	}
	if st.DefaultModelEnv["DEFAULT_AGENT_MODELS"] != "claude=sonnet" {
		t.Fatalf("Reload missed DefaultModelEnv: %+v", st.DefaultModelEnv)
	}
	if st.PublicMcpURL != "https://live.example.com/mcp" {
		t.Fatalf("Reload clobbered live tunnel PublicMcpURL: got %q", st.PublicMcpURL)
	}

	// TunnelManager opts must have synced automatically on Reload!
	snap := tm.Snapshot()
	if snap.FRPServer != "2.2.2.2" || snap.FRPPort != 7443 || snap.FRPDomain != "new.example.com" {
		t.Fatalf("TunnelManager did not sync on Reload: %+v", snap)
	}

	// Persisting back must keep edited PORT=18792, CUSTOM_USER_KEY, SENSITIVE_PATH_GUARD=0,
	// and deleting cleared tunnel fields actually removes them from .env.
	rc.UpdateState(func(s *ConfigState) {
		s.FRPServerAddr = ""
		s.FRPCustomDomain = ""
		s.DebugMode = false
		s.InstanceID = "work-pc"
	})
	if err := rc.PersistToEnv(); err != nil {
		t.Fatalf("PersistToEnv: %v", err)
	}
	after, err := ParseDotEnv(envPath)
	if err != nil {
		t.Fatalf("ParseDotEnv after persist: %v", err)
	}
	if after["PORT"] != "18792" {
		t.Fatalf("PersistToEnv clobbered PORT: got %q", after["PORT"])
	}
	if after["CUSTOM_USER_KEY"] != "preserve-me" {
		t.Fatalf("PersistToEnv lost custom key: %+v", after)
	}
	if after["SENSITIVE_PATH_GUARD"] != "0" {
		t.Fatalf("PersistToEnv lost SENSITIVE_PATH_GUARD=0: %+v", after)
	}
	if after["LOCALMCP_INSTANCE_ID"] != "work-pc" {
		t.Fatalf("PersistToEnv did not write LOCALMCP_INSTANCE_ID: %+v", after)
	}
	if _, exists := after["FRP_SERVER_ADDR"]; exists {
		t.Fatalf("PersistToEnv failed to delete cleared FRP_SERVER_ADDR")
	}
	if _, exists := after["FRP_CUSTOM_DOMAIN"]; exists {
		t.Fatalf("PersistToEnv failed to delete cleared FRP_CUSTOM_DOMAIN")
	}
	if _, exists := after["DEBUG_MODE"]; exists {
		t.Fatalf("PersistToEnv failed to delete DEBUG_MODE when DebugMode=false")
	}
}
