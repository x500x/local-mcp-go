package core

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	ephemeralMediaMaxItems      = 32
	ephemeralMediaMaxTotalBytes = 64 * 1024 * 1024
	ephemeralMediaTTL           = 10 * time.Minute
	ephemeralMediaMaxDownloads  = 12

	// TextOnlyMediaBridgeHint guides text-only MCP bridges (such as cloud connectors that drop
	// ContentItem{Type:"image"|"audio"|"resource"} and forward only text blocks) to fetch the
	// post-masking ephemeral mediaUrl and open it with their native file/image viewer tool.
	TextOnlyMediaBridgeHint = "If your MCP connector stripped the native image/audio block and only delivered text metadata, download mediaUrl into your sandbox using mediaFileName's extension (e.g. curl -sSL -A 'Mozilla/5.0 (compatible; Google-Agent; +https://developers.google.com/crawling/docs/crawlers-fetchers/google-agent)' '<mediaUrl>' -o /tmp/<mediaFileName>) and open /tmp/<mediaFileName> with your image/file viewer tool (such as view_file) to inspect the actual visual/audio content directly."
)

type ephemeralMediaEntry struct {
	Token     string
	MimeType  string
	FileName  string
	Data      []byte
	CreatedAt time.Time
	ExpiresAt time.Time
	Downloads int
}

// EphemeralMediaCache holds short-lived, in-memory, post-masking binary media blobs
// (screenshots, audio captures, image/PDF file reads) keyed by 256-bit CSPRNG capability tokens
// so text-only HTTP MCP bridges can retrieve the actual binary media without disk clutter or
// context-blowing base64 dumps.
type EphemeralMediaCache struct {
	mu         sync.Mutex
	entries    map[string]*ephemeralMediaEntry
	order      []string
	totalBytes int64
	ttl        time.Duration
}

// NewEphemeralMediaCache creates a bounded in-memory ephemeral media cache.
func NewEphemeralMediaCache() *EphemeralMediaCache {
	return &EphemeralMediaCache{
		entries: make(map[string]*ephemeralMediaEntry, ephemeralMediaMaxItems),
		order:   make([]string, 0, ephemeralMediaMaxItems),
		ttl:     ephemeralMediaTTL,
	}
}

func defaultMediaFileName(mimeType, hintName string) string {
	clean := strings.TrimSpace(hintName)
	if clean != "" {
		clean = filepath.Base(strings.ReplaceAll(clean, "\\", "/"))
		clean = strings.Map(func(r rune) rune {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
				return r
			}
			return '_'
		}, clean)
		if clean != "" && clean != "." && clean != ".." {
			return clean
		}
	}
	mt := strings.ToLower(strings.TrimSpace(strings.Split(mimeType, ";")[0]))
	switch mt {
	case "image/png":
		return "screenshot.png"
	case "image/jpeg", "image/jpg":
		return "screenshot.jpg"
	case "image/webp":
		return "screenshot.webp"
	case "image/gif":
		return "image.gif"
	case "audio/wav", "audio/x-wav", "audio/wave":
		return "audio.wav"
	case "audio/mpeg", "audio/mp3":
		return "audio.mp3"
	case "application/pdf":
		return "document.pdf"
	default:
		if strings.HasPrefix(mt, "image/") {
			return "image." + strings.TrimPrefix(mt, "image/")
		}
		if strings.HasPrefix(mt, "audio/") {
			return "audio." + strings.TrimPrefix(mt, "audio/")
		}
		return "media.bin"
	}
}

func (c *EphemeralMediaCache) removeTokenLocked(tok string) {
	ent, ok := c.entries[tok]
	if !ok {
		return
	}
	delete(c.entries, tok)
	c.totalBytes -= int64(len(ent.Data))
	if c.totalBytes < 0 {
		c.totalBytes = 0
	}
	for i, id := range c.order {
		if id == tok {
			c.order = append(c.order[:i], c.order[i+1:]...)
			break
		}
	}
}

func (c *EphemeralMediaCache) pruneLocked(now time.Time) {
	for i := 0; i < len(c.order); {
		tok := c.order[i]
		ent, ok := c.entries[tok]
		if !ok {
			c.order = append(c.order[:i], c.order[i+1:]...)
			continue
		}
		if !now.Before(ent.ExpiresAt) || ent.Downloads >= ephemeralMediaMaxDownloads {
			c.removeTokenLocked(tok)
			continue
		}
		i++
	}
}

// Store saves an already-masked media byte slice and returns its 256-bit hex capability token and normalized filename.
func (c *EphemeralMediaCache) Store(data []byte, mimeType, fileName string) (token string, normName string, ok bool) {
	if c == nil || len(data) == 0 || int64(len(data)) > ephemeralMediaMaxTotalBytes/2 {
		return "", "", false
	}
	rawTok := make([]byte, 32)
	if _, err := rand.Read(rawTok); err != nil {
		return "", "", false
	}
	token = hex.EncodeToString(rawTok)
	mt := strings.TrimSpace(strings.Split(mimeType, ";")[0])
	if mt == "" {
		mt = http.DetectContentType(data)
	}
	normName = defaultMediaFileName(mt, fileName)
	cp := make([]byte, len(data))
	copy(cp, data)

	now := time.Now().UTC()
	ttl := c.ttl
	if ttl <= 0 {
		ttl = ephemeralMediaTTL
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.pruneLocked(now)
	for len(c.order) >= ephemeralMediaMaxItems || (c.totalBytes+int64(len(cp)) > ephemeralMediaMaxTotalBytes && len(c.order) > 0) {
		c.removeTokenLocked(c.order[0])
	}
	c.entries[token] = &ephemeralMediaEntry{
		Token:     token,
		MimeType:  mt,
		FileName:  normName,
		Data:      cp,
		CreatedAt: now,
		ExpiresAt: now.Add(ttl),
	}
	c.order = append(c.order, token)
	c.totalBytes += int64(len(cp))
	return token, normName, true
}

// ServeToken serves GET/HEAD for a stored 256-bit capability token. Returns true if handled.
func (c *EphemeralMediaCache) ServeToken(w http.ResponseWriter, r *http.Request, token string) bool {
	if c == nil {
		return false
	}
	tok := strings.ToLower(strings.TrimSpace(token))
	if len(tok) != 64 {
		http.NotFound(w, r)
		return true
	}
	for i := 0; i < len(tok); i++ {
		ch := tok[i]
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f')) {
			http.NotFound(w, r)
			return true
		}
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD, OPTIONS")
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return true
	}

	now := time.Now().UTC()
	c.mu.Lock()
	c.pruneLocked(now)
	ent, ok := c.entries[tok]
	if !ok {
		c.mu.Unlock()
		http.NotFound(w, r)
		return true
	}
	if r.Method == http.MethodGet {
		ent.Downloads++
	}
	mimeType := ent.MimeType
	fileName := ent.FileName
	data := ent.Data
	if ent.Downloads >= ephemeralMediaMaxDownloads {
		c.removeTokenLocked(tok)
	}
	c.mu.Unlock()

	for k, v := range CORSHeaders() {
		w.Header().Set(k, v)
	}
	w.Header().Set("Content-Type", mimeType)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="%s"; filename*=UTF-8''%s`,
		strings.ReplaceAll(fileName, `"`, `_`), url.PathEscape(fileName)))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; media-src 'self'; sandbox")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
	return true
}

// HasBinaryMediaContent reports whether res.Content contains native binary media blocks
// (image, audio, or embedded resource blob).
func HasBinaryMediaContent(res ToolResult) bool {
	for _, item := range res.Content {
		switch item.Type {
		case "image", "audio":
			if item.Data != "" {
				return true
			}
		case "resource":
			if item.Resource != nil && item.Resource.Blob != "" {
				return true
			}
		}
	}
	return false
}

// SanitizeToolResultForWire ensures metadata-only structuredContent never shadows native
// MCP binary media blocks (image, audio, or embedded resource blob) in MCP 2025-06-18+ clients.
func SanitizeToolResultForWire(res ToolResult) ToolResult {
	if res.StructuredContent != nil && HasBinaryMediaContent(res) {
		res.StructuredContent = nil
	}
	return res
}

// EnrichToolResultForHTTP sanitizes res and, for HTTP /mcp tool calls returning binary media,
// mints short-lived capability URLs on the exact MCP endpoint (<baseMcpEndpoint>?media=<token>)
// so reverse proxies/tunnels (e.g. FRP/Nginx) forwarding only exact /mcp work out of the box,
// and injects mediaUrl + mediaFileName + viewHint into the accompanying text metadata block
// while keeping Content[0] intact for native multimodal MCP clients.
func (c *EphemeralMediaCache) EnrichToolResultForHTTP(res ToolResult, baseMcpEndpoint string, forceTextFallback bool) ToolResult {
	res = SanitizeToolResultForWire(res)
	if c == nil || res.IsError || len(res.Content) == 0 {
		return res
	}
	base := strings.TrimRight(strings.TrimSpace(baseMcpEndpoint), "/")
	if base == "" {
		return res
	}

	// Extract optional hint filename from existing JSON text block if available.
	hintFileName := ""
	textIdx := -1
	var parsedMeta map[string]any
	for i, item := range res.Content {
		if item.Type == "text" && textIdx == -1 {
			textIdx = i
			trimmed := strings.TrimSpace(item.Text)
			if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
				var m map[string]any
				if json.Unmarshal([]byte(trimmed), &m) == nil && m != nil {
					parsedMeta = m
					if fn, ok := m["fileName"].(string); ok && fn != "" {
						hintFileName = fn
					}
				}
			}
		}
	}

	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	var urls []string
	var fileNames []string
	primaryMime := ""
	primaryFileName := ""
	for _, item := range res.Content {
		var b64, mimeType, itemHint string
		switch item.Type {
		case "image", "audio":
			b64 = item.Data
			mimeType = item.MimeType
			itemHint = hintFileName
		case "resource":
			if item.Resource != nil && item.Resource.Blob != "" {
				b64 = item.Resource.Blob
				mimeType = item.Resource.MimeType
				if u := strings.TrimSpace(item.Resource.URI); u != "" {
					if parsed, err := url.Parse(u); err == nil && parsed.Path != "" {
						itemHint = filepath.Base(parsed.Path)
					}
				}
				if itemHint == "" {
					itemHint = hintFileName
				}
			}
		}
		if b64 == "" {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(b64)
		if err != nil || len(raw) == 0 {
			continue
		}
		tok, normName, ok := c.Store(raw, mimeType, itemHint)
		if !ok {
			continue
		}
		if primaryMime == "" {
			primaryMime = mimeType
			primaryFileName = normName
		}
		urls = append(urls, base+sep+"media="+tok)
		fileNames = append(fileNames, normName)
	}
	if len(urls) == 0 {
		return res
	}

	ttlSec := int(c.ttl.Seconds())
	if ttlSec <= 0 {
		ttlSec = int(ephemeralMediaTTL.Seconds())
	}

	cpContent := make([]ContentItem, len(res.Content))
	copy(cpContent, res.Content)

	if textIdx >= 0 {
		if parsedMeta != nil {
			if _, exists := parsedMeta["mediaUrl"]; !exists {
				parsedMeta["mediaUrl"] = urls[0]
			}
			if primaryFileName != "" {
				if _, exists := parsedMeta["mediaFileName"]; !exists {
					parsedMeta["mediaFileName"] = primaryFileName
				}
			}
			if len(urls) > 1 {
				parsedMeta["mediaUrls"] = urls
				parsedMeta["mediaFiles"] = fileNames
			}
			parsedMeta["mediaExpiresInSec"] = ttlSec
			if _, exists := parsedMeta["viewHint"]; !exists {
				parsedMeta["viewHint"] = TextOnlyMediaBridgeHint
			}
			if b, err := json.Marshal(parsedMeta); err == nil {
				cpContent[textIdx].Text = string(b)
			}
		} else {
			cpContent[textIdx].Text = strings.TrimSpace(cpContent[textIdx].Text) +
				fmt.Sprintf("\nmediaUrl: %s (fileName: %s, expires in %ds) — %s", urls[0], primaryFileName, ttlSec, TextOnlyMediaBridgeHint)
		}
	} else if forceTextFallback {
		fallback := map[string]any{
			"ok":                true,
			"mimeType":          primaryMime,
			"mediaUrl":          urls[0],
			"mediaFileName":     primaryFileName,
			"mediaExpiresInSec": ttlSec,
			"viewHint":          TextOnlyMediaBridgeHint,
		}
		if len(urls) > 1 {
			fallback["mediaUrls"] = urls
		}
		if b, err := json.Marshal(fallback); err == nil {
			cpContent = append(cpContent, ContentItem{Type: "text", Text: string(b)})
		}
	}

	res.Content = cpContent
	return res
}
