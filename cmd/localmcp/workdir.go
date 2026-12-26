package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/x500x/local-mcp-go/internal/core"
)

func cleanAbsDir(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	if abs, err := filepath.Abs(dir); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(dir)
}

func sameDirPath(a, b string) bool {
	ca := cleanAbsDir(a)
	cb := cleanAbsDir(b)
	if ca == "" || cb == "" {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func isUnusableSystemWorkDir(dir string) bool {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" || trimmed == "/" {
		return true
	}
	if runtime.GOOS == "windows" {
		clean := cleanAbsDir(trimmed)
		for _, envKey := range []string{"SystemRoot", "WINDIR"} {
			if sr := strings.TrimSpace(os.Getenv(envKey)); sr != "" {
				if core.IsPathInside(cleanAbsDir(sr), clean) {
					return true
				}
			}
		}
		if core.IsPathInside(`C:\Windows`, clean) {
			return true
		}
	}
	return false
}

func isWritableDir(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return false
	}
	f, err := os.CreateTemp(dir, ".localmcp-write-probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func hasArtifactsDir(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	st, err := os.Stat(filepath.Join(dir, ".mcp-artifacts"))
	return err == nil && st.IsDir()
}

func hasStrictLocalMCPState(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	return hasArtifactsDir(dir) || core.IsLocalMCPEnvFile(filepath.Join(dir, ".env"), true)
}

func hasLocalMCPState(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	return hasArtifactsDir(dir) || core.IsLocalMCPEnvFile(filepath.Join(dir, ".env"), false)
}

func portableExeDir(exePath string) (string, bool) {
	raw := strings.TrimSpace(exePath)
	if raw == "" {
		return "", false
	}
	if resolved, err := filepath.EvalSymlinks(raw); err == nil && resolved != "" {
		raw = resolved
	}
	dir := cleanAbsDir(filepath.Dir(raw))
	if dir == "" || dir == "/" || isUnusableSystemWorkDir(dir) {
		return "", false
	}
	slashLower := strings.ToLower(filepath.ToSlash(dir))
	if strings.Contains(slashLower, ".app/contents/macos") ||
		strings.Contains(slashLower, "/tmp/.mount_") ||
		strings.Contains(slashLower, "/data/app/") ||
		strings.Contains(slashLower, "/go-build") {
		return "", false
	}
	if appDir := strings.TrimSpace(os.Getenv("APPDIR")); appDir != "" && core.IsPathInside(cleanAbsDir(appDir), dir) {
		return "", false
	}
	if tmpDir := strings.TrimSpace(os.TempDir()); tmpDir != "" && core.IsPathInside(cleanAbsDir(tmpDir), dir) {
		return "", false
	}

	home, _ := os.UserHomeDir()
	if runtime.GOOS == "windows" {
		for _, pfKey := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
			if pf := strings.TrimSpace(os.Getenv(pfKey)); pf != "" && core.IsPathInside(cleanAbsDir(pf), dir) {
				// Program Files is normally read-only; only accept if it already holds writable LocalMCP state.
				if !(hasLocalMCPState(dir) && isWritableDir(dir)) {
					return "", false
				}
			}
		}
		if home != "" {
			if sameDirPath(dir, filepath.Join(home, "go", "bin")) {
				return "", false
			}
		}
		return dir, true
	}

	systemBins := []string{
		"/bin", "/sbin", "/usr/bin", "/usr/sbin",
		"/usr/local/bin", "/usr/local/sbin", "/opt/homebrew/bin",
	}
	if home != "" {
		systemBins = append(systemBins,
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, "go", "bin"),
		)
	}
	if prefix := strings.TrimSpace(os.Getenv("PREFIX")); prefix != "" {
		systemBins = append(systemBins, filepath.Join(prefix, "bin"))
	}
	for _, b := range systemBins {
		if sameDirPath(dir, b) {
			return "", false
		}
	}
	return dir, true
}

// resolveWorkDir picks the instance working directory (where .env and .mcp-artifacts live)
// consistently across direct launches, shortcuts, PATH invocations, Task Scheduler / pre-login
// services, and single-root CLI launches.
func resolveWorkDir(cwd, exePath string, cliRoots []string, envLookup func(string) string) (workDir string, shouldChdir bool) {
	if envLookup == nil {
		envLookup = os.Getenv
	}
	explicitDotEnv := strings.TrimSpace(envLookup("DOTENV_CONFIG_PATH"))
	explicitRuntimeDir := strings.TrimSpace(envLookup("LOCALMCP_RUNTIME_DIR"))

	origCwd := strings.TrimSpace(cwd)
	cwdUnusable := isUnusableSystemWorkDir(origCwd) || !isWritableDir(origCwd)
	workDir = cleanAbsDir(origCwd)

	if cwdUnusable {
		shouldChdir = true
		switch {
		case explicitRuntimeDir != "":
			workDir = cleanAbsDir(core.ExpandHome(explicitRuntimeDir))
		case explicitDotEnv != "" && filepath.IsAbs(core.ExpandHome(explicitDotEnv)):
			workDir = cleanAbsDir(filepath.Dir(core.ExpandHome(explicitDotEnv)))
		default:
			if exeDir, ok := portableExeDir(exePath); ok && isWritableDir(exeDir) {
				workDir = exeDir
			} else if home, err := os.UserHomeDir(); err == nil && home != "" {
				workDir = cleanAbsDir(home)
			}
		}
	}

	if explicitDotEnv != "" {
		return workDir, shouldChdir
	}

	if len(cliRoots) == 1 {
		cand := cleanAbsDir(cliRoots[0])
		if !hasStrictLocalMCPState(workDir) &&
			(hasStrictLocalMCPState(cand) || (!hasLocalMCPState(workDir) && core.IsLocalMCPEnvFile(filepath.Join(cand, ".env"), false))) {
			return cand, shouldChdir
		}
	}

	if !hasLocalMCPState(workDir) {
		if exeDir, ok := portableExeDir(exePath); ok && !sameDirPath(exeDir, workDir) && hasLocalMCPState(exeDir) {
			return exeDir, shouldChdir
		}
	}

	return workDir, shouldChdir
}

// safeProcessEnvKeys lists non-secret configuration keys that downstream subsystems
// (proxy detection, downloader mirrors, updater overrides, CUA, masking, engine paths)
// read from process environment variables. Syncing them from .env keeps .env authoritative
// without ever leaking secrets (SECRET_KEY, control PIN, tunnel tokens) into os.Environ().
var safeProcessEnvKeys = []string{
	"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY",
	"http_proxy", "https_proxy", "all_proxy", "no_proxy",
	"LOCAL_MCP_CF_PROTOCOL",
	"LOCAL_MCP_TUNNEL_SYSTEM_PROXY",
	"LOCALMCP_GITHUB_MIRROR",
	"LOCAL_MCP_GITHUB_MIRROR",
	"LOCALMCP_UPDATE_REPO",
	"LOCALMCP_UPDATE_API_BASE",
	"LOCAL_MCP_CUA_RESTORE_FOCUS",
	"MIMOCODE_BIN_PATH",
	"LOCALMCP_LINUX_DESKTOP",
	"LOCALMCP_HYPRLAND_TOOLS",
	"LOCALMCP_DNS_SERVERS",
	"LOCALMCP_DEVICE_NAME",
	"REDACT",
	"REDACT_SHAPE",
	"REDACT_PERSONAL",
	"REDACT_WORDS",
	"REDACT_WORDS_ANY_CASE",
	"REDACT_WORDS_WHOLE",
	"REDACT_ALLOW",
	"REDACT_IMAGES_OFF",
	"REDACT_IMAGES_STRICT",
}

type processEnvSyncer struct {
	mu       sync.Mutex
	origHad  map[string]bool
	origVals map[string]string
	applied  map[string]struct{}
}

func newProcessEnvSyncer(origEnv []string) *processEnvSyncer {
	s := &processEnvSyncer{
		origHad:  make(map[string]bool, len(safeProcessEnvKeys)),
		origVals: make(map[string]string, len(safeProcessEnvKeys)),
		applied:  make(map[string]struct{}),
	}
	origMap := make(map[string]string, len(origEnv))
	for _, kv := range origEnv {
		if idx := strings.IndexByte(kv, '='); idx > 0 {
			origMap[kv[:idx]] = kv[idx+1:]
		}
	}
	for _, k := range safeProcessEnvKeys {
		if v, ok := origMap[k]; ok {
			s.origHad[k] = true
			s.origVals[k] = v
		}
	}
	return s
}

func (s *processEnvSyncer) Sync(cfg *core.RuntimeConfig) {
	if s == nil || cfg == nil {
		return
	}
	snap := cfg.EnvSnapshot()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range safeProcessEnvKeys {
		if v, ok := snap[k]; ok {
			if cur, had := os.LookupEnv(k); !had || cur != v {
				_ = os.Setenv(k, v)
			}
			s.applied[k] = struct{}{}
			continue
		}
		if _, wasApplied := s.applied[k]; wasApplied {
			if s.origHad[k] {
				_ = os.Setenv(k, s.origVals[k])
			} else {
				_ = os.Unsetenv(k)
			}
			delete(s.applied, k)
		}
	}
}
