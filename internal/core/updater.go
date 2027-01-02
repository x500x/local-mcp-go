package core

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/x500x/local-mcp-go/internal/i18n"
)

const (
	DefaultUpdateRepo    = "x500x/local-mcp-go"
	UpstreamFallbackRepo = "ssesweb/local-mcp"
)

// SelfUpdateStatus describes both release check info and live self-update download/apply progress.
type SelfUpdateStatus struct {
	OK              bool   `json:"ok"`
	CurrentVersion  string `json:"currentVersion"`
	LatestVersion   string `json:"latestVersion"`
	LatestUpstream  string `json:"latestUpstream,omitempty"`
	HasUpdate       bool   `json:"hasUpdate"`
	UpdateAvailable bool   `json:"updateAvailable"`
	CanSelfUpdate   bool   `json:"canSelfUpdate"`
	Repo            string `json:"repo"`
	AssetName       string `json:"assetName,omitempty"`
	AssetSize       int64  `json:"assetSize,omitempty"`
	DownloadURL     string `json:"downloadUrl,omitempty"`
	ChecksumURL     string `json:"checksumUrl,omitempty"`
	ReleaseURL      string `json:"releaseUrl,omitempty"`
	ReleaseNotes    string `json:"releaseNotes,omitempty"`
	PublishedAt     string `json:"publishedAt,omitempty"`
	CheckedAt       string `json:"checkedAt"`
	State            string `json:"state"` // idle, checking, downloading, verifying, applying, restarting, updated, error
	DownloadSource   string `json:"downloadSource,omitempty"`
	Attempt          int    `json:"attempt,omitempty"`
	TotalAttempts    int    `json:"totalAttempts,omitempty"`
	DownloadedBytes  int64  `json:"downloadedBytes,omitempty"`
	TotalBytes       int64  `json:"totalBytes,omitempty"`
	SpeedBytesPerSec int64  `json:"speedBytesPerSec,omitempty"`
	ETASeconds       int    `json:"etaSeconds,omitempty"`
	Stage            string `json:"stage,omitempty"`
	Percent          int    `json:"percent,omitempty"`
	Error            string `json:"error,omitempty"`
}

type githubReleasePayload struct {
	TagName     string `json:"tag_name"`
	HTMLURL     string `json:"html_url"`
	Body        string `json:"body"`
	PublishedAt string `json:"published_at"`
	Assets      []struct {
		Name               string `json:"name"`
		Size               int64  `json:"size"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

var (
	updaterMu      sync.RWMutex
	updaterState   = SelfUpdateStatus{OK: true, CurrentVersion: Version, LatestVersion: Version, State: "idle", Repo: DefaultUpdateRepo}
	updaterBusy    bool
	restartHookMu  sync.RWMutex
	restartHookFn  func()
	shutdownHookMu sync.RWMutex
	shutdownHookFn func()
)

// SetRestartHook registers the process-level graceful restart callback (wired by cmd/localmcp/main.go).
func SetRestartHook(fn func()) {
	restartHookMu.Lock()
	restartHookFn = fn
	restartHookMu.Unlock()
}

// TriggerRestart invokes the registered restart hook asynchronously if configured.
func TriggerRestart() bool {
	restartHookMu.RLock()
	fn := restartHookFn
	restartHookMu.RUnlock()
	if fn == nil {
		return false
	}
	go fn()
	return true
}

// SetShutdownHook registers the process-level graceful shutdown callback (wired by cmd/localmcp/main.go).
func SetShutdownHook(fn func()) {
	shutdownHookMu.Lock()
	shutdownHookFn = fn
	shutdownHookMu.Unlock()
}

// TriggerShutdown invokes the registered shutdown hook asynchronously if configured.
func TriggerShutdown() bool {
	shutdownHookMu.RLock()
	fn := shutdownHookFn
	shutdownHookMu.RUnlock()
	if fn == nil {
		return false
	}
	go fn()
	return true
}

// GetSelfUpdateStatus returns a snapshot of the current update/download status.
func GetSelfUpdateStatus() SelfUpdateStatus {
	updaterMu.RLock()
	defer updaterMu.RUnlock()
	st := updaterState
	if st.CurrentVersion == "" {
		st.CurrentVersion = Version
	}
	if st.State == "" {
		st.State = "idle"
	}
	return st
}

func setUpdaterState(fn func(*SelfUpdateStatus)) SelfUpdateStatus {
	updaterMu.Lock()
	fn(&updaterState)
	snap := updaterState
	updaterMu.Unlock()
	return snap
}

func updateRepo() string {
	if v := strings.TrimSpace(os.Getenv("LOCALMCP_UPDATE_REPO")); v != "" {
		return v
	}
	return DefaultUpdateRepo
}

func updateAPIBase() string {
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("LOCALMCP_UPDATE_API_BASE")), "/"); v != "" {
		return v
	}
	return "https://api.github.com"
}

// CompareVersions compares two semver strings (stripping leading "v" and prerelease/build suffix like "-go").
// Returns 1 if a > b, -1 if a < b, 0 if equal.
func CompareVersions(a, b string) int {
	parse := func(v string) [3]int {
		v = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V"))
		if idx := strings.IndexAny(v, "-+"); idx >= 0 {
			v = v[:idx]
		}
		parts := strings.Split(v, ".")
		var out [3]int
		for i := 0; i < 3 && i < len(parts); i++ {
			n, _ := strconv.Atoi(strings.TrimSpace(parts[i]))
			out[i] = n
		}
		return out
	}
	pa, pb := parse(a), parse(b)
	for i := 0; i < 3; i++ {
		if pa[i] > pb[i] {
			return 1
		}
		if pa[i] < pb[i] {
			return -1
		}
	}
	return 0
}

func isAndroidAppRuntime() bool {
	if strings.TrimSpace(os.Getenv("LOCALMCP_ANDROID_BRIDGE")) != "" ||
		strings.TrimSpace(os.Getenv("LOCALMCP_NATIVE_LIB_DIR")) != "" {
		return true
	}
	if runtime.GOOS == "android" {
		if exe, err := os.Executable(); err == nil && strings.HasPrefix(exe, "/data/app/") {
			return true
		}
	}
	return false
}

func linuxAppImagePath() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	p := strings.TrimSpace(os.Getenv("APPIMAGE"))
	if p == "" {
		return ""
	}
	if st, err := os.Stat(p); err == nil && !st.IsDir() {
		return p
	}
	return ""
}

// detectMacAppBundlePath returns the enclosing ".../Name.app" bundle root if exePath
// resides inside "<Bundle>.app/Contents/MacOS/<bin>", or "" for standalone CLI binaries.
func detectMacAppBundlePath(exePath string) string {
	clean := filepath.Clean(strings.TrimSpace(exePath))
	if clean == "" || clean == "." {
		return ""
	}
	macOSDir := filepath.Dir(clean)
	if !strings.EqualFold(filepath.Base(macOSDir), "MacOS") {
		return ""
	}
	contentsDir := filepath.Dir(macOSDir)
	if !strings.EqualFold(filepath.Base(contentsDir), "Contents") {
		return ""
	}
	appDir := filepath.Dir(contentsDir)
	if strings.HasSuffix(strings.ToLower(filepath.Base(appDir)), ".app") {
		return appDir
	}
	return ""
}

func resolveSelfUpdateTargetExe(explicitTarget string) (string, error) {
	if strings.TrimSpace(explicitTarget) != "" {
		return explicitTarget, nil
	}
	if appImg := linuxAppImagePath(); appImg != "" {
		return appImg, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
		exe = resolved
	}
	return exe, nil
}

func expectedAssetNames() []string {
	targetExe, _ := resolveSelfUpdateTargetExe("")
	return expectedAssetNamesForTarget(runtime.GOOS, runtime.GOARCH, targetExe, isAndroidAppRuntime(), linuxAppImagePath() != "")
}

func expectedAssetNamesForTarget(goos, goarch, targetExe string, androidApp, linuxAppImage bool) []string {
	if androidApp {
		candidates := []string{
			fmt.Sprintf("localmcp-android-%s.apk", goarch),
		}
		if goarch != "arm64" {
			candidates = append(candidates, "localmcp-android-arm64.apk")
		}
		return candidates
	}
	if goos == "linux" && linuxAppImage {
		return []string{
			fmt.Sprintf("localmcp-linux-%s.AppImage", goarch),
			fmt.Sprintf("LocalMCP-linux-%s.AppImage", goarch),
			fmt.Sprintf("localmcp-linux-%s", goarch),
		}
	}
	if goos == "darwin" && detectMacAppBundlePath(targetExe) != "" {
		return []string{
			fmt.Sprintf("localmcp-darwin-%s.zip", goarch),
			fmt.Sprintf("LocalMCP-darwin-%s.zip", goarch),
			fmt.Sprintf("localmcp-darwin-%s", goarch),
		}
	}
	ext := ""
	if goos == "windows" {
		ext = ".exe"
	}
	candidates := []string{
		fmt.Sprintf("localmcp-%s-%s%s", goos, goarch, ext),
		fmt.Sprintf("localmcp_%s_%s%s", goos, goarch, ext),
		fmt.Sprintf("local-mcp-go-%s-%s%s", goos, goarch, ext),
	}
	if goos == "windows" && goarch == "amd64" {
		candidates = append(candidates, "localmcp.exe")
	}
	return candidates
}

func fetchGithubLatestRelease(ctx context.Context, apiBase, repo string) (*githubReleasePayload, int, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	url := fmt.Sprintf("%s/repos/%s/releases/latest", apiBase, repo)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "local-mcp-go/"+Version)
	resp, err := newDownloadHTTPClient(6*time.Second, 8*time.Second).Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var rel githubReleasePayload
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return nil, resp.StatusCode, err
	}
	return &rel, resp.StatusCode, nil
}

func extractReleaseTagFromLocation(loc string) string {
	const marker = "/releases/tag/"
	idx := strings.Index(loc, marker)
	if idx < 0 {
		return ""
	}
	tag := loc[idx+len(marker):]
	if cut := strings.IndexAny(tag, "?#/"); cut >= 0 {
		tag = tag[:cut]
	}
	return strings.TrimSpace(tag)
}

// fetchGithubLatestReleaseViaRedirect discovers the latest release tag via HTTP 302 redirect
// on github.com/<repo>/releases/latest by racing candidates in parallel (bypassing api.github.com
// blocks, unauthenticated rate limits, and sequential dead-mirror timeouts in Mainland China).
func fetchGithubLatestReleaseViaRedirect(ctx context.Context, repo string) (*githubReleasePayload, error) {
	latestURL := fmt.Sprintf("https://github.com/%s/releases/latest", repo)
	candidates := buildGitHubDownloadCandidates(latestURL)
	if len(candidates) == 0 {
		return nil, fmt.Errorf("redirect lookup failed: no candidates")
	}

	probeOne := func(reqCtx context.Context, cand downloadCandidate, idx, total int) (string, error) {
		dialTimeout, headerTimeout := candidateTimeouts(cand, idx, total)
		client := newDownloadHTTPClientWithOptions(dialTimeout, headerTimeout, cand.BypassProxy, false)
		client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		}
		cCtx, cancel := context.WithTimeout(reqCtx, 8*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(cCtx, http.MethodGet, cand.URL, nil)
		if err != nil {
			return "", err
		}
		req.Header.Set("User-Agent", "local-mcp-go/"+Version)
		resp, err := client.Do(req)
		if err != nil {
			return "", err
		}
		loc := resp.Header.Get("Location")
		_ = resp.Body.Close()

		tag := extractReleaseTagFromLocation(loc)
		if tag == "" {
			return "", fmt.Errorf("%s: HTTP %d (no release tag redirect)", cand.Label, resp.StatusCode)
		}
		return tag, nil
	}

	raceCount := len(candidates)
	if raceCount > 6 {
		raceCount = 6
	}
	type redirRes struct {
		cand downloadCandidate
		tag  string
		err  error
	}
	raceCtx, raceCancel := context.WithCancel(ctx)
	defer raceCancel()
	ch := make(chan redirRes, raceCount)
	for i := 0; i < raceCount; i++ {
		go func(idx int, c downloadCandidate) {
			tag, err := probeOne(raceCtx, c, idx, len(candidates))
			ch <- redirRes{cand: c, tag: tag, err: err}
		}(i, candidates[i])
	}

	var lastErr error
	var winTag string
	var winCand downloadCandidate
	for received := 0; received < raceCount; received++ {
		r := <-ch
		if r.err == nil && r.tag != "" {
			winTag = r.tag
			winCand = r.cand
			raceCancel()
			break
		}
		lastErr = r.err
	}

	// Sequential fallback for any remaining candidates beyond the raced top 6.
	if winTag == "" {
		for idx := raceCount; idx < len(candidates); idx++ {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			tag, err := probeOne(ctx, candidates[idx], idx, len(candidates))
			if err == nil && tag != "" {
				winTag = tag
				winCand = candidates[idx]
				break
			}
			lastErr = err
		}
	}

	if winTag == "" {
		if lastErr == nil {
			lastErr = fmt.Errorf("redirect lookup failed")
		}
		return nil, lastErr
	}

	rememberDownloadSource(winCand)
	assetName := expectedAssetNames()[0]
	dlBase := fmt.Sprintf("https://github.com/%s/releases/download/%s", repo, winTag)
	rel := &githubReleasePayload{
		TagName: winTag,
		HTMLURL: fmt.Sprintf("https://github.com/%s/releases/tag/%s", repo, winTag),
	}
	rel.Assets = append(rel.Assets,
		struct {
			Name               string `json:"name"`
			Size               int64  `json:"size"`
			BrowserDownloadURL string `json:"browser_download_url"`
		}{
			Name:               assetName,
			BrowserDownloadURL: dlBase + "/" + assetName,
		},
		struct {
			Name               string `json:"name"`
			Size               int64  `json:"size"`
			BrowserDownloadURL string `json:"browser_download_url"`
		}{
			Name:               "checksums.txt",
			BrowserDownloadURL: dlBase + "/checksums.txt",
		},
	)
	return rel, nil
}

// CheckSelfUpdate queries GitHub Releases for the configured repo (default x500x/local-mcp-go),
// racing api.github.com with mirror-backed redirect discovery so Mainland China users without a
// proxy get fast version checks instead of waiting for api.github.com timeouts.
func CheckSelfUpdate(ctx context.Context) SelfUpdateStatus {
	repo := updateRepo()
	apiBase := updateAPIBase()
	now := time.Now().UTC().Format(time.RFC3339)

	st := SelfUpdateStatus{
		OK:             true,
		CurrentVersion: Version,
		LatestVersion:  Version,
		Repo:           repo,
		ReleaseURL:     "https://github.com/" + repo + "/releases/latest",
		CheckedAt:      now,
		State:          "idle",
	}

	var (
		rel        *githubReleasePayload
		statusCode int
		err        error
	)
	if apiBase == "https://api.github.com" {
		type apiOut struct {
			rel  *githubReleasePayload
			code int
			err  error
		}
		type redirOut struct {
			rel *githubReleasePayload
			err error
		}
		raceCtx, raceCancel := context.WithCancel(ctx)
		apiCh := make(chan apiOut, 1)
		redirCh := make(chan redirOut, 1)

		go func() {
			r, c, e := fetchGithubLatestRelease(raceCtx, apiBase, repo)
			apiCh <- apiOut{rel: r, code: c, err: e}
		}()
		// Give api.github.com a 1.2s head-start so fast direct/proxy paths still get rich release notes;
		// if blocked or slow in Mainland China, mirror redirect race starts immediately after.
		go func() {
			select {
			case <-time.After(1200 * time.Millisecond):
			case <-raceCtx.Done():
				redirCh <- redirOut{err: raceCtx.Err()}
				return
			}
			r, e := fetchGithubLatestReleaseViaRedirect(raceCtx, repo)
			redirCh <- redirOut{rel: r, err: e}
		}()

		var apiDone, redirDone bool
		var apiRes apiOut
		var redirRes redirOut
		for !apiDone || !redirDone {
			select {
			case apiRes = <-apiCh:
				apiDone = true
				if apiRes.err == nil && apiRes.rel != nil {
					rel, statusCode, err = apiRes.rel, apiRes.code, nil
					raceCancel()
					apiDone, redirDone = true, true
				} else if apiRes.code == http.StatusNotFound {
					// Explicit 404: repo has no releases yet; abort redirect race and allow upstream fallback.
					statusCode, err = apiRes.code, apiRes.err
					raceCancel()
					apiDone, redirDone = true, true
				}
			case redirRes = <-redirCh:
				redirDone = true
				if redirRes.err == nil && redirRes.rel != nil {
					rel, statusCode, err = redirRes.rel, http.StatusOK, nil
					raceCancel()
					apiDone, redirDone = true, true
				}
			}
		}
		raceCancel()
		if rel == nil && err == nil {
			if apiRes.err != nil {
				statusCode, err = apiRes.code, apiRes.err
			} else {
				err = redirRes.err
			}
		}
	} else {
		rel, statusCode, err = fetchGithubLatestRelease(ctx, apiBase, repo)
	}
	if err != nil && statusCode == http.StatusNotFound && repo != UpstreamFallbackRepo && os.Getenv("LOCALMCP_UPDATE_REPO") == "" {
		// No GitHub Release published on x500x/local-mcp-go yet; fall back to upstream for version visibility.
		if upRel, _, upErr := fetchGithubLatestRelease(ctx, apiBase, UpstreamFallbackRepo); upErr == nil {
			rel = upRel
			repo = UpstreamFallbackRepo
			st.Repo = repo
			st.ReleaseURL = upRel.HTMLURL
			err = nil
		}
	}
	if err != nil {
		st.OK = false
		st.State = "error"
		st.Error = i18n.T("updater.err.check_failed", RedactProxyURL(err.Error()))
		setUpdaterState(func(cur *SelfUpdateStatus) {
			if !updaterBusy {
				*cur = st
			}
		})
		return st
	}

	latest := strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
	if latest != "" {
		st.LatestVersion = latest
		st.LatestUpstream = latest
		st.HasUpdate = CompareVersions(latest, Version) > 0
		st.UpdateAvailable = st.HasUpdate
	}
	if rel.HTMLURL != "" {
		st.ReleaseURL = rel.HTMLURL
	}
	st.PublishedAt = rel.PublishedAt
	if cut, truncated := TruncateUTF8Bytes(rel.Body, 1200); truncated {
		st.ReleaseNotes = strings.TrimSpace(cut) + "..."
	} else {
		st.ReleaseNotes = strings.TrimSpace(rel.Body)
	}

	wantAssets := expectedAssetNames()
	for _, a := range rel.Assets {
		lower := strings.ToLower(a.Name)
		if lower == "checksums.txt" || lower == "sha256sums.txt" {
			st.ChecksumURL = a.BrowserDownloadURL
		}
		if st.DownloadURL == "" {
			for _, want := range wantAssets {
				if strings.EqualFold(a.Name, want) {
					st.AssetName = a.Name
					st.AssetSize = a.Size
					st.DownloadURL = a.BrowserDownloadURL
					st.CanSelfUpdate = true
					break
				}
			}
		}
	}

	setUpdaterState(func(cur *SelfUpdateStatus) {
		if !updaterBusy {
			*cur = st
		}
	})
	return st
}

// CleanupOldBinary removes any leftover <exe>.old file from a previous Windows hot-update.
func CleanupOldBinary() {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return
	}
	oldPath := exe + ".old"
	if _, err := os.Stat(oldPath); err == nil {
		_ = os.Remove(oldPath)
	}
}

func validateBinaryMagic(data []byte) error {
	if len(data) < 4 {
		return fmt.Errorf("downloaded binary too small (%d bytes)", len(data))
	}
	switch runtime.GOOS {
	case "windows":
		if data[0] != 'M' || data[1] != 'Z' {
			return fmt.Errorf("invalid Windows PE executable header")
		}
	case "linux", "android":
		if data[0] != 0x7f || data[1] != 'E' || data[2] != 'L' || data[3] != 'F' {
			return fmt.Errorf("invalid Linux/Android ELF executable header")
		}
	case "darwin":
		isMachO := (data[0] == 0xcf && data[1] == 0xfa && data[2] == 0xed && data[3] == 0xfe) ||
			(data[0] == 0xfe && data[1] == 0xed && data[2] == 0xfa && data[3] == 0xcf) ||
			(data[0] == 0xca && data[1] == 0xfe && data[2] == 0xba && data[3] == 0xbe)
		if !isMachO {
			return fmt.Errorf("invalid macOS Mach-O executable header")
		}
	}
	return nil
}

func fetchExpectedSHA256(ctx context.Context, checksumURL, assetName string) (string, error) {
	if checksumURL == "" || assetName == "" {
		return "", nil
	}
	data, _, err := FetchBytesWithFallback(ctx, checksumURL, 512*1024)
	if err != nil {
		return "", err
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 2 {
			hash := strings.ToLower(strings.TrimSpace(fields[0]))
			name := strings.TrimPrefix(strings.TrimSpace(fields[1]), "*")
			if strings.EqualFold(filepath.Base(name), assetName) && len(hash) == 64 {
				return hash, nil
			}
		}
	}
	return "", nil
}

func validateAPKMagic(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var head [4]byte
	if _, err := f.Read(head[:]); err != nil {
		return fmt.Errorf("downloaded APK too small: %w", err)
	}
	if head[0] != 'P' || head[1] != 'K' || head[2] != 0x03 || head[3] != 0x04 {
		return fmt.Errorf("invalid Android APK archive header")
	}
	return nil
}

func requestAndroidBridgeInstallAPK(ctx context.Context, apkPath string) error {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("LOCALMCP_ANDROID_BRIDGE")), "/")
	if base == "" {
		return fmt.Errorf("Android bridge unavailable; APK downloaded to %s", apkPath)
	}
	payload, _ := json.Marshal(map[string]string{"path": apkPath})
	reqCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, base+"/install-apk", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if tok := strings.TrimSpace(os.Getenv("LOCALMCP_ANDROID_BRIDGE_TOKEN")); tok != "" {
		req.Header.Set("X-Bridge-Token", tok)
	}
	resp, err := (&http.Client{Timeout: 120 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("android bridge install request failed: %w", err)
	}
	defer resp.Body.Close()
	var res struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&res)
	if resp.StatusCode != http.StatusOK || !res.OK {
		msg := strings.TrimSpace(res.Error)
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		if resp.StatusCode == http.StatusNotFound {
			return fmt.Errorf("当前 Android App 版本尚不支持应用内 APK 安装（%s），请前往 GitHub Releases 手动下载安装新版 APK", msg)
		}
		return fmt.Errorf("android APK install failed: %s", msg)
	}
	return nil
}

func updatePartPath(dir, downloadURL string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(downloadURL)))
	name := ".localmcp-update-" + hex.EncodeToString(sum[:6]) + ".part"
	partPath := filepath.Join(dir, name)
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			n := e.Name()
			if !e.IsDir() && strings.HasPrefix(n, ".localmcp-update-") && strings.HasSuffix(n, ".part") && n != name {
				_ = os.Remove(filepath.Join(dir, n))
			}
		}
	}
	return partPath
}

func downloadAndInstallAndroidAPK(ctx context.Context, downloadURL, checksumURL, assetName string) error {
	updateDir := filepath.Join(os.TempDir(), "updates")
	if err := os.MkdirAll(updateDir, 0o755); err != nil {
		return fmt.Errorf(i18n.T("updater.err.download_failed"), err)
	}
	apkPath := filepath.Join(updateDir, "localmcp-update.apk")
	tmpPath := randomTempPath(filepath.Join(updateDir, ".localmcp-update"))
	partPath := updatePartPath(updateDir, downloadURL)

	setUpdaterState(func(st *SelfUpdateStatus) {
		st.State = "downloading"
		st.DownloadSource = ""
		st.Attempt = 0
		st.TotalAttempts = 0
		st.DownloadedBytes = 0
		st.TotalBytes = 0
		st.SpeedBytesPerSec = 0
		st.ETASeconds = 0
		st.Stage = "probing"
		st.Percent = 0
		st.Error = ""
	})

	res, err := DownloadFileWithFallback(ctx, DownloadOptions{
		Name:         assetName,
		URL:          downloadURL,
		DestPath:     tmpPath,
		PartPath:     partPath,
		ManualDest:   apkPath,
		MinBytes:     1024,
		ExpectBinary: false,
		OnProgress: func(p DownloadProgress) {
			setUpdaterState(func(st *SelfUpdateStatus) {
				st.DownloadSource = p.Source
				st.Attempt = p.Attempt
				st.TotalAttempts = p.TotalAttempts
				st.DownloadedBytes = p.DownloadedBytes
				if p.TotalBytes > 0 {
					st.TotalBytes = p.TotalBytes
				}
				st.SpeedBytesPerSec = p.SpeedBytesPerSec
				st.ETASeconds = p.ETASeconds
				st.Stage = p.Stage
				if p.Percent > 0 || p.DownloadedBytes == 0 {
					st.Percent = p.Percent
				}
			})
		},
	})
	if err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf(i18n.T("updater.err.download_failed"), err)
	}

	setUpdaterState(func(st *SelfUpdateStatus) {
		st.State = "verifying"
		st.DownloadSource = res.Source
		st.Percent = 100
	})
	if err := validateAPKMagic(tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		_ = os.Remove(partPath)
		return fmt.Errorf(i18n.T("updater.err.download_failed"), err)
	}
	if checksumURL != "" && assetName != "" {
		expectedHash, err := fetchExpectedSHA256(ctx, checksumURL, assetName)
		if err == nil && expectedHash != "" {
			if !strings.EqualFold(res.SHA256, expectedHash) {
				_ = os.Remove(tmpPath)
				_ = os.Remove(partPath)
				return fmt.Errorf(i18n.T("updater.err.sha256_mismatch"), expectedHash[:12], res.SHA256[:12])
			}
		}
	}

	_ = os.Remove(apkPath)
	if err := os.Rename(tmpPath, apkPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf(i18n.T("updater.err.replace_failed"), err)
	}

	setUpdaterState(func(st *SelfUpdateStatus) {
		st.State = "applying"
	})
	return requestAndroidBridgeInstallAPK(ctx, apkPath)
}

func isDirWritable(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	f, err := os.CreateTemp(dir, ".localmcp-writeprobe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func copyFileAtomic(srcPath, destPath string, mode os.FileMode) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()

	tmpDest := randomTempPath(filepath.Join(filepath.Dir(destPath), ".localmcp-swap"))
	out, err := os.OpenFile(tmpDest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, src)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(tmpDest)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpDest)
		return closeErr
	}
	_ = os.Chmod(tmpDest, mode)
	if err := os.Rename(tmpDest, destPath); err != nil {
		_ = os.Remove(tmpDest)
		return err
	}
	return nil
}

func extractZipArchive(ctx context.Context, zipPath, destDir string) error {
	if runtime.GOOS == "darwin" {
		if dittoBin, err := exec.LookPath("ditto"); err == nil {
			// ditto preserves Apple code signatures, resource forks, symlinks, and executable permissions.
			if out, derr := exec.CommandContext(ctx, dittoBin, "-x", "-k", zipPath, destDir).CombinedOutput(); derr == nil {
				return nil
			} else {
				LogWarn("updater", "ditto -x -k failed (%v: %s); falling back to Go zip extractor", derr, strings.TrimSpace(string(out)))
			}
		}
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()

	cleanDest := filepath.Clean(destDir)
	for _, zf := range zr.File {
		rel := filepath.Clean(filepath.FromSlash(zf.Name))
		if rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
			continue
		}
		target := filepath.Join(cleanDest, rel)
		if !IsPathInside(cleanDest, target) {
			continue
		}
		if zf.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := zf.Open()
		if err != nil {
			return err
		}
		if zf.Mode()&os.ModeSymlink != 0 {
			linkBytes, lerr := io.ReadAll(io.LimitReader(rc, 4096))
			_ = rc.Close()
			if lerr != nil {
				return lerr
			}
			_ = os.Remove(target)
			if err := os.Symlink(strings.TrimSpace(string(linkBytes)), target); err != nil {
				return err
			}
			continue
		}
		mode := zf.Mode().Perm()
		if mode == 0 {
			mode = 0o644
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, copyErr := io.Copy(out, rc)
		_ = rc.Close()
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		if runtime.GOOS != "windows" {
			_ = os.Chmod(target, mode)
		}
	}
	return nil
}

func extractTarGzBinary(tarGzPath, destDir string) (string, error) {
	f, err := os.Open(tarGzPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		return "", err
	}
	defer gr.Close()
	tr := tar.NewReader(gr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		base := filepath.Base(hdr.Name)
		if base != "localmcp" && !strings.HasPrefix(base, "localmcp-") {
			continue
		}
		if strings.HasSuffix(base, ".desktop") || strings.HasSuffix(base, ".sh") || strings.HasSuffix(base, ".png") {
			continue
		}
		outBin := filepath.Join(destDir, "localmcp-extracted")
		out, err := os.OpenFile(outBin, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			return "", err
		}
		_, copyErr := io.Copy(out, tr)
		closeErr := out.Close()
		if copyErr != nil {
			return "", copyErr
		}
		if closeErr != nil {
			return "", closeErr
		}
		return outBin, nil
	}
	return "", fmt.Errorf("no localmcp executable found inside tar.gz archive")
}

func locateExtractedMacPayload(extractDir string) (appBundle string, standaloneBin string) {
	_ = filepath.WalkDir(extractDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && strings.HasSuffix(strings.ToLower(d.Name()), ".app") {
			candBin := filepath.Join(p, "Contents", "MacOS", "localmcp")
			if st, serr := os.Stat(candBin); serr == nil && !st.IsDir() {
				appBundle = p
				return filepath.SkipDir
			}
		}
		if !d.IsDir() && d.Name() == "localmcp" && standaloneBin == "" {
			standaloneBin = p
		}
		return nil
	})
	return appBundle, standaloneBin
}

func validateBinaryFileMagicForOS(binPath, goos string) error {
	f, err := os.Open(binPath)
	if err != nil {
		return err
	}
	defer f.Close()
	var head [4]byte
	n, err := f.Read(head[:])
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	data := head[:n]
	if len(data) < 4 {
		return fmt.Errorf("downloaded binary too small (%d bytes)", len(data))
	}
	switch goos {
	case "windows":
		if data[0] != 'M' || data[1] != 'Z' {
			return fmt.Errorf("invalid Windows PE executable header")
		}
	case "linux", "android":
		if data[0] != 0x7f || data[1] != 'E' || data[2] != 'L' || data[3] != 'F' {
			return fmt.Errorf("invalid Linux/Android ELF executable header")
		}
	case "darwin":
		isMachO := (data[0] == 0xcf && data[1] == 0xfa && data[2] == 0xed && data[3] == 0xfe) ||
			(data[0] == 0xfe && data[1] == 0xed && data[2] == 0xfa && data[3] == 0xcf) ||
			(data[0] == 0xca && data[1] == 0xfe && data[2] == 0xba && data[3] == 0xbe)
		if !isMachO {
			return fmt.Errorf("invalid macOS Mach-O executable header")
		}
	}
	return nil
}

func repairMacAppBundleSignatureIfNeeded(ctx context.Context, appBundlePath string) {
	if runtime.GOOS != "darwin" || appBundlePath == "" {
		return
	}
	if xattrBin, err := exec.LookPath("xattr"); err == nil {
		_ = exec.CommandContext(ctx, xattrBin, "-dr", "com.apple.quarantine", appBundlePath).Run()
	}
	if csBin, err := exec.LookPath("codesign"); err == nil {
		// Verify existing signature; only ad-hoc re-sign if a raw binary replacement invalidated it.
		if err := exec.CommandContext(ctx, csBin, "--verify", "--deep", "--strict", appBundlePath).Run(); err != nil {
			_ = exec.CommandContext(ctx, csBin, "--force", "--deep", "--sign", "-", appBundlePath).Run()
		}
	}
}

func swapMacAppBundle(ctx context.Context, newAppPath, targetAppPath string) error {
	if runtime.GOOS == "darwin" {
		if xattrBin, err := exec.LookPath("xattr"); err == nil {
			_ = exec.CommandContext(ctx, xattrBin, "-dr", "com.apple.quarantine", newAppPath).Run()
		}
	}
	parentDir := filepath.Dir(targetAppPath)
	stagedApp := newAppPath
	if filepath.Dir(newAppPath) != parentDir {
		// Stage inside parentDir via ditto/cp so final rename is atomic on the same filesystem.
		stagedApp = randomTempPath(filepath.Join(parentDir, ".LocalMCP-app-stage"))
		_ = os.RemoveAll(stagedApp)
		if dittoBin, err := exec.LookPath("ditto"); err == nil && runtime.GOOS == "darwin" {
			if out, derr := exec.CommandContext(ctx, dittoBin, newAppPath, stagedApp).CombinedOutput(); derr != nil {
				_ = os.RemoveAll(stagedApp)
				return fmt.Errorf("stage .app bundle in %s failed: %v (%s)", parentDir, derr, strings.TrimSpace(string(out)))
			}
		} else if err := os.Rename(newAppPath, stagedApp); err != nil {
			return fmt.Errorf("stage .app bundle in %s failed: %w", parentDir, err)
		}
	}
	backupApp := targetAppPath + ".old"
	_ = os.RemoveAll(backupApp)
	hadExisting := false
	if _, err := os.Stat(targetAppPath); err == nil {
		hadExisting = true
		if err := os.Rename(targetAppPath, backupApp); err != nil {
			if stagedApp != newAppPath {
				_ = os.RemoveAll(stagedApp)
			}
			return err
		}
	}
	if err := os.Rename(stagedApp, targetAppPath); err != nil {
		if hadExisting {
			_ = os.Rename(backupApp, targetAppPath)
		}
		_ = os.RemoveAll(stagedApp)
		return err
	}
	_ = os.RemoveAll(backupApp)
	repairMacAppBundleSignatureIfNeeded(ctx, targetAppPath)
	return nil
}

func installUnixBinaryWithPrivilegeFallback(ctx context.Context, srcBin, targetExe string) error {
	_ = os.Chmod(srcBin, 0o755)
	if filepath.Dir(srcBin) == filepath.Dir(targetExe) {
		if err := os.Rename(srcBin, targetExe); err == nil {
			return nil
		}
	}
	if err := copyFileAtomic(srcBin, targetExe, 0o755); err == nil {
		_ = os.Remove(srcBin)
		return nil
	} else if !errors.Is(err, os.ErrPermission) && !strings.Contains(strings.ToLower(err.Error()), "read-only file system") {
		_ = os.Remove(srcBin)
		return fmt.Errorf(i18n.T("updater.err.replace_failed"), err)
	}

	// Non-interactive privilege fallback (`sudo -n install -m 0755`) for system-installed binaries like /usr/bin/localmcp (.deb).
	if os.Geteuid() != 0 {
		if sudoBin, err := exec.LookPath("sudo"); err == nil {
			if installBin, ierr := exec.LookPath("install"); ierr == nil {
				if err := exec.CommandContext(ctx, sudoBin, "-n", installBin, "-m", "0755", srcBin, targetExe).Run(); err == nil {
					_ = os.Remove(srcBin)
					return nil
				}
			}
		}
	}
	return fmt.Errorf("permission denied replacing system binary %s (downloaded & verified update staged at %s; run: sudo install -m 0755 %q %q)", targetExe, srcBin, srcBin, targetExe)
}

// DownloadAndSwapBinary downloads a new binary or release bundle from downloadURL (with system proxy & GitHub mirror fallback),
// verifies its executable header and optional SHA-256 checksum, and atomically replaces targetExe (with rollback on failure).
// Supports Windows hot-rename, macOS signed .app bundles (.zip), Linux AppImages ($APPIMAGE) & .tar.gz, system-dir staging, and Android APKs.
func DownloadAndSwapBinary(ctx context.Context, downloadURL, checksumURL, assetName, targetExe string) error {
	if strings.TrimSpace(downloadURL) == "" {
		return fmt.Errorf("missing downloadUrl")
	}
	lowerAsset := strings.ToLower(strings.TrimSpace(assetName))
	lowerURL := strings.ToLower(strings.TrimSpace(downloadURL))
	if targetExe == "" && (isAndroidAppRuntime() || strings.HasSuffix(lowerAsset, ".apk") || strings.HasSuffix(lowerURL, ".apk")) {
		return downloadAndInstallAndroidAPK(ctx, downloadURL, checksumURL, assetName)
	}
	resolvedExe, err := resolveSelfUpdateTargetExe(targetExe)
	if err != nil {
		return err
	}
	targetExe = resolvedExe

	appBundlePath := ""
	if runtime.GOOS == "darwin" {
		appBundlePath = detectMacAppBundlePath(targetExe)
	}
	isZip := strings.HasSuffix(lowerAsset, ".zip") || strings.HasSuffix(lowerURL, ".zip")
	isTarGz := strings.HasSuffix(lowerAsset, ".tar.gz") || strings.HasSuffix(lowerURL, ".tar.gz") || strings.HasSuffix(lowerAsset, ".tgz") || strings.HasSuffix(lowerURL, ".tgz")
	isArchive := isZip || isTarGz

	// Choose writable staging directory: prefer target directory (or .app parent dir) for same-FS atomic rename,
	// falling back to os.TempDir() when installed in root-owned /usr/bin or read-only mounts.
	preferredStageDir := filepath.Dir(targetExe)
	if appBundlePath != "" {
		preferredStageDir = filepath.Dir(appBundlePath)
	}
	stageDir := preferredStageDir
	if !isDirWritable(stageDir) {
		stageDir = filepath.Join(os.TempDir(), "localmcp-updates")
		if mkErr := os.MkdirAll(stageDir, 0o755); mkErr != nil {
			return fmt.Errorf(i18n.T("updater.err.download_failed"), mkErr)
		}
	}

	setUpdaterState(func(st *SelfUpdateStatus) {
		st.State = "downloading"
		st.DownloadSource = ""
		st.Attempt = 0
		st.TotalAttempts = 0
		st.DownloadedBytes = 0
		st.TotalBytes = 0
		st.SpeedBytesPerSec = 0
		st.ETASeconds = 0
		st.Stage = "probing"
		st.Percent = 0
		st.Error = ""
	})

	tmpPath := randomTempPath(filepath.Join(stageDir, ".localmcp-update"))
	partPath := updatePartPath(stageDir, downloadURL)
	minBytes := int64(4)
	if isArchive {
		minBytes = 64
	}
	res, err := DownloadFileWithFallback(ctx, DownloadOptions{
		Name:         assetName,
		URL:          downloadURL,
		DestPath:     tmpPath,
		PartPath:     partPath,
		ManualDest:   targetExe,
		MinBytes:     minBytes,
		ExpectBinary: !isArchive,
		OnProgress: func(p DownloadProgress) {
			setUpdaterState(func(st *SelfUpdateStatus) {
				st.DownloadSource = p.Source
				st.Attempt = p.Attempt
				st.TotalAttempts = p.TotalAttempts
				st.DownloadedBytes = p.DownloadedBytes
				if p.TotalBytes > 0 {
					st.TotalBytes = p.TotalBytes
				}
				st.SpeedBytesPerSec = p.SpeedBytesPerSec
				st.ETASeconds = p.ETASeconds
				st.Stage = p.Stage
				if p.Percent > 0 || p.DownloadedBytes == 0 {
					st.Percent = p.Percent
				}
			})
		},
	})
	if err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf(i18n.T("updater.err.download_failed"), err)
	}

	setUpdaterState(func(st *SelfUpdateStatus) {
		st.State = "verifying"
		st.DownloadSource = res.Source
		st.Percent = 100
	})
	if checksumURL != "" && assetName != "" {
		expectedHash, err := fetchExpectedSHA256(ctx, checksumURL, assetName)
		if err == nil && expectedHash != "" {
			if !strings.EqualFold(res.SHA256, expectedHash) {
				_ = os.Remove(tmpPath)
				_ = os.Remove(partPath)
				return fmt.Errorf(i18n.T("updater.err.sha256_mismatch"), expectedHash[:12], res.SHA256[:12])
			}
		}
	}

	setUpdaterState(func(st *SelfUpdateStatus) {
		st.State = "applying"
	})

	if isArchive {
		extractDir := randomTempPath(filepath.Join(stageDir, ".localmcp-extract"))
		if err := os.MkdirAll(extractDir, 0o755); err != nil {
			_ = os.Remove(tmpPath)
			return fmt.Errorf(i18n.T("updater.err.replace_failed"), err)
		}
		defer os.RemoveAll(extractDir)
		defer os.Remove(tmpPath)

		if isZip {
			if err := extractZipArchive(ctx, tmpPath, extractDir); err != nil {
				return fmt.Errorf(i18n.T("updater.err.download_failed"), err)
			}
			extractedApp, extractedBin := locateExtractedMacPayload(extractDir)
			if appBundlePath != "" && extractedApp != "" {
				innerBin := filepath.Join(extractedApp, "Contents", "MacOS", "localmcp")
				if err := validateBinaryFileMagicForOS(innerBin, runtime.GOOS); err != nil {
					return fmt.Errorf(i18n.T("updater.err.download_failed"), err)
				}
				if err := swapMacAppBundle(ctx, extractedApp, appBundlePath); err != nil {
					return fmt.Errorf(i18n.T("updater.err.replace_failed"), err)
				}
				return nil
			}
			if extractedApp != "" && extractedBin == "" {
				extractedBin = filepath.Join(extractedApp, "Contents", "MacOS", "localmcp")
			}
			if extractedBin == "" {
				return fmt.Errorf(i18n.T("updater.err.download_failed"), fmt.Errorf("no localmcp binary found in zip archive"))
			}
			if err := validateBinaryFileMagicForOS(extractedBin, runtime.GOOS); err != nil {
				return fmt.Errorf(i18n.T("updater.err.download_failed"), err)
			}
			stagedBin := randomTempPath(filepath.Join(stageDir, ".localmcp-bin"))
			if err := os.Rename(extractedBin, stagedBin); err != nil {
				if cErr := copyFileAtomic(extractedBin, stagedBin, 0o755); cErr != nil {
					return fmt.Errorf(i18n.T("updater.err.replace_failed"), cErr)
				}
			}
			if err := installUnixBinaryWithPrivilegeFallback(ctx, stagedBin, targetExe); err != nil {
				return err
			}
			if appBundlePath != "" {
				repairMacAppBundleSignatureIfNeeded(ctx, appBundlePath)
			}
			return nil
		}

		// .tar.gz archive
		extractedBin, err := extractTarGzBinary(tmpPath, extractDir)
		if err != nil {
			return fmt.Errorf(i18n.T("updater.err.download_failed"), err)
		}
		if err := validateBinaryFileMagicForOS(extractedBin, runtime.GOOS); err != nil {
			return fmt.Errorf(i18n.T("updater.err.download_failed"), err)
		}
		stagedBin := randomTempPath(filepath.Join(stageDir, ".localmcp-bin"))
		if err := os.Rename(extractedBin, stagedBin); err != nil {
			if cErr := copyFileAtomic(extractedBin, stagedBin, 0o755); cErr != nil {
				return fmt.Errorf(i18n.T("updater.err.replace_failed"), cErr)
			}
		}
		return installUnixBinaryWithPrivilegeFallback(ctx, stagedBin, targetExe)
	}

	if runtime.GOOS == "windows" {
		oldPath := targetExe + ".old"
		_ = os.Remove(oldPath)
		if err := os.Rename(targetExe, oldPath); err != nil {
			_ = os.Remove(tmpPath)
			return fmt.Errorf(i18n.T("updater.err.backup_failed"), err)
		}
		if err := os.Rename(tmpPath, targetExe); err != nil {
			if cErr := copyFileAtomic(tmpPath, targetExe, 0o755); cErr != nil {
				_ = os.Rename(oldPath, targetExe)
				_ = os.Remove(tmpPath)
				return fmt.Errorf(i18n.T("updater.err.replace_failed"), err)
			}
			_ = os.Remove(tmpPath)
		}
		return nil
	}

	if err := installUnixBinaryWithPrivilegeFallback(ctx, tmpPath, targetExe); err != nil {
		return err
	}
	if appBundlePath != "" {
		repairMacAppBundleSignatureIfNeeded(ctx, appBundlePath)
	}
	return nil
}

// StartSelfUpdateAsync checks for an available binary asset (or uses explicit downloadURL),
// downloads and swaps the executable, and triggers a graceful process restart.
func StartSelfUpdateAsync(downloadURL, checksumURL, assetName string, restartAfter bool) (SelfUpdateStatus, error) {
	updaterMu.Lock()
	if updaterBusy {
		snap := updaterState
		updaterMu.Unlock()
		return snap, fmt.Errorf("%s", i18n.T("updater.err.in_progress"))
	}
	updaterBusy = true
	updaterState.State = "checking"
	updaterState.Error = ""
	updaterMu.Unlock()

	ctx := context.Background()
	if strings.TrimSpace(downloadURL) == "" {
		st := CheckSelfUpdate(ctx)
		if !st.OK {
			updaterMu.Lock()
			updaterBusy = false
			updaterState = st
			updaterMu.Unlock()
			return st, fmt.Errorf("%s", st.Error)
		}
		if !st.CanSelfUpdate || st.DownloadURL == "" {
			msg := i18n.T("updater.err.no_asset", Version, st.LatestVersion, runtime.GOOS, runtime.GOARCH)
			snap := setUpdaterState(func(cur *SelfUpdateStatus) {
				updaterBusy = false
				cur.State = "error"
				cur.Error = msg
			})
			return snap, fmt.Errorf("%s", msg)
		}
		downloadURL = st.DownloadURL
		checksumURL = st.ChecksumURL
		assetName = st.AssetName
	}

	go func() {
		err := DownloadAndSwapBinary(ctx, downloadURL, checksumURL, assetName, "")
		if err != nil {
			updaterMu.Lock()
			updaterBusy = false
			updaterState.State = "error"
			updaterState.Error = err.Error()
			updaterMu.Unlock()
			return
		}
		shouldRestart := restartAfter && !isAndroidAppRuntime()
		updaterMu.Lock()
		updaterBusy = false
		if shouldRestart {
			updaterState.State = "restarting"
		} else {
			updaterState.State = "updated"
		}
		updaterState.Error = ""
		updaterMu.Unlock()
		if shouldRestart {
			time.Sleep(500 * time.Millisecond)
			TriggerRestart()
		}
	}()

	return GetSelfUpdateStatus(), nil
}
