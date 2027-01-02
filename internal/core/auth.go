package core

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/x500x/local-mcp-go/internal/i18n"
)

const (
	uiCookieName                   = "lmcp_ui_sess"
	uiSessionTTL                   = 30 * 24 * time.Hour
	uiRefreshThreshold             = 7 * 24 * time.Hour
	wsTicketTTL                    = 2 * time.Minute
	maxLoginFailures               = 10
	loginLockoutDuration           = 10 * time.Minute
	oauthRegisterWindow            = 60 * time.Second
	maxOAuthRegistrationsPerWindow = 20
	pendingOAuthClientTTL          = 30 * time.Minute
	maxOAuthClients                = 256
)

// AuthContext represents an authenticated caller identity.
type AuthContext struct {
	Kind              string          `json:"kind"` // "anonymous", "local", "secret-key", "oauth", "ui-cookie"
	Token             string          `json:"-"`
	SessionID         string          `json:"sessionId,omitempty"`
	CallerID          string          `json:"callerId,omitempty"`
	ClientName        string          `json:"clientName,omitempty"`
	UserAgent         string          `json:"-"`
	IsCloudTextBridge bool            `json:"-"`
	Scope             string          `json:"scope,omitempty"`
	GrantID           string          `json:"grantId,omitempty"`
	Ctx               context.Context `json:"-"`
}

// LookupCallerClientName resolves an OAuth client's human-readable name from GrantID or CallerID when available.
func (a *AuthService) LookupCallerClientName(ctx AuthContext) string {
	if ctx.ClientName != "" {
		return ctx.ClientName
	}
	if a == nil {
		return ""
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if ctx.GrantID != "" {
		if g, ok := a.grants[ctx.GrantID]; ok && g.ClientName != "" {
			return g.ClientName
		}
	}
	if ctx.CallerID != "" {
		if c, ok := a.clients[ctx.CallerID]; ok && c.ClientName != "" {
			return c.ClientName
		}
	}
	return ""
}

// MCPSession tracks an active MCP session ID for SSE notifications and client capability hints.
type MCPSession struct {
	ID         string
	CreatedAt  time.Time
	AuthKind   string
	ClientName string
	UserAgent  string
}

type oauthClient struct {
	ClientID         string   `json:"client_id"`
	ClientName       string   `json:"client_name,omitempty"`
	RedirectURIs     []string `json:"redirect_uris"`
	CreatedAt        time.Time
	PendingExpiresAt time.Time // zero once authorized; pending clients expire after TTL
}

type oauthCode struct {
	Code                string
	ClientID            string
	ClientName          string
	RedirectURI         string
	CodeChallenge       string
	CodeChallengeMethod string
	Scope               string
	GrantID             string
	ExpiresAt           time.Time
}

type oauthToken struct {
	AccessToken string
	ClientID    string
	Scope       string
	GrantID     string
	IssuedAt    time.Time
	ExpiresAt   time.Time
}

type wsTicket struct {
	Token     string
	ExpiresAt time.Time
}

type ipFailState struct {
	Count       int
	LockedUntil time.Time
}

// AuthService provides MCP/UI authentication, OAuth 2.1, HMAC cookies, and rate limiting.
type AuthService struct {
	config *RuntimeConfig

	mu            sync.RWMutex
	clients       map[string]oauthClient
	regTimestamps []time.Time
	codes         map[string]oauthCode
	tokens        map[string]oauthToken
	grants        map[string]OAuthGrant
	grantsFP      string
	revokedBefore time.Time
	mcpSessions   map[string]MCPSession
	wsTickets     map[string]wsTicket
	failByIP      map[string]*ipFailState
}

// NewAuthService creates a new AuthService bound to config.
func NewAuthService(config *RuntimeConfig) *AuthService {
	a := &AuthService{
		config:      config,
		clients:     make(map[string]oauthClient),
		codes:       make(map[string]oauthCode),
		tokens:      make(map[string]oauthToken),
		grants:      make(map[string]OAuthGrant),
		mcpSessions: make(map[string]MCPSession),
		wsTickets:   make(map[string]wsTicket),
		failByIP:    make(map[string]*ipFailState),
	}
	a.mu.Lock()
	a.loadGrantsLocked()
	a.mu.Unlock()
	config.OnSecretRotated(func(_ SecretRotationEvent) {
		a.mu.Lock()
		a.failByIP = make(map[string]*ipFailState)
		a.tokens = make(map[string]oauthToken)
		a.grants = make(map[string]OAuthGrant)
		a.revokedBefore = time.Now()
		a.wsTickets = make(map[string]wsTicket)
		a.saveGrantsLocked()
		a.mu.Unlock()
	})
	return a
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func randomBase64URL(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func constantTimeEquals(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// IsTrustedMobileOrigin allows Capacitor / Ionic / mobile app origins.
func IsTrustedMobileOrigin(origin string) bool {
	o := strings.ToLower(strings.TrimSpace(origin))
	return o == "capacitor://localhost" || o == "ionic://localhost" || o == "http://localhost" || o == "https://localhost"
}

// IsDirectLoopback returns true if the TCP peer is loopback and no proxy forwarded headers exist.
func (a *AuthService) IsDirectLoopback(r *http.Request) bool {
	if r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("CF-Connecting-IP") != "" || r.Header.Get("X-Real-IP") != "" {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// IsLoopbackHostHeader checks that Host header points to localhost / 127.0.0.1 / ::1
// or an explicitly configured local TLS host when LOCAL_HTTPS is enabled.
func (a *AuthService) IsLoopbackHostHeader(r *http.Request) bool {
	h := strings.ToLower(strings.TrimSpace(r.Host))
	if h == "" {
		return true
	}
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	h = strings.Trim(h, "[]")
	if h == "127.0.0.1" || h == "localhost" || h == "::1" {
		return true
	}
	s := a.config.State()
	if s.LocalHTTPS {
		for _, allowed := range s.LocalTLSHosts {
			ah := strings.ToLower(strings.TrimSpace(allowed))
			if hostOnly, _, err := net.SplitHostPort(ah); err == nil {
				ah = hostOnly
			}
			ah = strings.Trim(ah, "[]")
			if ah != "" && h == ah {
				return true
			}
		}
	}
	return false
}

// HasCrossSiteWebOrigin checks if Sec-Fetch-Site or Origin indicates a cross-site browser request.
func (a *AuthService) HasCrossSiteWebOrigin(r *http.Request) bool {
	sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
	if sfs == "cross-site" {
		return true
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil {
		return true
	}
	h := strings.ToLower(u.Hostname())
	return h != "127.0.0.1" && h != "localhost" && h != "::1"
}

// IsTrustedDirectLoopback returns true for trusted direct local requests.
func (a *AuthService) IsTrustedDirectLoopback(r *http.Request) bool {
	return a.IsDirectLoopback(r) && a.IsLoopbackHostHeader(r) && !a.HasCrossSiteWebOrigin(r)
}

// ClientIP returns the caller's IP address for rate limiting.
// Forwarded headers are only trusted when the direct TCP peer is loopback or private (local reverse proxy / tunnel).
func (a *AuthService) ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = strings.TrimSpace(r.RemoteAddr)
	}
	peerIP := net.ParseIP(strings.Trim(host, "[]"))
	trustProxy := peerIP != nil && (peerIP.IsLoopback() || peerIP.IsPrivate() || peerIP.IsLinkLocalUnicast())
	if trustProxy {
		if cf := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cf != "" {
			return cf
		}
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			if idx := strings.IndexByte(xff, ','); idx > 0 {
				return strings.TrimSpace(xff[:idx])
			}
			return xff
		}
	}
	return host
}

type reqBasePathCtxKey struct{}

// WithRequestBasePath attaches a stripped mount basePath (e.g. "/a") to r's context.
func WithRequestBasePath(r *http.Request, basePath string) *http.Request {
	if basePath == "" {
		return r
	}
	return r.WithContext(context.WithValue(r.Context(), reqBasePathCtxKey{}, basePath))
}

// RequestBasePath returns the mount basePath stripped from the incoming request, or "".
func RequestBasePath(r *http.Request) string {
	if r == nil {
		return ""
	}
	if v, ok := r.Context().Value(reqBasePathCtxKey{}).(string); ok {
		return v
	}
	return ""
}

// PublicBaseURL returns the external origin plus any configured mount basePath (e.g. "https://mcp.example.com/a").
func (a *AuthService) PublicBaseURL(r *http.Request) string {
	origin := a.PublicOrigin(r)
	if bp := RequestBasePath(r); bp != "" {
		return origin + bp
	}
	if bp := a.config.State().PublicBasePath(); bp != "" {
		return origin + bp
	}
	return origin
}

func hasForwardedHeaders(r *http.Request) bool {
	if r == nil {
		return false
	}
	for _, h := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-IP", "CF-Connecting-IP", "Forwarded"} {
		if strings.TrimSpace(r.Header.Get(h)) != "" {
			return true
		}
	}
	return false
}

func isTrustedDirectHost(rawHost string, s ConfigState, r *http.Request, isTLS bool) bool {
	h := strings.ToLower(strings.TrimSpace(rawHost))
	if h == "" {
		return false
	}
	hostname := h
	portStr := ""
	if hostOnly, p, err := net.SplitHostPort(h); err == nil {
		hostname = hostOnly
		portStr = p
	} else if strings.Count(h, ":") == 1 {
		// Malformed host:port
		return false
	}
	hostname = strings.Trim(hostname, "[]")

	// Determine expected listener port from active socket if available, else configured Port.
	expectedPort := s.Port
	if r != nil {
		if addr, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok && addr != nil {
			if _, p, err := net.SplitHostPort(addr.String()); err == nil {
				if parsed, err := strconv.Atoi(p); err == nil && parsed > 0 {
					expectedPort = parsed
				}
			}
		}
	}
	if portStr == "" {
		if (isTLS && expectedPort != 443) || (!isTLS && expectedPort != 80) {
			return false
		}
	} else {
		p, err := strconv.Atoi(portStr)
		if err != nil || p != expectedPort {
			return false
		}
	}

	if hostname == "127.0.0.1" || hostname == "localhost" || hostname == "::1" {
		return true
	}
	bindHost := strings.ToLower(strings.Trim(strings.TrimSpace(s.Host), "[]"))
	if bindHost != "" && bindHost != "0.0.0.0" && bindHost != "::" && hostname == bindHost {
		return true
	}
	if s.LocalHTTPS {
		for _, allowed := range s.LocalTLSHosts {
			ah := strings.ToLower(strings.TrimSpace(allowed))
			if hostOnly, _, err := net.SplitHostPort(ah); err == nil {
				ah = hostOnly
			}
			ah = strings.Trim(ah, "[]")
			if ah != "" && hostname == ah {
				return true
			}
		}
	}
	return false
}

// PublicOrigin returns the trusted external https/http origin for OAuth metadata & links.
// When proxy/forwarded headers are present without a configured PublicMcpURL, untrusted
// Host and X-Forwarded-* headers are ignored and a loopback origin is returned instead.
func (a *AuthService) PublicOrigin(r *http.Request) string {
	s := a.config.State()
	if s.PublicMcpURL != "" {
		if u, err := url.Parse(s.PublicMcpURL); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
			return u.Scheme + "://" + u.Host
		}
	}
	isTLS := r != nil && r.TLS != nil
	scheme := "http"
	if isTLS {
		scheme = "https"
	}
	fallback := fmt.Sprintf("%s://127.0.0.1:%d", scheme, s.Port)
	if r == nil || hasForwardedHeaders(r) {
		return fallback
	}
	host := strings.TrimSpace(r.Host)
	if !isTrustedDirectHost(host, s, r, isTLS) {
		return fallback
	}
	return scheme + "://" + host
}

// ExtractBearerToken extracts a Bearer token from Authorization header.
func (a *AuthService) ExtractBearerToken(r *http.Request) string {
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authz) > 7 && strings.EqualFold(authz[:7], "Bearer ") {
		return strings.TrimSpace(authz[7:])
	}
	return ""
}

// ExtractSecretKey extracts secret-key from query params, headers, or Bearer token.
func (a *AuthService) ExtractSecretKey(r *http.Request) string {
	if k := strings.TrimSpace(r.URL.Query().Get("secret-key")); k != "" {
		return k
	}
	if k := strings.TrimSpace(r.URL.Query().Get("key")); k != "" {
		return k
	}
	if k := strings.TrimSpace(r.Header.Get("X-Local-MCP-Key")); k != "" {
		return k
	}
	if k := strings.TrimSpace(r.Header.Get("X-Secret-Key")); k != "" {
		return k
	}
	return a.ExtractBearerToken(r)
}

// HasValidSecretKey checks whether the request carries the active SECRET_KEY.
func (a *AuthService) HasValidSecretKey(r *http.Request) bool {
	s := a.config.State()
	cand := a.ExtractSecretKey(r)
	return constantTimeEquals(cand, s.SecretKey)
}

// ValidateSecretKeyString compares an arbitrary key string (or pasted URL) against SECRET_KEY.
func (a *AuthService) ValidateSecretKeyString(raw string) bool {
	s := a.config.State()
	trimmed := strings.TrimSpace(raw)
	if constantTimeEquals(trimmed, s.SecretKey) {
		return true
	}
	// Support pasting full connector URL containing ?secret-key=... or #k=...
	if strings.Contains(trimmed, "://") {
		if u, err := url.Parse(trimmed); err == nil {
			if constantTimeEquals(u.Query().Get("secret-key"), s.SecretKey) {
				return true
			}
			if strings.HasPrefix(u.Fragment, "k=") {
				if constantTimeEquals(strings.TrimPrefix(u.Fragment, "k="), s.SecretKey) {
					return true
				}
			}
		}
	}
	return false
}

// VerifyControlPin verifies an optional control_pin for destructive operations under OAuth.
func (a *AuthService) VerifyControlPin(authCtx AuthContext, pin string) error {
	if authCtx.Kind == "secret-key" || authCtx.Kind == "local" || authCtx.Kind == "ui-cookie" || authCtx.Kind == "stdio" {
		return nil
	}
	s := a.config.State()
	if !a.config.HasConfiguredControlPin() {
		return nil
	}
	if !constantTimeEquals(strings.TrimSpace(pin), s.ControlPin) {
		return fmt.Errorf("invalid or missing control_pin")
	}
	return nil
}

// AuthenticateRequest resolves the caller's AuthContext for MCP & API routes.
func (a *AuthService) AuthenticateRequest(r *http.Request) AuthContext {
	s := a.config.State()
	if s.ConnectionMode == "local" && a.IsTrustedDirectLoopback(r) {
		return AuthContext{Kind: "local", CallerID: "local"}
	}
	if a.HasValidSecretKey(r) {
		return AuthContext{Kind: "secret-key", Token: s.SecretKey, CallerID: "secret-key"}
	}
	if bearer := a.ExtractBearerToken(r); bearer != "" {
		a.mu.RLock()
		tok, ok := a.tokens[bearer]
		a.mu.RUnlock()
		if ok && time.Now().Before(tok.ExpiresAt) && !a.IsOAuthGrantRevokedAt(tok.GrantID, tok.IssuedAt) {
			return AuthContext{Kind: "oauth", Token: bearer, CallerID: tok.ClientID, Scope: tok.Scope, GrantID: tok.GrantID}
		}
		if tok, ok := a.verifyStatelessOAuthToken(bearer); ok {
			return AuthContext{Kind: "oauth", Token: bearer, CallerID: tok.ClientID, Scope: tok.Scope, GrantID: tok.GrantID}
		}
	}
	if ok, _ := a.VerifyUISessionCookie(r); ok {
		return AuthContext{Kind: "ui-cookie", CallerID: "ui"}
	}
	return AuthContext{Kind: "anonymous"}
}

// --- 30-day HttpOnly HMAC Sliding Session Cookie ---

func (a *AuthService) signUICookiePayload(expUnix int64) string {
	s := a.config.State()
	payload := fmt.Sprintf("v1.%d", expUnix)
	mac := hmac.New(sha256.New, []byte("lmcp-ui:"+s.SecretKey))
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payload + "." + sig
}

// IssueUISessionCookie sets a 30-day HttpOnly HMAC cookie bound to the current SECRET_KEY.
func (a *AuthService) IssueUISessionCookie(w http.ResponseWriter, r *http.Request) {
	exp := time.Now().Add(uiSessionTTL)
	val := a.signUICookiePayload(exp.Unix())
	secure := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	cookiePath := "/"
	if bp := RequestBasePath(r); bp != "" {
		cookiePath = bp
	}
	http.SetCookie(w, &http.Cookie{
		Name:     uiCookieName,
		Value:    val,
		Path:     cookiePath,
		Expires:  exp,
		MaxAge:   int(uiSessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// ClearUISessionCookie clears the UI session cookie.
func (a *AuthService) ClearUISessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     uiCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

// ClearUISessionCookieForRequest clears the UI session cookie for both the request's
// mount basePath (if any) and the root path.
func (a *AuthService) ClearUISessionCookieForRequest(w http.ResponseWriter, r *http.Request) {
	if bp := RequestBasePath(r); bp != "" {
		http.SetCookie(w, &http.Cookie{
			Name:     uiCookieName,
			Value:    "",
			Path:     bp,
			MaxAge:   -1,
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
		})
	}
	a.ClearUISessionCookie(w)
}

// VerifyUISessionCookie validates the HMAC session cookie and indicates whether it should be refreshed.
func (a *AuthService) VerifyUISessionCookie(r *http.Request) (valid bool, shouldRefresh bool) {
	c, err := r.Cookie(uiCookieName)
	if err != nil || c.Value == "" {
		return false, false
	}
	parts := strings.Split(c.Value, ".")
	if len(parts) != 3 || parts[0] != "v1" {
		return false, false
	}
	expUnix, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return false, false
	}
	exp := time.Unix(expUnix, 0)
	if time.Now().After(exp) {
		return false, false
	}
	expected := a.signUICookiePayload(expUnix)
	if !constantTimeEquals(c.Value, expected) {
		return false, false
	}
	return true, time.Until(exp) < (uiSessionTTL - uiRefreshThreshold)
}

// --- IP Rate Limiting for Login ---

// CheckLoginRateLimit returns (allowed, retryAfterSeconds).
func (a *AuthService) CheckLoginRateLimit(ip string) (bool, int) {
	a.mu.RLock()
	st, ok := a.failByIP[ip]
	a.mu.RUnlock()
	if !ok || st.LockedUntil.IsZero() {
		return true, 0
	}
	if time.Now().Before(st.LockedUntil) {
		return false, int(time.Until(st.LockedUntil).Seconds()) + 1
	}
	return true, 0
}

// RecordLoginResult updates rate-limit counters for ip.
func (a *AuthService) RecordLoginResult(ip string, success bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if success {
		delete(a.failByIP, ip)
		return
	}
	st, ok := a.failByIP[ip]
	if !ok {
		st = &ipFailState{}
		a.failByIP[ip] = st
	} else if !st.LockedUntil.IsZero() && !time.Now().Before(st.LockedUntil) {
		st.Count = 0
		st.LockedUntil = time.Time{}
	}
	st.Count++
	if st.Count >= maxLoginFailures {
		st.LockedUntil = time.Now().Add(loginLockoutDuration)
	}
}

// --- WebSocket Ticket ---

// IssueWSTicket creates a short-lived one-time WebSocket/SSE ticket.
func (a *AuthService) IssueWSTicket() string {
	tok := randomBase64URL(24)
	a.mu.Lock()
	now := time.Now()
	for k, v := range a.wsTickets {
		if now.After(v.ExpiresAt) {
			delete(a.wsTickets, k)
		}
	}
	a.wsTickets[tok] = wsTicket{Token: tok, ExpiresAt: now.Add(wsTicketTTL)}
	a.mu.Unlock()
	return tok
}

// ConsumeWSTicket validates and consumes a one-time WS ticket.
func (a *AuthService) ConsumeWSTicket(tok string) bool {
	if tok == "" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	v, ok := a.wsTickets[tok]
	delete(a.wsTickets, tok)
	if !ok || time.Now().After(v.ExpiresAt) {
		return false
	}
	return true
}

// --- MCP Sessions ---

// CreateMCPSession creates and registers a new MCP session ID, pruning stale entries.
func (a *AuthService) CreateMCPSession(authKind string) MCPSession {
	return a.CreateMCPSessionWithClient(authKind, "", "")
}

// CreateMCPSessionWithClient creates and registers an MCP session recording clientInfo.name and User-Agent.
func (a *AuthService) CreateMCPSessionWithClient(authKind, clientName, userAgent string) MCPSession {
	now := time.Now().UTC()
	sess := MCPSession{
		ID:         "lmcp_sid_" + randomBase64URL(9),
		CreatedAt:  now,
		AuthKind:   authKind,
		ClientName: strings.TrimSpace(clientName),
		UserAgent:  strings.TrimSpace(userAgent),
	}
	a.mu.Lock()
	if len(a.mcpSessions) >= 64 {
		cutoff := now.Add(-24 * time.Hour)
		var oldestID string
		var oldestAt time.Time
		for id, s := range a.mcpSessions {
			if s.CreatedAt.Before(cutoff) {
				delete(a.mcpSessions, id)
				continue
			}
			if oldestID == "" || s.CreatedAt.Before(oldestAt) {
				oldestID = id
				oldestAt = s.CreatedAt
			}
		}
		if len(a.mcpSessions) >= 256 && oldestID != "" {
			delete(a.mcpSessions, oldestID)
		}
	}
	a.mcpSessions[sess.ID] = sess
	a.mu.Unlock()
	return sess
}

// LookupMCPSession returns a registered MCP session by ID.
func (a *AuthService) LookupMCPSession(id string) (MCPSession, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	s, ok := a.mcpSessions[id]
	return s, ok
}

// HasRecentGeminiCloudSession reports whether any non-expired MCP session on this server
// was initialized by a Gemini Cloud / Google cloud MCP connector (covers stateless HTTP proxies
// that strip Mcp-Session-Id and rewrite User-Agent on subsequent tools/call requests).
func (a *AuthService) HasRecentGeminiCloudSession() bool {
	if a == nil {
		return false
	}
	cutoff := time.Now().UTC().Add(-12 * time.Hour)
	a.mu.RLock()
	defer a.mu.RUnlock()
	for _, s := range a.mcpSessions {
		if s.CreatedAt.After(cutoff) && isGeminiCloudClient(s.ClientName, s.UserAgent) {
			return true
		}
	}
	return false
}

// DeleteMCPSession removes a terminated MCP session ID.
func (a *AuthService) DeleteMCPSession(id string) {
	if id == "" {
		return
	}
	a.mu.Lock()
	delete(a.mcpSessions, id)
	a.mu.Unlock()
}

// --- OAuth 2.1 Endpoints ---

// ProtectedResourceMetadata returns RFC 9728 OAuth protected resource metadata.
func (a *AuthService) ProtectedResourceMetadata(r *http.Request) map[string]any {
	base := a.PublicBaseURL(r)
	s := a.config.State()
	return map[string]any{
		"resource":                 base + s.McpPath,
		"authorization_servers":    []string{base},
		"bearer_methods_supported": []string{"header"},
	}
}

// OAuthMetadata returns RFC 8414 OAuth Authorization Server metadata.
func (a *AuthService) OAuthMetadata(r *http.Request) map[string]any {
	base := a.PublicBaseURL(r)
	return map[string]any{
		"issuer":                                base,
		"authorization_endpoint":                base + "/oauth/authorize",
		"token_endpoint":                        base + "/oauth/token",
		"registration_endpoint":                 base + "/oauth/register",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code"},
		"token_endpoint_auth_methods_supported": []string{"none"},
		"code_challenge_methods_supported":      []string{"S256"},
	}
}

func (a *AuthService) pruneExpiredPendingClientsLocked(now time.Time) {
	for id, c := range a.clients {
		if !c.PendingExpiresAt.IsZero() && !now.Before(c.PendingExpiresAt) {
			delete(a.clients, id)
		}
	}
}

// HandleRegister implements OAuth 2.0 Dynamic Client Registration (RFC 7591) with rate limiting,
// capacity caps, and pending-client TTL expiry.
func (a *AuthService) HandleRegister(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	a.mu.Lock()
	cutoff := now.Add(-oauthRegisterWindow)
	kept := a.regTimestamps[:0]
	for _, ts := range a.regTimestamps {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	a.regTimestamps = kept
	if len(a.regTimestamps) >= maxOAuthRegistrationsPerWindow {
		retryAfter := int(time.Until(a.regTimestamps[0].Add(oauthRegisterWindow)).Seconds()) + 1
		if retryAfter < 1 {
			retryAfter = 1
		}
		a.mu.Unlock()
		hdrs := CORSHeaders()
		hdrs["Retry-After"] = strconv.Itoa(retryAfter)
		SendJSON(w, http.StatusTooManyRequests, map[string]any{
			"error":             "temporarily_unavailable",
			"error_description": "Too many OAuth client registration requests.",
		}, hdrs)
		return
	}
	a.regTimestamps = append(a.regTimestamps, now)
	a.mu.Unlock()

	body, err := io.ReadAll(io.LimitReader(r.Body, 64*1024))
	if err != nil {
		SendJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_request"}, nil)
		return
	}
	var payload struct {
		ClientName   string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || len(payload.RedirectURIs) == 0 {
		SendJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_client_metadata"}, nil)
		return
	}
	cid := "lmcp_cli_" + randomHex(12)
	client := oauthClient{
		ClientID:         cid,
		ClientName:       payload.ClientName,
		RedirectURIs:     payload.RedirectURIs,
		CreatedAt:        now,
		PendingExpiresAt: now.Add(pendingOAuthClientTTL),
	}
	a.mu.Lock()
	a.pruneExpiredPendingClientsLocked(now)
	if len(a.clients) >= maxOAuthClients {
		a.mu.Unlock()
		SendJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error":             "temporarily_unavailable",
			"error_description": "OAuth client capacity reached.",
		}, CORSHeaders())
		return
	}
	a.clients[cid] = client
	a.mu.Unlock()

	SendJSON(w, http.StatusCreated, map[string]any{
		"client_id":                  cid,
		"client_name":                client.ClientName,
		"redirect_uris":              client.RedirectURIs,
		"token_endpoint_auth_method": "none",
		"grant_types":                []string{"authorization_code"},
		"response_types":             []string{"code"},
	}, CORSHeaders())
}

// HandleAuthorize implements GET/POST /oauth/authorize.
func (a *AuthService) HandleAuthorize(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")

	q := r.URL.Query()
	clientID := q.Get("client_id")
	redirectURI := q.Get("redirect_uri")
	state := q.Get("state")
	codeChallenge := q.Get("code_challenge")
	codeChallengeMethod := q.Get("code_challenge_method")
	scope := NormalizeOAuthScope(q.Get("scope"))

	loggedIn, _ := a.VerifyUISessionCookie(r)
	cookieVal := ""
	if loggedIn {
		cookieVal = a.uiCookieRawValue(r)
	}

	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		if v := r.FormValue("client_id"); v != "" {
			clientID = v
		}
		if v := r.FormValue("redirect_uri"); v != "" {
			redirectURI = v
		}
		if v := r.FormValue("state"); v != "" {
			state = v
		}
		if v := r.FormValue("code_challenge"); v != "" {
			codeChallenge = v
		}
		if v := r.FormValue("code_challenge_method"); v != "" {
			codeChallengeMethod = v
		}
		if v := r.FormValue("scope"); v != "" {
			scope = NormalizeOAuthScope(v)
		}

		secret := r.FormValue("secret_key")
		pin := r.FormValue("control_pin")
		approve := strings.TrimSpace(r.FormValue("approve"))
		usedSessionAuth := false

		if loggedIn && strings.TrimSpace(secret) == "" {
			if !a.isStrictSameOriginOAuthPost(r) {
				SendJSON(w, http.StatusForbidden, map[string]any{"error": "access_denied", "error_description": "Cross-origin OAuth consent rejected."}, nil)
				return
			}
			if !a.verifyOAuthCSRF(r.FormValue("csrf_token"), cookieVal, clientID, redirectURI, state, codeChallenge, scope) {
				SendJSON(w, http.StatusForbidden, map[string]any{"error": "invalid_request", "error_description": "Invalid or missing CSRF token."}, nil)
				return
			}
			usedSessionAuth = true
		} else {
			ip := a.ClientIP(r)
			if ok, retry := a.CheckLoginRateLimit(ip); !ok {
				SendJSON(w, http.StatusTooManyRequests, map[string]any{"error": fmt.Sprintf("Too many attempts, retry in %ds", retry)}, nil)
				return
			}
			if !a.ValidateSecretKeyString(secret) {
				a.RecordLoginResult(ip, false)
				st := a.config.State()
				lang := i18n.ResolveRequest(st.UILanguage, r)
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(http.StatusUnauthorized)
				csrfTok := ""
				if loggedIn {
					csrfTok = a.signOAuthCSRF(cookieVal, clientID, redirectURI, state, codeChallenge, scope)
				}
				_, _ = w.Write([]byte(RenderOAuthAuthorizePageWithSession(st.ServerName, clientID, redirectURI, state, codeChallenge, codeChallengeMethod, scope, csrfTok, loggedIn, i18n.TLang(lang, "page.oauth.err_invalid_secret"), lang)))
				return
			}
			if a.config.State().RequireOAuthApprovalPin && a.config.HasConfiguredControlPin() && !constantTimeEquals(pin, a.config.State().ControlPin) {
				a.RecordLoginResult(ip, false)
				st := a.config.State()
				lang := i18n.ResolveRequest(st.UILanguage, r)
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(http.StatusUnauthorized)
				csrfTok := ""
				if loggedIn {
					csrfTok = a.signOAuthCSRF(cookieVal, clientID, redirectURI, state, codeChallenge, scope)
				}
				_, _ = w.Write([]byte(RenderOAuthAuthorizePageWithSession(st.ServerName, clientID, redirectURI, state, codeChallenge, codeChallengeMethod, scope, csrfTok, loggedIn, i18n.TLang(lang, "page.oauth.err_invalid_pin"), lang)))
				return
			}
			a.RecordLoginResult(ip, true)
		}

		redir, err := url.Parse(strings.TrimSpace(redirectURI))
		scheme := ""
		if err == nil {
			scheme = strings.ToLower(redir.Scheme)
		}
		if err != nil || scheme == "" || scheme == "javascript" || scheme == "data" || scheme == "vbscript" {
			SendJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_redirect_uri"}, nil)
			return
		}
		clientName := ""
		if clientID != "" {
			nowCheck := time.Now().UTC()
			a.mu.Lock()
			a.pruneExpiredPendingClientsLocked(nowCheck)
			regClient, registered := a.clients[clientID]
			a.mu.Unlock()
			if registered {
				clientName = regClient.ClientName
				matchedURI := false
				for _, allowedURI := range regClient.RedirectURIs {
					if allowedURI == redirectURI {
						matchedURI = true
						break
					}
				}
				if !matchedURI {
					SendJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_redirect_uri"}, nil)
					return
				}
			}
		}

		if usedSessionAuth && approve == "0" {
			rq := redir.Query()
			rq.Set("error", "access_denied")
			if state != "" {
				rq.Set("state", state)
			}
			redir.RawQuery = rq.Encode()
			http.Redirect(w, r, redir.String(), http.StatusFound)
			return
		}

		code := randomBase64URL(24)
		grantID := "grt_" + randomHex(12)
		now := time.Now()
		a.mu.Lock()
		if clientID != "" {
			if regClient, ok := a.clients[clientID]; ok && !regClient.PendingExpiresAt.IsZero() {
				// Promote pending client to authorized so it is protected from TTL expiry.
				regClient.PendingExpiresAt = time.Time{}
				a.clients[clientID] = regClient
			}
		}
		for k, v := range a.codes {
			if now.After(v.ExpiresAt) {
				delete(a.codes, k)
			}
		}
		a.codes[code] = oauthCode{
			Code:                code,
			ClientID:            clientID,
			ClientName:          clientName,
			RedirectURI:         redirectURI,
			CodeChallenge:       codeChallenge,
			CodeChallengeMethod: codeChallengeMethod,
			Scope:               scope,
			GrantID:             grantID,
			ExpiresAt:           now.Add(5 * time.Minute),
		}
		a.mu.Unlock()

		rq := redir.Query()
		rq.Set("code", code)
		if state != "" {
			rq.Set("state", state)
		}
		redir.RawQuery = rq.Encode()
		http.Redirect(w, r, redir.String(), http.StatusFound)
		return
	}

	st := a.config.State()
	lang := i18n.ResolveRequest(st.UILanguage, r)
	csrfTok := ""
	if loggedIn {
		csrfTok = a.signOAuthCSRF(cookieVal, clientID, redirectURI, state, codeChallenge, scope)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(RenderOAuthAuthorizePageWithSession(st.ServerName, clientID, redirectURI, state, codeChallenge, codeChallengeMethod, scope, csrfTok, loggedIn, "", lang)))
}

// HandleToken implements POST /oauth/token (authorization_code + PKCE S256).
func (a *AuthService) HandleToken(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	grantType := r.FormValue("grant_type")
	code := r.FormValue("code")
	verifier := r.FormValue("code_verifier")
	redirectURI := r.FormValue("redirect_uri")

	if grantType == "" && strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		var j map[string]string
		if json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&j) == nil {
			grantType = j["grant_type"]
			code = j["code"]
			verifier = j["code_verifier"]
			redirectURI = j["redirect_uri"]
		}
	}

	if grantType != "authorization_code" || code == "" {
		SendJSON(w, http.StatusBadRequest, map[string]any{"error": "unsupported_grant_type"}, CORSHeaders())
		return
	}

	a.mu.Lock()
	entry, ok := a.codes[code]
	delete(a.codes, code)
	a.mu.Unlock()

	if !ok || time.Now().After(entry.ExpiresAt) {
		SendJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant"}, CORSHeaders())
		return
	}
	if entry.RedirectURI != "" && entry.RedirectURI != redirectURI {
		SendJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant"}, CORSHeaders())
		return
	}
	if entry.CodeChallenge != "" {
		sum := sha256.Sum256([]byte(verifier))
		computed := base64.RawURLEncoding.EncodeToString(sum[:])
		if !constantTimeEquals(computed, entry.CodeChallenge) {
			SendJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant", "error_description": "PKCE verification failed"}, CORSHeaders())
			return
		}
	}

	ttl := time.Duration(a.config.State().OAuthTokenTTLSeconds) * time.Second
	if ttl <= 0 {
		ttl = 30 * 24 * time.Hour
	}
	now := time.Now().UTC()
	exp := now.Add(ttl)
	grantID := entry.GrantID
	if grantID == "" {
		grantID = "grt_" + randomHex(12)
	}
	scope := NormalizeOAuthScope(entry.Scope)
	accessToken := a.signOAuthTokenV2(entry.ClientID, grantID, scope, now, exp)
	a.mu.Lock()
	a.tokens[accessToken] = oauthToken{
		AccessToken: accessToken,
		ClientID:    entry.ClientID,
		Scope:       scope,
		GrantID:     grantID,
		IssuedAt:    now,
		ExpiresAt:   exp,
	}
	a.mu.Unlock()
	a.recordGrant(OAuthGrant{
		GrantID:    grantID,
		ClientID:   entry.ClientID,
		ClientName: entry.ClientName,
		Scope:      scope,
		CreatedAt:  now,
		ExpiresAt:  exp,
	})

	SendJSON(w, http.StatusOK, map[string]any{
		"access_token": accessToken,
		"token_type":   "Bearer",
		"expires_in":   int(ttl.Seconds()),
		"scope":        scope,
	}, CORSHeaders())
}

// signOAuthTokenV2 mints a stateless HMAC-SHA256 OAuth access token carrying grantId & scope
// so connected remote MCP clients stay authenticated across restarts while supporting
// per-grant revocation and immediate invalidation on SECRET_KEY rotation.
func (a *AuthService) signOAuthTokenV2(clientID, grantID, scope string, iat, exp time.Time) string {
	s := a.config.State()
	cidB64 := base64.RawURLEncoding.EncodeToString([]byte(clientID))
	scopeB64 := base64.RawURLEncoding.EncodeToString([]byte(scope))
	payload := fmt.Sprintf("v2.%d.%d.%s.%s.%s", iat.Unix(), exp.Unix(), cidB64, grantID, scopeB64)
	mac := hmac.New(sha256.New, []byte("lmcp-oauth:"+s.SecretKey))
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return "lmcp_tok_" + payload + "." + sig
}

func (a *AuthService) verifyStatelessOAuthToken(token string) (oauthToken, bool) {
	if strings.HasPrefix(token, "lmcp_tok_v2.") {
		body := strings.TrimPrefix(token, "lmcp_tok_")
		parts := strings.Split(body, ".")
		if len(parts) != 7 || parts[0] != "v2" {
			return oauthToken{}, false
		}
		iatUnix, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			return oauthToken{}, false
		}
		expUnix, err := strconv.ParseInt(parts[2], 10, 64)
		if err != nil {
			return oauthToken{}, false
		}
		now := time.Now()
		exp := time.Unix(expUnix, 0)
		if !now.Before(exp) {
			return oauthToken{}, false
		}
		s := a.config.State()
		payload := strings.Join(parts[:6], ".")
		mac := hmac.New(sha256.New, []byte("lmcp-oauth:"+s.SecretKey))
		mac.Write([]byte(payload))
		expectedSig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
		if !constantTimeEquals(parts[6], expectedSig) {
			return oauthToken{}, false
		}
		cidBytes, err := base64.RawURLEncoding.DecodeString(parts[3])
		if err != nil {
			return oauthToken{}, false
		}
		scopeBytes, err := base64.RawURLEncoding.DecodeString(parts[5])
		if err != nil {
			return oauthToken{}, false
		}
		grantID := parts[4]
		if a.IsOAuthGrantRevokedAt(grantID, time.Unix(iatUnix, 0)) {
			return oauthToken{}, false
		}
		return oauthToken{
			AccessToken: token,
			ClientID:    string(cidBytes),
			GrantID:     grantID,
			Scope:       NormalizeOAuthScope(string(scopeBytes)),
			ExpiresAt:   exp,
		}, true
	}
	if !strings.HasPrefix(token, "lmcp_tok_v1.") {
		return oauthToken{}, false
	}
	body := strings.TrimPrefix(token, "lmcp_tok_")
	parts := strings.Split(body, ".")
	if len(parts) != 5 || parts[0] != "v1" {
		return oauthToken{}, false
	}
	iatUnix, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return oauthToken{}, false
	}
	expUnix, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return oauthToken{}, false
	}
	now := time.Now()
	exp := time.Unix(expUnix, 0)
	if !now.Before(exp) {
		return oauthToken{}, false
	}
	a.mu.RLock()
	revokedBefore := a.revokedBefore
	a.mu.RUnlock()
	if !revokedBefore.IsZero() && !time.Unix(iatUnix, 0).After(revokedBefore) {
		return oauthToken{}, false
	}
	s := a.config.State()
	payload := parts[0] + "." + parts[1] + "." + parts[2] + "." + parts[3]
	mac := hmac.New(sha256.New, []byte("lmcp-oauth:"+s.SecretKey))
	mac.Write([]byte(payload))
	expectedSig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !constantTimeEquals(parts[4], expectedSig) {
		return oauthToken{}, false
	}
	cidBytes, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil {
		return oauthToken{}, false
	}
	return oauthToken{
		AccessToken: token,
		ClientID:    string(cidBytes),
		Scope:       OAuthScopeRead,
		ExpiresAt:   exp,
	}, true
}
