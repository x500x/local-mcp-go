package core

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func genTestSSHPublicKey(t *testing.T) ssh.PublicKey {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate ecdsa key: %v", err)
	}
	pub, err := ssh.NewPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatalf("ssh.NewPublicKey: %v", err)
	}
	return pub
}

func TestTOFUHostKeyCallbackPinsAndRejectsChanges(t *testing.T) {
	artDir := t.TempDir()
	key1 := genTestSSHPublicKey(t)
	key2 := genTestSSHPublicKey(t)

	cb := buildTOFUHostKeyCallback(artDir)
	if err := cb("serveo.net:22", nil, key1); err != nil {
		t.Fatalf("first TOFU pin failed: %v", err)
	}
	if err := cb("serveo.net:22", nil, key1); err != nil {
		t.Fatalf("repeat matching host key failed: %v", err)
	}
	if err := cb("serveo.net:22", nil, key2); err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("expected mismatch error for changed host key, got: %v", err)
	}

	knownPath := filepath.Join(artDir, "ssh-known-hosts.json")
	raw, err := os.ReadFile(knownPath)
	if err != nil {
		t.Fatalf("expected ssh-known-hosts.json to be persisted: %v", err)
	}
	var pinned map[string]string
	if err := json.Unmarshal(raw, &pinned); err != nil {
		t.Fatalf("unmarshal ssh-known-hosts.json: %v", err)
	}
	if pinned["serveo.net:22"] != ssh.FingerprintSHA256(key1) {
		t.Fatalf("unexpected pinned fingerprint: got %q, want %q", pinned["serveo.net:22"], ssh.FingerprintSHA256(key1))
	}

	// Reload callback from disk (simulating process restart)
	cb2 := buildTOFUHostKeyCallback(artDir)
	if err := cb2("serveo.net:22", nil, key1); err != nil {
		t.Fatalf("reloaded callback rejected matching pinned key: %v", err)
	}
	if err := cb2("serveo.net:22", nil, key2); err == nil {
		t.Fatalf("reloaded callback must reject changed host key")
	}
}

func TestWindowsBatchArgInjectionGuard(t *testing.T) {
	unsafeStrictCases := []struct {
		name             string
		args             []string
		cmdLineMustBlock bool
	}{
		{"double_quote_breakout", []string{`foo" & calc.exe`}, true},
		{"percent_env_expansion", []string{`%COMSPEC%`}, true},
		{"delayed_bang_expansion", []string{`!PATH!`}, true},
		{"newline", []string{"ok", "line1\nline2"}, true},
		{"carriage_return", []string{"line1\rline2"}, true},
		{"nul_byte", []string{"abc\x00def"}, true},
		{"ampersand", []string{"a&calc"}, false},
		{"pipe", []string{"a|calc"}, false},
		{"redirect_gt", []string{"a>out.txt"}, false},
		{"redirect_lt", []string{"a<in.txt"}, false},
		{"caret", []string{"a^b"}, false},
		{"paren", []string{"(calc)"}, false},
	}
	for _, tc := range unsafeStrictCases {
		if err := ValidateWindowsBatchArgs(`C:\tools\demo.cmd`, tc.args, true); err == nil {
			t.Fatalf("expected ValidateWindowsBatchArgs(strict=true) to reject %s (%q)", tc.name, tc.args)
		}
		if tc.cmdLineMustBlock {
			if _, err := BuildWindowsCmdCommandLine(`C:\tools\demo.cmd`, tc.args); err == nil {
				t.Fatalf("expected BuildWindowsCmdCommandLine to reject %s (%q)", tc.name, tc.args)
			}
		}
	}
	if _, err := BuildWindowsCmdCommandLine(`C:\tools\bad&demo.cmd`, []string{"--ok"}); err == nil {
		t.Fatalf("expected BuildWindowsCmdCommandLine to reject unsafe executable metacharacter")
	}

	safeArgs := []string{"--version", `C:\Users\dev\my project\file.txt`, "foo=bar", "https://example.com/a?b=1"}
	if err := ValidateWindowsBatchArgs(`C:\tools\demo.cmd`, safeArgs, true); err != nil {
		t.Fatalf("expected safe args to pass ValidateWindowsBatchArgs, got: %v", err)
	}
	cmdLine, err := BuildWindowsCmdCommandLine(`C:\Program Files\Demo\run.cmd`, safeArgs)
	if err != nil {
		t.Fatalf("BuildWindowsCmdCommandLine safe failed: %v", err)
	}
	if !strings.Contains(cmdLine, `"C:\Program Files\Demo\run.cmd"`) || !strings.Contains(cmdLine, `"C:\Users\dev\my project\file.txt"`) {
		t.Fatalf("expected quoted paths in cmdLine, got: %s", cmdLine)
	}
}

func TestSearchFilesSymlinkAndSensitiveBoundary(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	safeFile := filepath.Join(root, "safe.txt")
	envFile := filepath.Join(root, ".env")
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(safeFile, []byte("needle_token_123\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(envFile, []byte("SECRET_KEY=needle_token_123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideFile, []byte("outside needle_token_123\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	symlinkCreated := true
	if err := os.Symlink(outsideFile, filepath.Join(root, "escape_file.txt")); err != nil {
		symlinkCreated = false
	}
	if symlinkCreated {
		_ = os.Symlink(outside, filepath.Join(root, "escape_dir"))
	}

	cfg := NewRuntimeConfigWithOverrides(root, map[string]string{
		"LOCAL_CONTROL_ROOTS": root,
	})
	allowedCheck := func(candidate string) (string, bool) {
		p, err := cfg.ResolveAllowedPath(candidate, false, "read")
		if err != nil {
			return "", false
		}
		return p, true
	}

	// 1. Filename search (includeHidden=true to prove private runtime segment & symlinks stay blocked)
	nameRes := SearchFiles(context.Background(), SearchOptions{
		RootDir:               root,
		Query:                 "txt",
		IncludeHidden:         true,
		ExplicitIncludeHidden: true,
		SensitiveGuard:        true,
		AllowedPathCheck:      allowedCheck,
		MaxResults:            50,
	})
	foundSafe := false
	for _, it := range nameRes.Entries {
		base := strings.ToLower(filepath.Base(it.Path))
		if base == "safe.txt" {
			foundSafe = true
		}
		if base == ".env" || base == "escape_file.txt" || base == "secret.txt" {
			t.Fatalf("filename search leaked blocked path: %s", it.Path)
		}
	}
	if !foundSafe {
		t.Fatalf("expected filename search to find safe.txt, got %+v", nameRes.Entries)
	}

	// 2. Content search
	contentRes := SearchFiles(context.Background(), SearchOptions{
		RootDir:               root,
		Content:               "needle_token_123",
		IncludeHidden:         true,
		ExplicitIncludeHidden: true,
		SensitiveGuard:        true,
		AllowedPathCheck:      allowedCheck,
		MaxResults:            50,
	})
	foundContentSafe := false
	for _, it := range contentRes.Entries {
		base := strings.ToLower(filepath.Base(it.Path))
		if base == "safe.txt" {
			foundContentSafe = true
		}
		if base == ".env" || base == "escape_file.txt" || base == "secret.txt" {
			t.Fatalf("content search leaked blocked path: %s", it.Path)
		}
	}
	if !foundContentSafe {
		t.Fatalf("expected content search to match safe.txt, got %+v", contentRes.Entries)
	}
	if !symlinkCreated && runtime.GOOS != "windows" {
		t.Fatalf("expected symlink creation to succeed on non-Windows")
	}
}

func TestOAuthRevocationPruningAndWatermark(t *testing.T) {
	tmp := t.TempDir()
	cfg := NewRuntimeConfigWithOverrides(tmp, map[string]string{
		"LOCAL_CONTROL_ROOTS": tmp,
		"SECRET_KEY":          "watermark-test-secret-0123456789",
	})
	auth := NewAuthService(cfg)

	now := time.Now().UTC()
	activeCreated := now.Add(-2 * time.Hour)
	activeGrant := OAuthGrant{
		GrantID:   "grant-active-old",
		ClientID:  "client-active",
		Scope:     OAuthScopeRead,
		CreatedAt: activeCreated,
		ExpiresAt: now.Add(24 * time.Hour),
	}
	auth.recordGrant(activeGrant)

	// Issue a stateless v2 token for the older active grant.
	activeToken := auth.signOAuthTokenV2(
		activeGrant.ClientID,
		activeGrant.GrantID,
		activeGrant.Scope,
		activeCreated,
		activeGrant.ExpiresAt,
	)

	// Insert an already-expired revoked grant (should be GC'd without advancing watermark)
	// plus 1030 unexpired revoked tombstones (> maxRevokedOAuthGrant=1024).
	victimIssued := now.Add(-90 * time.Minute)
	victimRevoked := now.Add(-80 * time.Minute)
	victimGrant := OAuthGrant{
		GrantID:   "grant-revoked-victim",
		ClientID:  "client-victim",
		Scope:     OAuthScopeRead + " " + OAuthScopeControl,
		CreatedAt: victimIssued,
		ExpiresAt: now.Add(24 * time.Hour),
		RevokedAt: victimRevoked,
	}
	victimToken := auth.signOAuthTokenV2(
		victimGrant.ClientID,
		victimGrant.GrantID,
		victimGrant.Scope,
		victimIssued,
		victimGrant.ExpiresAt,
	)

	auth.mu.Lock()
	auth.grants["grant-expired-revoked"] = OAuthGrant{
		GrantID:   "grant-expired-revoked",
		ClientID:  "expired",
		Scope:     OAuthScopeRead,
		CreatedAt: now.Add(-48 * time.Hour),
		ExpiresAt: now.Add(-1 * time.Hour),
		RevokedAt: now.Add(-2 * time.Hour),
	}
	auth.grants[victimGrant.GrantID] = victimGrant
	for i := 0; i < maxRevokedOAuthGrant+5; i++ {
		id := fmt.Sprintf("grant-revoked-%04d", i)
		ts := victimRevoked.Add(time.Duration(i+1) * time.Millisecond)
		auth.grants[id] = OAuthGrant{
			GrantID:   id,
			ClientID:  "flood-client",
			Scope:     OAuthScopeRead,
			CreatedAt: ts,
			ExpiresAt: now.Add(24 * time.Hour),
			RevokedAt: ts,
		}
	}
	auth.saveGrantsLocked()
	auth.mu.Unlock()

	// Verify expired tombstone was GC'd, victim tombstone was compacted, and watermark was persisted.
	auth.mu.RLock()
	_, expiredStillThere := auth.grants["grant-expired-revoked"]
	_, victimStillThere := auth.grants[victimGrant.GrantID]
	_, activeStillThere := auth.grants[activeGrant.GrantID]
	wm := auth.revokedBefore
	auth.mu.RUnlock()

	if expiredStillThere {
		t.Fatalf("expected expired revoked grant to be garbage-collected")
	}
	if victimStillThere {
		t.Fatalf("expected oldest excess revoked tombstone to be compacted out of map")
	}
	if !activeStillThere {
		t.Fatalf("expected active older grant to remain in store")
	}
	if wm.IsZero() || wm.Before(victimRevoked.Truncate(time.Millisecond)) {
		t.Fatalf("expected revokedBefore watermark >= %v, got %v", victimRevoked, wm)
	}

	// Simulate process restart with a fresh AuthService reading oauth-grants.json from disk.
	authReloaded := NewAuthService(cfg)

	reqVictim := httptest.NewRequest("POST", "/mcp", nil)
	reqVictim.Header.Set("Authorization", "Bearer "+victimToken)
	if ctx := authReloaded.AuthenticateRequest(reqVictim); ctx.Kind != "" && ctx.Kind != "anonymous" {
		t.Fatalf("evicted revoked token MUST stay rejected across restart via revokedBefore watermark, got %+v", ctx)
	}

	reqActive := httptest.NewRequest("POST", "/mcp", nil)
	reqActive.Header.Set("Authorization", "Bearer "+activeToken)
	if ctx := authReloaded.AuthenticateRequest(reqActive); ctx.Kind != "oauth" || ctx.GrantID != activeGrant.GrantID {
		t.Fatalf("older still-active grant MUST stay valid after tombstone compaction, got ctx=%+v", ctx)
	}
}

func TestInstructionsSkillsCatalogBudget(t *testing.T) {
	// 1. Description folding and 60-rune ASCII "..." truncation
	folded := TruncateSkillDescription("Line one\n\t  line two   "+strings.Repeat("测", 80), MaxInstructionsSkillDescChars)
	if strings.Contains(folded, "\n") || strings.Contains(folded, "\t") {
		t.Fatalf("expected whitespace folded, got %q", folded)
	}
	if len([]rune(folded)) != MaxInstructionsSkillDescChars || !strings.HasSuffix(folded, "...") {
		t.Fatalf("expected %d runes ending with ..., got len=%d %q", MaxInstructionsSkillDescChars, len([]rune(folded)), folded)
	}

	// 2. Locale hints (zh / en / ja)
	sample := []DiscoveredSkill{{Name: "alpha", Description: "Short desc"}}
	if s := FormatInstructionsSkillsSection(sample, "/skills", "zh", 100, 60, 8000); !strings.Contains(s, "computer_status(includeSkillDetails=true)") || !strings.Contains(s, "匹配到相关技能") {
		t.Fatalf("unexpected zh section: %s", s)
	}
	if s := FormatInstructionsSkillsSection(sample, "/skills", "en", 100, 60, 8000); !strings.Contains(s, "Read a matching skill") {
		t.Fatalf("unexpected en section: %s", s)
	}
	if s := FormatInstructionsSkillsSection(sample, "/skills", "ja", 100, 60, 8000); !strings.Contains(s, "該当スキル") {
		t.Fatalf("unexpected ja section: %s", s)
	}

	// 3. 100-item cap + 8000-char hard budget with names-only degradation
	many := make([]DiscoveredSkill, 120)
	for i := range many {
		many[i] = DiscoveredSkill{
			Name:        fmt.Sprintf("skill-item-%03d-long-identifier-name", i),
			Description: strings.Repeat("description text for budget test ", 4),
		}
	}
	fullOut := FormatInstructionsSkillsSection(many, "/skills", "en", MaxInstructionsSkills, MaxInstructionsSkillDescChars, MaxInstructionsSkillsChars)
	if len([]rune(fullOut)) > MaxInstructionsSkillsChars {
		t.Fatalf("expected skills section <= %d chars, got %d", MaxInstructionsSkillsChars, len([]rune(fullOut)))
	}
	if !strings.Contains(fullOut, "+20 more") {
		t.Fatalf("expected '+20 more' overflow indicator for 120 skills, got tail: %s", fullOut[len(fullOut)-200:])
	}

	// Medium budget omits excess descriptions while keeping all 40 skill names
	medOut := FormatInstructionsSkillsSection(many[:40], "/skills", "en", 100, 60, 2600)
	if len([]rune(medOut)) > 2600 {
		t.Fatalf("expected medium skills section <= 2600 chars, got %d", len([]rune(medOut)))
	}
	if !strings.Contains(medOut, "description(s) omitted for budget") {
		t.Fatalf("expected budget omission notice in medium budget, got:\n%s", medOut)
	}

	// Extreme tight budget gracefully degrades to names-only + overflow count
	tightOut := FormatInstructionsSkillsSection(many[:40], "/skills", "en", 100, 60, 1200)
	if len([]rune(tightOut)) > 1200 {
		t.Fatalf("expected tight skills section <= 1200 chars, got %d", len([]rune(tightOut)))
	}
	if !strings.Contains(tightOut, "Skills (names only):") || !strings.Contains(tightOut, "more; call computer_status") {
		t.Fatalf("expected names-only fallback + overflow indicator, got:\n%s", tightOut)
	}
}

func TestInstallAndUninstallSplitMeshSkills(t *testing.T) {
	home := t.TempDir()
	// Pre-create a user-authored localmcp-search skill in ~/.agents/skills (primary default target)
	// WITHOUT the .localmcp-managed marker.
	userSkillDir := filepath.Join(home, ".agents", "skills", "localmcp-search")
	if err := os.MkdirAll(userSkillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	customContent := "---\nname: localmcp-search\ndescription: user custom search skill\n---\nDO NOT OVERWRITE\n"
	if err := os.WriteFile(filepath.Join(userSkillDir, "SKILL.md"), []byte(customContent), 0o644); err != nil {
		t.Fatal(err)
	}

	res := InstallMeshSkills(home)
	if len(res.Skills) != 4 {
		t.Fatalf("expected 4 managed mesh skills, got %v", res.Skills)
	}
	for _, name := range []string{"localmcp-mesh", "localmcp-sessions", "localmcp-notify"} {
		d := filepath.Join(home, ".agents", "skills", name)
		if _, err := os.Stat(filepath.Join(d, "SKILL.md")); err != nil {
			t.Fatalf("expected managed skill %s SKILL.md to be installed: %v", name, err)
		}
		if _, err := os.Stat(filepath.Join(d, managedSkillMarkerFile)); err != nil {
			t.Fatalf("expected managed marker in %s: %v", name, err)
		}
	}
	// User-authored localmcp-search must NOT be overwritten
	gotCustom, err := os.ReadFile(filepath.Join(userSkillDir, "SKILL.md"))
	if err != nil || string(gotCustom) != customContent {
		t.Fatalf("user-authored localmcp-search was clobbered: %q err=%v", string(gotCustom), err)
	}

	// Uninstall must remove the 3 managed skills while preserving user-authored localmcp-search
	UninstallMeshSkills(home)
	for _, name := range []string{"localmcp-mesh", "localmcp-sessions", "localmcp-notify"} {
		if _, err := os.Stat(filepath.Join(home, ".agents", "skills", name)); !os.IsNotExist(err) {
			t.Fatalf("expected managed skill %s to be uninstalled", name)
		}
	}
	if _, err := os.Stat(filepath.Join(userSkillDir, "SKILL.md")); err != nil {
		t.Fatalf("expected user-authored localmcp-search to survive uninstall: %v", err)
	}
}

func TestFormatTsfunnelExitHint(t *testing.T) {
	if h := formatTsfunnelExitHint("netlinkrib: permission denied"); !strings.Contains(h, "NETLINK_ROUTE") || !strings.Contains(h, "LOCALMCP_ANDROID_INTERFACES") {
		t.Fatalf("unexpected netlink hint: %q", h)
	}
	if h := formatTsfunnelExitHint("Funnel not available: MagicDNS is disabled"); !strings.Contains(h, "MagicDNS") || !strings.Contains(h, "Tailscale Admin Console") {
		t.Fatalf("unexpected MagicDNS hint: %q", h)
	}
	if h := formatTsfunnelExitHint("ordinary transient timeout"); h != "" {
		t.Fatalf("expected empty hint for generic error, got %q", h)
	}
}
