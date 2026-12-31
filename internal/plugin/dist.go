package plugin

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const magpieDistScope = "@magpie-community/"

// MagpieDistBases lists the upstream and CDN mirror URLs for the @magpie-community/plugins dist branch.
// Overridable in unit tests via SetMagpieDistBasesForTest.
var MagpieDistBases = []string{
	"https://raw.githubusercontent.com/magpie-community/plugins/dist",
	"https://cdn.jsdelivr.net/gh/magpie-community/plugins@dist",
}

var (
	distFileRe      = regexp.MustCompile(`^tgz/[A-Za-z0-9._-]+\.tgz$`)
	exactSemverRe   = regexp.MustCompile(`^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$`)
	magpieDistMu    sync.Mutex
	magpieDistCache *magpieDistIndex
	magpieDistBase  string
	magpieDistAt    time.Time
)

type magpieDistVersion struct {
	File      string          `json:"file"`
	Integrity string          `json:"integrity"`
	Manifest  json.RawMessage `json:"manifest"`
}

type magpieDistPackage struct {
	Latest   string                       `json:"latest"`
	Readme   string                       `json:"readme"`
	Versions map[string]magpieDistVersion `json:"versions"`
}

type magpieDistIndex struct {
	Packages map[string]magpieDistPackage `json:"packages"`
}

// MarketItem describes a curated @magpie-community/* plugin available for 1-click standalone installation in LocalMCP.
type MarketItem struct {
	Package   string            `json:"package"`
	Name      string            `json:"name"`
	Kind      string            `json:"kind"` // "provider" | "middleware"
	Providers []string          `json:"providers,omitempty"`
	Badge     string            `json:"badge,omitempty"`
	Summary   map[string]string `json:"summary"`
}

// CommunityMarket returns the curated catalog of official Magpie / OpenCode community plugins
// that run 100% standalone inside LocalMCP Go's plugin host without Magpie installed.
func CommunityMarket() []MarketItem {
	return []MarketItem{
		{
			Package:   "@magpie-community/opencode-zen-free-auth",
			Name:      "OpenCode Zen Free",
			Kind:      "provider",
			Providers: []string{"opencode-zen-free"},
			Badge:     "免登录免费模型",
			Summary: map[string]string{
				"en": "OpenCode Zen's free models using the public credential with automatic model discovery.",
				"zh": "使用公开凭证免登录接入 OpenCode Zen 免费多模态与代码模型，无需安装 Magpie 即可直接使用。",
			},
		},
		{
			Package:   "@magpie-community/opencode-workbuddy-auth",
			Name:      "WorkBuddy (CodeBuddy)",
			Kind:      "provider",
			Providers: []string{"workbuddy", "workbuddy-ai"},
			Badge:     "含视觉 + 高精度语音转写",
			Summary: map[string]string{
				"en": "WorkBuddy China (CodeBuddy) and International plans, including vision models and workbuddy-transcribe ASR.",
				"zh": "腾讯 WorkBuddy 国内版（CodeBuddy）与国际版：内置多款视觉工具模型与 workbuddy-transcribe 高精度语音识别，无 Magpie 独立可用。",
			},
		},
		{
			Package:   "@magpie-community/opencode-qoder-auth",
			Name:      "Qoder",
			Kind:      "provider",
			Providers: []string{"qoder"},
			Badge:     "设备登录",
			Summary: map[string]string{
				"en": "Use your Qoder subscription via Qoder's device sign-in.",
				"zh": "通过 Qoder 设备登录直接使用 Qoder 订阅内的视觉与代码模型。",
			},
		},
		{
			Package:   "@magpie-community/opencode-zcode-auth",
			Name:      "ZCode (GLM Coding Plan)",
			Kind:      "provider",
			Providers: []string{"zcode"},
			Badge:     "智谱 GLM",
			Summary: map[string]string{
				"en": "Z.ai and BigModel GLM Coding Plan with team seat support.",
				"zh": "接入 Z.ai 与智谱 BigModel GLM Coding Plan（含 GLM 视觉与推理模型）。",
			},
		},
		{
			Package:   "@magpie-community/opencode-trae-auth",
			Name:      "Trae",
			Kind:      "provider",
			Providers: []string{"trae", "trae-cn"},
			Badge:     "国内版 / 国际版",
			Summary: map[string]string{
				"en": "Trae China and International coding/vision plan sign-in.",
				"zh": "支持 Trae 国内版与国际版账号授权接入。",
			},
		},
		{
			Package:   "@magpie-community/opencode-cursor-auth",
			Name:      "Cursor",
			Kind:      "provider",
			Providers: []string{"cursor"},
			Badge:     "全套工具调用",
			Summary: map[string]string{
				"en": "Cursor Pro, Pro+, Ultra and Teams models with full tool calls.",
				"zh": "接入 Cursor Pro / Pro+ / Ultra / Teams 套餐全部视觉与工具调用模型。",
			},
		},
		{
			Package:   "@magpie-community/opencode-zed-auth",
			Name:      "Zed",
			Kind:      "provider",
			Providers: []string{"zed"},
			Badge:     "Claude / GPT / Gemini",
			Summary: map[string]string{
				"en": "Claude, GPT, Gemini and Grok hosted by Zed on your Zed plan.",
				"zh": "使用 Zed 订阅接入托管的 Claude、GPT、Gemini 与 Grok 多模态模型。",
			},
		},
		{
			Package:   "@magpie-community/opencode-kiro-auth",
			Name:      "Kiro",
			Kind:      "provider",
			Providers: []string{"kiro"},
			Badge:     "浏览器 / CLI / Key",
			Summary: map[string]string{
				"en": "Kiro Free, Pro, Pro+ and Power via browser sign-in, kiro-cli, or API key.",
				"zh": "接入 Kiro Free / Pro / Pro+ / Power（支持浏览器登录、沿用 kiro-cli 或 API Key）。",
			},
		},
		{
			Package:   "@magpie-community/opencode-factory-auth",
			Name:      "Factory Droid",
			Kind:      "provider",
			Providers: []string{"factory"},
			Summary: map[string]string{
				"en": "Factory's Droid subscription covering Anthropic, OpenAI, xAI and open models.",
				"zh": "接入 Factory Droid 订阅（涵盖 Anthropic、OpenAI、xAI 等 30+ 模型）。",
			},
		},
		{
			Package:   "@magpie-community/opencode-codearts-auth",
			Name:      "Huawei CodeArts",
			Kind:      "provider",
			Providers: []string{"codearts"},
			Summary: map[string]string{
				"en": "Huawei Cloud CodeArts Doer models.",
				"zh": "接入华为云 CodeArts Doer 代码与对话模型。",
			},
		},
		{
			Package:   "@magpie-community/opencode-mimo-auth",
			Name:      "Xiaomi MiMo",
			Kind:      "provider",
			Providers: []string{"mimo-app"},
			Summary: map[string]string{
				"en": "Xiaomi MiMo models with your Xiaomi account.",
				"zh": "使用小米账号登录并使用小米 MiMo 模型。",
			},
		},
		{
			Package: "@magpie-community/middleware-think-tags",
			Name:    "Think Tags 思考标签清理",
			Kind:    "middleware",
			Badge:   "网关响应中间件",
			Summary: map[string]string{
				"en": "Strip leading <think>...</think> tags from model replies or merge reasoning_content.",
				"zh": "自动剥离模型回复开头的 <think>…</think> 思考块，或将 reasoning_content 合并至正文。",
			},
		},
		{
			Package: "@magpie-community/middleware-system-prompt",
			Name:    "System Prompt 系统提示词注入",
			Kind:    "middleware",
			Badge:   "网关请求中间件",
			Summary: map[string]string{
				"en": "Inject custom system instructions into model requests by model or agent.",
				"zh": "为模型请求按条件自动注入自定义系统提示词（兼容 OpenAI / Anthropic / Responses 格式）。",
			},
		},
		{
			Package: "@magpie-community/middleware-param-override",
			Name:    "Param Override 参数覆写",
			Kind:    "middleware",
			Badge:   "网关请求中间件",
			Summary: map[string]string{
				"en": "Set, delete, or rewrite request parameters per model or condition.",
				"zh": "按模型或条件自动设置、删除或改写请求 JSON 参数（如 temperature、service_tier）。",
			},
		},
	}
}

// SetMagpieDistBasesForTest overrides MagpieDistBases and resets the index cache during tests.
func SetMagpieDistBasesForTest(bases []string) func() {
	magpieDistMu.Lock()
	prevBases := MagpieDistBases
	prevCache := magpieDistCache
	prevBase := magpieDistBase
	prevAt := magpieDistAt
	MagpieDistBases = bases
	magpieDistCache = nil
	magpieDistBase = ""
	magpieDistAt = time.Time{}
	magpieDistMu.Unlock()
	return func() {
		magpieDistMu.Lock()
		MagpieDistBases = prevBases
		magpieDistCache = prevCache
		magpieDistBase = prevBase
		magpieDistAt = prevAt
		magpieDistMu.Unlock()
	}
}

func parseMagpieDistSpec(spec string) (pkgName, version string, ok bool) {
	if isLikelyLocalPath(spec) || strings.HasPrefix(spec, "github:") || strings.HasPrefix(spec, "https://") || strings.HasPrefix(spec, "http://") {
		return "", "", false
	}
	pkgName = PackageName(spec)
	if !strings.HasPrefix(pkgName, magpieDistScope) || !npmPkgRe.MatchString(pkgName) {
		return "", "", false
	}
	version = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(spec), pkgName), "@")
	if version == "" {
		version = "latest"
	}
	if version != "latest" && !exactSemverRe.MatchString(version) {
		return "", "", false
	}
	return pkgName, version, true
}

func fetchBytesWithLimit(ctx context.Context, rawURL string, limitBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "LocalMCP-Go/1.0 (+https://github.com/x500x/local-mcp-go)")
	client := &http.Client{Timeout: 25 * time.Second}
	if host := req.URL.Hostname(); host == "127.0.0.1" || host == "localhost" || host == "::1" {
		client.Transport = &http.Transport{Proxy: nil, DisableKeepAlives: true}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limitBytes))
}

func loadMagpieDistPackage(ctx context.Context, pkgName string) (*magpieDistPackage, string, error) {
	magpieDistMu.Lock()
	defer magpieDistMu.Unlock()

	if magpieDistCache == nil || time.Since(magpieDistAt) > 10*time.Minute {
		var lastErr error
		for _, base := range MagpieDistBases {
			base = strings.TrimRight(strings.TrimSpace(base), "/")
			if base == "" {
				continue
			}
			raw, err := fetchBytesWithLimit(ctx, base+"/index.json", 32<<20)
			if err != nil {
				lastErr = err
				continue
			}
			var idx magpieDistIndex
			if err := json.Unmarshal(raw, &idx); err != nil {
				lastErr = err
				continue
			}
			magpieDistCache = &idx
			magpieDistBase = base
			magpieDistAt = time.Now()
			lastErr = nil
			break
		}
		if magpieDistCache == nil {
			if lastErr != nil {
				return nil, "", lastErr
			}
			return nil, "", errors.New("magpie-community dist index unavailable")
		}
	}

	pkg, ok := magpieDistCache.Packages[pkgName]
	if !ok {
		return nil, "", fmt.Errorf("package %s not found in magpie-community dist index", pkgName)
	}
	return &pkg, magpieDistBase, nil
}

// installFromMagpieDist downloads a @magpie-community/* tarball from the official dist branch,
// verifies its SHA-512 integrity against index.json, unpacks `package/*` directly in pure Go
// (so even machines without npm/bun or Magpie installed work out of the box), and runs optional
// dependency installation only if the unpacked package.json declares runtime dependencies.
func installFromMagpieDist(ctx context.Context, slotDir, spec string, hideWindows bool) (pkgDir, entryFile string, err error) {
	pkgName, wantVer, ok := parseMagpieDistSpec(spec)
	if !ok {
		return "", "", fmt.Errorf("%q is not an exact @magpie-community/* package spec", spec)
	}
	distPkg, activeBase, err := loadMagpieDistPackage(ctx, pkgName)
	if err != nil {
		return "", "", err
	}
	if wantVer == "latest" {
		wantVer = distPkg.Latest
	}
	verMeta, ok := distPkg.Versions[wantVer]
	if !ok {
		return "", "", fmt.Errorf("%s@%s not found in magpie-community dist branch", pkgName, wantVer)
	}
	if !distFileRe.MatchString(verMeta.File) {
		return "", "", fmt.Errorf("invalid dist tarball path %q for %s@%s", verMeta.File, pkgName, wantVer)
	}

	var tgzBytes []byte
	basesToTry := append([]string{activeBase}, MagpieDistBases...)
	seenBase := map[string]bool{}
	var dlErr error
	for _, b := range basesToTry {
		b = strings.TrimRight(strings.TrimSpace(b), "/")
		if b == "" || seenBase[b] {
			continue
		}
		seenBase[b] = true
		tgzBytes, dlErr = fetchBytesWithLimit(ctx, b+"/"+verMeta.File, 64<<20)
		if dlErr == nil {
			break
		}
	}
	if dlErr != nil {
		return "", "", fmt.Errorf("failed to download %s: %w", verMeta.File, dlErr)
	}

	sum := sha512.Sum512(tgzBytes)
	gotIntegrity := "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
	if gotIntegrity != verMeta.Integrity {
		return "", "", fmt.Errorf("SHA-512 mismatch for %s (got %s, expected %s)", path.Base(verMeta.File), gotIntegrity, verMeta.Integrity)
	}

	pkgDir = filepath.Join(slotDir, "node_modules", filepath.FromSlash(pkgName))
	_ = os.RemoveAll(pkgDir)
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		return "", "", err
	}
	if err := extractNPMTarball(tgzBytes, pkgDir); err != nil {
		return "", "", fmt.Errorf("extracting %s failed: %w", path.Base(verMeta.File), err)
	}
	installNodeDepsIfNeeded(ctx, pkgDir, hideWindows)
	entryFile, _ = detectPluginEntryFile(pkgDir)
	return pkgDir, entryFile, nil
}

func extractNPMTarball(tgzBytes []byte, destDir string) error {
	gzr, err := gzip.NewReader(bytes.NewReader(tgzBytes))
	if err != nil {
		return err
	}
	defer gzr.Close()

	tr := tar.NewReader(gzr)
	fileCount := 0
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		fileCount++
		if fileCount > 4096 {
			return errors.New("plugin tarball contains too many entries")
		}
		cleanRel := strings.TrimPrefix(filepath.ToSlash(hdr.Name), "/")
		// npm pack tarballs root all files under a top-level folder (conventionally "package/")
		if idx := strings.IndexByte(cleanRel, '/'); idx >= 0 {
			cleanRel = cleanRel[idx+1:]
		} else {
			continue
		}
		if cleanRel == "" {
			continue
		}
		targetPath, ok := safePathInside(destDir, cleanRel)
		if !ok {
			return fmt.Errorf("unsafe tar entry path %q", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(targetPath, 0o755); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if hdr.Size > 32<<20 {
				return fmt.Errorf("tar entry %q exceeds 32 MiB size limit", cleanRel)
			}
			if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
				return err
			}
			data, err := io.ReadAll(io.LimitReader(tr, (32<<20)+1))
			if err != nil {
				return err
			}
			if int64(len(data)) > 32<<20 {
				return fmt.Errorf("tar entry %q exceeds 32 MiB size limit", cleanRel)
			}
			mode := os.FileMode(0o644)
			if hdr.Mode&0o111 != 0 {
				mode = 0o755
			}
			if err := os.WriteFile(targetPath, data, mode); err != nil {
				return err
			}
		}
	}
	return nil
}
