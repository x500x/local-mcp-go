package core

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	OAuthScopeRead       = "local.read"
	OAuthScopeControl    = "local.control"
	maxOAuthGrants       = 256
	maxRevokedOAuthGrant = 1024
)

// OAuthGrant records a persistent OAuth authorization grant with revocation tombstones.
type OAuthGrant struct {
	GrantID    string    `json:"grantId"`
	ClientID   string    `json:"clientId"`
	ClientName string    `json:"clientName,omitempty"`
	Scope      string    `json:"scope"`
	CreatedAt  time.Time `json:"createdAt"`
	ExpiresAt  time.Time `json:"expiresAt"`
	RevokedAt  time.Time `json:"revokedAt,omitempty"`
}

type oauthGrantStoreFile struct {
	AuthFingerprint string       `json:"authFingerprint"`
	RevokedBeforeMs int64        `json:"revokedBeforeMs,omitempty"`
	Grants          []OAuthGrant `json:"grants"`
}

// NormalizeOAuthScope normalizes requested OAuth scopes to supported values.
// Unspecified scope defaults strictly to local.read (never implicitly escalates to local.control).
func NormalizeOAuthScope(raw string) string {
	fields := strings.Fields(strings.TrimSpace(raw))
	hasRead := false
	hasControl := false
	for _, f := range fields {
		switch strings.ToLower(strings.TrimSpace(f)) {
		case OAuthScopeRead:
			hasRead = true
		case OAuthScopeControl:
			hasControl = true
		}
	}
	if hasRead && hasControl {
		return OAuthScopeRead + " " + OAuthScopeControl
	}
	if hasControl {
		return OAuthScopeControl
	}
	return OAuthScopeRead
}

func authFingerprintForSecret(secret string) string {
	sum := sha256.Sum256([]byte("lmcp-grant-fp:" + secret))
	return hex.EncodeToString(sum[:8])
}

func (a *AuthService) grantsFilePath() string {
	dir := a.config.State().ArtifactDir
	if strings.TrimSpace(dir) == "" {
		return ""
	}
	return filepath.Join(dir, "oauth-grants.json")
}

func (a *AuthService) loadGrantsLocked() {
	fp := a.grantsFilePath()
	if fp == "" {
		return
	}
	curFP := authFingerprintForSecret(a.config.State().SecretKey)
	a.grantsFP = curFP
	raw, err := os.ReadFile(fp)
	if err != nil {
		return
	}
	var disk oauthGrantStoreFile
	if err := json.Unmarshal(raw, &disk); err != nil {
		return
	}
	if disk.AuthFingerprint != curFP {
		// Secret rotated: discard stale grants and watermark.
		a.grants = make(map[string]OAuthGrant)
		a.revokedBefore = time.Time{}
		a.saveGrantsLocked()
		return
	}
	if disk.RevokedBeforeMs > 0 {
		diskWatermark := time.UnixMilli(disk.RevokedBeforeMs).UTC()
		if diskWatermark.After(a.revokedBefore) {
			a.revokedBefore = diskWatermark
		}
	}
	if a.grants == nil {
		a.grants = make(map[string]OAuthGrant, len(disk.Grants))
	}
	for _, g := range disk.Grants {
		if g.GrantID != "" {
			a.grants[g.GrantID] = g
		}
	}
}

func (a *AuthService) pruneGrantsLocked(now time.Time) {
	if len(a.grants) == 0 {
		return
	}
	// 1. Garbage-collect cryptographically expired grants (including expired revoked tombstones).
	for id, g := range a.grants {
		if !g.ExpiresAt.IsZero() && !now.Before(g.ExpiresAt) {
			delete(a.grants, id)
		}
	}
	nonRevoked := make([]OAuthGrant, 0, len(a.grants))
	unexpiredRevoked := make([]OAuthGrant, 0, len(a.grants))
	for _, g := range a.grants {
		if !g.RevokedAt.IsZero() {
			unexpiredRevoked = append(unexpiredRevoked, g)
		} else {
			nonRevoked = append(nonRevoked, g)
		}
	}
	// 2. Cap active non-revoked grants without ever evicting unexpired revoked tombstones.
	if len(nonRevoked) > maxOAuthGrants {
		sort.Slice(nonRevoked, func(i, j int) bool {
			return nonRevoked[i].CreatedAt.Before(nonRevoked[j].CreatedAt)
		})
		excess := len(nonRevoked) - maxOAuthGrants
		for i := 0; i < excess; i++ {
			delete(a.grants, nonRevoked[i].GrantID)
		}
	}
	// 3. Keep unexpired revocation tombstones bounded without resurrecting evicted tokens:
	// compact oldest excess tombstones into the persisted fail-closed revokedBefore watermark.
	if len(unexpiredRevoked) > maxRevokedOAuthGrant {
		sort.Slice(unexpiredRevoked, func(i, j int) bool {
			ti := unexpiredRevoked[i].RevokedAt
			if ti.IsZero() {
				ti = unexpiredRevoked[i].CreatedAt
			}
			tj := unexpiredRevoked[j].RevokedAt
			if tj.IsZero() {
				tj = unexpiredRevoked[j].CreatedAt
			}
			return ti.Before(tj)
		})
		excess := len(unexpiredRevoked) - maxRevokedOAuthGrant
		for i := 0; i < excess; i++ {
			ev := unexpiredRevoked[i]
			wm := ev.RevokedAt
			if ev.CreatedAt.After(wm) {
				wm = ev.CreatedAt
			}
			if wm.After(a.revokedBefore) {
				a.revokedBefore = wm.UTC()
			}
			delete(a.grants, ev.GrantID)
		}
	}
}

func (a *AuthService) saveGrantsLocked() {
	fp := a.grantsFilePath()
	if fp == "" {
		return
	}
	a.pruneGrantsLocked(time.Now().UTC())
	_ = os.MkdirAll(filepath.Dir(fp), 0o700)
	list := make([]OAuthGrant, 0, len(a.grants))
	for _, g := range a.grants {
		list = append(list, g)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].CreatedAt.After(list[j].CreatedAt)
	})
	var wmMs int64
	if !a.revokedBefore.IsZero() {
		wmMs = a.revokedBefore.UnixMilli()
	}
	payload, err := json.MarshalIndent(oauthGrantStoreFile{
		AuthFingerprint: authFingerprintForSecret(a.config.State().SecretKey),
		RevokedBeforeMs: wmMs,
		Grants:          list,
	}, "", "  ")
	if err != nil {
		return
	}
	tmp := fp + ".tmp." + randomHex(4)
	if err := os.WriteFile(tmp, payload, 0o600); err != nil {
		return
	}
	for i := 0; i < 4; i++ {
		if err := os.Rename(tmp, fp); err == nil {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	_ = os.WriteFile(fp, payload, 0o600)
	_ = os.Remove(tmp)
}

func (a *AuthService) recordGrant(g OAuthGrant) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.grants == nil {
		a.grants = make(map[string]OAuthGrant)
	}
	a.grants[g.GrantID] = g
	a.saveGrantsLocked()
}

// IsOAuthGrantRevoked reports whether grantID has been revoked.
func (a *AuthService) IsOAuthGrantRevoked(grantID string) bool {
	return a.IsOAuthGrantRevokedAt(grantID, time.Time{})
}

// IsOAuthGrantRevokedAt reports whether grantID has been revoked, consulting the persisted
// revokedBefore watermark (fail-closed) only for grants absent from the active store so older
// still-active grants remain valid when excessive tombstones are compacted.
func (a *AuthService) IsOAuthGrantRevokedAt(grantID string, issuedAt time.Time) bool {
	if strings.TrimSpace(grantID) == "" {
		return false
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if g, ok := a.grants[grantID]; ok {
		return !g.RevokedAt.IsZero()
	}
	if !a.revokedBefore.IsZero() && (issuedAt.IsZero() || !issuedAt.After(a.revokedBefore)) {
		return true
	}
	return false
}

// ListOAuthGrants returns all recorded OAuth grants ordered newest-first.
func (a *AuthService) ListOAuthGrants() []OAuthGrant {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]OAuthGrant, 0, len(a.grants))
	for _, g := range a.grants {
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out
}

// RevokeOAuthGrants revokes matching grants (by grantID, clientID, or all=true)
// and evicts corresponding active access tokens immediately.
func (a *AuthService) RevokeOAuthGrants(grantID, clientID string, all bool) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now().UTC()
	revoked := 0
	for id, g := range a.grants {
		if !g.RevokedAt.IsZero() {
			continue
		}
		match := all ||
			(grantID != "" && g.GrantID == grantID) ||
			(clientID != "" && g.ClientID == clientID)
		if match {
			g.RevokedAt = now
			a.grants[id] = g
			revoked++
		}
	}
	if all {
		a.tokens = make(map[string]oauthToken)
		a.revokedBefore = now
	} else {
		for tokKey, tok := range a.tokens {
			if (grantID != "" && tok.GrantID == grantID) || (clientID != "" && tok.ClientID == clientID) {
				delete(a.tokens, tokKey)
			}
		}
	}
	if revoked > 0 || all {
		a.saveGrantsLocked()
	}
	return revoked
}

func (a *AuthService) uiCookieRawValue(r *http.Request) string {
	c, err := r.Cookie(uiCookieName)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(c.Value)
}

func (a *AuthService) signOAuthCSRF(cookieVal, clientID, redirectURI, state, codeChallenge, scope string) string {
	s := a.config.State()
	mac := hmac.New(sha256.New, []byte("lmcp-oauth-csrf:"+s.SecretKey))
	parts := []string{cookieVal, clientID, redirectURI, state, codeChallenge, scope}
	for _, p := range parts {
		mac.Write([]byte(p))
		mac.Write([]byte{0})
	}
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (a *AuthService) verifyOAuthCSRF(got, cookieVal, clientID, redirectURI, state, codeChallenge, scope string) bool {
	if strings.TrimSpace(got) == "" || strings.TrimSpace(cookieVal) == "" {
		return false
	}
	expected := a.signOAuthCSRF(cookieVal, clientID, redirectURI, state, codeChallenge, scope)
	return constantTimeEquals(got, expected)
}

// isStrictSameOriginOAuthPost enforces strict same-origin / Sec-Fetch-Site protection
// for logged-in session-based OAuth consent POSTs (explicitly rejecting Origin: null).
func (a *AuthService) isStrictSameOriginOAuthPost(r *http.Request) bool {
	sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
	if sfs != "" && sfs != "same-origin" && sfs != "none" {
		return false
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin != "" {
		if strings.EqualFold(origin, "null") {
			return false
		}
		ou, err := url.Parse(origin)
		if err != nil || ou.Host == "" {
			return false
		}
		expectedHost := strings.ToLower(strings.TrimSpace(r.Host))
		if expectedHost != "" && strings.ToLower(ou.Host) != expectedHost {
			pub := a.PublicOrigin(r)
			if pu, perr := url.Parse(pub); perr != nil || strings.ToLower(ou.Host) != strings.ToLower(pu.Host) {
				return false
			}
		}
	}
	return true
}
