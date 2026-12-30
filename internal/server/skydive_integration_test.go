package server_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/server"
)

func TestSkydiveMCPGuardsModelsAndUIConfig(t *testing.T) {
	mockMagpie := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"auto/qwen4-vl-test","magpie_label":"Qwen4 VL Test","owned_by":"magpie","tool_call":true,"modalities":{"input":["text","image"]}},{"id":"text-only-model","tool_call":true,"modalities":{"input":["text"]}}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer mockMagpie.Close()

	tmp := t.TempDir()
	t.Setenv("LOCAL_CONTROL_ROOTS", tmp)
	t.Setenv("ALLOW_GUI", "0")
	t.Setenv("ALLOW_SCREENSHOT", "1")
	t.Setenv("ALLOW_AGENTS", "1")
	t.Setenv("SECRET_KEY", "test-secret-skydive")
	t.Setenv("LOCAL_CONTROL_PIN", "246810")
	t.Setenv("CONNECTION_MODE", "tunnel")

	srv := server.New(core.NewRuntimeConfig(tmp))
	defer srv.Close()

	secretCtx := core.AuthContext{Kind: "secret-key", CallerID: "test"}
	oauthReadCtx := core.AuthContext{Kind: "oauth", CallerID: "oauth-ro", Scope: core.OAuthScopeRead}
	oauthCtrlCtx := core.AuthContext{Kind: "oauth", CallerID: "oauth-rw", Scope: core.OAuthScopeRead + " " + core.OAuthScopeControl}

	// 1. Verify skydive is exposed in DescriptorsFor
	descs := srv.Registry.DescriptorsFor(secretCtx)
	foundSkydive := false
	for _, d := range descs {
		if d["name"] == "skydive" {
			foundSkydive = true
			break
		}
	}
	if !foundSkydive {
		t.Fatalf("expected skydive tool in MCP descriptors")
	}

	// 2. Read-only actions (status, diagnostics, models) work under read-only OAuth without PIN
	for _, act := range []string{"status", "diagnostics"} {
		res := srv.Registry.CallTool("skydive", map[string]any{"action": act}, oauthReadCtx)
		if res.IsError {
			t.Fatalf("expected skydive(%s) to succeed under read-only OAuth, got: %+v", act, res)
		}
	}
	modRes := srv.Registry.CallTool("skydive", map[string]any{
		"action":   "models",
		"base_url": mockMagpie.URL,
	}, oauthReadCtx)
	if modRes.IsError || !strings.Contains(modRes.Content[0].Text, "auto/qwen4-vl-test") || strings.Contains(modRes.Content[0].Text, "text-only-model") {
		t.Fatalf("expected vision+tool model filtering from mock Magpie gateway, got: %+v", modRes)
	}

	// 3. Mutating actions block read-only OAuth, require control_pin for control OAuth, and enforce ALLOW_GUI=1
	roStart := srv.Registry.CallTool("skydive", map[string]any{"action": "start", "prompt": "click button"}, oauthReadCtx)
	if !roStart.IsError || !strings.Contains(roStart.Content[0].Text, core.OAuthScopeControl) {
		t.Fatalf("expected read-only OAuth to be rejected on skydive(start), got: %+v", roStart)
	}
	noPinStart := srv.Registry.CallTool("skydive", map[string]any{"action": "forget"}, oauthCtrlCtx)
	if !noPinStart.IsError || !strings.Contains(noPinStart.Content[0].Text, "control_pin") {
		t.Fatalf("expected OAuth without control_pin to fail on skydive(forget), got: %+v", noPinStart)
	}
	noGuiStart := srv.Registry.CallTool("skydive", map[string]any{"action": "start", "prompt": "click button"}, secretCtx)
	if !noGuiStart.IsError || !strings.Contains(noGuiStart.Content[0].Text, "ALLOW_GUI=0") {
		t.Fatalf("expected ALLOW_GUI=0 to block skydive(start), got: %+v", noGuiStart)
	}

	// 4. Verify UI /api/ui/skydive/* endpoints and .env persistence
	h := srv.Handler()
	loginReq := httptest.NewRequest(http.MethodPost, "/api/ui/login", strings.NewReader(`{"key":"test-secret-skydive"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK || len(loginRec.Result().Cookies()) == 0 {
		t.Fatalf("UI login failed: %d", loginRec.Code)
	}
	cookie := loginRec.Result().Cookies()[0]

	cfgPayload, _ := json.Marshal(map[string]any{
		"baseUrl":      mockMagpie.URL,
		"model":        "auto/qwen4-vl-test",
		"mode":         "direct",
		"speed":        "fast",
		"display":      0,
		"remember":     false,
		"instructions": "Prefer keyboard shortcuts",
	})
	cfgReq := httptest.NewRequest(http.MethodPost, "/api/ui/skydive/config", bytes.NewReader(cfgPayload))
	cfgReq.Header.Set("Content-Type", "application/json")
	cfgReq.AddCookie(cookie)
	cfgRec := httptest.NewRecorder()
	h.ServeHTTP(cfgRec, cfgReq)
	if cfgRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ui/skydive/config failed: %d %s", cfgRec.Code, cfgRec.Body.String())
	}

	envBytes, err := os.ReadFile(filepath.Join(tmp, ".env"))
	if err != nil {
		t.Fatalf("read .env: %v", err)
	}
	envText := string(envBytes)
	for _, want := range []string{
		"SKYDIVE_MODEL=auto/qwen4-vl-test",
		"SKYDIVE_MODE=direct",
		"SKYDIVE_SPEED=fast",
		"SKYDIVE_MEMORY=0",
	} {
		if !strings.Contains(envText, want) {
			t.Fatalf("expected .env to contain %q, got:\n%s", want, envText)
		}
	}

	for _, ep := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/ui/skydive/state"},
		{http.MethodGet, "/api/ui/skydive/models"},
		{http.MethodGet, "/api/ui/skydive/report"},
		{http.MethodPost, "/api/ui/skydive/forget"},
	} {
		var body *strings.Reader
		if ep.method == http.MethodPost {
			body = strings.NewReader(`{}`)
		} else {
			body = strings.NewReader("")
		}
		req := httptest.NewRequest(ep.method, ep.path, body)
		if ep.method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
		}
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s returned %d: %s", ep.method, ep.path, rec.Code, rec.Body.String())
		}
	}
}
