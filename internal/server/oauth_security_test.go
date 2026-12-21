package server_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/x500x/local-mcp-go/internal/core"
)

var csrfInputRe = regexp.MustCompile(`name="csrf_token"\s+value="([^"]+)"`)

func TestOAuthSessionConsentCSRFAndGrantRevocation(t *testing.T) {
	srv, _, secret := setupTestServer(t)
	h := srv.Handler()

	// 1. Login to UI to obtain lmcp_ui_sess owner cookie.
	loginBody, _ := json.Marshal(map[string]string{"secretKey": secret})
	loginReq := httptest.NewRequest(http.MethodPost, "/api/ui/login", bytes.NewReader(loginBody))
	loginReq.Header.Set("Content-Type", "application/json")
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("UI login failed: %d %s", loginRec.Code, loginRec.Body.String())
	}
	var uiCookie *http.Cookie
	for _, c := range loginRec.Result().Cookies() {
		if c.Name == "lmcp_ui_sess" {
			uiCookie = c
			break
		}
	}
	if uiCookie == nil {
		t.Fatalf("expected lmcp_ui_sess cookie after UI login")
	}

	// 2. Register an OAuth client.
	regBody := `{"client_name":"TestClient","redirect_uris":["http://127.0.0.1:9999/cb"]}`
	regReq := httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(regBody))
	regReq.Header.Set("Content-Type", "application/json")
	regRec := httptest.NewRecorder()
	h.ServeHTTP(regRec, regReq)
	if regRec.Code != http.StatusCreated {
		t.Fatalf("oauth register failed: %d %s", regRec.Code, regRec.Body.String())
	}
	var regResp map[string]any
	_ = json.Unmarshal(regRec.Body.Bytes(), &regResp)
	clientID := regResp["client_id"].(string)

	// 3. GET /oauth/authorize with logged-in cookie should include CSRF token & security headers.
	verifier := "pkce-verifier-1234567890abcdef"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	authURL := "/oauth/authorize?client_id=" + url.QueryEscape(clientID) +
		"&redirect_uri=" + url.QueryEscape("http://127.0.0.1:9999/cb") +
		"&state=st1&code_challenge=" + url.QueryEscape(challenge) +
		"&code_challenge_method=S256"
	getReq := httptest.NewRequest(http.MethodGet, authURL, nil)
	getReq.AddCookie(uiCookie)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /oauth/authorize failed: %d", getRec.Code)
	}
	if getRec.Header().Get("Cache-Control") != "no-store" || getRec.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatalf("missing OAuth security headers: %+v", getRec.Header())
	}
	m := csrfInputRe.FindStringSubmatch(getRec.Body.String())
	if len(m) < 2 {
		t.Fatalf("expected csrf_token in logged-in OAuth consent page")
	}
	csrfToken := m[1]

	// 4. Cross-origin (Origin: null) and invalid CSRF must be rejected with 403.
	form := url.Values{
		"client_id":             {clientID},
		"redirect_uri":          {"http://127.0.0.1:9999/cb"},
		"state":                 {"st1"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"scope":                 {"local.read"},
		"csrf_token":            {csrfToken},
		"approve":               {"1"},
	}
	nullOriginReq := httptest.NewRequest(http.MethodPost, "/oauth/authorize", strings.NewReader(form.Encode()))
	nullOriginReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	nullOriginReq.Header.Set("Origin", "null")
	nullOriginReq.AddCookie(uiCookie)
	nullOriginRec := httptest.NewRecorder()
	h.ServeHTTP(nullOriginRec, nullOriginReq)
	if nullOriginRec.Code != http.StatusForbidden {
		t.Fatalf("expected Origin: null OAuth consent POST to fail with 403, got %d", nullOriginRec.Code)
	}

	// 5. Deny (approve=0) should redirect with error=access_denied.
	denyForm := url.Values{}
	for k, v := range form {
		denyForm[k] = v
	}
	denyForm.Set("approve", "0")
	denyReq := httptest.NewRequest(http.MethodPost, "/oauth/authorize", strings.NewReader(denyForm.Encode()))
	denyReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	denyReq.Header.Set("Sec-Fetch-Site", "same-origin")
	denyReq.AddCookie(uiCookie)
	denyRec := httptest.NewRecorder()
	h.ServeHTTP(denyRec, denyReq)
	if denyRec.Code != http.StatusFound || !strings.Contains(denyRec.Header().Get("Location"), "error=access_denied") {
		t.Fatalf("expected deny redirect with access_denied, got %d loc=%q", denyRec.Code, denyRec.Header().Get("Location"))
	}

	// 6. Approve (approve=1) without secret_key -> exchange code -> verify MCP works -> revoke -> verify 401.
	okReq := httptest.NewRequest(http.MethodPost, "/oauth/authorize", strings.NewReader(form.Encode()))
	okReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	okReq.Header.Set("Sec-Fetch-Site", "same-origin")
	okReq.AddCookie(uiCookie)
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusFound {
		t.Fatalf("expected 302 on session approve, got %d %s", okRec.Code, okRec.Body.String())
	}
	loc, _ := url.Parse(okRec.Header().Get("Location"))
	code := loc.Query().Get("code")
	if code == "" {
		t.Fatalf("expected authorization code in redirect %q", loc.String())
	}

	tokForm := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"code_verifier": {verifier},
		"redirect_uri":  {"http://127.0.0.1:9999/cb"},
	}
	tokReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(tokForm.Encode()))
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokRec := httptest.NewRecorder()
	h.ServeHTTP(tokRec, tokReq)
	if tokRec.Code != http.StatusOK {
		t.Fatalf("token exchange failed: %d %s", tokRec.Code, tokRec.Body.String())
	}
	var tokResp map[string]any
	_ = json.Unmarshal(tokRec.Body.Bytes(), &tokResp)
	accessToken := tokResp["access_token"].(string)
	if tokResp["scope"] != core.OAuthScopeRead {
		t.Fatalf("expected default scope %q, got %v", core.OAuthScopeRead, tokResp["scope"])
	}

	// Token should authenticate /mcp.
	mcpPayload := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	mcpReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(mcpPayload))
	mcpReq.Header.Set("Content-Type", "application/json")
	mcpReq.Header.Set("Authorization", "Bearer "+accessToken)
	mcpRec := httptest.NewRecorder()
	h.ServeHTTP(mcpRec, mcpReq)
	if mcpRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /mcp with active OAuth token, got %d", mcpRec.Code)
	}

	// List grants via /api/ui/oauth/grants and revoke.
	listReq := httptest.NewRequest(http.MethodGet, "/api/ui/oauth/grants", nil)
	listReq.AddCookie(uiCookie)
	listRec := httptest.NewRecorder()
	h.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/ui/oauth/grants failed: %d", listRec.Code)
	}
	var listResp struct {
		Grants []core.OAuthGrant `json:"grants"`
	}
	_ = json.Unmarshal(listRec.Body.Bytes(), &listResp)
	if len(listResp.Grants) != 1 {
		t.Fatalf("expected 1 persisted OAuth grant, got %d", len(listResp.Grants))
	}

	revBody, _ := json.Marshal(map[string]any{"grantId": listResp.Grants[0].GrantID})
	revReq := httptest.NewRequest(http.MethodPost, "/api/ui/oauth/grants/revoke", bytes.NewReader(revBody))
	revReq.Header.Set("Content-Type", "application/json")
	revReq.AddCookie(uiCookie)
	revRec := httptest.NewRecorder()
	h.ServeHTTP(revRec, revReq)
	if revRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ui/oauth/grants/revoke failed: %d %s", revRec.Code, revRec.Body.String())
	}

	// Revoked token must immediately fail with 401 on /mcp.
	mcpReq2 := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(mcpPayload))
	mcpReq2.Header.Set("Content-Type", "application/json")
	mcpReq2.Header.Set("Authorization", "Bearer "+accessToken)
	mcpRec2 := httptest.NewRecorder()
	h.ServeHTTP(mcpRec2, mcpReq2)
	if mcpRec2.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after revoking OAuth grant, got %d", mcpRec2.Code)
	}

	// Sensitive path guard must cover oauth-grants.json.
	if !core.IsSensitivePath("C:/tmp/.mcp-artifacts/oauth-grants.json") {
		t.Fatalf("expected oauth-grants.json to be blocked by IsSensitivePath")
	}
}
