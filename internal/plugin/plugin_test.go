package plugin_test

import (
	"context"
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
