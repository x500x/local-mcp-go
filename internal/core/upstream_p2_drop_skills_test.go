package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCloudContinuityOptInSkillPack(t *testing.T) {
	home := t.TempDir()
	// Create a detected Claude skill parent so multi-catalog install triggers
	_ = os.MkdirAll(filepath.Join(home, ".claude"), 0o755)

	// 1. Default InstallMeshSkills must NOT force-install opt-in cloud-continuity
	InstallMeshSkills(home)
	if IsCloudContinuitySkillInstalled(home) {
		t.Fatalf("cloud-continuity must remain opt-in (disabled by default)")
	}

	// 2. Explicit opt-in install writes localized LF SKILL.md with managed marker
	res, err := InstallCloudContinuitySkillPack(home, "zh-CN")
	if err != nil {
		t.Fatalf("InstallCloudContinuitySkillPack: %v", err)
	}
	if len(res.Installed) == 0 || !IsCloudContinuitySkillInstalled(home) {
		t.Fatalf("expected cloud-continuity installed, got %+v", res)
	}
	mdBytes, err := os.ReadFile(filepath.Join(home, ".agents", "skills", CloudContinuitySkillName, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	md := string(mdBytes)
	if strings.Contains(md, "\r") || !strings.Contains(md, CloudContinuitySkillMarker) || !strings.Contains(md, ".mcp-artifacts/relay-checkpoint.md") {
		t.Fatalf("unexpected cloud-continuity SKILL.md content:\n%s", md)
	}

	// 3. User-authored skill dir without marker is preserved across install & uninstall
	userCustomDir := filepath.Join(home, ".codex", "skills", CloudContinuitySkillName)
	_ = os.MkdirAll(userCustomDir, 0o755)
	_ = os.WriteFile(filepath.Join(userCustomDir, "SKILL.md"), []byte("custom user skill"), 0o644)

	unRes := UninstallCloudContinuitySkillPack(home)
	if len(unRes.Removed) == 0 || IsCloudContinuitySkillInstalled(home) {
		t.Fatalf("expected managed cloud-continuity uninstalled, got %+v", unRes)
	}
	if _, err := os.Stat(filepath.Join(userCustomDir, "SKILL.md")); err != nil {
		t.Fatalf("expected user-authored custom skill preserved, got %v", err)
	}
}

func TestBidirectionalFileDropSecurityAndRange206(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LOCAL_CONTROL_ROOTS", root)
	t.Setenv("ALLOW_WRITES", "1")
	cfg := NewRuntimeConfig(root)
	mgr := NewFileShareManager(cfg)

	// Regression check: even when AllowedRoots contains `/` (default on Linux/macOS), default uploadDir
	// must resolve inside a writable user/workspace directory rather than `/localmcp-drop`.
	defDir := mgr.resolveDefaultDropUploadDir(ConfigState{
		AllowedRoots: []string{"/"},
		Cwd:          root,
	}, "write")
	if defDir == "/localmcp-drop" || defDir == `\localmcp-drop` {
		t.Fatalf("resolveDefaultDropUploadDir must never pick filesystem root /localmcp-drop, got %q", defDir)
	}

	// Host seed file + sensitive .env file
	seedPath := filepath.Join(root, "hello.txt")
	seedContent := []byte("0123456789ABCDEF-LocalMCP-Drop")
	if err := os.WriteFile(seedPath, seedContent, 0o644); err != nil {
		t.Fatal(err)
	}
	envSecretPath := filepath.Join(root, ".env")
	_ = os.WriteFile(envSecretPath, []byte("SECRET_KEY=topsecret"), 0o600)

	// Sensitive path must be rejected when creating a drop room
	if _, err := mgr.CreateDropRoom("Bad", "", []string{envSecretPath}, true, 30); err == nil {
		t.Fatalf("expected .env sensitive path rejected by CreateDropRoom")
	}

	room, err := mgr.CreateDropRoom("双端快传测试", "", []string{seedPath}, true, 30)
	if err != nil {
		t.Fatalf("CreateDropRoom: %v", err)
	}
	if len(room.Token) < 64 {
		t.Fatalf("expected >=256-bit (64 hex chars) token, got len=%d", len(room.Token))
	}

	// 1. Guest landing HTML returns 200 with nosniff & X-Frame-Options: DENY
	reqHTML := httptest.NewRequest(http.MethodGet, "/drop/"+room.Token, nil)
	recHTML := httptest.NewRecorder()
	if !mgr.HandleHTTP(recHTML, reqHTML) || recHTML.Code != http.StatusOK {
		t.Fatalf("GET /drop/<token> failed: code=%d", recHTML.Code)
	}
	if recHTML.Header().Get("X-Content-Type-Options") != "nosniff" || recHTML.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatalf("missing security headers on /drop/<token>: %+v", recHTML.Header())
	}

	// 2. Guest /items lists opaque itemId & previewToken without leaking host path
	reqItems := httptest.NewRequest(http.MethodGet, "/drop/"+room.Token+"/items", nil)
	recItems := httptest.NewRecorder()
	mgr.HandleHTTP(recItems, reqItems)
	if strings.Contains(recItems.Body.String(), strings.ReplaceAll(root, `\`, `\\`)) || strings.Contains(recItems.Body.String(), seedPath) {
		t.Fatalf("guest /items leaked host filesystem path:\n%s", recItems.Body.String())
	}
	var itemsResp struct {
		OK    bool            `json:"ok"`
		Items []GuestDropItem `json:"items"`
	}
	if err := json.Unmarshal(recItems.Body.Bytes(), &itemsResp); err != nil || !itemsResp.OK || len(itemsResp.Items) != 1 {
		t.Fatalf("unexpected /items response: %s", recItems.Body.String())
	}
	hostItem := itemsResp.Items[0]

	// 3. Resumable HTTP Range 206 download with Content-Security-Policy: sandbox & nosniff
	reqRange := httptest.NewRequest(http.MethodGet, "/drop/"+room.Token+"/download/"+hostItem.ItemID, nil)
	reqRange.Header.Set("Range", "bytes=4-9")
	recRange := httptest.NewRecorder()
	mgr.HandleHTTP(recRange, reqRange)
	if recRange.Code != http.StatusPartialContent || recRange.Body.String() != "456789" {
		t.Fatalf("expected HTTP 206 '456789', got code=%d body=%q", recRange.Code, recRange.Body.String())
	}
	if recRange.Header().Get("Content-Security-Policy") != "sandbox" || recRange.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing sandbox/nosniff headers on download: %+v", recRange.Header())
	}

	// 4. Scoped HMAC preview token enforcement: missing/forged token -> 403, valid token -> 200
	reqBadPrev := httptest.NewRequest(http.MethodGet, "/drop/"+room.Token+"/preview/"+hostItem.ItemID+"?pt=forged", nil)
	recBadPrev := httptest.NewRecorder()
	mgr.HandleHTTP(recBadPrev, reqBadPrev)
	if recBadPrev.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for forged preview token, got %d", recBadPrev.Code)
	}
	reqGoodPrev := httptest.NewRequest(http.MethodGet, "/drop/"+room.Token+"/preview/"+hostItem.ItemID+"?pt="+hostItem.PreviewToken, nil)
	recGoodPrev := httptest.NewRecorder()
	mgr.HandleHTTP(recGoodPrev, reqGoodPrev)
	if recGoodPrev.Code != http.StatusOK || !strings.HasPrefix(recGoodPrev.Header().Get("Content-Security-Policy"), "sandbox;") {
		t.Fatalf("expected 200 sandboxed preview, got code=%d hdr=%+v", recGoodPrev.Code, recGoodPrev.Header())
	}

	// 5. Guest multipart upload: traversal stripping, collision rename, SHA-256 integrity, and .env rejection
	uploadPayload := []byte("uploaded-from-phone-qr-drop")
	wantHash := sha256.Sum256(uploadPayload)
	wantHex := hex.EncodeToString(wantHash[:])

	postMultipart := func(filename string, data []byte) *httptest.ResponseRecorder {
		var b bytes.Buffer
		mw := multipart.NewWriter(&b)
		fw, _ := mw.CreateFormFile("file", filename)
		_, _ = fw.Write(data)
		_ = mw.Close()
		req := httptest.NewRequest(http.MethodPost, "/drop/"+room.Token+"/upload", &b)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		mgr.HandleHTTP(rec, req)
		return rec
	}

	recUp1 := postMultipart("../../report.txt", uploadPayload)
	if recUp1.Code != http.StatusOK {
		t.Fatalf("upload 1 failed: %d %s", recUp1.Code, recUp1.Body.String())
	}
	recUp2 := postMultipart("report.txt", uploadPayload)
	if recUp2.Code != http.StatusOK || !strings.Contains(recUp2.Body.String(), "report (1).txt") || !strings.Contains(recUp2.Body.String(), wantHex) {
		t.Fatalf("expected collision-renamed 'report (1).txt' with sha256 %s, got: %s", wantHex, recUp2.Body.String())
	}
	// Uploading ".env" strips leading dot -> "env" (or if "id_rsa" sensitive path guard triggers -> 400)
	recUpSens := postMultipart("id_rsa", []byte("fake"))
	if recUpSens.Code != http.StatusBadRequest {
		t.Fatalf("expected sensitive filename id_rsa rejected with 400, got %d: %s", recUpSens.Code, recUpSens.Body.String())
	}

	// 6. Restart persistence: a new FileShareManager reloads saved room & uploaded items from ArtifactDir
	mgr2 := NewFileShareManager(cfg)
	rooms2 := mgr2.ListDropRooms()
	if len(rooms2) != 1 || rooms2[0].Token != room.Token || len(rooms2[0].Items) != 3 {
		t.Fatalf("expected drop room and 3 items persisted across restart, got %+v", rooms2)
	}
}
