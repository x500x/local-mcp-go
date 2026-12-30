package server_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/server"
	"github.com/x500x/local-mcp-go/internal/tools"
)

func makeSolidTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 40, G: 120, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode test png: %v", err)
	}
	return buf.Bytes()
}

func TestSanitizeToolResultNeverShadowsBinaryMedia(t *testing.T) {
	pngBytes := makeSolidTestPNG(t, 32, 32)
	b64 := base64.StdEncoding.EncodeToString(pngBytes)
	res := core.ImageResult("image/png", b64, `{"ok":true,"mimeType":"image/png"}`)
	res.StructuredContent = map[string]any{"ok": true, "mimeType": "image/png"}

	clean := core.SanitizeToolResultForWire(res)
	if clean.StructuredContent != nil {
		t.Fatalf("expected StructuredContent to be cleared when binary image block is present, got %+v", clean.StructuredContent)
	}
	wireBytes, err := json.Marshal(clean)
	if err != nil {
		t.Fatalf("marshal clean ToolResult: %v", err)
	}
	if strings.Contains(string(wireBytes), `"structuredContent"`) {
		t.Fatalf("wire JSON must omit structuredContent when image block is present: %s", string(wireBytes))
	}

	// Text-only structured results must preserve StructuredContent.
	txtRes := core.TextResult(`{"count":2}`)
	txtRes.StructuredContent = map[string]any{"count": 2}
	cleanTxt := core.SanitizeToolResultForWire(txtRes)
	if cleanTxt.StructuredContent == nil || cleanTxt.StructuredContent["count"] != 2 {
		t.Fatalf("expected text-only StructuredContent to remain intact, got %+v", cleanTxt.StructuredContent)
	}
}

func TestComputerScreenshotSchemaScopeAndAndroidMaxWidthPassthrough(t *testing.T) {
	bigPNG := makeSolidTestPNG(t, 640, 360)
	var gotMaxWidth int
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/screenshot/analyze":
			var reqBody struct {
				MaxWidth int `json:"maxWidth"`
			}
			_ = json.NewDecoder(r.Body).Decode(&reqBody)
			gotMaxWidth = reqBody.MaxWidth
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":            true,
				"captureMethod": "accessibility",
				"width":         320,
				"height":        180,
				"mimeType":      "image/png",
				"imageBytes":    len(bigPNG),
				"imageBase64":   base64.StdEncoding.EncodeToString(bigPNG),
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer bridge.Close()
	t.Setenv("LOCALMCP_ANDROID_BRIDGE", bridge.URL)

	tmp := t.TempDir()
	cfg := core.NewRuntimeConfigWithOverrides(tmp, map[string]string{
		"LOCAL_CONTROL_ROOTS": tmp,
		"ALLOW_SCREENSHOT":    "1",
		"ALLOW_WRITES":        "1",
	})
	auth := core.NewAuthService(cfg)
	audit := core.NewAuditLogger(cfg.State().AuditDir)
	reg := tools.NewRegistry(cfg, auth, audit, nil, nil, nil)

	// 1. Verify computer schema exposes includeImage, includeBase64, includeUiTree, maxWidth, savePath.
	descs := reg.DescriptorsFor(core.AuthContext{Kind: "local"})
	var compProps map[string]any
	for _, d := range descs {
		if d["name"] == "computer" {
			schema, _ := d["inputSchema"].(map[string]any)
			compProps, _ = schema["properties"].(map[string]any)
			break
		}
	}
	for _, field := range []string{"includeImage", "includeBase64", "includeUiTree", "maxWidth", "savePath"} {
		if _, ok := compProps[field]; !ok {
			t.Fatalf("computer inputSchema missing %q property", field)
		}
	}

	// 2. Verify OAuth local.read allows read-only screenshot, but blocks screenshot with savePath.
	if !tools.IsReadOnlyComputerCall(map[string]any{"action": "screenshot", "includeBase64": true, "maxWidth": 640}) {
		t.Fatalf("expected screenshot without savePath to be classified as read-only")
	}
	if tools.IsReadOnlyComputerCall(map[string]any{"action": "screenshot", "savePath": filepath.Join(tmp, "out.png")}) {
		t.Fatalf("expected screenshot with savePath to be classified as write (non-read-only)")
	}
	if tools.IsReadOnlyComputerCall(map[string]any{
		"steps": []any{map[string]any{"action": "screenshot", "savePath": filepath.Join(tmp, "out.png")}},
	}) {
		t.Fatalf("expected batch screenshot with savePath to be classified as write")
	}

	readOnlyOAuth := core.AuthContext{Kind: "oauth", Scope: "local.read", CallerID: "test-client"}
	blockedSave := reg.CallTool("computer", map[string]any{
		"action":   "screenshot",
		"savePath": filepath.Join(tmp, "denied.png"),
	}, readOnlyOAuth)
	if !blockedSave.IsError {
		t.Fatalf("expected OAuth local.read to block computer screenshot with savePath")
	}

	// 3. Verify top-level includeBase64 & maxWidth pass through mergeComputerArgs into take_screenshot.
	res := reg.CallTool("computer", map[string]any{
		"action":        "screenshot",
		"includeBase64": true,
		"maxWidth":      640,
	}, readOnlyOAuth)
	if res.IsError {
		t.Fatalf("computer screenshot failed: %+v", res)
	}
	if gotMaxWidth != 640 {
		t.Fatalf("expected maxWidth=640 forwarded to screenshot handler, got %d", gotMaxWidth)
	}
	if len(res.Content) != 2 || res.Content[0].Type != "image" || res.Content[0].Data == "" {
		t.Fatalf("expected native image block + metadata text block, got %+v", res.Content)
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(res.Content[1].Text), &meta); err != nil {
		t.Fatalf("unmarshal screenshot metadata: %v", err)
	}
	if meta["dataBase64"] != base64.StdEncoding.EncodeToString(bigPNG) {
		t.Fatalf("expected includeBase64=true to populate dataBase64 in computer screenshot metadata")
	}
}

func TestDesktopFallbackPNGDownscaleAndEphemeralHTTPMediaBridge(t *testing.T) {
	// Test 404 Android fallback path (which runs normalizePNGImage pure-Go downscaling) + full HTTP /mcp ephemeral media bridge
	// under path-prefixed PUBLIC_MCP_URL + QUICK_TUNNEL=1 (verifying unauthenticated sandbox curl works via 256-bit token).
	origPNG := makeSolidTestPNG(t, 800, 400)
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/screenshot/analyze":
			http.NotFound(w, r)
		case "/screenshot":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(origPNG)
		default:
			http.NotFound(w, r)
		}
	}))
	defer bridge.Close()
	t.Setenv("LOCALMCP_ANDROID_BRIDGE", bridge.URL)

	tmp := t.TempDir()
	samplePNGPath := filepath.Join(tmp, "diagram.png")
	if err := os.WriteFile(samplePNGPath, origPNG, 0o644); err != nil {
		t.Fatalf("write sample png: %v", err)
	}

	cfg := core.NewRuntimeConfigWithOverrides(tmp, map[string]string{
		"LOCAL_CONTROL_ROOTS": tmp,
		"SECRET_KEY":          "bridge-secret-key-123456",
		"PUBLIC_MCP_URL":      "https://mcp.example.com/sub/mcp",
		"QUICK_TUNNEL":        "1",
		"ALLOW_SCREENSHOT":    "1",
	})
	srv := server.New(cfg)
	defer srv.Close()
	h := srv.Handler()

	// 1. Initialize as Gemini Cloud client to capture Mcp-Session-Id.
	initBody := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","clientInfo":{"name":"Google-Gemini","version":"1.0"}}}`
	initReq := httptest.NewRequest(http.MethodPost, "/sub/mcp", strings.NewReader(initBody))
	initReq.Header.Set("Content-Type", "application/json")
	initReq.Header.Set("X-Secret-Key", "bridge-secret-key-123456")
	initRec := httptest.NewRecorder()
	h.ServeHTTP(initRec, initReq)
	if initRec.Code != http.StatusOK {
		t.Fatalf("initialize failed: %d %s", initRec.Code, initRec.Body.String())
	}
	sid := initRec.Header().Get("Mcp-Session-Id")
	if sid == "" {
		t.Fatalf("expected Mcp-Session-Id on initialize")
	}

	// 2. Call transfer_file(action="read") over HTTP /sub/mcp (even without Gemini UA on POST, session tracks Google-Gemini).
	callPayload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "transfer_file",
			"arguments": map[string]any{
				"action": "read",
				"path":   samplePNGPath,
			},
		},
	})
	callReq := httptest.NewRequest(http.MethodPost, "/sub/mcp", bytes.NewReader(callPayload))
	callReq.Header.Set("Content-Type", "application/json")
	callReq.Header.Set("X-Secret-Key", "bridge-secret-key-123456")
	callReq.Header.Set("Mcp-Session-Id", sid)
	callRec := httptest.NewRecorder()
	h.ServeHTTP(callRec, callReq)
	if callRec.Code != http.StatusOK {
		t.Fatalf("tools/call failed: %d %s", callRec.Code, callRec.Body.String())
	}

	var rpcResp struct {
		Result struct {
			Content           []core.ContentItem `json:"content"`
			StructuredContent map[string]any     `json:"structuredContent"`
			IsError           bool               `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(callRec.Body.Bytes(), &rpcResp); err != nil {
		t.Fatalf("decode tools/call response: %v", err)
	}
	if rpcResp.Result.IsError || rpcResp.Result.StructuredContent != nil {
		t.Fatalf("unexpected error or structuredContent on image response: %+v", rpcResp.Result)
	}
	if len(rpcResp.Result.Content) != 2 || rpcResp.Result.Content[0].Type != "image" {
		t.Fatalf("expected [image, text] content items, got %+v", rpcResp.Result.Content)
	}

	// Ensure FileShareManager was NOT polluted with persistent /f/ shares.
	if shares := srv.Shares.List(); len(shares) != 0 {
		t.Fatalf("expected zero persistent file shares, got %d", len(shares))
	}

	var meta map[string]any
	if err := json.Unmarshal([]byte(rpcResp.Result.Content[1].Text), &meta); err != nil {
		t.Fatalf("unmarshal text metadata: %v", err)
	}
	mediaURL, _ := meta["mediaUrl"].(string)
	mediaFileName, _ := meta["mediaFileName"].(string)
	viewHint, _ := meta["viewHint"].(string)
	if !strings.HasPrefix(mediaURL, "https://mcp.example.com/sub/mcp?media=") {
		t.Fatalf("expected exact-path ?media=<token> default mediaUrl, got %q", mediaURL)
	}
	if mediaFileName != "diagram.png" {
		t.Fatalf("expected mediaFileName=diagram.png, got %q", mediaFileName)
	}
	if !strings.Contains(viewHint, "view_file") || !strings.Contains(viewHint, "mediaFileName") {
		t.Fatalf("expected viewHint to guide text-only bridge with mediaFileName & view_file, got %q", viewHint)
	}

	// 3. Simulate cloud sandbox curl fetching default mediaUrl (?media=<token> on exact /sub/mcp path) WITHOUT X-Secret-Key or Bearer token (even under QUICK_TUNNEL=1!).
	parsedURL, err := url.Parse(mediaURL)
	if err != nil {
		t.Fatalf("parse mediaUrl: %v", err)
	}
	fetchReq := httptest.NewRequest(http.MethodGet, parsedURL.RequestURI(), nil)
	fetchReq.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Google-Agent; +https://developers.google.com/crawling/docs/crawlers-fetchers/google-agent)")
	fetchRec := httptest.NewRecorder()
	h.ServeHTTP(fetchRec, fetchReq)
	if fetchRec.Code != http.StatusOK {
		t.Fatalf("unauthenticated sandbox GET %s failed: %d %s", parsedURL.RequestURI(), fetchRec.Code, fetchRec.Body.String())
	}
	if ct := fetchRec.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("expected Content-Type image/png, got %q", ct)
	}
	if fetchRec.Header().Get("X-Content-Type-Options") != "nosniff" || fetchRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("missing security headers on ephemeral media response: %+v", fetchRec.Header())
	}
	gotBody, _ := io.ReadAll(fetchRec.Result().Body)
	if !bytes.Equal(gotBody, origPNG) {
		t.Fatalf("fetched ephemeral media bytes (%d) != original PNG (%d)", len(gotBody), len(origPNG))
	}

	// 4. Also verify subpath /sub/mcp/media/<token>/<filename> compatibility alias works.
	tok := parsedURL.Query().Get("media")
	subpathReq := httptest.NewRequest(http.MethodGet, "/sub/mcp/media/"+tok+"/diagram.png", nil)
	subpathRec := httptest.NewRecorder()
	h.ServeHTTP(subpathRec, subpathReq)
	if subpathRec.Code != http.StatusOK || !bytes.Equal(subpathRec.Body.Bytes(), origPNG) {
		t.Fatalf("subpath /media/<token> alias failed: code=%d len=%d", subpathRec.Code, subpathRec.Body.Len())
	}

	// 5. Invalid/wrong token must return 404.
	badReq := httptest.NewRequest(http.MethodGet, "/sub/mcp/media/"+strings.Repeat("0", 64)+"/diagram.png", nil)
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown media token, got %d", badRec.Code)
	}

	// 6. Verify computer(action="screenshot", maxWidth=400) pure-Go downscaling (800x400 -> 400x200) + mediaUrl delivery.
	shotPayload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "computer",
			"arguments": map[string]any{
				"action":   "screenshot",
				"maxWidth": 400,
			},
		},
	})
	shotReq := httptest.NewRequest(http.MethodPost, "/sub/mcp", bytes.NewReader(shotPayload))
	shotReq.Header.Set("Content-Type", "application/json")
	shotReq.Header.Set("X-Secret-Key", "bridge-secret-key-123456")
	shotReq.Header.Set("Mcp-Session-Id", sid)
	shotRec := httptest.NewRecorder()
	h.ServeHTTP(shotRec, shotReq)
	if shotRec.Code != http.StatusOK {
		t.Fatalf("computer screenshot failed: %d %s", shotRec.Code, shotRec.Body.String())
	}
	if err := json.Unmarshal(shotRec.Body.Bytes(), &rpcResp); err != nil {
		t.Fatalf("decode computer screenshot response: %v", err)
	}
	if rpcResp.Result.IsError || len(rpcResp.Result.Content) != 2 {
		t.Fatalf("unexpected screenshot result: %+v", rpcResp.Result)
	}
	var shotMeta map[string]any
	if err := json.Unmarshal([]byte(rpcResp.Result.Content[1].Text), &shotMeta); err != nil {
		t.Fatalf("unmarshal screenshot metadata: %v", err)
	}
	if shotMeta["width"] != float64(400) || shotMeta["height"] != float64(200) {
		t.Fatalf("expected downscaled 400x200 screenshot metadata, got %+v", shotMeta)
	}
	if shotMeta["mediaFileName"] != "screenshot.png" {
		t.Fatalf("expected mediaFileName=screenshot.png, got %+v", shotMeta["mediaFileName"])
	}
	shotMediaURL, _ := shotMeta["mediaUrl"].(string)
	shotParsed, err := url.Parse(shotMediaURL)
	if err != nil || !strings.HasPrefix(shotMediaURL, "https://mcp.example.com/sub/mcp?media=") {
		t.Fatalf("invalid screenshot mediaUrl: %q err=%v", shotMediaURL, err)
	}
	shotFetchReq := httptest.NewRequest(http.MethodGet, shotParsed.RequestURI(), nil)
	shotFetchRec := httptest.NewRecorder()
	h.ServeHTTP(shotFetchRec, shotFetchReq)
	if shotFetchRec.Code != http.StatusOK {
		t.Fatalf("fetch screenshot mediaUrl failed: %d", shotFetchRec.Code)
	}
	cfgDecoded, _, err := image.DecodeConfig(bytes.NewReader(shotFetchRec.Body.Bytes()))
	if err != nil || cfgDecoded.Width != 400 || cfgDecoded.Height != 200 {
		t.Fatalf("expected fetched mediaUrl PNG to be 400x200, got %dx%d err=%v", cfgDecoded.Width, cfgDecoded.Height, err)
	}
}
