package agents

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/x500x/local-mcp-go/internal/core"
)

type winCodexArchTarget struct {
	targetTriple    string
	platformPackage string
	packageLeaf     string
}

func resolveWinCodexArchTarget(goarch string) (winCodexArchTarget, bool) {
	switch strings.ToLower(strings.TrimSpace(goarch)) {
	case "amd64", "x64":
		return winCodexArchTarget{
			targetTriple:    "x86_64-pc-windows-msvc",
			platformPackage: "@openai/codex-win32-x64",
			packageLeaf:     "codex-win32-x64",
		}, true
	case "arm64":
		return winCodexArchTarget{
			targetTriple:    "aarch64-pc-windows-msvc",
			platformPackage: "@openai/codex-win32-arm64",
			packageLeaf:     "codex-win32-arm64",
		}, true
	default:
		return winCodexArchTarget{}, false
	}
}

var npmCmdShimEntryRe = regexp.MustCompile(`(?i)(?:%dp0%|%~dp0)[\\/]([^"\r\n]+\.(?:mjs|cjs|js))"?`)

func resolveNodeEntryFromNpmCmdShim(cmdPath string) string {
	binDir := filepath.Dir(cmdPath)
	stdEntry := filepath.Join(binDir, "node_modules", "@openai", "codex", "bin", "codex.js")
	if fileExistsRegular(stdEntry) {
		return stdEntry
	}
	raw, err := os.ReadFile(cmdPath)
	if err != nil {
		return ""
	}
	m := npmCmdShimEntryRe.FindStringSubmatch(string(raw))
	if len(m) >= 2 {
		rel := strings.ReplaceAll(strings.ReplaceAll(m[1], "/", string(filepath.Separator)), "\\", string(filepath.Separator))
		cand := filepath.Clean(filepath.Join(binDir, rel))
		if fileExistsRegular(cand) {
			return cand
		}
	}
	return ""
}

func findNpmCodexPackageRoot(entryPath string) string {
	dir := filepath.Dir(entryPath)
	for depth := 0; depth < 4; depth++ {
		pkgPath := filepath.Join(dir, "package.json")
		if fileExistsRegular(pkgPath) {
			if raw, err := os.ReadFile(pkgPath); err == nil {
				var pkg struct {
					Name string `json:"name"`
				}
				if json.Unmarshal(raw, &pkg) == nil && pkg.Name == "@openai/codex" {
					return dir
				}
			}
			break
		}
		parent := filepath.Dir(dir)
		if parent == "" || parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

func resolveNativeCodexBinFromNpmEntry(entryPath, goos, goarch string) string {
	if goos != "windows" {
		return ""
	}
	target, ok := resolveWinCodexArchTarget(goarch)
	if !ok {
		return ""
	}
	cleanEntry := strings.TrimSpace(entryPath)
	ext := strings.ToLower(filepath.Ext(cleanEntry))
	if cleanEntry == "" || (ext != ".js" && ext != ".mjs" && ext != ".cjs") {
		return ""
	}
	pkgRoot := findNpmCodexPackageRoot(cleanEntry)
	if pkgRoot == "" {
		return ""
	}

	roots := []string{pkgRoot}
	if realRoot, err := filepath.EvalSymlinks(pkgRoot); err == nil && realRoot != "" && !strings.EqualFold(realRoot, pkgRoot) {
		roots = append(roots, realRoot)
	}

	var vendorRoots []string
	seen := make(map[string]struct{})
	addVendor := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		key := strings.ToLower(filepath.Clean(dir))
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		vendorRoots = append(vendorRoots, dir)
	}

	for _, root := range roots {
		// Nested layout: <pkgRoot>/node_modules/@openai/codex-win32-x64/vendor
		addVendor(filepath.Join(root, "node_modules", "@openai", target.packageLeaf, "vendor"))
		// Hoisted sibling inside @openai scope: <node_modules>/@openai/codex-win32-x64/vendor
		addVendor(filepath.Join(filepath.Dir(root), target.packageLeaf, "vendor"))
		// Walk ancestor node_modules (pnpm virtual store / monorepo hoisting)
		anc := filepath.Dir(root)
		for up := 0; up < 5 && anc != "" && anc != filepath.Dir(anc); up++ {
			addVendor(filepath.Join(anc, "@openai", target.packageLeaf, "vendor"))
			addVendor(filepath.Join(anc, "node_modules", "@openai", target.packageLeaf, "vendor"))
			anc = filepath.Dir(anc)
		}
		// Legacy monolithic vendor dir inside @openai/codex
		addVendor(filepath.Join(root, "vendor"))
	}

	for _, vr := range vendorRoots {
		for _, subDir := range []string{"bin", "codex"} {
			cand := filepath.Join(vr, target.targetTriple, subDir, "codex.exe")
			if fileExistsRegular(cand) {
				return cand
			}
		}
	}
	return ""
}

// ResolveNpmCodexNativeBin resolves a Windows npm `@openai/codex` wrapper (`codex.cmd`/`.bat`
// or `bin/codex.js`) directly to its bundled native `codex.exe`, preventing `bin/codex.js`
// from spawning a visible blank conhost terminal window.
func ResolveNpmCodexNativeBin(binPath, goos, goarch string) string {
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	if goos != "windows" {
		return ""
	}
	clean := strings.TrimSpace(binPath)
	if clean == "" {
		return ""
	}
	ext := strings.ToLower(filepath.Ext(clean))
	switch ext {
	case ".js", ".mjs", ".cjs":
		return resolveNativeCodexBinFromNpmEntry(clean, goos, goarch)
	case ".cmd", ".bat":
		base := strings.TrimSuffix(strings.ToLower(filepath.Base(clean)), ext)
		if base != "codex" {
			return ""
		}
		nodeEntry := resolveNodeEntryFromNpmCmdShim(clean)
		if nodeEntry == "" {
			return ""
		}
		return resolveNativeCodexBinFromNpmEntry(nodeEntry, goos, goarch)
	default:
		return ""
	}
}

// ResolvePreferredNativeCodexBin upgrades a Windows codex.cmd/.bat/codex.js path to the
// bundled native codex.exe when available, preserving explicit CODEX_BIN and safe fallback.
func ResolvePreferredNativeCodexBin(pathBin string, envLookup func(string) string, goos, goarch string) string {
	if envLookup == nil {
		envLookup = os.Getenv
	}
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	if custom := strings.TrimSpace(envLookup("CODEX_BIN")); custom != "" && fileExistsRegular(custom) {
		if native := ResolveNpmCodexNativeBin(custom, goos, goarch); native != "" {
			return native
		}
		return custom
	}
	trimmed := strings.TrimSpace(pathBin)
	if trimmed == "" {
		return ""
	}
	if native := ResolveNpmCodexNativeBin(trimmed, goos, goarch); native != "" {
		return native
	}
	return trimmed
}

// --- WorkBuddy / CodeBuddy Session Isolation, Model Normalization & Stream Parser ---

var workBuddyFreeRoutingModelRe = regexp.MustCompile(`(?i)^(?:hy\d+(?:\.\d+)?|hunyuan|deepseek|glm|kimi|minimax|qwen|step|mimo|space-bunny)[a-z0-9._-]*-free$`)

var workBuddyNonCLIModels = map[string]bool{
	"unknown":        true,
	"auto":           true,
	"auto-chat":      true,
	"fast-model":     true,
	"balanced-model": true,
	"deep-model":     true,
	"default":        true,
}

// NormalizeWorkBuddyModelID strips desktop billing/routing `-free` suffixes (such as `hy4.1-flash-free`)
// that fail with HTTP 400 (`service info not found`) when forwarded to `codebuddy --model`.
func NormalizeWorkBuddyModelID(rawModel, fallbackModel string) string {
	clean := strings.TrimSpace(rawModel)
	cleanFallback := strings.TrimSpace(fallbackModel)
	if clean == "" {
		if cleanFallback == "" {
			return ""
		}
		clean = cleanFallback
		cleanFallback = ""
	}
	if cleanFallback != "" && strings.EqualFold(clean, cleanFallback+"-free") {
		return cleanFallback
	}
	if workBuddyFreeRoutingModelRe.MatchString(clean) {
		return clean[:len(clean)-len("-free")]
	}
	return clean
}

// NormalizeWorkBuddyCLIModel normalizes a WorkBuddy model ID and omits desktop-only tier placeholders.
func NormalizeWorkBuddyCLIModel(rawModel, fallbackModel string) string {
	norm := NormalizeWorkBuddyModelID(rawModel, fallbackModel)
	if norm == "" {
		return ""
	}
	if workBuddyNonCLIModels[strings.ToLower(norm)] {
		return ""
	}
	return norm
}

// WorkBuddySessionContext holds the isolated config directory, working directory, and model for a WorkBuddy/CodeBuddy session.
type WorkBuddySessionContext struct {
	Cwd       string
	ConfigDir string
	HostID    string
	FilePath  string
	Model     string
	Env       map[string]string
}

type workBuddyConfigDirEntry struct {
	configDir string
	hostID    string
}

func resolveWorkBuddyConfigDirs(homeDir string, envLookup func(string) string) []workBuddyConfigDirEntry {
	if envLookup == nil {
		envLookup = os.Getenv
	}
	var out []workBuddyConfigDirEntry
	seen := make(map[string]struct{})
	add := func(dir, hostID string) {
		clean := strings.TrimSpace(dir)
		if clean == "" {
			return
		}
		abs, err := filepath.Abs(clean)
		if err != nil {
			abs = filepath.Clean(clean)
		}
		key := abs
		if runtime.GOOS == "windows" {
			key = strings.ToLower(abs)
		}
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, workBuddyConfigDirEntry{configDir: abs, hostID: hostID})
	}
	if v := envLookup("WORKBUDDY_CONFIG_DIR"); v != "" {
		add(v, "workbuddy")
	}
	if homeDir != "" {
		add(filepath.Join(homeDir, ".workbuddy"), "workbuddy")
	}
	if v := envLookup("CODEBUDDY_CONFIG_DIR"); v != "" {
		add(v, "codebuddy")
	}
	if homeDir != "" {
		add(filepath.Join(homeDir, ".codebuddy"), "codebuddy")
	}
	return out
}

func readWorkBuddyDBSessionMeta(dbPath, sid string) (cwd string, model string, ok bool) {
	if dbPath == "" || !fileExistsRegular(dbPath) {
		return "", "", false
	}
	err := core.QuerySQLiteTable(dbPath, "sessions", []string{"id", "cwd", "model", "deleted_at"}, func(vals []string) bool {
		if len(vals) < 4 || strings.TrimSpace(vals[0]) != sid {
			return true
		}
		if strings.TrimSpace(vals[3]) != "" {
			return true
		}
		cwd = core.NormalizeCrossPlatformPath(strings.TrimSpace(vals[1]))
		model = NormalizeWorkBuddyModelID(vals[2], "")
		ok = true
		return false
	})
	if err != nil && !ok {
		_ = core.QuerySQLiteTable(dbPath, "sessions", []string{"id", "cwd", "deleted_at"}, func(vals []string) bool {
			if len(vals) < 3 || strings.TrimSpace(vals[0]) != sid {
				return true
			}
			if strings.TrimSpace(vals[2]) != "" {
				return true
			}
			cwd = core.NormalizeCrossPlatformPath(strings.TrimSpace(vals[1]))
			ok = true
			return false
		})
	}
	return cwd, model, ok
}

func parseWorkBuddyJSONLMeta(filePath string) (cwd string, model string) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 16*1024), 2*1024*1024)
	linesRead := 0
	for sc.Scan() && linesRead < 120 {
		linesRead++
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var obj map[string]any
		if json.Unmarshal([]byte(line), &obj) != nil {
			continue
		}
		if cwd == "" {
			if c, _ := obj["cwd"].(string); strings.TrimSpace(c) != "" {
				cwd = core.NormalizeCrossPlatformPath(strings.TrimSpace(c))
			}
		}
		var pModel string
		if pd, ok := obj["providerData"].(map[string]any); ok {
			pModel, _ = pd["model"].(string)
		}
		if pModel == "" {
			pModel, _ = obj["model"].(string)
		}
		if strings.TrimSpace(pModel) != "" {
			model = NormalizeWorkBuddyModelID(pModel, model)
		}
	}
	return cwd, model
}

// FindWorkBuddySessionContext locates a WorkBuddy/CodeBuddy session across ~/.workbuddy and ~/.codebuddy,
// returning CODEBUDDY_CONFIG_DIR so standalone `codebuddy --resume <id>` finds ~/.workbuddy desktop sessions.
func FindWorkBuddySessionContext(homeDir, sessionID string, envLookup func(string) string) *WorkBuddySessionContext {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || strings.HasPrefix(sid, "task_") {
		return nil
	}
	if envLookup == nil {
		envLookup = os.Getenv
	}
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	cfgDirs := resolveWorkBuddyConfigDirs(homeDir, envLookup)
	if len(cfgDirs) == 0 {
		return nil
	}

	var wbDir string
	var dbCwd, dbModel string
	var hasDBMeta bool
	for _, d := range cfgDirs {
		if d.hostID == "workbuddy" && wbDir == "" {
			wbDir = d.configDir
			dbCwd, dbModel, hasDBMeta = readWorkBuddyDBSessionMeta(filepath.Join(wbDir, "workbuddy.db"), sid)
		}
	}

	// Scan projects/<proj>/<sid>.jsonl and projects/<proj>/<parent>/subagents/<sid>.jsonl
	for _, d := range cfgDirs {
		projectsDir := filepath.Join(d.configDir, "projects")
		projEntries, err := os.ReadDir(projectsDir)
		if err != nil {
			continue
		}
		for _, pe := range projEntries {
			if !pe.IsDir() {
				continue
			}
			projPath := filepath.Join(projectsDir, pe.Name())
			directFile := filepath.Join(projPath, sid+".jsonl")
			hitFile := ""
			if st, err := os.Stat(directFile); err == nil && !st.IsDir() && st.Size() > 0 {
				hitFile = directFile
			} else if subEntries, serr := os.ReadDir(projPath); serr == nil {
				for _, se := range subEntries {
					if !se.IsDir() || se.Name() == "memory" {
						continue
					}
					cand := filepath.Join(projPath, se.Name(), "subagents", sid+".jsonl")
					if st, cerr := os.Stat(cand); cerr == nil && !st.IsDir() && st.Size() > 0 {
						hitFile = cand
						break
					}
				}
			}
			if hitFile != "" {
				var cwd, model string
				if d.hostID == "workbuddy" && hasDBMeta {
					cwd, model = dbCwd, dbModel
				}
				if cwd == "" || model == "" {
					jCwd, jModel := parseWorkBuddyJSONLMeta(hitFile)
					if cwd == "" {
						cwd = jCwd
					}
					if model == "" {
						model = jModel
					}
				}
				return &WorkBuddySessionContext{
					Cwd:       cwd,
					ConfigDir: d.configDir,
					HostID:    d.hostID,
					FilePath:  hitFile,
					Model:     model,
					Env:       map[string]string{"CODEBUDDY_CONFIG_DIR": d.configDir},
				}
			}
		}
	}

	if hasDBMeta && wbDir != "" {
		return &WorkBuddySessionContext{
			Cwd:       dbCwd,
			ConfigDir: wbDir,
			HostID:    "workbuddy",
			Model:     dbModel,
			Env:       map[string]string{"CODEBUDDY_CONFIG_DIR": wbDir},
		}
	}
	return nil
}

// CodeBuddyStreamState tracks stream-json events from `codebuddy -p --output-format stream-json`.
type CodeBuddyStreamState struct {
	SessionID         string
	FinalMessage      string
	LastAssistantText string
	AbortError        string
}

func extractCodeBuddyContentText(raw any) string {
	switch v := raw.(type) {
	case string:
		return v
	case []any:
		var parts []string
		for _, item := range v {
			switch blk := item.(type) {
			case string:
				if strings.TrimSpace(blk) != "" {
					parts = append(parts, blk)
				}
			case map[string]any:
				bt, _ := blk["type"].(string)
				if bt == "text" || bt == "output_text" || bt == "" {
					if t, _ := blk["text"].(string); strings.TrimSpace(t) != "" {
						parts = append(parts, t)
					}
				}
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

func extractCodeBuddyErrorText(raw any) string {
	switch v := raw.(type) {
	case string:
		return strings.TrimSpace(v)
	case map[string]any:
		for _, k := range []string{"message", "error", "detail"} {
			if s, ok := v[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

// ParseCodeBuddyLine parses a single NDJSON line from CodeBuddy/WorkBuddy CLI, capturing
// `type="error"` and `is_error`/`error_during_execution` results even when CLI exits 0.
func ParseCodeBuddyLine(line string, state *CodeBuddyStreamState) {
	if state == nil {
		return
	}
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return
	}
	if !strings.HasPrefix(trimmed, "{") {
		if state.FinalMessage == "" {
			state.FinalMessage = trimmed
		} else {
			state.FinalMessage += "\n" + trimmed
		}
		return
	}
	var obj map[string]any
	if json.Unmarshal([]byte(trimmed), &obj) != nil || obj == nil {
		return
	}
	for _, sk := range []string{"session_id", "sessionId"} {
		if sid, ok := obj[sk].(string); ok && strings.TrimSpace(sid) != "" {
			state.SessionID = strings.TrimSpace(sid)
			break
		}
	}
	typ, _ := obj["type"].(string)
	if typ == "error" {
		errTxt := extractCodeBuddyErrorText(obj["error"])
		if errTxt == "" {
			errTxt = extractCodeBuddyErrorText(obj["message"])
		}
		if errTxt != "" {
			state.AbortError = errTxt
		}
		return
	}
	if typ == "result" {
		isErr, _ := obj["is_error"].(bool)
		isErr2, _ := obj["isError"].(bool)
		subtype, _ := obj["subtype"].(string)
		if isErr || isErr2 || strings.Contains(strings.ToLower(subtype), "error") {
			errTxt := extractCodeBuddyErrorText(obj["error"])
			if errTxt == "" {
				if r, ok := obj["result"].(string); ok && strings.TrimSpace(r) != "" {
					errTxt = strings.TrimSpace(r)
				}
			}
			if errTxt == "" {
				errTxt = strings.TrimSpace(state.LastAssistantText)
			}
			if errTxt == "" {
				errTxt = "CodeBuddy execution failed"
			}
			state.AbortError = errTxt
			return
		}
		if r, ok := obj["result"].(string); ok {
			state.FinalMessage = r
		}
		return
	}
	if r, ok := obj["result"].(string); ok && r != "" {
		state.FinalMessage = r
		return
	}
	if msg, ok := obj["message"].(map[string]any); ok {
		if msgTxt := extractCodeBuddyContentText(msg["content"]); msgTxt != "" {
			state.LastAssistantText = msgTxt
			isErr, _ := obj["is_error"].(bool)
			if typ != "assistant" || !isErr {
				state.FinalMessage = msgTxt
			}
			return
		}
	}
	if t, ok := obj["text"].(string); ok && t != "" {
		state.LastAssistantText = t
		state.FinalMessage = t
	}
}
