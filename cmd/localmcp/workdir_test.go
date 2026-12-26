package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/x500x/local-mcp-go/internal/core"
)

func TestResolveWorkDirFallbackToPortableExeDir(t *testing.T) {
	base := t.TempDir()
	// portableExeDir intentionally excludes os.TempDir(), so test with a non-temp path via a custom root if needed,
	// or test resolveWorkDir behavior when exeDir is outside os.TempDir().
	// Instead, verify with a directory under cwd (repo workspace temp) or test helper behavior cleanly.
	cwdDir := filepath.Join(base, "other-cwd")
	if err := os.MkdirAll(cwdDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Put a non-LocalMCP project .env in cwdDir (e.g. Node/Python app).
	if err := os.WriteFile(filepath.Join(cwdDir, ".env"), []byte("DATABASE_URL=postgres://localhost/app\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Create a fake portable exe directory inside current repo's .mcp-artifacts temp-free area?
	// No: better to avoid touching the repo tree; let's temporarily override TMPDIR/TEMP to a separate subdir!
	isolatedTmp := filepath.Join(base, "sys-tmp")
	if err := os.MkdirAll(isolatedTmp, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", isolatedTmp)
	t.Setenv("TEMP", isolatedTmp)
	t.Setenv("TMP", isolatedTmp)

	exeDir := filepath.Join(base, "portable-localmcp")
	if err := os.MkdirAll(exeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	exePath := filepath.Join(exeDir, "localmcp")
	if runtime.GOOS == "windows" {
		exePath += ".exe"
	}
	if err := os.WriteFile(exePath, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := core.WriteDotEnv(filepath.Join(exeDir, ".env"), map[string]string{
		"PORT":       "18791",
		"SECRET_KEY": "portable-secret",
	}); err != nil {
		t.Fatal(err)
	}

	emptyEnv := func(string) string { return "" }

	// 1. Launched from another cwd (even with an unrelated webapp .env) -> finds exeDir/.env.
	got, _ := resolveWorkDir(cwdDir, exePath, nil, emptyEnv)
	if !sameDirPath(got, exeDir) {
		t.Fatalf("resolveWorkDir from unrelated cwd = %q, want exeDir %q", got, exeDir)
	}

	// 2. Launched with explicit DOTENV_CONFIG_PATH -> does NOT hijack cwd.
	gotExplicit, _ := resolveWorkDir(cwdDir, exePath, nil, func(k string) string {
		if k == "DOTENV_CONFIG_PATH" {
			return filepath.Join(cwdDir, "custom.env")
		}
		return ""
	})
	if !sameDirPath(gotExplicit, cwdDir) {
		t.Fatalf("resolveWorkDir with DOTENV_CONFIG_PATH = %q, want cwd %q", gotExplicit, cwdDir)
	}

	// 3. When cwd itself already has LocalMCP state, keep cwd and do NOT let --root webapp/.env hijack it.
	if err := core.WriteDotEnv(filepath.Join(cwdDir, ".env"), map[string]string{
		"SECRET_KEY": "cwd-localmcp-secret",
	}); err != nil {
		t.Fatal(err)
	}
	webappRoot := filepath.Join(base, "webapp")
	if err := os.MkdirAll(webappRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(webappRoot, ".env"), []byte("DATABASE_URL=sqlite:///app.db\nPORT=3000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gotWithRoot, _ := resolveWorkDir(cwdDir, exePath, []string{webappRoot}, emptyEnv)
	if !sameDirPath(gotWithRoot, cwdDir) {
		t.Fatalf("resolveWorkDir with --root webapp = %q, want cwd %q", gotWithRoot, cwdDir)
	}

	// 4. Unusable system cwd (e.g. "/" or Windows System32) falls back to writable portable exeDir.
	sysDir := "/"
	if runtime.GOOS == "windows" {
		sysDir = `C:\Windows\System32`
	}
	gotSys, shouldChdir := resolveWorkDir(sysDir, exePath, nil, emptyEnv)
	if !shouldChdir || !sameDirPath(gotSys, exeDir) {
		t.Fatalf("resolveWorkDir from system dir %q = (%q, chdir=%v), want (%q, true)", sysDir, gotSys, shouldChdir, exeDir)
	}

	// 5. Single --root pointing at a real LocalMCP instance directory is picked when cwd has no LocalMCP state.
	emptyCwd := filepath.Join(base, "empty-cwd")
	if err := os.MkdirAll(emptyCwd, 0o755); err != nil {
		t.Fatal(err)
	}
	instRoot := filepath.Join(base, "instance-root")
	if err := os.MkdirAll(filepath.Join(instRoot, ".mcp-artifacts"), 0o700); err != nil {
		t.Fatal(err)
	}
	gotInst, _ := resolveWorkDir(emptyCwd, exePath, []string{instRoot}, emptyEnv)
	if !sameDirPath(gotInst, instRoot) {
		t.Fatalf("resolveWorkDir with --root LocalMCP instance = %q, want %q", gotInst, instRoot)
	}
}

func TestProcessEnvSyncerSyncsSafeKeysWithoutLeakingSecrets(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	t.Setenv("LOCAL_MCP_CF_PROTOCOL", "")
	t.Setenv("LOCALMCP_GITHUB_MIRROR", "")
	t.Setenv("SECRET_KEY", "")
	t.Setenv("CF_TUNNEL_TOKEN", "")
	_ = os.Unsetenv("LOCAL_MCP_CF_PROTOCOL")
	_ = os.Unsetenv("LOCALMCP_GITHUB_MIRROR")
	_ = os.Unsetenv("SECRET_KEY")
	_ = os.Unsetenv("CF_TUNNEL_TOKEN")

	if err := core.WriteDotEnv(envPath, map[string]string{
		"LOCAL_MCP_CF_PROTOCOL":  "quic",
		"LOCALMCP_GITHUB_MIRROR": "https://mirror.example.com",
		"SECRET_KEY":             "must-not-leak",
		"CF_TUNNEL_TOKEN":        "token-must-not-leak",
	}); err != nil {
		t.Fatal(err)
	}

	syncer := newProcessEnvSyncer(os.Environ())
	rc := core.NewRuntimeConfig(dir)
	syncer.Sync(rc)

	if got := os.Getenv("LOCAL_MCP_CF_PROTOCOL"); got != "quic" {
		t.Fatalf("LOCAL_MCP_CF_PROTOCOL = %q, want quic", got)
	}
	if got := os.Getenv("LOCALMCP_GITHUB_MIRROR"); got != "https://mirror.example.com" {
		t.Fatalf("LOCALMCP_GITHUB_MIRROR = %q, want https://mirror.example.com", got)
	}
	if got := os.Getenv("SECRET_KEY"); got != "" {
		t.Fatalf("SECRET_KEY leaked into os.Environ(): %q", got)
	}
	if got := os.Getenv("CF_TUNNEL_TOKEN"); got != "" {
		t.Fatalf("CF_TUNNEL_TOKEN leaked into os.Environ(): %q", got)
	}

	// Removing from .env and reloading restores/unsets process env.
	if err := core.WriteDotEnv(envPath, map[string]string{
		"SECRET_KEY": "must-not-leak",
	}); err != nil {
		t.Fatal(err)
	}
	rc.Reload(true)
	syncer.Sync(rc)
	if _, exists := os.LookupEnv("LOCAL_MCP_CF_PROTOCOL"); exists {
		t.Fatalf("expected LOCAL_MCP_CF_PROTOCOL to be unset after removal from .env")
	}
}
