package core

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DownloadProgress describes real-time download progress for UI/CLI reporting.
type DownloadProgress struct {
	Name             string `json:"name,omitempty"`
	Source           string `json:"source,omitempty"`
	Attempt          int    `json:"attempt,omitempty"`
	TotalAttempts    int    `json:"totalAttempts,omitempty"`
	DownloadedBytes  int64  `json:"downloadedBytes,omitempty"`
	ResumedBytes     int64  `json:"resumedBytes,omitempty"`
	TotalBytes       int64  `json:"totalBytes,omitempty"`
	Percent          int    `json:"percent,omitempty"`
	SpeedBytesPerSec int64  `json:"speedBytesPerSec,omitempty"`
	ETASeconds       int    `json:"etaSeconds,omitempty"`
	Stage            string `json:"stage,omitempty"` // probing, connecting, downloading, extracting, retrying
	Message          string `json:"message,omitempty"`
}

// DownloadOptions configures resilient multi-source downloading.
type DownloadOptions struct {
	Name                 string
	URL                  string
	DestPath             string
	PartPath             string // optional persistent partial file path for cross-run Range resume
	ManualDest           string // optional final path shown in manual workaround hint when downloading to a temp archive
	MaxBytes             int64
	MinBytes             int64
	ExpectBinary         bool
	ExtractCompanionDLLs bool   // when extracting a zip, also extract sibling *.dll files into DestPath's directory
	ArchiveFormat        string // "", "zip", or "gzip"
	StallTimeout         time.Duration
	MinSpeedBytesPerSec  int64         // low-speed cutoff when fallback mirrors remain (0 = default 64 KB/s, <0 = disable)
	MinSpeedWarmup       time.Duration // grace period before enforcing MinSpeedBytesPerSec (0 = default 6s)
	DisableProbe         bool          // skip parallel fastest-mirror probe
	MaxConcurrency       int           // max parallel Range workers (0 = default 6 or LOCALMCP_DOWNLOAD_CONCURRENCY, 1 = sequential)
	ParallelMinBytes     int64         // minimum file size for parallel multi-range mode (0 = default 1 MiB)
	DisableParallel      bool          // force sequential single-stream download
	OnProgress           func(DownloadProgress)
}

// DownloadResult summarizes a completed download.
type DownloadResult struct {
	Source string
	Bytes  int64
	SHA256 string
}

type downloadCandidate struct {
	Label        string
	URL          string
	MirrorPrefix string
	Direct       bool
	BypassProxy  bool
	Custom       bool
}

type probedCandidateInfo struct {
	OK               bool
	RangeOK          bool
	TotalBytes       int64
	SampleBytes      int
	Elapsed          time.Duration
	SpeedBytesPerSec float64
}

var (
	// Ordered Mainland China verified Range-capable GitHub mirrors (updated & benchmarked).
	defaultGitHubMirrors = []string{
		"https://edgeone.gh-proxy.org/",
		"https://cdn.gh-proxy.org/",
		"https://ghproxy.net/",
		"https://cdn.gh-proxy.com/",
		"https://gh-proxy.com/",
		"https://fastgit.cc/",
		"https://hk.gh-proxy.com/",
		"https://gh-proxy.org/",
	}

	preferredMirrorMu sync.RWMutex
	preferredMirror   string   // "" = none remembered, "direct" = direct worked, or mirror prefix URL
	preferredMirrors  []string // ranked healthy sources from recent probes/downloads
	failedMirrorUntil = map[string]time.Time{}
)

func candidateSourceKey(c downloadCandidate) string {
	if c.Direct {
		return "direct"
	}
	if c.MirrorPrefix != "" {
		return c.MirrorPrefix
	}
	return c.URL
}

func rememberDownloadSource(c downloadCandidate) {
	rememberDownloadSources([]downloadCandidate{c})
}

func rememberDownloadSources(cands []downloadCandidate) {
	if len(cands) == 0 {
		return
	}
	preferredMirrorMu.Lock()
	defer preferredMirrorMu.Unlock()

	ranked := make([]string, 0, len(cands))
	seen := make(map[string]bool, len(cands))
	for _, c := range cands {
		key := candidateSourceKey(c)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		delete(failedMirrorUntil, key)
		if c.Direct {
			ranked = append(ranked, "direct")
		} else if c.MirrorPrefix != "" {
			ranked = append(ranked, c.MirrorPrefix)
		}
	}
	if len(ranked) > 0 {
		preferredMirror = ranked[0]
		preferredMirrors = ranked
	}
}

func markDownloadSourceFailed(c downloadCandidate) {
	key := candidateSourceKey(c)
	preferredMirrorMu.Lock()
	failedMirrorUntil[key] = time.Now().Add(5 * time.Minute)
	if preferredMirror == key {
		preferredMirror = ""
	}
	if len(preferredMirrors) > 0 {
		filtered := preferredMirrors[:0]
		for _, m := range preferredMirrors {
			if m != key {
				filtered = append(filtered, m)
			}
		}
		preferredMirrors = filtered
	}
	preferredMirrorMu.Unlock()
}

func isDownloadSourceCoolingDown(c downloadCandidate) bool {
	key := candidateSourceKey(c)
	preferredMirrorMu.RLock()
	until, ok := failedMirrorUntil[key]
	preferredMirrorMu.RUnlock()
	return ok && time.Now().Before(until)
}

func getRememberedDownloadSource() string {
	preferredMirrorMu.RLock()
	v := preferredMirror
	preferredMirrorMu.RUnlock()
	return v
}

func getRememberedDownloadSources() []string {
	preferredMirrorMu.RLock()
	cp := append([]string(nil), preferredMirrors...)
	preferredMirrorMu.RUnlock()
	return cp
}

func resetRememberedDownloadSource() {
	preferredMirrorMu.Lock()
	preferredMirror = ""
	preferredMirrors = nil
	failedMirrorUntil = map[string]time.Time{}
	preferredMirrorMu.Unlock()
}

func isGitHubDownloadURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "github.com" || host == "raw.githubusercontent.com" || host == "objects.githubusercontent.com" || host == "release-assets.githubusercontent.com"
}

func normalizeMirrorPrefix(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return ""
	}
	if !strings.HasSuffix(s, "/") {
		s += "/"
	}
	return s
}

func mirrorLabel(prefix string) string {
	u, err := url.Parse(prefix)
	if err == nil && u.Host != "" {
		return u.Host
	}
	return strings.TrimRight(prefix, "/")
}

func parseCustomGitHubMirrors() (mirrors []string, disabled bool) {
	raw := strings.TrimSpace(os.Getenv("LOCALMCP_GITHUB_MIRROR"))
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("LOCAL_MCP_GITHUB_MIRROR"))
	}
	if raw == "" {
		return nil, false
	}
	switch strings.ToLower(raw) {
	case "0", "false", "off", "no", "none", "direct":
		return nil, true
	}
	for _, part := range strings.Split(raw, ",") {
		if p := normalizeMirrorPrefix(part); p != "" {
			mirrors = append(mirrors, p)
		}
	}
	return mirrors, false
}

// buildGitHubDownloadCandidates builds an ordered list of download candidates for rawURL.
// Priority:
//  1. Explicit user-configured LOCALMCP_GITHUB_MIRROR(s)
//  2. Recently successful source (if remembered and valid)
//  3. Direct GitHub URL (via system proxy if configured)
//  4. Built-in public GitHub acceleration mirrors (unless disabled)
func buildGitHubDownloadCandidates(rawURL string) []downloadCandidate {
	rawURL = strings.TrimSpace(rawURL)
	direct := downloadCandidate{
		Label:  "direct",
		URL:    rawURL,
		Direct: true,
	}
	if !isGitHubDownloadURL(rawURL) {
		return []downloadCandidate{direct}
	}

	customMirrors, disabled := parseCustomGitHubMirrors()
	if disabled {
		return []downloadCandidate{direct}
	}

	seen := make(map[string]bool, 8)
	out := make([]downloadCandidate, 0, 8)
	add := func(c downloadCandidate) {
		if c.URL == "" || seen[c.URL] {
			return
		}
		seen[c.URL] = true
		out = append(out, c)
	}
	makeMirror := func(prefix string, custom bool) downloadCandidate {
		return downloadCandidate{
			Label:        mirrorLabel(prefix),
			URL:          prefix + rawURL,
			MirrorPrefix: prefix,
			// Public CN mirrors connect directly without double-hopping through an overseas proxy.
			BypassProxy: !custom,
			Custom:      custom,
		}
	}

	// 1. Explicit custom mirrors first.
	for _, m := range customMirrors {
		add(makeMirror(m, true))
	}

	// 2. Remembered working source(s) (if system proxy is active, direct stays competitive at the front).
	hasProxy := DetectSystemProxy().HasProxy()
	rememberedList := getRememberedDownloadSources()
	if hasProxy {
		add(direct)
	}
	for _, rem := range rememberedList {
		if rem == "direct" {
			add(direct)
		} else if rem != "" {
			add(makeMirror(rem, false))
		}
	}

	// 3. Direct URL (via system proxy when configured).
	add(direct)

	// 4. Built-in Mainland China acceleration mirrors (direct transport).
	for _, m := range defaultGitHubMirrors {
		add(makeMirror(m, false))
	}

	// Demote recently failed sources to the end so healthy mirrors are tried first,
	// while still keeping them as last-resort fallbacks.
	if len(out) > 1 {
		healthy := make([]downloadCandidate, 0, len(out))
		cooling := make([]downloadCandidate, 0, len(out))
		for _, c := range out {
			if isDownloadSourceCoolingDown(c) {
				cooling = append(cooling, c)
			} else {
				healthy = append(healthy, c)
			}
		}
		if len(healthy) > 0 && len(cooling) > 0 {
			out = append(healthy, cooling...)
		}
	}
	return out
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

// newDownloadHTTPClient constructs an HTTP client that respects env + OS system proxy
// and uses bounded dial/TLS/header timeouts without prematurely killing long transfers.
func newDownloadHTTPClient(dialTimeout, headerTimeout time.Duration) *http.Client {
	return newDownloadHTTPClientWithOptions(dialTimeout, headerTimeout, false, true)
}

func newDownloadHTTPClientWithOptions(dialTimeout, headerTimeout time.Duration, bypassProxy, disableCompression bool) *http.Client {
	if dialTimeout <= 0 {
		dialTimeout = 8 * time.Second
	}
	if headerTimeout <= 0 {
		headerTimeout = 12 * time.Second
	}
	dialer := &net.Dialer{
		Timeout:   dialTimeout,
		KeepAlive: 30 * time.Second,
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = dialer.DialContext
	tr.TLSHandshakeTimeout = dialTimeout
	tr.ResponseHeaderTimeout = headerTimeout
	tr.DisableCompression = disableCompression
	tr.MaxIdleConns = 32
	tr.MaxIdleConnsPerHost = 12
	tr.MaxConnsPerHost = 16
	tr.ReadBufferSize = 128 * 1024
	tr.WriteBufferSize = 64 * 1024
	tr.ForceAttemptHTTP2 = true
	if bypassProxy {
		tr.Proxy = nil
	} else {
		tr.Proxy = func(req *http.Request) (*url.URL, error) {
			if req != nil && req.URL != nil && isLoopbackHost(req.URL.Hostname()) {
				return nil, nil
			}
			if u, err := http.ProxyFromEnvironment(req); err == nil && u != nil {
				return u, nil
			}
			p := DetectSystemProxy()
			if !p.HasProxy() {
				return nil, nil
			}
			raw := p.HTTPSProxy
			if req.URL != nil && req.URL.Scheme == "http" && p.HTTPProxy != "" {
				raw = p.HTTPProxy
			}
			if raw == "" {
				raw = p.EffectiveURL()
			}
			return url.Parse(raw)
		}
	}
	return &http.Client{Transport: tr}
}

func isHTMLResponse(contentType string, head []byte) bool {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if strings.HasPrefix(ct, "text/html") {
		return true
	}
	trimmed := strings.ToLower(strings.TrimSpace(string(head)))
	return strings.HasPrefix(trimmed, "<!doctype html") || strings.HasPrefix(trimmed, "<html")
}

func shortDownloadErr(err error) string {
	if err == nil {
		return ""
	}
	s := RedactProxyURL(strings.TrimSpace(err.Error()))
	if len(s) > 160 {
		s = s[:160] + "..."
	}
	return s
}

func formatDownloadFailure(name, rawURL, destPath string, attempts []string) error {
	var b strings.Builder
	if len(attempts) > 0 {
		b.WriteString(strings.Join(attempts, "; "))
	} else {
		b.WriteString("all download sources failed")
	}
	b.WriteString("\n")
	if destPath != "" {
		fmt.Fprintf(&b, "Manual workaround: download %s and place it at %s (or enable system proxy / set LOCALMCP_GITHUB_MIRROR).", rawURL, destPath)
	} else {
		fmt.Fprintf(&b, "Manual workaround: enable system proxy or set LOCALMCP_GITHUB_MIRROR (source: %s).", rawURL)
	}
	if name != "" {
		return fmt.Errorf("%s: %s", name, b.String())
	}
	return errors.New(b.String())
}

func candidateTimeouts(c downloadCandidate, idx, total int) (dialTimeout, headerTimeout time.Duration) {
	hasMore := idx+1 < total
	if c.Direct && hasMore && !DetectSystemProxy().HasProxy() {
		// Fail fast on unreachable direct GitHub so mirror fallback starts quickly.
		return 6 * time.Second, 10 * time.Second
	}
	return 10 * time.Second, 15 * time.Second
}

// streamCopyOpts controls optional low-speed cutoff and resume progress offsets.
type streamCopyOpts struct {
	baseBytes      int64
	minSpeed       int64         // bytes/sec threshold; 0 disables low-speed cutoff
	minSpeedWarmup time.Duration // grace window before enforcing minSpeed
	skipLateCutoff bool          // when true, don't abort for low speed once >= 50% downloaded
}

// copyStreamWithProgress reads from body into w, enforcing stallTimeout between reads
// and optional low-speed cutoff, while computing SHA-256 + first 512 bytes for validation.
func copyStreamWithProgress(
	attemptCancel context.CancelFunc,
	body io.Reader,
	w io.Writer,
	maxBytes int64,
	totalBytes int64,
	stallTimeout time.Duration,
	onChunk func(downloaded int64, speed int64, percent int, etaSec int),
	extra ...streamCopyOpts,
) (written int64, head []byte, sumHex string, err error) {
	if stallTimeout <= 0 {
		stallTimeout = 25 * time.Second
	}
	if maxBytes <= 0 {
		maxBytes = 128 * 1024 * 1024
	}
	var cfg streamCopyOpts
	if len(extra) > 0 {
		cfg = extra[0]
	}
	if cfg.minSpeed > 0 && cfg.minSpeedWarmup <= 0 {
		cfg.minSpeedWarmup = 6 * time.Second
	}

	limited := io.LimitReader(body, maxBytes)
	hasher := sha256.New()
	buf := make([]byte, 128*1024)
	head = make([]byte, 0, 512)

	startTime := time.Now()
	lastReport := time.Time{}
	windowStart := startTime
	var windowBytes int64

	stallTimer := time.AfterFunc(stallTimeout, attemptCancel)
	defer stallTimer.Stop()

	calcMetrics := func() (downloaded, speed int64, pct, eta int) {
		downloaded = cfg.baseBytes + written
		elapsed := time.Since(startTime).Seconds()
		if elapsed > 0.05 {
			speed = int64(float64(written) / elapsed)
		}
		if totalBytes > 0 {
			pct = int((downloaded * 100) / totalBytes)
			if pct > 100 {
				pct = 100
			}
			if speed > 0 && downloaded < totalBytes {
				eta = int((totalBytes - downloaded) / speed)
				if eta < 1 {
					eta = 1
				}
			}
		}
		return downloaded, speed, pct, eta
	}

	for {
		stallTimer.Reset(stallTimeout)
		n, rerr := limited.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			if len(head) < 512 {
				need := 512 - len(head)
				if need > len(chunk) {
					need = len(chunk)
				}
				head = append(head, chunk[:need]...)
			}
			if _, werr := w.Write(chunk); werr != nil {
				return written, head, "", werr
			}
			_, _ = hasher.Write(chunk)
			written += int64(n)
			windowBytes += int64(n)

			if cfg.minSpeed > 0 && time.Since(windowStart) >= cfg.minSpeedWarmup {
				winSec := time.Since(windowStart).Seconds()
				winSpeed := int64(float64(windowBytes) / winSec)
				pastHalf := cfg.skipLateCutoff && totalBytes > 0 && (cfg.baseBytes+written)*2 >= totalBytes
				if winSpeed < cfg.minSpeed && !pastHalf {
					attemptCancel()
					return written, head, "", fmt.Errorf("transfer too slow (%d KB/s < %d KB/s)", winSpeed/1024, cfg.minSpeed/1024)
				}
				windowStart = time.Now()
				windowBytes = 0
			}

			if onChunk != nil && (lastReport.IsZero() || time.Since(lastReport) >= 150*time.Millisecond) {
				dl, spd, pct, eta := calcMetrics()
				onChunk(dl, spd, pct, eta)
				lastReport = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return written, head, "", rerr
		}
	}

	if onChunk != nil {
		dl, spd, pct, eta := calcMetrics()
		if totalBytes <= 0 {
			pct = 100
		}
		onChunk(dl, spd, pct, eta)
	}
	return written, head, hex.EncodeToString(hasher.Sum(nil)), nil
}

// probeFastestCandidates races candidate mirrors in parallel using a 64 KiB Range GET
// to rank all reachable mirrors by real throughput + Range capability and demote dead sources.
func probeFastestCandidates(ctx context.Context, candidates []downloadCandidate, expectNonHTML bool) []downloadCandidate {
	ordered, _ := probeCandidatesDetailed(ctx, candidates, expectNonHTML, "", false)
	return ordered
}

func probeCandidatesDetailed(
	ctx context.Context,
	candidates []downloadCandidate,
	expectNonHTML bool,
	archiveFormat string,
	expectBinary bool,
) ([]downloadCandidate, map[string]probedCandidateInfo) {
	if len(candidates) == 0 {
		return candidates, nil
	}
	probeCount := len(candidates)
	if probeCount > 10 {
		probeCount = 10
	}
	probeCtx, cancel := context.WithTimeout(ctx, 4200*time.Millisecond)
	defer cancel()

	type probeResult struct {
		idx  int
		info probedCandidateInfo
	}
	resCh := make(chan probeResult, probeCount)
	directClient := newDownloadHTTPClientWithOptions(3500*time.Millisecond, 3500*time.Millisecond, true, true)
	proxyClient := newDownloadHTTPClientWithOptions(3500*time.Millisecond, 3500*time.Millisecond, false, true)

	for i := 0; i < probeCount; i++ {
		go func(idx int, c downloadCandidate) {
			started := time.Now()
			req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, c.URL, nil)
			if err != nil {
				resCh <- probeResult{idx: idx}
				return
			}
			req.Header.Set("User-Agent", "local-mcp-go/"+Version)
			req.Header.Set("Range", "bytes=0-65535")
			client := proxyClient
			if c.BypassProxy {
				client = directClient
			}
			resp, err := client.Do(req)
			if err != nil {
				resCh <- probeResult{idx: idx}
				return
			}
			if resp.StatusCode != http.StatusPartialContent && resp.StatusCode != http.StatusOK {
				_ = resp.Body.Close()
				resCh <- probeResult{idx: idx}
				return
			}
			if expectNonHTML && isHTMLResponse(resp.Header.Get("Content-Type"), nil) {
				_ = resp.Body.Close()
				resCh <- probeResult{idx: idx}
				return
			}
			sample, rerr := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
			_ = resp.Body.Close()
			if rerr != nil && len(sample) == 0 {
				resCh <- probeResult{idx: idx}
				return
			}
			if expectNonHTML && len(sample) > 0 && isHTMLResponse(resp.Header.Get("Content-Type"), sample[:min(len(sample), 512)]) {
				resCh <- probeResult{idx: idx}
				return
			}
			if archiveFormat != "" && len(sample) >= 4 && validateArchiveMagic(archiveFormat, sample) != nil {
				resCh <- probeResult{idx: idx}
				return
			}
			if expectBinary && len(sample) >= 4 && validateBinaryMagic(sample) != nil {
				resCh <- probeResult{idx: idx}
				return
			}

			elapsed := time.Since(started)
			if elapsed < time.Millisecond {
				elapsed = time.Millisecond
			}
			rangeOK := resp.StatusCode == http.StatusPartialContent
			var totalBytes int64
			if rangeOK {
				if t, ok := parseContentRangeTotal(resp.Header.Get("Content-Range"), 0); ok && t > 0 {
					totalBytes = t
				}
			} else if resp.ContentLength > 0 {
				totalBytes = resp.ContentLength
			}
			spd := float64(len(sample)) / elapsed.Seconds()
			resCh <- probeResult{
				idx: idx,
				info: probedCandidateInfo{
					OK:               true,
					RangeOK:          rangeOK,
					TotalBytes:       totalBytes,
					SampleBytes:      len(sample),
					Elapsed:          elapsed,
					SpeedBytesPerSec: spd,
				},
			}
		}(i, candidates[i])
	}

	results := make(map[int]probedCandidateInfo, probeCount)
	rangeWinners := 0
	var graceTimer <-chan time.Time
	var fallbackTimer <-chan time.Time

	for received := 0; received < probeCount; received++ {
		select {
		case r := <-resCh:
			results[r.idx] = r.info
			if r.info.RangeOK {
				rangeWinners++
				if rangeWinners == 1 {
					// After first 206 mirror responds, wait briefly so peer mirrors can also finish
					// for multi-mirror striping (short grace if super fast, slightly longer for CN mirrors).
					grace := 600 * time.Millisecond
					if r.info.Elapsed < 80*time.Millisecond || r.info.SpeedBytesPerSec >= 2*1024*1024 {
						grace = 140 * time.Millisecond
					}
					graceTimer = time.After(grace)
				} else if rangeWinners >= 4 {
					// Already have 4 live Range mirrors — plenty for full-speed striping!
					cancel()
					received = probeCount
				}
			} else if r.info.OK && rangeWinners == 0 && fallbackTimer == nil {
				fallbackTimer = time.After(450 * time.Millisecond)
			}
		case <-graceTimer:
			cancel()
			received = probeCount
		case <-fallbackTimer:
			if rangeWinners == 0 {
				cancel()
				received = probeCount
			}
		case <-probeCtx.Done():
			received = probeCount
		}
	}

	probedMap := make(map[string]probedCandidateInfo, len(results))
	var goodIdx []int
	var failedIdx []int
	for i := 0; i < probeCount; i++ {
		info, seen := results[i]
		if seen && info.OK {
			probedMap[candidates[i].URL] = info
			goodIdx = append(goodIdx, i)
		} else if seen && !info.OK {
			failedIdx = append(failedIdx, i)
		}
	}

	if len(goodIdx) == 0 && len(failedIdx) == 0 {
		return candidates, probedMap
	}

	sort.SliceStable(goodIdx, func(a, b int) bool {
		ia := results[goodIdx[a]]
		ib := results[goodIdx[b]]
		if ia.RangeOK != ib.RangeOK {
			return ia.RangeOK
		}
		// When both transferred real multi-KB samples, rank by actual measured throughput.
		if ia.SampleBytes >= 8*1024 && ib.SampleBytes >= 8*1024 {
			return ia.SpeedBytesPerSec > ib.SpeedBytesPerSec
		}
		return ia.Elapsed < ib.Elapsed
	})

	used := make(map[int]bool, len(candidates))
	reordered := make([]downloadCandidate, 0, len(candidates))
	for _, i := range goodIdx {
		reordered = append(reordered, candidates[i])
		used[i] = true
	}
	for i := 0; i < len(candidates); i++ {
		if used[i] {
			continue
		}
		isFailed := false
		for _, fi := range failedIdx {
			if fi == i {
				isFailed = true
				break
			}
		}
		if !isFailed {
			reordered = append(reordered, candidates[i])
			used[i] = true
		}
	}
	for _, i := range failedIdx {
		if !used[i] {
			reordered = append(reordered, candidates[i])
		}
	}
	return reordered, probedMap
}

func parseContentRangeTotal(header string, expectedStart int64) (int64, bool) {
	// Format: "bytes <start>-<end>/<total>"
	h := strings.TrimSpace(header)
	if !strings.HasPrefix(strings.ToLower(h), "bytes ") {
		return 0, false
	}
	rest := strings.TrimSpace(h[len("bytes "):])
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 {
		return 0, false
	}
	rangePart := rest[:slash]
	totalPart := rest[slash+1:]
	dash := strings.IndexByte(rangePart, '-')
	if dash <= 0 {
		return 0, false
	}
	start, err := strconv.ParseInt(rangePart[:dash], 10, 64)
	if err != nil || start != expectedStart {
		return 0, false
	}
	if totalPart == "*" {
		return 0, true
	}
	total, err := strconv.ParseInt(totalPart, 10, 64)
	if err != nil || total <= expectedStart {
		return 0, false
	}
	return total, true
}

func hashAndHeadFile(path string) (head []byte, sumHex string, size int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, "", 0, err
	}
	defer f.Close()

	hasher := sha256.New()
	buf := make([]byte, 32*1024)
	head = make([]byte, 0, 512)
	for {
		n, rerr := f.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			if len(head) < 512 {
				need := 512 - len(head)
				if need > len(chunk) {
					need = len(chunk)
				}
				head = append(head, chunk[:need]...)
			}
			_, _ = hasher.Write(chunk)
			size += int64(n)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return nil, "", 0, rerr
		}
	}
	return head, hex.EncodeToString(hasher.Sum(nil)), size, nil
}

func randomTempPath(destPath string) string {
	var rb [4]byte
	_, _ = rand.Read(rb[:])
	return destPath + "." + hex.EncodeToString(rb[:]) + ".tmp"
}

func validateArchiveMagic(format string, head []byte) error {
	switch format {
	case "zip":
		if len(head) < 4 || head[0] != 'P' || head[1] != 'K' || (head[2] != 3 && head[2] != 5 && head[2] != 7) {
			return fmt.Errorf("invalid zip archive header")
		}
	case "gzip":
		if len(head) < 2 || head[0] != 0x1f || head[1] != 0x8b {
			return fmt.Errorf("invalid gzip archive header")
		}
	}
	return nil
}

// DownloadFileWithFallback downloads a file using system proxy and GitHub mirror fallback,
// racing candidate sources, enforcing low-speed cutoffs, resuming partial downloads across
// mirrors via HTTP Range, validating downloaded content, and atomically moving to opts.DestPath.
func DownloadFileWithFallback(ctx context.Context, opts DownloadOptions) (DownloadResult, error) {
	candidates := buildGitHubDownloadCandidates(opts.URL)
	minBytes := opts.MinBytes
	if minBytes <= 0 {
		if opts.ExpectBinary {
			minBytes = 4
		} else {
			minBytes = 1024
		}
	}
	if err := os.MkdirAll(filepath.Dir(opts.DestPath), 0o755); err != nil {
		return DownloadResult{}, err
	}

	expectNonHTML := opts.ExpectBinary || opts.ArchiveFormat != ""
	var probed map[string]probedCandidateInfo
	shouldProbe := !opts.DisableProbe && (len(candidates) > 1 && isGitHubDownloadURL(opts.URL) || (len(candidates) == 1 && (opts.ParallelMinBytes > 0 || opts.MaxConcurrency > 1)))
	if shouldProbe {
		if opts.OnProgress != nil {
			opts.OnProgress(DownloadProgress{
				Name:          opts.Name,
				TotalAttempts: len(candidates),
				Stage:         "probing",
			})
		}
		candidates, probed = probeCandidatesDetailed(ctx, candidates, expectNonHTML, opts.ArchiveFormat, opts.ExpectBinary)
	}

	defaultMinSpeed := opts.MinSpeedBytesPerSec == 0
	minSpeed := opts.MinSpeedBytesPerSec
	if minSpeed == 0 {
		minSpeed = 64 * 1024 // 64 KB/s low-speed fallback when other mirrors remain
	} else if minSpeed < 0 {
		minSpeed = 0
	}

	persistentPart := strings.TrimSpace(opts.PartPath) != ""
	partPath := strings.TrimSpace(opts.PartPath)
	if !persistentPart {
		partPath = randomTempPath(opts.DestPath) + ".part"
		defer os.Remove(partPath)
	} else if err := os.MkdirAll(filepath.Dir(partPath), 0o755); err != nil {
		return DownloadResult{}, err
	}

	// Determine consensus total file size from probe results for parallel multi-range acceleration
	// (prevents a single stale-cached mirror from poisoning the target size).
	var probedTotal int64
	sizeVotes := make(map[int64]int)
	bestVotes := 0
	for _, c := range candidates {
		if info, ok := probed[c.URL]; ok && info.RangeOK && info.TotalBytes > 0 {
			sizeVotes[info.TotalBytes]++
			if sizeVotes[info.TotalBytes] > bestVotes {
				bestVotes = sizeVotes[info.TotalBytes]
				probedTotal = info.TotalBytes
			}
		}
	}
	parallelMinBytes := opts.ParallelMinBytes
	if parallelMinBytes <= 0 {
		parallelMinBytes = defaultParallelMinBytes
	}

	var partSize int64
	if persistentPart {
		if info, err := os.Stat(partPath); err == nil && info.Mode().IsRegular() && info.Size() >= 64*1024 {
			if f, oerr := os.Open(partPath); oerr == nil {
				headBuf := make([]byte, 512)
				hn, _ := f.Read(headBuf)
				_ = f.Close()
				head := headBuf[:hn]
				valid := !(expectNonHTML && isHTMLResponse("", head)) &&
					(opts.ArchiveFormat == "" || validateArchiveMagic(opts.ArchiveFormat, head) == nil) &&
					(!opts.ExpectBinary || validateBinaryMagic(head) == nil)
				if valid {
					partSize = info.Size()
				} else {
					_ = os.Remove(partPath)
				}
			}
		} else if err == nil {
			_ = os.Remove(partPath)
		}
	}

	var knownTotal int64
	if probedTotal > 0 {
		knownTotal = probedTotal
	}
	var attemptErrs []string
	var nonRangeFallbacks []downloadCandidate
	nonRangeSeen := make(map[string]bool)

	finalizePart := func(cand downloadCandidate, resumed bool, contentType string, head []byte, sumHex string, finalBytes int64) (DownloadResult, bool, error) {
		if resumed {
			var hashErr error
			head, sumHex, finalBytes, hashErr = hashAndHeadFile(partPath)
			if hashErr != nil {
				_ = os.Remove(partPath)
				partSize = 0
				return DownloadResult{}, false, hashErr
			}
		}
		if finalBytes < minBytes {
			_ = os.Remove(partPath)
			partSize = 0
			markDownloadSourceFailed(cand)
			attemptErrs = append(attemptErrs, fmt.Sprintf("%s: file too small (%d bytes)", cand.Label, finalBytes))
			return DownloadResult{}, false, nil
		}
		if expectNonHTML && isHTMLResponse(contentType, head) {
			_ = os.Remove(partPath)
			partSize = 0
			markDownloadSourceFailed(cand)
			attemptErrs = append(attemptErrs, fmt.Sprintf("%s: received HTML error page", cand.Label))
			return DownloadResult{}, false, nil
		}
		if opts.ArchiveFormat != "" {
			if err := validateArchiveMagic(opts.ArchiveFormat, head); err != nil {
				_ = os.Remove(partPath)
				partSize = 0
				markDownloadSourceFailed(cand)
				attemptErrs = append(attemptErrs, fmt.Sprintf("%s: %s", cand.Label, err.Error()))
				return DownloadResult{}, false, nil
			}
		}
		if opts.ExpectBinary {
			if err := validateBinaryMagic(head); err != nil {
				_ = os.Remove(partPath)
				partSize = 0
				markDownloadSourceFailed(cand)
				attemptErrs = append(attemptErrs, fmt.Sprintf("%s: %s", cand.Label, err.Error()))
				return DownloadResult{}, false, nil
			}
		}
		if err := os.Rename(partPath, opts.DestPath); err != nil {
			_ = os.Remove(partPath)
			return DownloadResult{}, false, err
		}
		if opts.ExpectBinary && runtime.GOOS != "windows" {
			_ = os.Chmod(opts.DestPath, 0o755)
		}
		if cand.URL != "" {
			rememberDownloadSource(cand)
		}
		return DownloadResult{Source: cand.Label, Bytes: finalBytes, SHA256: sumHex}, true, nil
	}

	// Fast path: Parallel Multi-Range Work-Stealing + Multi-Mirror Striping when >= parallelMinBytes.
	// Skip parallel if a legacy sequential linear .part prefix already exists without .chunks.json.
	hasLinearPrefix := persistentPart && partSize > 0
	if hasLinearPrefix {
		if _, err := os.Stat(partPath + ".chunks.json"); err == nil {
			hasLinearPrefix = false
		}
	}
	if !opts.DisableParallel && !hasLinearPrefix && probedTotal >= parallelMinBytes && resolveDownloadConcurrency(opts) > 1 {
		if srcLabel, ok, pErr := downloadParallelMultiRange(ctx, opts, candidates, probed, probedTotal, partPath, persistentPart, expectNonHTML); pErr != nil {
			return DownloadResult{}, pErr
		} else if ok {
			res, finOK, finErr := finalizePart(downloadCandidate{Label: srcLabel}, true, "", nil, "", probedTotal)
			if finErr != nil {
				return DownloadResult{}, finErr
			}
			if finOK {
				return res, nil
			}
		} else {
			// Parallel aborted; reset sparse part file before falling back cleanly to sequential pass.
			if _, statErr := os.Stat(partPath + ".chunks.json"); statErr != nil {
				_ = os.Remove(partPath)
				partSize = 0
			}
		}
	}

	runAttempt := func(cand downloadCandidate, idx, totalCands int, allowRestartFromZero bool) (DownloadResult, bool, error) {
		sameSourceRetried := false
		for {
			if ctx.Err() != nil {
				return DownloadResult{}, false, ctx.Err()
			}
			stage := "connecting"
			if idx > 0 || sameSourceRetried || allowRestartFromZero {
				stage = "retrying"
			}
			if opts.OnProgress != nil {
				pct := 0
				if knownTotal > 0 && partSize > 0 {
					pct = int((partSize * 100) / knownTotal)
					if pct > 99 {
						pct = 99
					}
				}
				opts.OnProgress(DownloadProgress{
					Name:            opts.Name,
					Source:          cand.Label,
					Attempt:         idx + 1,
					TotalAttempts:   totalCands,
					DownloadedBytes: partSize,
					ResumedBytes:    partSize,
					TotalBytes:      knownTotal,
					Percent:         pct,
					Stage:           stage,
				})
			}

			dialTimeout, headerTimeout := candidateTimeouts(cand, idx, totalCands)
			client := newDownloadHTTPClientWithOptions(dialTimeout, headerTimeout, cand.BypassProxy, true)

			attemptCtx, attemptCancel := context.WithCancel(ctx)
			req, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, cand.URL, nil)
			if err != nil {
				attemptCancel()
				attemptErrs = append(attemptErrs, fmt.Sprintf("%s: %s", cand.Label, shortDownloadErr(err)))
				return DownloadResult{}, false, nil
			}
			req.Header.Set("User-Agent", "local-mcp-go/"+Version)
			wantResume := partSize >= 64*1024 && !allowRestartFromZero
			if wantResume {
				req.Header.Set("Range", fmt.Sprintf("bytes=%d-", partSize))
			}

			resp, err := client.Do(req)
			if err != nil {
				attemptCancel()
				if ctx.Err() == nil {
					markDownloadSourceFailed(cand)
				}
				attemptErrs = append(attemptErrs, fmt.Sprintf("%s: %s", cand.Label, shortDownloadErr(err)))
				return DownloadResult{}, false, nil
			}

			if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && wantResume {
				cr := strings.TrimSpace(resp.Header.Get("Content-Range"))
				ct := resp.Header.Get("Content-Type")
				_ = resp.Body.Close()
				attemptCancel()
				// If server reports "bytes */<total>" matching our local partSize, the file is already complete.
				if strings.HasPrefix(strings.ToLower(cr), "bytes */") {
					if totalStr := strings.TrimSpace(cr[len("bytes */"):]); totalStr != "" {
						if serverTotal, perr := strconv.ParseInt(totalStr, 10, 64); perr == nil && serverTotal == partSize && partSize >= minBytes {
							res, ok, ferr := finalizePart(cand, true, ct, nil, "", partSize)
							if ok || ferr != nil {
								return res, ok, ferr
							}
						}
					}
				}
				_ = os.Remove(partPath)
				partSize = 0
				if !sameSourceRetried {
					sameSourceRetried = true
					continue
				}
				attemptErrs = append(attemptErrs, fmt.Sprintf("%s: HTTP 416 (reset partial)", cand.Label))
				return DownloadResult{}, false, nil
			}
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				_ = resp.Body.Close()
				attemptCancel()
				markDownloadSourceFailed(cand)
				attemptErrs = append(attemptErrs, fmt.Sprintf("%s: HTTP %d", cand.Label, resp.StatusCode))
				return DownloadResult{}, false, nil
			}
			if expectNonHTML && isHTMLResponse(resp.Header.Get("Content-Type"), nil) {
				_ = resp.Body.Close()
				attemptCancel()
				markDownloadSourceFailed(cand)
				attemptErrs = append(attemptErrs, fmt.Sprintf("%s: unexpected HTML response", cand.Label))
				return DownloadResult{}, false, nil
			}

			resumed := false
			total := resp.ContentLength
			if wantResume && resp.StatusCode == http.StatusPartialContent {
				if rangeTotal, ok := parseContentRangeTotal(resp.Header.Get("Content-Range"), partSize); ok {
					resumed = true
					if rangeTotal > 0 {
						total = rangeTotal
					} else if resp.ContentLength > 0 {
						total = partSize + resp.ContentLength
					}
				}
			}
			if wantResume && !resumed {
				// Mirror ignored Range and returned 200 OK. Do NOT truncate our partial progress;
				// defer this mirror as a restart-from-zero fallback and try remaining Range-capable mirrors first.
				_ = resp.Body.Close()
				attemptCancel()
				if !nonRangeSeen[cand.URL] {
					nonRangeSeen[cand.URL] = true
					nonRangeFallbacks = append(nonRangeFallbacks, cand)
				}
				attemptErrs = append(attemptErrs, fmt.Sprintf("%s: no Range support (preserved %d KB partial)", cand.Label, partSize/1024))
				return DownloadResult{}, false, nil
			}
			if total > 0 {
				knownTotal = total
			} else if knownTotal > 0 {
				total = knownTotal
			}

			var f *os.File
			var baseBytes int64
			if resumed {
				baseBytes = partSize
				f, err = os.OpenFile(partPath, os.O_WRONLY|os.O_APPEND, 0o755)
			} else {
				partSize = 0
				f, err = os.OpenFile(partPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
			}
			if err != nil {
				_ = resp.Body.Close()
				attemptCancel()
				return DownloadResult{}, false, err
			}

			attemptMinSpeed := int64(0)
			if idx+1 < totalCands && minSpeed > 0 {
				attemptMinSpeed = minSpeed
			}

			n, head, sumHex, copyErr := copyStreamWithProgress(
				attemptCancel,
				resp.Body,
				f,
				opts.MaxBytes,
				total,
				opts.StallTimeout,
				func(downloaded, speed int64, pct, eta int) {
					if opts.OnProgress != nil {
						opts.OnProgress(DownloadProgress{
							Name:             opts.Name,
							Source:           cand.Label,
							Attempt:          idx + 1,
							TotalAttempts:    totalCands,
							DownloadedBytes:  downloaded,
							ResumedBytes:     baseBytes,
							TotalBytes:       total,
							Percent:          pct,
							SpeedBytesPerSec: speed,
							ETASeconds:       eta,
							Stage:            "downloading",
						})
					}
				},
				streamCopyOpts{
					baseBytes:      baseBytes,
					minSpeed:       attemptMinSpeed,
					minSpeedWarmup: opts.MinSpeedWarmup,
					skipLateCutoff: defaultMinSpeed,
				},
			)
			closeErr := f.Close()
			ct := resp.Header.Get("Content-Type")
			_ = resp.Body.Close()
			attemptCancel()

			if copyErr != nil {
				// Retain valid partial progress so same-source retry or the next mirror can resume via Range.
				newPartSize := baseBytes + n
				keepPartial := newPartSize >= 64*1024 && closeErr == nil
				if keepPartial && !resumed {
					if expectNonHTML && isHTMLResponse(ct, head) {
						keepPartial = false
					}
					if keepPartial && opts.ArchiveFormat != "" && validateArchiveMagic(opts.ArchiveFormat, head) != nil {
						keepPartial = false
					}
					if keepPartial && opts.ExpectBinary && validateBinaryMagic(head) != nil {
						keepPartial = false
					}
				}
				if keepPartial {
					partSize = newPartSize
				} else {
					_ = os.Remove(partPath)
					partSize = 0
				}
				isSlowErr := strings.Contains(copyErr.Error(), "transfer too slow")
				if ctx.Err() == nil && keepPartial && !isSlowErr && !sameSourceRetried && n >= 64*1024 {
					// Transient mid-stream drop on an active source: retry once via Range before switching mirrors.
					sameSourceRetried = true
					continue
				}
				if ctx.Err() == nil {
					markDownloadSourceFailed(cand)
				}
				attemptErrs = append(attemptErrs, fmt.Sprintf("%s: %s", cand.Label, shortDownloadErr(copyErr)))
				return DownloadResult{}, false, nil
			}
			if closeErr != nil {
				_ = os.Remove(partPath)
				partSize = 0
				return DownloadResult{}, false, closeErr
			}

			return finalizePart(cand, resumed, ct, head, sumHex, baseBytes+n)
		}
	}

	// Pass 1: try all candidates, preserving partial progress across Range-capable mirrors.
	for idx, cand := range candidates {
		res, ok, err := runAttempt(cand, idx, len(candidates), false)
		if err != nil {
			return DownloadResult{}, err
		}
		if ok {
			return res, nil
		}
	}

	// Pass 2: if no Range-capable mirror completed, fall back to any 200-only mirrors from byte 0.
	for idx, cand := range nonRangeFallbacks {
		res, ok, err := runAttempt(cand, idx, len(nonRangeFallbacks), true)
		if err != nil {
			return DownloadResult{}, err
		}
		if ok {
			return res, nil
		}
	}

	hintDest := opts.DestPath
	if opts.ManualDest != "" {
		hintDest = opts.ManualDest
	}
	return DownloadResult{}, formatDownloadFailure(opts.Name, opts.URL, hintDest, attemptErrs)
}

// DownloadAndExtractZipWithFallback downloads a zip archive with fallback mirrors,
// extracts targetBase, verifies its executable header, and atomically moves it to opts.DestPath.
func DownloadAndExtractZipWithFallback(ctx context.Context, opts DownloadOptions, targetBase string) (DownloadResult, error) {
	if err := os.MkdirAll(filepath.Dir(opts.DestPath), 0o755); err != nil {
		return DownloadResult{}, err
	}
	archivePath := randomTempPath(opts.DestPath) + ".zip"
	defer os.Remove(archivePath)

	archiveOpts := opts
	archiveOpts.DestPath = archivePath
	archiveOpts.ManualDest = opts.DestPath
	archiveOpts.ExpectBinary = false
	archiveOpts.ArchiveFormat = "zip"
	if archiveOpts.MinBytes <= 0 {
		archiveOpts.MinBytes = 4096
	}
	res, err := DownloadFileWithFallback(ctx, archiveOpts)
	if err != nil {
		return DownloadResult{}, err
	}

	if opts.OnProgress != nil {
		opts.OnProgress(DownloadProgress{
			Name:    opts.Name,
			Source:  res.Source,
			Percent: 100,
			Stage:   "extracting",
		})
	}

	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return DownloadResult{}, fmt.Errorf("invalid zip archive from %s: %w", res.Source, err)
	}
	defer zr.Close()

	for _, f := range zr.File {
		if strings.EqualFold(filepath.Base(f.Name), targetBase) {
			rc, err := f.Open()
			if err != nil {
				return DownloadResult{}, err
			}
			tmpPath := randomTempPath(opts.DestPath)
			out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
			if err != nil {
				_ = rc.Close()
				return DownloadResult{}, err
			}
			n, head, sumHex, copyErr := copyStreamWithProgress(func() {}, rc, out, 128*1024*1024, 0, time.Minute, nil)
			_ = out.Close()
			_ = rc.Close()
			if copyErr != nil {
				_ = os.Remove(tmpPath)
				return DownloadResult{}, copyErr
			}
			if opts.ExpectBinary {
				if err := validateBinaryMagic(head); err != nil {
					_ = os.Remove(tmpPath)
					return DownloadResult{}, err
				}
			}
			if err := os.Rename(tmpPath, opts.DestPath); err != nil {
				_ = os.Remove(tmpPath)
				return DownloadResult{}, err
			}
			if opts.ExpectBinary && runtime.GOOS != "windows" {
				_ = os.Chmod(opts.DestPath, 0o755)
			}
			if opts.ExtractCompanionDLLs {
				targetDir := filepath.Dir(f.Name)
				destDir := filepath.Dir(opts.DestPath)
				for _, sib := range zr.File {
					if sib.FileInfo().IsDir() || filepath.Dir(sib.Name) != targetDir {
						continue
					}
					sibBase := filepath.Base(sib.Name)
					if !strings.HasSuffix(strings.ToLower(sibBase), ".dll") {
						continue
					}
					src, err := sib.Open()
					if err != nil {
						continue
					}
					sibDest := filepath.Join(destDir, sibBase)
					sibTmp := randomTempPath(sibDest)
					dst, err := os.OpenFile(sibTmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
					if err != nil {
						_ = src.Close()
						continue
					}
					_, _, _, copyErr := copyStreamWithProgress(func() {}, src, dst, 64*1024*1024, 0, time.Minute, nil)
					_ = dst.Close()
					_ = src.Close()
					if copyErr != nil {
						_ = os.Remove(sibTmp)
						continue
					}
					if err := os.Rename(sibTmp, sibDest); err != nil {
						_ = os.Remove(sibTmp)
					}
				}
			}
			return DownloadResult{Source: res.Source, Bytes: n, SHA256: sumHex}, nil
		}
	}
	return DownloadResult{}, fmt.Errorf("archive missing %s", targetBase)
}

// DownloadAndExtractTarGzWithFallback downloads a .tar.gz/.tgz archive with fallback mirrors,
// extracts targetBase, verifies its executable header, and atomically moves it to opts.DestPath.
func DownloadAndExtractTarGzWithFallback(ctx context.Context, opts DownloadOptions, targetBase string) (DownloadResult, error) {
	if err := os.MkdirAll(filepath.Dir(opts.DestPath), 0o755); err != nil {
		return DownloadResult{}, err
	}
	archivePath := randomTempPath(opts.DestPath) + ".tgz"
	defer os.Remove(archivePath)

	archiveOpts := opts
	archiveOpts.DestPath = archivePath
	archiveOpts.ManualDest = opts.DestPath
	archiveOpts.ExpectBinary = false
	archiveOpts.ArchiveFormat = "gzip"
	if archiveOpts.MinBytes <= 0 {
		archiveOpts.MinBytes = 4096
	}
	res, err := DownloadFileWithFallback(ctx, archiveOpts)
	if err != nil {
		return DownloadResult{}, err
	}

	if opts.OnProgress != nil {
		opts.OnProgress(DownloadProgress{
			Name:    opts.Name,
			Source:  res.Source,
			Percent: 100,
			Stage:   "extracting",
		})
	}

	af, err := os.Open(archivePath)
	if err != nil {
		return DownloadResult{}, err
	}
	defer af.Close()

	gz, err := gzip.NewReader(af)
	if err != nil {
		return DownloadResult{}, fmt.Errorf("invalid gzip archive from %s: %w", res.Source, err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return DownloadResult{}, err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if strings.EqualFold(filepath.Base(hdr.Name), targetBase) {
			tmpPath := randomTempPath(opts.DestPath)
			out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
			if err != nil {
				return DownloadResult{}, err
			}
			n, head, sumHex, copyErr := copyStreamWithProgress(func() {}, tr, out, 128*1024*1024, 0, time.Minute, nil)
			_ = out.Close()
			if copyErr != nil {
				_ = os.Remove(tmpPath)
				return DownloadResult{}, copyErr
			}
			if opts.ExpectBinary {
				if err := validateBinaryMagic(head); err != nil {
					_ = os.Remove(tmpPath)
					return DownloadResult{}, err
				}
			}
			if err := os.Rename(tmpPath, opts.DestPath); err != nil {
				_ = os.Remove(tmpPath)
				return DownloadResult{}, err
			}
			if opts.ExpectBinary && runtime.GOOS != "windows" {
				_ = os.Chmod(opts.DestPath, 0o755)
			}
			return DownloadResult{Source: res.Source, Bytes: n, SHA256: sumHex}, nil
		}
	}
	return DownloadResult{}, fmt.Errorf("archive missing %s", targetBase)
}

// FetchBytesWithFallback fetches small text/metadata resources (such as checksums.txt)
// using parallel candidate racing with system proxy & GitHub mirror fallback so blocked direct
// GitHub connections never stall Mainland China users.
func FetchBytesWithFallback(ctx context.Context, rawURL string, maxBytes int64) ([]byte, string, error) {
	if maxBytes <= 0 {
		maxBytes = 2 * 1024 * 1024
	}
	candidates := buildGitHubDownloadCandidates(rawURL)
	if len(candidates) == 0 {
		return nil, "", formatDownloadFailure("", rawURL, "", nil)
	}

	fetchOne := func(reqCtx context.Context, cand downloadCandidate, idx, total int) ([]byte, error) {
		dialTimeout, headerTimeout := candidateTimeouts(cand, idx, total)
		client := newDownloadHTTPClientWithOptions(dialTimeout, headerTimeout, cand.BypassProxy, false)
		cCtx, cancel := context.WithTimeout(reqCtx, 15*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(cCtx, http.MethodGet, cand.URL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "local-mcp-go/"+Version)
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		var buf bytes.Buffer
		_, head, _, copyErr := copyStreamWithProgress(cancel, resp.Body, &buf, maxBytes, resp.ContentLength, 10*time.Second, nil)
		if copyErr != nil {
			return nil, copyErr
		}
		if isHTMLResponse(resp.Header.Get("Content-Type"), head) {
			return nil, fmt.Errorf("unexpected HTML response")
		}
		return buf.Bytes(), nil
	}

	// Race up to 4 top candidates in parallel (small 250ms head-start for candidate 0 if remembered).
	raceCount := len(candidates)
	if raceCount > 4 {
		raceCount = 4
	}
	type raceRes struct {
		cand downloadCandidate
		data []byte
		err  error
	}
	raceCtx, raceCancel := context.WithCancel(ctx)
	defer raceCancel()
	ch := make(chan raceRes, raceCount)
	stagger := getRememberedDownloadSource() != ""
	for i := 0; i < raceCount; i++ {
		go func(idx int, c downloadCandidate) {
			if idx > 0 && stagger {
				select {
				case <-time.After(250 * time.Millisecond):
				case <-raceCtx.Done():
					ch <- raceRes{cand: c, err: raceCtx.Err()}
					return
				}
			}
			data, err := fetchOne(raceCtx, c, idx, len(candidates))
			ch <- raceRes{cand: c, data: data, err: err}
		}(i, candidates[i])
	}

	var attemptErrs []string
	for received := 0; received < raceCount; received++ {
		r := <-ch
		if r.err == nil {
			raceCancel()
			rememberDownloadSource(r.cand)
			return r.data, r.cand.Label, nil
		}
		attemptErrs = append(attemptErrs, fmt.Sprintf("%s: %s", r.cand.Label, shortDownloadErr(r.err)))
	}

	// Sequential fallback for any remaining candidates beyond the raced top 4.
	for idx := raceCount; idx < len(candidates); idx++ {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		cand := candidates[idx]
		data, err := fetchOne(ctx, cand, idx, len(candidates))
		if err == nil {
			rememberDownloadSource(cand)
			return data, cand.Label, nil
		}
		attemptErrs = append(attemptErrs, fmt.Sprintf("%s: %s", cand.Label, shortDownloadErr(err)))
	}
	return nil, "", formatDownloadFailure("", rawURL, "", attemptErrs)
}
