package server_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/plugin"
	"github.com/x500x/local-mcp-go/internal/server"
)

func TestPluginSystemEndToEndRegistryUIAndMCPEndpoint(t *testing.T) {
	if _, _, err := plugin.DetectJSRuntime(); err != nil {
		t.Skipf("JS runtime unavailable: %v", err)
	}

	tmp := t.TempDir()
	t.Setenv("LOCAL_CONTROL_ROOTS", tmp)
	t.Setenv("SECRET_KEY", "test-secret-plugins")
	t.Setenv("LOCAL_CONTROL_PIN", "135790")
	t.Setenv("CONNECTION_MODE", "tunnel")

	srv := server.New(core.NewRuntimeConfig(tmp))
	defer srv.Close()

	secretCtx := core.AuthContext{Kind: "secret-key", CallerID: "test-admin"}
	h := srv.Handler()

	// 1. Built-in pluginrt gating: disabling `skydive` removes `skydive` from DescriptorsFor and blocks CallTool
	toggleOff := srv.Registry.CallTool("plugins", map[string]any{
		"action":  "builtin_toggle",
		"id":      "skydive",
		"enabled": false,
	}, secretCtx)
	if toggleOff.IsError {
		t.Fatalf("builtin_toggle(skydive=false) failed: %+v", toggleOff)
	}
	for _, d := range srv.Registry.DescriptorsFor(secretCtx) {
		if d["name"] == "skydive" {
			t.Fatalf("expected skydive tool to be hidden while built-in skydive plugin is off")
		}
	}
	blockedCall := srv.Registry.CallTool("skydive", map[string]any{"action": "status"}, secretCtx)
	if !blockedCall.IsError {
		t.Fatalf("expected skydive CallTool to return disabled error when built-in plugin is off")
	}

	// Re-enable `skydive`
	_ = srv.Registry.CallTool("plugins", map[string]any{
		"action":  "builtin_toggle",
		"id":      "skydive",
		"enabled": true,
	}, secretCtx)

	// 2. UI /api/ui/plugins/* login, template creation (starter-tools & starter-dashboard), and sandboxed page asset fetch
	loginReq := httptest.NewRequest(http.MethodPost, "/api/ui/login", strings.NewReader(`{"key":"test-secret-plugins"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK || len(loginRec.Result().Cookies()) == 0 {
		t.Fatalf("UI login failed: %d", loginRec.Code)
	}
	cookie := loginRec.Result().Cookies()[0]

	for _, tpl := range []string{"starter-tools", "starter-dashboard"} {
		body, _ := json.Marshal(map[string]any{"templateId": tpl})
		req := httptest.NewRequest(http.MethodPost, "/api/ui/plugins/install", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("install template %s failed: %d %s", tpl, rec.Code, rec.Body.String())
		}
	}

	// 3. Call newly added plugin tool `tools_json_pick` through unified `Registry`
	pickRes := srv.Registry.CallTool("tools_json_pick", map[string]any{
		"json": `{"items":[{"title":"MagpiePluginOK"}]}`,
		"path": "items.0.title",
	}, secretCtx)
	if pickRes.IsError || !strings.Contains(pickRes.Content[0].Text, "MagpiePluginOK") {
		t.Fatalf("unified Registry CallTool(tools_json_pick) failed: %+v", pickRes)
	}

	// 4. Verify dedicated Magpie-style `/mcp/plugins/tools` and `/mcp/plugins/tools/tools` Streamable HTTP endpoints
	listRPC := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	mcpReq := httptest.NewRequest(http.MethodPost, "/mcp/plugins/tools/tools", strings.NewReader(listRPC))
	mcpReq.Header.Set("Content-Type", "application/json")
	mcpReq.Header.Set("X-Secret-Key", "test-secret-plugins")
	mcpRec := httptest.NewRecorder()
	h.ServeHTTP(mcpRec, mcpReq)
	if mcpRec.Code != http.StatusOK || !strings.Contains(mcpRec.Body.String(), `"http_probe"`) || !strings.Contains(mcpRec.Body.String(), `"json_pick"`) {
		t.Fatalf("GET /mcp/plugins/tools/tools unexpected response: %d %s", mcpRec.Code, mcpRec.Body.String())
	}

	// 5. Verify sandboxed page `/_plugin/<token>/index.html` loads cleanly
	stateReq := httptest.NewRequest(http.MethodGet, "/api/ui/plugins/state", nil)
	stateReq.AddCookie(cookie)
	stateRec := httptest.NewRecorder()
	h.ServeHTTP(stateRec, stateReq)
	if stateRec.Code != http.StatusOK {
		t.Fatalf("GET /api/ui/plugins/state failed: %d", stateRec.Code)
	}
	var parsedState struct {
		Plugins []plugin.PluginView `json:"plugins"`
	}
	_ = json.Unmarshal(stateRec.Body.Bytes(), &parsedState)
	var pageURL string
	for _, pv := range parsedState.Plugins {
		if pv.Page != nil {
			pageURL = pv.Page.URL
			break
		}
	}
	if pageURL == "" {
		t.Fatalf("expected active page URL from starter-dashboard plugin")
	}
	pageReq := httptest.NewRequest(http.MethodGet, pageURL, nil)
	pageRec := httptest.NewRecorder()
	h.ServeHTTP(pageRec, pageReq)
	if pageRec.Code != http.StatusOK || !strings.Contains(pageRec.Body.String(), "Sandboxed Page Plugin") {
		t.Fatalf("sandboxed page fetch failed: %d %s", pageRec.Code, pageRec.Body.String())
	}
}
