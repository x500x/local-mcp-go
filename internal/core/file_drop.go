package core

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	maxDropUploadBytes = 512 << 20 // 512 MiB per upload request
	maxDropNoteBytes   = 256 << 10 // 256 KiB per text note
	maxDropRoomItems   = 200
)

// DropItem represents a single file or text note inside a DropRoom (host Path is omitted from guest JSON).
type DropItem struct {
	ItemID      string    `json:"itemId"`
	Name        string    `json:"name"`
	Path        string    `json:"path,omitempty"`
	Kind        string    `json:"kind"` // "file" or "text"
	MimeType    string    `json:"mimeType"`
	Size        int64     `json:"size"`
	SHA256      string    `json:"sha256,omitempty"`
	TextContent string    `json:"textContent,omitempty"`
	Sender      string    `json:"sender"` // "host" or "guest"
	CreatedAt   time.Time `json:"createdAt"`
}

// GuestDropItem is the sanitized view of DropItem exposed to unprivileged /drop/<token> visitors (no host paths).
type GuestDropItem struct {
	ItemID       string    `json:"itemId"`
	Name         string    `json:"name"`
	Kind         string    `json:"kind"`
	MimeType     string    `json:"mimeType"`
	Size         int64     `json:"size"`
	SHA256       string    `json:"sha256,omitempty"`
	TextContent  string    `json:"textContent,omitempty"`
	Sender       string    `json:"sender"`
	CreatedAt    time.Time `json:"createdAt"`
	Previewable  bool      `json:"previewable"`
	PreviewToken string    `json:"previewToken,omitempty"`
}

// DropRoom represents a bidirectional QR / browser file-drop room backed by a >=256-bit CSPRNG token.
type DropRoom struct {
	Token       string     `json:"token"`
	Label       string     `json:"label"`
	UploadDir   string     `json:"uploadDir"`
	AllowUpload bool       `json:"allowUpload"`
	CreatedAt   time.Time  `json:"createdAt"`
	ExpiresAt   time.Time  `json:"expiresAt"`
	URL         string     `json:"url"`
	LocalURL    string     `json:"localUrl"`
	Items       []DropItem `json:"items"`
}

var (
	unsafeFilenameCharsRe = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]+`)
	winReservedDeviceRe   = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[1-9]|lpt[1-9])(\..*)?$`)
)

// SanitizeDropFilename strips path traversal segments, leading dots, control chars, and Windows device names.
func SanitizeDropFilename(raw string) (string, error) {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	base := pathBasePOSIX(cleaned)
	base = unsafeFilenameCharsRe.ReplaceAllString(base, "_")
	base = strings.TrimLeft(base, ". ")
	base = strings.TrimRight(base, ". ")
	if base == "" || base == "." || base == ".." {
		return "", fmt.Errorf("invalid filename")
	}
	if winReservedDeviceRe.MatchString(base) {
		base = "_" + base
	}
	if len(base) > 180 {
		ext := filepath.Ext(base)
		if len(ext) > 20 {
			ext = ext[:20]
		}
		stem := strings.TrimSuffix(base, ext)
		runes := []rune(stem)
		if len(runes) > 120 {
			stem = string(runes[:120])
		}
		base = stem + ext
	}
	return base, nil
}

func pathBasePOSIX(p string) string {
	if idx := strings.LastIndexByte(p, '/'); idx >= 0 {
		return p[idx+1:]
	}
	return p
}

func openUniqueDropDestFile(dir, cleanName string, cfg *RuntimeConfig) (*os.File, string, string, error) {
	ext := filepath.Ext(cleanName)
	stem := strings.TrimSuffix(cleanName, ext)
	for attempt := 0; attempt < 1000; attempt++ {
		candName := cleanName
		if attempt > 0 {
			candName = fmt.Sprintf("%s (%d)%s", stem, attempt, ext)
		}
		candPath := filepath.Join(dir, candName)
		if cfg.IsSensitivePathGuarded(candPath) {
			return nil, "", "", fmt.Errorf("upload filename matches sensitive path guard: %s", candName)
		}
		resolvedPath, err := cfg.ResolveAllowedPath(candPath, false, "write")
		if err != nil {
			return nil, "", "", err
		}
		f, err := os.OpenFile(resolvedPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			return f, resolvedPath, candName, nil
		}
		if !os.IsExist(err) {
			return nil, "", "", err
		}
	}
	return nil, "", "", fmt.Errorf("too many filename collisions for %s", cleanName)
}

func classifySafeInlinePreviewMime(fileName string) (mimeType string, previewable bool) {
	ext := strings.ToLower(filepath.Ext(fileName))
	switch ext {
	case ".png":
		return "image/png", true
	case ".jpg", ".jpeg":
		return "image/jpeg", true
	case ".gif":
		return "image/gif", true
	case ".webp":
		return "image/webp", true
	case ".mp3":
		return "audio/mpeg", true
	case ".wav":
		return "audio/wav", true
	case ".ogg":
		return "audio/ogg", true
	case ".flac":
		return "audio/flac", true
	case ".m4a":
		return "audio/mp4", true
	case ".mp4":
		return "video/mp4", true
	case ".webm":
		return "video/webm", true
	case ".mov":
		return "video/quicktime", true
	case ".pdf":
		return "application/pdf", true
	case ".txt", ".md", ".log", ".json", ".csv", ".yaml", ".yml", ".toml", ".go", ".py", ".js", ".ts":
		// Always serve text/code previews strictly as text/plain (never text/html or image/svg+xml).
		return "text/plain; charset=utf-8", true
	default:
		detected := mime.TypeByExtension(ext)
		if detected == "" {
			detected = "application/octet-stream"
		}
		return detected, false
	}
}

func (m *FileShareManager) dropStatePath() string {
	return filepath.Join(m.cfg.State().ArtifactDir, "file-drop-rooms.json")
}

func (m *FileShareManager) previewHMACSecretLocked() []byte {
	if len(m.previewKey) == 0 {
		key := make([]byte, 32)
		_, _ = rand.Read(key)
		if sk := strings.TrimSpace(m.cfg.State().SecretKey); sk != "" {
			sum := sha256.Sum256([]byte("localmcp-drop-preview:" + sk))
			key = sum[:]
		}
		m.previewKey = key
	}
	return m.previewKey
}

func (m *FileShareManager) signPreviewTokenLocked(roomToken, itemID string, expiresAt time.Time) string {
	mac := hmac.New(sha256.New, m.previewHMACSecretLocked())
	fmt.Fprintf(mac, "%s|%s|%d", roomToken, itemID, expiresAt.Unix())
	return hex.EncodeToString(mac.Sum(nil))
}

func (m *FileShareManager) verifyPreviewTokenLocked(roomToken, itemID string, expiresAt time.Time, got string) bool {
	if got == "" {
		return false
	}
	want := m.signPreviewTokenLocked(roomToken, itemID, expiresAt)
	return subtle.ConstantTimeCompare([]byte(want), []byte(got)) == 1
}

func (m *FileShareManager) loadDropsLocked() {
	if m.dropsLoaded {
		return
	}
	m.dropsLoaded = true
	if m.drops == nil {
		m.drops = make(map[string]*DropRoom)
	}
	p := m.dropStatePath()
	raw, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var saved []*DropRoom
	if json.Unmarshal(raw, &saved) != nil {
		return
	}
	now := time.Now().UTC()
	for _, r := range saved {
		if r == nil || len(r.Token) < 64 || now.After(r.ExpiresAt) {
			continue
		}
		m.drops[r.Token] = r
	}
}

func (m *FileShareManager) saveDropsLocked() {
	st := m.cfg.State()
	if st.ArtifactDir == "" {
		return
	}
	list := make([]*DropRoom, 0, len(m.drops))
	for _, r := range m.drops {
		list = append(list, r)
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(st.ArtifactDir, 0o700)
	tmp := m.dropStatePath() + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		_ = os.Rename(tmp, m.dropStatePath())
	}
}

func (m *FileShareManager) attachDropURLs(room *DropRoom) {
	st := m.cfg.State()
	suffix := "/drop/" + room.Token
	localBase := fmt.Sprintf("http://127.0.0.1:%d", st.Port)
	room.LocalURL = localBase + suffix
	room.URL = room.LocalURL
	if st.PublicMcpURL != "" {
		if u, err := url.Parse(st.PublicMcpURL); err == nil && u.Scheme != "" && u.Host != "" {
			room.URL = u.Scheme + "://" + u.Host + st.PublicBasePath() + suffix
		}
	}
}

func newDropToken256() string {
	b := make([]byte, 32) // 256-bit CSPRNG token
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func newDropItemID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "item_" + hex.EncodeToString(b)
}

func isFilesystemRootPath(p string) bool {
	clean := filepath.Clean(strings.TrimSpace(p))
	if clean == "" || clean == "." || clean == "/" || clean == `\` {
		return true
	}
	return filepath.Dir(clean) == clean
}

func (m *FileShareManager) resolveDefaultDropUploadDir(st ConfigState, mode string) string {
	// 1. Prefer an explicit non-root workspace directory in AllowedRoots.
	for _, root := range st.AllowedRoots {
		if !isFilesystemRootPath(root) {
			cand := filepath.Join(root, "localmcp-drop")
			if _, err := m.cfg.ResolveAllowedPath(cand, false, mode); err == nil {
				return cand
			}
		}
	}
	// 2. Prefer st.Cwd/localmcp-drop when Cwd is not `/` or a bare drive root (`C:\`).
	if !isFilesystemRootPath(st.Cwd) {
		cand := filepath.Join(st.Cwd, "localmcp-drop")
		if _, err := m.cfg.ResolveAllowedPath(cand, false, mode); err == nil {
			return cand
		}
	}
	// 3. When launched from `/` (macOS .app / Linux daemon) with broad AllowedRoots, use ~/Downloads/localmcp-drop or ~/localmcp-drop.
	if home, err := os.UserHomeDir(); err == nil && !isFilesystemRootPath(home) {
		dl := filepath.Join(home, "Downloads")
		if info, derr := os.Stat(dl); derr == nil && info.IsDir() {
			cand := filepath.Join(dl, "localmcp-drop")
			if _, aerr := m.cfg.ResolveAllowedPath(cand, false, mode); aerr == nil {
				return cand
			}
		}
		cand := filepath.Join(home, "localmcp-drop")
		if _, aerr := m.cfg.ResolveAllowedPath(cand, false, mode); aerr == nil {
			return cand
		}
	}
	// 4. Fallback to temp dir if authorized, before falling back to root.
	if tmp := os.TempDir(); !isFilesystemRootPath(tmp) {
		cand := filepath.Join(tmp, "localmcp-drop")
		if _, aerr := m.cfg.ResolveAllowedPath(cand, false, mode); aerr == nil {
			return cand
		}
	}
	if len(st.AllowedRoots) > 0 {
		return filepath.Join(st.AllowedRoots[0], "localmcp-drop")
	}
	return filepath.Join(st.Cwd, "localmcp-drop")
}

// CreateDropRoom creates a new >=256-bit token QR/Web file-drop room with optional initial shared files.
func (m *FileShareManager) CreateDropRoom(label, rawUploadDir string, initialPaths []string, allowUpload bool, ttlMinutes int) (DropRoom, error) {
	st := m.cfg.State()
	mode := "read"
	if allowUpload {
		if !st.AllowWrites {
			return DropRoom{}, fmt.Errorf("writes are disabled (ALLOW_WRITES=0); disable allowUpload or enable ALLOW_WRITES=1")
		}
		mode = "write"
	}
	uploadDir := strings.TrimSpace(rawUploadDir)
	if uploadDir == "" {
		uploadDir = m.resolveDefaultDropUploadDir(st, mode)
	}
	resolvedDir, err := m.cfg.ResolveAllowedPath(uploadDir, false, mode)
	if err != nil {
		return DropRoom{}, err
	}
	if allowUpload {
		if err := os.MkdirAll(resolvedDir, 0o755); err != nil {
			return DropRoom{}, err
		}
	}
	if ttlMinutes <= 0 {
		ttlMinutes = 60
	}
	if ttlMinutes > 24*60 {
		ttlMinutes = 24 * 60
	}
	now := time.Now().UTC()
	var items []DropItem
	for _, rawP := range initialPaths {
		trimmed := strings.TrimSpace(rawP)
		if trimmed == "" {
			continue
		}
		rp, err := m.cfg.ResolveAllowedPath(trimmed, true, "read")
		if err != nil {
			return DropRoom{}, err
		}
		if m.cfg.IsSensitivePathGuarded(rp) {
			return DropRoom{}, fmt.Errorf("cannot share sensitive path: %s", filepath.Base(rp))
		}
		info, err := os.Stat(rp)
		if err != nil {
			return DropRoom{}, err
		}
		if info.IsDir() {
			return DropRoom{}, fmt.Errorf("cannot add directory directly as drop item: %s", rp)
		}
		mt, _ := classifySafeInlinePreviewMime(info.Name())
		items = append(items, DropItem{
			ItemID:    newDropItemID(),
			Name:      info.Name(),
			Path:      rp,
			Kind:      "file",
			MimeType:  mt,
			Size:      info.Size(),
			Sender:    "host",
			CreatedAt: now,
		})
	}
	if strings.TrimSpace(label) == "" {
		label = "Quick Drop"
	}
	room := &DropRoom{
		Token:       newDropToken256(),
		Label:       strings.TrimSpace(label),
		UploadDir:   resolvedDir,
		AllowUpload: allowUpload,
		CreatedAt:   now,
		ExpiresAt:   now.Add(time.Duration(ttlMinutes) * time.Minute),
		Items:       items,
	}
	m.attachDropURLs(room)

	m.mu.Lock()
	m.loadDropsLocked()
	m.pruneLocked(now)
	m.drops[room.Token] = room
	m.saveDropsLocked()
	cp := *room
	cp.Items = append([]DropItem(nil), room.Items...)
	m.mu.Unlock()
	return cp, nil
}

// AddHostItemToDropRoom shares an existing host file or text note into an active drop room.
func (m *FileShareManager) AddHostItemToDropRoom(token, rawFilePath, textNote string) (DropItem, error) {
	now := time.Now().UTC()
	var newItem DropItem
	if strings.TrimSpace(rawFilePath) != "" {
		rp, err := m.cfg.ResolveAllowedPath(strings.TrimSpace(rawFilePath), true, "read")
		if err != nil {
			return DropItem{}, err
		}
		if m.cfg.IsSensitivePathGuarded(rp) {
			return DropItem{}, fmt.Errorf("cannot share sensitive path")
		}
		info, err := os.Stat(rp)
		if err != nil || info.IsDir() {
			return DropItem{}, fmt.Errorf("target must be an existing regular file")
		}
		mt, _ := classifySafeInlinePreviewMime(info.Name())
		newItem = DropItem{
			ItemID:    newDropItemID(),
			Name:      info.Name(),
			Path:      rp,
			Kind:      "file",
			MimeType:  mt,
			Size:      info.Size(),
			Sender:    "host",
			CreatedAt: now,
		}
	} else if strings.TrimSpace(textNote) != "" {
		if len(textNote) > maxDropNoteBytes {
			return DropItem{}, fmt.Errorf("text note exceeds %d bytes", maxDropNoteBytes)
		}
		newItem = DropItem{
			ItemID:      newDropItemID(),
			Name:        "note-" + now.Format("150405") + ".txt",
			Kind:        "text",
			MimeType:    "text/plain; charset=utf-8",
			Size:        int64(len(textNote)),
			TextContent: textNote,
			Sender:      "host",
			CreatedAt:   now,
		}
	} else {
		return DropItem{}, fmt.Errorf("path or text is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.loadDropsLocked()
	m.pruneLocked(now)
	room := m.findDropRoomConstantTimeLocked(token)
	if room == nil {
		return DropItem{}, fmt.Errorf("drop room not found or expired")
	}
	room.Items = append(room.Items, newItem)
	if len(room.Items) > maxDropRoomItems {
		room.Items = room.Items[len(room.Items)-maxDropRoomItems:]
	}
	m.saveDropsLocked()
	return newItem, nil
}

// ListDropRooms returns all active, non-expired drop rooms.
func (m *FileShareManager) ListDropRooms() []DropRoom {
	now := time.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loadDropsLocked()
	m.pruneLocked(now)
	out := make([]DropRoom, 0, len(m.drops))
	for _, r := range m.drops {
		cp := *r
		cp.Items = append([]DropItem(nil), r.Items...)
		m.attachDropURLs(&cp)
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

// RevokeDropRoom invalidates a drop room immediately.
func (m *FileShareManager) RevokeDropRoom(token string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loadDropsLocked()
	room := m.findDropRoomConstantTimeLocked(token)
	if room == nil {
		return false
	}
	delete(m.drops, room.Token)
	m.saveDropsLocked()
	return true
}

func (m *FileShareManager) findDropRoomConstantTimeLocked(token string) *DropRoom {
	clean := strings.TrimSpace(token)
	if len(clean) < 64 {
		return nil
	}
	var matched *DropRoom
	for k, r := range m.drops {
		if len(k) == len(clean) && subtle.ConstantTimeCompare([]byte(k), []byte(clean)) == 1 {
			matched = r
		}
	}
	return matched
}

func (m *FileShareManager) toGuestItemsLocked(room *DropRoom) []GuestDropItem {
	out := make([]GuestDropItem, 0, len(room.Items))
	for i := len(room.Items) - 1; i >= 0; i-- {
		it := room.Items[i]
		_, prev := classifySafeInlinePreviewMime(it.Name)
		if it.Kind == "text" {
			prev = true
		}
		pt := ""
		if prev {
			pt = m.signPreviewTokenLocked(room.Token, it.ItemID, room.ExpiresAt)
		}
		out = append(out, GuestDropItem{
			ItemID:       it.ItemID,
			Name:         it.Name,
			Kind:         it.Kind,
			MimeType:     it.MimeType,
			Size:         it.Size,
			SHA256:       it.SHA256,
			TextContent:  it.TextContent,
			Sender:       it.Sender,
			CreatedAt:    it.CreatedAt,
			Previewable:  prev,
			PreviewToken: pt,
		})
	}
	return out
}

func (m *FileShareManager) handleDropHTTP(w http.ResponseWriter, r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, "/drop/") {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")

	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/drop/"), "/")
	if rest == "" {
		http.NotFound(w, r)
		return true
	}
	parts := strings.Split(rest, "/")
	token := parts[0]

	now := time.Now().UTC()
	m.mu.Lock()
	m.loadDropsLocked()
	m.pruneLocked(now)
	room := m.findDropRoomConstantTimeLocked(token)
	if room == nil {
		m.mu.Unlock()
		http.NotFound(w, r)
		return true
	}

	// Route 1: GET /drop/<token> -> Standalone guest HTML page
	if len(parts) == 1 {
		label := room.Label
		allowUp := room.AllowUpload && m.cfg.State().AllowWrites
		exp := room.ExpiresAt.Format(time.RFC3339)
		m.mu.Unlock()
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return true
		}
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; media-src 'self' blob:; style-src 'unsafe-inline'; script-src 'unsafe-inline'; frame-ancestors 'none'")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte(renderDropGuestHTML(label, allowUp, exp)))
		}
		return true
	}

	sub := parts[1]
	switch {
	// Route 2: GET /drop/<token>/items
	case len(parts) == 2 && sub == "items":
		if r.Method != http.MethodGet {
			m.mu.Unlock()
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return true
		}
		items := m.toGuestItemsLocked(room)
		allowUp := room.AllowUpload && m.cfg.State().AllowWrites
		label := room.Label
		exp := room.ExpiresAt.Format(time.RFC3339)
		m.mu.Unlock()
		SendJSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"label":       label,
			"allowUpload": allowUp,
			"expiresAt":   exp,
			"items":       items,
		}, nil)
		return true

	// Route 3: POST /drop/<token>/upload (multipart files or JSON text note)
	case len(parts) == 2 && sub == "upload":
		allowUp := room.AllowUpload && m.cfg.State().AllowWrites
		uploadDir := room.UploadDir
		roomToken := room.Token
		m.mu.Unlock()
		if r.Method != http.MethodPost {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return true
		}
		if !allowUp {
			SendJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "uploads are disabled for this drop room"}, nil)
			return true
		}
		m.handleDropUpload(w, r, roomToken, uploadDir)
		return true

	// Route 4: GET /drop/<token>/download/<itemId>
	case len(parts) == 3 && sub == "download":
		itemID := parts[2]
		var target *DropItem
		for i := range room.Items {
			if room.Items[i].ItemID == itemID {
				cp := room.Items[i]
				target = &cp
				break
			}
		}
		m.mu.Unlock()
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return true
		}
		if target == nil {
			http.NotFound(w, r)
			return true
		}
		m.serveDropItemStream(w, r, *target, false)
		return true

	// Route 5: GET /drop/<token>/preview/<itemId>?pt=<scopedHmacToken>
	case len(parts) == 3 && sub == "preview":
		itemID := parts[2]
		pt := strings.TrimSpace(r.URL.Query().Get("pt"))
		if !m.verifyPreviewTokenLocked(room.Token, itemID, room.ExpiresAt, pt) {
			m.mu.Unlock()
			http.Error(w, "Forbidden: invalid or missing scoped preview token", http.StatusForbidden)
			return true
		}
		var target *DropItem
		for i := range room.Items {
			if room.Items[i].ItemID == itemID {
				cp := room.Items[i]
				target = &cp
				break
			}
		}
		m.mu.Unlock()
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return true
		}
		if target == nil {
			http.NotFound(w, r)
			return true
		}
		m.serveDropItemStream(w, r, *target, true)
		return true
	}

	m.mu.Unlock()
	http.NotFound(w, r)
	return true
}

func (m *FileShareManager) handleDropUpload(w http.ResponseWriter, r *http.Request, roomToken, uploadDir string) {
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	now := time.Now().UTC()

	// Text note branch: application/json {"text": "..."}
	if strings.HasPrefix(ct, "application/json") {
		defer r.Body.Close()
		var body struct {
			Text string `json:"text"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, maxDropNoteBytes+4096)).Decode(&body); err != nil {
			SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
			return
		}
		txt := strings.TrimSpace(body.Text)
		if txt == "" {
			SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "text is required"}, nil)
			return
		}
		if len(txt) > maxDropNoteBytes {
			SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "text note exceeds size cap"}, nil)
			return
		}
		item := DropItem{
			ItemID:      newDropItemID(),
			Name:        "note-" + now.Format("150405") + ".txt",
			Kind:        "text",
			MimeType:    "text/plain; charset=utf-8",
			Size:        int64(len(txt)),
			TextContent: txt,
			Sender:      "guest",
			CreatedAt:   now,
		}
		m.mu.Lock()
		room := m.findDropRoomConstantTimeLocked(roomToken)
		if room == nil {
			m.mu.Unlock()
			http.NotFound(w, r)
			return
		}
		room.Items = append(room.Items, item)
		if len(room.Items) > maxDropRoomItems {
			room.Items = room.Items[len(room.Items)-maxDropRoomItems:]
		}
		guestItems := m.toGuestItemsLocked(room)
		m.saveDropsLocked()
		m.mu.Unlock()
		SendJSON(w, http.StatusOK, map[string]any{"ok": true, "items": guestItems}, nil)
		return
	}

	// Re-verify upload directory realpath & allowed roots on every upload
	resolvedDir, err := m.cfg.ResolveAllowedPath(uploadDir, false, "write")
	if err != nil {
		SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
		return
	}
	if err := os.MkdirAll(resolvedDir, 0o755); err != nil {
		SendJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()}, nil)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxDropUploadBytes)
	mr, err := r.MultipartReader()
	if err != nil {
		SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "expected multipart/form-data or application/json"}, nil)
		return
	}

	var added []DropItem
	for {
		part, perr := mr.NextPart()
		if perr == io.EOF {
			break
		}
		if perr != nil {
			SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": perr.Error()}, nil)
			return
		}
		rawName := part.FileName()
		if rawName == "" {
			_ = part.Close()
			continue
		}
		cleanName, serr := SanitizeDropFilename(rawName)
		if serr != nil {
			_ = part.Close()
			SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": serr.Error()}, nil)
			return
		}
		dstFile, finalPath, finalName, oerr := openUniqueDropDestFile(resolvedDir, cleanName, m.cfg)
		if oerr != nil {
			_ = part.Close()
			SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": oerr.Error()}, nil)
			return
		}
		hasher := sha256.New()
		written, copyErr := io.Copy(io.MultiWriter(dstFile, hasher), part)
		_ = part.Close()
		closeErr := dstFile.Close()
		if copyErr != nil || closeErr != nil {
			_ = os.Remove(finalPath)
			if copyErr == nil {
				copyErr = closeErr
			}
			SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": copyErr.Error()}, nil)
			return
		}
		mt, _ := classifySafeInlinePreviewMime(finalName)
		added = append(added, DropItem{
			ItemID:    newDropItemID(),
			Name:      finalName,
			Path:      finalPath,
			Kind:      "file",
			MimeType:  mt,
			Size:      written,
			SHA256:    hex.EncodeToString(hasher.Sum(nil)),
			Sender:    "guest",
			CreatedAt: time.Now().UTC(),
		})
	}
	if len(added) == 0 {
		SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "no file parts uploaded"}, nil)
		return
	}

	m.mu.Lock()
	room := m.findDropRoomConstantTimeLocked(roomToken)
	if room == nil {
		m.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	room.Items = append(room.Items, added...)
	if len(room.Items) > maxDropRoomItems {
		room.Items = room.Items[len(room.Items)-maxDropRoomItems:]
	}
	guestItems := m.toGuestItemsLocked(room)
	m.saveDropsLocked()
	m.mu.Unlock()
	SendJSON(w, http.StatusOK, map[string]any{"ok": true, "uploadedCount": len(added), "items": guestItems}, nil)
}

func (m *FileShareManager) serveDropItemStream(w http.ResponseWriter, r *http.Request, item DropItem, inlinePreview bool) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")

	if item.Kind == "text" {
		w.Header().Set("Content-Security-Policy", "sandbox")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if !inlinePreview {
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`,
				strings.ReplaceAll(item.Name, `"`, `_`), url.PathEscape(item.Name)))
		}
		http.ServeContent(w, r, item.Name, item.CreatedAt, strings.NewReader(item.TextContent))
		return
	}

	// Re-verify canonical realpath + allowed roots + sensitive-path guard on EVERY read stream!
	resolved, err := m.cfg.ResolveAllowedPath(item.Path, true, "read")
	if err != nil || m.cfg.IsSensitivePathGuarded(resolved) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	f, err := os.Open(resolved)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}

	safeMime, previewable := classifySafeInlinePreviewMime(item.Name)
	if inlinePreview && previewable {
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self' data:; media-src 'self'; style-src 'unsafe-inline'")
		w.Header().Set("Content-Type", safeMime)
		w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="%s"; filename*=UTF-8''%s`,
			strings.ReplaceAll(item.Name, `"`, `_`), url.PathEscape(item.Name)))
	} else {
		w.Header().Set("Content-Security-Policy", "sandbox")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`,
			strings.ReplaceAll(item.Name, `"`, `_`), url.PathEscape(item.Name)))
	}
	http.ServeContent(w, r, item.Name, info.ModTime(), f)
}

func htmlEscDrop(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;")
	return r.Replace(s)
}

func renderDropGuestHTML(label string, allowUpload bool, expiresAt string) string {
	uploadUI := `<div class="notice">当前快传房间为只读分享模式（仅下载/预览）。</div>`
	if allowUpload {
		uploadUI = `<div id="dropzone" class="dropzone">
  <div class="dz-title">拖入文件、点击选择照片/文件，或直接粘贴截图</div>
  <input id="fileInput" type="file" multiple />
  <button type="button" class="btn primary" onclick="document.getElementById('fileInput').click()">选择文件上传</button>
</div>
<div class="note-box">
  <textarea id="noteInput" rows="2" placeholder="发送文字片段或剪贴板内容到电脑..."></textarea>
  <button type="button" class="btn" onclick="sendNote()">发送文字</button>
</div>`
	}
	return `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width,initial-scale=1" />
<title>` + htmlEscDrop(label) + ` — LocalMCP 文件快传</title>
<style>
:root{color-scheme:light dark;--bg:#0f172a;--card:#1e293b;--fg:#f8fafc;--muted:#94a3b8;--accent:#3b82f6;--border:#334155}
@media(prefers-color-scheme:light){:root{--bg:#f1f5f9;--card:#ffffff;--fg:#0f172a;--muted:#64748b;--accent:#2563eb;--border:#cbd5e1}}
*{box-sizing:border-box}body{margin:0;font-family:system-ui,-apple-system,sans-serif;background:var(--bg);color:var(--fg);padding:16px}
.wrap{max-width:720px;margin:0 auto}.hdr{display:flex;justify-content:space-between;align-items:baseline;gap:12px;flex-wrap:wrap;margin-bottom:14px}
h1{font-size:1.25rem;margin:0}.meta{font-size:.82rem;color:var(--muted)}
.dropzone{border:2px dashed var(--border);background:var(--card);border-radius:12px;padding:22px;text-align:center;margin-bottom:12px;transition:border-color .15s}
.dropzone.drag{border-color:var(--accent)}.dz-title{margin-bottom:10px;font-size:.95rem;color:var(--muted)}
#fileInput{display:none}.btn{background:var(--card);color:var(--fg);border:1px solid var(--border);border-radius:8px;padding:8px 14px;cursor:pointer;font-size:.9rem;text-decoration:none;display:inline-block}
.btn.primary{background:var(--accent);color:#fff;border-color:var(--accent)}
.note-box{display:flex;gap:8px;margin-bottom:16px}textarea{flex:1;background:var(--card);color:var(--fg);border:1px solid var(--border);border-radius:8px;padding:8px;font:inherit;resize:vertical}
.list{display:flex;flex-direction:column;gap:8px}.item{background:var(--card);border:1px solid var(--border);border-radius:10px;padding:12px;display:flex;justify-content:space-between;align-items:center;gap:10px;flex-wrap:wrap}
.item-info{min-width:0;flex:1}.item-name{font-weight:600;word-break:break-all}.item-sub{font-size:.8rem;color:var(--muted);margin-top:3px}
.item-text{margin-top:6px;padding:8px;border-radius:6px;background:var(--bg);font-family:ui-monospace,monospace;font-size:.85rem;white-space:pre-wrap;word-break:break-word}
.actions{display:flex;gap:6px}.status{font-size:.85rem;color:var(--accent);margin-bottom:10px;min-height:1.1em}.notice{padding:12px;background:var(--card);border:1px solid var(--border);border-radius:10px;margin-bottom:12px;color:var(--muted);font-size:.9rem}
</style>
</head>
<body>
<div class="wrap">
  <div class="hdr">
    <h1>` + htmlEscDrop(label) + `</h1>
    <div class="meta">有效期至 ` + htmlEscDrop(expiresAt) + `</div>
  </div>
  ` + uploadUI + `
  <div id="status" class="status"></div>
  <div id="list" class="list"></div>
</div>
<script>
const base = location.pathname.replace(/\/+$/, '');
function fmtSize(n){if(n<1024)return n+' B';if(n<1048576)return (n/1024).toFixed(1)+' KB';return (n/1048576).toFixed(2)+' MB';}
function esc(s){return String(s||'').replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));}
function renderItems(items){
  const el=document.getElementById('list');
  if(!items||!items.length){el.innerHTML='<div class="notice">暂无文件，上传或从电脑端投递后自动显示。</div>';return;}
  el.innerHTML=items.map(it=>{
    const dl=base+'/download/'+encodeURIComponent(it.itemId);
    const pv=it.previewable&&it.previewToken?(base+'/preview/'+encodeURIComponent(it.itemId)+'?pt='+encodeURIComponent(it.previewToken)):'';
    const badge=it.sender==='host'?'电脑端':'访客端';
    const txtBlock=it.kind==='text'?'<div class="item-text">'+esc(it.textContent)+'</div>':'';
    return '<div class="item"><div class="item-info"><div class="item-name">'+esc(it.name)+'</div><div class="item-sub">'+badge+' · '+fmtSize(it.size)+'</div>'+txtBlock+'</div><div class="actions">'+(pv?'<a class="btn" target="_blank" rel="noopener" href="'+pv+'">预览</a>':'')+'<a class="btn primary" href="'+dl+'">下载</a></div></div>';
  }).join('');
}
async function refresh(){
  try{const r=await fetch(base+'/items');const j=await r.json();if(j.ok)renderItems(j.items);}catch(e){}
}
async function uploadFiles(files){
  if(!files||!files.length)return;
  const st=document.getElementById('status');
  const fd=new FormData();
  for(const f of files)fd.append('file',f,f.name||'paste.bin');
  st.textContent='正在上传 '+files.length+' 个文件...';
  try{
    const r=await fetch(base+'/upload',{method:'POST',body:fd});
    const j=await r.json();
    if(j.ok){st.textContent='上传完成';renderItems(j.items);}else{st.textContent='上传失败: '+(j.error||r.status);}
  }catch(e){st.textContent='上传出错: '+e.message;}
}
async function sendNote(){
  const inp=document.getElementById('noteInput');if(!inp)return;
  const text=inp.value.trim();if(!text)return;
  const st=document.getElementById('status');
  try{
    const r=await fetch(base+'/upload',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({text})});
    const j=await r.json();
    if(j.ok){inp.value='';st.textContent='文字已发送';renderItems(j.items);}else{st.textContent='发送失败: '+(j.error||r.status);}
  }catch(e){st.textContent='发送出错: '+e.message;}
}
const fi=document.getElementById('fileInput');if(fi)fi.addEventListener('change',e=>{uploadFiles(e.target.files);fi.value='';});
const dz=document.getElementById('dropzone');
if(dz){
  ['dragenter','dragover'].forEach(ev=>dz.addEventListener(ev,e=>{e.preventDefault();dz.classList.add('drag');}));
  ['dragleave','drop'].forEach(ev=>dz.addEventListener(ev,e=>{e.preventDefault();dz.classList.remove('drag');}));
  dz.addEventListener('drop',e=>uploadFiles(e.dataTransfer.files));
  window.addEventListener('paste',e=>{
    if(document.activeElement&&document.activeElement.id==='noteInput')return;
    const files=[];for(const it of (e.clipboardData?.items||[])){if(it.kind==='file'){const f=it.getAsFile();if(f)files.push(f);}}
    if(files.length)uploadFiles(files);
  });
}
refresh();setInterval(refresh,5000);
</script>
</body>
</html>`
}
