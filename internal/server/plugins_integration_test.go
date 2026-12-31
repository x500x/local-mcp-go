package server_test

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	t.Setenv("SKYDIVE_HUD", "0")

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

func TestStandaloneMagpiePluginDrivesSkydiveAndAdminUIWithoutExternalMagpie(t *testing.T) {
	if _, _, err := plugin.DetectJSRuntime(); err != nil {
		t.Skipf("JS runtime unavailable: %v", err)
	}

	tmp := t.TempDir()
	t.Setenv("LOCAL_CONTROL_ROOTS", tmp)
	t.Setenv("SECRET_KEY", "test-standalone-magpie")
	t.Setenv("LOCAL_CONTROL_PIN", "246810")
	t.Setenv("CONNECTION_MODE", "tunnel")
	t.Setenv("SKYDIVE_HUD", "0")
	// Simulate external Magpie desktop client NOT existing / offline (unreachable port)
	t.Setenv("SKYDIVE_BASE_URL", "http://127.0.0.1:1")

	srv := server.New(core.NewRuntimeConfig(tmp))
	defer srv.Close()

	h := srv.Handler()
	secretCtx := core.AuthContext{Kind: "secret-key", CallerID: "test-admin"}

	// 1. Login to /admin and verify UI explicitly documents standalone operation without Magpie
	loginReq := httptest.NewRequest(http.MethodPost, "/api/ui/login", strings.NewReader(`{"key":"test-standalone-magpie"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK || len(loginRec.Result().Cookies()) == 0 {
		t.Fatalf("UI login failed: %d", loginRec.Code)
	}
	cookie := loginRec.Result().Cookies()[0]

	adminReq := httptest.NewRequest(http.MethodGet, "/admin", nil)
	adminReq.AddCookie(cookie)
	adminRec := httptest.NewRecorder()
	h.ServeHTTP(adminRec, adminReq)
	if adminRec.Code != http.StatusOK {
		t.Fatalf("GET /admin failed: %d", adminRec.Code)
	}
	adminHTML := adminRec.Body.String()
	for _, mustHave := range []string{
		"独立运行架构与三种驱动模式（无需本机安装 Magpie 客户端）",
		"内置 Magpie 插件直驱（无 Magpie 独立可用）",
		"Magpie 模型服务商与账号授权 (Provider Plugins · 无需安装 Magpie 独立可用)",
		"Magpie 社区精选插件市场",
	} {
		if !strings.Contains(adminHTML, mustHave) {
			t.Fatalf("expected /admin HTML to contain clear standalone documentation %q", mustHave)
		}
	}

	// 2. Write a standalone dual-mode Magpie/OpenCode provider plugin (vision + ASR) and install via /api/ui/plugins/install
	plugDir := filepath.Join(tmp, "standalone-workbuddy-like")
	if err := os.MkdirAll(plugDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plugDir, "package.json"), []byte(`{
  "name": "@magpie-community/opencode-standalone-test",
  "version": "1.0.0",
  "type": "module",
  "main": "./opencode.mjs"
}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plugDir, "opencode.mjs"), []byte(`
export async function StandaloneBuddyPlugin(input) {
  return {
    async config(cfg) {
      cfg.provider = cfg.provider || {};
      cfg.provider.sbuddy = {
        name: "StandaloneBuddy",
        api: "https://api.sbuddy.test/v1",
        models: {
          "sb-vision-flash": {
            id: "sb-vision-flash",
            name: "SB Vision Flash",
            tool_call: true,
            free: true,
            modalities: { input: ["text", "image"], output: ["text"] }
          },
          "sb-transcribe": {
            id: "sb-transcribe",
            name: "SB Speech Transcribe",
            tool_call: false,
            modalities: { input: ["audio"], output: [] }
          }
        }
      };
    },
    auth: {
      provider: "sbuddy",
      options: [{ key: "fast_tier", label: "Fast tier", default: false }],
      methods: [
        {
          type: "api",
          label: "API Key",
          async authorize(inputs) {
            const k = (inputs && inputs.key) || "";
            if (!k.startsWith("sb-")) return { type: "failed", error: "key must start with sb-" };
            return { type: "success", key: k, accountId: "sb-user-1" };
          }
        }
      ],
      async usage() {
        return { plan: "Free+Pro", user: "sb-user-1", balance: "95%" };
      },
      async checkin() {
        return { outcome: "ok", credit: 5, streak: 2, message: "daily ok" };
      },
      async loader(getAuth) {
        const cred = await getAuth();
        if (!cred) return null;
        return {
          apiKey: "managed",
          async fetch(url) {
            if (String(url).endsWith("/audio/transcriptions")) {
              return new Response(JSON.stringify({ text: "独立插件语音转写成功" }), {
                status: 200,
                headers: { "content-type": "application/json" }
              });
            }
            const fast = !!(input && input.magpie && input.magpie.option("sbuddy", "fast_tier"));
            return new Response(JSON.stringify({
              id: "cmpl-sb-1",
              model: "sb-vision-flash",
              choices: [{
                index: 0,
                message: { role: "assistant", content: "vision-ready-fast=" + fast },
                finish_reason: "stop"
              }]
            }), { status: 200, headers: { "content-type": "application/json" } });
          }
        };
      }
    }
  };
}
`), 0o644); err != nil {
		t.Fatal(err)
	}

	installBody, _ := json.Marshal(map[string]any{"spec": plugDir})
	instReq := httptest.NewRequest(http.MethodPost, "/api/ui/plugins/install", bytes.NewReader(installBody))
	instReq.Header.Set("Content-Type", "application/json")
	instReq.AddCookie(cookie)
	instRec := httptest.NewRecorder()
	h.ServeHTTP(instRec, instReq)
	if instRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ui/plugins/install failed: %d %s", instRec.Code, instRec.Body.String())
	}

	// 3. Sign in via /api/ui/plugins/provider/apikey and toggle provider option via /api/ui/plugins/provider/option
	keyBody, _ := json.Marshal(map[string]any{
		"provider": "sbuddy",
		"method":   0,
		"key":      "sb-live-token-999",
	})
	keyReq := httptest.NewRequest(http.MethodPost, "/api/ui/plugins/provider/apikey", bytes.NewReader(keyBody))
	keyReq.Header.Set("Content-Type", "application/json")
	keyReq.AddCookie(cookie)
	keyRec := httptest.NewRecorder()
	h.ServeHTTP(keyRec, keyReq)
	if keyRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ui/plugins/provider/apikey failed: %d %s", keyRec.Code, keyRec.Body.String())
	}

	optBody, _ := json.Marshal(map[string]any{
		"provider": "sbuddy",
		"key":      "fast_tier",
		"value":    true,
	})
	optReq := httptest.NewRequest(http.MethodPost, "/api/ui/plugins/provider/option", bytes.NewReader(optBody))
	optReq.Header.Set("Content-Type", "application/json")
	optReq.AddCookie(cookie)
	optRec := httptest.NewRecorder()
	h.ServeHTTP(optRec, optReq)
	if optRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ui/plugins/provider/option failed: %d %s", optRec.Code, optRec.Body.String())
	}

	// 4. Verify /api/ui/skydive/models discovers BOTH vision & transcription models from the standalone plugin
	//    even though external Magpie (127.0.0.1:1) is completely unreachable!
	modelsReq := httptest.NewRequest(http.MethodGet, "/api/ui/skydive/models", nil)
	modelsReq.AddCookie(cookie)
	modelsRec := httptest.NewRecorder()
	h.ServeHTTP(modelsRec, modelsReq)
	if modelsRec.Code != http.StatusOK {
		t.Fatalf("GET /api/ui/skydive/models failed: %d %s", modelsRec.Code, modelsRec.Body.String())
	}
	var skydiveModelsResp struct {
		OK               bool `json:"ok"`
		Reachable        bool `json:"reachable"`
		GatewayReachable bool `json:"gatewayReachable"`
		PluginReady      bool `json:"pluginReady"`
		Models           []struct {
			ID     string `json:"id"`
			Source string `json:"source"`
		} `json:"models"`
		TranscribeModels []struct {
			ID     string `json:"id"`
			Source string `json:"source"`
		} `json:"transcribeModels"`
	}
	if err := json.Unmarshal(modelsRec.Body.Bytes(), &skydiveModelsResp); err != nil {
		t.Fatalf("unmarshal /api/ui/skydive/models: %v", err)
	}
	if !skydiveModelsResp.OK || !skydiveModelsResp.Reachable || !skydiveModelsResp.PluginReady || skydiveModelsResp.GatewayReachable {
		t.Fatalf("unexpected /api/ui/skydive/models readiness flags: %+v", skydiveModelsResp)
	}
	if len(skydiveModelsResp.Models) != 1 || skydiveModelsResp.Models[0].ID != "sbuddy/sb-vision-flash" || skydiveModelsResp.Models[0].Source != "builtin-plugin" {
		t.Fatalf("expected sbuddy/sb-vision-flash from builtin-plugin, got %+v", skydiveModelsResp.Models)
	}
	foundPluginASR := false
	for _, tm := range skydiveModelsResp.TranscribeModels {
		if tm.ID == "sbuddy/sb-transcribe" && tm.Source == "builtin-plugin" {
			foundPluginASR = true
		}
	}
	if !foundPluginASR {
		t.Fatalf("expected sbuddy/sb-transcribe from builtin-plugin, got %+v", skydiveModelsResp.TranscribeModels)
	}

	// 5. Verify Skydive Status reports `builtin_plugin` standalone mode & direct in-process ASR works
	snap := srv.Skydive.Status(modelsReq.Context())
	if snap.StandaloneMode != "builtin_plugin" || snap.PluginProviders.SignedInProviders != 1 || snap.PluginProviders.VisionModels != 1 || snap.PluginProviders.TranscribeModels != 1 {
		t.Fatalf("expected StandaloneMode=builtin_plugin with 1 signed-in provider (1 vision, 1 ASR), got mode=%q providers=%+v", snap.StandaloneMode, snap.PluginProviders)
	}

	wav := make([]byte, 44+320)
	copy(wav[0:4], "RIFF")
	binary.LittleEndian.PutUint32(wav[4:8], uint32(36+320))
	copy(wav[8:12], "WAVE")
	copy(wav[12:16], "fmt ")
	binary.LittleEndian.PutUint32(wav[16:20], 16)
	binary.LittleEndian.PutUint16(wav[20:22], 1)
	binary.LittleEndian.PutUint16(wav[22:24], 1)
	binary.LittleEndian.PutUint32(wav[24:28], 16000)
	binary.LittleEndian.PutUint32(wav[28:32], 32000)
	binary.LittleEndian.PutUint16(wav[32:34], 2)
	binary.LittleEndian.PutUint16(wav[34:36], 16)
	copy(wav[36:40], "data")
	binary.LittleEndian.PutUint32(wav[40:44], 320)

	asrText, err := srv.Plugins.AudioTranscriptions(modelsReq.Context(), "", "zh", "", wav)
	if err != nil || asrText != "独立插件语音转写成功" {
		t.Fatalf("expected standalone plugin ASR auto-discovery to succeed, got text=%q err=%v", asrText, err)
	}

	// 6. Verify `plugins` MCP tool actions (`market`, `providers`, `usage`, `checkin`)
	for _, act := range []string{"market", "providers"} {
		res := srv.Registry.CallTool("plugins", map[string]any{"action": act}, secretCtx)
		if res.IsError {
			t.Fatalf("plugins(action=%s) failed: %+v", act, res)
		}
	}
	for _, act := range []string{"usage", "checkin"} {
		res := srv.Registry.CallTool("plugins", map[string]any{"action": act, "provider": "sbuddy"}, secretCtx)
		if res.IsError {
			t.Fatalf("plugins(action=%s, provider=sbuddy) failed: %+v", act, res)
		}
	}
}
