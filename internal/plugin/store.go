// Package plugin implements LocalMCP Go's external & community plugin store, JS/ESM plugin host,
// tool hooks, middleware hooks, sandboxed UI pages/panels, and starter template generator,
// modeled after yetone/magpie's internal/plugin subsystem (MIT License).
package plugin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/x500x/local-mcp-go/internal/core"
)

const (
	// MaxOptions is the maximum compact JSON byte size of a plugin's options (1 MiB, matching Magpie).
	MaxOptions = 1 << 20
	// leftKeep is how many removed plugins' options and list positions are remembered for seamless re-add.
	leftKeep = 20
)

var (
	shortCleanRe = regexp.MustCompile(`[^A-Za-z0-9_-]+`)
	npmPkgRe     = regexp.MustCompile(`^(?:@[a-z0-9-~][a-z0-9-._~]*/)?[a-z0-9-~][a-z0-9-._~]*(?:@[^\s/\\]+)?$`)
	ghShorthand  = regexp.MustCompile(`^github:([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)(?:#([^\s]+))?$`)
)

// Entry represents one installed plugin in plugins.json.
type Entry struct {
	Spec        string         `json:"spec"`
	ResolvedDir string         `json:"resolvedDir,omitempty"`
	EntryFile   string         `json:"entryFile,omitempty"`
	SourceKind  string         `json:"sourceKind,omitempty"` // "local", "github", "npm", "template"
	Off         bool           `json:"off,omitempty"`
	ToolsHidden bool           `json:"toolsHidden,omitempty"` // hides MCP tools from agents while keeping hooks/pages active
	Options     map[string]any `json:"options,omitempty"`
	AddedAt     time.Time      `json:"addedAt,omitzero"`
}

// Left preserves a removed plugin's user options, switches, and ordering slot if reinstalled later.
type Left struct {
	Package     string         `json:"package"`
	Options     map[string]any `json:"options,omitempty"`
	Off         bool           `json:"off,omitempty"`
	ToolsHidden bool           `json:"toolsHidden,omitempty"`
	At          int            `json:"at"`
}

// List is the persisted plugins.json structure.
type List struct {
	Plugins         []Entry                    `json:"plugins"`
	Config          map[string]any             `json:"config,omitempty"`
	Prefer          map[string]string          `json:"prefer,omitempty"`          // providerId -> preferred plugin spec
	ProviderOptions map[string]map[string]bool `json:"providerOptions,omitempty"` // providerId -> optionKey -> bool (input.magpie.option)
	Left            []Left                     `json:"left,omitempty"`
}

// PackageName canonicalizes a plugin spec to its logical package key (stripping version tags or trailing slashes).
func PackageName(spec string) string {
	s := strings.TrimSpace(spec)
	if s == "" {
		return ""
	}
	if m := ghShorthand.FindStringSubmatch(s); m != nil {
		return "github:" + strings.ToLower(m[1])
	}
	if strings.HasPrefix(s, "https://github.com/") || strings.HasPrefix(s, "http://github.com/") {
		trimmed := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(s, "https://github.com/"), "http://github.com/"), ".git")
		parts := strings.Split(strings.Trim(trimmed, "/"), "/")
		if len(parts) >= 2 {
			return "github:" + strings.ToLower(parts[0]+"/"+parts[1])
		}
	}
	if isLikelyLocalPath(s) {
		exp := core.ExpandHome(s)
		abs, err := filepath.Abs(exp)
		if err == nil {
			return filepath.Clean(abs)
		}
		return filepath.Clean(exp)
	}
	// npm spec: strip trailing @version (preserving leading @scope/)
	if strings.HasPrefix(s, "@") {
		if slash := strings.IndexByte(s, '/'); slash > 0 {
			if at := strings.IndexByte(s[slash+1:], '@'); at > 0 {
				return s[:slash+1+at]
			}
		}
		return s
	}
	if at := strings.IndexByte(s, '@'); at > 0 {
		return s[:at]
	}
	return s
}

// ShortName derives a compact <=24-char `[A-Za-z0-9_-]` prefix for MCP tool naming (`<short>_<tool>`),
// stripping @scope/ and one leading ecosystem prefix (matching Magpie's ShortName convention).
func ShortName(spec string) string {
	s := strings.TrimSpace(spec)
	base := s
	if m := ghShorthand.FindStringSubmatch(s); m != nil {
		parts := strings.Split(m[1], "/")
		base = parts[len(parts)-1]
	} else if isLikelyLocalPath(s) || strings.ContainsAny(s, `/\`) {
		clean := strings.TrimRight(s, `/\`)
		base = filepath.Base(clean)
		ext := filepath.Ext(base)
		if ext == ".js" || ext == ".mjs" || ext == ".cjs" || ext == ".ts" {
			base = strings.TrimSuffix(base, ext)
		}
	}
	if strings.HasPrefix(base, "@") {
		if idx := strings.IndexByte(base, '/'); idx >= 0 && idx+1 < len(base) {
			base = base[idx+1:]
		}
	}
	if at := strings.IndexByte(base, '@'); at > 0 {
		base = base[:at]
	}
	for _, pref := range []string{
		"localmcp-plugin-", "localmcp-", "magpie-plugin-", "magpie-",
		"opencode-", "middleware-", "tools-", "page-", "plugin-", "agent-", "starter-",
	} {
		if after, ok := strings.CutPrefix(strings.ToLower(base), pref); ok && after != "" {
			base = base[len(pref):]
			break
		}
	}
	base = strings.Trim(shortCleanRe.ReplaceAllString(base, "-"), "-_")
	if base == "" {
		base = "plugin"
	}
	if len(base) > 24 {
		base = strings.TrimRight(base[:24], "-_")
		if base == "" {
			base = "plugin"
		}
	}
	return base
}

func isLikelyLocalPath(spec string) bool {
	if strings.HasPrefix(spec, ".") || strings.HasPrefix(spec, "/") || strings.HasPrefix(spec, `\`) || strings.HasPrefix(spec, "~/") || strings.HasPrefix(spec, `~\`) {
		return true
	}
	if len(spec) >= 3 && ((spec[0] >= 'A' && spec[0] <= 'Z') || (spec[0] >= 'a' && spec[0] <= 'z')) && spec[1] == ':' && (spec[2] == '\\' || spec[2] == '/') {
		return true
	}
	if _, err := os.Stat(core.ExpandHome(spec)); err == nil {
		return true
	}
	return false
}

// ValidateOptions ensures plugin options serialize to compact JSON within MaxOptions (1 MiB).
func ValidateOptions(opts map[string]any) (map[string]any, error) {
	if len(opts) == 0 {
		return nil, nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(opts); err != nil {
		return nil, fmt.Errorf("invalid options JSON: %w", err)
	}
	if buf.Len() > MaxOptions {
		return nil, fmt.Errorf("options_too_large: plugin options exceed %d bytes", MaxOptions)
	}
	var roundtrip map[string]any
	if err := json.Unmarshal(buf.Bytes(), &roundtrip); err != nil {
		return nil, err
	}
	return roundtrip, nil
}

func setLeft(l *List, e Entry, idx int) {
	key := PackageName(e.Spec)
	if key == "" {
		return
	}
	l.Left = slices.DeleteFunc(l.Left, func(x Left) bool { return x.Package == key })
	l.Left = append(l.Left, Left{
		Package:     key,
		Options:     maps.Clone(e.Options),
		Off:         e.Off,
		ToolsHidden: e.ToolsHidden,
		At:          idx,
	})
	if extra := len(l.Left) - leftKeep; extra > 0 {
		l.Left = slices.Delete(l.Left, 0, extra)
	}
}

func takeLeft(l *List, e *Entry) int {
	key := PackageName(e.Spec)
	idx := slices.IndexFunc(l.Left, func(x Left) bool { return x.Package == key })
	if idx < 0 {
		return len(l.Plugins)
	}
	saved := l.Left[idx]
	l.Left = slices.Delete(l.Left, idx, idx+1)
	if len(l.Left) == 0 {
		l.Left = nil
	}
	if len(e.Options) == 0 && len(saved.Options) > 0 {
		e.Options = maps.Clone(saved.Options)
	}
	e.Off = saved.Off
	e.ToolsHidden = saved.ToolsHidden
	return min(max(saved.At, 0), len(l.Plugins))
}

func slugHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:10]
}

// ResolveOrInstall materializes a plugin from a local directory/file, GitHub repo (`github:owner/repo`), or npm package.
func ResolveOrInstall(ctx context.Context, pluginsRoot, rawSpec string, hideWindows bool) (resolvedDir, entryFile, sourceKind string, err error) {
	spec := strings.TrimSpace(rawSpec)
	if spec == "" {
		return "", "", "", errors.New("plugin spec cannot be empty")
	}

	// 1. Local directory or JS/MJS file
	if isLikelyLocalPath(spec) {
		abs, aerr := filepath.Abs(core.ExpandHome(spec))
		if aerr != nil {
			return "", "", "", aerr
		}
		st, serr := os.Stat(abs)
		if serr != nil {
			return "", "", "", fmt.Errorf("local plugin path not found: %w", serr)
		}
		if !st.IsDir() {
			ext := strings.ToLower(filepath.Ext(abs))
			if ext != ".js" && ext != ".mjs" && ext != ".cjs" {
				return "", "", "", fmt.Errorf("local plugin file must be .js, .mjs, or .cjs (got %q)", ext)
			}
			return filepath.Dir(abs), abs, "local", nil
		}
		entry, _ := detectPluginEntryFile(abs)
		if entry == "" && !hasManifestWindowOrMeta(abs) {
			return "", "", "", fmt.Errorf("folder %q contains neither a package.json plugin manifest nor an index.mjs/index.js entry", abs)
		}
		return abs, entry, "local", nil
	}

	// 2. GitHub repository (`github:owner/repo[#ref]` or `https://github.com/owner/repo`)
	var ghRepo, ghRef string
	if m := ghShorthand.FindStringSubmatch(spec); m != nil {
		ghRepo, ghRef = m[1], m[2]
	} else if strings.HasPrefix(spec, "https://github.com/") || strings.HasPrefix(spec, "http://github.com/") {
		trimmed := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(spec, "https://github.com/"), "http://github.com/"), ".git")
		parts := strings.Split(strings.Trim(trimmed, "/"), "/")
		if len(parts) >= 2 {
			ghRepo = parts[0] + "/" + parts[1]
		}
	}
	if ghRepo != "" {
		gitBin, gerr := exec.LookPath("git")
		if gerr != nil {
			return "", "", "", errors.New("git is required to install github: plugins")
		}
		dest := filepath.Join(pluginsRoot, "github", strings.ReplaceAll(ghRepo, "/", "__")+"-"+slugHash(spec))
		_ = os.RemoveAll(dest)
		if merr := os.MkdirAll(filepath.Dir(dest), 0o755); merr != nil {
			return "", "", "", merr
		}
		args := []string{"clone", "--depth", "1"}
		if ghRef != "" {
			args = append(args, "--branch", ghRef)
		}
		args = append(args, "https://github.com/"+ghRepo+".git", dest)
		cmd := exec.CommandContext(ctx, gitBin, args...)
		if hideWindows {
			core.HideWindow(cmd)
		}
		if out, cerr := cmd.CombinedOutput(); cerr != nil {
			return "", "", "", fmt.Errorf("git clone %s failed: %v (%s)", ghRepo, cerr, strings.TrimSpace(string(out)))
		}
		// Install npm dependencies if package.json lists dependencies (always with --ignore-scripts for safety)
		installNodeDepsIfNeeded(ctx, dest, hideWindows)
		entry, _ := detectPluginEntryFile(dest)
		return dest, entry, "github", nil
	}

	// 3. npm or @magpie-community/* dist package (`@scope/pkg` or `pkg[@version]`)
	if !npmPkgRe.MatchString(spec) {
		return "", "", "", fmt.Errorf("unsupported plugin spec %q (use a local path, github:owner/repo, or npm/@magpie-community package name)", spec)
	}
	dest := filepath.Join(pluginsRoot, "npm", ShortName(spec)+"-"+slugHash(PackageName(spec)))
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return "", "", "", err
	}
	// 3a. For @magpie-community/* packages, prefer the official `magpie-community/plugins@dist` branch first:
	// pure-Go SHA-512 verified tarball unpacker, fast (<200ms), works without npm/bun/Magpie installed,
	// and avoids redundant 404 roundtrips to registry.npmjs.org for dist-published packages.
	var distInstallErr error
	if _, _, isMagpieDist := parseMagpieDistSpec(spec); isMagpieDist {
		if pkgDir, entry, derr := installFromMagpieDist(ctx, dest, spec, hideWindows); derr == nil {
			return pkgDir, entry, "magpie-dist", nil
		} else {
			distInstallErr = derr
		}
	}

	initPkg := `{"name":"localmcp-plugin-slot","private":true,"type":"module"}` + "\n"
	_ = os.WriteFile(filepath.Join(dest, "package.json"), []byte(initPkg), 0o644)

	var npmInstallErr error
	var cmd *exec.Cmd
	if bunBin := lookupToolBinary("bun"); bunBin != "" {
		cmd = exec.CommandContext(ctx, bunBin, "add", "--ignore-scripts", spec)
	} else if npmBin := lookupToolBinary("npm"); npmBin != "" {
		cmd = exec.CommandContext(ctx, npmBin, "install", "--no-audit", "--no-fund", "--ignore-scripts", spec)
	}
	if cmd != nil {
		cmd.Dir = dest
		if hideWindows {
			core.HideWindow(cmd)
		}
		if out, ierr := cmd.CombinedOutput(); ierr != nil {
			npmInstallErr = fmt.Errorf("installing npm plugin %s failed: %v (%s)", spec, ierr, strings.TrimSpace(string(out)))
		} else {
			pkgDir := filepath.Join(dest, "node_modules", filepath.FromSlash(PackageName(spec)))
			if st, serr := os.Stat(pkgDir); serr == nil && st.IsDir() {
				entry, _ := detectPluginEntryFile(pkgDir)
				return pkgDir, entry, "npm", nil
			}
			npmInstallErr = fmt.Errorf("installed package folder not found under %s", pkgDir)
		}
	} else {
		npmInstallErr = errors.New("npm or bun is required to install npm package plugins")
	}

	if distInstallErr != nil {
		return "", "", "", fmt.Errorf("magpie-community dist install failed (%v); npm fallback also failed: %w", distInstallErr, npmInstallErr)
	}
	return "", "", "", npmInstallErr
}

func installNodeDepsIfNeeded(ctx context.Context, dir string, hideWindows bool) {
	raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return
	}
	var pkg struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	if json.Unmarshal(raw, &pkg) != nil || len(pkg.Dependencies) == 0 {
		return
	}
	var cmd *exec.Cmd
	if bunBin := lookupToolBinary("bun"); bunBin != "" {
		cmd = exec.CommandContext(ctx, bunBin, "install", "--production", "--ignore-scripts")
	} else if npmBin := lookupToolBinary("npm"); npmBin != "" {
		cmd = exec.CommandContext(ctx, npmBin, "install", "--omit=dev", "--no-audit", "--no-fund", "--ignore-scripts")
	} else {
		return
	}
	cmd.Dir = dir
	if hideWindows {
		core.HideWindow(cmd)
	}
	_, _ = cmd.CombinedOutput()
}

func detectPluginEntryFile(dir string) (string, error) {
	if raw, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
		var pkg struct {
			Main     string          `json:"main"`
			Module   string          `json:"module"`
			Exports  json.RawMessage `json:"exports"`
			LocalMCP struct {
				Entry      string `json:"entry"`
				Hooks      string `json:"hooks"`
				Middleware string `json:"middleware"`
			} `json:"localmcp"`
			Magpie struct {
				Hooks      string `json:"hooks"`
				Middleware string `json:"middleware"`
			} `json:"magpie"`
		}
		if json.Unmarshal(raw, &pkg) == nil {
			var expServer, expDot string
			pickExport := func(v any) string {
				if s, ok := v.(string); ok {
					return s
				}
				if m, ok := v.(map[string]any); ok {
					if imp, ok := m["import"].(string); ok {
						return imp
					}
					if def, ok := m["default"].(string); ok {
						return def
					}
				}
				return ""
			}
			if len(pkg.Exports) > 0 {
				if json.Unmarshal(pkg.Exports, &expDot) != nil {
					var expMap map[string]any
					if json.Unmarshal(pkg.Exports, &expMap) == nil {
						expServer = pickExport(expMap["./server"])
						expDot = pickExport(expMap["."])
					}
				}
			}
			// Match OpenCode v1 & Magpie host.js priority: `./server` and `main` (e.g. `./opencode.mjs`)
			// MUST be checked BEFORE `exports["."]` (which in dual-mode packages points to OpenCode 2.x `./opencode2.mjs`).
			for _, cand := range []string{
				pkg.LocalMCP.Entry,
				expServer,
				pkg.Main,
				pkg.Module,
				expDot,
				pkg.LocalMCP.Hooks,
				pkg.Magpie.Hooks,
				pkg.LocalMCP.Middleware,
				pkg.Magpie.Middleware,
			} {
				cand = strings.TrimSpace(cand)
				if cand == "" {
					continue
				}
				if p, ok := safePathInside(dir, cand); ok {
					if st, serr := os.Stat(p); serr == nil && !st.IsDir() {
						return p, nil
					}
				}
			}
		}
	}
	for _, fallback := range []string{"opencode.mjs", "index.mjs", "index.js", "index.cjs", "plugin.mjs", "plugin.js"} {
		p := filepath.Join(dir, fallback)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", errors.New("no entry script found")
}

// readManifestDefaultOptions reads default options declared in `package.json` under `localmcp.options` or `magpie.options`.
func readManifestDefaultOptions(dir string) map[string]any {
	raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return nil
	}
	var pkg struct {
		LocalMCP struct {
			Options map[string]any `json:"options"`
		} `json:"localmcp"`
		Magpie struct {
			Options map[string]any `json:"options"`
		} `json:"magpie"`
	}
	if json.Unmarshal(raw, &pkg) != nil {
		return nil
	}
	if len(pkg.LocalMCP.Options) > 0 {
		return maps.Clone(pkg.LocalMCP.Options)
	}
	if len(pkg.Magpie.Options) > 0 {
		return maps.Clone(pkg.Magpie.Options)
	}
	return nil
}

func hasManifestWindowOrMeta(dir string) bool {
	w, _ := ReadWindowSpec(dir)
	return w != nil
}

func safePathInside(root, rel string) (string, bool) {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return "", false
	}
	rootClean := filepath.Clean(root)
	joined := filepath.Clean(filepath.Join(rootClean, filepath.FromSlash(rel)))
	relBack, err := filepath.Rel(rootClean, joined)
	if err != nil || relBack == ".." || strings.HasPrefix(relBack, ".."+string(filepath.Separator)) {
		return "", false
	}
	return joined, true
}
