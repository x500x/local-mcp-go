package core

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultParallelMinBytes   = 1024 * 1024 // 1 MiB
	defaultDownloadWorkers    = 6
	maxDownloadWorkers        = 12
	chunkProgressReportPeriod = 150 * time.Millisecond
)

type chunkResumeState struct {
	URL            string `json:"url"`
	TotalBytes     int64  `json:"totalBytes"`
	ChunkSize      int64  `json:"chunkSize"`
	CompletedIndex []int  `json:"completedIndex"`
}

func resolveDownloadConcurrency(opts DownloadOptions) int {
	if opts.DisableParallel {
		return 1
	}
	n := opts.MaxConcurrency
	if n <= 0 {
		if raw := strings.TrimSpace(os.Getenv("LOCALMCP_DOWNLOAD_CONCURRENCY")); raw != "" {
			if parsed, err := strconv.Atoi(raw); err == nil {
				n = parsed
			}
		}
	}
	if n <= 0 {
		n = defaultDownloadWorkers
	}
	if n > maxDownloadWorkers {
		n = maxDownloadWorkers
	}
	return n
}

func chooseParallelChunkSize(totalBytes int64, concurrency int) int64 {
	var sz int64
	switch {
	case totalBytes >= 24*1024*1024:
		sz = 2 * 1024 * 1024
	case totalBytes >= 6*1024*1024:
		sz = 1 * 1024 * 1024
	default:
		sz = 512 * 1024
	}
	if concurrency < 2 {
		concurrency = 2
	}
	// Ensure at least min(concurrency, 4) chunks for smaller files (e.g. 1-2 MiB or test fixtures).
	targetChunks := int64(concurrency)
	if targetChunks > 4 {
		targetChunks = 4
	}
	if totalBytes/sz < targetChunks {
		sz = totalBytes / targetChunks
		const align = 4 * 1024
		if sz > align {
			sz = (sz / align) * align
		}
		if sz < 16*1024 {
			sz = 16 * 1024
		}
	}
	return sz
}

func parseContentRangeExact(header string, expectedStart, expectedEnd, expectedTotal int64) (int64, bool) {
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
	start, err1 := strconv.ParseInt(rangePart[:dash], 10, 64)
	end, err2 := strconv.ParseInt(rangePart[dash+1:], 10, 64)
	if err1 != nil || err2 != nil || start != expectedStart || end != expectedEnd {
		return 0, false
	}
	if totalPart == "*" {
		return expectedTotal, expectedTotal > 0
	}
	total, err := strconv.ParseInt(totalPart, 10, 64)
	if err != nil || total <= end {
		return 0, false
	}
	if expectedTotal > 0 && total != expectedTotal {
		return 0, false
	}
	return total, true
}

func loadChunkResumeState(metaPath, rawURL string, totalBytes, chunkSize int64, partPath string) map[int]bool {
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		return nil
	}
	var st chunkResumeState
	if json.Unmarshal(raw, &st) != nil {
		_ = os.Remove(metaPath)
		return nil
	}
	if st.URL != rawURL || st.TotalBytes != totalBytes || st.ChunkSize != chunkSize || len(st.CompletedIndex) == 0 {
		_ = os.Remove(metaPath)
		return nil
	}
	info, err := os.Stat(partPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() != totalBytes {
		_ = os.Remove(metaPath)
		return nil
	}
	done := make(map[int]bool, len(st.CompletedIndex))
	maxChunks := int((totalBytes + chunkSize - 1) / chunkSize)
	for _, idx := range st.CompletedIndex {
		if idx >= 0 && idx < maxChunks {
			done[idx] = true
		}
	}
	return done
}

func saveChunkResumeState(metaPath, rawURL string, totalBytes, chunkSize int64, completed map[int]bool) {
	if metaPath == "" {
		return
	}
	indices := make([]int, 0, len(completed))
	for idx := range completed {
		indices = append(indices, idx)
	}
	sort.Ints(indices)
	b, err := json.Marshal(chunkResumeState{
		URL:            rawURL,
		TotalBytes:     totalBytes,
		ChunkSize:      chunkSize,
		CompletedIndex: indices,
	})
	if err != nil {
		return
	}
	tmp := metaPath + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, metaPath)
	}
}

type parallelMirrorSlot struct {
	cand             downloadCandidate
	key              string
	inFlight         int
	maxInFlight      int
	ewmaSpeed        float64 // bytes/sec
	bytesCompleted   int64
	chunksCompleted  int
	consecutiveFails int
	cooldownUntil    time.Time
	dead             bool
	rangeVerified    bool
}

type parallelChunk struct {
	index        int
	start        int64
	end          int64 // inclusive
	done         bool
	inFlight     int
	startedAt    time.Time
	primaryKey   string
	cancelFuncs  []context.CancelFunc
	attempts     int
	failedKeys   map[string]int
}

// downloadParallelMultiRange downloads a Range-capable file using multiple concurrent HTTP Range
// workers striped across the fastest healthy mirrors, with dynamic work-stealing, per-mirror
// adaptive backoff, straggler tail hedging, and optional persistent chunk resume.
// Returns (sourceLabel, ok, fatalErr). If ok is false and fatalErr is nil, the caller should
// seamlessly fall back to the sequential resumable downloader.
func downloadParallelMultiRange(
	ctx context.Context,
	opts DownloadOptions,
	candidates []downloadCandidate,
	probed map[string]probedCandidateInfo,
	totalBytes int64,
	partPath string,
	persistentPart bool,
	expectNonHTML bool,
) (string, bool, error) {
	concurrency := resolveDownloadConcurrency(opts)
	if concurrency < 2 || totalBytes <= 0 {
		return "", false, nil
	}

	// Build mirror slots from Range-verified candidates first, plus untested healthy standbys.
	slots := make([]*parallelMirrorSlot, 0, len(candidates))
	verifiedCount := 0
	var topSpeed float64
	for _, c := range candidates {
		info, hasProbe := probed[c.URL]
		if hasProbe && !info.RangeOK {
			continue
		}
		if hasProbe && info.TotalBytes > 0 && info.TotalBytes != totalBytes {
			continue
		}
		slot := &parallelMirrorSlot{
			cand:          c,
			key:           candidateSourceKey(c),
			maxInFlight:   2,
			rangeVerified: hasProbe && info.RangeOK,
		}
		if hasProbe && info.SpeedBytesPerSec > 0 {
			slot.ewmaSpeed = info.SpeedBytesPerSec
			if info.SpeedBytesPerSec > topSpeed {
				topSpeed = info.SpeedBytesPerSec
			}
		} else if !hasProbe {
			slot.ewmaSpeed = 64 * 1024 // neutral standby estimate
		}
		if slot.rangeVerified {
			verifiedCount++
		}
		slots = append(slots, slot)
	}
	if len(slots) == 0 || verifiedCount == 0 {
		return "", false, nil
	}

	// Tune per-mirror concurrency:
	// - Single mirror (or one ultra-fast proxy/CDN >= 1.5 MB/s): let top mirror run up to `concurrency` streams.
	// - Multiple throttled Mainland China mirrors: stripe 2 connections per mirror across all healthy mirrors!
	if len(slots) == 1 || (topSpeed >= 1536*1024 && verifiedCount == 1) {
		slots[0].maxInFlight = concurrency
	} else if topSpeed >= 1536*1024 {
		slots[0].maxInFlight = max(2, concurrency-2)
		for i := 1; i < len(slots); i++ {
			slots[i].maxInFlight = 2
		}
	} else {
		perMirror := 2
		if len(slots) == 2 && concurrency >= 4 {
			perMirror = concurrency / 2
		}
		for _, sl := range slots {
			sl.maxInFlight = perMirror
		}
	}

	chunkSize := chooseParallelChunkSize(totalBytes, concurrency)
	numChunks := int((totalBytes + chunkSize - 1) / chunkSize)
	if numChunks < 2 {
		return "", false, nil
	}
	if concurrency > numChunks {
		concurrency = numChunks
	}

	metaPath := ""
	if persistentPart {
		metaPath = partPath + ".chunks.json"
	}

	// Open/create partPath with exact totalBytes size; reuse completed chunks if persistent resume matches.
	var resumedChunks map[int]bool
	if persistentPart {
		resumedChunks = loadChunkResumeState(metaPath, opts.URL, totalBytes, chunkSize, partPath)
	}
	var partFile *os.File
	var err error
	if len(resumedChunks) > 0 {
		partFile, err = os.OpenFile(partPath, os.O_RDWR, 0o755)
		if err != nil {
			resumedChunks = nil
		}
	}
	if partFile == nil {
		partFile, err = os.OpenFile(partPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o755)
		if err != nil {
			return "", false, err
		}
		if err := partFile.Truncate(totalBytes); err != nil {
			_ = partFile.Close()
			return "", false, err
		}
	}
	defer func() {
		if partFile != nil {
			_ = partFile.Close()
		}
	}()

	chunks := make([]*parallelChunk, numChunks)
	completedMap := make(map[int]bool, numChunks)
	var resumedBytes int64
	var completedBytes atomic.Int64
	var inFlightBytes atomic.Int64
	pendingQueue := make([]int, 0, numChunks)

	for i := 0; i < numChunks; i++ {
		start := int64(i) * chunkSize
		end := start + chunkSize - 1
		if end >= totalBytes {
			end = totalBytes - 1
		}
		ch := &parallelChunk{
			index:      i,
			start:      start,
			end:        end,
			failedKeys: make(map[string]int),
		}
		if resumedChunks[i] {
			ch.done = true
			completedMap[i] = true
			sz := end - start + 1
			resumedBytes += sz
			completedBytes.Add(sz)
		} else {
			pendingQueue = append(pendingQueue, i)
		}
		chunks[i] = ch
	}

	// If every single chunk was already resumed on disk, we are done!
	if len(pendingQueue) == 0 {
		_ = partFile.Close()
		partFile = nil
		if metaPath != "" {
			_ = os.Remove(metaPath)
		}
		return slots[0].cand.Label, true, nil
	}

	pCtx, pCancel := context.WithCancel(ctx)
	defer pCancel()

	var (
		mu             sync.Mutex
		cond           = sync.NewCond(&mu)
		remainingCount = len(pendingQueue)
		aborted        bool
		fatalErr       error
		chunkDurations []time.Duration
		startTime      = time.Now()
		lastReportMu   sync.Mutex
		lastReportAt   time.Time
	)

	// Shared pooled clients (one direct for CN mirrors, one proxy-aware for direct/custom).
	dialTimeout := 8 * time.Second
	headerTimeout := 12 * time.Second
	chunkStall := opts.StallTimeout
	if chunkStall <= 0 {
		chunkStall = 12 * time.Second
	}
	if chunkStall < 200*time.Millisecond {
		chunkStall = 200 * time.Millisecond
	}
	directClient := newDownloadHTTPClientWithOptions(dialTimeout, headerTimeout, true, true)
	proxyClient := newDownloadHTTPClientWithOptions(dialTimeout, headerTimeout, false, true)

	activeSourceSummaryLocked := func() string {
		active := make([]*parallelMirrorSlot, 0, len(slots))
		for _, sl := range slots {
			if sl.bytesCompleted > 0 || sl.inFlight > 0 {
				active = append(active, sl)
			}
		}
		if len(active) == 0 {
			return slots[0].cand.Label
		}
		sort.Slice(active, func(i, j int) bool {
			if active[i].bytesCompleted != active[j].bytesCompleted {
				return active[i].bytesCompleted > active[j].bytesCompleted
			}
			return active[i].ewmaSpeed > active[j].ewmaSpeed
		})
		if len(active) == 1 {
			if concurrency > 1 {
				return fmt.Sprintf("%s x%d", active[0].cand.Label, concurrency)
			}
			return active[0].cand.Label
		}
		return fmt.Sprintf("%s +%d", active[0].cand.Label, len(active)-1)
	}

	reportProgress := func(force bool) {
		if opts.OnProgress == nil {
			return
		}
		lastReportMu.Lock()
		if !force && !lastReportAt.IsZero() && time.Since(lastReportAt) < chunkProgressReportPeriod {
			lastReportMu.Unlock()
			return
		}
		lastReportAt = time.Now()
		lastReportMu.Unlock()

		dl := completedBytes.Load() + inFlightBytes.Load()
		if dl > totalBytes {
			dl = totalBytes
		}
		netDl := dl - resumedBytes
		if netDl < 0 {
			netDl = 0
		}
		elapsed := time.Since(startTime).Seconds()
		var speed int64
		if elapsed > 0.05 {
			speed = int64(float64(netDl) / elapsed)
		}
		pct := int((dl * 100) / totalBytes)
		if pct > 100 {
			pct = 100
		}
		var eta int
		if speed > 0 && dl < totalBytes {
			eta = int((totalBytes - dl) / speed)
			if eta < 1 {
				eta = 1
			}
		}
		mu.Lock()
		src := activeSourceSummaryLocked()
		mu.Unlock()

		opts.OnProgress(DownloadProgress{
			Name:             opts.Name,
			Source:           src,
			Attempt:          1,
			TotalAttempts:    len(candidates),
			DownloadedBytes:  dl,
			ResumedBytes:     resumedBytes,
			TotalBytes:       totalBytes,
			Percent:          pct,
			SpeedBytesPerSec: speed,
			ETASeconds:       eta,
			Stage:            "downloading",
		})
	}

	medianDurationLocked := func() time.Duration {
		if len(chunkDurations) == 0 {
			return 3 * time.Second
		}
		cp := append([]time.Duration(nil), chunkDurations...)
		sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
		return cp[len(cp)/2]
	}

	pickMirrorLocked := func(excludeKey string, failed map[string]int) *parallelMirrorSlot {
		now := time.Now()
		var best *parallelMirrorSlot
		bestScore := -1.0
		for _, sl := range slots {
			if sl.dead || (excludeKey != "" && sl.key == excludeKey) {
				continue
			}
			if !sl.cooldownUntil.IsZero() && now.Before(sl.cooldownUntil) {
				continue
			}
			if sl.inFlight >= sl.maxInFlight {
				continue
			}
			// Avoid hammering a mirror that already failed this exact chunk twice.
			if failed[sl.key] >= 2 {
				continue
			}
			spd := sl.ewmaSpeed
			if spd <= 0 {
				spd = 64 * 1024
			}
			// Score balances speed with current load so idle fast mirrors are picked first.
			score := spd / float64(sl.inFlight+1)
			if sl.rangeVerified {
				score *= 1.25
			}
			if failed[sl.key] > 0 {
				score *= 0.3
			}
			if score > bestScore {
				bestScore = score
				best = sl
			}
		}
		return best
	}

	hasAnyAliveMirrorLocked := func() bool {
		for _, sl := range slots {
			if !sl.dead {
				return true
			}
		}
		return false
	}

	maxAttemptsPerChunk := max(6, len(slots)*3)

	// Wake waiters periodically so straggler hedging & cooldown expirations don't sleep forever.
	tickerDone := make(chan struct{})
	go func() {
		tk := time.NewTicker(250 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-tickerDone:
				return
			case <-pCtx.Done():
				mu.Lock()
				cond.Broadcast()
				mu.Unlock()
				return
			case <-tk.C:
				mu.Lock()
				cond.Broadcast()
				mu.Unlock()
			}
		}
	}()

	var wg sync.WaitGroup
	for w := 0; w < concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				var target *parallelChunk
				var slot *parallelMirrorSlot
				hedged := false

				for {
					if pCtx.Err() != nil || aborted || remainingCount == 0 {
						mu.Unlock()
						return
					}
					if !hasAnyAliveMirrorLocked() {
						aborted = true
						pCancel()
						cond.Broadcast()
						mu.Unlock()
						return
					}

					// 1. Try normal pending chunk first.
					if len(pendingQueue) > 0 {
						idx := pendingQueue[0]
						ch := chunks[idx]
						if ch.done {
							pendingQueue = pendingQueue[1:]
							continue
						}
						if ch.attempts >= maxAttemptsPerChunk {
							aborted = true
							pCancel()
							cond.Broadcast()
							mu.Unlock()
							return
						}
						sl := pickMirrorLocked("", ch.failedKeys)
						if sl != nil {
							pendingQueue = pendingQueue[1:]
							target = ch
							slot = sl
							ch.inFlight++
							ch.attempts++
							if ch.inFlight == 1 {
								ch.startedAt = time.Now()
								ch.primaryKey = sl.key
							}
							sl.inFlight++
							break
						}
					} else {
						// 2. Tail straggler hedging: duplicate slow single-inFlight tail chunks onto another mirror.
						hedgeAfter := 2 * medianDurationLocked()
						minHedge := 2500 * time.Millisecond
						if chunkStall < 2*time.Second {
							minHedge = max(150*time.Millisecond, chunkStall/3)
						}
						if hedgeAfter < minHedge {
							hedgeAfter = minHedge
						}
						now := time.Now()
						var straggler *parallelChunk
						for _, ch := range chunks {
							if !ch.done && ch.inFlight == 1 && !ch.startedAt.IsZero() && now.Sub(ch.startedAt) >= hedgeAfter {
								if straggler == nil || ch.startedAt.Before(straggler.startedAt) {
									straggler = ch
								}
							}
						}
						if straggler != nil {
							sl := pickMirrorLocked(straggler.primaryKey, straggler.failedKeys)
							if sl != nil {
								target = straggler
								slot = sl
								hedged = true
								straggler.inFlight++
								straggler.attempts++
								sl.inFlight++
								break
							}
						}
					}

					cond.Wait()
				}

				chunkCtx, chunkCancel := context.WithCancel(pCtx)
				target.cancelFuncs = append(target.cancelFuncs, chunkCancel)
				mu.Unlock()

				expectedLen := int(target.end - target.start + 1)
				client := proxyClient
				if slot.cand.BypassProxy {
					client = directClient
				}

				chunkStart := time.Now()
				data, statusCode, isRateLimited, isNoRange, fetchErr := fetchSingleRangeChunk(
					chunkCtx,
					chunkCancel,
					client,
					slot.cand.URL,
					target.start,
					target.end,
					totalBytes,
					chunkStall,
					expectNonHTML,
					func(delta int64) {
						inFlightBytes.Add(delta)
						reportProgress(false)
					},
				)
				// Roll back our temporary in-flight delta before committing or requeuing.
				// (fetchSingleRangeChunk reports exact bytes read; subtract them now.)
				if len(data) > 0 {
					inFlightBytes.Add(-int64(len(data)))
				}
				chunkCancel()

				// Validate chunk 0 magic bytes before committing.
				if fetchErr == nil && target.index == 0 {
					if opts.ArchiveFormat != "" {
						if err := validateArchiveMagic(opts.ArchiveFormat, data); err != nil {
							fetchErr = err
						}
					}
					if fetchErr == nil && opts.ExpectBinary {
						if err := validateBinaryMagic(data); err != nil {
							fetchErr = err
						}
					}
				}

				mu.Lock()
				slot.inFlight--
				target.inFlight--

				if fetchErr == nil && len(data) == expectedLen && !target.done {
					// Commit chunk to exact file offset!
					if _, werr := partFile.WriteAt(data, target.start); werr != nil {
						fatalErr = werr
						aborted = true
						pCancel()
						cond.Broadcast()
						mu.Unlock()
						return
					}
					target.done = true
					remainingCount--
					completedMap[target.index] = true
					completedBytes.Add(int64(expectedLen))

					// Cancel any other hedged goroutine still downloading this chunk.
					for _, cf := range target.cancelFuncs {
						cf()
					}
					target.cancelFuncs = nil

					dur := time.Since(chunkStart)
					if dur < time.Millisecond {
						dur = time.Millisecond
					}
					chunkDurations = append(chunkDurations, dur)
					spd := float64(expectedLen) / dur.Seconds()
					if slot.ewmaSpeed <= 0 {
						slot.ewmaSpeed = spd
					} else {
						slot.ewmaSpeed = slot.ewmaSpeed*0.6 + spd*0.4
					}
					slot.bytesCompleted += int64(expectedLen)
					slot.chunksCompleted++
					slot.consecutiveFails = 0
					slot.rangeVerified = true

					if metaPath != "" && (remainingCount == 0 || len(completedMap)%2 == 0) {
						saveChunkResumeState(metaPath, opts.URL, totalBytes, chunkSize, completedMap)
					}
					cond.Broadcast()
					mu.Unlock()
					reportProgress(remainingCount == 0)
					continue
				}

				// If chunk already completed by a faster hedged worker, ignore cancellation error cleanly.
				if target.done {
					cond.Broadcast()
					mu.Unlock()
					continue
				}

				// Chunk failed: update mirror health & return chunk to pending if no other worker is running it.
				if pCtx.Err() == nil {
					target.failedKeys[slot.key]++
					slot.consecutiveFails++
					if isNoRange {
						slot.dead = true
					} else if isRateLimited || statusCode == http.StatusTooManyRequests {
						if slot.maxInFlight > 1 {
							slot.maxInFlight--
						}
						slot.cooldownUntil = time.Now().Add(6 * time.Second)
					} else if statusCode >= 400 && statusCode < 500 && statusCode != http.StatusRequestTimeout {
						slot.dead = true
						markDownloadSourceFailed(slot.cand)
					} else if slot.consecutiveFails >= 3 {
						slot.dead = true
						markDownloadSourceFailed(slot.cand)
					} else {
						slot.cooldownUntil = time.Now().Add(4 * time.Second)
					}

					if !hedged && target.inFlight == 0 && !target.done {
						// Put failed chunk back at the front so it's retried promptly on another mirror.
						pendingQueue = append([]int{target.index}, pendingQueue...)
					} else if hedged && target.inFlight == 0 && !target.done {
						pendingQueue = append([]int{target.index}, pendingQueue...)
					}
				}
				cond.Broadcast()
				mu.Unlock()
			}
		}()
	}

	wg.Wait()
	close(tickerDone)

	if fatalErr != nil {
		return "", false, fatalErr
	}
	if ctx.Err() != nil {
		return "", false, ctx.Err()
	}
	if aborted || remainingCount > 0 {
		// Keep persistent chunk state on disk so a retry resumes cleanly; remove non-persistent part.
		if metaPath != "" && len(completedMap) > 0 {
			saveChunkResumeState(metaPath, opts.URL, totalBytes, chunkSize, completedMap)
		}
		return "", false, nil
	}

	if err := partFile.Close(); err != nil {
		partFile = nil
		return "", false, err
	}
	partFile = nil
	if metaPath != "" {
		_ = os.Remove(metaPath)
	}

	// Remember top-performing mirrors for subsequent downloads in this session!
	sort.Slice(slots, func(i, j int) bool {
		if slots[i].bytesCompleted != slots[j].bytesCompleted {
			return slots[i].bytesCompleted > slots[j].bytesCompleted
		}
		return slots[i].ewmaSpeed > slots[j].ewmaSpeed
	})
	topActive := make([]downloadCandidate, 0, len(slots))
	for _, sl := range slots {
		if sl.bytesCompleted > 0 {
			topActive = append(topActive, sl.cand)
		}
	}
	if len(topActive) > 0 {
		rememberDownloadSources(topActive)
	}
	return activeSourceSummaryLocked(), true, nil
}

func fetchSingleRangeChunk(
	ctx context.Context,
	cancel context.CancelFunc,
	client *http.Client,
	rawURL string,
	start, end, expectedTotal int64,
	stallTimeout time.Duration,
	expectNonHTML bool,
	onDelta func(int64),
) (data []byte, statusCode int, rateLimited bool, noRange bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, false, false, err
	}
	req.Header.Set("User-Agent", "local-mcp-go/"+Version)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))

	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, false, false, err
	}
	defer resp.Body.Close()

	statusCode = resp.StatusCode
	if statusCode == http.StatusTooManyRequests {
		return nil, statusCode, true, false, fmt.Errorf("HTTP 429")
	}
	if statusCode == http.StatusOK {
		return nil, statusCode, false, true, fmt.Errorf("mirror ignored Range (HTTP 200)")
	}
	if statusCode != http.StatusPartialContent {
		return nil, statusCode, false, false, fmt.Errorf("HTTP %d", statusCode)
	}
	if expectNonHTML && isHTMLResponse(resp.Header.Get("Content-Type"), nil) {
		return nil, statusCode, false, false, fmt.Errorf("unexpected HTML response")
	}
	if _, ok := parseContentRangeExact(resp.Header.Get("Content-Range"), start, end, expectedTotal); !ok {
		return nil, statusCode, false, true, fmt.Errorf("Content-Range mismatch (%q)", resp.Header.Get("Content-Range"))
	}

	expectedLen := int(end - start + 1)
	buf := make([]byte, 0, expectedLen)
	tmp := make([]byte, 64*1024)
	stallTimer := time.AfterFunc(stallTimeout, cancel)
	defer stallTimer.Stop()

	for len(buf) < expectedLen {
		stallTimer.Reset(stallTimeout)
		need := expectedLen - len(buf)
		readSlice := tmp
		if need < len(readSlice) {
			readSlice = readSlice[:need]
		}
		n, rerr := resp.Body.Read(readSlice)
		if n > 0 {
			buf = append(buf, readSlice[:n]...)
			if onDelta != nil {
				onDelta(int64(n))
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return buf, statusCode, false, false, rerr
		}
	}
	if len(buf) != expectedLen {
		return buf, statusCode, false, false, fmt.Errorf("short chunk read (%d/%d bytes)", len(buf), expectedLen)
	}
	if expectNonHTML && isHTMLResponse(resp.Header.Get("Content-Type"), buf[:min(len(buf), 512)]) {
		return buf, statusCode, false, false, fmt.Errorf("HTML payload in chunk")
	}
	return buf, statusCode, false, false, nil
}
