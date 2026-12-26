package core

import (
	"fmt"
	"html"
	"net/http"
	"strings"

	"github.com/x500x/local-mcp-go/internal/i18n"
)

// AssetLinksPath is the Android App Links declaration endpoint.
const AssetLinksPath = "/.well-known/assetlinks.json"

// HandleAssetLinks serves /.well-known/assetlinks.json for Android App Links.
func HandleAssetLinks(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != AssetLinksPath {
		return false
	}
	SendJSON(w, http.StatusOK, []map[string]any{
		{
			"relation": []string{"delegate_permission/common.handle_all_urls"},
			"target": map[string]any{
				"namespace":                "android_app",
				"package_name":             "com.x500x.localmcp",
				"sha256_cert_fingerprints": []string{},
			},
		},
	}, nil)
	return true
}

const sharedThemeInitScript = `<script>
(function(){
  try {
    var m = localStorage.getItem('localmcp-admin-theme') || localStorage.getItem('lmcp_ui_theme') || 'auto';
    if (m === 'dark' || m === 'light') document.documentElement.setAttribute('data-theme', m);
  } catch (e) {}
})();
</script>`

const sharedAuthCSS = `
:root{
  color-scheme:light dark;
  --bg:#f5f5f3;--surface:#ffffff;--surface-2:#f0f0ec;--surface-3:#e4e4df;
  --border:rgba(24,24,27,.09);--border-strong:rgba(24,24,27,.16);
  --text:#18181b;--text-2:#52525b;--text-3:#71717a;
  --accent:#18181b;--accent-hover:#27272a;--accent-fg:#fafafa;
  --primary:#1d4ed8;--primary-hover:#1e40af;--primary-soft:rgba(29,78,216,.08);
  --ring:rgba(24,24,27,.16);--focus:#18181b;
  --ok:#15803d;--ok-bg:rgba(21,128,61,.09);
  --err:#b91c1c;--err-bg:rgba(185,28,28,.07);--err-border:rgba(185,28,28,.22);
  --shadow:0 1px 2px rgba(24,24,27,.05),0 10px 28px -14px rgba(24,24,27,.14);
  --radius:10px;--radius-sm:7px;
  --sans:-apple-system,BlinkMacSystemFont,"Segoe UI Variable","Segoe UI","PingFang SC","Hiragino Sans GB","Microsoft YaHei UI",sans-serif;
  --mono:"JetBrains Mono","Cascadia Code","SFMono-Regular",ui-monospace,Consolas,monospace;
}
@media(prefers-color-scheme:dark){
  :root:not([data-theme="light"]){
    --bg:#111214;--surface:#181a1e;--surface-2:#202329;--surface-3:#2a2e36;
    --border:rgba(244,244,245,.08);--border-strong:rgba(244,244,245,.15);
    --text:#f4f4f5;--text-2:#a1a1aa;--text-3:#71717a;
    --accent:#f4f4f5;--accent-hover:#e4e4e7;--accent-fg:#111214;
    --primary:#60a5fa;--primary-hover:#93c5fd;--primary-soft:rgba(96,165,250,.12);
    --ring:rgba(244,244,245,.20);--focus:#d4d4d8;
    --ok:#4ade80;--ok-bg:rgba(74,222,128,.12);
    --err:#f87171;--err-bg:rgba(248,113,113,.11);--err-border:rgba(248,113,113,.26);
    --shadow:0 1px 2px rgba(0,0,0,.45),0 18px 40px -16px rgba(0,0,0,.72);
  }
}
:root[data-theme="dark"]{
  color-scheme:dark;
  --bg:#111214;--surface:#181a1e;--surface-2:#202329;--surface-3:#2a2e36;
  --border:rgba(244,244,245,.08);--border-strong:rgba(244,244,245,.15);
  --text:#f4f4f5;--text-2:#a1a1aa;--text-3:#71717a;
  --accent:#f4f4f5;--accent-hover:#e4e4e7;--accent-fg:#111214;
  --primary:#60a5fa;--primary-hover:#93c5fd;--primary-soft:rgba(96,165,250,.12);
  --ring:rgba(244,244,245,.20);--focus:#d4d4d8;
  --ok:#4ade80;--ok-bg:rgba(74,222,128,.12);
  --err:#f87171;--err-bg:rgba(248,113,113,.11);--err-border:rgba(248,113,113,.26);
  --shadow:0 1px 2px rgba(0,0,0,.45),0 18px 40px -16px rgba(0,0,0,.72);
}
:root[data-theme="light"]{color-scheme:light}
*{box-sizing:border-box}
html,body{min-height:100%}
body{
  margin:0;background:var(--bg);color:var(--text);
  font:14px/1.55 var(--sans);
  -webkit-font-smoothing:antialiased;-moz-osx-font-smoothing:grayscale;text-rendering:optimizeLegibility;
  display:flex;align-items:center;justify-content:center;padding:28px 20px;
}
.shell{width:min(428px,100%)}
.shell.wide{width:min(620px,100%)}
.brand{display:flex;align-items:center;gap:11px;margin-bottom:18px}
.mark{
  width:34px;height:34px;border-radius:8px;background:var(--accent);color:var(--accent-fg);
  display:grid;place-items:center;flex:none;
}
.brand-name{font-size:15px;font-weight:600;letter-spacing:-.02em;line-height:1.25}
.brand-sub{font-size:12px;color:var(--text-3);margin-top:1px}
.card{
  background:var(--surface);border:1px solid var(--border);border-radius:var(--radius);
  box-shadow:var(--shadow);overflow:hidden;
}
.card-body{padding:24px}
.card-foot{
  padding:12px 24px;background:var(--surface-2);border-top:1px solid var(--border);
  display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap;
  font-size:12px;color:var(--text-3);
}
.card-foot a{color:var(--text-2);text-decoration:none;font-weight:500;transition:color .14s}
.card-foot a:hover{color:var(--text)}
h1{margin:0 0 6px;font-size:19px;font-weight:600;letter-spacing:-.025em;line-height:1.3}
.desc{margin:0 0 20px;font-size:13.5px;color:var(--text-2);line-height:1.55}
.field{margin-bottom:16px}
label{display:block;font-size:12.5px;font-weight:500;color:var(--text-2);margin-bottom:6px}
.input-wrap{position:relative;display:flex;align-items:center}
input{
  width:100%;height:40px;padding:0 12px;border:1px solid var(--border-strong);border-radius:var(--radius-sm);
  background:var(--bg);color:var(--text);font:13.5px var(--mono);
  outline:none;transition:border-color .14s,box-shadow .14s,background-color .14s;
}
input.has-btn{padding-right:40px}
input::placeholder{font-family:var(--sans);color:var(--text-3)}
input:focus{border-color:var(--focus);box-shadow:0 0 0 3px var(--ring);background:var(--surface)}
.eye{
  position:absolute;right:5px;width:28px;height:28px;border:0;border-radius:5px;
  background:transparent;color:var(--text-3);cursor:pointer;display:grid;place-items:center;
  transition:background-color .12s,color .12s;
}
.eye:hover{background:var(--surface-2);color:var(--text)}
.eye:focus-visible{outline:2px solid var(--focus);outline-offset:1px}
.hint-pill{
  display:none;align-items:center;gap:6px;margin-top:8px;padding:6px 10px;border-radius:6px;
  background:var(--primary-soft);color:var(--primary);font-size:12px;font-weight:500;
}
.hint-pill.show{display:inline-flex}
.btn{
  width:100%;height:40px;padding:0 16px;border:1px solid transparent;border-radius:var(--radius-sm);
  background:var(--accent);color:var(--accent-fg);font:500 13.5px/1 var(--sans);
  cursor:pointer;display:inline-flex;align-items:center;justify-content:center;gap:8px;
  text-decoration:none;transition:background-color .12s,opacity .12s,border-color .12s,transform .08s;
}
.btn:hover:not(:disabled){background:var(--accent-hover)}
.btn:active:not(:disabled){transform:scale(.99)}
.btn:focus-visible{outline:2px solid var(--focus);outline-offset:2px}
.btn:disabled{opacity:.55;cursor:not-allowed}
.btn.secondary{background:var(--surface);color:var(--text);border-color:var(--border-strong)}
.btn.secondary:hover:not(:disabled){background:var(--surface-2)}
.btn-row{display:flex;gap:10px;margin-top:18px}
.alert{
  margin-top:14px;padding:10px 12px;border-radius:var(--radius-sm);
  border:1px solid var(--err-border);background:var(--err-bg);color:var(--err);
  font-size:13px;line-height:1.45;
}
.meta-box{
  margin:0 0 18px;padding:10px 14px;border-radius:var(--radius-sm);
  background:var(--surface-2);border:1px solid var(--border);font-size:12.5px;
}
.meta-row{display:flex;justify-content:space-between;align-items:baseline;gap:14px;padding:5px 0}
.meta-row+.meta-row{border-top:1px solid var(--border)}
.meta-k{color:var(--text-3);flex:none;font-weight:500}
.meta-v{color:var(--text);font-family:var(--mono);overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.pill{
  display:inline-flex;align-items:center;gap:6px;padding:3px 9px;border-radius:999px;
  font-size:12px;font-weight:500;background:var(--ok-bg);color:var(--ok);
}
.dot{width:6px;height:6px;border-radius:50%;background:currentColor}
.tiles{display:grid;grid-template-columns:1fr 1fr;gap:12px}
@media(max-width:560px){.tiles{grid-template-columns:1fr}.card-body{padding:20px}.card-foot{padding:12px 20px}}
a.tile{
  position:relative;display:flex;flex-direction:column;gap:12px;padding:16px;text-decoration:none;color:var(--text);
  background:var(--bg);border:1px solid var(--border);border-radius:var(--radius-sm);
  transition:border-color .14s,background-color .14s;
}
a.tile:hover{border-color:var(--border-strong);background:var(--surface)}
a.tile:focus-visible{outline:2px solid var(--focus);outline-offset:2px}
.tile-head{display:flex;align-items:center;justify-content:space-between;gap:10px}
.tile-ico{
  width:34px;height:34px;border-radius:7px;background:var(--surface);border:1px solid var(--border);
  display:grid;place-items:center;color:var(--text-2);transition:border-color .14s,color .14s;
}
a.tile:hover .tile-ico{border-color:var(--border-strong);color:var(--text)}
.tile-arr{color:var(--text-3);font-size:14px;transition:transform .14s,color .14s}
a.tile:hover .tile-arr{color:var(--text);transform:translateX(2px)}
.tile-title{font-size:14.5px;font-weight:600;letter-spacing:-.015em;margin-bottom:4px}
.tile-desc{font-size:12.5px;color:var(--text-2);line-height:1.5}
.mono{font-family:var(--mono);font-variant-numeric:tabular-nums}
.spin{width:14px;height:14px;border:2px solid currentColor;border-right-color:transparent;border-radius:50%;animation:sp .6s linear infinite}
@keyframes sp{to{transform:rotate(360deg)}}
`

const brandLogoSVG = `<svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="4" width="18" height="14" rx="2"/><path d="M8 20h8"/><path d="M12 18v2"/><path d="m9 10 2 2-2 2"/><path d="M13 14h3"/></svg>`

const eyeToggleScript = `
function bindEyeToggle(btnId, inputId) {
  const btn = document.getElementById(btnId);
  const inp = document.getElementById(inputId);
  if (!btn || !inp) return;
  const eyeOpen = '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M2 12s3-7 10-7 10 7 10 7-3 7-10 7-10-7-10-7Z"/><circle cx="12" cy="12" r="3"/></svg>';
  const eyeOff = '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M9.88 9.88a3 3 0 1 0 4.24 4.24"/><path d="M10.73 5.08A10.43 10.43 0 0 1 12 5c7 0 10 7 10 7a13.16 13.16 0 0 1-1.67 2.68"/><path d="M6.61 6.61A13.526 13.526 0 0 0 2 12s3 7 10 7a9.74 9.74 0 0 0 5.39-1.61"/><line x1="2" x2="22" y1="2" y2="22"/></svg>';
  btn.addEventListener('click', () => {
    const show = inp.type === 'password';
    inp.type = show ? 'text' : 'password';
    btn.setAttribute('aria-pressed', show ? 'true' : 'false');
    btn.innerHTML = show ? eyeOff : eyeOpen;
    inp.focus();
  });
}
`

// RenderAuthLoginPage renders a clean, modern login page for the Admin Console.
func RenderAuthLoginPage(serverName, nextPath, errorMsg, lang string) string {
	t := func(key string, args ...any) string { return i18n.TLang(lang, key, args...) }
	escServer := html.EscapeString(serverName)
	escNext := html.EscapeString(nextPath)
	errBlock := ""
	if errorMsg != "" {
		errBlock = fmt.Sprintf(`<div class="alert">%s</div>`, html.EscapeString(errorMsg))
	}
	return fmt.Sprintf(`<!doctype html>
<html lang="%s">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width,initial-scale=1" />
<title>%s</title>
<link rel="icon" type="image/png" href="/favicon.png" />
%s
<style>%s</style>
</head>
<body>
<div class="shell">
  <div class="brand">
    <div class="mark">%s</div>
    <div>
      <div class="brand-name">%s</div>
      <div class="brand-sub">%s</div>
    </div>
  </div>
  <div class="card">
    <div class="card-body">
      <h1>%s</h1>
      <p class="desc">%s</p>
      <form id="f">
        <div class="field">
          <label for="key">Secret Key</label>
          <div class="input-wrap">
            <input id="key" class="has-btn" name="key" type="password" autocomplete="current-password" placeholder="%s" required autofocus />
            <button type="button" class="eye" id="toggleEye" aria-label="%s" aria-pressed="false">
              <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M2 12s3-7 10-7 10 7 10 7-3 7-10 7-10-7-10-7Z"/><circle cx="12" cy="12" r="3"/></svg>
            </button>
          </div>
          <div class="hint-pill" id="urlHint">%s</div>
        </div>
        <button id="submitBtn" class="btn" type="submit">%s</button>
        <div id="err" aria-live="polite">%s</div>
      </form>
    </div>
    <div class="card-foot">
      <span>%s</span>
      <a href="/">%s</a>
    </div>
  </div>
</div>
<script>
%s
const f = document.getElementById('f');
const keyEl = document.getElementById('key');
const errEl = document.getElementById('err');
const btn = document.getElementById('submitBtn');
const urlHint = document.getElementById('urlHint');
const MSG_SUBMIT = %q;
const MSG_SUBMITTING = %q;
const MSG_INVALID = %q;
const MSG_UNREACHABLE = %q;
bindEyeToggle('toggleEye', 'key');
keyEl.addEventListener('input', () => {
  const v = keyEl.value.trim();
  urlHint.classList.toggle('show', /^https?:\/\//i.test(v) && /secret-key=/i.test(v));
});
if (location.hash && location.hash.startsWith('#k=')) {
  keyEl.value = decodeURIComponent(location.hash.slice(3));
  setTimeout(() => f.requestSubmit(), 10);
}
f.addEventListener('submit', async (e) => {
  e.preventDefault();
  errEl.innerHTML = '';
  const key = keyEl.value.trim();
  if (!key) return;
  btn.disabled = true;
  btn.innerHTML = '<span class="spin"></span><span>' + MSG_SUBMITTING + '</span>';
  try {
    const basePath = location.pathname.replace(/\/admin\/?$/, '');
    const res = await fetch(basePath + '/api/ui/login', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ key })
    });
    const data = await res.json().catch(() => ({}));
    if (res.ok && data.ok) {
      location.replace(%q || (basePath + '/admin'));
      return;
    }
    const box = document.createElement('div');
    box.className = 'alert';
    box.textContent = data.error || MSG_INVALID;
    errEl.appendChild(box);
  } catch {
    const box = document.createElement('div');
    box.className = 'alert';
    box.textContent = MSG_UNREACHABLE;
    errEl.appendChild(box);
  }
  btn.disabled = false;
  btn.textContent = MSG_SUBMIT;
});
</script>
</body>
</html>`,
		html.EscapeString(i18n.HTMLTag(lang)),
		html.EscapeString(t("page.login.title", serverName)),
		sharedThemeInitScript, sharedAuthCSS, brandLogoSVG, escServer,
		html.EscapeString(t("page.login.subtitle")),
		html.EscapeString(t("page.login.heading")),
		html.EscapeString(t("page.login.desc")),
		html.EscapeString(t("page.login.placeholder")),
		html.EscapeString(t("page.login.toggle_secret")),
		html.EscapeString(t("page.login.url_hint")),
		html.EscapeString(t("page.login.submit")),
		errBlock,
		html.EscapeString(t("page.login.footer_security")),
		html.EscapeString(t("page.login.back_home")),
		eyeToggleScript,
		t("page.login.submit"),
		t("page.login.submitting"),
		t("page.login.err_invalid_key"),
		t("page.login.err_unreachable"),
		escNext,
	)
}

// RenderOAuthAuthorizePage renders the OAuth 2.1 consent page (legacy signature).
func RenderOAuthAuthorizePage(serverName, clientID, redirectURI, state, codeChallenge, codeChallengeMethod, errMsg, lang string) string {
	return RenderOAuthAuthorizePageWithSession(serverName, clientID, redirectURI, state, codeChallenge, codeChallengeMethod, OAuthScopeRead, "", false, errMsg, lang)
}

// RenderOAuthAuthorizePageWithSession renders the OAuth 2.1 consent page with optional
// logged-in owner session one-click approve/deny and CSRF token support.
func RenderOAuthAuthorizePageWithSession(serverName, clientID, redirectURI, state, codeChallenge, codeChallengeMethod, scope, csrfToken string, loggedIn bool, errMsg, lang string) string {
	t := func(key string, args ...any) string { return i18n.TLang(lang, key, args...) }
	escServer := html.EscapeString(serverName)
	errBlock := ""
	if errMsg != "" {
		errBlock = fmt.Sprintf(`<div class="alert" style="margin:0 0 16px">%s</div>`, html.EscapeString(errMsg))
	}
	referrerMeta := ""
	formBody := ""
	if loggedIn && csrfToken != "" {
		referrerMeta = `<meta name="referrer" content="same-origin"/>`
		formBody = fmt.Sprintf(`
        <input type="hidden" name="csrf_token" value="%s"/>
        <div class="btn-row">
          <button class="btn secondary" type="submit" name="approve" value="0" style="flex:1">%s</button>
          <button id="oauthSubmit" class="btn" type="submit" name="approve" value="1" style="flex:2">%s</button>
        </div>`,
			html.EscapeString(csrfToken),
			html.EscapeString(t("page.oauth.cancel")),
			html.EscapeString(t("page.oauth.approve")),
		)
	} else {
		formBody = fmt.Sprintf(`
        <div class="field">
          <label for="sk">Secret Key</label>
          <div class="input-wrap">
            <input id="sk" class="has-btn" type="password" name="secret_key" placeholder="%s" required autofocus/>
            <button type="button" class="eye" id="toggleSk" aria-label="%s" aria-pressed="false">
              <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M2 12s3-7 10-7 10 7 10 7-3 7-10 7-10-7-10-7Z"/><circle cx="12" cy="12" r="3"/></svg>
            </button>
          </div>
        </div>
        <div class="field">
          <label for="pin">Control PIN <span style="font-weight:400;color:var(--text-3)">%s</span></label>
          <div class="input-wrap">
            <input id="pin" class="has-btn" type="password" name="control_pin" placeholder="%s"/>
            <button type="button" class="eye" id="togglePin" aria-label="%s" aria-pressed="false">
              <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M2 12s3-7 10-7 10 7 10 7-3 7-10 7-10-7-10-7Z"/><circle cx="12" cy="12" r="3"/></svg>
            </button>
          </div>
        </div>
        <div class="btn-row">
          <a class="btn secondary" href="../" style="flex:1">%s</a>
          <button id="oauthSubmit" class="btn" type="submit" style="flex:2">%s</button>
        </div>`,
			html.EscapeString(t("page.oauth.secret_placeholder")),
			html.EscapeString(t("page.oauth.toggle_secret")),
			html.EscapeString(t("page.oauth.pin_optional_hint")),
			html.EscapeString(t("page.oauth.pin_placeholder")),
			html.EscapeString(t("page.oauth.toggle_pin")),
			html.EscapeString(t("page.oauth.cancel")),
			html.EscapeString(t("page.oauth.approve")),
		)
	}
	return fmt.Sprintf(`<!doctype html>
<html lang="%s">
<head>
<meta charset="utf-8"/>
<meta name="viewport" content="width=device-width,initial-scale=1"/>
%s
<title>%s</title>
<link rel="icon" type="image/png" href="/favicon.png" />
%s
<style>%s</style>
</head>
<body>
<div class="shell">
  <div class="brand">
    <div class="mark">%s</div>
    <div>
      <div class="brand-name">%s</div>
      <div class="brand-sub">%s</div>
    </div>
  </div>
  <div class="card">
    <div class="card-body">
      <h1>%s</h1>
      <p class="desc">%s</p>
      <div class="meta-box">
        <div class="meta-row"><span class="meta-k">%s</span><span class="meta-v" title="%s">%s</span></div>
        <div class="meta-row"><span class="meta-k">%s</span><span class="meta-v" title="%s">%s</span></div>
        <div class="meta-row"><span class="meta-k">%s</span><span class="meta-v">%s</span></div>
        <div class="meta-row"><span class="meta-k">Scope</span><span class="meta-v">%s</span></div>
      </div>
      %s
      <form id="oauthForm" method="POST" action="">
        <input type="hidden" name="client_id" value="%s"/>
        <input type="hidden" name="redirect_uri" value="%s"/>
        <input type="hidden" name="state" value="%s"/>
        <input type="hidden" name="code_challenge" value="%s"/>
        <input type="hidden" name="code_challenge_method" value="%s"/>
        <input type="hidden" name="scope" value="%s"/>
        %s
      </form>
    </div>
  </div>
</div>
<script>
%s
const MSG_APPROVING = %q;
if (document.getElementById('toggleSk')) bindEyeToggle('toggleSk', 'sk');
if (document.getElementById('togglePin')) bindEyeToggle('togglePin', 'pin');
</script>
</body>
</html>`,
		html.EscapeString(i18n.HTMLTag(lang)),
		referrerMeta,
		html.EscapeString(t("page.oauth.title", serverName)),
		sharedThemeInitScript, sharedAuthCSS, brandLogoSVG, escServer,
		html.EscapeString(t("page.oauth.subtitle")),
		html.EscapeString(t("page.oauth.heading")),
		html.EscapeString(t("page.oauth.desc")),
		html.EscapeString(t("page.oauth.client_id")),
		html.EscapeString(clientID), html.EscapeString(clientID),
		html.EscapeString(t("page.oauth.redirect_uri")),
		html.EscapeString(redirectURI), html.EscapeString(redirectURI),
		html.EscapeString(t("page.oauth.challenge_method")),
		html.EscapeString(codeChallengeMethod),
		html.EscapeString(scope),
		errBlock,
		html.EscapeString(clientID),
		html.EscapeString(redirectURI),
		html.EscapeString(state),
		html.EscapeString(codeChallenge),
		html.EscapeString(codeChallengeMethod),
		html.EscapeString(scope),
		formBody,
		eyeToggleScript,
		t("page.oauth.approving"),
	)
}

// RenderPortalPage renders the root browser landing page linking to the Management Console.
func RenderPortalPage(serverName, deviceID, version, lang string) string {
	t := func(key string, args ...any) string { return i18n.TLang(lang, key, args...) }
	escServer := html.EscapeString(serverName)
	return fmt.Sprintf(`<!doctype html>
<html lang="%s">
<head>
<meta charset="utf-8"/>
<meta name="viewport" content="width=device-width,initial-scale=1"/>
<title>%s</title>
<link rel="icon" type="image/png" href="/favicon.png" />
%s
<style>%s</style>
</head>
<body>
<div class="shell wide">
  <div class="card">
    <div class="card-body">
      <div style="display:flex;align-items:center;justify-content:space-between;gap:12px;margin-bottom:22px;flex-wrap:wrap">
        <div class="brand" style="margin:0">
          <div class="mark">%s</div>
          <div>
            <div class="brand-name">%s</div>
            <div class="brand-sub">%s</div>
          </div>
        </div>
        <span class="pill"><span class="dot"></span>%s</span>
      </div>
      <div class="tiles" style="grid-template-columns:1fr">
        <a class="tile" href="/admin">
          <div class="tile-head">
            <div class="tile-ico">
              <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12.22 2h-.44a2 2 0 0 0-2 2v.18a2 2 0 0 1-1 1.73l-.43.25a2 2 0 0 1-2 0l-.15-.08a2 2 0 0 0-2.73.73l-.22.38a2 2 0 0 0 .73 2.73l.15.1a2 2 0 0 1 1 1.72v.51a2 2 0 0 1-1 1.74l-.15.09a2 2 0 0 0-.73 2.73l.22.38a2 2 0 0 0 2.73.73l.15-.08a2 2 0 0 1 2 0l.43.25a2 2 0 0 1 1 1.73V20a2 2 0 0 0 2 2h.44a2 2 0 0 0 2-2v-.18a2 2 0 0 1 1-1.73l.43-.25a2 2 0 0 1 2 0l.15.08a2 2 0 0 0 2.73-.73l.22-.39a2 2 0 0 0-.73-2.73l-.15-.08a2 2 0 0 1-1-1.74v-.5a2 2 0 0 1 1-1.74l.15-.09a2 2 0 0 0 .73-2.73l-.22-.38a2 2 0 0 0-2.73-.73l-.15.08a2 2 0 0 1-2 0l-.43-.25a2 2 0 0 1-1-1.73V4a2 2 0 0 0-2-2z"/><circle cx="12" cy="12" r="3"/></svg>
            </div>
            <span class="tile-arr" aria-hidden="true">→</span>
          </div>
          <div>
            <div class="tile-title">%s</div>
            <div class="tile-desc">%s</div>
          </div>
        </a>
      </div>
    </div>
    <div class="card-foot">
      <span class="mono">%s</span>
      <span class="mono">v%s</span>
    </div>
  </div>
</div>
</body>
</html>`,
		html.EscapeString(i18n.HTMLTag(lang)),
		escServer, sharedThemeInitScript, sharedAuthCSS, brandLogoSVG, escServer,
		html.EscapeString(t("page.portal.subtitle")),
		html.EscapeString(t("page.portal.running")),
		html.EscapeString(t("page.portal.console_title")),
		html.EscapeString(t("page.portal.console_desc")),
		html.EscapeString(deviceID), html.EscapeString(version),
	)
}

// RenderNotFoundPage renders a clean 404 HTML page for browser requests.
func RenderNotFoundPage(serverName, reqPath, lang string) string {
	t := func(key string, args ...any) string { return i18n.TLang(lang, key, args...) }
	pathSpan := fmt.Sprintf(`<span class="mono" style="color:var(--text)">%s</span>`, html.EscapeString(reqPath))
	descHTML := fmt.Sprintf(html.EscapeString(t("page.notfound.desc")), pathSpan)
	return fmt.Sprintf(`<!doctype html>
<html lang="%s">
<head>
<meta charset="utf-8"/>
<meta name="viewport" content="width=device-width,initial-scale=1"/>
<title>404 · %s</title>
<link rel="icon" type="image/png" href="/favicon.png" />
%s
<style>%s</style>
</head>
<body>
<div class="shell">
  <div class="card">
    <div class="card-body">
      <div class="mono" style="font-size:12px;color:var(--text-3);margin-bottom:8px;letter-spacing:.04em">HTTP 404</div>
      <h1>%s</h1>
      <p class="desc">%s</p>
      <div class="btn-row">
        <a class="btn secondary" href="/">%s</a>
        <a class="btn" href="/admin">%s</a>
      </div>
    </div>
  </div>
</div>
</body>
</html>`,
		html.EscapeString(i18n.HTMLTag(lang)),
		html.EscapeString(serverName), sharedThemeInitScript, sharedAuthCSS,
		html.EscapeString(t("page.notfound.heading")),
		descHTML,
		html.EscapeString(t("page.notfound.back_home")),
		html.EscapeString(t("page.notfound.open_console")),
	)
}

// IsBrowserHTMLRequest returns true if the client accepts text/html on GET/HEAD.
func IsBrowserHTMLRequest(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	accept := strings.ToLower(r.Header.Get("Accept"))
	return strings.Contains(accept, "text/html") || strings.Contains(accept, "application/xhtml+xml")
}
