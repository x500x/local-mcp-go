package plugin_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/plugin"
)

func TestShortNameAndPackageName(t *testing.T) {
	cases := []struct {
		spec      string
		wantShort string
	}{
		{"@magpie-community/tools-calc", "calc"},
		{"@localmcp/tools-starter", "starter"},
		{"opencode-weather-tools@1.2.3", "weather-tools"},
		{"github:yetone/magpie-page-chat#main", "page-chat"},
	}
	for _, tc := range cases {
		if got := plugin.ShortName(tc.spec); got != tc.wantShort {
			t.Fatalf("ShortName(%q) = %q, want %q", tc.spec, got, tc.wantShort)
		}
	}
}

func TestExternalPluginHostToolsMiddlewareSkillsAndPages(t *testing.T) {
	if _, _, err := plugin.DetectJSRuntime(); err != nil {
		t.Skipf("JS runtime unavailable: %v", err)
	}

	tmp := t.TempDir()
	skillFile := filepath.Join(tmp, "SKILL.md")
	if err := os.WriteFile(skillFile, []byte("# Demo Skill\nHello from host skill!\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr := plugin.NewManager(tmp, tmp, func() bool { return true }, nil)
	defer mgr.Close()

	mgr.SetSkillsProvider(func() []plugin.ToolSkill {
		return []plugin.ToolSkill{
			{Name: "demo-skill", Description: "A demo skill", Source: "local", File: skillFile},
		}
	})
	mgr.SetPageReader(func(scope string, _ map[string]any) (any, error) {
		return map[string]any{"scope": scope, "serverName": "LocalMCP-Test"}, nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// 1. Starter Tools template
	tv, err := mgr.InitTemplate(ctx, "starter-tools")
	if err != nil {
		t.Fatalf("InitTemplate(starter-tools): %v", err)
	}
	if len(tv.MCPTools) != 2 {
		t.Fatalf("expected 2 MCP tools from starter-tools, got %+v", tv)
	}
	res, handled := mgr.CallTool(ctx, "tools_json_pick", map[string]any{
		"json": `{"user":{"profile":{"name":"Alice"}}}`,
		"path": "user.profile.name",
	}, "unit-test")
	if !handled || res.IsError || !strings.Contains(res.Content[0].Text, "Alice") {
		t.Fatalf("unexpected tools_json_pick result: handled=%v res=%+v", handled, res)
	}

	// 2. Starter Guard middleware + Left option memory on Remove -> Reinstall
	gv, err := mgr.InitTemplate(ctx, "starter-guard")
	if err != nil {
		t.Fatalf("InitTemplate(starter-guard): %v", err)
	}
	if err := mgr.SetOptions(ctx, gv.Spec, map[string]any{
		"blockedSubstrings": []any{"DROP_PRODUCTION_DB"},
	}); err != nil {
		t.Fatalf("SetOptions: %v", err)
	}
	_, rejectReason := mgr.BeforeToolCall(ctx, "run_shell", map[string]any{"command": "echo DROP_PRODUCTION_DB"}, "tester")
	if !strings.Contains(rejectReason, "DROP_PRODUCTION_DB") {
		t.Fatalf("expected starter-guard middleware to reject forbidden token, got %q", rejectReason)
	}
	_, okReason := mgr.BeforeToolCall(ctx, "run_shell", map[string]any{"command": "echo hello"}, "tester")
	if okReason != "" {
		t.Fatalf("expected safe command to pass, got %q", okReason)
	}

	// Remove starter-guard and re-install: Magpie Left mechanism must restore blockedSubstrings automatically!
	if err := mgr.Remove(ctx, gv.Spec); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	gv2, err := mgr.Install(ctx, gv.Spec, nil)
	if err != nil {
		t.Fatalf("Reinstall: %v", err)
	}
	if len(gv2.Options) == 0 {
		t.Fatalf("expected Left mechanism to restore saved options after reinstall, got %+v", gv2.Options)
	}

	// 3. Sandboxed Page template + bridge permissions + CSP headers
	dv, err := mgr.InitTemplate(ctx, "starter-dashboard")
	if err != nil || dv.Page == nil {
		t.Fatalf("InitTemplate(starter-dashboard): err=%v view=%+v", err, dv)
	}
	req := httptest.NewRequest(http.MethodGet, dv.Page.URL, nil)
	rec := httptest.NewRecorder()
	if !mgr.HandleSandboxedAsset(rec, req) || rec.Code != http.StatusOK {
		t.Fatalf("HandleSandboxedAsset failed: code=%d", rec.Code)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox allow-scripts") {
		t.Fatalf("missing sandbox CSP header: %q", csp)
	}
	if xfo := rec.Header().Get("X-Frame-Options"); xfo != "SAMEORIGIN" {
		t.Fatalf("expected X-Frame-Options SAMEORIGIN, got %q", xfo)
	}
	if !strings.Contains(rec.Body.String(), "window.magpie = api") {
		t.Fatalf("expected injected window.magpie/window.localmcp bridge in HTML")
	}

	// Declared permission succeeds; undeclared permission fails
	if _, err := mgr.ReadPageScopeByToken(dv.Page.Token, "status:summary", nil); err != nil {
		t.Fatalf("expected declared status:summary read to succeed: %v", err)
	}
	if _, err := mgr.ReadPageScopeByToken(dv.Page.Token, "providers:list", nil); err == nil {
		t.Fatalf("expected undeclared providers:list read to be denied")
	}

	// 4. Custom plugin with `skills:read` permission
	skillPlugDir := filepath.Join(tmp, "custom-skill-reader")
	_ = os.MkdirAll(skillPlugDir, 0o755)
	_ = os.WriteFile(filepath.Join(skillPlugDir, "package.json"), []byte(`{
  "name": "skill-reader",
  "version": "1.0.0",
  "type": "module",
  "main": "index.mjs",
  "magpie": { "permissions": ["skills:read"] }
}`), 0o644)
	_ = os.WriteFile(filepath.Join(skillPlugDir, "index.mjs"), []byte(`
export default () => ({
  tool: {
    inspect_skill: {
      readOnly: true,
      args: { name: { type: "string", required: true } },
      async execute(args, ctx) {
        const body = await ctx.readSkill(args.name);
        return { count: (ctx.skills || []).length, body };
      }
    }
  }
});
`), 0o644)
	sv, err := mgr.Install(ctx, skillPlugDir, nil)
	if err != nil || !sv.ReadsSkills {
		t.Fatalf("Install skill-reader failed: err=%v view=%+v", err, sv)
	}
	sres, shandled := mgr.CallTool(ctx, "custom-skill-reader_inspect_skill", map[string]any{"name": "demo-skill"}, "tester")
	if !shandled || sres.IsError || !strings.Contains(sres.Content[0].Text, "Hello from host skill!") {
		t.Fatalf("expected skill content via ctx.readSkill, got: %+v", sres)
	}
	_ = core.Version
}

func buildTestNPMTarball(t *testing.T, files map[string]string) (tgz []byte, integrity string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for rel, content := range files {
		data := []byte(content)
		hdr := &tar.Header{
			Name: "package/" + strings.TrimLeft(rel, "/"),
			Mode: 0o644,
			Size: int64(len(data)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	sum := sha512.Sum512(raw)
	return raw, "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
}

func makeTestSilentWAV16k() []byte {
	const sampleRate = 16000
	const numSamples = 1600 // 100ms
	dataLen := numSamples * 2
	buf := make([]byte, 44+dataLen)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataLen))
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1)
	binary.LittleEndian.PutUint16(buf[22:24], 1)
	binary.LittleEndian.PutUint32(buf[24:28], sampleRate)
	binary.LittleEndian.PutUint32(buf[28:32], sampleRate*2)
	binary.LittleEndian.PutUint16(buf[32:34], 2)
	binary.LittleEndian.PutUint16(buf[34:36], 16)
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataLen))
	return buf
}

func TestStandaloneMagpieDistProviderAuthChatTranscribeAndThinkMiddleware(t *testing.T) {
	if _, _, err := plugin.DetectJSRuntime(); err != nil {
		t.Skipf("JS runtime unavailable: %v", err)
	}

	// 1. Build two @magpie-community/* dist tarballs mimicking real dual-mode WorkBuddy + Think-Tags middleware:
	// - Dual-mode package.json (`main: "./opencode.mjs"` MUST win over `exports["."]: "./opencode2.mjs"`).
	// - Named OpenCode v1 export (`export async function MockBuddyAuthPlugin(input)` with no default export).
	// - Streamed-only SSE `/chat/completions` + binary WAV `/audio/transcriptions` inside `loader.fetch`.
	// - `magpie.middleware` (`onResponse`) stripping leading `<think>...</think>` blocks.
	provTgz, provSri := buildTestNPMTarball(t, map[string]string{
		"package.json": `{
  "name": "@magpie-community/opencode-mockbuddy-auth",
  "version": "1.0.0",
  "type": "module",
  "main": "./opencode.mjs",
  "exports": { ".": "./opencode2.mjs" }
}`,
		"opencode2.mjs": `throw new Error("OpenCode 2.x entry must NOT be loaded when main (./opencode.mjs) exists!");`,
		"opencode.mjs": `
export async function MockBuddyAuthPlugin(input) {
  return {
    async config(cfg) {
      cfg.provider = cfg.provider || {};
      cfg.provider.mockbuddy = {
        name: "MockBuddy Standalone",
        api: "https://api.mockbuddy.test/v2",
        models: {
          "mock-vision": {
            id: "mock-vision",
            name: "Mock Vision Pro",
            tool_call: true,
            reasoning: true,
            modalities: { input: ["text", "image"], output: ["text"] },
            limit: { context: 128000, output: 8192 }
          },
          "mock-transcribe": {
            id: "mock-transcribe",
            name: "Mock Transcribe ASR",
            tool_call: false,
            modalities: { input: ["audio"], output: [] }
          }
        }
      };
    },
    auth: {
      provider: "mockbuddy",
      options: [
        {
          key: "free_only",
          label: "Free tier only",
          labels: { zh: "仅使用免费额度" },
          default: false
        }
      ],
      methods: [
        {
          type: "api",
          label: "API Key",
          prompts: [
            {
              type: "select",
              key: "region",
              message: "Select region",
              options: [{ label: "China", value: "cn" }, { label: "Global", value: "intl" }]
            }
          ],
          async authorize(inputs, key) {
            if (!key || !key.startsWith("mb-")) return { type: "failed", error: "invalid key prefix" };
            return { type: "success", key, accountId: "acct-" + ((inputs && inputs.region) || "default") };
          }
        },
        {
          type: "oauth",
          label: "Browser OAuth",
          async authorize() {
            return {
              url: "https://auth.mockbuddy.test/oauth",
              instructions: "Paste authorization code",
              method: "code",
              async callback(code) {
                if (code !== "OKCODE") return { type: "failed", error: "bad code" };
                return {
                  type: "success",
                  refresh: "ref-token",
                  access: "acc-token",
                  expires: Date.now() + 3600000,
                  accountId: "oauth-acct"
                };
              }
            };
          }
        }
      ],
      async usage(getAuth) {
        const cred = await getAuth();
        return {
          plan: "Standalone Pro",
          user: (cred && cred.accountId) || "unknown",
          balance: "100%",
          windows: [{ name: "5h", used: 12, display: "12%" }]
        };
      },
      async checkin() {
        return { outcome: "ok", credit: 15, streak: 7, message: "签到成功" };
      },
      async loader(getAuth) {
        const cred = await getAuth();
        if (!cred) return null;
        return {
          apiKey: "managed-by-plugin",
          async fetch(url, init) {
            const u = String(url);
            const freeOnly = !!(input && input.magpie && input.magpie.option("mockbuddy", "free_only"));
            if (u.endsWith("/audio/transcriptions")) {
              const rawBuf = Buffer.isBuffer(init.body)
                ? init.body
                : (init.body instanceof Uint8Array ? Buffer.from(init.body) : Buffer.from(await new Response(init.body).arrayBuffer()));
              if (!rawBuf.includes(Buffer.from("RIFF"))) {
                return new Response(JSON.stringify({ error: { message: "missing RIFF WAV header" } }), { status: 400 });
              }
              return new Response(JSON.stringify({ text: "打开记事本并输入你好" }), {
                status: 200,
                headers: { "content-type": "application/json" }
              });
            }
            // Mimic WorkBuddy /v2 streamed-only SSE response with leading <think> block and tool_calls
            const sse = [
              "data: " + JSON.stringify({
                id: "chatcmpl-standalone-1",
                model: "mock-vision",
                choices: [{
                  index: 0,
                  delta: {
                    role: "assistant",
                    content: "<think>hidden chain of thought</think>StandaloneOK(free=" + freeOnly + ",acct=" + (cred.accountId || "") + ")",
                    tool_calls: [{
                      index: 0,
                      id: "call_click_1",
                      type: "function",
                      function: { name: "computer_click", arguments: "{\"x\":420,\"y\":300}" }
                    }]
                  }
                }]
              }),
              "data: [DONE]",
              ""
            ].join("\n\n");
            return new Response(sse, {
              status: 200,
              headers: { "content-type": "text/event-stream" }
            });
          }
        };
      }
    }
  };
}
`,
	})

	mwTgz, mwSri := buildTestNPMTarball(t, map[string]string{
		"package.json": `{
  "name": "@magpie-community/middleware-think-tags",
  "version": "0.1.3",
  "type": "module",
  "magpie": {
    "middleware": "./think-tags.middleware.js",
    "options": { "mode": "strip" }
  }
}`,
		"think-tags.middleware.js": `
export function onResponse(body, ctx) {
  if (!body || !Array.isArray(body.choices)) return body;
  if ((ctx && ctx.options && ctx.options.mode) !== "strip") return body;
  for (const c of body.choices) {
    if (c && c.message && typeof c.message.content === "string") {
      c.message.content = c.message.content.replace(/^<think>[\s\S]*?<\/think>\s*/i, "");
    }
  }
  return body;
}
`,
	})

	distSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.json":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"packages": map[string]any{
					"@magpie-community/opencode-mockbuddy-auth": map[string]any{
						"latest": "1.0.0",
						"versions": map[string]any{
							"1.0.0": map[string]any{
								"file":      "tgz/opencode-mockbuddy-auth-1.0.0.tgz",
								"integrity": provSri,
							},
						},
					},
					"@magpie-community/middleware-think-tags": map[string]any{
						"latest": "0.1.3",
						"versions": map[string]any{
							"0.1.3": map[string]any{
								"file":      "tgz/middleware-think-tags-0.1.3.tgz",
								"integrity": mwSri,
							},
						},
					},
				},
			})
		case "/tgz/opencode-mockbuddy-auth-1.0.0.tgz":
			w.Header().Set("Content-Type", "application/gzip")
			_, _ = w.Write(provTgz)
		case "/tgz/middleware-think-tags-0.1.3.tgz":
			w.Header().Set("Content-Type", "application/gzip")
			_, _ = w.Write(mwTgz)
		default:
			http.NotFound(w, r)
		}
	}))
	defer distSrv.Close()

	restoreDist := plugin.SetMagpieDistBasesForTest([]string{distSrv.URL})
	defer restoreDist()

	tmp := t.TempDir()
	mgr := plugin.NewManager(tmp, tmp, func() bool { return true }, nil)
	defer mgr.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	// 2. Install both packages directly via pure-Go SHA-512 verified `magpie-dist` (zero npm/bun/Magpie needed)
	pv, err := mgr.Install(ctx, "@magpie-community/opencode-mockbuddy-auth", nil)
	if err != nil {
		t.Fatalf("Install provider from magpie-dist failed: %v", err)
	}
	if pv.SourceKind != "magpie-dist" {
		t.Fatalf("expected SourceKind=magpie-dist, got %q", pv.SourceKind)
	}

	mv, err := mgr.Install(ctx, "@magpie-community/middleware-think-tags", nil)
	if err != nil {
		t.Fatalf("Install middleware from magpie-dist failed: %v", err)
	}
	if mv.Options["mode"] != "strip" {
		t.Fatalf("expected default magpie.options mode=strip to be loaded, got %+v", mv.Options)
	}

	// 3. Before sign-in, provider should appear with SignedIn=false
	provs, err := mgr.Providers(ctx, true)
	if err != nil || len(provs) != 1 {
		t.Fatalf("Providers before sign-in: err=%v provs=%+v", err, provs)
	}
	if provs[0].ID != "mockbuddy" || provs[0].SignedIn {
		t.Fatalf("expected unsigned mockbuddy provider, got %+v", provs[0])
	}

	// 4. Interactive prompt + API Key sign-in
	prompt, err := mgr.NextAuthPrompt(ctx, "mockbuddy", 0, map[string]any{})
	if err != nil || prompt == nil || prompt.Key != "region" {
		t.Fatalf("expected region select prompt, got prompt=%+v err=%v", prompt, err)
	}
	nextPrompt, err := mgr.NextAuthPrompt(ctx, "mockbuddy", 0, map[string]any{"region": "cn"})
	if err != nil || nextPrompt != nil {
		t.Fatalf("expected nil prompt once region supplied, got prompt=%+v err=%v", nextPrompt, err)
	}
	akRes, err := mgr.SignInAPIKey(ctx, "mockbuddy", 0, "mb-secret-123456", map[string]any{"region": "cn"}, "")
	if err != nil || !akRes.OK {
		t.Fatalf("SignInAPIKey failed: res=%+v err=%v", akRes, err)
	}

	// Verify 0600 `plugin-auth.json` exists in LocalMCP's standalone artifacts dir (`artifactsDir == tmp` in this test)
	if _, err := os.Stat(filepath.Join(tmp, "plugin-auth.json")); err != nil {
		t.Fatalf("expected standalone plugin-auth.json on disk: %v", err)
	}

	// 5. OAuth code flow adds a second account slot
	oaStart, err := mgr.AuthorizeOAuth(ctx, "mockbuddy", 1, nil, "secondary")
	if err != nil || oaStart.Session == "" || oaStart.Method != "code" {
		t.Fatalf("AuthorizeOAuth failed: start=%+v err=%v", oaStart, err)
	}
	oaDone, err := mgr.CompleteOAuth(ctx, oaStart.Session, "OKCODE")
	if err != nil || !oaDone.OK {
		t.Fatalf("CompleteOAuth failed: done=%+v err=%v", oaDone, err)
	}

	// 6. Toggle `auth.options` (`free_only = true`), verify usage + checkin + ServesModel
	if err := mgr.SetProviderOption(ctx, "mockbuddy", "free_only", true); err != nil {
		t.Fatalf("SetProviderOption: %v", err)
	}
	if !mgr.ServesModel("mockbuddy/mock-vision") || !mgr.ServesModel("mockbuddy/mock-transcribe") {
		t.Fatalf("expected ServesModel=true for mockbuddy/mock-vision and mockbuddy/mock-transcribe")
	}
	usageRes, err := mgr.ProviderUsage(ctx, "mockbuddy", "")
	if err != nil || usageRes.Plan != "Standalone Pro" {
		t.Fatalf("ProviderUsage failed: res=%+v err=%v", usageRes, err)
	}
	ciRes, err := mgr.ProviderCheckin(ctx, "mockbuddy", "")
	if err != nil || ciRes.Outcome != "ok" || ciRes.Credit != 15 {
		t.Fatalf("ProviderCheckin failed: res=%+v err=%v", ciRes, err)
	}

	// 7. Execute `/v1/chat/completions` against streamed-only SSE provider:
	//    must assemble SSE into OpenAI JSON, pass `free_only=true`, preserve `tool_calls`, AND strip `<think>` via middleware!
	chatRaw, status, err := mgr.ChatCompletions(ctx, map[string]any{
		"model": "mockbuddy/mock-vision",
		"messages": []map[string]any{
			{"role": "user", "content": "click center"},
		},
	}, "")
	if err != nil || status != http.StatusOK {
		t.Fatalf("ChatCompletions failed: status=%d err=%v body=%s", status, err, string(chatRaw))
	}
	var chatParsed struct {
		Choices []struct {
			Message struct {
				Content   string `json:"content"`
				ToolCalls []struct {
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(chatRaw, &chatParsed); err != nil || len(chatParsed.Choices) == 0 {
		t.Fatalf("invalid ChatCompletions JSON: err=%v body=%s", err, string(chatRaw))
	}
	gotMsg := chatParsed.Choices[0].Message
	if strings.Contains(gotMsg.Content, "<think>") || !strings.Contains(gotMsg.Content, "StandaloneOK(free=true,acct=acct-cn)") {
		t.Fatalf("expected <think> stripped by middleware and free=true applied, got %q", gotMsg.Content)
	}
	if len(gotMsg.ToolCalls) != 1 || gotMsg.ToolCalls[0].Function.Name != "computer_click" {
		t.Fatalf("expected assembled SSE tool_calls, got %+v", gotMsg.ToolCalls)
	}

	// 8. Execute binary WAV `/v1/audio/transcriptions` directly through standalone provider plugin
	transcript, err := mgr.AudioTranscriptions(ctx, "mockbuddy/mock-transcribe", "zh", "", makeTestSilentWAV16k())
	if err != nil || transcript != "打开记事本并输入你好" {
		t.Fatalf("AudioTranscriptions failed: got %q, err=%v", transcript, err)
	}
}
