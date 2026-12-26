package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func serveRangePayload(w http.ResponseWriter, r *http.Request, payload []byte) (int64, int64, bool) {
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Accept-Ranges", "bytes")
	rng := strings.TrimSpace(r.Header.Get("Range"))
	if strings.HasPrefix(rng, "bytes=") {
		spec := strings.TrimPrefix(rng, "bytes=")
		parts := strings.SplitN(spec, "-", 2)
		if len(parts) == 2 {
			start, err1 := strconv.ParseInt(parts[0], 10, 64)
			end := int64(len(payload) - 1)
			if parts[1] != "" {
				if e, err2 := strconv.ParseInt(parts[1], 10, 64); err2 == nil && e < end {
					end = e
				}
			}
			if err1 == nil && start >= 0 && start <= end && end < int64(len(payload)) {
				chunk := payload[start : end+1]
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
				w.Header().Set("Content-Length", fmt.Sprintf("%d", len(chunk)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(chunk)
				return start, end, true
			}
		}
	}
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
	return 0, int64(len(payload) - 1), false
}

func makeDeterministicBinary(size int) []byte {
	b := fakePlatformBinary(size)
	for i := 16; i < len(b); i++ {
		b[i] = byte((i*31 + i/257) & 0xff)
	}
	return b
}

func TestDefaultCNMirrorPoolAndBypassProxyFlags(t *testing.T) {
	resetRememberedDownloadSource()
	defer resetRememberedDownloadSource()
	t.Setenv("LOCALMCP_GITHUB_MIRROR", "")

	for _, m := range defaultGitHubMirrors {
		if strings.Contains(m, "ghfast.top") {
			t.Fatalf("dead ghfast.top mirror must be removed from defaultGitHubMirrors: %v", defaultGitHubMirrors)
		}
	}
	raw := "https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-windows-amd64.exe"
	cands := buildGitHubDownloadCandidates(raw)
	hasEdgeOne := false
	hasCDNOrg := false
	for _, c := range cands {
		if c.Direct && c.BypassProxy {
			t.Fatalf("direct GitHub candidate must respect system proxy (BypassProxy=false)")
		}
		if !c.Direct && !c.Custom && !c.BypassProxy {
			t.Fatalf("built-in CN mirror %s should bypass overseas proxy (BypassProxy=true)", c.Label)
		}
		if c.Label == "edgeone.gh-proxy.org" {
			hasEdgeOne = true
		}
		if c.Label == "cdn.gh-proxy.org" {
			hasCDNOrg = true
		}
	}
	if !hasEdgeOne || !hasCDNOrg {
		t.Fatalf("expected verified CN mirrors edgeone.gh-proxy.org and cdn.gh-proxy.org in candidates: %+v", cands)
	}

	// Custom user mirror preserves proxy routing (BypassProxy=false)
	t.Setenv("LOCALMCP_GITHUB_MIRROR", "https://my-corp-mirror.internal")
	custom := buildGitHubDownloadCandidates(raw)
	if !custom[0].Custom || custom[0].BypassProxy {
		t.Fatalf("custom mirror should have Custom=true and BypassProxy=false, got %+v", custom[0])
	}
}

func TestProbeCandidatesDetailedRanksByRealThroughput(t *testing.T) {
	payload := makeDeterministicBinary(128 * 1024)

	// Mirror A: fast 5ms TTFB, then trickles 64KB over ~360ms (~180 KB/s).
	slowBodySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-65535/%d", len(payload)))
		w.Header().Set("Content-Length", "65536")
		w.WriteHeader(http.StatusPartialContent)
		fl, _ := w.(http.Flusher)
		for off := 0; off < 65536; off += 8192 {
			_, _ = w.Write(payload[off : off+8192])
			if fl != nil {
				fl.Flush()
			}
			time.Sleep(45 * time.Millisecond)
		}
	}))
	defer slowBodySrv.Close()

	// Mirror B: slightly slower 35ms TTFB, then sends full 64KB instantly (~1.8 MB/s).
	fastBodySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(35 * time.Millisecond)
		serveRangePayload(w, r, payload)
	}))
	defer fastBodySrv.Close()

	cands := []downloadCandidate{
		{Label: "slow-body", URL: slowBodySrv.URL + "/bin", BypassProxy: true},
		{Label: "fast-body", URL: fastBodySrv.URL + "/bin", BypassProxy: true},
	}
	ordered, info := probeCandidatesDetailed(context.Background(), cands, true, "", true)
	if len(ordered) < 2 || ordered[0].Label != "fast-body" {
		t.Fatalf("expected fast-body ranked first over fast-TTFB/slow-body mirror, got %+v info=%+v", ordered, info)
	}
	if info[fastBodySrv.URL+"/bin"].TotalBytes != int64(len(payload)) {
		t.Fatalf("expected TotalBytes=%d from probe, got %+v", len(payload), info[fastBodySrv.URL+"/bin"])
	}
}

func TestParallelMultiMirrorStripingAndWorkStealing(t *testing.T) {
	resetRememberedDownloadSource()
	defer resetRememberedDownloadSource()

	payload := makeDeterministicBinary(2 * 1024 * 1024) // 2 MiB
	sum := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sum[:])

	var m1Hits, m2Hits, m3Hits atomic.Int32

	mirror1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m1Hits.Add(1)
		time.Sleep(25 * time.Millisecond)
		serveRangePayload(w, r, payload)
	}))
	defer mirror1.Close()

	mirror2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m2Hits.Add(1)
		time.Sleep(30 * time.Millisecond)
		serveRangePayload(w, r, payload)
	}))
	defer mirror2.Close()

	// Mirror 3 fails every non-probe odd request with 429 to exercise work-stealing & backoff.
	mirror3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := m3Hits.Add(1)
		if n > 1 && n%2 == 0 {
			http.Error(w, "rate limited", http.StatusTooManyRequests)
			return
		}
		serveRangePayload(w, r, payload)
	}))
	defer mirror3.Close()

	t.Setenv("LOCALMCP_GITHUB_MIRROR", mirror1.URL+","+mirror2.URL+","+mirror3.URL)
	dest := filepath.Join(t.TempDir(), "parallel-multi"+exeExt())
	res, err := DownloadFileWithFallback(context.Background(), DownloadOptions{
		Name:             "parallel-multi",
		URL:              "https://github.com/example/repo/releases/latest/download/tool.bin",
		DestPath:         dest,
		ExpectBinary:     true,
		MaxConcurrency:   4,
		ParallelMinBytes: 512 * 1024,
	})
	if err != nil {
		t.Fatalf("parallel multi-mirror download failed: %v", err)
	}
	if res.Bytes != int64(len(payload)) || res.SHA256 != wantSHA {
		t.Fatalf("checksum/size mismatch: got bytes=%d sha=%s want=%d/%s", res.Bytes, res.SHA256, len(payload), wantSHA)
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("final file content mismatch: err=%v", err)
	}
	usedMirrors := 0
	if m1Hits.Load() > 1 {
		usedMirrors++
	}
	if m2Hits.Load() > 1 {
		usedMirrors++
	}
	if m3Hits.Load() > 1 {
		usedMirrors++
	}
	if usedMirrors < 2 {
		t.Fatalf("expected multi-mirror striping across >=2 mirrors, got hits m1=%d m2=%d m3=%d", m1Hits.Load(), m2Hits.Load(), m3Hits.Load())
	}
}

func TestParallelTailHedgingBeatsStraggler(t *testing.T) {
	resetRememberedDownloadSource()
	defer resetRememberedDownloadSource()

	payload := makeDeterministicBinary(1024 * 1024) // 1 MiB -> 4 x 256 KiB chunks
	sum := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sum[:])

	// Mirror 1 stalls for 4 seconds on the final chunk (>= 768 KiB).
	stragglerMirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.Header.Get("Range"), "bytes=786432-") {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(4 * time.Second):
			}
		}
		serveRangePayload(w, r, payload)
	}))
	defer stragglerMirror.Close()

	// Mirror 2 is slightly slower on probe so mirror1 starts, but responds fast on every chunk.
	fastBackup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(15 * time.Millisecond)
		serveRangePayload(w, r, payload)
	}))
	defer fastBackup.Close()

	t.Setenv("LOCALMCP_GITHUB_MIRROR", stragglerMirror.URL+","+fastBackup.URL)
	dest := filepath.Join(t.TempDir(), "hedged"+exeExt())
	started := time.Now()
	res, err := DownloadFileWithFallback(context.Background(), DownloadOptions{
		Name:             "hedged",
		URL:              "https://github.com/example/repo/releases/latest/download/tool.bin",
		DestPath:         dest,
		ExpectBinary:     true,
		MaxConcurrency:   4,
		ParallelMinBytes: 512 * 1024,
		StallTimeout:     1200 * time.Millisecond,
	})
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("hedged parallel download failed: %v", err)
	}
	if res.SHA256 != wantSHA {
		t.Fatalf("SHA256 mismatch: got %s want %s", res.SHA256, wantSHA)
	}
	if elapsed > 2800*time.Millisecond {
		t.Fatalf("expected tail hedging to beat 4s straggler quickly, took %v", elapsed)
	}
}

func TestParallelCrossMirrorSizeMismatchRejected(t *testing.T) {
	resetRememberedDownloadSource()
	defer resetRememberedDownloadSource()

	realPayload := makeDeterministicBinary(1024 * 1024)
	stalePayload := makeDeterministicBinary(768 * 1024)
	sum := sha256.Sum256(realPayload)
	wantSHA := hex.EncodeToString(sum[:])

	staleSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveRangePayload(w, r, stalePayload)
	}))
	defer staleSrv.Close()

	realSrv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveRangePayload(w, r, realPayload)
	}))
	defer realSrv1.Close()

	realSrv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveRangePayload(w, r, realPayload)
	}))
	defer realSrv2.Close()

	t.Setenv("LOCALMCP_GITHUB_MIRROR", staleSrv.URL+","+realSrv1.URL+","+realSrv2.URL)
	dest := filepath.Join(t.TempDir(), "consensus"+exeExt())
	res, err := DownloadFileWithFallback(context.Background(), DownloadOptions{
		Name:             "consensus",
		URL:              "https://github.com/example/repo/releases/latest/download/tool.bin",
		DestPath:         dest,
		ExpectBinary:     true,
		MaxConcurrency:   4,
		ParallelMinBytes: 512 * 1024,
	})
	if err != nil {
		t.Fatalf("consensus parallel download failed: %v", err)
	}
	if res.Bytes != int64(len(realPayload)) || res.SHA256 != wantSHA {
		t.Fatalf("expected consensus 1 MiB payload, got bytes=%d sha=%s", res.Bytes, res.SHA256)
	}
}

func TestParallelPersistentChunkResumeAcrossCalls(t *testing.T) {
	resetRememberedDownloadSource()
	defer resetRememberedDownloadSource()

	payload := makeDeterministicBinary(1024 * 1024) // 1 MiB -> 4 chunks of 256 KiB
	sum := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sum[:])

	dir := t.TempDir()
	dest := filepath.Join(dir, "resume-chunks"+exeExt())
	partPath := filepath.Join(dir, ".resume-chunks.part")

	ctx1, cancel1 := context.WithCancel(context.Background())
	var servedChunks atomic.Int32
	srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rng := r.Header.Get("Range")
		if rng == "bytes=0-65535" {
			serveRangePayload(w, r, payload)
			return
		}
		// Let first 2 chunks finish, then block & cancel context on remaining chunks.
		if strings.HasPrefix(rng, "bytes=0-") || strings.HasPrefix(rng, "bytes=262144-") {
			serveRangePayload(w, r, payload)
			if servedChunks.Add(1) >= 2 {
				time.AfterFunc(80*time.Millisecond, cancel1)
			}
			return
		}
		<-r.Context().Done()
	}))
	defer srv1.Close()

	_, err := DownloadFileWithFallback(ctx1, DownloadOptions{
		Name:             "resume-chunks",
		URL:              srv1.URL + "/tool.bin",
		DestPath:         dest,
		PartPath:         partPath,
		ExpectBinary:     true,
		MaxConcurrency:   4,
		ParallelMinBytes: 512 * 1024,
	})
	if err == nil {
		t.Fatalf("expected cancelled run 1 to return error")
	}
	if _, statErr := os.Stat(partPath + ".chunks.json"); statErr != nil {
		t.Fatalf("expected persistent chunk metadata file on disk after interruption: %v", statErr)
	}

	// Run 2: track which chunks are requested — completed chunks (0 and 262144) must NOT be re-requested!
	var mu sync.Mutex
	requestedRanges := make([]string, 0)
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rng := r.Header.Get("Range")
		if rng != "bytes=0-65535" {
			mu.Lock()
			requestedRanges = append(requestedRanges, rng)
			mu.Unlock()
		}
		serveRangePayload(w, r, payload)
	}))
	defer srv2.Close()

	// Point resume URL to same URL string via mirror override so chunk metadata URL matches!
	// Recreate metadata with srv2 URL to simulate resuming same download URL on a new mirror.
	metaBytes, err := os.ReadFile(partPath + ".chunks.json")
	if err != nil {
		t.Fatal(err)
	}
	updatedMeta := strings.ReplaceAll(string(metaBytes), srv1.URL, srv2.URL)
	if err := os.WriteFile(partPath+".chunks.json", []byte(updatedMeta), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := DownloadFileWithFallback(context.Background(), DownloadOptions{
		Name:             "resume-chunks",
		URL:              srv2.URL + "/tool.bin",
		DestPath:         dest,
		PartPath:         partPath,
		ExpectBinary:     true,
		MaxConcurrency:   4,
		ParallelMinBytes: 512 * 1024,
	})
	if err != nil {
		t.Fatalf("run 2 chunk resume failed: %v", err)
	}
	if res.Bytes != int64(len(payload)) || res.SHA256 != wantSHA {
		t.Fatalf("resumed file mismatch: bytes=%d sha=%s want=%d/%s", res.Bytes, res.SHA256, len(payload), wantSHA)
	}
	if _, err := os.Stat(partPath + ".chunks.json"); !os.IsNotExist(err) {
		t.Fatalf("expected .chunks.json to be cleaned up after completion")
	}
	if len(requestedRanges) >= 4 {
		t.Fatalf("expected resumed run to skip already-completed chunks (<4 ranges), got %v", requestedRanges)
	}
}

func TestFetchBytesAndRedirectRacePastBlockedMirror(t *testing.T) {
	resetRememberedDownloadSource()
	defer resetRememberedDownloadSource()

	hangingSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer hangingSrv.Close()

	fastChecksumSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "releases/latest") {
			w.Header().Set("Location", "https://github.com/x500x/local-mcp-go/releases/tag/v9.9.9")
			w.WriteHeader(http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa  localmcp.exe\n"))
	}))
	defer fastChecksumSrv.Close()

	t.Setenv("LOCALMCP_GITHUB_MIRROR", hangingSrv.URL+","+fastChecksumSrv.URL)

	// 1. FetchBytesWithFallback races past hanging mirror #1
	t0 := time.Now()
	data, _, err := FetchBytesWithFallback(context.Background(), "https://github.com/x500x/local-mcp-go/releases/download/v9.9.9/checksums.txt", 64*1024)
	if err != nil || !strings.Contains(string(data), "localmcp.exe") {
		t.Fatalf("FetchBytesWithFallback failed: err=%v data=%q", err, string(data))
	}
	if time.Since(t0) > 2*time.Second {
		t.Fatalf("FetchBytesWithFallback waited too long on hanging mirror: %v", time.Since(t0))
	}

	// 2. fetchGithubLatestReleaseViaRedirect races past hanging mirror #1
	resetRememberedDownloadSource()
	t1 := time.Now()
	rel, err := fetchGithubLatestReleaseViaRedirect(context.Background(), "x500x/local-mcp-go")
	if err != nil || rel.TagName != "v9.9.9" {
		t.Fatalf("fetchGithubLatestReleaseViaRedirect failed: err=%v rel=%+v", err, rel)
	}
	if time.Since(t1) > 2*time.Second {
		t.Fatalf("fetchGithubLatestReleaseViaRedirect waited too long on hanging mirror: %v", time.Since(t1))
	}
}
