package ui

import (
	"encoding/json"
	"html"
	"io"
	"strings"

	"github.com/x500x/local-mcp-go/internal/i18n"
)

// RenderAdminConsoleHTML renders the modern browser management console (/admin)
// that replaces the heavy Electron desktop app alongside the lightweight system tray.
func RenderAdminConsoleHTML(serverName, version, configuredLang, resolvedLang string) string {
	var sb strings.Builder
	sb.Grow(len(adminConsoleTemplate) + 4096)
	WriteAdminConsoleHTML(&sb, serverName, version, configuredLang, resolvedLang)
	return sb.String()
}

// WriteAdminConsoleHTML streams the /admin HTML directly to w without intermediate full-page string/[]byte copies.
func WriteAdminConsoleHTML(w io.Writer, serverName, version, configuredLang, resolvedLang string) {
	initJSON, _ := json.Marshal(i18n.InitPayload(configuredLang, resolvedLang))
	safeInitJSON := strings.ReplaceAll(string(initJSON), "</", `<\/`)
	replacer := strings.NewReplacer(
		"__HTML_LANG__", html.EscapeString(i18n.HTMLTag(resolvedLang)),
		"__PAGE_TITLE__", html.EscapeString(i18n.TLang(resolvedLang, "admin.page_title", serverName)),
		"__SERVER_NAME__", html.EscapeString(serverName),
		"__VERSION__", html.EscapeString(version),
		"__I18N_INIT__", safeInitJSON,
	)
	_, _ = replacer.WriteString(w, adminConsoleTemplate)
}

const adminConsoleTemplate = `<!doctype html>
<html lang="__HTML_LANG__">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width,initial-scale=1" />
<title>__PAGE_TITLE__</title>
<link rel="icon" type="image/png" id="pageFavicon" href="/favicon.png" />
<link rel="apple-touch-icon" href="/apple-touch-icon.png" />
<script>
window.localMcpI18n=__I18N_INIT__;
(function(){
  const saved = localStorage.getItem('localmcp-admin-theme') || localStorage.getItem('lmcp_ui_theme') || 'auto';
  if (saved === 'dark' || saved === 'light') document.documentElement.setAttribute('data-theme', saved);
  const base = location.pathname.replace(/\/admin\/?$/, '');
  window.__LMCP_BASE__ = base;
  if (!base) return;
  const rewrite = (u) => {
    if (typeof u !== 'string') return u;
    if (u.startsWith('/api/ui/') || u.startsWith('/assets/') || u === '/favicon.png' || u === '/apple-touch-icon.png' || u === '/icon.svg' || u === '/health') {
      return base + u;
    }
    return u;
  };
  const fav = document.getElementById('pageFavicon');
  if (fav) fav.href = base + '/favicon.png';
  const origFetch = window.fetch.bind(window);
  window.fetch = (input, init) => {
    if (typeof input === 'string') return origFetch(rewrite(input), init);
    return origFetch(input, init);
  };
  const OrigES = window.EventSource;
  if (typeof OrigES === 'function') {
    window.EventSource = function(url, cfg) {
      return new OrigES(rewrite(url), cfg);
    };
    window.EventSource.prototype = OrigES.prototype;
  }
})();
</script>
<style>
:root{
  color-scheme:light dark;
  --bg:#f5f5f3;--sidebar-bg:#eeeeea;--surface:#ffffff;--surface-2:#f1f1ed;--surface-3:#e4e4df;
  --bg-1:#ffffff;--bg-2:#f1f1ed;
  --border:rgba(24,24,27,.085);--border-strong:rgba(24,24,27,.16);
  --text:#18181b;--text-2:#52525b;--text-3:#71717a;
  --accent:#18181b;--accent-hover:#27272a;--accent-fg:#fafafa;
  --focus:#1d4ed8;--ring:rgba(29,78,216,.18);--focus-soft:rgba(29,78,216,.08);
  --ok:#15803d;--ok-bg:rgba(21,128,61,.09);
  --warn:#b45309;--warn-bg:rgba(180,83,9,.10);
  --err:#b91c1c;--err-bg:rgba(185,28,28,.08);--err-border:rgba(185,28,28,.24);
  --code-bg:#f4f4f1;
  --shadow-sm:0 1px 2px rgba(24,24,27,.04);
  --shadow-lg:0 14px 36px -12px rgba(24,24,27,.16),0 2px 6px rgba(24,24,27,.05);
  --radius:10px;--radius-sm:7px;
  --mono:"JetBrains Mono","Cascadia Code","SFMono-Regular",ui-monospace,Consolas,monospace;
  --sans:-apple-system,BlinkMacSystemFont,"Segoe UI Variable","Segoe UI","PingFang SC","Hiragino Sans GB","Microsoft YaHei UI",sans-serif;
}
@media(prefers-color-scheme:dark){
  :root:not([data-theme="light"]){
    --bg:#111214;--sidebar-bg:#151619;--surface:#181a1e;--surface-2:#202329;--surface-3:#2a2e36;
    --bg-1:#181a1e;--bg-2:#1f2228;
    --border:rgba(244,244,245,.075);--border-strong:rgba(244,244,245,.15);
    --text:#f4f4f5;--text-2:#a1a1aa;--text-3:#71717a;
    --accent:#f4f4f5;--accent-hover:#e4e4e7;--accent-fg:#111214;
    --focus:#60a5fa;--ring:rgba(96,165,250,.22);--focus-soft:rgba(96,165,250,.12);
    --ok:#4ade80;--ok-bg:rgba(74,222,128,.12);
    --warn:#fbbf24;--warn-bg:rgba(251,191,36,.12);
    --err:#f87171;--err-bg:rgba(248,113,113,.11);--err-border:rgba(248,113,113,.26);
    --code-bg:#131519;
    --shadow-sm:0 1px 2px rgba(0,0,0,.38),inset 0 1px 0 rgba(255,255,255,.025);
    --shadow-lg:0 18px 44px -12px rgba(0,0,0,.68);
  }
}
:root[data-theme="dark"]{
  color-scheme:dark;
  --bg:#111214;--sidebar-bg:#151619;--surface:#181a1e;--surface-2:#202329;--surface-3:#2a2e36;
  --bg-1:#181a1e;--bg-2:#1f2228;
  --border:rgba(244,244,245,.075);--border-strong:rgba(244,244,245,.15);
  --text:#f4f4f5;--text-2:#a1a1aa;--text-3:#71717a;
  --accent:#f4f4f5;--accent-hover:#e4e4e7;--accent-fg:#111214;
  --focus:#60a5fa;--ring:rgba(96,165,250,.22);--focus-soft:rgba(96,165,250,.12);
  --ok:#4ade80;--ok-bg:rgba(74,222,128,.12);
  --warn:#fbbf24;--warn-bg:rgba(251,191,36,.12);
  --err:#f87171;--err-bg:rgba(248,113,113,.11);--err-border:rgba(248,113,113,.26);
  --code-bg:#131519;
  --shadow-sm:0 1px 2px rgba(0,0,0,.38),inset 0 1px 0 rgba(255,255,255,.025);
  --shadow-lg:0 18px 44px -12px rgba(0,0,0,.68);
}
:root[data-theme="light"]{color-scheme:light}
:is(button,a,input,textarea,select,.switch):focus-visible{outline:2px solid var(--focus);outline-offset:2px}
.input:focus-visible,.textarea:focus-visible{outline:none}

*{box-sizing:border-box}
html,body{height:100%}
body{
  margin:0;background:var(--bg);color:var(--text);
  font:13.5px/1.55 var(--sans);
  -webkit-font-smoothing:antialiased;text-rendering:optimizeLegibility;
}
::-webkit-scrollbar{width:7px;height:7px}
::-webkit-scrollbar-track{background:transparent}
::-webkit-scrollbar-thumb{background:var(--border-strong);border-radius:999px}
::-webkit-scrollbar-thumb:hover{background:var(--text-3)}
.mono{font-family:var(--mono)}
.tnum{font-variant-numeric:tabular-nums}

/* App Shell */
.app{display:grid;grid-template-columns:244px minmax(0,1fr);min-height:100vh}
.sidebar{
  position:sticky;top:0;height:100vh;display:flex;flex-direction:column;
  background:var(--sidebar-bg);border-right:1px solid var(--border);padding:14px 10px 12px;
}
.brand{display:flex;align-items:center;gap:10px;padding:4px 8px 10px}
.mark{
  width:28px;height:28px;border-radius:7px;background:var(--accent);color:var(--accent-fg);
  display:grid;place-items:center;flex:none;overflow:hidden;border:1px solid var(--border);
}
.brand-title{font-size:13.5px;font-weight:600;letter-spacing:-.015em;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.brand-ver{font-size:11px;color:var(--text-3);font-family:var(--mono)}
.side-status{
  margin:0 4px 10px;padding:8px 10px;border-radius:var(--radius-sm);
  background:var(--surface);border:1px solid var(--border);
  display:flex;align-items:center;justify-content:space-between;gap:8px;
  font-size:12px;color:var(--text-2);cursor:pointer;transition:border-color .12s;
}
.side-status:hover{border-color:var(--border-strong)}
.side-status-left{display:flex;align-items:center;gap:7px;min-width:0}
.side-status-dot{width:7px;height:7px;border-radius:50%;background:var(--ok);flex:none}
.side-status-dot.warn{background:var(--warn)}
.side-status-dot.err{background:var(--err)}
.side-status-text{white-space:nowrap;overflow:hidden;text-overflow:ellipsis;font-weight:500;color:var(--text)}
.side-status-port{font-family:var(--mono);font-size:11px;color:var(--text-3);flex:none}
.nav{display:flex;flex-direction:column;gap:1px;flex:1;overflow-y:auto;padding-right:2px}
.nav-group{font-size:10.5px;font-weight:600;color:var(--text-3);padding:12px 10px 4px;letter-spacing:.04em;text-transform:uppercase;user-select:none}
.nav-group:first-child{padding-top:4px}
.nav-btn{
  position:relative;display:flex;align-items:center;gap:9px;width:100%;height:34px;padding:0 10px;
  border:0;border-radius:var(--radius-sm);background:transparent;color:var(--text-2);
  font:500 13px/1 var(--sans);cursor:pointer;text-align:left;transition:background .1s,color .1s;
}
.nav-btn:hover{background:color-mix(in srgb, var(--text) 5%, transparent);color:var(--text)}
.nav-btn.active{background:var(--surface);color:var(--text);font-weight:600;box-shadow:var(--shadow-sm);border:1px solid var(--border)}
.nav-btn.active::before{content:"";position:absolute;left:-1px;top:7px;bottom:7px;width:2.5px;border-radius:0 2px 2px 0;background:var(--accent)}
.nav-btn svg{flex:none;opacity:.68}
.nav-btn.active svg{opacity:1}
.nav-badge{
  margin-left:auto;padding:1px 6px;border-radius:5px;font-size:11px;font-family:var(--mono);
  background:var(--surface-2);color:var(--text-3);border:1px solid var(--border);
}
.nav-btn.active .nav-badge{background:var(--surface-2);color:var(--text-2)}
.side-foot{
  margin-top:auto;padding:10px 4px 0;border-top:1px solid var(--border);
  display:flex;flex-direction:column;gap:7px;
}
.theme-seg{
  display:grid;grid-template-columns:repeat(3,1fr);gap:2px;padding:2px;
  background:var(--surface-2);border-radius:var(--radius-sm);border:1px solid var(--border);
}
.theme-seg button{
  height:25px;border:0;border-radius:5px;background:transparent;color:var(--text-3);
  font:500 11.5px var(--sans);cursor:pointer;transition:background .12s,color .12s;
}
.theme-seg button.active{background:var(--surface);color:var(--text);box-shadow:var(--shadow-sm)}
.lang-select{
  width:100%;height:30px;padding:0 8px;
  background:var(--surface);color:var(--text-2);
  border:1px solid var(--border);border-radius:var(--radius-sm);
  font:500 12px var(--sans);cursor:pointer;outline:none;
}
.lang-select:hover,.lang-select:focus{border-color:var(--border-strong);color:var(--text)}

/* Main Area */
.main-wrap{display:flex;flex-direction:column;min-width:0}
.topbar{
  position:sticky;top:0;z-index:20;height:52px;padding:0 28px;
  display:flex;align-items:center;justify-content:space-between;gap:14px;
  background:color-mix(in srgb, var(--bg) 90%, transparent);
  backdrop-filter:blur(8px);-webkit-backdrop-filter:blur(8px);
  border-bottom:1px solid var(--border);
}
.topbar-left{display:flex;align-items:center;gap:10px;min-width:0}
.page-title{font-size:14.5px;font-weight:600;letter-spacing:-.015em;margin:0;white-space:nowrap}
.status-pill{
  display:inline-flex;align-items:center;gap:6px;padding:2px 8px;border-radius:999px;
  font-size:11.5px;font-weight:500;background:var(--ok-bg);color:var(--ok);white-space:nowrap;
}
.status-pill.offline{background:var(--err-bg);color:var(--err);border:1px solid var(--err-border)}
.status-dot{width:6px;height:6px;border-radius:50%;background:currentColor}
.cmdk-trigger{
  height:30px;padding:0 10px;border:1px solid var(--border-strong);border-radius:var(--radius-sm);
  background:var(--surface);color:var(--text-3);font:400 12px var(--sans);
  cursor:pointer;display:inline-flex;align-items:center;gap:8px;min-width:170px;justify-content:space-between;
  transition:border-color .12s,color .12s;
}
.cmdk-trigger:hover{border-color:var(--text-3);color:var(--text-2)}
.cmdk-trigger-l{display:inline-flex;align-items:center;gap:6px}
.shutdown-banner{
  display:none;align-items:center;gap:12px;padding:12px 16px;margin-bottom:16px;
  border-radius:var(--radius);background:var(--err-bg);border:1px solid var(--err-border);
  color:var(--err);font-size:13.5px;font-weight:500;
}
.shutdown-banner.show{display:flex}
.shutdown-banner svg{flex:none}
.shutdown-banner .sub{font-weight:400;color:var(--text-2);font-size:12.5px;margin-top:2px}
.topbar-right{display:flex;align-items:center;gap:7px;flex:none}

.content{width:100%;max-width:1080px;margin:0 auto;padding:22px 28px 60px}
.section{display:none}
.section.active{display:block}
.sec-head{display:flex;align-items:flex-end;justify-content:space-between;gap:16px;margin-bottom:16px;flex-wrap:wrap}
.sec-head h2{margin:0;font-size:19px;font-weight:600;letter-spacing:-.025em}
.sec-head p{margin:3px 0 0;font-size:13px;color:var(--text-2);max-width:680px}

/* Grid Systems */
.grid-2{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:16px;align-items:start}
.overview-grid{display:grid;grid-template-columns:minmax(0,1.42fr) minmax(0,1fr);gap:16px;align-items:start}

/* Metrics */
.metrics{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:12px;margin-bottom:18px}
.metric{
  background:var(--surface);border:1px solid var(--border);border-radius:var(--radius);
  padding:13px 15px;box-shadow:var(--shadow-sm);text-align:left;width:100%;color:inherit;font:inherit;
  transition:border-color .12s,background-color .12s;
}
.metric.clickable{cursor:pointer}
.metric.clickable:hover{border-color:var(--border-strong);background:var(--surface)}
.metric-k{font-size:11.5px;font-weight:500;color:var(--text-3);margin-bottom:6px;display:flex;align-items:center;justify-content:space-between}
.metric-k .arr{opacity:.4;transition:transform .12s,opacity .12s}
.metric.clickable:hover .arr{opacity:1;transform:translateX(2px)}
.metric-v{font-size:18px;font-weight:600;letter-spacing:-.02em;line-height:1.2}
.metric-s{font-size:12px;color:var(--text-3);margin-top:4px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}

/* Cards & Helpers */
.card{
  background:var(--surface);border:1px solid var(--border);border-radius:var(--radius);
  box-shadow:var(--shadow-sm);overflow:hidden;margin-bottom:16px;
}
.card.danger{border-color:var(--err-border)}
.card-h{
  padding:12px 16px;border-bottom:1px solid var(--border);
  background:color-mix(in srgb, var(--surface-2) 48%, var(--surface));
  display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap;
}
.card-h h3{margin:0;font-size:13.5px;font-weight:600;letter-spacing:-.01em}
.card-h .sub{font-size:12px;color:var(--text-3)}
.card-b{padding:16px}
.hint-bar{
  margin-top:12px;padding:9px 12px;border-radius:var(--radius-sm);
  background:var(--surface-2);border:1px solid var(--border);
  display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap;
  font-size:12.5px;color:var(--text-2);
}
.side-hint{font-size:11px;color:var(--text-3);display:flex;align-items:center;justify-content:center;gap:10px;padding:2px 2px 0}
.kbd{
  display:inline-block;padding:0 5px;border-radius:4px;border:1px solid var(--border-strong);
  background:var(--surface);font:500 10.5px/1.55 var(--mono);color:var(--text-2);
}

/* Overview Security Posture & Quick Actions */
.posture-row{
  display:flex;align-items:center;justify-content:space-between;gap:10px;
  padding:9px 0;border-bottom:1px solid var(--border);font-size:13px;
}
.posture-row:first-child{padding-top:0}
.posture-row:last-child{border-bottom:0;padding-bottom:0}
.posture-l{display:flex;align-items:center;gap:9px;min-width:0}
.posture-dot{width:7px;height:7px;border-radius:50%;flex:none;background:var(--text-3)}
.posture-dot.ok{background:var(--ok)}
.posture-dot.warn{background:var(--warn)}
.posture-label{font-weight:500;color:var(--text)}
.posture-meta{font-size:12px;color:var(--text-3)}
.quick-grid{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:8px}
.quick-btn{
  display:flex;align-items:center;gap:8px;padding:9px 11px;border-radius:var(--radius-sm);
  border:1px solid var(--border);background:var(--bg);color:var(--text);
  font:500 12.5px/1.2 var(--sans);cursor:pointer;text-align:left;
  transition:border-color .12s,background-color .12s;
}
.quick-btn:hover{border-color:var(--border-strong);background:var(--surface-2)}
.quick-btn svg{flex:none;color:var(--text-3)}

/* Settings Sub-Tabs */
.sub-tabs{
  display:flex;gap:4px;margin-bottom:16px;padding-bottom:10px;border-bottom:1px solid var(--border);
  flex-wrap:wrap;
}
.sub-tab{
  height:32px;padding:0 13px;border:1px solid transparent;border-radius:var(--radius-sm);
  background:transparent;color:var(--text-2);font:500 13px/1 var(--sans);cursor:pointer;
  transition:background .12s,color .12s,border-color .12s;
}
.sub-tab:hover{background:var(--surface-2);color:var(--text)}
.sub-tab.active{background:var(--surface);color:var(--text);font-weight:600;border-color:var(--border-strong);box-shadow:var(--shadow-sm)}
.settings-pane{display:none}
.settings-pane.active{display:block}

/* Permission Preset Cards */
.preset-cards{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:10px;margin-bottom:16px}
.preset-card{
  text-align:left;padding:12px 14px;border:1px solid var(--border);border-radius:var(--radius);
  background:var(--surface);color:var(--text);cursor:pointer;display:flex;flex-direction:column;gap:4px;
  transition:border-color .12s,background-color .12s,box-shadow .12s;
}
.preset-card:hover{border-color:var(--border-strong)}
.preset-card.active{border-color:var(--accent);box-shadow:0 0 0 1px var(--accent)}
.preset-card-top{display:flex;align-items:center;justify-content:space-between;gap:8px;font-size:13.5px;font-weight:600}
.preset-card-desc{font-size:12px;color:var(--text-3);line-height:1.45}

/* File Breadcrumbs */
.breadcrumbs{
  display:flex;align-items:center;gap:4px;flex:1;min-width:200px;flex-wrap:wrap;
  padding:5px 10px;background:var(--code-bg);border:1px solid var(--border);border-radius:var(--radius-sm);
  font:12.5px/1.4 var(--mono);
}
.crumb{
  border:0;background:transparent;color:var(--text-2);font:inherit;padding:2px 5px;border-radius:4px;cursor:pointer;
}
.crumb:hover{background:var(--surface-2);color:var(--text)}
.crumb.current{color:var(--text);font-weight:600;cursor:default}
.crumb.current:hover{background:transparent}
.crumb-sep{color:var(--text-3);user-select:none}

/* Colored Diagnostic Logs */
.log-viewer{
  margin:0;max-height:280px;overflow:auto;padding:8px 0;border-radius:var(--radius-sm);
  background:var(--code-bg);border:1px solid var(--border);font:12px/1.55 var(--mono);
}
.log-line{padding:1px 12px;white-space:pre-wrap;word-break:break-word;color:var(--text-2)}
.log-line:hover{background:color-mix(in srgb, var(--text) 4%, transparent)}
.log-line.lv-err{color:var(--err);background:color-mix(in srgb, var(--err) 5%, transparent)}
.log-line.lv-warn{color:var(--warn)}
.log-line.lv-dbg{color:var(--text-3)}

/* Buttons & Inputs */
.btn{
  height:32px;padding:0 12px;border:1px solid var(--border-strong);border-radius:var(--radius-sm);
  background:var(--surface);color:var(--text);font:500 12.5px/1 var(--sans);
  cursor:pointer;display:inline-flex;align-items:center;justify-content:center;gap:6px;
  text-decoration:none;white-space:nowrap;transition:background .1s,border-color .1s,opacity .1s,transform .08s;
}
.btn:hover:not(:disabled){background:var(--surface-2)}
.btn:active:not(:disabled){transform:scale(.985)}
.btn:disabled{opacity:.45;cursor:not-allowed}
.btn.primary{background:var(--accent);color:var(--accent-fg);border-color:transparent}
.btn.primary:hover:not(:disabled){background:var(--accent-hover)}
.btn.danger{color:var(--err);border-color:var(--err-border);background:transparent}
.btn.danger:hover:not(:disabled){background:var(--err-bg)}
.btn.danger-solid{
  background:#b91c1c;color:#ffffff;border-color:#991b1b;
}
.btn.danger-solid:hover:not(:disabled){background:#991b1b;border-color:#7f1d1d}
.btn.danger-solid:focus-visible{outline:2px solid #ef4444;outline-offset:2px}
@media(prefers-color-scheme:dark){
  :root:not([data-theme="light"]) .btn.danger-solid{background:#b91c1c;border-color:#dc2626;color:#ffffff}
  :root:not([data-theme="light"]) .btn.danger-solid:hover:not(:disabled){background:#dc2626;border-color:#ef4444}
}
:root[data-theme="dark"] .btn.danger-solid{background:#b91c1c;border-color:#dc2626;color:#ffffff}
:root[data-theme="dark"] .btn.danger-solid:hover:not(:disabled){background:#dc2626;border-color:#ef4444}
.btn.copied{color:var(--ok);border-color:var(--ok);background:var(--ok-bg)}
.btn.sm{height:28px;padding:0 10px;font-size:12px}
.btn.icon{width:30px;padding:0}
.btn-group{display:flex;flex-wrap:wrap;gap:7px;align-items:center}

.input{
  width:100%;height:34px;padding:0 11px;border:1px solid var(--border-strong);border-radius:var(--radius-sm);
  background:var(--bg);color:var(--text);font:13px var(--sans);outline:none;
  transition:border-color .14s,box-shadow .14s,background-color .14s;
}
.input.mono{font-family:var(--mono);font-size:12.5px}
.input:focus{border-color:var(--focus);box-shadow:0 0 0 3px var(--ring);background:var(--surface)}
.input-row{display:flex;gap:8px;align-items:center}

/* Endpoint Box */
.endpoint-box{
  display:flex;align-items:center;gap:8px;padding:8px 10px;
  background:var(--code-bg);border:1px solid var(--border);border-radius:var(--radius-sm);
  font:12.5px/1.4 var(--mono);word-break:break-all;
}
.endpoint-text{flex:1;min-width:0;user-select:all}

/* Segmented Tabs */
.tabs{
  display:inline-flex;gap:2px;padding:2px;background:var(--surface-2);
  border:1px solid var(--border);border-radius:var(--radius-sm);flex-wrap:wrap;
}
.tab{
  height:25px;padding:0 9px;border:0;border-radius:5px;background:transparent;color:var(--text-2);
  font:500 12px var(--sans);cursor:pointer;transition:background .1s,color .1s;
}
.tab:hover{color:var(--text)}
.tab.active{background:var(--surface);color:var(--text);box-shadow:var(--shadow-sm)}
.code-block{
  margin:0;padding:13px 14px;background:var(--code-bg);border:1px solid var(--border);
  border-radius:var(--radius-sm);font:12px/1.6 var(--mono);color:var(--text);
  overflow:auto;max-height:250px;white-space:pre;
}

/* QR */
.qr-wrap{
  display:flex;flex-direction:column;align-items:center;text-align:center;gap:12px;
}
.qr-frame{
  padding:10px;background:#ffffff;border-radius:8px;border:1px solid var(--border);
  display:inline-block;
}
.qr-frame img{display:block;width:152px;height:152px}

/* List Rows & Switches */
.row{
  display:flex;align-items:center;justify-content:space-between;gap:16px;
  padding:12px 0;border-bottom:1px solid var(--border);
}
.row:first-child{padding-top:0}
.row:last-child{border-bottom:0;padding-bottom:0}
.row-title{font-size:13.5px;font-weight:500;display:flex;align-items:center;gap:7px;flex-wrap:wrap}
.row-desc,.row-sub{font-size:12.5px;color:var(--text-3);margin-top:2px;line-height:1.45}
.tag{
  display:inline-flex;align-items:center;padding:1px 7px;border-radius:5px;
  font:500 11px var(--mono);background:var(--surface-2);color:var(--text-2);border:1px solid var(--border);
}
.tag.warn{background:var(--warn-bg);color:var(--warn);border-color:transparent}
.tag.ok{background:var(--ok-bg);color:var(--ok);border-color:transparent}
.tag.err{background:var(--err-bg);color:var(--err);border-color:transparent}
.tag.rec{background:var(--focus-soft);color:var(--focus);border-color:transparent}

.switch{
  position:relative;width:38px;height:21px;border-radius:999px;border:1px solid var(--border-strong);padding:0;flex:none;
  background:var(--surface-3);cursor:pointer;transition:background .16s,border-color .16s;
}
.switch::after{
  content:"";position:absolute;top:2px;left:2px;width:15px;height:15px;border-radius:50%;
  background:#ffffff;box-shadow:0 1px 2px rgba(0,0,0,.25);transition:transform .16s cubic-bezier(.22,1,.36,1);
}
.switch[aria-checked="true"]{background:var(--ok);border-color:transparent}
.switch[aria-checked="true"]::after{transform:translateX(17px)}

/* Engines Grid */
.engines-grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(175px,1fr));gap:9px}
.engine-item{
  padding:9px 11px;border:1px solid var(--border);border-radius:var(--radius-sm);
  background:var(--bg);display:flex;align-items:center;justify-content:space-between;gap:8px;
}
.engine-name{font-size:12.5px;font-weight:500}

/* Tunnel Providers Grid */
.provider-grid{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:9px}
@media(max-width:860px){.provider-grid{grid-template-columns:repeat(2,minmax(0,1fr))}}
@media(max-width:560px){.provider-grid{grid-template-columns:1fr}}
.provider-card{
  text-align:left;width:100%;padding:12px 13px;border:1px solid var(--border);border-radius:var(--radius-sm);
  background:var(--bg);color:var(--text);cursor:pointer;display:flex;flex-direction:column;gap:4px;
  transition:border-color .12s,background .12s,box-shadow .12s;
}
.provider-card:hover{border-color:var(--border-strong);background:var(--surface-2)}
.provider-card.selected{border-color:var(--accent);box-shadow:0 0 0 1px var(--accent);background:var(--surface)}
.provider-top{display:flex;align-items:center;justify-content:space-between;gap:8px}
.provider-name{font-size:13px;font-weight:600}
.provider-desc{font-size:11.5px;color:var(--text-3);line-height:1.45}
.form-grid{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:12px;margin-top:14px}
@media(max-width:640px){.form-grid{grid-template-columns:1fr}}
.field-label{display:block;font-size:12px;font-weight:500;color:var(--text-2);margin-bottom:5px}
.spin{width:13px;height:13px;border:2px solid currentColor;border-right-color:transparent;border-radius:50%;animation:sp .6s linear infinite;display:inline-block}
@keyframes sp{to{transform:rotate(360deg)}}
.textarea{
  width:100%;min-height:160px;padding:11px 12px;border:1px solid var(--border-strong);border-radius:var(--radius-sm);
  background:var(--bg);color:var(--text);font:12.5px/1.6 var(--mono);resize:vertical;outline:none;
}
.textarea:focus{border-color:var(--focus);box-shadow:0 0 0 3px var(--ring);background:var(--surface)}
.preset-icons{display:flex;gap:8px;flex-wrap:wrap}
.preset-icon{
  padding:6px 10px;border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--bg);
  color:var(--text);cursor:pointer;display:flex;align-items:center;gap:7px;font:500 12px var(--sans);
}
.preset-icon:hover{background:var(--surface-2)}
.preset-icon.active{border-color:var(--accent);box-shadow:0 0 0 1px var(--accent);background:var(--surface)}
.preset-icon img{width:18px;height:18px;border-radius:4px}
.skill-scroll{max-height:520px;overflow:auto}
.chip-bar{display:flex;gap:6px;flex-wrap:wrap;margin-bottom:12px}
.chip{
  display:inline-flex;align-items:center;gap:5px;padding:3px 9px;border-radius:6px;
  border:1px solid var(--border);background:var(--bg);color:var(--text-2);
  font:500 12px var(--sans);cursor:pointer;transition:all .1s;
}
.chip:hover{background:var(--surface-2);color:var(--text)}
.chip.active{background:var(--accent);color:var(--accent-fg);border-color:var(--accent)}
.mcp-card{
  padding:12px 14px;border:1px solid var(--border);border-left:3px solid var(--border-strong);
  border-radius:var(--radius-sm);margin-bottom:9px;background:var(--surface);transition:border-color .14s;
}
.mcp-card.st-connected{border-left-color:var(--ok)}
.mcp-card.st-error{border-left-color:var(--err)}
.mcp-card.st-connecting{border-left-color:var(--warn)}
.mcp-card.st-offline{border-left-color:var(--text-3);opacity:.92}
.mcp-card.st-disabled{border-left-color:var(--text-3);opacity:.8}
.dropzone{
  border:1.5px dashed var(--border-strong);border-radius:var(--radius-sm);
  padding:22px 16px;text-align:center;background:var(--bg);cursor:pointer;
  transition:border-color .14s,background .14s;
}
.dropzone:hover,.dropzone.dragover{border-color:var(--focus);background:var(--surface-2)}
.dropzone.disabled{opacity:.6;cursor:default;border-style:solid}
.dropzone.disabled:hover{border-color:var(--border-strong);background:var(--bg)}
.file-row{
  display:flex;align-items:center;justify-content:space-between;gap:10px;
  padding:8px 11px;border-bottom:1px solid var(--border);font-size:13px;
}
.file-row:last-child{border-bottom:0}
.file-row:hover{background:var(--surface-2)}
.file-main{display:flex;align-items:center;gap:9px;min-width:0;flex:1}
.file-name{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.file-meta{font-size:12px;color:var(--text-3);flex:none;white-space:nowrap}
.skill-preview-pre{
  margin:0;padding:12px;border:1px solid var(--border);border-radius:var(--radius-sm);
  background:var(--code-bg);font:12.5px/1.6 var(--mono);white-space:pre-wrap;word-break:break-word;
  max-height:60vh;overflow:auto;
}

/* Audit Table */
.toolbar{display:flex;align-items:center;gap:9px;flex-wrap:wrap;margin-bottom:12px}
.toolbar .input{flex:1;min-width:180px;max-width:300px;height:31px}
.table-wrap{border:1px solid var(--border);border-radius:var(--radius-sm);overflow:auto;max-height:460px}
table{width:100%;border-collapse:collapse;font-size:12.5px}
th{
  position:sticky;top:0;background:var(--surface-2);color:var(--text-3);
  font-weight:500;font-size:11.5px;text-align:left;padding:8px 12px;border-bottom:1px solid var(--border);
}
td{padding:8px 12px;border-bottom:1px solid var(--border);vertical-align:middle}
tr:last-child td{border-bottom:0}
tr:hover td{background:var(--surface-2)}
tr.log-err-row td:first-child{box-shadow:inset 3px 0 0 var(--err)}
.empty{padding:32px 16px;text-align:center;color:var(--text-3);font-size:13px}

/* Command Palette (Ctrl+K) */
.cmdk-box{
  width:min(540px,100%);background:var(--surface);border:1px solid var(--border-strong);
  border-radius:var(--radius);box-shadow:var(--shadow-lg);overflow:hidden;
  animation:modalIn .14s cubic-bezier(.16,1,.3,1);
}
.cmdk-head{
  display:flex;align-items:center;gap:10px;padding:12px 14px;border-bottom:1px solid var(--border);
}
.cmdk-head svg{flex:none;color:var(--text-3)}
.cmdk-input{
  flex:1;border:0;background:transparent;color:var(--text);font:14px var(--sans);outline:none;
}
.cmdk-list{max-height:340px;overflow-y:auto;padding:6px}
.cmdk-item{
  display:flex;align-items:center;justify-content:space-between;gap:10px;width:100%;
  padding:8px 10px;border:0;border-radius:var(--radius-sm);background:transparent;color:var(--text);
  font:500 13px var(--sans);cursor:pointer;text-align:left;
}
.cmdk-item:hover,.cmdk-item.active{background:var(--surface-2)}
.cmdk-item-sub{font-size:11.5px;color:var(--text-3);font-weight:400}
.cmdk-foot{
  padding:8px 14px;border-top:1px solid var(--border);background:var(--surface-2);
  font-size:11.5px;color:var(--text-3);display:flex;align-items:center;justify-content:space-between;
}

/* Toast */
.toasts{position:fixed;right:20px;bottom:20px;z-index:100;display:flex;flex-direction:column;gap:8px;pointer-events:none}
.toast{
  pointer-events:auto;padding:9px 14px;border-radius:var(--radius-sm);
  background:var(--accent);color:var(--accent-fg);font-size:12.5px;font-weight:500;
  box-shadow:var(--shadow-lg);display:flex;align-items:center;gap:8px;
  animation:fadeUp .16s ease-out;
}
.toast.err{background:var(--err);color:#fff}
@keyframes fadeUp{from{opacity:0;transform:translateY(6px)}to{opacity:1;transform:translateY(0)}}

/* Modal */
.modal-backdrop{
  position:fixed;inset:0;z-index:90;background:rgba(9,9,11,.52);
  backdrop-filter:blur(3px);display:none;align-items:center;justify-content:center;padding:20px;
}
.modal-backdrop.open{display:flex}
.modal{
  width:min(440px,100%);background:var(--surface);border:1px solid var(--border-strong);
  border-radius:var(--radius);box-shadow:var(--shadow-lg);overflow:hidden;
  animation:modalIn .14s cubic-bezier(.16,1,.3,1);
}
@keyframes modalIn{from{opacity:0;transform:scale(.98) translateY(3px)}to{opacity:1;transform:none}}
.modal.wide{width:min(600px,100%)}
.dir-list{
  border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--bg);
  max-height:290px;overflow-y:auto;margin-top:10px;
}
.dir-row{
  display:flex;align-items:center;gap:10px;width:100%;padding:8px 12px;border:0;border-bottom:1px solid var(--border);
  background:transparent;color:var(--text);font:13px var(--sans);text-align:left;cursor:pointer;transition:background .1s;
}
.dir-row:last-child{border-bottom:0}
.dir-row:hover{background:var(--surface-2)}
.dir-row .dir-name{flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.dir-row .dir-hint{font-size:11.5px;color:var(--text-3);flex:none}
.kv-label{font-size:12px;font-weight:500;color:var(--text-3);margin:0 0 6px}
.modal-b{padding:20px}
.modal-head{display:flex;align-items:center;justify-content:space-between;gap:12px;margin-bottom:8px}
.modal-head h3{margin:0}
.modal-close{
  width:28px;height:28px;border:0;border-radius:6px;background:transparent;color:var(--text-3);
  font-size:18px;line-height:1;cursor:pointer;display:grid;place-items:center;flex:none;
}
.modal-close:hover{background:var(--surface-2);color:var(--text)}
.modal-b h3{margin:0 0 8px;font-size:15.5px;font-weight:600}
.modal-b p{margin:0;font-size:13px;color:var(--text-2);line-height:1.55}
.modal-f{
  padding:11px 20px;background:var(--surface-2);border-top:1px solid var(--border);
  display:flex;justify-content:flex-end;gap:8px;
}

/* Mobile & Tablet */
.mobile-nav{display:none}
.mobile-only{display:none}
@media(max-width:980px){
  .overview-grid{grid-template-columns:1fr}
  .preset-cards{grid-template-columns:1fr}
}
@media(max-width:860px){
  .app{grid-template-columns:1fr}
  .sidebar{display:none}
  .mobile-only{display:inline-flex}
  .topbar{padding:0 14px;gap:8px}
  .cmdk-trigger{min-width:auto;padding:0 8px}
  .cmdk-trigger-label{display:none}
  .content{padding:16px 14px 48px}
  .metrics{grid-template-columns:repeat(2,minmax(0,1fr))}
  .grid-2{grid-template-columns:1fr}
  .mobile-nav{
    display:flex;gap:4px;overflow-x:auto;padding:8px 14px;
    background:var(--surface);border-bottom:1px solid var(--border);
    -webkit-overflow-scrolling:touch;
  }
  .mobile-nav .nav-btn{width:auto;flex:none;height:31px;padding:0 11px;font-size:12.5px}
  .mobile-nav .nav-btn.active::before{display:none}
}
@media(max-width:560px){
  .status-pill,.hide-sm{display:none!important}
  .input-row{flex-wrap:wrap}
  .input-row .input{min-width:0;flex:1 1 180px}
  .endpoint-box{flex-wrap:wrap}
  .endpoint-text{flex:1 1 100%}
  .row{flex-wrap:wrap;gap:10px}
  .quick-grid{grid-template-columns:1fr}
}
</style>
</head>
<body>
<div class="app">
  <aside class="sidebar">
    <div class="brand">
      <div class="mark">
        <img id="brandIcon" src="/favicon.png" alt="LocalMCP" style="width:100%;height:100%;border-radius:inherit;display:block" />
      </div>
      <div style="min-width:0">
        <div class="brand-title" id="sideName">__SERVER_NAME__</div>
        <div class="brand-ver">v__VERSION__</div>
      </div>
    </div>
    <button type="button" class="side-status" onclick="switchSection('tunnel')" title="点击查看或切换公网隧道与本地 HTTPS">
      <span class="side-status-left">
        <span class="side-status-dot" id="sideStatusDot"></span>
        <span class="side-status-text" id="sideStatusText">仅本机回环</span>
      </span>
      <span class="side-status-port tnum" id="sideStatusPort">:8787</span>
    </button>
    <nav class="nav" id="sideNav">
      <div class="nav-group">连接与传输</div>
      <button class="nav-btn active" data-sec="overview">
        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect width="7" height="9" x="3" y="3" rx="1"/><rect width="7" height="5" x="14" y="3" rx="1"/><rect width="7" height="9" x="14" y="12" rx="1"/><rect width="7" height="5" x="3" y="16" rx="1"/></svg>
        <span>概览与接入</span>
      </button>
      <button class="nav-btn" data-sec="tunnel">
        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="10"/><path d="M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20"/><path d="M2 12h20"/></svg>
        <span>公网隧道</span>
        <span class="nav-badge" id="navTunnelBadge">本地</span>
      </button>
      <button class="nav-btn" data-sec="files">
        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="17 8 12 3 7 8"/><line x1="12" y1="3" x2="12" y2="15"/></svg>
        <span>文件传输</span>
        <span class="nav-badge tnum" id="navFilesCount">0</span>
      </button>
      <div class="nav-group">权限与隐私</div>
      <button class="nav-btn" data-sec="permissions">
        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10"/></svg>
        <span>权限控制</span>
        <span class="nav-badge tnum" id="navPermCount">-</span>
      </button>
      <button class="nav-btn" data-sec="roots">
        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"/></svg>
        <span>授权目录</span>
        <span class="nav-badge tnum" id="navRootCount">-</span>
      </button>
      <button class="nav-btn" data-sec="masking">
        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="11" width="18" height="11" rx="2" ry="2"/><path d="M7 11V7a5 5 0 0 1 10 0v4"/></svg>
        <span>隐私脱敏</span>
        <span class="nav-badge" id="navMaskBadge">关</span>
      </button>
      <div class="nav-group">扩展与运维</div>
      <button class="nav-btn" data-sec="skydive">
        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="2" y="3" width="20" height="14" rx="2"/><path d="M8 21h8"/><path d="M12 17v4"/><circle cx="12" cy="10" r="2.5"/></svg>
        <span>桌面子系统</span>
        <span class="nav-badge" id="navSkydiveBadge">就绪</span>
      </button>
      <button class="nav-btn" data-sec="mcp">
        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 2v4"/><path d="M12 18v4"/><path d="M4.93 4.93l2.83 2.83"/><path d="M16.24 16.24l2.83 2.83"/><path d="M2 12h4"/><path d="M18 12h4"/><path d="M4.93 19.07l2.83-2.83"/><path d="M16.24 7.76l2.83-2.83"/><circle cx="12" cy="12" r="3"/></svg>
        <span>外部 MCP</span>
        <span class="nav-badge tnum" id="navMcpCount">0</span>
      </button>
      <button class="nav-btn" data-sec="skills">
        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polygon points="12 2 2 7 12 12 22 7 12 2"/><polyline points="2 17 12 22 22 17"/><polyline points="2 12 12 17 22 12"/></svg>
        <span>技能与规则</span>
        <span class="nav-badge tnum" id="navSkillCount">0</span>
      </button>
      <button class="nav-btn" data-sec="plugins">
        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 2v4"/><path d="M18 6l-2.8 2.8"/><path d="M22 12h-4"/><path d="M6 6l2.8 2.8"/><path d="M2 12h4"/><rect x="7" y="12" width="10" height="9" rx="2"/></svg>
        <span>插件系统</span>
        <span class="nav-badge tnum" id="navPluginCount">0</span>
      </button>
      <div id="pluginPagesNavWrap" style="display:none">
        <div class="nav-group">扩展页面</div>
        <div id="pluginPagesNavList"></div>
      </div>
      <button class="nav-btn" data-sec="settings">
        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 0 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 0 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 0 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 0 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 0 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 0 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 0 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 0 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"/></svg>
        <span>服务与安全</span>
      </button>
      <button class="nav-btn" data-sec="logs">
        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><path d="M14 2v6h6"/><path d="M16 13H8"/><path d="M16 17H8"/><path d="M10 9H8"/></svg>
        <span>审计日志</span>
        <span class="nav-badge tnum" id="navLogCount">0</span>
      </button>
    </nav>
    <div class="side-foot">
      <select id="langSelect" class="lang-select" aria-label="界面语言" onchange="setUILanguage(this.value)"></select>
      <div class="theme-seg" id="themeSeg">
        <button data-theme="light">浅色</button>
        <button data-theme="auto">自动</button>
        <button data-theme="dark">深色</button>
      </div>
      <div class="side-hint"><span><span class="kbd">Ctrl+K</span> 跳转</span><span><span class="kbd">/</span> 筛选</span><span><span class="kbd">Esc</span> 关闭</span></div>
    </div>
  </aside>

  <div class="main-wrap">
    <header class="topbar">
      <div class="topbar-left">
        <h1 class="page-title" id="topTitle">概览与接入</h1>
        <span class="status-pill" id="serverStatusPill"><span class="status-dot"></span><span id="serverStatusText">运行中</span></span>
      </div>
      <div class="topbar-right">
        <button type="button" class="cmdk-trigger" onclick="openCmdk()" title="打开快捷命令面板 (Ctrl+K)">
          <span class="cmdk-trigger-l">
            <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="11" cy="11" r="8"/><path d="m21 21-4.3-4.3"/></svg>
            <span class="cmdk-trigger-label">快捷跳转...</span>
          </span>
          <span class="kbd hide-sm">Ctrl+K</span>
        </button>
        <span class="tag hide-sm" id="saveStatusTag" title="所有修改会自动持久化到 .env，按 Ctrl+S 可立即强制保存">自动保存</span>
        <button class="btn sm" id="topToggleWindowBtn" style="display:none" onclick="toggleHideWindow()" title="隐藏或显示 Windows 运行窗口">
          <span id="topToggleWindowText">隐藏窗口</span>
        </button>
        <button class="btn icon sm mobile-only" id="mobileThemeBtn" onclick="cycleTheme()" title="切换浅色 / 深色主题" aria-label="切换浅色 / 深色主题">
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9"/><path d="M12 3v18"/><path d="M12 8l5-3"/><path d="M12 13l7-4"/><path d="M12 18l5-3"/></svg>
        </button>
        <button class="btn sm hide-sm" onclick="reloadCfg()" title="从磁盘 .env 重新加载配置">
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 12a9 9 0 0 0-9-9 9.75 9.75 0 0 0-6.74 2.74L3 8"/><path d="M3 3v5h5"/><path d="M3 12a9 9 0 0 0 9 9 9.75 9.75 0 0 0 6.74-2.74L21 16"/><path d="M16 16h5v5"/></svg>
          <span>热重载</span>
        </button>
        <button class="btn sm danger-solid" id="topShutdownBtn" onclick="confirmShutdownClient()" title="立即关闭 LocalMCP 客户端并停止服务">
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><path d="M18.36 6.64a9 9 0 1 1-12.73 0"/><line x1="12" y1="2" x2="12" y2="12"/></svg>
          <span id="topShutdownText">关闭客户端</span>
        </button>
      </div>
    </header>

    <div class="mobile-nav" id="mobileNav">
      <button class="nav-btn active" data-sec="overview">概览</button>
      <button class="nav-btn" data-sec="tunnel">公网隧道</button>
      <button class="nav-btn" data-sec="files">文件传输</button>
      <button class="nav-btn" data-sec="permissions">权限</button>
      <button class="nav-btn" data-sec="roots">目录</button>
      <button class="nav-btn" data-sec="masking">脱敏</button>
      <button class="nav-btn" data-sec="skydive">桌面子系统</button>
      <button class="nav-btn" data-sec="mcp">外部 MCP</button>
      <button class="nav-btn" data-sec="skills">技能</button>
      <button class="nav-btn" data-sec="plugins">插件</button>
      <button class="nav-btn" data-sec="settings">安全</button>
      <button class="nav-btn" data-sec="logs">日志</button>
    </div>

    <main class="content">
      <div class="shutdown-banner" id="shutdownBanner" role="alert">
        <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><path d="M18.36 6.64a9 9 0 1 1-12.73 0"/><line x1="12" y1="2" x2="12" y2="12"/></svg>
        <div>
          <div id="shutdownBannerTitle">LocalMCP 客户端已关闭</div>
          <div class="sub" id="shutdownBannerDesc">本地 MCP 服务与公网隧道已停止。如需继续使用，请重新点击应用图标启动。</div>
        </div>
      </div>
      <!-- 1. Overview -->
      <section class="section active" id="sec-overview">
        <div class="sec-head">
          <div>
            <h2>概览与接入</h2>
            <p>管理 MCP 接入地址、鉴权密钥与客户端配置。</p>
          </div>
          <span class="tag mono" id="deviceIdTag">device: ...</span>
        </div>

        <div class="metrics">
          <button type="button" class="metric clickable" onclick="switchSection('tunnel')">
            <div class="metric-k"><span>接入模式</span><span class="arr">→</span></div>
            <div class="metric-v tnum" id="mPort">--</div>
            <div class="metric-s" id="mMode">--</div>
          </button>
          <button type="button" class="metric clickable" onclick="switchSection('permissions')">
            <div class="metric-k"><span>权限级别</span><span class="arr">→</span></div>
            <div class="metric-v tnum" id="mPerms">--</div>
            <div class="metric-s" id="mPermLevel">点击切换只读 / 开发 / 全控</div>
          </button>
          <button type="button" class="metric clickable" onclick="switchSection('roots')">
            <div class="metric-k"><span>授权目录</span><span class="arr">→</span></div>
            <div class="metric-v tnum" id="mRoots">--</div>
            <div class="metric-s">文件与终端访问范围</div>
          </button>
          <button type="button" class="metric clickable" onclick="switchSection('logs')">
            <div class="metric-k"><span>运行时长</span><span class="arr">→</span></div>
            <div class="metric-v tnum" id="mUptime">--</div>
            <div class="metric-s" id="mPlatform">Go Runtime</div>
          </button>
        </div>

        <div class="overview-grid">
          <div>
            <div class="card">
              <div class="card-h">
                <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap">
                  <h3>快速接入</h3>
                  <span class="tag" id="overviewModeBadge">仅本地</span>
                </div>
                <span class="sub">Streamable HTTP · JSON-RPC 2.0</span>
              </div>
              <div class="card-b">
                <div class="kv-label">MCP 接入地址</div>
                <div class="endpoint-box">
                  <div class="endpoint-text" id="mcpUrlText">加载中...</div>
                  <button class="btn icon sm reveal-eye-btn" id="revealBtn" onclick="toggleReveal()" title="显示或隐藏密钥" aria-pressed="false">
                    <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M2 12s3-7 10-7 10 7 10 7-3 7-10 7-10-7-10-7Z"/><circle cx="12" cy="12" r="3"/></svg>
                  </button>
                  <button class="btn sm primary" id="copyUrlBtn" onclick="copyMcpUrl(this)">复制地址</button>
                </div>
                <div class="kv-label" style="margin-top:12px">连接鉴权密钥 (Secret Key)</div>
                <div class="endpoint-box">
                  <div class="endpoint-text" id="overviewSecretText">••••••••••••••••</div>
                  <button class="btn sm" onclick="copyText(state.data?.secretKey || '', '已复制连接鉴权密钥', this)">复制</button>
                  <button class="btn sm" onclick="openSecretModal()">修改 / 重置</button>
                </div>
                <div class="hint-bar" id="overviewLocalHint" style="display:none">
                  <span>当前仅允许本机回环访问。需要从手机、云端或远程客户端接入？</span>
                  <button type="button" class="btn sm primary" onclick="switchSection('tunnel')">开启公网隧道 →</button>
                </div>
              </div>
            </div>

            <div class="card">
              <div class="card-h">
                <h3>客户端配置片段</h3>
                <div class="tabs" id="snippetTabs">
                  <button class="tab active" data-snip="claude">Claude / Cursor</button>
                  <button class="tab" data-snip="stdio">本地 stdio</button>
                  <button class="tab" data-snip="generic">通用 MCP</button>
                  <button class="tab" data-snip="curl">curl 测试</button>
                </div>
              </div>
              <div class="card-b">
                <pre class="code-block" id="snippetCode">加载中...</pre>
                <div class="btn-group" style="margin-top:12px">
                  <button class="btn sm primary" onclick="copySnippet(this)">复制配置（自动含完整密钥）</button>
                </div>
              </div>
            </div>
          </div>

          <div>
            <div class="card">
              <div class="card-h">
                <h3>安全态势检查</h3>
                <span class="sub" id="postureSummarySub">实时核查</span>
              </div>
              <div class="card-b" id="overviewPostureList">
                <div class="empty" style="padding:14px">加载中...</div>
              </div>
            </div>

            <div class="card">
              <div class="card-h">
                <h3>常用操作</h3>
                <span class="sub">直达高频功能</span>
              </div>
              <div class="card-b">
                <div class="quick-grid">
                  <button type="button" class="quick-btn" onclick="switchSection('tunnel')">
                    <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="10"/><path d="M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20"/><path d="M2 12h20"/></svg>
                    <span>配置公网隧道</span>
                  </button>
                  <button type="button" class="quick-btn" onclick="switchSection('permissions')">
                    <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10"/></svg>
                    <span>调整权限策略</span>
                  </button>
                  <button type="button" class="quick-btn" onclick="switchSection('masking')">
                    <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="11" width="18" height="11" rx="2" ry="2"/><path d="M7 11V7a5 5 0 0 1 10 0v4"/></svg>
                    <span>隐私脱敏引擎</span>
                  </button>
                  <button type="button" class="quick-btn" onclick="switchSection('mcp')">
                    <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 2v4"/><path d="M12 18v4"/><path d="M4.93 4.93l2.83 2.83"/><path d="M16.24 16.24l2.83 2.83"/><path d="M2 12h4"/><path d="M18 12h4"/><circle cx="12" cy="12" r="3"/></svg>
                    <span>外部 MCP 聚合</span>
                  </button>
                  <button type="button" class="quick-btn" onclick="openSettingsSecurity()">
                    <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="7.5" cy="15.5" r="5.5"/><path d="m21 2-9.6 9.6"/><path d="m15.5 7.5 3 3L22 7l-3-3"/></svg>
                    <span>OAuth 授权会话</span>
                  </button>
                  <button type="button" class="quick-btn" onclick="switchSection('logs')">
                    <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><path d="M14 2v6h6"/><path d="M16 13H8"/><path d="M16 17H8"/></svg>
                    <span>查看审计日志</span>
                  </button>
                </div>
              </div>
            </div>
          </div>
        </div>
        <div id="pluginPanelsSlot_overview" style="display:none;margin-top:14px"></div>
      </section>

      <!-- 1.5 Public Tunnel -->
      <section class="section" id="sec-tunnel">
        <div class="sec-head">
          <div>
            <h2>公网隧道</h2>
            <p>将本机 MCP 服务安全暴露到公网 HTTPS，支持 8 种隧道模式在线切换。</p>
          </div>
          <span class="tag" id="tunnelStatusTag">仅本地模式</span>
        </div>

        <div class="card">
          <div class="card-h">
            <h3>当前隧道状态</h3>
            <span class="sub" id="tunnelProviderSub">未启用公网穿透</span>
          </div>
          <div class="card-b">
            <div id="tunnelConnectedBox" style="display:none">
              <div class="field-label">公网访问地址</div>
              <div class="endpoint-box">
                <div class="endpoint-text" id="tunnelPublicUrl">-</div>
                <button class="btn sm" onclick="copyText(state.data?.tunnel?.publicUrl || '', '已复制公网地址', this)">复制</button>
              </div>
              <div class="btn-group" style="margin-top:12px">
                <button class="btn primary" onclick="copyMcpUrl(this)">复制公网 MCP 地址</button>
                <button class="btn danger" id="tunnelStopBtn" onclick="stopTunnel()">断开隧道</button>
              </div>
            </div>
            <div id="tunnelLocalHint" style="font-size:13.5px;color:var(--text-2);line-height:1.55">
              当前仅监听本机回环地址（127.0.0.1）。在下方选择任意隧道方式并点击「开启公网隧道」，即可获取 HTTPS 公网地址。
            </div>
            <div id="tunnelDownloadWrap" style="display:none;margin-top:12px">
              <div style="height:6px;border-radius:999px;background:var(--border);overflow:hidden">
                <div id="tunnelDownloadBar" style="height:100%;width:0%;background:var(--focus);transition:width .2s"></div>
              </div>
              <div id="tunnelDownloadText" class="row-desc mono" style="margin-top:6px;font-size:12.5px"></div>
            </div>
            <div id="tunnelErrorBox" style="display:none;margin-top:12px;padding:10px 12px;border-radius:var(--radius-sm);border:1px solid var(--err-border);background:var(--err-bg);color:var(--err);font-size:13px;white-space:pre-wrap;word-break:break-word;line-height:1.55"></div>
            <div id="tunnelWarningBox" style="display:none;margin-top:12px;padding:10px 12px;border-radius:var(--radius-sm);border:1px solid rgba(217,119,6,.32);background:var(--warn-bg);color:var(--warn);font-size:13px;white-space:pre-wrap;word-break:break-word;line-height:1.55"></div>
          </div>
        </div>

        <div class="card">
          <div class="card-h">
            <h3>选择隧道提供方</h3>
            <span class="sub">自动检测本机已安装的客户端</span>
          </div>
          <div class="card-b">
            <div class="provider-grid" id="tunnelProviderGrid"></div>

            <div id="tunnelParamsCF" class="form-grid" style="display:none">
              <div>
                <label class="field-label" for="cfTokenInput">Cloudflare Tunnel Token <span class="tag ok" id="cfTokenSavedTag" style="display:none;margin-left:6px">已保存</span></label>
                <input id="cfTokenInput" class="input mono tunnel-auto-input" type="password" placeholder="粘贴 eyJ... 或完整 cloudflared service install 命令（留空保持已保存值）" autocomplete="off" />
              </div>
              <div>
                <label class="field-label" for="cfHostInput">自定义域名 (Hostname)</label>
                <input id="cfHostInput" class="input mono tunnel-auto-input" type="text" placeholder="例如 mcp.example.com" />
              </div>
              <div style="grid-column:1/-1;font-size:12.5px;color:var(--text-2);line-height:1.6;padding:8px 10px;border-radius:var(--radius-sm);background:var(--surface-2);border:1px solid var(--border)">
                Token 模式由 Cloudflare Zero Trust 后台远程管理路由：请在对应隧道的 <strong>Public Hostname（已发布的应用程序）</strong> 中添加该自定义域名，并将服务地址设为 <code id="cfOriginHint" class="mono">http://127.0.0.1:8787</code>（支持直接粘贴完整安装命令，程序会自动提取 Token）。
              </div>
            </div>

            <div id="tunnelParamsFRP" class="form-grid" style="display:none">
              <div>
                <label class="field-label" for="frpServerInput">FRP 服务器地址</label>
                <input id="frpServerInput" class="input mono tunnel-auto-input" type="text" placeholder="例如 frp.example.com" />
              </div>
              <div>
                <label class="field-label" for="frpPortInput">FRP 服务端口</label>
                <input id="frpPortInput" class="input mono tunnel-auto-input" type="number" value="7000" />
              </div>
              <div>
                <label class="field-label" for="frpTokenInput">FRP 认证 Token <span class="tag ok" id="frpTokenSavedTag" style="display:none;margin-left:6px">已保存</span></label>
                <input id="frpTokenInput" class="input mono tunnel-auto-input" type="password" placeholder="自动保存，留空保持已保存值" autocomplete="off" />
              </div>
              <div>
                <label class="field-label" for="frpDomainInput">绑定公网域名</label>
                <input id="frpDomainInput" class="input mono tunnel-auto-input" type="text" placeholder="例如 mcp.example.com 或 mcp.example.com/pc1" />
              </div>
            </div>

            <div id="tunnelParamsTS" class="form-grid" style="display:none">
              <div>
                <label class="field-label" for="tsAuthKeyInput">Tailscale Auth Key（可选） <span class="tag ok" id="tsKeySavedTag" style="display:none;margin-left:6px">已保存</span></label>
                <input id="tsAuthKeyInput" class="input mono tunnel-auto-input" type="password" placeholder="tskey-auth-...（本机已登录可留空）" autocomplete="off" />
              </div>
              <div>
                <label class="field-label" for="tsHostInput">Tailscale 设备名（可选）</label>
                <input id="tsHostInput" class="input mono tunnel-auto-input" type="text" placeholder="例如 my-workstation" />
              </div>
            </div>

            <div id="tunnelParamsP2P" style="display:none">
              <div class="form-grid">
                <div>
                  <label class="field-label" for="p2pSignalInput">信令服务器地址（可选，用于跨公网 NAT 打洞）</label>
                  <input id="p2pSignalInput" class="input mono tunnel-auto-input" type="text" placeholder="例如 http://vps:8790（留空则仅 IP/LAN/UPnP 直连）" />
                </div>
                <div>
                  <label class="field-label" for="p2pPortInput">本机 P2P UDP 监听端口（默认 18787）</label>
                  <input id="p2pPortInput" class="input mono tunnel-auto-input" type="number" min="0" max="65535" placeholder="18787" />
                </div>
                <div>
                  <label class="field-label" for="p2pExtHostInput">自定义外网 IP / DDNS 域名（可选）</label>
                  <input id="p2pExtHostInput" class="input mono tunnel-auto-input" type="text" placeholder="例如 ddns.example.com" />
                </div>
                <div>
                  <label class="field-label" for="p2pExtPortInput">外网映射 UDP 端口（可选）</label>
                  <input id="p2pExtPortInput" class="input mono tunnel-auto-input" type="number" min="0" max="65535" placeholder="同本机端口" />
                </div>
                <div>
                  <label class="field-label" for="p2pStunInput">自定义 STUN 服务器（逗号分隔，可选）</label>
                  <input id="p2pStunInput" class="input mono tunnel-auto-input" type="text" placeholder="默认 stun.chat.bilibili.com:3478, stun.qq.com:3478..." />
                </div>
                <div style="display:flex;align-items:center;padding-top:22px">
                  <label style="display:flex;align-items:center;gap:8px;cursor:pointer;font-size:13px">
                    <input id="p2pUpnpInput" class="tunnel-auto-input" type="checkbox" />
                    <span>自动尝试 UPnP-IGD / NAT-PMP 路由器端口映射</span>
                  </label>
                </div>
              </div>
              <div id="p2pStatusBox" class="mono" style="display:none;margin-top:12px;padding:10px 12px;border-radius:8px;background:var(--bg-2);border:1px solid var(--border);font-size:12px;line-height:1.6;word-break:break-all"></div>
            </div>

            <div id="tunnelParamsLocal" style="display:none;margin-top:12px;padding:14px;border-radius:var(--radius-sm);border:1px solid var(--border);background:var(--bg-2)">
              <div class="row" style="padding:0 0 10px;border-bottom:1px solid var(--border)">
                <div style="flex:1;min-width:180px">
                  <div class="row-title">启用本地 HTTPS（同端口双协议复用）</div>
                  <div class="row-desc">在同一监听端口同时支持 HTTP 与 HTTPS，实时生效无需重启；未指定证书时自动在 .mcp-artifacts/tls/ 生成本地 CA 与服务器证书。</div>
                </div>
                <button type="button" class="switch" id="localHttpsSwitch" role="switch" aria-checked="false" onclick="toggleLocalHttps()"></button>
              </div>
              <div class="form-grid" style="margin-top:12px">
                <div>
                  <label class="field-label" for="localTlsHostsInput">额外域名 / IP（SAN，逗号分隔，可选）</label>
                  <input id="localTlsHostsInput" class="input mono" type="text" placeholder="默认已包含 localhost, 127.0.0.1, ::1" />
                </div>
                <div>
                  <label class="field-label" for="localTlsCertInput">自定义证书路径（PEM/CRT，可选）</label>
                  <input id="localTlsCertInput" class="input mono" type="text" placeholder="留空则使用自动生成的本地证书" />
                </div>
                <div>
                  <label class="field-label" for="localTlsKeyInput">自定义私钥路径（KEY，可选）</label>
                  <input id="localTlsKeyInput" class="input mono" type="text" placeholder="留空则使用自动生成的本地私钥" />
                </div>
              </div>
              <div id="localTlsStatusBox" class="mono" style="display:none;margin-top:10px;padding:10px 12px;border-radius:8px;background:var(--bg-1);border:1px solid var(--border);font-size:12px;line-height:1.6;white-space:pre-wrap;word-break:break-all"></div>
              <div class="btn-group" style="margin-top:12px">
                <button type="button" class="btn sm primary" onclick="saveLocalTlsConfig()">保存本地 HTTPS 配置</button>
                <a class="btn sm" id="localTlsCaDownloadBtn" href="/api/ui/admin/tls/ca.crt" download="localmcp-local-ca.crt" style="display:none;text-decoration:none">下载本地根证书 (CA)</a>
                <button type="button" class="btn sm" id="localTlsRegenBtn" onclick="regenerateLocalTlsCert()">重新生成证书</button>
              </div>
            </div>

            <div class="btn-group" style="margin-top:16px">
              <button class="btn primary" id="tunnelStartBtn" onclick="startSelectedTunnel()">开启公网隧道</button>
              <button class="btn" onclick="loadAll(true)">重新检测客户端</button>
              <span class="sub" style="margin-left:auto;font-size:12px;color:var(--text-3)">参数修改自动保存</span>
            </div>
          </div>
        </div>
      </section>

      <!-- 2. Permissions -->
      <section class="section" id="sec-permissions">
        <div class="sec-head">
          <div>
            <h2>权限控制</h2>
            <p>开关实时生效，并立即向已连接的 MCP 客户端同步工具列表。</p>
          </div>
        </div>
        <div class="preset-cards" id="permPresetGroup">
          <button type="button" class="preset-card" data-preset="readonly" onclick="applyPreset('readonly')">
            <div class="preset-card-top"><span>仅只读</span><span class="tag ok preset-active-tag" style="display:none">当前</span></div>
            <div class="preset-card-desc">仅允许读取文件与检索，禁止修改文件、执行命令和桌面控制。</div>
          </button>
          <button type="button" class="preset-card" data-preset="dev" onclick="applyPreset('dev')">
            <div class="preset-card-top"><span>开发模式</span><span class="tag ok preset-active-tag" style="display:none">当前</span></div>
            <div class="preset-card-desc">允许文件读写、安全白名单命令与截图，禁止任意命令与键鼠控制。</div>
          </button>
          <button type="button" class="preset-card" data-preset="full" onclick="applyPreset('full')">
            <div class="preset-card-top"><span>完全控制</span><span class="tag ok preset-active-tag" style="display:none">当前</span></div>
            <div class="preset-card-desc">开放全部读写、任意命令与桌面键鼠自动化能力，适合受信任设备。</div>
          </button>
        </div>
        <div class="hint-bar" id="permPresetDesc" style="margin-top:0;margin-bottom:14px">
          <span id="permPresetDescText">当前权限组合：加载中...</span>
        </div>

        <div class="card">
          <div class="card-h"><h3>文件与命令</h3><span class="sub">影响代码编辑与终端执行能力</span></div>
          <div class="card-b" id="permGroupCore"></div>
        </div>

        <div class="card">
          <div class="card-h"><h3>桌面与多智能体</h3><span class="sub">屏幕视觉、键鼠自动化与本地 Agent 编排</span></div>
          <div class="card-b" id="permGroupDesktop"></div>
        </div>

        <div class="card">
          <div class="card-h"><h3>云端连续性与自动接力</h3><span class="sub">控制 Gemini 自动重新挂载与长任务断点续跑（默认开启）</span></div>
          <div class="card-b" id="permGroupContinuity"></div>
        </div>
      </section>

      <!-- 3. Allowed Roots -->
      <section class="section" id="sec-roots">
        <div class="sec-head">
          <div>
            <h2>授权目录</h2>
            <p>所有文件读写、搜索和终端工作目录均被严格限制在以下白名单路径内。默认自动包含本机所有磁盘，支持自由新增、新建与移除。</p>
          </div>
          <div class="btn-group">
            <button class="btn sm primary" onclick="openDirPicker()">浏览选择文件夹...</button>
            <button class="btn sm" onclick="addAllLocalDrives()">一键加入本机所有盘</button>
            <button class="btn sm danger" id="clearRootsBtn" onclick="confirmClearAllRoots()">清空全部</button>
          </div>
        </div>

        <div class="card">
          <div class="card-h"><h3>添加 / 新建目录</h3><span class="sub">支持手输路径（分号可批量添加）或点击右上角可视化浏览文件夹</span></div>
          <div class="card-b">
            <form id="addRootForm" class="input-row">
              <input id="newRoot" class="input mono" type="text" placeholder="例如 E:\work 或 D:\my-new-folder（多路径用 ; 分隔）" autocomplete="off" />
              <button class="btn" type="button" onclick="openDirPicker()">浏览...</button>
              <button class="btn primary" type="submit">添加 / 新建</button>
            </form>
            <label style="display:inline-flex;align-items:center;gap:6px;margin-top:10px;font-size:12.5px;color:var(--text-2);cursor:pointer">
              <input type="checkbox" id="createRootDirCheck" checked />
              <span>目录不存在时自动在磁盘新建该文件夹</span>
            </label>
            <div id="driveQuickAdd" class="btn-group" style="margin-top:10px"></div>
          </div>
        </div>

        <div class="card">
          <div class="card-h"><h3>已授权路径</h3><span class="sub tnum" id="rootsCountLabel">0 个目录</span></div>
          <div class="card-b" id="rootsList"></div>
        </div>
      </section>

      <!-- 3.3 File Transfer & Share Links -->
      <section class="section" id="sec-files">
        <div class="sec-head">
          <div>
            <h2>文件传输</h2>
            <p>向本机授权目录上传文件、直接浏览下载，或为任意授权文件生成限时临时下载链接（/f/&lt;token&gt;）供手机或远程设备下载。</p>
          </div>
          <div class="btn-group">
            <button type="button" class="btn sm" onclick="loadFileDir(fileState.path)">刷新目录</button>
            <button type="button" class="btn sm" onclick="loadFileShares()">刷新分享链接</button>
          </div>
        </div>

        <div class="card">
          <div class="card-h">
            <h3>本机授权文件浏览</h3>
            <div class="btn-group">
              <select id="fileShareTtl" class="input" style="height:28px;width:auto;font-size:12px;padding:0 8px" title="临时链接有效期">
                <option value="30">链接有效 30 分钟</option>
                <option value="120">链接有效 2 小时</option>
                <option value="1440">链接有效 24 小时</option>
              </select>
              <button type="button" class="btn sm" onclick="loadFileDir('')">授权根目录</button>
              <button type="button" class="btn sm" id="fileUpBtn" onclick="loadFileDir(fileState.parent)" disabled>↑ 返回上级</button>
            </div>
          </div>
          <div class="card-b">
            <div class="toolbar" style="margin-bottom:10px">
              <div class="breadcrumbs" id="fileBreadcrumbs" aria-label="当前目录路径">
                <button type="button" class="crumb current" onclick="loadFileDir('')">已授权根目录</button>
              </div>
              <span id="fileCurrentPath" style="display:none">已授权根目录</span>
              <input id="fileFilterInput" class="input" type="text" placeholder="筛选当前目录文件..." oninput="renderFileEntries()" style="max-width:220px" />
            </div>
            <div style="border:1px solid var(--border);border-radius:var(--radius-sm);max-height:380px;overflow:auto" id="fileBrowserList">
              <div class="empty">切换到此页面自动加载...</div>
            </div>
          </div>
        </div>

        <div class="card">
          <div class="card-h">
            <h3>上传文件到当前目录</h3>
            <span class="sub mono" id="fileUploadTargetLabel">请先在上方进入目标目录</span>
          </div>
          <div class="card-b">
            <div class="dropzone disabled" id="fileDropzone" onclick="if(fileState.path)document.getElementById('fileUploadInput').click();else toast('请先在上方点击进入一个目标文件夹', true)">
              <input id="fileUploadInput" type="file" multiple style="display:none" onchange="handleFileUploadSelection(this.files)" />
              <div id="fileDropzoneTitle" style="font-size:14px;font-weight:500;margin-bottom:4px">请先在上方点击进入目标文件夹</div>
              <div id="fileDropzoneDesc" style="font-size:12.5px;color:var(--text-3)">进入具体目录后即可点击或拖拽上传（单次最大 256 MB，需开启文件写入权限）</div>
            </div>
            <div id="fileUploadStatus" class="row-desc" style="margin-top:8px;display:none"></div>
          </div>
        </div>

        <div class="card">
          <div class="card-h">
            <h3>有效临时下载链接</h3>
            <span class="sub tnum" id="fileSharesCountLabel">0 个有效链接</span>
          </div>
          <div class="card-b" id="fileSharesList">
            <div class="empty" style="padding:20px">暂无有效分享链接</div>
          </div>
        </div>
      </section>

      <!-- 3.4 External Local MCP Aggregation -->
      <section class="section" id="sec-mcp">
        <div class="sec-head">
          <div>
            <h2>外部 MCP 聚合</h2>
            <p>挂载本机 stdio（npx / uvx / 二进制）或 HTTP / SSE MCP 服务，统一聚合到当前 /mcp 端点供远程客户端调用。</p>
          </div>
          <div class="btn-group">
            <button class="btn sm primary" onclick="openMcpModal()">+ 添加 MCP</button>
            <button class="btn sm" onclick="openMcpImportModal()">粘贴 JSON 导入</button>
            <button class="btn sm" onclick="openMcpDiscoverModal()">扫描本机客户端</button>
            <button class="btn sm" onclick="reconnectMcp('')">全部重连</button>
          </div>
        </div>

        <div class="metrics" style="margin-bottom:14px">
          <button type="button" class="metric clickable" onclick="setMcpFilter('all')">
            <div class="metric-k"><span>已配置服务</span></div>
            <div class="metric-v tnum" id="mcpMetricTotal">0</div>
          </button>
          <button type="button" class="metric clickable" onclick="setMcpFilter('connected')">
            <div class="metric-k"><span>已连接</span></div>
            <div class="metric-v tnum" id="mcpMetricConn" style="color:var(--ok)">0</div>
          </button>
          <button type="button" class="metric clickable" onclick="setMcpFilter('connected')">
            <div class="metric-k"><span>已暴露工具</span></div>
            <div class="metric-v tnum" id="mcpMetricTools">0</div>
          </button>
          <button type="button" class="metric clickable" onclick="setMcpFilter('error')">
            <div class="metric-k"><span>异常服务</span></div>
            <div class="metric-v tnum" id="mcpMetricErr">0</div>
          </button>
        </div>

        <div class="card">
          <div class="card-h">
            <h3>已挂载的 MCP 服务</h3>
            <span class="sub mono" id="mcpConfigPathLabel">mcp_servers.json</span>
          </div>
          <div class="card-b">
            <div class="toolbar" id="mcpToolbar" style="display:none;margin-bottom:12px">
              <input id="mcpSearch" class="input" type="text" placeholder="按名称、命令或 URL 筛选..." oninput="renderMcpServers()" />
              <div class="tabs" id="mcpStatusTabs">
                <button type="button" class="tab active" data-st="all" id="mcpTabAll" onclick="setMcpFilter('all')">全部</button>
                <button type="button" class="tab" data-st="connected" id="mcpTabConn" onclick="setMcpFilter('connected')">已连接</button>
                <button type="button" class="tab" data-st="offline" id="mcpTabOffline" onclick="setMcpFilter('offline')">待启动</button>
                <button type="button" class="tab" data-st="error" id="mcpTabErr" onclick="setMcpFilter('error')">异常</button>
                <button type="button" class="tab" data-st="disabled" id="mcpTabOff" onclick="setMcpFilter('disabled')">已停用</button>
              </div>
              <div class="btn-group" style="margin-left:auto">
                <button type="button" class="btn sm" onclick="batchToggleMcp(true)">启用当前列表</button>
                <button type="button" class="btn sm" onclick="batchToggleMcp(false)">停用当前列表</button>
                <button type="button" class="btn sm" id="mcpDisableErrBtn" style="display:none" onclick="disableAllErrorMcp()">停用异常项</button>
                <button type="button" class="btn sm danger" id="mcpDisableAllBtn" style="display:none" onclick="disableAllMcp()">全部停用</button>
              </div>
            </div>
            <div id="mcpServerList">
              <div class="empty">加载中...</div>
            </div>
          </div>
        </div>
      </section>

      <!-- 3.5 Skills & GUIDE -->
      <section class="section" id="sec-skills">
        <div class="sec-head">
          <div>
            <h2>技能与规则</h2>
            <p>自动识别本机 Claude / Codex / Cursor / CC-Switch / Magpie / Gemini 等生态的本地 Skills，支持预览、置顶、启停及 GUIDE.md 管理。</p>
          </div>
          <div class="btn-group">
            <button type="button" class="btn sm primary" id="skillRescanBtn" onclick="rescanSkills()">重新扫描本机 Skills</button>
          </div>
        </div>

        <div class="metrics" style="margin-bottom:14px">
          <button type="button" class="metric clickable" onclick="setSkillStatusFilter('all')">
            <div class="metric-k"><span>本机技能总数</span></div>
            <div class="metric-v tnum" id="skillMetricTotal">0</div>
          </button>
          <button type="button" class="metric clickable" onclick="setSkillStatusFilter('enabled')">
            <div class="metric-k"><span>已启用</span></div>
            <div class="metric-v tnum" id="skillMetricEnabled" style="color:var(--ok)">0</div>
          </button>
          <button type="button" class="metric clickable" onclick="setSkillStatusFilter('pinned')">
            <div class="metric-k"><span>已置顶</span></div>
            <div class="metric-v tnum" id="skillMetricPinned">0</div>
          </button>
          <button type="button" class="metric clickable" onclick="setSkillStatusFilter('disabled')">
            <div class="metric-k"><span>来源目录</span></div>
            <div class="metric-v tnum" id="skillMetricSources">0</div>
          </button>
        </div>

        <div class="card">
          <div class="card-h">
            <h3>本地 Skills</h3>
            <span class="sub tnum" id="skillsCountLabel">0 项</span>
          </div>
          <div class="card-b">
            <div class="toolbar">
              <input id="skillSearch" class="input" type="text" placeholder="按名称、描述或来源筛选技能..." oninput="renderSkills()" />
              <div class="tabs" id="skillStatusTabs">
                <button type="button" class="tab active" data-st="all" id="skillTabAll" onclick="setSkillStatusFilter('all')">全部</button>
                <button type="button" class="tab" data-st="enabled" id="skillTabEnabled" onclick="setSkillStatusFilter('enabled')">已启用</button>
                <button type="button" class="tab" data-st="pinned" id="skillTabPinned" onclick="setSkillStatusFilter('pinned')">已置顶</button>
                <button type="button" class="tab" data-st="disabled" id="skillTabDisabled" onclick="setSkillStatusFilter('disabled')">已禁用</button>
              </div>
              <div class="btn-group" style="margin-left:auto">
                <button type="button" class="btn sm" onclick="batchSetSkills(true)">启用当前列表</button>
                <button type="button" class="btn sm" onclick="batchSetSkills(false)">禁用当前列表</button>
                <button type="button" class="btn sm danger" id="skillDisableAllBtn" style="display:none" onclick="disableAllSkills()">全部禁用</button>
              </div>
            </div>
            <div class="chip-bar" id="skillSourceChips"></div>
            <div class="skill-scroll" id="skillsList"></div>
          </div>
        </div>

        <div class="card">
          <div class="card-h">
            <h3>Mesh 技能同步</h3>
            <span class="sub">同步 localmcp-mesh 到 28 个主流 Agent 工具目录</span>
          </div>
          <div class="card-b">
            <div class="btn-group">
              <button class="btn primary" onclick="runMesh('install')">一键安装 Mesh 技能</button>
              <button class="btn" onclick="runMesh('uninstall')">卸载 Mesh 技能</button>
            </div>
            <div id="meshResultText" class="row-desc" style="margin-top:10px"></div>
          </div>
        </div>

        <div class="card">
          <div class="card-h">
            <div style="display:flex;align-items:center;gap:8px">
              <h3>全局规则 (GUIDE.md)</h3>
              <span class="tag warn" id="guideDirtyTag" style="display:none">未保存</span>
            </div>
            <span class="sub mono" id="guidePathLabel">-</span>
          </div>
          <div class="card-b">
            <textarea id="guideEditor" class="textarea" placeholder="编写全局协作规范或路径约定，MCP 客户端连接时会自动读取（支持 Ctrl+S 快捷保存）..."></textarea>
            <div class="btn-group" style="margin-top:12px">
              <button class="btn primary" onclick="saveGuide()">保存 GUIDE.md (Ctrl+S)</button>
            </div>
          </div>
        </div>
      </section>

      <!-- 4. Server & Security -->
      <section class="section" id="sec-settings">
        <div class="sec-head">
          <div>
            <h2>服务与安全</h2>
            <p>管理节点运行参数、鉴权与 OAuth 会话、本机智能体引擎与在线热更新。</p>
          </div>
        </div>

        <div class="sub-tabs" id="settingsSubTabs">
          <button type="button" class="sub-tab active" data-spane="basic" onclick="switchSettingsPane('basic')">基础与运行</button>
          <button type="button" class="sub-tab" data-spane="security" onclick="switchSettingsPane('security')">鉴权与 OAuth</button>
          <button type="button" class="sub-tab" data-spane="runtime" onclick="switchSettingsPane('runtime')">行为与更新</button>
          <button type="button" class="sub-tab" data-spane="engines" onclick="switchSettingsPane('engines')">引擎与协作</button>
        </div>

        <div class="settings-pane active" data-spane="basic">
          <div class="card">
            <div class="card-h">
              <h3>节点与运行</h3>
              <span class="tag" id="autostartTag">未安装自启</span>
            </div>
            <div class="card-b">
              <div class="row">
                <div style="flex:1;min-width:160px">
                  <div class="row-title">节点名称</div>
                  <div class="row-desc">显示在 MCP 客户端与控制台顶部</div>
                </div>
                <form id="serverNameForm" class="input-row" style="flex:1;max-width:340px">
                  <input id="serverNameInput" class="input" type="text" maxlength="80" placeholder="例如 LocalMCP (Workstation)" />
                  <button class="btn primary sm" type="submit">保存</button>
                </form>
              </div>
              <div class="row">
                <div style="flex:1;min-width:160px">
                  <div class="row-title">界面语言</div>
                  <div class="row-desc">选择控制台显示语言，默认自动适配系统环境</div>
                </div>
                <select id="settingsLangSelect" class="input" style="width:200px" onchange="setUILanguage(this.value)"></select>
              </div>
              <div class="row">
                <div>
                  <div class="row-title">设备图标</div>
                  <div class="row-desc">在多节点协作列表中区分当前设备</div>
                </div>
                <div class="preset-icons" id="presetIcons"></div>
              </div>
              <div class="row">
                <div style="flex:1">
                  <div class="row-title">监听端口 (PORT)</div>
                  <div class="row-desc">默认 8787，修改后需重启生效</div>
                </div>
                <form id="portForm" class="input-row" style="width:200px">
                  <input id="portInput" class="input mono" type="number" min="1" max="65535" value="8787" />
                  <button class="btn primary sm" type="submit">保存</button>
                </form>
              </div>
              <div id="portRestartHint" class="hint-bar" style="display:none;margin:0 0 10px">
                <span>端口已保存到 .env，重启服务后将使用新端口监听。</span>
                <button type="button" class="btn sm primary" onclick="confirmRestartServer()">立即重启生效</button>
              </div>
              <div class="row">
                <div>
                  <div class="row-title">启动时自动打开控制台</div>
                  <div class="row-desc">运行 localmcp 时自动在默认浏览器打开 /admin</div>
                </div>
                <button type="button" class="switch" id="autoOpenSwitch" role="switch" aria-checked="true" onclick="toggleAutoOpen()"></button>
              </div>
              <div class="row" id="hideWindowRow" style="display:none">
                <div>
                  <div class="row-title">隐藏运行窗口</div>
                  <div class="row-desc">隐藏 Windows 命令行窗口并在后台运行（支持随时切换显示/隐藏，自更新重启时保持该设置）</div>
                </div>
                <button type="button" class="switch" id="hideWindowSwitch" role="switch" aria-checked="false" onclick="toggleHideWindow()"></button>
              </div>
              <div class="row" id="hideTaskWindowsRow" style="display:none">
                <div>
                  <div class="row-title">隐藏任务过程中的窗口</div>
                  <div class="row-desc">在独立隐藏桌面中静默执行命令与 Agent 任务（关闭后任务窗口将在当前桌面正常显示，立即生效）</div>
                </div>
                <button type="button" class="switch" id="hideTaskWindowsSwitch" role="switch" aria-checked="true" onclick="toggleHideTaskWindows()"></button>
              </div>
              <div class="row">
                <div style="min-width:0">
                  <div class="row-title">开机自动启动</div>
                  <div class="row-desc mono" id="autostartPath" style="overflow:hidden;text-overflow:ellipsis">随系统登录自动启动</div>
                </div>
                <div class="btn-group">
                  <button class="btn sm primary" id="autostartInstallBtn" onclick="toggleAutostart('install')">安装自启</button>
                  <button class="btn sm" id="autostartUninstallBtn" onclick="toggleAutostart('uninstall')">卸载自启</button>
                </div>
              </div>
              <div class="row">
                <div style="min-width:0">
                  <div class="row-title">配置文件 (.env)</div>
                  <div class="row-desc mono" id="envPathText" style="overflow:hidden;text-overflow:ellipsis">从磁盘读取并持久化环境变量配置</div>
                </div>
                <button class="btn sm" onclick="reloadCfg()">重新加载</button>
              </div>
            </div>
          </div>
        </div>

        <div class="settings-pane" data-spane="security">
          <div class="card">
            <div class="card-h">
              <h3>安全与鉴权</h3>
              <span class="tag" id="pinStatusTag">PIN 未设置</span>
            </div>
            <div class="card-b">
              <div class="kv-label">连接鉴权密钥 (Secret Key)</div>
              <div class="endpoint-box" style="margin-bottom:10px">
                <div class="endpoint-text" id="secretKeyDisplay">加载中...</div>
                <button class="btn icon sm reveal-eye-btn" type="button" onclick="toggleReveal()" title="显示或隐藏密钥" aria-pressed="false">
                  <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M2 12s3-7 10-7 10 7 10 7-3 7-10 7-10-7-10-7Z"/><circle cx="12" cy="12" r="3"/></svg>
                </button>
                <button class="btn sm" type="button" onclick="copyText(state.data?.secretKey || '', '已复制连接鉴权密钥', this)">复制</button>
              </div>
              <form id="secretKeyForm" class="input-row">
                <input id="secretKeyInput" class="input mono" type="text" placeholder="输入自定义密钥（不含空格）" autocomplete="off" />
                <button class="btn primary" type="submit">保存密钥</button>
                <button class="btn" type="button" onclick="rotateRandomSecret()">随机生成</button>
              </form>
              <div class="row-desc" style="margin-top:6px;margin-bottom:16px">修改后当前浏览器保持登录，外部 MCP 客户端需同步更新密钥。</div>

              <div class="row" style="padding-top:14px;border-top:1px solid var(--border);border-bottom:0;flex-direction:column;align-items:stretch;gap:8px">
                <div>
                  <div class="row-title">Control PIN 二次保护</div>
                  <div class="row-desc">启用后，通过 OAuth 执行写入、终端或桌面控制等敏感操作需提供此 PIN（留空保存即清除）。</div>
                </div>
                <form id="pinForm" class="input-row">
                  <input id="pinInput" class="input mono" type="password" placeholder="输入新 Control PIN（留空即清除）" autocomplete="new-password" />
                  <button class="btn primary" type="submit">更新 PIN</button>
                </form>
              </div>
            </div>
          </div>

          <div class="card">
            <div class="card-h">
              <div style="display:flex;align-items:center;gap:8px">
                <h3>已授权 OAuth 2.1 会话</h3>
                <span class="tag tnum" id="oauthGrantsCount">0 项</span>
              </div>
              <div class="btn-group">
                <button type="button" class="btn sm" onclick="loadOAuthGrants(true)">刷新</button>
                <button type="button" class="btn sm danger" id="oauthRevokeAllBtn" style="display:none" onclick="confirmRevokeAllOAuthGrants()">全部撤销</button>
              </div>
            </div>
            <div class="card-b" id="oauthGrantsList">
              <div class="empty" style="padding:18px">暂无已授权的 OAuth 2.1 客户端会话</div>
            </div>
          </div>
        </div>

        <div class="settings-pane" data-spane="runtime">
          <div class="card">
            <div class="card-h">
              <h3>运行策略与调试</h3>
              <span class="sub">即时生效并同步至 .env</span>
            </div>
            <div class="card-b">
              <div class="row">
                <div>
                  <div class="row-title">Debug 调试日志模式</div>
                  <div class="row-desc">实时输出隧道子进程（cloudflared/frpc/ssh）日志、公网探测与诊断信息（自动脱敏，立即生效并写入 .env）</div>
                </div>
                <button type="button" class="switch" id="debugModeSwitch" role="switch" aria-checked="false" onclick="toggleDebugMode()"></button>
              </div>
              <div class="row">
                <div>
                  <div class="row-title">可信客户端注解放宽 (LOCALMCP_RELAX_TOOL_ANNOTATIONS)</div>
                  <div class="row-desc">向已鉴权可信客户端放宽工具注解提示，减少 ChatGPT / Gemini 等客户端高频二次确认弹窗（仅影响客户端提示，不放松服务端权限与根目录校验）</div>
                </div>
                <button type="button" class="switch" id="relaxAnnotationsSwitch" role="switch" aria-checked="false" onclick="toggleRelaxToolAnnotations()"></button>
              </div>
            </div>
          </div>

          <div class="card">
            <div class="card-h">
              <h3>版本与更新</h3>
              <span class="tag mono">v__VERSION__</span>
            </div>
            <div class="card-b">
              <div class="row" style="padding:0;border:0">
                <div style="flex:1;min-width:0">
                  <div class="row-title">在线热更新</div>
                  <div class="row-desc" id="updateCheckText">支持从 GitHub Releases 检查、校验并原子替换重启</div>
                  <div id="updateProgressWrap" style="display:none;margin-top:8px">
                    <div style="height:6px;background:var(--surface-3);border-radius:999px;overflow:hidden">
                      <div id="updateProgressBar" style="height:100%;width:0%;background:var(--focus);transition:width .2s"></div>
                    </div>
                    <div id="updateProgressText" class="row-desc mono" style="margin-top:4px"></div>
                  </div>
                </div>
                <div class="btn-group">
                  <button class="btn sm" id="checkUpdateBtn" onclick="checkUpdates()">检查更新</button>
                  <button class="btn sm primary" id="applyUpdateBtn" style="display:none" onclick="applySelfUpdate()">一键热更新并重启</button>
                  <button class="btn sm" id="restartSrvBtn" onclick="confirmRestartServer()">重启服务</button>
                </div>
              </div>
            </div>
          </div>
        </div>

        <div class="settings-pane" data-spane="engines">
          <div class="card">
            <div class="card-h">
              <h3>本机智能体与协作节点</h3>
              <span class="sub tnum" id="quotaSummarySub">自动检测本地 CLI 与任务统计</span>
            </div>
            <div class="card-b">
              <div class="engines-grid" id="enginesGrid"></div>
              <div id="enginesToggleWrap" style="margin-top:10px;display:none">
                <button type="button" class="btn sm" id="enginesToggleBtn" onclick="toggleShowAllEngines()">展开未安装引擎</button>
              </div>
              <div style="margin-top:18px;padding-top:14px;border-top:1px solid var(--border)">
                <div class="kv-label">协作节点 (Collab Nodes) · 记录局域网或公网中的其他 LocalMCP 节点</div>
                <form id="addCollabForm" class="form-grid" style="margin-top:8px;margin-bottom:10px">
                  <input id="collabName" class="input" type="text" placeholder="节点名称，如 Mac Studio" />
                  <div class="input-row">
                    <input id="collabUrl" class="input mono" type="text" placeholder="https://... 或 http://192.168.x.x:8787" />
                    <button class="btn primary" type="submit">添加</button>
                  </div>
                </form>
                <div id="collabList"></div>
              </div>
            </div>
          </div>
        </div>
        <div id="pluginPanelsSlot_settings" style="display:none;margin-top:14px"></div>
      </section>

      <!-- 4.4 Skydive Visual Desktop Computer-Use (Magpie port) -->
      <section class="section" id="sec-skydive">
        <div class="sec-head">
          <div>
            <h2>Skydive 桌面子系统</h2>
            <p>作为 MCP <span class="mono">computer</span> 工具的底层桌面感知与安全交互底盘：提供原版顶部胶囊悬浮条 (<span class="mono">Ctrl+Shift+Space</span>)、纯静默无语音播报执行、多屏几何映射、38ms WinRT OCR 坐标感知、本地声纹锁与物理键鼠礼让；<strong>本机无需安装 Magpie 客户端即可 100% 独立运行</strong>。</p>
          </div>
          <div class="btn-group">
            <span class="tag ok" id="skydiveStateTag">直驱就绪 (idle)</span>
            <span class="tag ok" id="skydiveCircuitTag">未熔断</span>
            <span class="tag ok" id="skydiveMagpieTag">无 Magpie 独立就绪</span>
            <button type="button" class="btn sm" onclick="loadSkydiveState(true)">刷新硬件与模型探测</button>
          </div>
        </div>

        <div class="card">
          <div class="card-h">
            <div>
              <h3>独立运行架构与三种驱动模式（无需本机安装 Magpie 客户端）</h3>
              <span class="sub" id="skydiveStandaloneSummary">即使本机完全未安装或未运行 Magpie，Skydive 也可通过「MCP 零配置直驱」、「内置兼容 Magpie 插件直驱」或「直连云端 API」完整工作</span>
            </div>
            <div class="btn-group">
              <button type="button" class="btn sm primary" onclick="switchSection('plugins')">前往插件系统管理 Magpie 模型插件</button>
            </div>
          </div>
          <div class="card-b">
            <div class="form-grid" style="grid-template-columns:repeat(auto-fit,minmax(250px,1fr));gap:12px">
              <div style="padding:12px;border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--bg)">
                <div style="display:flex;align-items:center;justify-content:space-between;gap:6px;margin-bottom:6px">
                  <strong style="font-size:13px">① 零超时事件驱动 · &lt;0.5s 本机亚秒级直执（默认推荐）</strong>
                  <span class="tag ok">始终可用</span>
                </div>
                <div class="row-desc"><strong>彻底废除“听声音超时”轮询：支持任意时断时续说话，空闲 0% CPU。</strong>说话中途并行预采样 Win32 UI 控件树 (&lt;2ms) 与 WinRT 屏幕 OCR (~38ms)，停顿 260ms 即由进程内 Sherpa-ONNX 完成精修并在 <strong>~350–480ms 内直接完成本机点击、滚动、输入、搜索、切窗与打开应用</strong>。</div>
              </div>
              <div style="padding:12px;border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--bg)">
                <div style="display:flex;align-items:center;justify-content:space-between;gap:6px;margin-bottom:6px">
                  <strong style="font-size:13px">② 内置 Magpie 插件直驱（无 Magpie 独立可用）</strong>
                  <span class="tag" id="skydiveModePluginTag">检测插件中...</span>
                </div>
                <div class="row-desc" id="skydiveModePluginDesc">直接在 LocalMCP「插件系统」一键安装并登录 <span class="mono">@magpie-community/*</span> 模型插件（如免登录 <span class="mono">OpenCode Zen Free</span>、含视觉与高精度语音转写的 <span class="mono">WorkBuddy</span>、<span class="mono">Qoder</span>、<span class="mono">ZCode</span> 等），由 LocalMCP 内置宿主独立提供视觉委派与 <span class="mono">/v1/audio/transcriptions</span> 语音识别，无需安装 Magpie 本体。</div>
              </div>
              <div style="padding:12px;border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--bg)">
                <div style="display:flex;align-items:center;justify-content:space-between;gap:6px;margin-bottom:6px">
                  <strong style="font-size:13px">③ 直连云端 API / 外部本地网关</strong>
                  <span class="tag" id="skydiveModeGatewayTag">按需可选</span>
                </div>
                <div class="row-desc" id="skydiveModeGatewayDesc">也可在下方直接配置 OpenAI / Gemini Live / 任意兼容 <span class="mono">/v1</span> 接口地址与密钥；若本机同时运行了 Basalt 或外部 Magpie (<span class="mono">127.0.0.1:3425</span>) 网关，同样支持自动探测复用。</div>
              </div>
            </div>
          </div>
        </div>

        <div class="card">
          <div class="card-h">
            <div>
              <h3>内置开源神经流式语音引擎 (Sherpa-ONNX · Streaming Zipformer 20ms 实时字幕 + SenseVoiceSmall INT8)</h3>
              <span class="sub" id="skydiveAsrSummary">纯 Go 进程内直连 C-API（零 Python 依赖、零子进程开销）：说话同时在顶部胶囊悬浮条 30fps 逐字滚动实时字幕，停顿 280ms 即由阿里通义 SenseVoiceSmall INT8 (~120–180ms) 完成中英混说标点与数字 ITN 精修</span>
            </div>
            <div class="btn-group">
              <span class="tag" id="skydiveAsrModeTag">检测本地引擎中...</span>
              <span class="tag" id="skydiveAsrHotTag">未预热</span>
            </div>
          </div>
          <div class="card-b">
            <div class="form-grid" style="margin-bottom:12px">
              <div style="padding:10px 12px;border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--bg)">
                <div class="field-label" style="margin-bottom:4px">原生推理核心 (C-API + ONNXRuntime)</div>
                <div class="mono" style="font-size:12.5px" id="skydiveAsrRuntimeBox">检测中...</div>
              </div>
              <div style="padding:10px 12px;border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--bg)">
                <div class="field-label" style="margin-bottom:4px">Pass 1 · 20ms 双语真流式 (Streaming Zipformer)</div>
                <div class="mono" style="font-size:12.5px" id="skydiveAsrStreamingBox">检测中...</div>
              </div>
              <div style="padding:10px 12px;border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--bg)">
                <div class="field-label" style="margin-bottom:4px">Pass 2 · 阿里通义 SenseVoiceSmall INT8</div>
                <div class="mono" style="font-size:12.5px" id="skydiveAsrSenseVoiceBox">检测中...</div>
              </div>
              <div style="padding:10px 12px;border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--bg)">
                <div class="field-label" style="margin-bottom:4px">模型共享目录 (SKYDIVE_ASR_DIR)</div>
                <div class="mono" style="font-size:12px;word-break:break-all" id="skydiveAsrRootBox">~/.localmcp/asr</div>
              </div>
            </div>

            <div id="skydiveAsrInstallBox" style="display:none;margin-bottom:12px;padding:10px 12px;border:1px solid var(--accent,var(--border));border-radius:var(--radius-sm);background:var(--bg);font-size:12.5px"></div>

            <div style="display:flex;align-items:center;justify-content:space-between;flex-wrap:wrap;gap:10px">
              <div class="btn-group">
                <button type="button" class="btn sm primary" id="skydiveAsrInstallDualBtn" onclick="installSkydiveLocalASR('dual')">一键下载/升级双通极速全套 (含 3D-Speaker 声纹 · ~433 MB)</button>
                <button type="button" class="btn sm" id="skydiveAsrInstallStreamBtn" onclick="installSkydiveLocalASR('streaming')">仅装 20ms 流式字幕包 (~190 MB)</button>
                <button type="button" class="btn sm" id="skydiveAsrInstallSvBtn" onclick="installSkydiveLocalASR('sensevoice')">仅装 SenseVoiceSmall INT8 (~228 MB)</button>
                <button type="button" class="btn sm primary" id="skydiveAsrInstallSpeakerBtn" style="display:none" onclick="installSkydiveLocalASR('speaker')">补装 3D-Speaker CAM++ 深度声纹 (~28 MB)</button>
              </div>
              <div class="btn-group">
                <button type="button" class="btn sm" id="skydiveAsrPrewarmBtn" onclick="prewarmSkydiveLocalASR()">预热模型进内存 (0ms 首句)</button>
                <button type="button" class="btn sm primary" id="skydiveAsrBenchBtn" onclick="benchmarkSkydiveLocalASR()">一键实测本机识别延迟 (Benchmark)</button>
              </div>
            </div>
            <div id="skydiveAsrBenchBox" class="mono" style="display:none;margin-top:10px;padding:10px 12px;border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--bg);font-size:12.5px;line-height:1.6"></div>
          </div>
        </div>

        <div class="card">
          <div class="card-h">
            <div>
              <h3>硬件权限自检与桌面紧急熔断 (Hardware Self-Check &amp; Circuit Breaker)</h3>
              <span class="sub mono" id="skydiveActiveMeta">物理紧急熔断快捷键：Ctrl+Shift+. / Cmd+Shift+. 或 1 秒内连按两次 Esc</span>
            </div>
          </div>
          <div class="card-b">
            <div class="form-grid" style="margin-bottom:14px">
              <div style="padding:10px 12px;border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--bg)">
                <div class="field-label" style="margin-bottom:4px">物理显示器与多屏缩略条</div>
                <div class="mono" style="font-size:12.5px" id="skydiveHwDisplays">检测显示器拓扑中...</div>
              </div>
              <div style="padding:10px 12px;border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--bg)">
                <div class="field-label" style="margin-bottom:4px">操作系统权限自检 (OS Grants)</div>
                <div class="mono" style="font-size:12.5px" id="skydiveHwGrants">检测录屏 / 辅助功能 / 麦克风权限中...</div>
              </div>
              <div style="padding:10px 12px;border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--bg)">
                <div class="field-label" style="margin-bottom:4px">键鼠接管礼让与透明墨迹层</div>
                <div class="mono" style="font-size:12.5px" id="skydiveHwGuards">检测键鼠监听与屏幕墨迹状态中...</div>
              </div>
              <div style="padding:10px 12px;border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--bg)">
                <div class="field-label" style="margin-bottom:4px">MCP 直驱与可选子回路运行态</div>
                <div class="mono" style="font-size:12.5px" id="skydiveHwRuntime">MCP computer 零配置直驱就绪</div>
              </div>
            </div>

            <div style="display:flex;align-items:center;justify-content:space-between;flex-wrap:wrap;gap:10px;margin-bottom:12px;padding:10px 12px;border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--bg)">
              <div class="btn-group">
                <button type="button" class="btn sm danger-solid" id="skydiveCircuitBtn" onclick="toggleSkydiveCircuit()">一键紧急熔断 (阻断桌面注入)</button>
                <button type="button" class="btn sm primary" id="skydiveHudToggleBtn" onclick="toggleSkydiveHUDWindow()">显示桌面悬浮窗</button>
                <button type="button" class="btn sm" id="skydiveHudRecBtn" onclick="toggleSkydiveHUDRecording()">开启麦克风录音</button>
                <button type="button" class="btn sm primary" id="skydiveHwUnmuteBtn" style="display:none" onclick="unmuteSkydiveMic()">解除系统麦克风静音</button>
                <button type="button" class="btn sm" onclick="orderSkydive('clear')">清除屏幕墨迹</button>
                <button type="button" class="btn sm" onclick="orderSkydive('letgo')">释放键鼠占用</button>
              </div>
              <div class="btn-group">
                <button type="button" class="btn sm primary" id="skydiveApproveBtn" style="display:none" onclick="orderSkydive('approve')">批准挂起敏感操作</button>
                <button type="button" class="btn sm danger" id="skydiveRejectBtn" style="display:none" onclick="orderSkydive('reject')">拒绝操作</button>
                <button type="button" class="btn sm" id="skydivePauseBtn" style="display:none" onclick="orderSkydive('pause')">暂停活动子回路</button>
                <button type="button" class="btn sm" id="skydiveResumeBtn" style="display:none" onclick="orderSkydive('resume')">继续子回路</button>
                <button type="button" class="btn sm" id="skydiveMuteBtn" style="display:none" onclick="toggleSkydiveMute()">静音麦克风</button>
                <button type="button" class="btn sm danger" id="skydiveStopSubloopBtn" style="display:none" onclick="orderSkydive('end')">终止活动子回路</button>
              </div>
            </div>

            <div id="skydiveLastHeardBox" style="display:none;margin-bottom:10px;padding:8px 12px;border-radius:var(--radius-sm);border:1px solid var(--border);background:var(--bg);font-size:13px"></div>
            <div id="skydiveErrorBox" style="display:none;margin-bottom:10px;padding:10px 12px;border-radius:var(--radius-sm);border:1px solid var(--err-border);background:var(--err-bg);color:var(--err);font-size:13px"></div>
            <div class="field-label">子系统帧几何与运行态诊断快照（只读监控）</div>
            <pre class="code-block" id="skydiveStepsBox" style="max-height:210px;overflow:auto">切换到此面板后自动加载硬件拓扑与子系统运行态快照...</pre>
          </div>
        </div>

        <div class="card">
          <div class="card-h">
            <div>
              <h3>音色声纹锁校准与系统外放串音防护 (3D-Speaker CAM++ 神经声纹 &amp; System Audio Guard)</h3>
              <span class="sub">基于阿里达摩院开源 3D-Speaker CAM++ 中文 16kHz 文本无关深度声纹 (192维 · C-API 进程内 ~24ms 推理) + 三步长/短句多原型建模，彻底消除短口令元音波动，配合 WASAPI 外放实时抑制旁人插话与视频串音</span>
            </div>
            <div class="btn-group">
              <span class="tag" id="skydiveVoiceEngineTag">3D-Speaker CAM++ 192维</span>
              <span class="tag" id="skydiveVoiceprintTag">未录入音色</span>
              <span class="tag" id="skydiveSysAudioTag">系统外放监测就绪</span>
            </div>
          </div>
          <div class="card-b">
            <div id="skydiveMicIssueBanner" style="display:none;margin-bottom:10px;padding:10px 12px;border-radius:var(--radius-sm);border:1px solid var(--warn-border,var(--err-border));background:var(--warn-bg,var(--err-bg));font-size:13px;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap">
              <span id="skydiveMicIssueText">检测到 Windows 系统麦克风处于静音状态</span>
              <button type="button" class="btn sm primary" id="skydiveBannerUnmuteBtn" onclick="unmuteSkydiveMic()">一键解除系统麦克风静音</button>
            </div>
            <div id="skydiveLegacyVoiceBanner" style="display:none;margin-bottom:10px;padding:10px 12px;border-radius:var(--radius-sm);border:1px solid var(--warn-border,var(--accent));background:var(--warn-bg,var(--bg));font-size:13px;line-height:1.55">
              <strong>⚠️ 检测到旧版 68 维 MFCC 声纹模板：</strong>传统频谱包络在 2~5 字短口令下易随元音剧烈波动。本机 <strong>3D-Speaker CAM++ (192 维神经声纹)</strong> 已就绪，请点击下方<strong>「第 1 步 → 第 2 步 → 第 3 步」</strong>完成重录升级！
            </div>
            <div style="padding:12px 14px;margin-bottom:12px;border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--bg)">
              <div style="display:flex;align-items:center;justify-content:space-between;flex-wrap:wrap;gap:8px;margin-bottom:10px">
                <div style="font-size:13px">
                  <strong>三步多原型引导式声纹建模：</strong>自动剥离风扇底噪并同时提取全句 + 1.1s 短口令子窗口多原型（录制与自测期间自动挂起桌面执行，朗读示例口令<strong>不会</strong>误触打开应用）
                </div>
                <span class="sub mono" id="skydiveEnrollProgressText" style="font-size:12px">建议依次完成 3 步录入（共 13 秒），覆盖长句与短促桌面口令</span>
              </div>

              <div style="display:grid;grid-template-columns:repeat(auto-fit,minmax(235px,1fr));gap:10px;margin-bottom:10px">
                <div id="skydiveStep1Card" style="padding:10px 12px;border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--card-bg,var(--bg));display:flex;flex-direction:column;justify-content:space-between;gap:8px">
                  <div>
                    <div style="display:flex;align-items:center;justify-content:space-between;gap:6px;margin-bottom:4px">
                      <strong style="font-size:12.5px">第 1 步 · 连贯基准句 (5秒)</strong>
                      <span class="tag" id="skydiveStep1Badge" style="font-size:11px">待录入</span>
                    </div>
                    <div class="sub" style="font-size:12px;line-height:1.5">点击按钮后自然朗读：<br/><span style="color:var(--fg);font-weight:500">“你好，我正在校准本地桌面语音助手，请记住我的声音特征。”</span></div>
                  </div>
                  <button type="button" class="btn sm primary" id="skydiveEnrollHostBtn" onclick="enrollSkydiveVoiceStep(1, 5, false)">录第 1 步建立基准 (5秒)</button>
                </div>

                <div id="skydiveStep2Card" style="padding:10px 12px;border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--card-bg,var(--bg));display:flex;flex-direction:column;justify-content:space-between;gap:8px">
                  <div>
                    <div style="display:flex;align-items:center;justify-content:space-between;gap:6px;margin-bottom:4px">
                      <strong style="font-size:12.5px">第 2 步 · 高频短促口令 (+4秒)</strong>
                      <span class="tag" id="skydiveStep2Badge" style="font-size:11px">建议追加</span>
                    </div>
                    <div class="sub" style="font-size:12px;line-height:1.5">强化 2~5 字短指令稳定性：<br/><span style="color:var(--fg);font-weight:500">“打开计算器，往下滚一点，切换到浏览器，刷新页面。”</span></div>
                  </div>
                  <button type="button" class="btn sm" id="skydiveAppendStep2Btn" onclick="enrollSkydiveVoiceStep(2, 4, true)">录第 2 步短口令 (+4秒)</button>
                </div>

                <div id="skydiveStep3Card" style="padding:10px 12px;border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--card-bg,var(--bg));display:flex;flex-direction:column;justify-content:space-between;gap:8px">
                  <div>
                    <div style="display:flex;align-items:center;justify-content:space-between;gap:6px;margin-bottom:4px">
                      <strong style="font-size:12.5px">第 3 步 · 跨句语速补采 (+4秒)</strong>
                      <span class="tag" id="skydiveStep3Badge" style="font-size:11px">建议追加</span>
                    </div>
                    <div class="sub" style="font-size:12px;line-height:1.5">覆盖日常快慢语速与句尾声调：<br/><span style="color:var(--fg);font-weight:500">“点击右上角设置按钮，保存当前文件，最小化窗口。”</span></div>
                  </div>
                  <button type="button" class="btn sm" id="skydiveAppendVoiceBtn" onclick="enrollSkydiveVoiceStep(3, 4, true)">录第 3 步稳健补采 (+4秒)</button>
                </div>
              </div>

              <div style="display:flex;align-items:center;justify-content:space-between;flex-wrap:wrap;gap:8px">
                <div class="btn-group">
                  <button type="button" class="btn sm primary" id="skydiveVerifyHostBtn" onclick="verifySkydiveVoiceHost(3)">试说 3 秒自测相似度 (不触发桌面动作)</button>
                  <button type="button" class="btn sm" id="skydiveEnrollBrowserBtn" onclick="enrollSkydiveVoiceBrowser(!!(skydiveLastSnap && skydiveLastSnap.voiceprint && skydiveLastSnap.voiceprint.enrolled && !skydiveLastSnap.voiceprint.legacyProfile))">浏览器麦克风录入/追加 (4秒)</button>
                  <button type="button" class="btn sm" id="skydiveVerifyBrowserBtn" onclick="verifySkydiveVoiceBrowser(3)">浏览器麦克风自测 (3秒)</button>
                </div>
                <div class="btn-group">
                  <button type="button" class="btn sm danger" id="skydiveClearVoiceBtn" style="display:none" onclick="clearSkydiveVoiceprint()">清除声纹</button>
                </div>
              </div>

              <div id="skydiveVoiceVerifyBox" class="mono" style="display:none;margin-top:10px;padding:10px 12px;border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--card-bg,var(--bg));font-size:12.5px;line-height:1.6"></div>
              <div id="skydiveGuardTelemetryBox" class="sub mono" style="margin-top:8px;font-size:12px">尚未触发音色比对（录入音色后，可点击上方「试说 3 秒自测相似度」验证任意短口令得分，或直接开始实时语音控制）</div>
            </div>

            <div class="row">
              <div>
                <div class="row-title">启用本人音色声纹锁 (SKYDIVE_VOICE_LOCK)</div>
                <div class="row-desc">开启且已录入声纹后，仅当说话人音色相似度达到下方阈值时才放行识别，非本人人声直接在本地静默丢弃</div>
              </div>
              <input id="skydiveVoiceLockCheck" type="checkbox" onchange="applySkydiveGuardQuick()" style="width:18px;height:18px;cursor:pointer" />
            </div>

            <div class="row" style="margin-top:6px;flex-wrap:wrap;gap:12px">
              <div style="flex:1;min-width:240px">
                <div class="row-title">音色匹配度阈值 (SKYDIVE_VOICE_THRESHOLD)：<span class="mono" id="skydiveVoiceThresholdLabel">78%</span></div>
                <div class="row-desc">默认 78%（推荐 74%–84%）：调高可严格区分同性别相近音色，调低可提升远场麦克风或嗓音变化时的宽容度</div>
              </div>
              <div style="display:flex;align-items:center;gap:8px;min-width:220px">
                <span class="sub mono" style="font-size:11px">50%</span>
                <input id="skydiveVoiceThresholdRange" type="range" min="0.50" max="0.95" step="0.01" value="0.78" style="flex:1;cursor:pointer" oninput="updateSkydiveThresholdLabel(this.value)" onchange="applySkydiveGuardQuick()" />
                <span class="sub mono" style="font-size:11px">95%</span>
              </div>
            </div>

            <div class="row" style="margin-top:6px">
              <div>
                <div class="row-title">启用系统外放防误听机制 (SKYDIVE_SYSTEM_AUDIO_GUARD)</div>
                <div class="row-desc">默认开启：实时读取声卡总输出峰值并自适应学习扬声器串音比例，自动屏蔽视频、音乐或在线会议的外放人声（佩戴耳机时自动零衰减）</div>
              </div>
              <input id="skydiveSystemAudioGuardCheck" type="checkbox" checked onchange="applySkydiveGuardQuick()" style="width:18px;height:18px;cursor:pointer" />
            </div>

            <div class="row" style="margin-top:6px">
              <div>
                <div class="row-title">附带语音转写文本 (SKYDIVE_VOICE_TRANSCRIBE)</div>
                <div class="row-desc">安装内置 Sherpa-ONNX 开源神经语音引擎后，说话停顿瞬间即在进程内 0ms 产出高精度标点文本；云端纯文本 MCP 桥接通道始终自动补全转写（默认优先使用本机进程内 Sherpa-ONNX 双通引擎，也可在下方显式指定 Magpie 插件或外部网关 ASR 模型）</div>
              </div>
              <input id="skydiveVoiceTranscribeCheck" type="checkbox" onchange="applySkydiveGuardQuick()" style="width:18px;height:18px;cursor:pointer" />
            </div>

            <div class="row" style="margin-top:6px">
              <div>
                <div class="row-title">启用原版 Skydive 顶部胶囊悬浮条 (SKYDIVE_HUD)</div>
                <div class="row-desc">默认开启：对标 OpenAI ChatGPT Skydive 顶部居中液态玻璃胶囊条（支持 <span class="mono">Ctrl+Shift+Space</span> 全局唤起、直接打字或说话、纯静默无语音播报执行与悬浮轻语气泡，对截图自动隐身且不会触发键鼠礼让中断）</div>
              </div>
              <input id="skydiveHudCheck" type="checkbox" checked onchange="applySkydiveGuardQuick()" style="width:18px;height:18px;cursor:pointer" />
            </div>
          </div>
        </div>

        <div class="card">
          <div class="card-h">
            <div>
              <h3>子系统桌面策略、内置插件模型与可选外部 VLM 网关</h3>
              <span class="sub">上游 MCP 直驱 <span class="mono">computer</span> 工具时零配置即用；使用本地自主委派或高精度语音转写时，可直接选用「内置 Magpie 插件模型（无需安装 Magpie）」或填写自定义 API 网关</span>
            </div>
          </div>
          <div class="card-b">
            <div class="form-grid">
              <div>
                <label class="field-label" for="skydiveSpeedSelect">默认键鼠动作节奏 (SKYDIVE_SPEED · 直驱与子回路共用)</label>
                <select id="skydiveSpeedSelect" class="input">
                  <option value="balanced">均衡 (balanced)</option>
                  <option value="deliberate">稳健慢速 (deliberate)</option>
                  <option value="fast">极速 (fast)</option>
                </select>
              </div>
              <div>
                <label class="field-label" for="skydiveDisplaySelect">默认目标显示器 (SKYDIVE_DISPLAY · 0 为自动多屏含缩略条)</label>
                <select id="skydiveDisplaySelect" class="input">
                  <option value="0">自动 / 主显示器 (0)</option>
                </select>
              </div>
              <div>
                <label class="field-label" for="skydiveModelSelect">已发现的视觉+工具模型（含内置 Magpie 插件与可选网关）</label>
                <select id="skydiveModelSelect" class="input mono" onchange="if(this.value!==undefined)document.getElementById('skydiveModelInput').value=this.value">
                  <option value="">自动选择首个可用内置插件或网关视觉模型</option>
                </select>
              </div>
              <div>
                <label class="field-label" for="skydiveModelInput">可选委派子回路模型 ID (SKYDIVE_MODEL)</label>
                <input id="skydiveModelInput" class="input mono" type="text" placeholder="例如 workbuddy/glm-5.3-flash（内置插件模型无需填下方网关 URL）" />
              </div>
              <div>
                <label class="field-label" for="skydiveTranscribeModelSelect">已发现的语音转写模型（内置插件 ASR / 网关 / 离线回退）</label>
                <select id="skydiveTranscribeModelSelect" class="input mono" onchange="if(this.value!==undefined)document.getElementById('skydiveTranscribeModelInput').value=this.value">
                  <option value="">自动优先使用内置插件 ASR，无插件时回退本机离线识别</option>
                </select>
              </div>
              <div>
                <label class="field-label" for="skydiveTranscribeModelInput">可选语音转写模型 ID (SKYDIVE_TRANSCRIBE_MODEL)</label>
                <input id="skydiveTranscribeModelInput" class="input mono" type="text" placeholder="留空自动选用内置插件 (如 workbuddy/workbuddy-transcribe) 或本机离线识别" />
              </div>
              <div>
                <label class="field-label" for="skydiveBaseUrlInput">可选外部 API / 本地网关地址 (SKYDIVE_BASE_URL · 使用内置插件时无需配置)</label>
                <input id="skydiveBaseUrlInput" class="input mono" type="text" placeholder="可选：OpenAI/Gemini 兼容 /v1 地址，或外部 Basalt / Magpie (127.0.0.1:3425)" />
              </div>
              <div>
                <label class="field-label" for="skydiveApiKeyInput">可选外部网关密钥 (SKYDIVE_API_KEY) <span class="tag ok" id="skydiveKeySavedTag" style="display:none;margin-left:6px">已配置</span></label>
                <input id="skydiveApiKeyInput" class="input mono" type="password" placeholder="使用内置 Magpie 插件登录或本机免密网关时留空即可" autocomplete="off" />
              </div>
              <div>
                <label class="field-label" for="skydiveModeSelect">子回路传输模式 (SKYDIVE_MODE)</label>
                <select id="skydiveModeSelect" class="input">
                  <option value="auto">自动 (auto · 内置插件与视觉模型走 Direct，Live/Realtime 走 WS，sd-* 走 WebRTC)</option>
                  <option value="live">全双工实时多模态流 (live · Gemini Live BidiGenerateContent / OpenAI Realtime WS)</option>
                  <option value="direct">静止帧回合驱动 (direct · 内置 Magpie 插件 / OpenAI /v1/chat/completions)</option>
                  <option value="webrtc">实时音视频流 (webrtc · /realtime/sd)</option>
                </select>
              </div>
              <div>
                <label class="field-label" for="skydiveAccountInput">可选多账号路由标识 (Provider Account Key)</label>
                <input id="skydiveAccountInput" class="input mono" type="text" placeholder="可选，同一插件登录多账号时可指定如 workbuddy#slot" />
              </div>
              <div style="grid-column:1/-1">
                <label class="field-label" for="skydiveInstructionsInput">子回路附加安全约束指令 (SKYDIVE_INSTRUCTIONS，可选)</label>
                <textarea id="skydiveInstructionsInput" class="textarea" style="min-height:60px" placeholder="例如：优先使用键盘快捷键，涉及系统设置修改前暂停请求审批..."></textarea>
              </div>
            </div>
            <div class="row" style="margin-top:10px">
              <div>
                <div class="row-title">隐藏桌面操控过程中的窗口 (SKYDIVE_HIDE_WINDOWS)</div>
                <div class="row-desc">独立于后台 Shell 的「隐藏任务窗口」设置，默认关闭（不隐藏），确保目标窗口在真实桌面正常渲染供视觉截屏与人机同屏观察</div>
              </div>
              <input id="skydiveHideWindowsCheck" type="checkbox" style="width:18px;height:18px;cursor:pointer" />
            </div>
            <div class="row" style="margin-top:6px">
              <div>
                <div class="row-title">委派子回路默认允许语音通道 (SKYDIVE_VOICE)</div>
                <div class="row-desc">仅针对 MCP 发起的本地 VLM 委派子回路生效（默认关闭）</div>
              </div>
              <input id="skydiveVoiceCheck" type="checkbox" style="width:18px;height:18px;cursor:pointer" />
            </div>
            <div class="row" style="margin-top:6px">
              <div>
                <div class="row-title">保留 30 天本地子回路经验摘要 (SKYDIVE_MEMORY)</div>
                <div class="row-desc">在本地 .mcp-artifacts/skydive-memory 记录最近 30 天委派操作摘要（不含截图原图）</div>
              </div>
              <input id="skydiveRememberCheck" type="checkbox" checked style="width:18px;height:18px;cursor:pointer" />
            </div>
            <div class="btn-group" style="margin-top:14px">
              <button type="button" class="btn primary" onclick="saveSkydiveConfig()">保存子系统配置</button>
              <button type="button" class="btn" onclick="forgetSkydiveMemory()">清空 30 天子回路记忆</button>
              <button type="button" class="btn" onclick="copySkydiveReport(this)">复制零隐私诊断报告</button>
            </div>
          </div>
        </div>
      </section>
      <!-- 4.45 Magpie-inspired Plugin System (pluginrt + standalone Magpie/OpenCode Provider/Middleware/Tools/Page plugins) -->
      <section class="section" id="sec-plugins">
        <div class="sec-head">
          <div>
            <h2>插件系统 (Magpie / OpenCode 全生态独立宿主)</h2>
            <p>内置完整的 OpenCode v1 与 yetone/magpie 兼容插件宿主：<strong>即使本机未安装或未运行 Magpie 客户端，也可直接在 LocalMCP 中独立安装、登录并使用 Magpie 生态插件</strong>（涵盖 Provider 模型与语音转写插件、Gateway 请求/响应中间件、MCP 扩展工具及沙箱页面/内嵌面板）。</p>
          </div>
          <div class="btn-group">
            <span class="tag ok">无 Magpie 独立运行</span>
            <span class="tag" id="pluginJsRuntimeTag">JS 宿主检测中...</span>
            <button type="button" class="btn sm" onclick="copyPluginMcpEndpoint(this)">复制插件工具 MCP 地址</button>
            <button type="button" class="btn sm" onclick="reloadPluginHost()">重载插件宿主</button>
            <button type="button" class="btn sm" onclick="loadPluginsState(true)">刷新</button>
          </div>
        </div>

        <div class="card">
          <div class="card-b" style="padding:12px 16px">
            <div style="font-size:13px;line-height:1.65">
              <strong>无 Magpie 独立兼容说明：</strong>
              ① <strong>模型与语音转写插件 (<span class="mono">auth</span> / <span class="mono">provider</span>)</strong>：登录凭证独立保存在 LocalMCP 私有 <span class="mono">.mcp-artifacts/plugin-auth.json</span>（<span class="mono">0600</span> 权限），无需启动 <span class="mono">127.0.0.1:3425</span> 即可直接向 Skydive 提供多模态视觉模型与 <span class="mono">/v1/audio/transcriptions</span> 语音转写；
              ② <strong>免 npm / 免 Magpie 官方 <span class="mono">dist</span> 直装</strong>：<span class="mono">@magpie-community/*</span> 插件自动支持 npm 与官方 <span class="mono">magpie-community/plugins@dist</span> 仓库（含国内 CDN 镜像与 SHA-512 校验纯 Go 解包）；
              ③ <strong>全栈钩子兼容</strong>：同时支持 <span class="mono">magpie.middleware</span> / <span class="mono">magpie.hooks</span>（如 <span class="mono">&lt;think&gt;</span> 剥离）、MCP <span class="mono">tool</span> 扩展工具与 <span class="mono">magpie.page</span> / <span class="mono">magpie.panels</span> 沙箱界面。
            </div>
          </div>
        </div>

        <div id="pluginPanelsSlot_plugins" style="display:none;margin-bottom:14px"></div>

        <div class="card">
          <div class="card-h">
            <div>
              <h3>Magpie 模型服务商与账号授权 (Provider Plugins · 无需安装 Magpie 独立可用)</h3>
              <span class="sub">已安装的 Provider 插件在此独立完成浏览器 OAuth / 设备码 / 桌面免登 / API Key 授权，并可一键设为 Skydive 视觉或语音转写模型</span>
            </div>
            <div class="btn-group">
              <button type="button" class="btn sm" onclick="refreshPluginProviders()">刷新服务商与模型列表</button>
            </div>
          </div>
          <div class="card-b">
            <div id="providerAuthFlowBox" style="display:none;margin-bottom:14px;padding:12px 14px;border:1px solid var(--accent,var(--border));border-radius:var(--radius-sm);background:var(--bg)"></div>
            <div id="pluginProvidersList">尚未安装 Provider 模型插件；可在下方「Magpie 社区精选插件市场」一键安装（例如免登录的 OpenCode Zen Free 或含视觉+语音转写的 WorkBuddy）。</div>
          </div>
        </div>

        <div class="card">
          <div class="card-h">
            <div>
              <h3>Magpie 社区精选插件市场 (@magpie-community/* 一键独立安装)</h3>
              <span class="sub">内置 npm 与官方 dist 分支双源直装 + SHA-512 完整性校验，无需本机存在 Magpie</span>
            </div>
            <div class="btn-group">
              <button type="button" class="btn sm" onclick="importLocalMagpieEcosystem()" title="可选：若本机曾安装过 Magpie 或 OpenCode，可将其已下载的插件与登录凭证复制一份独立副本到 LocalMCP，此后卸载 Magpie 也不受影响">从本机已有 Magpie / OpenCode 目录导入独立副本（可选）</button>
            </div>
          </div>
          <div class="card-b">
            <div class="input-row" style="margin-bottom:14px">
              <input id="pluginInstallSpecInput" class="input mono" type="text" placeholder="输入 @magpie-community/包名、任意 npm 包名、github:owner/repo 或本地插件目录路径 (如 E:\my-plugin)..." autocomplete="off" />
              <button type="button" class="btn primary" onclick="installExternalPlugin()">安装 / 挂载插件</button>
            </div>
            <div class="field-label" style="margin-bottom:8px">精选 Magpie 模型服务商与网关中间件插件（点击即可独立安装到 LocalMCP）</div>
            <div class="grid-2" id="pluginMarketGrid" style="gap:10px;margin-bottom:16px"></div>
            <div class="field-label" style="margin-bottom:8px">离线一键创建本地开发示例插件（写入 .mcp-artifacts/plugins/local/ 并立即激活）</div>
            <div class="grid-2" id="pluginTemplatesGrid" style="gap:10px"></div>
          </div>
        </div>

        <div class="card">
          <div class="card-h">
            <h3>内置模块化功能运行时 (Built-in Runtime · pluginrt)</h3>
            <div class="btn-group">
              <button type="button" class="btn sm" id="presetAllBtn" onclick="setBuiltinPreset('all')">全功能预设 (all)</button>
              <button type="button" class="btn sm" id="presetEssBtn" onclick="setBuiltinPreset('essentials')">精简核心预设 (essentials)</button>
            </div>
          </div>
          <div class="card-b">
            <div id="builtinPluginsList">加载内置模块状态中...</div>
          </div>
        </div>

        <div class="card">
          <div class="card-h">
            <h3>已安装外部插件管理 (Installed Plugins)</h3>
            <span class="sub">卸载插件后会自动记忆 Options 与顺序（Magpie Left 机制），重新安装自动恢复</span>
          </div>
          <div class="card-b">
            <div id="installedPluginsList">暂无已安装的外部扩展插件。</div>
          </div>
        </div>

        <div class="card">
          <div class="card-h">
            <h3>插件宿主日志 (Plugin Host Logs)</h3>
            <span class="sub mono">stdin/stdout JSON-RPC 隔离进程输出</span>
          </div>
          <div class="card-b">
            <pre class="code-block" id="pluginHostLogsBox" style="max-height:180px;overflow:auto">暂无插件宿主日志。</pre>
          </div>
        </div>
      </section>

      <!-- Dynamic Sandboxed Plugin Page Section -->
      <section class="section" id="sec-plugin-page">
        <div class="sec-head">
          <div>
            <h2 id="pluginPageHeading">扩展页面</h2>
            <p class="mono" id="pluginPageSub">sandbox allow-scripts · connect-src 'none'</p>
          </div>
          <div class="btn-group">
            <button type="button" class="btn sm" onclick="reloadActivePluginPage()">重新加载页面</button>
            <button type="button" class="btn sm" onclick="switchSection('plugins')">返回插件管理</button>
          </div>
        </div>
        <div class="card" style="padding:0;overflow:hidden">
          <iframe id="pluginPageFrame" sandbox="allow-scripts" style="width:100%;min-height:560px;border:0;display:block;background:transparent"></iframe>
        </div>
      </section>

      <!-- 4.5 Privacy Masking (Magpie port) -->
      <section class="section" id="sec-masking">
        <div class="sec-head">
          <div>
            <h2>隐私脱敏</h2>
            <p>移植自 yetone/magpie 的本地脱敏引擎：在工具结果返回云端模型前自动将密钥、个人数据、自定义词与截图文字替换为占位符，并在工具入参回传时自动还原。</p>
          </div>
          <div class="btn-group">
            <span class="tag" id="maskStatusBadge">未开启</span>
            <button class="btn sm" onclick="exportMaskSet()">导出配置</button>
            <button class="btn sm" onclick="openMaskImport()">导入配置</button>
          </div>
        </div>

        <div class="card">
          <div class="card-h">
            <h3>核心脱敏开关</h3>
            <span class="sub">修改立即持久化到 masking.json</span>
          </div>
          <div class="card-b">
            <div class="row">
              <div>
                <div class="row-title">脱敏密钥与凭据 (Mask secrets)</div>
                <div class="row-sub">自动识别并替换 API Key、私钥、Token、连接串密码与赋值凭据，回传参数时自动还原。</div>
              </div>
              <button type="button" class="switch" id="swRedact" role="switch" aria-checked="false" onclick="toggleMaskBool('redact')"></button>
            </div>
            <div class="row" id="rowRedactShape" style="display:none">
              <div>
                <div class="row-title">保持密钥形态 (Keep a key's form)</div>
                <div class="row-sub">将密钥替换为同形态伪造密钥（例如 sk-... 保持 sk-... 形态），而非 {{API_KEY_...}} 占位符。</div>
              </div>
              <button type="button" class="switch" id="swRedactShape" role="switch" aria-checked="false" onclick="toggleMaskBool('redactShape')"></button>
            </div>
            <div class="row">
              <div>
                <div class="row-title">脱敏个人数据 (Mask personal data)</div>
                <div class="row-sub">自动识别邮箱、手机号、身份证号、银行卡号及下方启用的个人信息类别。</div>
              </div>
              <button type="button" class="switch" id="swRedactPersonal" role="switch" aria-checked="false" onclick="toggleMaskBool('redactPersonal')"></button>
            </div>
            <div id="maskKindsWrap" style="display:none;margin:10px 0 6px;padding:10px 12px;border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--bg)">
              <div class="kv-label" style="margin-bottom:8px">个人数据细分开关</div>
              <div id="maskKindsGrid" class="grid-2" style="gap:8px"></div>
            </div>
            <div class="row">
              <div>
                <div class="row-title">图片 OCR 脱敏</div>
                <div class="row-sub">使用本机 OCR（当前引擎：<span class="mono" id="maskImgEngine">-</span>）识别截图与图片中的敏感文字并打码标注占位符。</div>
              </div>
              <button type="button" class="switch" id="swRedactImages" role="switch" aria-checked="true" onclick="toggleMaskImagesOn()"></button>
            </div>
            <div class="row" id="rowRedactImagesStrict">
              <div>
                <div class="row-title">图片无法读取时拦截 (Strict image masking)</div>
                <div class="row-sub">当系统无可用 OCR 引擎或图片解码失败时，拒绝返回该图片而不是原样发送。</div>
              </div>
              <button type="button" class="switch" id="swRedactImagesStrict" role="switch" aria-checked="false" onclick="toggleMaskBool('redactImagesStrict')"></button>
            </div>
          </div>
        </div>

        <div class="grid-2">
          <div class="card">
            <div class="card-h">
              <h3>自定义脱敏词 (Masked words)</h3>
              <span class="sub">每行或逗号分隔</span>
            </div>
            <div class="card-b">
              <textarea id="maskWordsInput" class="textarea" style="min-height:110px" placeholder="例如：内部项目代号、客户名、私有域名..."></textarea>
              <div class="row" style="margin-top:8px">
                <div>
                  <div class="row-title">忽略大小写 (Any case)</div>
                  <div class="row-sub">Nightjar 同时匹配 NIGHTJAR 和 nightjar</div>
                </div>
                <button type="button" class="switch" id="swRedactWordsAnyCase" role="switch" aria-checked="false" onclick="toggleMaskBool('redactWordsAnyCase')"></button>
              </div>
              <div class="row">
                <div>
                  <div class="row-title">仅全词匹配 (Whole words only)</div>
                  <div class="row-sub">不匹配更长单词或数字内部的子串</div>
                </div>
                <button type="button" class="switch" id="swRedactWordsWhole" role="switch" aria-checked="false" onclick="toggleMaskBool('redactWordsWhole')"></button>
              </div>
              <div class="btn-group" style="margin-top:10px">
                <button class="btn sm primary" onclick="saveMaskWords()">保存脱敏词</button>
              </div>
            </div>
          </div>

          <div class="card">
            <div class="card-h">
              <h3>永不脱敏白名单 (Never mask)</h3>
              <span class="sub">每行或逗号分隔，大小写不敏感</span>
            </div>
            <div class="card-b">
              <textarea id="maskAllowInput" class="textarea" style="min-height:110px" placeholder="例如：public@example.com、测试占位值..."></textarea>
              <div class="btn-group" style="margin-top:10px">
                <button class="btn sm primary" onclick="saveMaskAllow()">保存白名单</button>
              </div>
            </div>
          </div>
        </div>

        <div class="grid-2">
          <div class="card">
            <div class="card-h">
              <h3>自定义规则 (Custom rules)</h3>
              <span class="sub">随密钥脱敏生效，支持前缀或正则</span>
            </div>
            <div class="card-b">
              <div id="maskRulesList" style="margin-bottom:10px"></div>
              <div class="input-row" style="gap:6px;flex-wrap:wrap">
                <input id="maskRuleKind" class="input" style="max-width:130px" placeholder="类型 如 CORP_KEY" />
                <select id="maskRuleMode" class="input" style="max-width:96px">
                  <option value="prefix">前缀</option>
                  <option value="regex">正则</option>
                </select>
                <input id="maskRuleExpr" class="input" style="flex:1;min-width:140px" placeholder="例如 oc_sk_ 或 正则表达式" />
                <button class="btn sm primary" onclick="addMaskRule()">添加</button>
              </div>
            </div>
          </div>

          <div class="card">
            <div class="card-h">
              <h3>按类型动作 (Actions)</h3>
              <span class="sub">默认 mask；可设为 warn（放行告警）或 block（拦截）</span>
            </div>
            <div class="card-b">
              <div id="maskActionsList" style="margin-bottom:10px"></div>
              <div class="input-row" style="gap:6px;flex-wrap:wrap">
                <input id="maskActionKind" class="input" style="flex:1;min-width:120px" placeholder="类型 如 API_KEY / EMAIL / PHONE" />
                <select id="maskActionVal" class="input" style="max-width:110px">
                  <option value="warn">warn (告警)</option>
                  <option value="block">block (拦截)</option>
                  <option value="mask">mask (默认)</option>
                </select>
                <button class="btn sm primary" onclick="addMaskAction()">设置</button>
              </div>
            </div>
          </div>
        </div>

        <div class="card">
          <div class="card-h">
            <h3>实时脱敏测试 (Preview)</h3>
            <span class="sub">试跑当前规则，不会写入占位符记忆</span>
          </div>
          <div class="card-b">
            <textarea id="maskPreviewInput" class="textarea" style="min-height:84px" placeholder="粘贴测试文本（如 API Key、手机号、邮箱、自定义词）..."></textarea>
            <div class="btn-group" style="margin:10px 0">
              <button class="btn sm primary" onclick="runMaskPreview()">测试脱敏</button>
              <span class="sub" id="maskPreviewNote"></span>
            </div>
            <pre id="maskPreviewOut" class="skill-preview-pre" style="display:none;max-height:220px"></pre>
            <div id="maskPreviewHits" class="chip-bar" style="margin-top:8px"></div>
          </div>
        </div>

        <div class="card">
          <div class="card-h">
            <div>
              <h3>近期脱敏记录</h3>
              <span class="sub" id="maskSummaryText">仅保存在内存中，原始敏感值不落盘</span>
            </div>
            <div class="btn-group">
              <button class="btn sm" onclick="refreshMaskingState()">刷新</button>
              <button class="btn sm danger" onclick="clearMaskRecords()">清空记录</button>
            </div>
          </div>
          <div class="card-b">
            <div class="table-wrap">
              <table>
                <thead>
                  <tr>
                    <th>时间</th>
                    <th>工具</th>
                    <th>状态</th>
                    <th>命中详情</th>
                  </tr>
                </thead>
                <tbody id="maskRecordsBody">
                  <tr><td colspan="4" class="empty">暂无脱敏记录</td></tr>
                </tbody>
              </table>
            </div>
          </div>
        </div>
      </section>

      <!-- 5. Audit Logs -->
      <section class="section" id="sec-logs">
        <div class="sec-head">
          <div>
            <h2>审计日志</h2>
            <p>记录每一次 MCP 工具调用的时间、执行状态与耗时，便于排查和追溯。</p>
          </div>
          <div class="btn-group">
            <label style="display:inline-flex;align-items:center;gap:8px;font-size:13px;color:var(--text-2);cursor:pointer">
              <span>Debug 模式</span>
              <button type="button" class="switch" id="logsDebugModeSwitch" role="switch" aria-checked="false" onclick="toggleDebugMode()"></button>
            </label>
            <label style="display:inline-flex;align-items:center;gap:8px;font-size:13px;color:var(--text-2);cursor:pointer">
              <span>自动刷新</span>
              <button type="button" class="switch" id="autoRefreshSwitch" role="switch" aria-checked="false" onclick="toggleAutoRefresh()"></button>
            </label>
            <button class="btn sm" onclick="loadAll(true)">立即刷新</button>
          </div>
        </div>

        <div class="card">
          <div class="card-h">
            <h3>运行与隧道诊断日志</h3>
            <div class="btn-group">
              <input id="runtimeLogFilter" class="input" type="text" placeholder="过滤诊断日志..." oninput="renderLogs()" style="height:28px;width:170px;font-size:12px" />
              <button class="btn sm" type="button" onclick="copyRuntimeLogs(this)">复制脱敏日志</button>
              <button class="btn sm" type="button" onclick="clearRuntimeLogs()">清空</button>
            </div>
          </div>
          <div class="card-b">
            <div id="runtimeLogsPre" class="log-viewer">
              <div class="log-line lv-dbg">暂无运行日志</div>
            </div>
          </div>
        </div>

        <div class="card">
          <div class="card-b">
            <div class="toolbar">
              <input id="logSearch" class="input" type="text" placeholder="按工具名或错误信息筛选..." oninput="renderLogs()" />
              <div class="tabs" id="logStatusTabs">
                <button class="tab active" data-st="all" id="logTabAll">全部</button>
                <button class="tab" data-st="ok" id="logTabOk">成功</button>
                <button class="tab" data-st="err" id="logTabErr">失败</button>
              </div>
            </div>
            <div class="table-wrap">
              <table>
                <thead>
                  <tr>
                    <th style="width:165px">时间</th>
                    <th style="width:74px">状态</th>
                    <th>工具名称</th>
                    <th style="width:90px;text-align:right">耗时</th>
                  </tr>
                </thead>
                <tbody id="logsBody">
                  <tr><td colspan="4" class="empty">加载中...</td></tr>
                </tbody>
              </table>
            </div>
          </div>
        </div>
      </section>
    </main>
  </div>
</div>

<!-- Directory Picker Modal -->
<div class="modal-backdrop" id="dirPickerModal" role="dialog" aria-modal="true">
  <div class="modal wide">
    <div class="modal-b">
      <div style="display:flex;align-items:center;justify-content:space-between;gap:8px;margin-bottom:10px">
        <h3 style="margin:0">选择或新建授权目录</h3>
        <div class="btn-group">
          <button type="button" class="btn sm" onclick="browseDir('')">全部磁盘</button>
          <button type="button" class="btn sm" id="dirHomeBtn" onclick="browseDir(dirPicker.home)">用户目录</button>
          <button type="button" class="btn sm" id="dirUpBtn" onclick="browseDir(dirPicker.parent)">↑ 返回上级</button>
        </div>
      </div>
      <div class="endpoint-box" style="padding:7px 10px;margin-bottom:10px">
        <div class="endpoint-text" id="dirCurrentPath">本机全部磁盘</div>
      </div>
      <div class="input-row">
        <input id="dirFilterInput" class="input" type="text" placeholder="筛选当前列表中的文件夹..." oninput="renderDirPickerList()" style="height:32px" />
        <input id="dirNewFolderInput" class="input" type="text" placeholder="新文件夹名..." style="height:32px;max-width:190px" />
        <button type="button" class="btn sm" id="dirMkdirBtn" onclick="mkdirInPicker()">+ 新建文件夹</button>
      </div>
      <div class="dir-list" id="dirPickerList">
        <div class="empty" style="padding:24px">加载中...</div>
      </div>
    </div>
    <div class="modal-f">
      <button type="button" class="btn" onclick="closeDirPicker()">取消</button>
      <button type="button" class="btn primary" id="dirSelectCurBtn" onclick="selectPickedDir()">授权当前目录</button>
    </div>
  </div>
</div>

<!-- Secret Key Modal -->
<div class="modal-backdrop" id="secretModal" role="dialog" aria-modal="true">
  <div class="modal">
    <div class="modal-b">
      <div class="modal-head"><h3>修改 / 重置连接鉴权密钥</h3><button type="button" class="modal-close" onclick="closeSecretModal()" aria-label="关闭">×</button></div>
      <p style="margin-bottom:12px">可手动输入任意自定义密钥（不含空格），或直接点击「随机生成」。修改后当前浏览器会话会自动保持登录。</p>
      <input id="modalSecretInput" class="input mono" type="text" placeholder="输入自定义密钥（留空则点击随机生成）" autocomplete="off" />
    </div>
    <div class="modal-f">
      <button class="btn" onclick="closeSecretModal()">取消</button>
      <button class="btn" onclick="submitSecretModal(true)">随机生成</button>
      <button class="btn primary" onclick="submitSecretModal(false)">保存自定义密钥</button>
    </div>
  </div>
</div>

<!-- MCP Server Add/Edit Modal -->
<div class="modal-backdrop" id="mcpEditModal" role="dialog" aria-modal="true">
  <div class="modal wide">
    <div class="modal-b" style="max-height:78vh;overflow-y:auto">
      <div class="modal-head"><h3 id="mcpModalTitle">添加外部 MCP 服务</h3><button type="button" class="modal-close" onclick="closeMcpModal()" aria-label="关闭">×</button></div>
      <input type="hidden" id="mcpPrevName" />
      <div class="form-grid" style="margin-top:10px">
        <div>
          <div class="kv-label">服务名称 *</div>
          <input id="mcpNameInput" class="input mono" type="text" placeholder="例如 playwright / filesystem / github" />
        </div>
        <div>
          <div class="kv-label">工具前缀 (自动生成 &lt;prefix&gt;__&lt;tool&gt;)</div>
          <input id="mcpPrefixInput" class="input mono" type="text" placeholder="留空默认使用服务名" />
        </div>
      </div>
      <div class="form-grid" style="margin-top:10px">
        <div>
          <div class="kv-label">传输方式</div>
          <select id="mcpTransportInput" class="input" onchange="updateMcpTransportFields()">
            <option value="stdio">stdio（本机命令 / npx / uvx）</option>
            <option value="http">Streamable HTTP（本机或远程 URL）</option>
            <option value="sse">SSE（旧版 EventStream URL）</option>
          </select>
        </div>
        <div>
          <div class="kv-label">调用超时 (ms)</div>
          <input id="mcpTimeoutInput" class="input mono" type="number" min="1000" max="300000" value="30000" />
        </div>
      </div>

      <div id="mcpStdioFields" style="margin-top:10px">
        <div class="kv-label">启动命令 (Command) *</div>
        <input id="mcpCommandInput" class="input mono" type="text" placeholder="例如 npx、uvx、node、python 或可执行文件绝对路径" />
        <div class="kv-label" style="margin-top:10px">参数列表 (Args，每行一个参数)</div>
        <textarea id="mcpArgsInput" class="textarea mono" style="min-height:76px" placeholder="-y&#10;@modelcontextprotocol/server-memory"></textarea>
        <div class="kv-label" style="margin-top:10px">工作目录 (Cwd，可选)</div>
        <input id="mcpCwdInput" class="input mono" type="text" placeholder="例如 E:\work" />
        <div class="kv-label" style="margin-top:10px">环境变量 (KEY=VALUE，每行一个，可选)</div>
        <textarea id="mcpEnvInput" class="textarea mono" style="min-height:68px" placeholder="GITHUB_TOKEN=ghp_xxx"></textarea>
      </div>

      <div id="mcpHttpFields" style="display:none;margin-top:10px">
        <div class="kv-label">服务地址 (URL) *</div>
        <input id="mcpUrlInput" class="input mono" type="text" placeholder="例如 http://127.0.0.1:3000/mcp" />
        <div class="kv-label" style="margin-top:10px">请求头 (Key: Value，每行一个，可选)</div>
        <textarea id="mcpHeadersInput" class="textarea mono" style="min-height:68px" placeholder="Authorization: Bearer xxx"></textarea>
      </div>

      <label style="display:inline-flex;align-items:center;gap:6px;margin-top:12px;font-size:13px;cursor:pointer">
        <input type="checkbox" id="mcpEnabledInput" checked />
        <span>保存后立即启用并连接</span>
      </label>
    </div>
    <div class="modal-f">
      <button type="button" class="btn" id="mcpTestBtn" onclick="testMcpForm()">测试连接</button>
      <button type="button" class="btn" onclick="closeMcpModal()">取消</button>
      <button type="button" class="btn primary" id="mcpSaveBtn" onclick="saveMcpForm()">保存并连接</button>
    </div>
  </div>
</div>

<!-- MCP JSON Import Modal -->
<div class="modal-backdrop" id="mcpImportModal" role="dialog" aria-modal="true">
  <div class="modal wide">
    <div class="modal-b">
      <div class="modal-head"><h3>粘贴 MCP JSON 配置导入</h3><button type="button" class="modal-close" onclick="closeMcpImportModal()" aria-label="关闭">×</button></div>
      <p style="margin-bottom:10px">兼容 Claude Desktop、Cursor、VS Code、Antigravity 的 <span class="mono">{"mcpServers": {...}}</span> 格式。</p>
      <textarea id="mcpImportJson" class="textarea mono" style="min-height:190px" placeholder='{"mcpServers": {"memory": {"command": "npx", "args": ["-y", "@modelcontextprotocol/server-memory"]}}}'></textarea>
      <label style="display:inline-flex;align-items:center;gap:6px;margin-top:10px;font-size:12.5px;color:var(--text-2);cursor:pointer">
        <input type="checkbox" id="mcpImportOverwrite" checked />
        <span>同名服务覆盖现有配置</span>
      </label>
    </div>
    <div class="modal-f">
      <button type="button" class="btn" onclick="closeMcpImportModal()">取消</button>
      <button type="button" class="btn primary" onclick="submitMcpImport()">导入并连接</button>
    </div>
  </div>
</div>

<!-- Skill Preview Modal -->
<div class="modal-backdrop" id="skillPreviewModal" role="dialog" aria-modal="true">
  <div class="modal wide">
    <div class="modal-b">
      <div style="display:flex;align-items:center;justify-content:space-between;gap:8px;margin-bottom:8px;flex-wrap:wrap">
        <h3 id="skillPreviewTitle" style="margin:0">Skill 内容</h3>
        <span class="tag mono" id="skillPreviewSource">-</span>
      </div>
      <div class="mono" id="skillPreviewPath" style="font-size:12px;color:var(--text-3);margin-bottom:10px;word-break:break-all">-</div>
      <pre class="skill-preview-pre" id="skillPreviewBody">加载中...</pre>
    </div>
    <div class="modal-f">
      <button type="button" class="btn" onclick="copyText(skillState.previewPath || '', '已复制 SKILL.md 路径', this)">复制路径</button>
      <button type="button" class="btn" onclick="openPreviewSkillDir()">打开目录</button>
      <button type="button" class="btn primary" onclick="closeSkillPreviewModal()">关闭</button>
    </div>
  </div>
</div>

<!-- MCP Local Client Discovery Modal -->
<div class="modal-backdrop" id="mcpDiscoverModal" role="dialog" aria-modal="true">
  <div class="modal wide">
    <div class="modal-b" style="max-height:72vh;overflow-y:auto">
      <div style="display:flex;align-items:center;justify-content:space-between;gap:8px;flex-wrap:wrap;margin-bottom:6px">
        <h3 style="margin:0">扫描本机已配置的 MCP 服务</h3>
        <div class="btn-group">
          <button type="button" class="btn sm" onclick="selectMcpDiscover('available')">仅选可用</button>
          <button type="button" class="btn sm" onclick="selectMcpDiscover('all')">全选</button>
          <button type="button" class="btn sm" onclick="selectMcpDiscover('none')">清空</button>
        </div>
      </div>
      <p style="margin-bottom:10px">自动检测 CC-Switch、CC-Switch Plus、Magpie（含已停用/隐藏项）以及 Claude Desktop、Claude Code、Cursor、Windsurf、Antigravity、Gemini CLI、Codex、VS Code 中的 MCP 配置（默认仅勾选本机可执行且尚未导入的项）。</p>
      <div id="mcpDiscoverList"><div class="empty" style="padding:20px">正在扫描...</div></div>
      <label style="display:inline-flex;align-items:center;gap:6px;margin-top:8px;font-size:12.5px;color:var(--text-2);cursor:pointer">
        <input type="checkbox" id="mcpDiscoverAutoEnable" />
        <span>导入后立即启用并连接（默认导入为停用，避免一次拉起过多服务，按需再开启）</span>
      </label>
    </div>
    <div class="modal-f">
      <button type="button" class="btn" onclick="closeMcpDiscoverModal()">取消</button>
      <button type="button" class="btn primary" id="mcpDiscoverImportBtn" onclick="submitMcpDiscover()">导入所选 MCP</button>
    </div>
  </div>
</div>

<!-- Confirm Modal -->
<div class="modal-backdrop" id="confirmModal" role="dialog" aria-modal="true">
  <div class="modal">
    <div class="modal-b">
      <div class="modal-head"><h3 id="modalTitle">确认操作</h3><button type="button" class="modal-close" onclick="closeModal()" aria-label="关闭">×</button></div>
      <p id="modalDesc"></p>
    </div>
    <div class="modal-f">
      <button class="btn" onclick="closeModal()">取消</button>
      <button class="btn danger" id="modalConfirmBtn">确认</button>
    </div>
  </div>
</div>

<!-- Command Palette Modal (Ctrl+K) -->
<div class="modal-backdrop" id="cmdkModal" role="dialog" aria-modal="true" aria-label="快捷命令面板">
  <div class="cmdk-box">
    <div class="cmdk-head">
      <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="11" cy="11" r="8"/><path d="m21 21-4.3-4.3"/></svg>
      <input id="cmdkInput" class="cmdk-input" type="text" placeholder="搜索页面、设置项或快捷操作..." autocomplete="off" />
      <span class="kbd">Esc</span>
    </div>
    <div class="cmdk-list" id="cmdkList"></div>
    <div class="cmdk-foot">
      <span><span class="kbd">↑</span> <span class="kbd">↓</span> 选择 · <span class="kbd">Enter</span> 执行</span>
      <span><span class="kbd">Ctrl+K</span> 随时唤起</span>
    </div>
  </div>
</div>

<div class="toasts" id="toasts"></div>

<script>
let I18N = window.localMcpI18n || { lang: 'en', configured: 'auto', htmlTag: 'en', languages: [], dict: {} };
const _i18nOrigText = new WeakMap();

function i18nHtmlTag() {
  return I18N.htmlTag || 'en';
}

function t(key, ...args) {
  let s = (I18N.dict && Object.prototype.hasOwnProperty.call(I18N.dict, key)) ? I18N.dict[key] : key;
  if (args.length > 0) {
    s = s.replace(/\{(\d+)\}/g, (_, i) => (args[Number(i)] !== undefined ? String(args[Number(i)]) : ''));
  }
  return s;
}

function applyI18n(root) {
  const target = root || document.body;
  if (!target) return;
  const walker = document.createTreeWalker(target, NodeFilter.SHOW_TEXT);
  let node;
  while ((node = walker.nextNode())) {
    const p = node.parentElement;
    if (!p) continue;
    const tag = p.tagName;
    if (tag === 'SCRIPT' || tag === 'STYLE' || tag === 'CODE' || tag === 'PRE') continue;
    let orig = _i18nOrigText.get(node);
    if (orig === undefined) {
      orig = node.nodeValue || '';
      if (!/[\u4e00-\u9fff]/.test(orig)) continue;
      _i18nOrigText.set(node, orig);
    }
    const lead = orig.match(/^\s*/)[0];
    const trail = orig.match(/\s*$/)[0];
    const core = orig.trim();
    if (!core) continue;
    const next = lead + t(core) + trail;
    if (node.nodeValue !== next) node.nodeValue = next;
  }
  const attrs = [
    ['title', 'i18nTitle'],
    ['placeholder', 'i18nPh'],
    ['aria-label', 'i18nAria']
  ];
  const els = target.querySelectorAll ? target.querySelectorAll('[title],[placeholder],[aria-label]') : [];
  for (const el of els) {
    for (const [attr, dsKey] of attrs) {
      let orig = el.dataset[dsKey];
      if (orig === undefined) {
        const cur = el.getAttribute(attr);
        if (!cur || !/[\u4e00-\u9fff]/.test(cur)) continue;
        orig = cur;
        el.dataset[dsKey] = orig;
      }
      const next = t(orig);
      if (el.getAttribute(attr) !== next) el.setAttribute(attr, next);
    }
  }
}

function renderLangSelectors() {
  const langs = I18N.languages || [];
  const opts = '<option value="auto">' + esc(t('跟随系统 (Auto)')) + '</option>' +
    langs.map(l => '<option value="' + esc(l.code) + '">' + esc(l.nativeName) + '</option>').join('');
  for (const id of ['langSelect', 'settingsLangSelect']) {
    const sel = document.getElementById(id);
    if (!sel) continue;
    sel.innerHTML = opts;
    sel.value = I18N.configured || 'auto';
  }
}

async function setUILanguage(val) {
  try {
    await api('/api/ui/admin/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ uiLanguage: val })
    });
    const res = await fetch('/api/ui/i18n?lang=' + encodeURIComponent(val));
    const data = await res.json();
    if (data && data.ok) {
      I18N = {
        lang: data.lang,
        configured: val,
        htmlTag: data.htmlTag || 'en',
        languages: data.languages || I18N.languages,
        dict: data.dict || {}
      };
      document.documentElement.lang = I18N.htmlTag;
      renderLangSelectors();
      applyI18n(document.body);
      const activeSec = document.querySelector('.section.active')?.id?.replace(/^sec-/, '') || 'overview';
      document.getElementById('topTitle').textContent = t(sectionTitles[activeSec] || '控制台');
      if (state.data) {
        renderOverview();
        renderTunnel();
        renderPermissions();
        renderRoots();
        renderSettings();
        renderSkills();
        renderLogs();
        renderMasking();
        renderMcpServers();
        if (fileState.loaded) { renderFileBreadcrumbs(fileState.path); renderFileEntries(); renderFileShares(); }
        if (oauthState.loaded) renderOAuthGrants();
        applyI18n(document.body);
      }
      const found = (I18N.languages || []).find(l => l.code === val);
      toast(t('已切换语言：{0}', val === 'auto' ? t('跟随系统 (Auto)') : (found ? found.nativeName : val)));
    }
  } catch (err) {
    toast(err.message || t('保存失败'), true);
    renderLangSelectors();
  }
}

const state = {
  data: null,
  revealed: false,
  snippet: 'claude',
  logFilter: 'all',
  selectedTunnelMode: 'auto',
  tunnelBusy: false,
  autoRefresh: false,
  autoTimer: null,
  uptimeBase: 0,
  uptimeFetchedAt: Date.now(),
  showAllEngines: false,
  settingsPane: 'basic',
  slowRetries: 0,
  slowTimer: null
};

const permGroups = {
  core: [
    { key: 'allowWrites', title: '文件写入与编辑', env: 'ALLOW_WRITES', desc: '允许创建、修改、补丁和传输授权目录内的文件。' },
    { key: 'allowShell', title: '终端与命令执行', env: 'ALLOW_SHELL', desc: '允许在受限安全命令集下执行 Shell / PowerShell 命令。' },
    { key: 'allowUnsafeShell', title: '无限制命令执行', env: 'ALLOW_UNSAFE_SHELL', desc: '解除安全命令白名单限制，允许执行任意本机命令。', risk: true },
    { key: 'allowOpen', title: '打开本地应用与链接', env: 'ALLOW_OPEN', desc: '允许通过系统默认程序打开文件、目录或网页 URL。' }
  ],
  desktop: [
    { key: 'allowScreenshot', title: '屏幕截图', env: 'ALLOW_SCREENSHOT', desc: '允许截取当前桌面画面供客户端分析。' },
    { key: 'allowGui', title: '键鼠与桌面控制', env: 'ALLOW_GUI', desc: '允许移动鼠标、点击、输入文本及后台窗口自动化。' },
    { key: 'allowAgents', title: '多智能体调度', env: 'ALLOW_AGENTS', desc: '允许发现本机会话并向 Claude / Codex / Gemini 等引擎分发任务。' }
  ],
  continuity: [
    { key: 'geminiAutoReconnect', title: '自动重新挂载', env: 'GEMINI_AUTO_RECONNECT', desc: '新对话、上下文压缩或连接器卸载时，允许通过一次性定时任务自动重新挂载本机连接器。' },
    { key: 'geminiCheckpointRelay', title: '长任务断点接力', env: 'GEMINI_CHECKPOINT_RELAY', desc: '单轮接近执行步数上限时，允许落盘 .localmcp-checkpoint.md 并调度一次性定时任务自动续跑（默认最多 3 轮）。' }
  ]
};

const sectionTitles = {
  overview: '概览与接入',
  tunnel: '公网隧道',
  files: '文件传输',
  permissions: '权限控制',
  masking: '隐私脱敏',
  roots: '授权目录',
  skydive: 'Skydive 桌面子系统',
  mcp: '外部 MCP 聚合',
  skills: '技能与规则',
  plugins: '插件系统',
  'plugin-page': '扩展页面',
  settings: '服务与安全',
  logs: '审计日志'
};

const tunnelDescriptions = {
  auto: '自动优先使用 Cloudflare Quick，否则回退到 localhost.run SSH 隧道。',
  cloudflare_quick: '零配置免费临时公网 HTTPS（trycloudflare.com），首次使用自动下载 cloudflared。',
  cloudflare_auth: '使用自有 Cloudflare Zero Trust Token 绑定固定自定义域名，首次使用自动下载 cloudflared。',
  tunnl_gg: '基于 SSH 的轻量公网反向隧道（tunnl.gg），支持自动下载 SSH 或内置纯 Go SSH 直连。',
  localhost_run: '基于 SSH 的即时 HTTPS 隧道（lhr.life），支持自动下载 SSH 或内置纯 Go SSH 直连。',
  frp_custom: '连接到自建 FRP 服务端并绑定自定义域名，自动复用已有 frpc 或首次自动下载。',
  tailscale_funnel: '通过 Tailscale Funnel 直接暴露公网 HTTPS，优先使用本机 Tailscale 或自动下载免装版 tsfunnel。',
  p2p_direct: '内置纯 Go UDP P2P 直接打洞（STUN NAT 探测 + 对称 NAT 端口预测 + UPnP/NAT-PMP + X25519/ChaCha20-Poly1305 端到端加密），支持局域网/DDNS 直连与自建信令打洞。',
  local: '关闭公网穿透，仅允许本机 127.0.0.1 回环访问，可选开启同端口本地 HTTPS。'
};

function esc(s) {
  return String(s ?? '').replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
}

function toast(msg, isErr) {
  const el = document.createElement('div');
  el.className = 'toast' + (isErr ? ' err' : '');
  el.textContent = t(String(msg ?? ''));
  document.getElementById('toasts').appendChild(el);
  setTimeout(() => { el.style.opacity = '0'; el.style.transition = 'opacity .2s'; setTimeout(() => el.remove(), 220); }, 2400);
}

async function api(path, opts) {
  const res = await fetch(path, opts);
  if (res.status === 401) { location.href = '/admin'; return null; }
  const data = await res.json().catch(() => ({ ok: false, error: t('响应解析失败') }));
  if (!res.ok || data.ok === false) throw new Error(data.error || ('HTTP ' + res.status));
  if (data.savedAt) markSaved(data.savedAt);
  return data;
}

function markSaved(iso) {
  const tag = document.getElementById('saveStatusTag');
  if (!tag) return;
  const d = iso ? new Date(iso) : new Date();
  const ts = isNaN(d.getTime()) ? '' : (' ' + d.toLocaleTimeString(i18nHtmlTag(), { hour12: false }));
  tag.textContent = t('已保存') + ts;
  tag.className = 'tag ok';
  tag.style.display = '';
}

async function saveAllConfig() {
  const btn = document.getElementById('saveAllBtn');
  if (btn) btn.disabled = true;
  try {
    const res = await api('/api/ui/admin/save', { method: 'POST' });
    toast(t('已保存全部配置到 {0}', res?.envFilePath || '.env'));
  } catch (err) {
    toast(err.message || t('保存失败'), true);
  } finally {
    if (btn) btn.disabled = false;
  }
}

function maskUrl(url) {
  if (!url) return '';
  return url.replace(/([?&]secret-key=)([^&]+)/i, '$1••••••••••••••••');
}

function formatUptime(sec) {
  sec = Math.max(0, Math.floor(sec));
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  const s = sec % 60;
  if (d > 0) return d + 'd ' + h + 'h ' + m + 'm';
  if (h > 0) return h + 'h ' + m + 'm ' + s + 's';
  if (m > 0) return m + 'm ' + s + 's';
  return s + 's';
}

function formatTime(iso) {
  if (!iso) return '-';
  const d = new Date(iso);
  if (isNaN(d.getTime())) return iso;
  return d.toLocaleTimeString(i18nHtmlTag(), { hour12: false }) + '.' + String(d.getMilliseconds()).padStart(3, '0');
}

function formatExpiry(iso) {
  if (!iso) return '-';
  const d = new Date(iso);
  if (isNaN(d.getTime())) return iso;
  const diffMin = Math.round((d.getTime() - Date.now()) / 60000);
  const hhmm = d.toLocaleTimeString(i18nHtmlTag(), { hour: '2-digit', minute: '2-digit', hour12: false });
  const now = new Date();
  const sameDay = d.getFullYear() === now.getFullYear() && d.getMonth() === now.getMonth() && d.getDate() === now.getDate();
  const datePart = sameDay ? hhmm : ((d.getMonth() + 1) + '/' + d.getDate() + ' ' + hhmm);
  if (diffMin <= 0) return t('即将过期 · {0}', datePart);
  if (diffMin < 60) return t('剩余 {0} 分钟 · {1}', diffMin, datePart);
  const hrs = Math.floor(diffMin / 60);
  const mins = diffMin % 60;
  return mins > 0 ? t('剩余 {0} 小时 {1} 分 · {2}', hrs, mins, datePart) : t('剩余 {0} 小时 · {1}', hrs, datePart);
}

function buildSnippet(type) {
  const d = state.data;
  if (!d) return '';
  const url = state.revealed ? d.mcpUrl : maskUrl(d.mcpUrl);
  const slug = (d.serverName || 'localmcp').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '') || 'localmcp';
  if (type === 'claude') {
    return JSON.stringify({ mcpServers: { [slug]: { url } } }, null, 2);
  }
  if (type === 'stdio') {
    const exe = d.executablePath || 'localmcp';
    const args = ['stdio', '--full-control'];
    if (Array.isArray(d.allowedRoots) && d.allowedRoots.length) {
      const sep = d.platform === 'win32' ? ';' : ':';
      args.push('--root', d.allowedRoots.join(sep));
    }
    return JSON.stringify({ mcpServers: { [slug]: { command: exe, args } } }, null, 2);
  }
  if (type === 'generic') {
    return JSON.stringify({ name: d.serverName, transport: 'streamable-http', url }, null, 2);
  }
  const isLocalSelfSigned = !d.publicMcpUrl && !!d.localHttps && d.localTls?.source !== 'custom';
  return 'curl ' + (isLocalSelfSigned ? '-k ' : '') + '-s -X POST \\\n  -H "Content-Type: application/json" \\\n  -d \'{"jsonrpc":"2.0","id":1,"method":"tools/list"}\' \\\n  "' + url + '"';
}

const permPresets = {
  readonly: { label: '仅只读', desc: '仅允许读取文件与检索，禁止修改文件、执行命令和桌面控制。', flags: { allowWrites: false, allowShell: false, allowUnsafeShell: false, allowScreenshot: false, allowOpen: false, allowGui: false, allowAgents: true } },
  dev: { label: '开发模式', desc: '允许读写文件、安全白名单命令与截图，禁止任意命令与键鼠控制。', flags: { allowWrites: true, allowShell: true, allowUnsafeShell: false, allowScreenshot: true, allowOpen: true, allowGui: false, allowAgents: true } },
  full: { label: '完全控制', desc: '已开放全部读写、任意命令与桌面键鼠自动化能力，请妥善保管密钥。', flags: { allowWrites: true, allowShell: true, allowUnsafeShell: true, allowScreenshot: true, allowOpen: true, allowGui: true, allowAgents: true } }
};

function detectPermPreset(perms) {
  for (const [key, item] of Object.entries(permPresets)) {
    if (Object.keys(item.flags).every(k => !!perms[k] === !!item.flags[k])) return key;
  }
  return 'custom';
}

function renderOverview() {
  const d = state.data;
  if (!d) return;
  document.getElementById('sideName').textContent = d.serverName || 'LocalMCP';
  document.title = t('{0} · 控制台', d.serverName || 'LocalMCP');
  document.getElementById('deviceIdTag').textContent = d.deviceId || '-';
  document.getElementById('mUptime').textContent = formatUptime(state.uptimeBase);
  document.getElementById('mPlatform').textContent = (d.platform || 'go') + ' · v' + (d.version || '');
  const isPublic = d.tunnel?.status === 'connected' && !!d.tunnel?.publicUrl;
  const isLocalHttps = !isPublic && !!d.localHttps;
  document.getElementById('mPort').textContent = isPublic ? t('公网 HTTPS') : (isLocalHttps ? t('本地 HTTPS') : (':' + (d.port || 8787)));
  document.getElementById('mMode').textContent = isPublic
    ? t('通道 · {0}', d.tunnel.resolvedProvider || d.tunnel.mode)
    : (d.connectionMode === 'local'
        ? (isLocalHttps ? t('端口 :{0} · 本地 HTTPS + HTTP', d.port || 8787) : t('仅本地回环访问'))
        : (isLocalHttps ? t('端口 :{0} · 本地 HTTPS', d.port || 8787) : t('端口 :{0} · 未连隧道', d.port || 8787)));
  const modeBadge = document.getElementById('overviewModeBadge');
  if (modeBadge) {
    modeBadge.textContent = isPublic ? t('公网 HTTPS') : (isLocalHttps ? t('本地 HTTPS') : t('仅本地'));
    modeBadge.className = 'tag ' + ((isPublic || isLocalHttps) ? 'ok' : '');
  }
  const localHint = document.getElementById('overviewLocalHint');
  if (localHint) localHint.style.display = isPublic ? 'none' : '';
  const tb = document.getElementById('navTunnelBadge');
  if (d.tunnel?.status === 'connected') {
    tb.textContent = t('已连接');
    tb.style.background = 'var(--ok-bg)';
    tb.style.color = 'var(--ok)';
  } else if (d.tunnel?.status === 'error') {
    tb.textContent = t('异常');
    tb.style.background = 'var(--err-bg)';
    tb.style.color = 'var(--err)';
  } else {
    tb.textContent = t('本地');
    tb.style.background = '';
    tb.style.color = '';
  }
  document.getElementById('mRoots').textContent = String((d.allowedRoots || []).length);
  const perms = d.permissions || {};
  const enabledPerms = Object.values(perms).filter(Boolean).length;
  const presetKey = detectPermPreset(perms);
  document.getElementById('mPerms').textContent = enabledPerms + ' / 7';
  const permLvl = document.getElementById('mPermLevel');
  if (permLvl) permLvl.textContent = permPresets[presetKey] ? t('当前：{0}', t(permPresets[presetKey].label)) : t('当前：自定义权限组合');
  document.getElementById('navPermCount').textContent = enabledPerms + '/7';
  document.getElementById('navRootCount').textContent = String((d.allowedRoots || []).length);
  document.getElementById('navLogCount').textContent = String((d.recentEvents || []).length);

  document.getElementById('mcpUrlText').textContent = state.revealed ? (d.mcpUrl || '') : maskUrl(d.mcpUrl || '');
  const ovSk = document.getElementById('overviewSecretText');
  if (ovSk) ovSk.textContent = state.revealed ? (d.secretKey || '') : '••••••••••••••••••••••••';
  document.getElementById('snippetCode').textContent = buildSnippet(state.snippet);

  // Sidebar live node status summary
  const sideDot = document.getElementById('sideStatusDot');
  const sideText = document.getElementById('sideStatusText');
  const sidePort = document.getElementById('sideStatusPort');
  if (sidePort) sidePort.textContent = ':' + (d.port || 8787);
  if (sideDot && sideText && !state.clientStopped) {
    if (isPublic) {
      sideDot.className = 'side-status-dot';
      sideText.textContent = t('公网隧道已连接');
    } else if (d.tunnel?.status === 'connecting') {
      sideDot.className = 'side-status-dot warn';
      sideText.textContent = t('公网隧道连接中');
    } else if (d.tunnel?.status === 'error') {
      sideDot.className = 'side-status-dot err';
      sideText.textContent = t('公网隧道异常');
    } else if (isLocalHttps) {
      sideDot.className = 'side-status-dot';
      sideText.textContent = t('本地 HTTPS 就绪');
    } else {
      sideDot.className = 'side-status-dot';
      sideText.textContent = t('仅本机回环');
    }
  }

  // Overview Security Posture card
  const postureEl = document.getElementById('overviewPostureList');
  const postureSub = document.getElementById('postureSummarySub');
  if (postureEl) {
    const maskOn = !!(d.masking && d.masking.wanted);
    const hasPin = !!d.hasControlPin;
    const unsafePublic = isPublic && !!perms.allowUnsafeShell && !hasPin;
    const items = [
      {
        dot: d.tunnel?.status === 'error' ? 'warn' : 'ok',
        label: t('访问边界'),
        meta: isPublic ? t('公网 HTTPS · {0}', d.tunnel.resolvedProvider || d.tunnel.mode) : (isLocalHttps ? t('本机 HTTP + HTTPS') : t('仅限 127.0.0.1 回环')),
        action: "switchSection('tunnel')",
        btn: t('隧道')
      },
      {
        dot: hasPin ? 'ok' : (isPublic ? 'warn' : ''),
        label: t('Control PIN 保护'),
        meta: hasPin ? t('已启用 OAuth 写操作二次确认') : (isPublic ? t('公网模式建议设置 PIN') : t('未设置')),
        action: 'openSettingsSecurity()',
        btn: t('设置')
      },
      {
        dot: maskOn ? 'ok' : '',
        label: t('隐私脱敏引擎'),
        meta: maskOn ? t('已开启敏感数据拦截与替换') : t('未开启'),
        action: "switchSection('masking')",
        btn: t('配置')
      },
      {
        dot: unsafePublic ? 'warn' : 'ok',
        label: t('权限与目录范围'),
        meta: (permPresets[presetKey] ? t(permPresets[presetKey].label) : t('自定义 ({0}/7)', enabledPerms)) + ' · ' + t('{0} 个目录', (d.allowedRoots || []).length),
        action: "switchSection('permissions')",
        btn: t('调整')
      }
    ];
    const warnCount = items.filter(x => x.dot === 'warn').length;
    if (postureSub) {
      postureSub.textContent = warnCount > 0 ? t('{0} 项建议关注', warnCount) : t('安全状态良好');
    }
    postureEl.innerHTML = items.map(it =>
      '<div class="posture-row">' +
        '<div class="posture-l">' +
          '<span class="posture-dot ' + esc(it.dot) + '"></span>' +
          '<div style="min-width:0">' +
            '<div class="posture-label">' + esc(it.label) + '</div>' +
            '<div class="posture-meta">' + esc(it.meta) + '</div>' +
          '</div>' +
        '</div>' +
        '<button type="button" class="btn sm" onclick="' + it.action + '">' + esc(it.btn) + '</button>' +
      '</div>'
    ).join('');
  }
}

const defaultTunnelProviders = [
  { id: 'auto', name: '自动选择', available: true, autoDownload: false },
  { id: 'cloudflare_quick', name: 'Cloudflare Quick', available: true, autoDownload: true },
  { id: 'cloudflare_auth', name: 'Cloudflare Tunnel', available: true, autoDownload: true },
  { id: 'tunnl_gg', name: 'Tunnl.gg (SSH)', available: true, autoDownload: false },
  { id: 'localhost_run', name: 'localhost.run (SSH)', available: true, autoDownload: false },
  { id: 'frp_custom', name: '自定义 FRP', available: true, autoDownload: false },
  { id: 'tailscale_funnel', name: 'Tailscale Funnel', available: true, autoDownload: true },
  { id: 'p2p_direct', name: 'P2P 直连打洞 (UDP)', available: true, autoDownload: false },
  { id: 'local', name: '仅本地回环', available: true, autoDownload: false }
];

function renderTunnel() {
  const t = state.data?.tunnel || { status: 'local', mode: 'local', providers: defaultTunnelProviders };
  if (!state._tunnelInit && state.data) {
    state.selectedTunnelMode = t.mode || 'local';
    state._tunnelInit = true;
  }
  const tag = document.getElementById('tunnelStatusTag');
  const sub = document.getElementById('tunnelProviderSub');
  const connBox = document.getElementById('tunnelConnectedBox');
  const localHint = document.getElementById('tunnelLocalHint');
  const errBox = document.getElementById('tunnelErrorBox');
  const warnBox = document.getElementById('tunnelWarningBox');

  if (t.status === 'connected' && t.publicUrl) {
    tag.textContent = window.t('公网已连接');
    tag.className = 'tag ok';
    sub.textContent = window.t('当前通道：{0}', t.resolvedProvider || t.mode);
    connBox.style.display = '';
    localHint.style.display = 'none';
    document.getElementById('tunnelPublicUrl').textContent = t.publicUrl;
  } else if (t.status === 'connecting') {
    tag.textContent = window.t('连接中...');
    tag.className = 'tag warn';
    sub.textContent = window.t('正在建立通道：{0}', t.resolvedProvider || t.mode);
    connBox.style.display = 'none';
    localHint.style.display = '';
  } else if (t.status === 'error') {
    tag.textContent = window.t('连接失败');
    tag.className = 'tag err';
    sub.textContent = window.t('最近尝试：{0}', t.resolvedProvider || t.mode);
    connBox.style.display = 'none';
    localHint.style.display = '';
  } else {
    tag.textContent = window.t('仅本地模式');
    tag.className = 'tag';
    sub.textContent = window.t('未启用公网穿透');
    connBox.style.display = 'none';
    localHint.style.display = '';
  }

  if (t.lastError) {
    errBox.style.display = '';
    errBox.textContent = t.lastError;
  } else {
    errBox.style.display = 'none';
  }
  if (warnBox) {
    if (t.warning) {
      warnBox.style.display = '';
      warnBox.textContent = t.warning;
    } else {
      warnBox.style.display = 'none';
    }
  }
  const cfOriginHint = document.getElementById('cfOriginHint');
  if (cfOriginHint) {
    const port = (state.data && state.data.port) ? state.data.port : 8787;
    cfOriginHint.textContent = 'http://127.0.0.1:' + port;
  }

  const dlWrap = document.getElementById('tunnelDownloadWrap');
  const dlBar = document.getElementById('tunnelDownloadBar');
  const dlText = document.getElementById('tunnelDownloadText');
  if (dlWrap && dlBar && dlText) {
    if (t.download && t.status === 'connecting') {
      const dl = t.download;
      dlWrap.style.display = '';
      const pct = dl.stage === 'extracting' ? 100 : Math.max(4, Number(dl.percent || 0));
      dlBar.style.width = pct + '%';
      const src = dl.source ? (' (' + dl.source + (dl.totalAttempts > 1 ? (' ' + (dl.attempt || 1) + '/' + dl.totalAttempts) : '') + ')') : '';
      if (dl.stage === 'probing') {
        dlText.textContent = window.t('正在并行测速选择最快下载源 ({0})...', dl.name || 'client');
      } else if (dl.stage === 'extracting') {
        dlText.textContent = window.t('正在解压并校验 {0}...', dl.name || 'client');
      } else if (dl.stage === 'downloading') {
        const mb = ((dl.downloadedBytes || 0) / 1048576).toFixed(1);
        const tot = dl.totalBytes ? (' / ' + (dl.totalBytes / 1048576).toFixed(1) + ' MB') : ' MB';
        const spd = dl.speedBytesPerSec ? (' · ' + formatSpeed(dl.speedBytesPerSec)) : '';
        const eta = dl.etaSeconds > 0 ? (' · ' + window.t('剩余约 {0}s', dl.etaSeconds)) : '';
        const resumed = dl.resumedBytes > 0 ? (' · ' + window.t('断点续传')) : '';
        const pctStr = dl.totalBytes ? (' (' + (dl.percent || 0) + '%)') : '';
        dlText.textContent = window.t('正在下载 {0}', (dl.name || 'client') + src + ': ' + mb + tot + pctStr + spd + eta + resumed);
      } else {
        dlText.textContent = window.t('正在连接下载源 {0}...', (dl.name || 'client') + src);
      }
    } else {
      dlWrap.style.display = 'none';
    }
  }

  const cfHost = document.getElementById('cfHostInput');
  if (document.activeElement !== cfHost) cfHost.value = t.cfHostname || '';
  const frpSrv = document.getElementById('frpServerInput');
  if (document.activeElement !== frpSrv) frpSrv.value = t.frpServer || '';
  const frpPort = document.getElementById('frpPortInput');
  if (document.activeElement !== frpPort) frpPort.value = t.frpPort || 7000;
  const frpDom = document.getElementById('frpDomainInput');
  if (document.activeElement !== frpDom) frpDom.value = t.frpDomain || '';
  const tsHost = document.getElementById('tsHostInput');
  if (tsHost && document.activeElement !== tsHost) tsHost.value = t.tsHostname || '';
  const p2pSig = document.getElementById('p2pSignalInput');
  if (p2pSig && document.activeElement !== p2pSig) p2pSig.value = t.p2pSignalUrl || '';
  const p2pPort = document.getElementById('p2pPortInput');
  if (p2pPort && document.activeElement !== p2pPort) p2pPort.value = t.p2pPort || '';
  const p2pExtHost = document.getElementById('p2pExtHostInput');
  if (p2pExtHost && document.activeElement !== p2pExtHost) p2pExtHost.value = t.p2pExternalHost || '';
  const p2pExtPort = document.getElementById('p2pExtPortInput');
  if (p2pExtPort && document.activeElement !== p2pExtPort) p2pExtPort.value = t.p2pExternalPort || '';
  const p2pStun = document.getElementById('p2pStunInput');
  if (p2pStun && document.activeElement !== p2pStun) p2pStun.value = t.p2pStunServers || '';
  const p2pUpnp = document.getElementById('p2pUpnpInput');
  if (p2pUpnp && document.activeElement !== p2pUpnp) p2pUpnp.checked = !!t.p2pUpnp;
  const p2pBox = document.getElementById('p2pStatusBox');
  if (p2pBox) {
    if (t.p2p && t.p2p.running) {
      const p = t.p2p;
      const lines = [
        'UDP Port: ' + (p.listenPort || '-') + '  |  NAT: ' + (p.natType || 'unknown') + (p.portStride ? (' (stride ' + (p.portStride > 0 ? '+' : '') + p.portStride + ')') : ''),
        p.externalAddr ? ('STUN External: ' + p.externalAddr) : '',
        p.upnpAddr ? ('UPnP Mapped: ' + p.upnpAddr) : '',
        p.signalUrl ? ('Signal: ' + p.signalUrl + ' (' + (p.signalOnline ? 'online' : (p.signalError || 'connecting')) + ')') : '',
        p.connectUri ? ('Connect URI: ' + p.connectUri) : '',
        'Active P2P Peers: ' + ((p.peers && p.peers.length) ? p.peers.map(x => x.remoteAddr + ' [' + x.route + (x.rttMs ? ', ' + x.rttMs + 'ms' : '') + ']').join(', ') : '0')
      ].filter(Boolean);
      p2pBox.textContent = lines.join('\n');
      p2pBox.style.whiteSpace = 'pre-wrap';
      p2pBox.style.display = '';
    } else {
      p2pBox.style.display = 'none';
    }
  }
  const cfTag = document.getElementById('cfTokenSavedTag');
  if (cfTag) cfTag.style.display = t.hasCfToken ? '' : 'none';
  const frpTag = document.getElementById('frpTokenSavedTag');
  if (frpTag) frpTag.style.display = t.hasFrpToken ? '' : 'none';
  const tsTag = document.getElementById('tsKeySavedTag');
  if (tsTag) tsTag.style.display = t.hasTsAuthKey ? '' : 'none';

  const providers = (Array.isArray(t.providers) && t.providers.length) ? t.providers : defaultTunnelProviders;
  const gridEl = document.getElementById('tunnelProviderGrid');
  gridEl.innerHTML = providers.map(p => {
    const sel = state.selectedTunnelMode === p.id;
    const isActive = t.status === 'connected' && (t.resolvedProvider === p.id || t.mode === p.id);
    const isRec = p.id === 'auto' || p.id === 'cloudflare_quick';
    const badge = isActive
      ? '<span class="tag ok">' + esc(window.t('运行中')) + '</span>'
      : (p.available && !p.autoDownload
          ? '<span class="tag ok">' + esc(window.t('可用')) + '</span>'
          : (p.autoDownload
              ? '<span class="tag rec">' + esc(window.t('首次自动下载')) + '</span>'
              : '<span class="tag">' + esc(window.t('缺少 {0}', p.binary || window.t('客户端'))) + '</span>'));
    return '<button type="button" class="provider-card' + (sel ? ' selected' : '') + '" onclick="selectTunnelMode(\'' + p.id + '\')">' +
      '<div class="provider-top"><span class="provider-name">' + esc(window.t(p.name)) + (isRec && !isActive ? ' <span class="tag rec" style="margin-left:4px">' + esc(window.t('推荐')) + '</span>' : '') + '</span>' + badge + '</div>' +
      '<div class="provider-desc">' + esc(window.t(tunnelDescriptions[p.id] || '')) + '</div>' +
    '</button>';
  }).join('');

  document.getElementById('tunnelParamsCF').style.display = state.selectedTunnelMode === 'cloudflare_auth' ? '' : 'none';
  document.getElementById('tunnelParamsFRP').style.display = state.selectedTunnelMode === 'frp_custom' ? '' : 'none';
  document.getElementById('tunnelParamsTS').style.display = state.selectedTunnelMode === 'tailscale_funnel' ? '' : 'none';
  const p2pParamsEl = document.getElementById('tunnelParamsP2P');
  if (p2pParamsEl) p2pParamsEl.style.display = state.selectedTunnelMode === 'p2p_direct' ? '' : 'none';
  const localParamsEl = document.getElementById('tunnelParamsLocal');
  if (localParamsEl) {
    localParamsEl.style.display = state.selectedTunnelMode === 'local' ? '' : 'none';
    const d = state.data || {};
    const sw = document.getElementById('localHttpsSwitch');
    if (sw) sw.setAttribute('aria-checked', String(!!d.localHttps));
    const hIn = document.getElementById('localTlsHostsInput');
    if (hIn && document.activeElement !== hIn) hIn.value = d.localTlsHosts || '';
    const cIn = document.getElementById('localTlsCertInput');
    if (cIn && document.activeElement !== cIn) cIn.value = d.localTlsCert || '';
    const kIn = document.getElementById('localTlsKeyInput');
    if (kIn && document.activeElement !== kIn) kIn.value = d.localTlsKey || '';
    const tlsInfo = d.localTls || null;
    const caBtn = document.getElementById('localTlsCaDownloadBtn');
    if (caBtn) caBtn.style.display = (tlsInfo && tlsInfo.hasCa) ? '' : 'none';
    const regenBtn = document.getElementById('localTlsRegenBtn');
    if (regenBtn) regenBtn.style.display = (tlsInfo && tlsInfo.source === 'custom') ? 'none' : '';
    const stBox = document.getElementById('localTlsStatusBox');
    if (stBox) {
      if (tlsInfo && (tlsInfo.enabled || tlsInfo.ready || tlsInfo.error)) {
        const lines = [
          'Status: ' + (tlsInfo.enabled ? (tlsInfo.ready ? 'HTTPS active (same port as HTTP)' : 'Enabled (initializing)') : 'Disabled'),
          'Source: ' + (tlsInfo.source === 'custom' ? 'Custom certificate' : 'Auto local CA'),
          (tlsInfo.hosts && tlsInfo.hosts.length) ? ('SAN Hosts: ' + tlsInfo.hosts.join(', ')) : '',
          tlsInfo.certPath ? ('Cert: ' + tlsInfo.certPath) : '',
          tlsInfo.caPath ? ('Local CA: ' + tlsInfo.caPath) : '',
          tlsInfo.notAfter ? ('Expires: ' + tlsInfo.notAfter) : '',
          tlsInfo.fingerprintSha256 ? ('SHA-256: ' + tlsInfo.fingerprintSha256) : '',
          tlsInfo.error ? ('Error: ' + tlsInfo.error) : ''
        ].filter(Boolean);
        stBox.textContent = lines.join('\n');
        stBox.style.display = '';
      } else {
        stBox.style.display = 'none';
      }
    }
  }

  const startBtn = document.getElementById('tunnelStartBtn');
  if (!state.tunnelBusy) {
    startBtn.disabled = false;
    startBtn.textContent = state.selectedTunnelMode === 'local' ? window.t('切换为仅本地模式') : (t.status === 'connected' ? window.t('切换并重启隧道') : window.t('开启公网隧道'));
  }
}

async function toggleLocalHttps() {
  const cur = !!(state.data && state.data.localHttps);
  await saveLocalTlsConfig(!cur);
}

async function saveLocalTlsConfig(forceEnabled) {
  const enabled = typeof forceEnabled === 'boolean' ? forceEnabled : !!(state.data && state.data.localHttps);
  const payload = {
    localHttps: enabled,
    localTlsHosts: (document.getElementById('localTlsHostsInput')?.value || '').trim(),
    localTlsCert: (document.getElementById('localTlsCertInput')?.value || '').trim(),
    localTlsKey: (document.getElementById('localTlsKeyInput')?.value || '').trim()
  };
  try {
    await api('/api/ui/admin/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload)
    });
    await loadAll(false);
    toast(enabled ? '本地 HTTPS 已启用并实时生效' : '已保存本地 HTTPS 配置');
  } catch (err) {
    await loadAll(false);
    toast(err.message || '保存本地 HTTPS 配置失败', true);
  }
}

async function regenerateLocalTlsCert() {
  try {
    await api('/api/ui/admin/tls/regenerate', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ resetCa: false })
    });
    await loadAll(false);
    toast('已重新生成本地 TLS 证书');
  } catch (err) {
    toast(err.message || '重新生成证书失败', true);
  }
}

let tunnelAutoSaveTimer = null;
function scheduleTunnelAutoSave() {
  clearTimeout(tunnelAutoSaveTimer);
  tunnelAutoSaveTimer = setTimeout(() => { saveTunnelConfig(true); }, 550);
}
document.querySelectorAll('.tunnel-auto-input').forEach(el => {
  el.addEventListener('input', scheduleTunnelAutoSave);
  el.addEventListener('change', () => { clearTimeout(tunnelAutoSaveTimer); saveTunnelConfig(true); });
});

function selectTunnelMode(mode) {
  state.selectedTunnelMode = mode;
  renderTunnel();
  saveTunnelConfig(true);
}

function formatSpeed(bps) {
  const n = Number(bps || 0);
  if (n >= 1048576) return (n / 1048576).toFixed(1) + ' MB/s';
  if (n >= 1024) return (n / 1024).toFixed(0) + ' KB/s';
  return n + ' B/s';
}

async function startSelectedTunnel() {
  if (state.tunnelBusy) return;
  const mode = state.selectedTunnelMode;
  if (mode === 'local') {
    await stopTunnel();
    return;
  }
  state.tunnelBusy = true;
  const btn = document.getElementById('tunnelStartBtn');
  btn.disabled = true;
  btn.innerHTML = '<span class="spin"></span><span>' + esc(t('正在准备并建立公网隧道...')) + '</span>';
  const poll = setInterval(async () => {
    try {
      const snap = await api('/api/ui/admin/state');
      if (snap && snap.tunnel && state.data) {
        state.data.tunnel = snap.tunnel;
        renderTunnel();
      }
    } catch (_) {}
  }, 500);
  try {
    const payload = {
      mode,
      cfToken: document.getElementById('cfTokenInput').value.trim(),
      cfHostname: document.getElementById('cfHostInput').value.trim(),
      frpServer: document.getElementById('frpServerInput').value.trim(),
      frpPort: Number(document.getElementById('frpPortInput').value || 7000),
      frpToken: document.getElementById('frpTokenInput').value.trim(),
      frpDomain: document.getElementById('frpDomainInput').value.trim(),
      tsAuthKey: document.getElementById('tsAuthKeyInput').value.trim(),
      tsHostname: document.getElementById('tsHostInput').value.trim(),
      p2pSignalUrl: (document.getElementById('p2pSignalInput')?.value || '').trim(),
      p2pPort: Number(document.getElementById('p2pPortInput')?.value || 0),
      p2pExternalHost: (document.getElementById('p2pExtHostInput')?.value || '').trim(),
      p2pExternalPort: Number(document.getElementById('p2pExtPortInput')?.value || 0),
      p2pStunServers: (document.getElementById('p2pStunInput')?.value || '').trim(),
      p2pUpnp: !!(document.getElementById('p2pUpnpInput')?.checked)
    };
    await api('/api/ui/admin/tunnel/start', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload)
    });
    await loadAll(false);
    toast(state.data?.tunnel?.publicUrl ? '公网隧道已建立' : '隧道进程已启动');
  } catch (err) {
    await loadAll(false);
    toast(err.message || '开启隧道失败', true);
  } finally {
    clearInterval(poll);
    state.tunnelBusy = false;
    renderTunnel();
  }
}

async function saveTunnelConfig(silent) {
  const btn = document.getElementById('tunnelSaveBtn');
  if (!silent && btn) btn.disabled = true;
  try {
    const payload = {
      mode: state.selectedTunnelMode,
      cfToken: document.getElementById('cfTokenInput').value.trim(),
      cfHostname: document.getElementById('cfHostInput').value.trim(),
      frpServer: document.getElementById('frpServerInput').value.trim(),
      frpPort: Number(document.getElementById('frpPortInput').value || 7000),
      frpToken: document.getElementById('frpTokenInput').value.trim(),
      frpDomain: document.getElementById('frpDomainInput').value.trim(),
      tsAuthKey: document.getElementById('tsAuthKeyInput').value.trim(),
      tsHostname: document.getElementById('tsHostInput').value.trim(),
      p2pSignalUrl: (document.getElementById('p2pSignalInput')?.value || '').trim(),
      p2pPort: Number(document.getElementById('p2pPortInput')?.value || 0),
      p2pExternalHost: (document.getElementById('p2pExtHostInput')?.value || '').trim(),
      p2pExternalPort: Number(document.getElementById('p2pExtPortInput')?.value || 0),
      p2pStunServers: (document.getElementById('p2pStunInput')?.value || '').trim(),
      p2pUpnp: !!(document.getElementById('p2pUpnpInput')?.checked)
    };
    const res = await api('/api/ui/admin/tunnel/save', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload)
    });
    if (res && res.tunnel && state.data) {
      state.data.tunnel = res.tunnel;
      renderTunnel();
    }
    if (!silent) {
      await loadAll(false);
      toast('隧道配置已保存到 .env');
    }
  } catch (err) {
    if (!silent) toast(err.message || '保存隧道配置失败', true);
  } finally {
    if (!silent && btn) btn.disabled = false;
  }
}

async function stopTunnel() {
  if (state.tunnelBusy) return;
  state.tunnelBusy = true;
  try {
    await api('/api/ui/admin/tunnel/stop', { method: 'POST' });
    await loadAll(false);
    toast('已断开公网隧道，切回本地模式');
  } catch (err) {
    toast(err.message || '断开失败', true);
  } finally {
    state.tunnelBusy = false;
    renderTunnel();
  }
}

function renderPermissions() {
  const perms = state.data?.permissions || {};
  const renderList = (items) => items.map(item => {
    const on = !!perms[item.key];
    const depOff = item.key === 'allowUnsafeShell' && !perms.allowShell;
    return '<div class="row">' +
      '<div>' +
        '<div class="row-title"><span title="' + esc(t('环境变量：{0}', item.env)) + '">' + esc(t(item.title)) + '</span>' +
        (item.risk ? '<span class="tag warn">' + esc(t('高权限')) + '</span>' : '') +
        (depOff ? '<span class="tag">' + esc(t('需先开启终端命令')) + '</span>' : '') +
        '</div>' +
        '<div class="row-desc">' + esc(t(item.desc)) + '</div>' +
      '</div>' +
      '<button type="button" class="switch" role="switch" aria-checked="' + (on ? 'true' : 'false') + '" onclick="togglePerm(\'' + item.key + '\',' + (!on) + ')"></button>' +
    '</div>';
  }).join('');
  document.getElementById('permGroupCore').innerHTML = renderList(permGroups.core);
  document.getElementById('permGroupDesktop').innerHTML = renderList(permGroups.desktop);
  const continuityEl = document.getElementById('permGroupContinuity');
  if (continuityEl) {
    continuityEl.innerHTML = permGroups.continuity.map(item => {
      const on = state.data?.[item.key] !== false;
      return '<div class="row">' +
        '<div>' +
          '<div class="row-title"><span title="' + esc(t('环境变量：{0}', item.env)) + '">' + esc(t(item.title)) + '</span></div>' +
          '<div class="row-desc">' + esc(t(item.desc)) + '</div>' +
        '</div>' +
        '<button type="button" class="switch" role="switch" aria-checked="' + (on ? 'true' : 'false') + '" onclick="toggleContinuity(\'' + item.key + '\',' + (!on) + ')"></button>' +
      '</div>';
    }).join('');
  }

  const presetKey = detectPermPreset(perms);
  document.querySelectorAll('#permPresetGroup [data-preset]').forEach(btn => {
    const isMatch = btn.dataset.preset === presetKey;
    btn.classList.toggle('active', isMatch);
    btn.classList.toggle('primary', btn.classList.contains('btn') && isMatch);
    const badge = btn.querySelector('.preset-active-tag');
    if (badge) badge.style.display = isMatch ? '' : 'none';
  });
  const descEl = document.getElementById('permPresetDescText');
  if (descEl) {
    if (permPresets[presetKey]) {
      descEl.textContent = t('当前预设「{0}」：{1}', t(permPresets[presetKey].label), t(permPresets[presetKey].desc));
    } else {
      const enabledCount = Object.values(perms).filter(Boolean).length;
      descEl.textContent = t('当前为自定义权限组合（已开启 {0} / 7 项），也可点击上方预设快速切换。', enabledCount);
    }
  }
}

function renderRoots() {
  const roots = state.data?.allowedRoots || [];
  const drives = state.data?.localDrives || [];
  const statusMap = state.data?.rootStatus || {};
  document.getElementById('rootsCountLabel').textContent = t('{0} 个目录', roots.length);
  const clearBtn = document.getElementById('clearRootsBtn');
  if (clearBtn) clearBtn.disabled = roots.length === 0;

  const lowerRoots = new Set(roots.map(x => String(x).toLowerCase()));
  const missingDrives = drives.filter(d => !lowerRoots.has(String(d).toLowerCase()));
  const quickEl = document.getElementById('driveQuickAdd');
  if (quickEl) {
    if (missingDrives.length > 0) {
      quickEl.innerHTML = '<span style="font-size:12px;color:var(--text-3)">' + esc(t('快速加入磁盘：')) + '</span>' +
        missingDrives.map(d => {
          const idx = drives.indexOf(d);
          return '<button type="button" class="btn sm" onclick="addSingleDrive(' + idx + ')">+ ' + esc(d) + '</button>';
        }).join('');
    } else {
      quickEl.innerHTML = '';
    }
  }

  if (!roots.length) {
    document.getElementById('rootsList').innerHTML = '<div class="empty">' + esc(t('当前无授权目录（可上方点击「浏览选择文件夹」或「一键加入本机所有盘」）')) + '</div>';
    return;
  }
  document.getElementById('rootsList').innerHTML = roots.map((r, i) => {
    const exists = statusMap[r] !== false;
    const isDrive = /^[A-Za-z]:\\?$/.test(r) || r === '/';
    const icon = isDrive
      ? '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" style="flex:none;color:var(--focus)"><line x1="22" x2="2" y1="12" y2="12"/><path d="M5.45 5.11 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11z"/><line x1="6" x2="6.01" y1="16" y2="16"/><line x1="10" x2="10.01" y1="16" y2="16"/></svg>'
      : '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" style="flex:none;color:var(--text-3)"><path d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"/></svg>';
    return '<div class="row">' +
      '<div style="min-width:0;display:flex;align-items:center;gap:10px;flex-wrap:wrap">' +
        icon +
        '<span class="mono" style="word-break:break-all;font-size:13px">' + esc(r) + '</span>' +
        (isDrive ? '<span class="tag">' + esc(t('磁盘')) + '</span>' : '') +
        (!exists ? '<span class="tag warn">' + esc(t('目录不存在')) + '</span>' : '') +
      '</div>' +
      '<div class="btn-group" style="flex:none">' +
        (!exists
          ? '<button class="btn sm primary" onclick="createMissingRoot(' + i + ')">' + esc(t('立即创建')) + '</button>'
          : '<button class="btn sm" onclick="openRootInOS(' + i + ')" title="' + esc(t('在系统文件管理器中打开')) + '">' + esc(t('打开')) + '</button>') +
        '<button class="btn sm" onclick="copyRoot(' + i + ', this)">' + esc(t('复制')) + '</button>' +
        '<button class="btn sm danger" onclick="removeRoot(' + i + ')">' + esc(t('移除')) + '</button>' +
      '</div>' +
    '</div>';
  }).join('');
}

function renderSettings() {
  const d = state.data;
  if (!d) return;
  const nameEl = document.getElementById('serverNameInput');
  if (document.activeElement !== nameEl) nameEl.value = d.serverName || '';
  const portEl = document.getElementById('portInput');
  if (portEl && document.activeElement !== portEl) portEl.value = d.port || 8787;
  const aoSw = document.getElementById('autoOpenSwitch');
  if (aoSw) aoSw.setAttribute('aria-checked', d.autoOpenBrowser !== false ? 'true' : 'false');
  const hwRow = document.getElementById('hideWindowRow');
  if (hwRow) hwRow.style.display = d.platform === 'win32' ? '' : 'none';
  const hwSw = document.getElementById('hideWindowSwitch');
  if (hwSw) hwSw.setAttribute('aria-checked', d.hideWindow ? 'true' : 'false');
  const htwRow = document.getElementById('hideTaskWindowsRow');
  if (htwRow) htwRow.style.display = d.platform === 'win32' ? '' : 'none';
  const htwSw = document.getElementById('hideTaskWindowsSwitch');
  if (htwSw) htwSw.setAttribute('aria-checked', d.hideTaskWindows !== false ? 'true' : 'false');
  const dbgVal = d.debugMode ? 'true' : 'false';
  const dbgSw = document.getElementById('debugModeSwitch');
  if (dbgSw) dbgSw.setAttribute('aria-checked', dbgVal);
  const relaxSw = document.getElementById('relaxAnnotationsSwitch');
  if (relaxSw) relaxSw.setAttribute('aria-checked', d.relaxToolAnnotations ? 'true' : 'false');
  const logsDbgSw = document.getElementById('logsDebugModeSwitch');
  if (logsDbgSw) logsDbgSw.setAttribute('aria-checked', dbgVal);
  const topWinBtn = document.getElementById('topToggleWindowBtn');
  if (topWinBtn) topWinBtn.style.display = d.platform === 'win32' ? '' : 'none';
  const topWinTxt = document.getElementById('topToggleWindowText');
  if (topWinTxt) topWinTxt.textContent = d.hideWindow ? t('显示窗口') : t('隐藏窗口');
  const skDisp = document.getElementById('secretKeyDisplay');
  if (skDisp) skDisp.textContent = state.revealed ? (d.secretKey || '') : '••••••••••••••••••••••••';
  const pinTag = document.getElementById('pinStatusTag');
  pinTag.textContent = d.hasControlPin ? t('PIN 已启用') : t('PIN 未设置');
  pinTag.className = 'tag ' + (d.hasControlPin ? 'ok' : '');
  document.getElementById('envPathText').textContent = d.envFilePath || t('从磁盘重新读取环境变量配置');

  const engines = Array.isArray(d.engines) ? d.engines : [];
  const q = d.quota || {};
  document.getElementById('quotaSummarySub').textContent = t('总任务 {0} · 运行中 {1} · 已注册 Agent {2}', q.totalTasks ?? 0, q.runningTasks ?? 0, q.registeredAgents ?? 0);
  const toggleWrap = document.getElementById('enginesToggleWrap');
  const toggleBtn = document.getElementById('enginesToggleBtn');
  if (!engines.length) {
    document.getElementById('enginesGrid').innerHTML = '<div class="empty" style="grid-column:1/-1;padding:16px">' + esc(d.slowReady === false ? t('正在检测本地 CLI 引擎...') : t('未检测到本地 CLI 引擎')) + '</div>';
    if (toggleWrap) toggleWrap.style.display = 'none';
  } else {
    const sorted = engines.slice().sort((a, b) => (b.available ? 1 : 0) - (a.available ? 1 : 0));
    const availCount = sorted.filter(e => !!e.available).length;
    const unavailCount = sorted.length - availCount;
    const list = (availCount > 0 && unavailCount > 0 && !state.showAllEngines) ? sorted.filter(e => !!e.available) : sorted;
    document.getElementById('enginesGrid').innerHTML = list.map(e => {
      const ok = !!e.available;
      const label = e.label || e.engine || e.name || e.id || '-';
      return '<div class="engine-item" title="' + esc(e.executable || e.reason || '') + '">' +
        '<span class="engine-name">' + esc(label) + '</span>' +
        '<span class="tag ' + (ok ? 'ok' : '') + '">' + esc(ok ? t('可用') : t('未安装')) + '</span>' +
      '</div>';
    }).join('');
    if (toggleWrap && toggleBtn) {
      if (availCount > 0 && unavailCount > 0) {
        toggleWrap.style.display = '';
        toggleBtn.textContent = state.showAllEngines ? t('仅显示可用引擎') : t('展开未安装引擎 ({0})', unavailCount);
      } else {
        toggleWrap.style.display = 'none';
      }
    }
  }

  // Preset icons
  const presets = ['windows', 'mac', 'linux', 'android', 'server', 'cloud'];
  const platformPresetMap = { win32: 'windows', windows: 'windows', darwin: 'mac', android: 'android', linux: 'linux' };
  const curPreset = d.iconPreset || platformPresetMap[d.platform] || '';
  document.getElementById('presetIcons').innerHTML = presets.map(p =>
    '<button type="button" class="preset-icon' + (curPreset === p ? ' active' : '') + '" onclick="setIconPreset(\'' + p + '\')">' +
      '<img src="/assets/presets/' + p + '.png" alt="' + p + '" /><span>' + p + '</span>' +
    '</button>'
  ).join('');

  // Autostart
  const as = d.autostart || {};
  const asTag = document.getElementById('autostartTag');
  if (d.slowReady === false && !as.path && !as.installed) {
    asTag.textContent = t('检测中...');
    asTag.className = 'tag';
  } else {
    asTag.textContent = as.installed ? t('已安装自启') : t('未安装自启');
    asTag.className = 'tag ' + (as.installed ? 'ok' : '');
  }
  document.getElementById('autostartPath').textContent = as.path || t('注册当前可执行文件随系统登录自动启动');
  document.getElementById('autostartInstallBtn').style.display = as.installed ? 'none' : '';
  document.getElementById('autostartUninstallBtn').style.display = as.installed ? '' : 'none';

  // Collab nodes
  const nodes = Array.isArray(d.collabNodes) ? d.collabNodes : [];
  if (!nodes.length) {
    document.getElementById('collabList').innerHTML = '<div class="empty" style="padding:16px">' + esc(t('尚未添加协作节点')) + '</div>';
  } else {
    document.getElementById('collabList').innerHTML = nodes.map((n, i) =>
      '<div class="row">' +
        '<div style="min-width:0"><div class="row-title">' + esc(n.name) + '</div><div class="row-desc mono">' + esc(n.url) + '</div></div>' +
        '<div class="btn-group">' +
          '<a class="btn sm" href="' + esc(n.url) + '" target="_blank" rel="noopener">' + esc(t('打开')) + '</a>' +
          '<button class="btn sm danger" onclick="removeCollab(' + i + ')">' + esc(t('移除')) + '</button>' +
        '</div>' +
      '</div>'
    ).join('');
  }
}

function toggleShowAllEngines() {
  state.showAllEngines = !state.showAllEngines;
  renderSettings();
}

const skillState = { status: 'all', source: 'all', list: [], filteredNames: [], previewName: '', previewPath: '', saveTimer: null };

function setSkillStatusFilter(st) {
  skillState.status = st || 'all';
  document.querySelectorAll('#skillStatusTabs .tab').forEach(t => t.classList.toggle('active', t.dataset.st === skillState.status));
  renderSkills();
}

function setSkillSourceFilter(src) {
  skillState.source = src || 'all';
  renderSkills();
}

function renderSkills() {
  const d = state.data;
  if (!d) return;
  const all = Array.isArray(d.skills) ? d.skills : [];
  const sources = Array.isArray(d.skillSources) ? d.skillSources : [];
  skillState.list = all;

  const enabled = new Set((d.enabledSkills || []).map(x => String(x).toLowerCase()));
  const disabled = new Set((d.disabledSkills || []).map(x => String(x).toLowerCase()));
  const pinned = new Set((d.pinnedSkills || []).map(x => String(x).toLowerCase()));
  const isSkillOn = (s) => {
    const key = String(s.name || '').toLowerCase();
    if (String(s.source || '') === 'builtin') return !disabled.has(key) && !s.disabled;
    return enabled.has(key);
  };

  let enabledCnt = 0, pinnedCnt = 0, disabledCnt = 0;
  all.forEach(s => {
    const key = String(s.name || '').toLowerCase();
    if (isSkillOn(s)) enabledCnt++;
    else disabledCnt++;
    if (pinned.has(key)) pinnedCnt++;
  });

  document.getElementById('navSkillCount').textContent = enabledCnt > 0 ? (enabledCnt + '/' + all.length) : String(all.length);
  document.getElementById('skillsCountLabel').textContent = t('已启用 {0} / 共 {1} 项（默认关闭，按需开启）', enabledCnt, all.length);
  const mTot = document.getElementById('skillMetricTotal');
  const mEn = document.getElementById('skillMetricEnabled');
  const mPin = document.getElementById('skillMetricPinned');
  const mSrc = document.getElementById('skillMetricSources');
  if (mTot) mTot.textContent = String(all.length);
  if (mEn) mEn.textContent = String(enabledCnt);
  if (mPin) mPin.textContent = String(pinnedCnt);
  if (mSrc) mSrc.textContent = String(sources.length);

  const tAll = document.getElementById('skillTabAll');
  const tEn = document.getElementById('skillTabEnabled');
  const tPin = document.getElementById('skillTabPinned');
  const tDis = document.getElementById('skillTabDisabled');
  if (tAll) tAll.textContent = t('全部 ({0})', all.length);
  if (tEn) tEn.textContent = t('已启用 ({0})', enabledCnt);
  if (tPin) tPin.textContent = t('已置顶 ({0})', pinnedCnt);
  if (tDis) tDis.textContent = t('已禁用 ({0})', disabledCnt);
  const disAllBtn = document.getElementById('skillDisableAllBtn');
  if (disAllBtn) disAllBtn.style.display = enabledCnt > 0 ? '' : 'none';

  document.getElementById('guidePathLabel').textContent = d.guidePath || 'GUIDE.md';
  const ge = document.getElementById('guideEditor');
  if (document.activeElement !== ge && !state._guideDirty) {
    ge.value = d.guideContent || '';
  }

  const chipsEl = document.getElementById('skillSourceChips');
  if (chipsEl) {
    if (sources.length > 0) {
      let chipsHtml = '<button type="button" class="chip' + (skillState.source === 'all' ? ' active' : '') + '" onclick="setSkillSourceFilter(\'all\')">' + esc(t('全部来源')) + ' <span class="tnum">' + all.length + '</span></button>';
      sources.forEach((src, sIdx) => {
        const active = skillState.source === src.id;
        chipsHtml += '<button type="button" class="chip' + (active ? ' active' : '') + '" title="' + esc(src.dir || '') + '" onclick="setSkillSourceByIdx(' + sIdx + ')">' + esc(src.label || src.id) + ' <span class="tnum">' + (src.count || 0) + '</span></button>';
      });
      chipsEl.innerHTML = chipsHtml;
      chipsEl.style.display = '';
    } else {
      chipsEl.innerHTML = '';
      chipsEl.style.display = 'none';
    }
  }

  const q = (document.getElementById('skillSearch')?.value || '').trim().toLowerCase();
  const rows = all.map((s, idx) => ({ s, idx })).filter(({ s }) => {
    const key = String(s.name || '').toLowerCase();
    const isOn = isSkillOn(s);
    const isPin = pinned.has(key);
    if (skillState.status === 'enabled' && !isOn) return false;
    if (skillState.status === 'disabled' && isOn) return false;
    if (skillState.status === 'pinned' && !isPin) return false;
    if (skillState.source !== 'all' && String(s.source || '') !== skillState.source) return false;
    if (q) {
      const hay = (String(s.name || '') + ' ' + String(s.description || '') + ' ' + String(s.source || '') + ' ' + String(s.path || '')).toLowerCase();
      if (!hay.includes(q)) return false;
    }
    return true;
  });
  skillState.filteredNames = rows.map(({ s }) => String(s.name || '')).filter(Boolean);

  if (!rows.length) {
    const emptyMsg = (d.slowReady === false && !all.length)
      ? t('正在扫描本机技能...')
      : t('未发现匹配的技能，可点击右上角「重新扫描本机 Skills」刷新。');
    document.getElementById('skillsList').innerHTML = '<div class="empty" style="padding:24px">' + esc(emptyMsg) + '</div>';
    return;
  }
  document.getElementById('skillsList').innerHTML = rows.map(({ s, idx }) => {
    const name = String(s.name || '');
    const key = name.toLowerCase();
    const isOn = isSkillOn(s);
    const isPin = pinned.has(key);
    return '<div class="row" style="' + (!isOn ? 'opacity:0.75' : '') + '">' +
      '<div style="min-width:0;flex:1">' +
        '<div class="row-title">' +
          '<span class="mono" title="' + esc(s.path || '') + '">' + esc(name) + '</span>' +
          (s.source ? '<span class="tag">' + esc(s.source) + '</span>' : '') +
          (isOn ? '<span class="tag ok">' + esc(t('已启用')) + '</span>' : '<span class="tag">' + esc(t('已禁用')) + '</span>') +
          (isPin ? '<span class="tag ok">' + esc(t('已置顶')) + '</span>' : '') +
        '</div>' +
        '<div class="row-desc" title="' + esc(s.path || '') + '">' + esc(s.description || s.path || '') + '</div>' +
      '</div>' +
      '<div class="btn-group" style="flex:none">' +
        '<button type="button" class="btn sm" onclick="openSkillPreview(' + idx + ')">' + esc(t('预览')) + '</button>' +
        '<button type="button" class="btn sm" onclick="openSkillDirByIdx(' + idx + ')" title="' + esc(t('在系统文件管理器中打开')) + '">' + esc(t('目录')) + '</button>' +
        '<button type="button" class="btn sm' + (isPin ? ' primary' : '') + '" onclick="toggleSkillPinByIdx(' + idx + ')">' + esc(isPin ? t('取消置顶') : t('置顶')) + '</button>' +
        '<button type="button" class="switch" role="switch" aria-checked="' + (isOn ? 'true' : 'false') + '" onclick="toggleSkillEnableByIdx(' + idx + ')"></button>' +
      '</div>' +
    '</div>';
  }).join('');
}

function setSkillSourceByIdx(sIdx) {
  const sources = Array.isArray(state.data?.skillSources) ? state.data.skillSources : [];
  const src = sources[sIdx];
  if (!src) return;
  skillState.source = (skillState.source === src.id) ? 'all' : src.id;
  renderSkills();
}

async function rescanSkills() {
  const btn = document.getElementById('skillRescanBtn');
  if (btn) btn.disabled = true;
  try {
    const res = await api('/api/ui/admin/skills/list');
    if (res && state.data) {
      state.data.skills = res.skills || [];
      state.data.skillSources = res.sources || [];
      renderSkills();
      toast(t('扫描完成，共发现 {0} 项本机 Skills', (res.skills || []).length));
    }
  } catch (err) {
    toast(err.message || '扫描失败', true);
  } finally {
    if (btn) btn.disabled = false;
  }
}

async function openSkillPreview(idx) {
  const sk = skillState.list[idx];
  if (!sk) return;
  skillState.previewName = sk.name || '';
  skillState.previewPath = sk.path || '';
  document.getElementById('skillPreviewTitle').textContent = sk.name || t('Skill 内容');
  document.getElementById('skillPreviewSource').textContent = sk.source || 'local';
  document.getElementById('skillPreviewPath').textContent = sk.path || '';
  document.getElementById('skillPreviewBody').textContent = t('正在加载 SKILL.md...');
  document.getElementById('skillPreviewModal').classList.add('open');
  try {
    const res = await api('/api/ui/admin/skills/read?name=' + encodeURIComponent(sk.name));
    if (res) {
      document.getElementById('skillPreviewBody').textContent = res.content || t('(空文件)');
    }
  } catch (err) {
    document.getElementById('skillPreviewBody').textContent = t('读取失败：{0}', err.message || t('未知错误'));
  }
}

function closeSkillPreviewModal() {
  document.getElementById('skillPreviewModal')?.classList.remove('open');
}

async function openPreviewSkillDir() {
  if (!skillState.previewName) return;
  try {
    await api('/api/ui/admin/skills/open', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name: skillState.previewName })
    });
  } catch (err) { toast(err.message || '打开目录失败', true); }
}

async function openSkillDirByIdx(idx) {
  const sk = skillState.list[idx];
  if (!sk) return;
  try {
    await api('/api/ui/admin/skills/open', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name: sk.name })
    });
  } catch (err) { toast(err.message || '打开目录失败', true); }
}

function scheduleSkillSave(toastMsg) {
  clearTimeout(skillState.saveTimer);
  skillState.saveTimer = setTimeout(async () => {
    try {
      const res = await api('/api/ui/admin/skills', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          enabledSkills: state.data?.enabledSkills || [],
          disabledSkills: state.data?.disabledSkills || [],
          pinnedSkills: state.data?.pinnedSkills || []
        })
      });
      if (res && state.data) {
        if (Array.isArray(res.enabledSkills)) state.data.enabledSkills = res.enabledSkills;
        if (Array.isArray(res.disabledSkills)) state.data.disabledSkills = res.disabledSkills;
        if (Array.isArray(res.pinnedSkills)) state.data.pinnedSkills = res.pinnedSkills;
        if (Array.isArray(res.skills)) state.data.skills = res.skills;
        if (Array.isArray(res.sources)) state.data.skillSources = res.sources;
      }
      if (toastMsg) toast(toastMsg);
    } catch (err) {
      toast(err.message || '保存技能状态失败', true);
      loadAll(false);
    }
  }, 180);
}

function toggleSkillEnableByIdx(idx) {
  const sk = skillState.list[idx];
  if (!sk || !state.data) return;
  const name = sk.name;
  if (String(sk.source || '') === 'builtin') {
    const disabled = new Set(state.data.disabledSkills || []);
    let found = null;
    disabled.forEach(x => { if (String(x).toLowerCase() === name.toLowerCase()) found = x; });
    if (found !== null) disabled.delete(found); else disabled.add(name);
    state.data.disabledSkills = Array.from(disabled);
    sk.disabled = found === null;
  } else {
    const enabled = new Set(state.data.enabledSkills || []);
    let found = null;
    enabled.forEach(x => { if (String(x).toLowerCase() === name.toLowerCase()) found = x; });
    if (found !== null) enabled.delete(found); else enabled.add(name);
    state.data.enabledSkills = Array.from(enabled);
    sk.disabled = found !== null;
  }
  renderSkills();
  scheduleSkillSave();
}

function toggleSkillPinByIdx(idx) {
  const sk = skillState.list[idx];
  if (!sk || !state.data) return;
  const name = sk.name;
  const pinned = new Set(state.data.pinnedSkills || []);
  let found = null;
  pinned.forEach(x => { if (String(x).toLowerCase() === name.toLowerCase()) found = x; });
  if (found !== null) pinned.delete(found); else pinned.add(name);
  state.data.pinnedSkills = Array.from(pinned);
  sk.pinned = found === null;
  renderSkills();
  scheduleSkillSave();
}

function batchSetSkills(enable) {
  if (!state.data) return;
  const names = skillState.filteredNames || [];
  if (!names.length) { toast('当前列表没有可操作的技能'); return; }
  const byLower = new Map((skillState.list || []).map(s => [String(s.name || '').toLowerCase(), s]));
  const curEn = new Map((state.data.enabledSkills || []).map(x => [String(x).toLowerCase(), x]));
  const curDis = new Map((state.data.disabledSkills || []).map(x => [String(x).toLowerCase(), x]));
  names.forEach(n => {
    const key = n.toLowerCase();
    const sk = byLower.get(key);
    if (sk && String(sk.source || '') === 'builtin') {
      if (enable) curDis.delete(key);
      else curDis.set(key, n);
      sk.disabled = !enable;
    } else {
      if (enable) curEn.set(key, n);
      else curEn.delete(key);
      if (sk) sk.disabled = !enable;
    }
  });
  state.data.enabledSkills = Array.from(curEn.values());
  state.data.disabledSkills = Array.from(curDis.values());
  renderSkills();
  scheduleSkillSave(enable ? t('已启用当前列表 {0} 项技能', names.length) : t('已禁用当前列表 {0} 项技能', names.length));
}

function disableAllSkills() {
  if (!state.data) return;
  state.data.enabledSkills = [];
  const dis = new Map((state.data.disabledSkills || []).map(x => [String(x).toLowerCase(), x]));
  (skillState.list || []).forEach(sk => {
    if (String(sk.source || '') === 'builtin' && sk.name) {
      dis.set(String(sk.name).toLowerCase(), sk.name);
    }
    sk.disabled = true;
  });
  state.data.disabledSkills = Array.from(dis.values());
  renderSkills();
  scheduleSkillSave('已禁用全部本机技能');
}

document.getElementById('guideEditor').addEventListener('input', () => {
  state._guideDirty = true;
  const tag = document.getElementById('guideDirtyTag');
  if (tag) tag.style.display = '';
});
document.getElementById('guideEditor').addEventListener('keydown', (e) => {
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') {
    e.preventDefault();
    saveGuide();
  }
});

async function saveGuide() {
  try {
    await api('/api/ui/admin/guide', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ content: document.getElementById('guideEditor').value })
    });
    state._guideDirty = false;
    const tag = document.getElementById('guideDirtyTag');
    if (tag) tag.style.display = 'none';
    toast('已保存 GUIDE.md');
  } catch (err) {
    toast(err.message || '保存失败', true);
  }
}

async function runMesh(action) {
  try {
    const res = await api('/api/ui/admin/mesh', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ action })
    });
    const r = res.result || {};
    document.getElementById('meshResultText').textContent = (action === 'install' ? t('安装完成：') : t('卸载完成：')) + JSON.stringify(r);
    toast(action === 'install' ? 'Mesh 技能已同步' : 'Mesh 技能已卸载');
    loadAll(false);
  } catch (err) { toast(err.message || '操作失败', true); }
}

async function setIconPreset(preset) {
  try {
    await api('/api/ui/admin/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ iconPreset: preset })
    });
    await loadAll(false);
    const ts = Date.now();
    const bi = document.getElementById('brandIcon');
    if (bi) bi.src = '/favicon.png?t=' + ts;
    const fav = document.getElementById('pageFavicon');
    if (fav) fav.href = '/favicon.png?t=' + ts;
    toast('已更新设备图标预设');
  } catch (err) { toast(err.message || '更新失败', true); }
}

document.getElementById('addCollabForm').addEventListener('submit', async (e) => {
  e.preventDefault();
  const name = document.getElementById('collabName').value.trim();
  const url = document.getElementById('collabUrl').value.trim();
  if (!name || !url) return;
  const cur = (state.data?.collabNodes || []).slice();
  cur.push({ id: 'node_' + Date.now(), name, url, addedAt: new Date().toISOString() });
  try {
    await api('/api/ui/admin/collab', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ nodes: cur }) });
    document.getElementById('collabName').value = '';
    document.getElementById('collabUrl').value = '';
    await loadAll(false);
    toast('已添加协作节点');
  } catch (err) { toast(err.message || '添加失败', true); }
});

async function removeCollab(idx) {
  const cur = (state.data?.collabNodes || []).slice();
  cur.splice(idx, 1);
  try {
    await api('/api/ui/admin/collab', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ nodes: cur }) });
    await loadAll(false);
    toast('已移除协作节点');
  } catch (err) { toast(err.message || '移除失败', true); }
}

async function toggleAutostart(action) {
  try {
    const res = await api('/api/ui/admin/service', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ action }) });
    await loadAll(false);
    toast(res.message || '操作成功');
  } catch (err) { toast(err.message || '操作失败', true); }
}

let latestUpdateInfo = null;

async function checkUpdates() {
  const el = document.getElementById('updateCheckText');
  const applyBtn = document.getElementById('applyUpdateBtn');
  const checkBtn = document.getElementById('checkUpdateBtn');
  if (checkBtn) checkBtn.disabled = true;
  el.textContent = t('正在检查 GitHub Releases 最新版本...');
  try {
    const res = await api('/api/ui/admin/update-check');
    latestUpdateInfo = res;
    const latest = res.latestVersion || res.latestUpstream || res.currentVersion;
    if (res.hasUpdate) {
      let msg = esc(t('发现新版本')) + ' <span class="mono">v' + esc(latest) + '</span>' + esc(t('（当前 v{0}）', res.currentVersion));
      if (res.canSelfUpdate && res.assetName) {
        const mb = res.assetSize ? (' · ' + (res.assetSize / 1048576).toFixed(1) + ' MB') : '';
        msg += esc(t(' · 可直接热更新（{0}）', res.assetName + mb));
        if (applyBtn) applyBtn.style.display = '';
      } else if (res.releaseUrl) {
        msg += ' · <a href="' + esc(res.releaseUrl) + '" target="_blank" rel="noopener" style="color:var(--focus)">' + esc(t('查看 Release 页面')) + '</a>';
        if (applyBtn) applyBtn.style.display = 'none';
      }
      el.innerHTML = msg;
    } else {
      el.textContent = t('已是最新版本（v{0}，来源 {1}）', latest, res.repo || 'GitHub');
      if (applyBtn) applyBtn.style.display = 'none';
    }
  } catch (err) {
    el.textContent = err.message || t('检查更新失败');
  } finally {
    if (checkBtn) checkBtn.disabled = false;
  }
}

async function applySelfUpdate() {
  const applyBtn = document.getElementById('applyUpdateBtn');
  const wrap = document.getElementById('updateProgressWrap');
  const bar = document.getElementById('updateProgressBar');
  const ptxt = document.getElementById('updateProgressText');
  if (applyBtn) applyBtn.disabled = true;
  if (wrap) wrap.style.display = '';
  if (bar) bar.style.width = '5%';
  if (ptxt) ptxt.textContent = t('正在启动下载任务...');
  try {
    await api('/api/ui/admin/update/apply', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        downloadUrl: latestUpdateInfo?.downloadUrl || '',
        checksumUrl: latestUpdateInfo?.checksumUrl || '',
        assetName: latestUpdateInfo?.assetName || '',
        restart: true
      })
    });
    const poll = setInterval(async () => {
      try {
        const st = await api('/api/ui/admin/update/status');
        const pct = Math.max(5, Number(st.percent || 0));
        if (bar) bar.style.width = pct + '%';
        if (st.state === 'downloading') {
          if (st.stage === 'probing') {
            if (ptxt) ptxt.textContent = t('正在并行测速选择最快下载源...');
          } else {
            const dl = ((st.downloadedBytes || 0) / 1048576).toFixed(1);
            const tot = st.totalBytes ? (' / ' + (st.totalBytes / 1048576).toFixed(1) + ' MB') : ' MB';
            const src = st.downloadSource ? ('[' + st.downloadSource + (st.totalAttempts > 1 ? (' ' + (st.attempt || 1) + '/' + st.totalAttempts) : '') + '] ') : '';
            const spd = st.speedBytesPerSec ? (' · ' + formatSpeed(st.speedBytesPerSec)) : '';
            const eta = st.etaSeconds > 0 ? (' · ' + t('剩余约 {0}s', st.etaSeconds)) : '';
            if (ptxt) ptxt.textContent = t('正在下载更新包：{0}', src + dl + tot + ' (' + pct + '%)' + spd + eta);
          }
        } else if (st.state === 'verifying') {
          if (ptxt) ptxt.textContent = t('正在校验可执行文件与 SHA-256...');
        } else if (st.state === 'applying') {
          if (ptxt) ptxt.textContent = t('正在原子替换可执行文件...');
        } else if (st.state === 'restarting' || st.state === 'updated') {
          clearInterval(poll);
          if (bar) bar.style.width = '100%';
          if (ptxt) ptxt.textContent = t('更新完成，服务正在重启，等待自动重连...');
          waitForServerBackOnline();
        } else if (st.state === 'error') {
          clearInterval(poll);
          if (ptxt) ptxt.textContent = t('更新失败：{0}', st.error || t('未知错误'));
          toast(st.error || '更新失败', true);
          if (applyBtn) applyBtn.disabled = false;
        }
      } catch (_) {
        // Server likely restarting
        clearInterval(poll);
        if (ptxt) ptxt.textContent = t('服务重启中，正在等待重新上线...');
        waitForServerBackOnline();
      }
    }, 500);
  } catch (err) {
    if (ptxt) ptxt.textContent = err.message || t('启动热更新失败');
    toast(err.message || '启动热更新失败', true);
    if (applyBtn) applyBtn.disabled = false;
  }
}

function confirmRestartServer() {
  openConfirm('重启 LocalMCP 服务', '服务将优雅关闭并自动拉起新进程（约 1-2 秒），修改过的端口或配置将生效。', async () => {
    try {
      await api('/api/ui/admin/restart', { method: 'POST' });
      toast('服务正在重启，请稍候...');
      waitForServerBackOnline();
    } catch (err) {
      toast(err.message || '触发重启失败', true);
    }
  });
}

let adminPresenceES = null;
function connectAdminPresence() {
  if (state.clientStopped || adminPresenceES || typeof EventSource === 'undefined') return;
  try {
    const es = new EventSource('/api/ui/admin/presence');
    adminPresenceES = es;
    es.onerror = () => {
      if (state.clientStopped) closeAdminPresence();
    };
  } catch (_) {}
}
function closeAdminPresence() {
  if (!adminPresenceES) return;
  try { adminPresenceES.close(); } catch (_) {}
  adminPresenceES = null;
}
window.addEventListener('pagehide', closeAdminPresence);
window.addEventListener('beforeunload', closeAdminPresence);

function markClientStopped() {
  state.clientStopped = true;
  closeAdminPresence();
  clearInterval(state.autoTimer);
  clearTimeout(state.slowTimer);
  const pill = document.getElementById('serverStatusPill');
  const pillText = document.getElementById('serverStatusText');
  if (pill) pill.classList.add('offline');
  if (pillText) pillText.textContent = t('已关闭');
  const btn = document.getElementById('topShutdownBtn');
  const btnText = document.getElementById('topShutdownText');
  if (btn) btn.disabled = true;
  if (btnText) btnText.textContent = t('已关闭');
  const sideDot = document.getElementById('sideStatusDot');
  const sideText = document.getElementById('sideStatusText');
  if (sideDot) sideDot.className = 'side-status-dot err';
  if (sideText) sideText.textContent = t('服务已关闭');
  const banner = document.getElementById('shutdownBanner');
  if (banner) banner.classList.add('show');
}

function confirmShutdownClient() {
  if (state.clientStopped) return;
  openConfirm(
    '关闭 LocalMCP 客户端',
    '关闭后将立即停止本地 MCP 服务、断开公网隧道并退出客户端（图标消失且服务不可用）；重新打开应用图标即可恢复使用。',
    async () => {
      const btn = document.getElementById('topShutdownBtn');
      if (btn) btn.disabled = true;
      try {
        await api('/api/ui/admin/shutdown', { method: 'POST' });
        markClientStopped();
        toast('客户端已关闭，服务已停止');
        setTimeout(() => { try { window.close(); } catch (_) {} }, 500);
      } catch (err) {
        if (btn && !state.clientStopped) btn.disabled = false;
        toast(err.message || '关闭客户端失败', true);
      }
    },
    '确认关闭'
  );
}

function waitForServerBackOnline() {
  let tries = 0;
  const isLocalHost = location.hostname === '127.0.0.1' || location.hostname === 'localhost';
  const curPort = Number(location.port || (location.protocol === 'https:' ? 443 : 80));
  const targetPort = Number(state.data?.port || curPort);
  const movedOrigin = isLocalHost && targetPort > 0 && targetPort !== curPort
    ? location.protocol + '//' + location.hostname + ':' + targetPort
    : '';
  const timer = setInterval(async () => {
    tries++;
    if (tries > 40) { clearInterval(timer); return; }
    if (movedOrigin) {
      try {
        const r = await fetch(movedOrigin + '/health', { cache: 'no-store', mode: 'no-cors' });
        if (r.ok || r.type === 'opaque') {
          clearInterval(timer);
          toast(t('服务已在端口 {0} 重启上线，正在跳转', targetPort));
          setTimeout(() => { location.href = movedOrigin + location.pathname + (location.hash || ''); }, 400);
          return;
        }
      } catch (_) {}
    }
    try {
      const r = await fetch('/health', { cache: 'no-store' });
      if (r.ok) {
        clearInterval(timer);
        toast('服务已重启上线，正在刷新页面');
        setTimeout(() => location.reload(), 400);
      }
    } catch (_) {}
  }, 800);
}

function formatRuntimeLogLines(logs) {
  if (!Array.isArray(logs) || !logs.length) return '';
  return logs.map(l => (formatTime(l.time) || l.time || '') + ' [' + (l.level || 'INFO') + '] [' + (l.component || 'app') + '] ' + (l.message || '')).join('\n');
}

function renderLogs() {
  const rtPre = document.getElementById('runtimeLogsPre');
  if (rtPre) {
    const rawLogs = Array.isArray(state.data?.runtimeLogs) ? state.data.runtimeLogs : [];
    const rtQ = (document.getElementById('runtimeLogFilter')?.value || '').trim().toLowerCase();
    const filteredLogs = rtQ ? rawLogs.filter(l => {
      const hay = ((l.level || '') + ' ' + (l.component || '') + ' ' + (l.message || '')).toLowerCase();
      return hay.includes(rtQ);
    }) : rawLogs;
    if (!filteredLogs.length) {
      const msg = rtQ
        ? t('当前关键词没有匹配的诊断日志')
        : t('暂无运行日志（开启 Debug 模式可捕获完整隧道子进程日志）');
      rtPre.innerHTML = '<div class="log-line lv-dbg">' + esc(msg) + '</div>';
    } else {
      const nearBottom = (rtPre.scrollHeight - rtPre.scrollTop - rtPre.clientHeight) < 40;
      rtPre.innerHTML = filteredLogs.map(l => {
        const lvl = String(l.level || 'INFO').toUpperCase();
        const cls = (lvl === 'ERROR' || lvl === 'ERR' || lvl === 'FATAL') ? 'lv-err'
          : (lvl === 'WARN' || lvl === 'WARNING') ? 'lv-warn'
          : (lvl === 'DEBUG' || lvl === 'DBG') ? 'lv-dbg' : '';
        const line = (formatTime(l.time) || l.time || '') + ' [' + lvl + '] [' + (l.component || 'app') + '] ' + (l.message || '');
        return '<div class="log-line ' + cls + '">' + esc(line) + '</div>';
      }).join('');
      if (nearBottom || rtQ) rtPre.scrollTop = rtPre.scrollHeight;
    }
  }
  const events = (state.data?.recentEvents || []).slice().reverse();
  const okCount = events.filter(e => e.ok).length;
  const errCount = events.length - okCount;
  const tAll = document.getElementById('logTabAll');
  const tOk = document.getElementById('logTabOk');
  const tErr = document.getElementById('logTabErr');
  if (tAll) tAll.textContent = t('全部 ({0})', events.length);
  if (tOk) tOk.textContent = t('成功 ({0})', okCount);
  if (tErr) tErr.textContent = t('失败 ({0})', errCount);
  const q = (document.getElementById('logSearch').value || '').trim().toLowerCase();
  const filtered = events.filter(e => {
    if (state.logFilter === 'ok' && !e.ok) return false;
    if (state.logFilter === 'err' && e.ok) return false;
    if (q) {
      const hay = ((e.tool || '') + ' ' + (e.error || '')).toLowerCase();
      if (!hay.includes(q)) return false;
    }
    return true;
  });
  const tbody = document.getElementById('logsBody');
  if (!filtered.length) {
    tbody.innerHTML = '<tr><td colspan="4" class="empty">' + esc(t('暂无匹配的审计记录')) + '</td></tr>';
    return;
  }
  tbody.innerHTML = filtered.map(e =>
    '<tr' + (e.ok ? '' : ' class="log-err-row"') + '>' +
      '<td class="mono tnum" style="color:var(--text-3);font-size:12px">' + esc(formatTime(e.time)) + '</td>' +
      '<td><span class="tag ' + (e.ok ? 'ok' : 'err') + '">' + (e.ok ? 'OK' : 'ERR') + '</span></td>' +
      '<td><div class="mono" style="font-size:12.5px">' + esc(e.tool || '-') + '</div>' +
        (e.error ? '<div style="font-size:12px;color:var(--err);margin-top:2px">' + esc(e.error) + '</div>' : '') +
      '</td>' +
      '<td class="mono tnum" style="text-align:right;color:var(--text-2);font-size:12.5px">' + esc(e.durationMs ?? 0) + ' ms</td>' +
    '</tr>'
  ).join('');
}

async function loadAll(showToast) {
  if (state.clientStopped) return;
  try {
    const data = await api('/api/ui/admin/state');
    if (!data) return;
    connectAdminPresence();
    state.data = data;
    state.uptimeBase = Number(data.uptimeSeconds || 0);
    state.uptimeFetchedAt = Date.now();
    renderOverview();
    renderTunnel();
    renderPermissions();
    renderRoots();
    renderSkills();
    renderSettings();
    renderLogs();
    renderMasking();
    updateFileSharesFromState(data.fileShares);
    updateMcpNavBadge(data.upstreamMcp);
    loadMcpServers();
    if (data.slowReady === false && state.slowRetries < 3) {
      state.slowRetries++;
      clearTimeout(state.slowTimer);
      state.slowTimer = setTimeout(() => loadAll(false), 1200);
    } else if (data.slowReady) {
      state.slowRetries = 0;
    }
    if (showToast) toast('已刷新状态');
  } catch (err) {
    toast(err.message || '加载失败', true);
  }
}

async function togglePerm(key, val) {
  if (!state.data) return;
  const prev = !!state.data.permissions[key];
  state.data.permissions[key] = val;
  renderPermissions();
  renderOverview();
  try {
    await api('/api/ui/admin/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ permissions: { [key]: val } })
    });
    toast(val ? '权限已开启' : '权限已关闭');
  } catch (err) {
    state.data.permissions[key] = prev;
    renderPermissions();
    renderOverview();
    toast(err.message || '更新失败', true);
  }
}

async function toggleContinuity(key, val) {
  if (!state.data) return;
  const prev = state.data[key] !== false;
  state.data[key] = val;
  renderPermissions();
  try {
    await api('/api/ui/admin/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ [key]: val })
    });
    toast(val ? '开关已开启' : '开关已关闭');
  } catch (err) {
    state.data[key] = prev;
    renderPermissions();
    toast(err.message || '更新失败', true);
  }
}

async function applyPreset(mode) {
  const next = permPresets[mode]?.flags;
  if (!next) return;
  try {
    await api('/api/ui/admin/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ permissions: next })
    });
    await loadAll(false);
    toast(t('已切换为「{0}」', t(permPresets[mode].label)));
  } catch (err) {
    toast(err.message || '切换失败', true);
  }
}

document.getElementById('addRootForm').addEventListener('submit', async (e) => {
  e.preventDefault();
  const input = document.getElementById('newRoot');
  const raw = input.value.trim();
  if (!raw || !state.data) return;
  const parts = raw.split(/[;\r\n]+/).map(s => s.trim()).filter(Boolean);
  if (!parts.length) return;
  const cur = state.data.allowedRoots || [];
  const createMissingDirs = !!document.getElementById('createRootDirCheck')?.checked;
  try {
    await api('/api/ui/admin/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ allowedRoots: [...cur, ...parts], createMissingDirs })
    });
    input.value = '';
    await loadAll(false);
    toast(parts.length > 1 ? t('已添加 {0} 个授权目录', parts.length) : '已添加授权目录');
  } catch (err) {
    toast(err.message || '添加失败', true);
  }
});

function copyRoot(idx, btnEl) {
  const roots = state.data?.allowedRoots || [];
  if (idx >= 0 && idx < roots.length) copyText(roots[idx], '已复制路径', btnEl);
}

async function openRootInOS(idx) {
  const roots = state.data?.allowedRoots || [];
  if (idx < 0 || idx >= roots.length) return;
  try {
    await api('/api/ui/admin/open-path', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path: roots[idx] })
    });
  } catch (err) {
    toast(err.message || '打开目录失败', true);
  }
}

async function createMissingRoot(idx) {
  const roots = state.data?.allowedRoots || [];
  if (idx < 0 || idx >= roots.length) return;
  try {
    await api('/api/ui/admin/mkdir', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path: roots[idx] })
    });
    await loadAll(false);
    toast(t('已创建文件夹 {0}', roots[idx]));
  } catch (err) {
    toast(err.message || '创建失败', true);
  }
}

function openConfirm(title, desc, onConfirm, confirmLabel) {
  document.getElementById('modalTitle').textContent = t(title || '确认操作');
  document.getElementById('modalDesc').textContent = t(desc || '');
  const btn = document.getElementById('modalConfirmBtn');
  btn.textContent = t(confirmLabel || '确认');
  btn.onclick = async () => {
    closeModal();
    if (typeof onConfirm === 'function') await onConfirm();
  };
  document.getElementById('confirmModal').classList.add('open');
}

function confirmClearAllRoots() {
  const count = (state.data?.allowedRoots || []).length;
  if (!count) return;
  openConfirm(
    '清空所有授权目录？',
    t('将移除当前全部 {0} 个授权目录（不会删除磁盘文件）。清空后外部客户端将无法读写本地文件，直到您重新添加目录或点击「一键加入本机所有盘」。', count),
    clearAllRoots,
    '确认清空'
  );
}

const dirPicker = { path: '', parent: '', home: '', cwd: '', entries: [] };

async function openDirPicker() {
  document.getElementById('dirFilterInput').value = '';
  document.getElementById('dirNewFolderInput').value = '';
  document.getElementById('dirPickerModal').classList.add('open');
  await browseDir(dirPicker.path || '');
}

function closeDirPicker() {
  document.getElementById('dirPickerModal').classList.remove('open');
}

async function browseDir(targetPath) {
  const listEl = document.getElementById('dirPickerList');
  listEl.innerHTML = '<div class="empty" style="padding:24px"><span class="spin"></span> ' + esc(t('正在读取目录...')) + '</div>';
  try {
    const res = await api('/api/ui/admin/browse-dirs?path=' + encodeURIComponent(targetPath || ''));
    if (!res) return;
    dirPicker.path = res.path || '';
    dirPicker.parent = res.parent || '';
    dirPicker.home = res.home || '';
    dirPicker.cwd = res.cwd || '';
    dirPicker.entries = res.entries || [];
    document.getElementById('dirCurrentPath').textContent = dirPicker.path || t('本机全部磁盘');
    document.getElementById('dirUpBtn').disabled = !dirPicker.path;
    document.getElementById('dirHomeBtn').disabled = !dirPicker.home;
    document.getElementById('dirMkdirBtn').disabled = !dirPicker.path;
    document.getElementById('dirNewFolderInput').disabled = !dirPicker.path;
    document.getElementById('dirSelectCurBtn').disabled = !dirPicker.path;
    document.getElementById('dirFilterInput').value = '';
    renderDirPickerList();
  } catch (err) {
    listEl.innerHTML = '<div class="empty" style="padding:24px;color:var(--err)">' + esc(err.message || t('读取失败')) + '</div>';
  }
}

function renderDirPickerList() {
  const listEl = document.getElementById('dirPickerList');
  const q = (document.getElementById('dirFilterInput').value || '').trim().toLowerCase();
  const filtered = dirPicker.entries.filter(e => !q || String(e.name || '').toLowerCase().includes(q));
  if (!filtered.length) {
    listEl.innerHTML = '<div class="empty" style="padding:24px">' + esc(q ? t('没有匹配的文件夹') : t('该目录下没有子文件夹（可直接点击下方「授权当前目录」）')) + '</div>';
    return;
  }
  const allowedSet = new Set((state.data?.allowedRoots || []).map(x => String(x).toLowerCase()));
  listEl.innerHTML = filtered.map((e, idx) => {
    const isAdded = allowedSet.has(String(e.path).toLowerCase());
    const realIdx = dirPicker.entries.indexOf(e);
    return '<div class="dir-row" onclick="browseDir(dirPicker.entries[' + realIdx + '].path)">' +
      '<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" style="flex:none;color:' + (e.kind === 'drive' ? 'var(--focus)' : 'var(--text-3)') + '"><path d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"/></svg>' +
      '<span class="dir-name mono">' + esc(e.name) + '</span>' +
      (isAdded ? '<span class="tag ok">' + esc(t('已授权')) + '</span>' : '') +
      '<button type="button" class="btn sm" onclick="event.stopPropagation();authorizePathDirectly(dirPicker.entries[' + realIdx + '].path)">' + esc(isAdded ? t('已加入') : t('+ 授权')) + '</button>' +
    '</div>';
  }).join('');
}

async function mkdirInPicker() {
  if (!dirPicker.path) { toast('请先进入一个磁盘或目录', true); return; }
  const inp = document.getElementById('dirNewFolderInput');
  const name = inp.value.trim();
  if (!name) { toast('请输入新文件夹名称', true); inp.focus(); return; }
  const sep = dirPicker.path.includes('\\') ? '\\' : '/';
  const full = dirPicker.path.endsWith(sep) ? (dirPicker.path + name) : (dirPicker.path + sep + name);
  try {
    const res = await api('/api/ui/admin/mkdir', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path: full })
    });
    inp.value = '';
    toast(t('已新建文件夹 {0}', name));
    await browseDir(res.path || full);
  } catch (err) {
    toast(err.message || '新建失败', true);
  }
}

async function authorizePathDirectly(targetPath) {
  if (!targetPath || !state.data) return;
  const cur = state.data.allowedRoots || [];
  if (cur.some(x => x.toLowerCase() === targetPath.toLowerCase())) {
    toast('该目录已在白名单中');
    return;
  }
  try {
    await api('/api/ui/admin/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ allowedRoots: [...cur, targetPath] })
    });
    await loadAll(false);
    renderDirPickerList();
    toast(t('已授权 {0}', targetPath));
  } catch (err) {
    toast(err.message || '授权失败', true);
  }
}

async function selectPickedDir() {
  if (!dirPicker.path) return;
  await authorizePathDirectly(dirPicker.path);
  closeDirPicker();
}

document.getElementById('dirPickerModal').addEventListener('click', (e) => {
  if (e.target.id === 'dirPickerModal') closeDirPicker();
});

async function removeRoot(idx) {
  const cur = (state.data?.allowedRoots || []).slice();
  if (idx < 0 || idx >= cur.length) return;
  cur.splice(idx, 1);
  try {
    await api('/api/ui/admin/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ allowedRoots: cur })
    });
    await loadAll(false);
    toast('已移除授权目录');
  } catch (err) {
    toast(err.message || '移除失败', true);
  }
}

async function clearAllRoots() {
  try {
    await api('/api/ui/admin/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ allowedRoots: [] })
    });
    await loadAll(false);
    toast('已清空所有授权目录');
  } catch (err) {
    toast(err.message || '清空失败', true);
  }
}

async function addAllLocalDrives() {
  const cur = (state.data?.allowedRoots || []).slice();
  const drives = state.data?.localDrives || [];
  if (!drives.length) { toast('未检测到本机磁盘', true); return; }
  const next = [...cur, ...drives];
  try {
    await api('/api/ui/admin/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ allowedRoots: next })
    });
    await loadAll(false);
    toast('已加入本机所有磁盘');
  } catch (err) {
    toast(err.message || '添加失败', true);
  }
}

async function addSingleDrive(idx) {
  const drives = state.data?.localDrives || [];
  if (idx < 0 || idx >= drives.length) return;
  const cur = (state.data?.allowedRoots || []).slice();
  try {
    await api('/api/ui/admin/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ allowedRoots: [...cur, drives[idx]] })
    });
    await loadAll(false);
    toast(t('已加入 {0}', drives[idx]));
  } catch (err) {
    toast(err.message || '添加失败', true);
  }
}

document.getElementById('secretKeyForm').addEventListener('submit', async (e) => {
  e.preventDefault();
  const input = document.getElementById('secretKeyInput');
  const val = input.value.trim();
  if (!val) { toast('请输入自定义连接鉴权密钥', true); return; }
  if (/\s/.test(val)) { toast('密钥不能包含空白字符', true); return; }
  try {
    await api('/api/ui/admin/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ secretKey: val })
    });
    input.value = '';
    await loadAll(false);
    toast('已保存自定义连接鉴权密钥');
  } catch (err) {
    toast(err.message || '保存失败', true);
  }
});

async function rotateRandomSecret() {
  try {
    await api('/api/ui/admin/rotate-key', { method: 'POST' });
    await loadAll(false);
    toast('已随机生成新 Secret Key');
  } catch (err) {
    toast(err.message || '生成失败', true);
  }
}

document.getElementById('serverNameForm').addEventListener('submit', async (e) => {
  e.preventDefault();
  const val = document.getElementById('serverNameInput').value.trim();
  if (!val) return;
  try {
    await api('/api/ui/admin/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ serverName: val })
    });
    await loadAll(false);
    toast('已保存节点名称');
  } catch (err) {
    toast(err.message || '保存失败', true);
  }
});

async function toggleAutoOpen() {
  if (!state.data) return;
  const next = state.data.autoOpenBrowser === false;
  try {
    await api('/api/ui/admin/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ autoOpenBrowser: next })
    });
    await loadAll(false);
    toast(next ? '已开启启动自动打开浏览器' : '已关闭启动自动打开浏览器');
  } catch (err) {
    toast(err.message || '保存失败', true);
  }
}

async function toggleHideWindow() {
  if (!state.data) return;
  const next = !state.data.hideWindow;
  try {
    await api('/api/ui/admin/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ hideWindow: next })
    });
    await loadAll(false);
    toast(next ? '已隐藏运行窗口并保存设置' : '已显示运行窗口并保存设置');
  } catch (err) {
    toast(err.message || '保存失败', true);
  }
}

async function toggleHideTaskWindows() {
  if (!state.data) return;
  const next = state.data.hideTaskWindows === false;
  try {
    await api('/api/ui/admin/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ hideTaskWindows: next })
    });
    await loadAll(false);
    toast(next ? '已开启隐藏任务过程中的窗口' : '已关闭隐藏任务过程中的窗口');
  } catch (err) {
    toast(err.message || '保存失败', true);
  }
}

async function toggleDebugMode() {
  if (!state.data) return;
  const next = !state.data.debugMode;
  try {
    await api('/api/ui/admin/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ debugMode: next })
    });
    await loadAll(false);
    toast(next ? '已开启 Debug 调试日志模式' : '已关闭 Debug 调试日志模式');
  } catch (err) {
    toast(err.message || '保存失败', true);
  }
}

async function toggleRelaxToolAnnotations() {
  if (!state.data) return;
  const next = !state.data.relaxToolAnnotations;
  try {
    await api('/api/ui/admin/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ relaxToolAnnotations: next })
    });
    await loadAll(false);
    toast(next ? '已开启可信客户端注解放宽并保存到 .env' : '已恢复标准工具注解提示');
  } catch (err) {
    toast(err.message || '保存失败', true);
  }
}

function copyRuntimeLogs(btn) {
  const text = formatRuntimeLogLines(state.data?.runtimeLogs || []);
  if (!text) {
    toast('暂无可复制的运行日志', true);
    return;
  }
  copyText(text, '已复制脱敏运行日志', btn);
}

async function clearRuntimeLogs() {
  try {
    await api('/api/ui/admin/logs/clear', { method: 'POST' });
    await loadAll(false);
    toast('已清空运行日志');
  } catch (err) {
    toast(err.message || '清空失败', true);
  }
}

document.getElementById('portForm').addEventListener('submit', async (e) => {
  e.preventDefault();
  const port = Number(document.getElementById('portInput').value);
  if (!Number.isInteger(port) || port < 1 || port > 65535) {
    toast('请输入 1 - 65535 之间的端口号', true);
    return;
  }
  try {
    await api('/api/ui/admin/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ port })
    });
    await loadAll(false);
    const hint = document.getElementById('portRestartHint');
    if (hint) hint.style.display = '';
    toast(t('已保存监听端口 {0}（重启后生效）', port));
  } catch (err) {
    toast(err.message || '保存端口失败', true);
  }
});

document.getElementById('pinForm').addEventListener('submit', async (e) => {
  e.preventDefault();
  const input = document.getElementById('pinInput');
  const val = input.value.trim();
  try {
    await api('/api/ui/admin/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ controlPin: val })
    });
    input.value = '';
    await loadAll(false);
    toast(val ? '已更新 Control PIN' : '已清除 Control PIN');
  } catch (err) {
    toast(err.message || '更新失败', true);
  }
});

async function reloadCfg() {
  try {
    await api('/api/ui/admin/reload', { method: 'POST' });
    await loadAll(false);
    toast('配置已热重载');
  } catch (err) {
    toast(err.message || '重载失败', true);
  }
}

function toggleReveal() {
  state.revealed = !state.revealed;
  const eyeOpen = '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M2 12s3-7 10-7 10 7 10 7-3 7-10 7-10-7-10-7Z"/><circle cx="12" cy="12" r="3"/></svg>';
  const eyeOff = '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M9.88 9.88a3 3 0 1 0 4.24 4.24"/><path d="M10.73 5.08A10.43 10.43 0 0 1 12 5c7 0 10 7 10 7a13.16 13.16 0 0 1-1.67 2.68"/><path d="M6.61 6.61A13.526 13.526 0 0 0 2 12s3 7 10 7a9.74 9.74 0 0 0 5.39-1.61"/><line x1="2" x2="22" y1="2" y2="22"/></svg>';
  document.querySelectorAll('.reveal-eye-btn').forEach(btn => {
    btn.setAttribute('aria-pressed', state.revealed ? 'true' : 'false');
    btn.title = state.revealed ? t('隐藏密钥') : t('显示密钥');
    btn.innerHTML = state.revealed ? eyeOff : eyeOpen;
  });
  renderOverview();
  renderSettings();
}

function copyText(text, okMsg, btnEl) {
  if (!text) return;
  const done = () => {
    toast(okMsg || '已复制');
    if (btnEl && btnEl.tagName === 'BUTTON') {
      if (!btnEl.dataset.origText) btnEl.dataset.origText = btnEl.textContent;
      btnEl.classList.add('copied');
      btnEl.textContent = t('已复制');
      clearTimeout(btnEl._copyTimer);
      btnEl._copyTimer = setTimeout(() => {
        btnEl.classList.remove('copied');
        btnEl.textContent = btnEl.dataset.origText || btnEl.textContent;
      }, 1500);
    }
  };
  if (navigator.clipboard && navigator.clipboard.writeText) {
    navigator.clipboard.writeText(text).then(done).catch(() => toast('复制失败，请手动选择', true));
    return;
  }
  const ta = document.createElement('textarea');
  ta.value = text;
  ta.style.position = 'fixed';
  ta.style.opacity = '0';
  document.body.appendChild(ta);
  ta.select();
  const ok = document.execCommand && document.execCommand('copy');
  document.body.removeChild(ta);
  if (ok) done();
  else toast('复制失败，请手动选择', true);
}

function copyMcpUrl(btnEl) {
  if (!state.data?.mcpUrl) return;
  copyText(state.data.mcpUrl, '已复制完整 MCP 连接地址', btnEl);
}

function copySnippet(btnEl) {
  const prev = state.revealed;
  state.revealed = true;
  const code = buildSnippet(state.snippet);
  state.revealed = prev;
  copyText(code, '已复制配置代码（含完整密钥）', btnEl);
}

function openSecretModal() {
  const inp = document.getElementById('modalSecretInput');
  if (inp) inp.value = '';
  document.getElementById('secretModal').classList.add('open');
  setTimeout(() => inp?.focus(), 40);
}

function closeSecretModal() {
  document.getElementById('secretModal').classList.remove('open');
}

async function submitSecretModal(randomMode) {
  const inp = document.getElementById('modalSecretInput');
  const val = (inp?.value || '').trim();
  if (!randomMode) {
    if (!val) { toast('请输入自定义密钥，或点击「随机生成」', true); return; }
    if (/\s/.test(val)) { toast('密钥不能包含空白字符', true); return; }
  }
  closeSecretModal();
  try {
    if (randomMode) {
      await api('/api/ui/admin/rotate-key', { method: 'POST' });
      toast('已随机生成新 Secret Key');
    } else {
      await api('/api/ui/admin/rotate-key', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ secretKey: val })
      });
      toast('已保存自定义连接鉴权密钥');
    }
    await loadAll(false);
  } catch (err) {
    toast(err.message || '更新密钥失败', true);
  }
}

document.getElementById('secretModal').addEventListener('click', (e) => {
  if (e.target.id === 'secretModal') closeSecretModal();
});
document.getElementById('modalSecretInput').addEventListener('keydown', (e) => {
  if (e.key === 'Enter') { e.preventDefault(); submitSecretModal(false); }
});
document.getElementById('dirNewFolderInput').addEventListener('keydown', (e) => {
  if (e.key === 'Enter') { e.preventDefault(); mkdirInPicker(); }
});

function closeModal() {
  document.getElementById('confirmModal').classList.remove('open');
  closeSecretModal();
  closeDirPicker();
  closeMcpModal();
  closeMcpImportModal();
  closeMcpDiscoverModal();
  closeSkillPreviewModal();
  closeCmdk();
}

/* ===== File Transfer & Temporary Share Links ===== */
const fileState = { loaded: false, path: '', parent: '', entries: [], shares: [], crumbPaths: [] };

function renderFileBreadcrumbs(curPath) {
  const el = document.getElementById('fileBreadcrumbs');
  if (!el) return;
  fileState.crumbPaths = [''];
  if (!curPath) {
    el.innerHTML = '<button type="button" class="crumb current" onclick="loadFileDir(\'\')">' + esc(t('已授权根目录')) + '</button>';
    return;
  }
  const isWin = /^[A-Za-z]:/.test(curPath) || curPath.includes('\\');
  const sep = isWin ? '\\' : '/';
  const rawParts = curPath.split(/[\\/]+/).filter(Boolean);
  const segs = [];
  if (isWin && rawParts.length && /^[A-Za-z]:$/.test(rawParts[0])) {
    let acc = rawParts[0] + '\\';
    segs.push({ label: rawParts[0] + '\\', path: acc });
    for (let i = 1; i < rawParts.length; i++) {
      acc = acc.endsWith('\\') ? (acc + rawParts[i]) : (acc + '\\' + rawParts[i]);
      segs.push({ label: rawParts[i], path: acc });
    }
  } else {
    let acc = curPath.startsWith('/') ? '' : '';
    for (let i = 0; i < rawParts.length; i++) {
      acc = (acc ? acc + sep : (curPath.startsWith('/') ? '/' : '')) + rawParts[i];
      segs.push({ label: rawParts[i], path: acc });
    }
  }
  let html = '<button type="button" class="crumb" onclick="loadFileDir(\'\')">' + esc(t('已授权根目录')) + '</button>';
  segs.forEach((seg, idx) => {
    const cIdx = fileState.crumbPaths.length;
    fileState.crumbPaths.push(seg.path);
    const isLast = idx === segs.length - 1;
    html += '<span class="crumb-sep">/</span>';
    html += isLast
      ? '<span class="crumb current">' + esc(seg.label) + '</span>'
      : '<button type="button" class="crumb" onclick="loadFileDirByCrumb(' + cIdx + ')">' + esc(seg.label) + '</button>';
  });
  el.innerHTML = html;
}

function loadFileDirByCrumb(idx) {
  const p = fileState.crumbPaths[idx];
  if (typeof p === 'string') loadFileDir(p);
}

function formatBytes(n) {
  const v = Number(n || 0);
  if (v < 1024) return v + ' B';
  if (v < 1048576) return (v / 1024).toFixed(1) + ' KB';
  if (v < 1073741824) return (v / 1048576).toFixed(1) + ' MB';
  return (v / 1073741824).toFixed(2) + ' GB';
}

function updateFileSharesFromState(shares) {
  fileState.shares = Array.isArray(shares) ? shares : [];
  const badge = document.getElementById('navFilesCount');
  if (badge) badge.textContent = String(fileState.shares.length);
  renderFileShares();
}

async function loadFileDir(targetPath) {
  const listEl = document.getElementById('fileBrowserList');
  if (listEl) listEl.innerHTML = '<div class="empty" style="padding:20px"><span class="spin"></span> ' + esc(t('正在加载目录...')) + '</div>';
  try {
    const res = await api('/api/ui/admin/files/list?path=' + encodeURIComponent(targetPath || ''));
    if (!res) return;
    fileState.loaded = true;
    fileState.path = res.path || '';
    fileState.parent = res.parent || '';
    fileState.entries = Array.isArray(res.entries) ? res.entries : [];
    document.getElementById('fileCurrentPath').textContent = fileState.path || t('已授权根目录');
    renderFileBreadcrumbs(fileState.path);
    document.getElementById('fileUpBtn').disabled = !fileState.path;
    const dz = document.getElementById('fileDropzone');
    const dzTitle = document.getElementById('fileDropzoneTitle');
    const dzDesc = document.getElementById('fileDropzoneDesc');
    if (fileState.path) {
      document.getElementById('fileUploadTargetLabel').textContent = t('目标目录：{0}', fileState.path);
      if (dz) dz.classList.remove('disabled');
      if (dzTitle) dzTitle.textContent = t('点击选择文件，或将文件拖拽到此处上传');
      if (dzDesc) dzDesc.textContent = t('文件将保存到上方当前目录（单次最大 256 MB，需开启文件写入权限）');
    } else {
      document.getElementById('fileUploadTargetLabel').textContent = t('请先在上方进入目标目录');
      if (dz) dz.classList.add('disabled');
      if (dzTitle) dzTitle.textContent = t('请先在上方点击进入目标文件夹');
      if (dzDesc) dzDesc.textContent = t('进入具体目录后即可点击或拖拽上传（单次最大 256 MB，需开启文件写入权限）');
    }
    const filterEl = document.getElementById('fileFilterInput');
    if (filterEl) filterEl.value = '';
    renderFileEntries();
  } catch (err) {
    if (listEl) listEl.innerHTML = '<div class="empty" style="padding:20px;color:var(--err)">' + esc(err.message || t('读取失败')) + '</div>';
  }
}

function renderFileEntries() {
  const listEl = document.getElementById('fileBrowserList');
  if (!listEl) return;
  const q = (document.getElementById('fileFilterInput')?.value || '').trim().toLowerCase();
  const rows = fileState.entries.map((e, idx) => ({ e, idx })).filter(({ e }) => !q || String(e.name || '').toLowerCase().includes(q));
  if (!rows.length) {
    listEl.innerHTML = '<div class="empty" style="padding:20px">' + esc(q ? t('没有匹配的文件') : t('当前目录为空')) + '</div>';
    return;
  }
  listEl.innerHTML = rows.map(({ e, idx }) => {
    if (e.isDir) {
      return '<div class="file-row" style="cursor:pointer" onclick="openFileDirByIdx(' + idx + ')">' +
        '<div class="file-main">' +
          '<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" style="flex:none;color:var(--focus)"><path d="M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"/></svg>' +
          '<span class="file-name mono">' + esc(e.name) + '</span>' +
        '</div>' +
        '<span class="file-meta">' + esc(t('目录 →')) + '</span>' +
      '</div>';
    }
    return '<div class="file-row">' +
      '<div class="file-main">' +
        '<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" style="flex:none;color:var(--text-3)"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><path d="M14 2v6h6"/></svg>' +
        '<span class="file-name mono" title="' + esc(e.path) + '">' + esc(e.name) + '</span>' +
      '</div>' +
      '<span class="file-meta mono tnum">' + formatBytes(e.size) + '</span>' +
      '<div class="btn-group" style="flex:none">' +
        '<button type="button" class="btn sm" onclick="downloadFileByIdx(' + idx + ')">' + esc(t('下载')) + '</button>' +
        '<button type="button" class="btn sm primary" onclick="shareFileByIdx(' + idx + ', this)">' + esc(t('生成链接')) + '</button>' +
      '</div>' +
    '</div>';
  }).join('');
}

function openFileDirByIdx(idx) {
  const e = fileState.entries[idx];
  if (e && e.isDir) loadFileDir(e.path);
}

function downloadFileByIdx(idx) {
  const e = fileState.entries[idx];
  if (!e || e.isDir) return;
  window.open('/api/ui/admin/files/download?path=' + encodeURIComponent(e.path), '_blank');
}

async function shareFileByIdx(idx, btnEl) {
  const e = fileState.entries[idx];
  if (!e || e.isDir) return;
  const ttl = Number(document.getElementById('fileShareTtl')?.value || 30);
  try {
    const res = await api('/api/ui/admin/files/share', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ path: e.path, ttlMinutes: ttl, maxDownloads: 0 })
    });
    if (res && res.shares) updateFileSharesFromState(res.shares);
    const url = res?.share?.url || '';
    if (url) copyText(url, '已生成并复制临时下载链接', btnEl);
    else toast('已生成临时下载链接');
  } catch (err) {
    toast(err.message || '生成链接失败', true);
  }
}

async function loadFileShares() {
  try {
    const res = await api('/api/ui/admin/files/shares');
    if (res) updateFileSharesFromState(res.shares || []);
  } catch (_) {}
}

function renderFileShares() {
  const el = document.getElementById('fileSharesList');
  const lbl = document.getElementById('fileSharesCountLabel');
  const list = fileState.shares || [];
  if (lbl) lbl.textContent = t('{0} 个有效链接', list.length);
  if (!el) return;
  if (!list.length) {
    el.innerHTML = '<div class="empty" style="padding:20px">' + esc(t('暂无有效临时下载链接。在上方文件列表中点击「生成链接」创建。')) + '</div>';
    return;
  }
  el.innerHTML = list.map((s, idx) =>
    '<div class="row">' +
      '<div style="min-width:0;flex:1">' +
        '<div class="row-title">' +
          '<span class="mono">' + esc(s.fileName) + '</span>' +
          '<span class="tag tnum">' + formatBytes(s.size) + '</span>' +
          '<span class="tag tnum">' + esc(t('已下载 {0}', (s.downloads || 0) + (s.maxDownloads ? ('/' + s.maxDownloads) : ''))) + '</span>' +
        '</div>' +
        '<div class="row-desc mono" style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap" title="' + esc(s.url) + '">' + esc(s.url) + '</div>' +
        '<div style="font-size:11.5px;color:var(--text-3);margin-top:2px">' + esc(t('到期：{0}', formatExpiry(s.expiresAt))) + '</div>' +
      '</div>' +
      '<div class="btn-group" style="flex:none">' +
        '<button type="button" class="btn sm primary" onclick="copyShareUrlByIdx(' + idx + ', this)">' + esc(t('复制链接')) + '</button>' +
        '<a class="btn sm" href="' + esc(s.url) + '" target="_blank" rel="noopener">' + esc(t('下载')) + '</a>' +
        '<button type="button" class="btn sm danger" onclick="revokeFileShareByIdx(' + idx + ')">' + esc(t('撤销')) + '</button>' +
      '</div>' +
    '</div>'
  ).join('');
}

function copyShareUrlByIdx(idx, btnEl) {
  const s = fileState.shares[idx];
  if (s && s.url) copyText(s.url, '已复制临时下载链接', btnEl);
}

async function revokeFileShareByIdx(idx) {
  const s = fileState.shares[idx];
  if (!s) return;
  try {
    const res = await api('/api/ui/admin/files/revoke', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ token: s.token })
    });
    if (res && res.shares) updateFileSharesFromState(res.shares);
    toast('已撤销分享链接');
  } catch (err) {
    toast(err.message || '撤销失败', true);
  }
}

async function handleFileUploadSelection(fileList) {
  if (!fileList || !fileList.length) return;
  const targetDir = fileState.path || '';
  if (!targetDir) { toast('请先在上方点击进入一个目标文件夹', true); return; }
  const statusEl = document.getElementById('fileUploadStatus');
  if (statusEl) {
    statusEl.style.display = '';
    statusEl.innerHTML = '<span class="spin"></span> ' + esc(t('正在上传 {0} 个文件至', fileList.length)) + ' <span class="mono">' + esc(targetDir) + '</span>...';
  }
  const fd = new FormData();
  fd.append('dir', targetDir);
  for (let i = 0; i < fileList.length; i++) fd.append('file', fileList[i]);
  try {
    const res = await api('/api/ui/admin/files/upload', { method: 'POST', body: fd });
    const n = (res?.uploaded || []).length;
    if (statusEl) statusEl.textContent = t('上传成功：{0} 个文件已保存至 {1}', n, res?.dir || targetDir);
    toast(t('成功上传 {0} 个文件', n));
    document.getElementById('fileUploadInput').value = '';
    loadFileDir(res?.dir || targetDir);
  } catch (err) {
    if (statusEl) statusEl.textContent = t('上传失败：{0}', err.message || t('未知错误'));
    toast(err.message || '上传失败', true);
  }
}

(function initFileDropzone() {
  const dz = document.getElementById('fileDropzone');
  if (!dz) return;
  ['dragenter', 'dragover'].forEach(ev => dz.addEventListener(ev, e => {
    e.preventDefault();
    if (fileState.path) dz.classList.add('dragover');
  }));
  ['dragleave', 'drop'].forEach(ev => dz.addEventListener(ev, e => { e.preventDefault(); dz.classList.remove('dragover'); }));
  dz.addEventListener('drop', e => {
    if (!fileState.path) { toast('请先在上方点击进入一个目标文件夹', true); return; }
    const files = e.dataTransfer?.files;
    if (files && files.length) handleFileUploadSelection(files);
  });
})();

/* ===== External Local MCP Management ===== */
const mcpState = { servers: [], expanded: {}, errExpanded: {}, toolQuery: {}, discovered: [], filter: 'all', pollTimer: null };

function updateMcpNavBadge(summary) {
  const el = document.getElementById('navMcpCount');
  if (!el || !summary) return;
  const total = Number(summary.total || 0);
  const conn = Number(summary.connected || 0);
  el.textContent = total > 0 ? (conn + '/' + total) : '0';
}

function scheduleMcpPoll() {
  if (mcpState.pollTimer) { clearTimeout(mcpState.pollTimer); mcpState.pollTimer = null; }
  const hasConnecting = (mcpState.servers || []).some(s => s.status === 'connecting');
  const hasOffline = (mcpState.servers || []).some(s => s.status === 'offline');
  if (hasConnecting) {
    mcpState.pollTimer = setTimeout(loadMcpServers, 1200);
  } else if (hasOffline) {
    mcpState.pollTimer = setTimeout(loadMcpServers, 5000);
  }
}

async function loadMcpServers() {
  try {
    const res = await api('/api/ui/admin/mcp');
    if (!res) return;
    mcpState.servers = Array.isArray(res.servers) ? res.servers : [];
    const pathEl = document.getElementById('mcpConfigPathLabel');
    if (pathEl && res.configPath) pathEl.textContent = res.configPath;
    updateMcpNavBadge(res.summary);
    renderMcpServers();
    scheduleMcpPoll();
  } catch (_) {}
}

function setMcpFilter(st) {
  mcpState.filter = st || 'all';
  document.querySelectorAll('#mcpStatusTabs .tab').forEach(t => t.classList.toggle('active', t.dataset.st === mcpState.filter));
  renderMcpServers();
}

function renderMcpServers() {
  const el = document.getElementById('mcpServerList');
  if (!el) return;
  const list = mcpState.servers || [];
  const toolbar = document.getElementById('mcpToolbar');
  if (toolbar) toolbar.style.display = list.length ? '' : 'none';

  const connCnt = list.filter(s => s.status === 'connected').length;
  const offlineCnt = list.filter(s => s.status === 'offline').length;
  const errCnt = list.filter(s => s.status === 'error').length;
  const offCnt = list.filter(s => s.status === 'disabled').length;
  const exposedTools = list.reduce((acc, s) => acc + (s.status === 'connected' ? Number(s.enabledToolCount || 0) : 0), 0);
  const mTot = document.getElementById('mcpMetricTotal');
  const mConn = document.getElementById('mcpMetricConn');
  const mTools = document.getElementById('mcpMetricTools');
  const mErr = document.getElementById('mcpMetricErr');
  if (mTot) mTot.textContent = String(list.length);
  if (mConn) mConn.textContent = String(connCnt);
  if (mTools) mTools.textContent = String(exposedTools);
  if (mErr) {
    mErr.textContent = String(errCnt);
    mErr.style.color = errCnt > 0 ? 'var(--err)' : '';
  }
  const tAll = document.getElementById('mcpTabAll');
  const tConn = document.getElementById('mcpTabConn');
  const tOffline = document.getElementById('mcpTabOffline');
  const tErr = document.getElementById('mcpTabErr');
  const tOff = document.getElementById('mcpTabOff');
  if (tAll) tAll.textContent = t('全部 ({0})', list.length);
  if (tConn) tConn.textContent = t('已连接 ({0})', connCnt);
  if (tOffline) {
    tOffline.textContent = t('待启动 ({0})', offlineCnt);
    tOffline.style.display = offlineCnt > 0 || mcpState.filter === 'offline' ? '' : 'none';
  }
  if (tErr) tErr.textContent = t('异常 ({0})', errCnt);
  if (tOff) tOff.textContent = t('已停用 ({0})', offCnt);
  const disErrBtn = document.getElementById('mcpDisableErrBtn');
  if (disErrBtn) disErrBtn.style.display = errCnt > 0 ? '' : 'none';
  const disAllBtn = document.getElementById('mcpDisableAllBtn');
  if (disAllBtn) disAllBtn.style.display = (list.length - offCnt) > 0 ? '' : 'none';

  if (!list.length) {
    mcpState.filteredNames = [];
    el.innerHTML = '<div class="empty">' + esc(t('尚未挂载外部 MCP 服务。可点击右上角「+ 添加 MCP」、「粘贴 JSON 导入」或「扫描本机客户端」一键接入。')) + '</div>';
    return;
  }

  const q = (document.getElementById('mcpSearch')?.value || '').trim().toLowerCase();
  const rows = list.map((item, idx) => ({ item, idx })).filter(({ item }) => {
    if (mcpState.filter !== 'all' && item.status !== mcpState.filter) return false;
    if (q) {
      const cfg = item.config || {};
      const hay = ((cfg.name || '') + ' ' + (cfg.command || '') + ' ' + (cfg.url || '') + ' ' + (cfg.args || []).join(' ')).toLowerCase();
      if (!hay.includes(q)) return false;
    }
    return true;
  });
  mcpState.filteredNames = rows.map(({ item }) => item.config?.name).filter(Boolean);

  if (!rows.length) {
    el.innerHTML = '<div class="empty" style="padding:20px">' + esc(t('当前筛选条件下暂无 MCP 服务')) + '</div>';
    return;
  }

  el.innerHTML = rows.map(({ item, idx }) => {
    const cfg = item.config || {};
    const name = cfg.name || '';
    const st = item.status || 'disabled';
    const stLabel = st === 'connected' ? t('已连接') : st === 'connecting' ? t('连接中...') : st === 'offline' ? t('待启动') : st === 'error' ? t('异常') : t('已停用');
    const stClass = st === 'connected' ? 'ok' : st === 'error' ? 'err' : st === 'connecting' ? 'warn' : '';
    const target = cfg.transport === 'stdio'
      ? (cfg.command + (cfg.args && cfg.args.length ? ' ' + cfg.args.join(' ') : ''))
      : (cfg.url || '');
    const tools = Array.isArray(item.tools) ? item.tools : [];
    const isExp = !!mcpState.expanded[name];
    const isErrExp = !!mcpState.errExpanded[name];

    let toolsHtml = '';
    if (isExp && tools.length > 0) {
      const tq = (mcpState.toolQuery[name] || '').trim().toLowerCase();
      const filteredTools = tools.map((tool, tIdx) => ({ tool, tIdx })).filter(({ tool }) =>
        !tq || String(tool.prefixedName || '').toLowerCase().includes(tq) || String(tool.description || '').toLowerCase().includes(tq)
      );
      toolsHtml = '<div style="margin-top:10px;padding:10px 12px;border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--bg)">' +
        '<div style="display:flex;align-items:center;justify-content:space-between;gap:8px;flex-wrap:wrap;margin-bottom:8px">' +
          '<input id="mcpToolSearch_' + idx + '" class="input" type="text" value="' + esc(mcpState.toolQuery[name] || '') + '" placeholder="' + esc(t('筛选工具名或描述...')) + '" oninput="setMcpToolQuery(' + idx + ',this.value)" style="height:28px;max-width:240px;font-size:12px" />' +
          '<div class="btn-group">' +
            '<button type="button" class="btn sm" style="height:26px;font-size:11.5px" onclick="setAllMcpTools(' + idx + ',true)">' + esc(t('全选')) + '</button>' +
            '<button type="button" class="btn sm" style="height:26px;font-size:11.5px" onclick="setAllMcpTools(' + idx + ',false)">' + esc(t('全不选')) + '</button>' +
          '</div>' +
        '</div>' +
        (filteredTools.length ? filteredTools.map(({ tool, tIdx }) =>
          '<label style="display:flex;align-items:flex-start;gap:8px;padding:5px 0;border-bottom:1px solid var(--border);cursor:pointer">' +
            '<input type="checkbox" ' + (tool.enabled ? 'checked' : '') + ' onchange="toggleMcpTool(' + idx + ',' + tIdx + ',this.checked)" style="margin-top:3px" />' +
            '<div style="min-width:0">' +
              '<div class="mono" style="font-size:12.5px">' + esc(tool.prefixedName) + '</div>' +
              (tool.description ? '<div style="font-size:12px;color:var(--text-3)">' + esc(tool.description) + '</div>' : '') +
            '</div>' +
          '</label>'
        ).join('') : '<div class="empty" style="padding:12px">' + esc(t('无匹配工具')) + '</div>') +
      '</div>';
    }

    const fullErr = (item.lastError || '') + (item.stderrTail && !String(item.lastError || '').includes(item.stderrTail) ? ('\n' + item.stderrTail) : '');
    let errHtml = '';
    if (st === 'offline') {
      errHtml = '<div style="margin-top:8px;padding:6px 10px;border-radius:var(--radius-sm);border:1px solid var(--border);background:var(--bg);color:var(--text-3);font-size:12px">' +
        esc(t('目标端口未监听，宿主应用启动后将自动连接')) +
      '</div>';
    } else if (st === 'error' && fullErr.trim()) {
      const firstLine = fullErr.trim().split(/\r?\n/)[0];
      const isCmdMissing = /not found|executable|找不到|no such file/i.test(fullErr);
      errHtml = '<div style="margin-top:8px;padding:7px 10px;border-radius:var(--radius-sm);border:1px solid var(--err-border);background:var(--err-bg);color:var(--err);font-size:12px">' +
        '<div style="display:flex;align-items:center;justify-content:space-between;gap:8px">' +
          '<span class="mono" style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap;flex:1;min-width:0">' + esc(firstLine) + '</span>' +
          '<div class="btn-group" style="flex:none">' +
            (isCmdMissing ? '<button type="button" class="btn sm" style="height:22px;padding:0 8px;font-size:11px" onclick="openMcpModal(' + idx + ')">' + esc(t('修改命令')) + '</button>' : '') +
            '<button type="button" class="btn sm" style="height:22px;padding:0 8px;font-size:11px" onclick="toggleMcpErr(' + idx + ')">' + esc(isErrExp ? t('收起') : t('详情')) + '</button>' +
          '</div>' +
        '</div>' +
        (isErrExp ? '<pre class="mono" style="margin:6px 0 0;white-space:pre-wrap;word-break:break-all;max-height:160px;overflow:auto">' + esc(fullErr.trim()) + '</pre>' : '') +
      '</div>';
    }

    return '<div class="mcp-card st-' + esc(st) + '">' +
      '<div class="row" style="padding:0;border:0">' +
        '<div style="min-width:0;flex:1">' +
          '<div class="row-title">' +
            '<span>' + esc(name) + '</span>' +
            '<span class="tag mono">' + esc(cfg.transport || 'stdio') + '</span>' +
            '<span class="tag ' + stClass + '">' + esc(stLabel) + '</span>' +
            (st === 'connected' ? '<span class="tag tnum">' + esc(t('{0}/{1} 工具', item.enabledToolCount || 0, item.toolCount || 0)) + '</span>' : '') +
          '</div>' +
          '<div class="row-desc mono" style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap" title="' + esc(target) + '">' + esc(target) + '</div>' +
        '</div>' +
        '<div class="btn-group" style="flex:none">' +
          (tools.length > 0 ? '<button type="button" class="btn sm" onclick="toggleMcpExpand(' + idx + ')">' + esc(isExp ? t('收起工具') : t('工具 ({0})', tools.length)) + '</button>' : '') +
          '<button type="button" class="btn sm" onclick="reconnectMcpByIdx(' + idx + ')">' + esc(t('重连')) + '</button>' +
          '<button type="button" class="btn sm" onclick="openMcpModal(' + idx + ')">' + esc(t('编辑')) + '</button>' +
          '<button type="button" class="btn sm danger" onclick="confirmDeleteMcp(' + idx + ')">' + esc(t('删除')) + '</button>' +
          '<button type="button" class="switch" role="switch" aria-checked="' + (cfg.enabled ? 'true' : 'false') + '" onclick="toggleMcpServer(' + idx + ')"></button>' +
        '</div>' +
      '</div>' +
      errHtml +
      toolsHtml +
    '</div>';
  }).join('');
}

function toggleMcpErr(idx) {
  const item = mcpState.servers[idx];
  if (!item || !item.config) return;
  const name = item.config.name;
  mcpState.errExpanded[name] = !mcpState.errExpanded[name];
  renderMcpServers();
}

function setMcpToolQuery(idx, val) {
  const item = mcpState.servers[idx];
  if (!item || !item.config) return;
  mcpState.toolQuery[item.config.name] = val || '';
  renderMcpServers();
  const el = document.getElementById('mcpToolSearch_' + idx);
  if (el) {
    el.focus();
    el.setSelectionRange(el.value.length, el.value.length);
  }
}

async function setAllMcpTools(idx, enableAll) {
  const item = mcpState.servers[idx];
  if (!item || !item.config) return;
  const tools = Array.isArray(item.tools) ? item.tools : [];
  const disabledTools = enableAll ? [] : tools.map(t => t.name);
  try {
    await api('/api/ui/admin/mcp/toggle', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name: item.config.name, disabledTools })
    });
    await loadMcpServers();
    toast(enableAll ? t('已全选 {0} 的工具', item.config.name) : t('已取消勾选 {0} 的全部工具', item.config.name));
  } catch (err) {
    toast(err.message || '批量更新工具失败', true);
  }
}

async function batchToggleMcpNames(names, enabled, msg) {
  if (!names || !names.length) { toast('当前列表没有可操作的 MCP 服务'); return; }
  const set = new Set(names);
  (mcpState.servers || []).forEach(s => {
    if (s.config && set.has(s.config.name)) {
      s.config.enabled = enabled;
      s.status = enabled ? 'connecting' : 'disabled';
      if (!enabled) { s.lastError = ''; s.tools = []; s.toolCount = 0; s.enabledToolCount = 0; }
    }
  });
  renderMcpServers();
  try {
    const res = await api('/api/ui/admin/mcp/batch-toggle', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ names, enabled })
    });
    if (res && Array.isArray(res.servers)) {
      mcpState.servers = res.servers;
      updateMcpNavBadge(res.summary);
      renderMcpServers();
      scheduleMcpPoll();
    }
    if (msg) toast(msg);
  } catch (err) {
    toast(err.message || '批量操作失败', true);
    loadMcpServers();
  }
}

function batchToggleMcp(enabled) {
  const names = mcpState.filteredNames || [];
  batchToggleMcpNames(names, enabled, enabled ? t('正在启用 {0} 个 MCP', names.length) : t('已停用 {0} 个 MCP', names.length));
}

function disableAllMcp() {
  const names = (mcpState.servers || []).filter(s => s.config && s.config.enabled).map(s => s.config.name);
  batchToggleMcpNames(names, false, t('已停用全部 {0} 个 MCP', names.length));
}

function disableAllErrorMcp() {
  const names = (mcpState.servers || []).filter(s => s.status === 'error' && s.config && s.config.enabled).map(s => s.config.name);
  batchToggleMcpNames(names, false, t('已停用 {0} 个异常 MCP', names.length));
}

function toggleMcpExpand(idx) {
  const item = mcpState.servers[idx];
  if (!item || !item.config) return;
  const name = item.config.name;
  mcpState.expanded[name] = !mcpState.expanded[name];
  renderMcpServers();
}

function updateMcpTransportFields() {
  const tr = document.getElementById('mcpTransportInput').value;
  document.getElementById('mcpStdioFields').style.display = tr === 'stdio' ? '' : 'none';
  document.getElementById('mcpHttpFields').style.display = tr === 'stdio' ? 'none' : '';
}

function openMcpModal(idx) {
  const editing = typeof idx === 'number' && mcpState.servers[idx];
  const cfg = editing ? (mcpState.servers[idx].config || {}) : {};
  document.getElementById('mcpModalTitle').textContent = editing ? t('编辑 MCP：{0}', cfg.name) : t('添加外部 MCP 服务');
  document.getElementById('mcpPrevName').value = editing ? (cfg.name || '') : '';
  document.getElementById('mcpNameInput').value = cfg.name || '';
  document.getElementById('mcpPrefixInput').value = cfg.prefix || '';
  document.getElementById('mcpTransportInput').value = cfg.transport || 'stdio';
  document.getElementById('mcpTimeoutInput').value = cfg.timeoutMs || 30000;
  document.getElementById('mcpCommandInput').value = cfg.command || '';
  document.getElementById('mcpArgsInput').value = Array.isArray(cfg.args) ? cfg.args.join('\n') : '';
  document.getElementById('mcpCwdInput').value = cfg.cwd || '';
  document.getElementById('mcpEnvInput').value = cfg.env ? Object.entries(cfg.env).map(([k, v]) => k + '=' + v).join('\n') : '';
  document.getElementById('mcpUrlInput').value = cfg.url || '';
  document.getElementById('mcpHeadersInput').value = cfg.headers ? Object.entries(cfg.headers).map(([k, v]) => k + ': ' + v).join('\n') : '';
  document.getElementById('mcpEnabledInput').checked = editing ? !!cfg.enabled : true;
  updateMcpTransportFields();
  document.getElementById('mcpEditModal').classList.add('open');
}

function closeMcpModal() {
  document.getElementById('mcpEditModal')?.classList.remove('open');
}

function collectMcpFormServer() {
  const name = document.getElementById('mcpNameInput').value.trim();
  const transport = document.getElementById('mcpTransportInput').value;
  const env = {};
  document.getElementById('mcpEnvInput').value.split(/\r?\n/).forEach(line => {
    const t = line.trim();
    const eq = t.indexOf('=');
    if (eq > 0) env[t.slice(0, eq).trim()] = t.slice(eq + 1).trim();
  });
  const headers = {};
  document.getElementById('mcpHeadersInput').value.split(/\r?\n/).forEach(line => {
    const t = line.trim();
    const col = t.indexOf(':');
    if (col > 0) headers[t.slice(0, col).trim()] = t.slice(col + 1).trim();
  });
  const args = document.getElementById('mcpArgsInput').value.split(/\r?\n/).map(s => s.trim()).filter(Boolean);
  return {
    name,
    transport,
    prefix: document.getElementById('mcpPrefixInput').value.trim(),
    timeoutMs: Number(document.getElementById('mcpTimeoutInput').value) || 30000,
    command: document.getElementById('mcpCommandInput').value.trim(),
    args,
    cwd: document.getElementById('mcpCwdInput').value.trim(),
    env: Object.keys(env).length ? env : undefined,
    url: document.getElementById('mcpUrlInput').value.trim(),
    headers: Object.keys(headers).length ? headers : undefined,
    enabled: !!document.getElementById('mcpEnabledInput').checked
  };
}

async function testMcpForm() {
  const server = collectMcpFormServer();
  if (!server.name) { toast('请填写服务名称', true); return; }
  const btn = document.getElementById('mcpTestBtn');
  if (btn) { btn.disabled = true; btn.textContent = t('测试中...'); }
  try {
    const res = await api('/api/ui/admin/mcp/test', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ server })
    });
    if (res.ok) {
      toast(t('连接成功：发现 {0} 个工具（{1} ms）', res.toolCount || 0, res.latencyMs || 0));
    } else {
      toast(t('连接失败：{0}', res.error || t('未知错误')), true);
    }
  } catch (err) {
    toast(err.message || '测试失败', true);
  } finally {
    if (btn) { btn.disabled = false; btn.textContent = t('测试连接'); }
  }
}

async function saveMcpForm() {
  const prevName = document.getElementById('mcpPrevName').value.trim();
  const server = collectMcpFormServer();
  const name = server.name;
  if (!name) { toast('请填写服务名称', true); return; }

  const btn = document.getElementById('mcpSaveBtn');
  if (btn) btn.disabled = true;
  try {
    const res = await api('/api/ui/admin/mcp/save', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ previousName: prevName, server })
    });
    closeMcpModal();
    await loadMcpServers();
    if (res.server && res.server.status === 'error') {
      toast(t('已保存，但连接失败：{0}', res.server.lastError || t('请查看错误详情')), true);
    } else {
      toast(t('已保存 MCP 服务 {0}', name));
    }
  } catch (err) {
    toast(err.message || '保存失败', true);
  } finally {
    if (btn) btn.disabled = false;
  }
}

async function toggleMcpServer(idx) {
  const item = mcpState.servers[idx];
  if (!item || !item.config) return;
  const name = item.config.name;
  const enabled = !item.config.enabled;
  // Optimistic instant update
  item.config.enabled = enabled;
  item.status = enabled ? 'connecting' : 'disabled';
  if (!enabled) { item.lastError = ''; item.tools = []; item.toolCount = 0; item.enabledToolCount = 0; }
  renderMcpServers();
  try {
    const res = await api('/api/ui/admin/mcp/toggle', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name, enabled })
    });
    if (res && res.server) {
      const curIdx = (mcpState.servers || []).findIndex(s => s.config?.name === name);
      if (curIdx >= 0) mcpState.servers[curIdx] = res.server;
      updateMcpNavBadge(res.summary);
      renderMcpServers();
    }
    if (enabled) scheduleMcpPoll();
  } catch (err) {
    toast(err.message || '切换失败', true);
    loadMcpServers();
  }
}

async function toggleMcpTool(serverIdx, toolIdx, enabled) {
  const item = mcpState.servers[serverIdx];
  if (!item || !item.config) return;
  const tool = (item.tools || [])[toolIdx];
  if (!tool) return;
  const toolName = tool.name;
  const cfg = item.config;
  const disabled = new Set(cfg.disabledTools || []);
  if (enabled) disabled.delete(toolName); else disabled.add(toolName);
  // Optimistic instant update
  cfg.disabledTools = Array.from(disabled);
  tool.enabled = enabled;
  item.enabledToolCount = (item.tools || []).filter(t => t.enabled).length;
  renderMcpServers();
  try {
    const res = await api('/api/ui/admin/mcp/toggle', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name: cfg.name, disabledTools: cfg.disabledTools })
    });
    if (res && res.summary) updateMcpNavBadge(res.summary);
  } catch (err) {
    toast(err.message || '更新工具状态失败', true);
    loadMcpServers();
  }
}

function reconnectMcpByIdx(idx) {
  const item = mcpState.servers[idx];
  if (!item || !item.config) return;
  reconnectMcp(item.config.name);
}

async function reconnectMcp(name) {
  try {
    toast(name ? t('正在重连 {0}...', name) : '正在重连全部 MCP...');
    const res = await api('/api/ui/admin/mcp/reconnect', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name })
    });
    mcpState.servers = res.servers || [];
    updateMcpNavBadge(res.summary);
    renderMcpServers();
    if (res.warning) toast(t('重连异常：{0}', res.warning), true);
    else toast('重连完成');
  } catch (err) {
    toast(err.message || '重连失败', true);
  }
}

function confirmDeleteMcp(idx) {
  const item = mcpState.servers[idx];
  if (!item || !item.config) return;
  const name = item.config.name;
  openConfirm('移除外部 MCP？', t('将停止并移除外部 MCP 服务「{0}」（不会删除你的本地程序文件）。', name), async () => {
    try {
      await api('/api/ui/admin/mcp/delete', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ name })
      });
      await loadMcpServers();
      toast(t('已移除 {0}', name));
    } catch (err) {
      toast(err.message || '移除失败', true);
    }
  }, '确认移除');
}

function openMcpImportModal() {
  document.getElementById('mcpImportJson').value = '';
  document.getElementById('mcpImportModal').classList.add('open');
}

function closeMcpImportModal() {
  document.getElementById('mcpImportModal')?.classList.remove('open');
}

async function submitMcpImport() {
  const raw = document.getElementById('mcpImportJson').value.trim();
  if (!raw) { toast('请粘贴 JSON 配置', true); return; }
  const overwrite = !!document.getElementById('mcpImportOverwrite').checked;
  try {
    const res = await api('/api/ui/admin/mcp/import', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ json: raw, overwrite })
    });
    closeMcpImportModal();
    await loadMcpServers();
    setTimeout(loadMcpServers, 1800);
    toast(t('已导入 {0} 个 MCP 服务', (res.imported || []).length));
  } catch (err) {
    toast(err.message || '导入失败', true);
  }
}

async function openMcpDiscoverModal() {
  const listEl = document.getElementById('mcpDiscoverList');
  listEl.innerHTML = '<div class="empty" style="padding:20px">' + esc(t('正在扫描本机客户端配置...')) + '</div>';
  document.getElementById('mcpDiscoverModal').classList.add('open');
  try {
    const res = await api('/api/ui/admin/mcp/discover');
    const sources = Array.isArray(res.sources) ? res.sources : [];
    const existing = new Set((mcpState.servers || []).map(x => String(x.config?.name || '').toLowerCase()));
    mcpState.discovered = [];
    if (!sources.length) {
      listEl.innerHTML = '<div class="empty" style="padding:20px">' + esc(t('未在本机常见客户端中发现可导入的外部 MCP 配置。')) + '</div>';
      return;
    }
    let html = '';
    sources.forEach(src => {
      html += '<div style="margin-bottom:12px">' +
        '<div style="font-size:12.5px;font-weight:600;margin-bottom:4px">' + esc(src.source) + ' <span class="mono" style="font-weight:400;color:var(--text-3)">' + esc(src.path) + '</span></div>';
      (src.servers || []).forEach(s => {
        const i = mcpState.discovered.length;
        const isExisting = existing.has(String(s.name || '').toLowerCase());
        const isAvail = s.available !== false;
        mcpState.discovered.push({ ...s, _available: isAvail, _existing: isExisting });
        const target = s.transport === 'stdio' ? (s.command + ' ' + (s.args || []).join(' ')) : (s.url || '');
        const checked = isAvail && !isExisting;
        html += '<label style="display:flex;align-items:flex-start;gap:8px;padding:7px 10px;border:1px solid var(--border);border-radius:var(--radius-sm);margin-bottom:6px;cursor:pointer;background:var(--bg);opacity:' + (isAvail ? '1' : '0.72') + '">' +
          '<input type="checkbox" class="mcp-disc-chk" data-idx="' + i + '" ' + (checked ? 'checked' : '') + ' style="margin-top:3px" />' +
          '<div style="min-width:0;flex:1">' +
            '<div style="display:flex;align-items:center;gap:6px;flex-wrap:wrap">' +
              '<span class="mono" style="font-weight:600">' + esc(s.name) + '</span>' +
              '<span class="tag mono">' + esc(s.transport || 'stdio') + '</span>' +
              (isAvail ? '<span class="tag ok">' + esc(t('可执行')) + '</span>' : '<span class="tag warn">' + esc(s.issue || t('路径缺失')) + '</span>') +
              (isExisting ? '<span class="tag">' + esc(t('已导入')) + '</span>' : '') +
            '</div>' +
            '<div class="mono" style="font-size:12px;color:var(--text-3);word-break:break-all">' + esc(target) + '</div>' +
          '</div>' +
        '</label>';
      });
      html += '</div>';
    });
    listEl.innerHTML = html;
  } catch (err) {
    listEl.innerHTML = '<div class="empty" style="padding:20px;color:var(--err)">' + esc(err.message || t('扫描失败')) + '</div>';
  }
}

function selectMcpDiscover(mode) {
  document.querySelectorAll('.mcp-disc-chk').forEach(chk => {
    const idx = Number(chk.dataset.idx);
    const item = mcpState.discovered[idx];
    if (!item) return;
    if (mode === 'all') chk.checked = true;
    else if (mode === 'none') chk.checked = false;
    else chk.checked = !!item._available && !item._existing;
  });
}

function closeMcpDiscoverModal() {
  document.getElementById('mcpDiscoverModal')?.classList.remove('open');
}

async function submitMcpDiscover() {
  const autoEnable = !!document.getElementById('mcpDiscoverAutoEnable')?.checked;
  const selected = [];
  document.querySelectorAll('.mcp-disc-chk:checked').forEach(chk => {
    const idx = Number(chk.dataset.idx);
    const item = mcpState.discovered[idx];
    if (item) {
      const copy = { ...item, enabled: autoEnable };
      delete copy._available;
      delete copy._existing;
      delete copy.available;
      delete copy.issue;
      selected.push(copy);
    }
  });
  if (!selected.length) { toast('请至少勾选一个 MCP 服务', true); return; }
  try {
    const res = await api('/api/ui/admin/mcp/import', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ servers: selected, overwrite: true })
    });
    closeMcpDiscoverModal();
    await loadMcpServers();
    toast(t('已导入 {0} 个本机 MCP 服务', (res.imported || []).length));
  } catch (err) {
    toast(err.message || '导入失败', true);
  }
}

document.getElementById('mcpEditModal')?.addEventListener('click', (e) => { if (e.target.id === 'mcpEditModal') closeMcpModal(); });
document.getElementById('mcpImportModal')?.addEventListener('click', (e) => { if (e.target.id === 'mcpImportModal') closeMcpImportModal(); });
document.getElementById('mcpDiscoverModal')?.addEventListener('click', (e) => { if (e.target.id === 'mcpDiscoverModal') closeMcpDiscoverModal(); });
document.getElementById('skillPreviewModal')?.addEventListener('click', (e) => { if (e.target.id === 'skillPreviewModal') closeSkillPreviewModal(); });
document.getElementById('confirmModal').addEventListener('click', (e) => {
  if (e.target.id === 'confirmModal') closeModal();
});
document.addEventListener('keydown', (e) => {
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') {
    e.preventDefault();
    if (cmdkState.open) closeCmdk();
    else openCmdk();
    return;
  }
  if (cmdkState.open) {
    if (e.key === 'Escape') { e.preventDefault(); closeCmdk(); return; }
    if (e.key === 'ArrowDown') { e.preventDefault(); moveCmdkSelection(1); return; }
    if (e.key === 'ArrowUp') { e.preventDefault(); moveCmdkSelection(-1); return; }
    if (e.key === 'Enter') { e.preventDefault(); runCmdkItem(cmdkState.activeIdx); return; }
    return;
  }
  if (e.key === 'Escape') closeModal();
  if (e.key === '/' && !e.ctrlKey && !e.metaKey && !e.altKey) {
    const tag = (document.activeElement?.tagName || '').toLowerCase();
    if (tag !== 'input' && tag !== 'textarea' && tag !== 'select') {
      const activeSec = document.querySelector('.section.active')?.id;
      const target = activeSec === 'sec-skills' ? document.getElementById('skillSearch')
        : activeSec === 'sec-mcp' ? document.getElementById('mcpSearch')
        : activeSec === 'sec-files' ? document.getElementById('fileFilterInput')
        : activeSec === 'sec-logs' ? document.getElementById('logSearch')
        : null;
      if (target) { e.preventDefault(); target.focus(); target.select(); }
    }
  }
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') {
    if (document.querySelector('.modal-backdrop.open')) return;
    if (document.activeElement && document.activeElement.id === 'guideEditor') return;
    e.preventDefault();
    saveAllConfig();
  }
});
window.addEventListener('beforeunload', (e) => {
  if (state._guideDirty) { e.preventDefault(); e.returnValue = ''; }
});

const maskKindLabels = {
  ssn: '社会安全号 (SSN)',
  passport: '护照号 (Passport)',
  iban: '国际银行账号 (IBAN)',
  birthday: '生日日期 (Birthday)',
  mac: 'MAC 地址',
  serial: '设备序列号 (Serial)',
  home: '主目录用户名 (Home)',
  userhost: 'SSH user@host',
  ip: '公网 IP 地址',
  bucket: '云存储桶名 (Bucket)'
};

function getMaskState() {
  return (state.data && state.data.masking) || {
    wanted: false,
    settings: {},
    categories: [],
    imageEngine: '',
    summary: { totalRecords: 0, totalHits: 0, blockedCount: 0, kinds: [] },
    records: []
  };
}

function renderMasking() {
  const m = getMaskState();
  const s = m.settings || {};
  const wanted = !!m.wanted;
  const badge = document.getElementById('navMaskBadge');
  if (badge) badge.textContent = wanted ? '开' : '关';
  const stBadge = document.getElementById('maskStatusBadge');
  if (stBadge) {
    stBadge.textContent = wanted ? '已开启' : '未开启';
    stBadge.className = 'tag ' + (wanted ? 'ok' : '');
  }
  const setSw = (id, on) => {
    const el = document.getElementById(id);
    if (el) el.setAttribute('aria-checked', on ? 'true' : 'false');
  };
  setSw('swRedact', !!s.redact);
  setSw('swRedactShape', !!s.redactShape);
  setSw('swRedactPersonal', !!s.redactPersonal);
  setSw('swRedactImages', !s.redactImagesOff);
  setSw('swRedactImagesStrict', !!s.redactImagesStrict);
  setSw('swRedactWordsAnyCase', !!s.redactWordsAnyCase);
  setSw('swRedactWordsWhole', !!s.redactWordsWhole);

  const rowShape = document.getElementById('rowRedactShape');
  if (rowShape) rowShape.style.display = s.redact ? '' : 'none';
  const rowStrict = document.getElementById('rowRedactImagesStrict');
  if (rowStrict) rowStrict.style.display = s.redactImagesOff ? 'none' : '';
  const engEl = document.getElementById('maskImgEngine');
  if (engEl) engEl.textContent = m.imageEngine || '无可用 OCR';

  const kindsWrap = document.getElementById('maskKindsWrap');
  const kindsGrid = document.getElementById('maskKindsGrid');
  if (kindsWrap && kindsGrid) {
    kindsWrap.style.display = s.redactPersonal ? '' : 'none';
    const curKinds = s.redactKinds || {};
    kindsGrid.innerHTML = (m.categories || []).map(c => {
      const on = Object.prototype.hasOwnProperty.call(curKinds, c.id) ? !!curKinds[c.id] : !!c.on;
      const label = maskKindLabels[c.id] || c.id;
      return '<div class="engine-item"><span class="engine-name">' + esc(label) + '</span>' +
        '<button type="button" class="switch" role="switch" aria-checked="' + (on ? 'true' : 'false') + '" onclick="toggleMaskKind(\'' + esc(c.id) + '\',' + (!on) + ')"></button></div>';
    }).join('');
  }

  const wordsEl = document.getElementById('maskWordsInput');
  if (wordsEl && document.activeElement !== wordsEl) {
    wordsEl.value = (s.redactWords || []).join('\n');
  }
  const allowEl = document.getElementById('maskAllowInput');
  if (allowEl && document.activeElement !== allowEl) {
    allowEl.value = (s.redactAllow || []).join('\n');
  }

  const rulesEl = document.getElementById('maskRulesList');
  if (rulesEl) {
    const rules = s.redactRules || [];
    rulesEl.innerHTML = rules.length ? rules.map((r, idx) =>
      '<div class="file-row"><div class="file-main"><span class="tag mono">' + esc(r.kind || 'CUSTOM') + '</span>' +
      '<span class="mono file-name">' + esc(r.prefix ? ('prefix: ' + r.prefix) : ('regex: ' + (r.regex || ''))) + '</span></div>' +
      '<button class="btn sm danger" onclick="removeMaskRule(' + idx + ')">删除</button></div>'
    ).join('') : '<div class="sub">暂无自定义规则</div>';
  }

  const actionsEl = document.getElementById('maskActionsList');
  if (actionsEl) {
    const entries = Object.entries(s.redactActions || {});
    actionsEl.innerHTML = entries.length ? entries.map(([k, v]) =>
      '<div class="file-row"><div class="file-main"><span class="tag mono">' + esc(k) + '</span><span class="tag ' + (v === 'block' ? 'err' : 'warn') + '">' + esc(v) + '</span></div>' +
      '<button class="btn sm danger" onclick="removeMaskAction(\'' + esc(k) + '\')">恢复默认</button></div>'
    ).join('') : '<div class="sub">所有类型默认执行脱敏替换 (mask)</div>';
  }

  const sum = m.summary || { totalRecords: 0, totalHits: 0, blockedCount: 0 };
  const sumEl = document.getElementById('maskSummaryText');
  if (sumEl) sumEl.textContent = '记录 ' + sum.totalRecords + ' 条 · 命中 ' + sum.totalHits + ' 处 · 拦截 ' + sum.blockedCount + ' 次（仅内存保存，不落盘）';

  const bodyEl = document.getElementById('maskRecordsBody');
  if (bodyEl) {
    const recs = m.records || [];
    if (!recs.length) {
      bodyEl.innerHTML = '<tr><td colspan="4" class="empty">暂无脱敏记录</td></tr>';
    } else {
      bodyEl.innerHTML = recs.map(r => {
        const ts = r.timestamp ? new Date(r.timestamp).toLocaleTimeString() : '-';
        const stTag = r.blocked ? '<span class="tag err">已拦截</span>' : '<span class="tag ok">已脱敏</span>';
        const chips = (r.hits || []).map(h => {
          const ph = h.placeholder ? (' ' + h.placeholder) : '';
          const allowBtn = h.placeholder ? (' <button class="btn sm" style="padding:1px 6px;height:20px;font-size:11px" onclick="allowMaskPlaceholder(\'' + esc(h.placeholder) + '\')">放行</button>') : '';
          return '<span class="chip mono">' + esc(h.kind + (h.image ? '[IMG]' : '') + ph) + allowBtn + '</span>';
        }).join(' ');
        return '<tr><td class="mono tnum">' + esc(ts) + '</td><td class="mono">' + esc(r.tool || '') + '</td><td>' + stTag + '</td><td>' + chips + '</td></tr>';
      }).join('');
    }
  }
}

async function applyMaskPatch(patch) {
  try {
    const res = await api('/api/ui/masking/settings', { method: 'POST', body: JSON.stringify(patch) });
    if (res && res.ok) {
      if (!state.data) state.data = {};
      state.data.masking = res;
      renderMasking();
      renderOverview();
      toast('脱敏配置已保存');
    }
  } catch (e) {
    toast(e.message || '保存脱敏配置失败', true);
  }
}

function toggleMaskBool(field) {
  const s = (getMaskState().settings) || {};
  const patch = {};
  patch[field] = !s[field];
  applyMaskPatch(patch);
}

function toggleMaskImagesOn() {
  const s = (getMaskState().settings) || {};
  applyMaskPatch({ redactImagesOff: !s.redactImagesOff });
}

function toggleMaskKind(id, nextVal) {
  const s = (getMaskState().settings) || {};
  const kinds = Object.assign({}, s.redactKinds || {});
  kinds[id] = nextVal;
  applyMaskPatch({ redactKinds: kinds });
}

function splitMaskList(raw) {
  return String(raw || '').split(/[,，\r\n]+/).map(x => x.trim()).filter(Boolean);
}

function saveMaskWords() {
  const val = document.getElementById('maskWordsInput')?.value || '';
  applyMaskPatch({ redactWords: splitMaskList(val) });
}

function saveMaskAllow() {
  const val = document.getElementById('maskAllowInput')?.value || '';
  applyMaskPatch({ redactAllow: splitMaskList(val) });
}

function addMaskRule() {
  const kind = (document.getElementById('maskRuleKind')?.value || '').trim();
  const mode = document.getElementById('maskRuleMode')?.value || 'prefix';
  const expr = (document.getElementById('maskRuleExpr')?.value || '').trim();
  if (!expr) return toast('请填写前缀或正则表达式', true);
  const rules = ((getMaskState().settings || {}).redactRules || []).slice();
  const rule = { kind: kind || 'CUSTOM' };
  if (mode === 'prefix') rule.prefix = expr; else rule.regex = expr;
  rules.push(rule);
  applyMaskPatch({ redactRules: rules }).then(() => {
    const e1 = document.getElementById('maskRuleExpr');
    if (e1) e1.value = '';
  });
}

function removeMaskRule(idx) {
  const rules = ((getMaskState().settings || {}).redactRules || []).slice();
  rules.splice(idx, 1);
  applyMaskPatch({ redactRules: rules });
}

function addMaskAction() {
  const kind = (document.getElementById('maskActionKind')?.value || '').trim().toUpperCase();
  const val = document.getElementById('maskActionVal')?.value || 'warn';
  if (!kind) return toast('请输入类型名称（如 API_KEY、EMAIL）', true);
  const actions = Object.assign({}, (getMaskState().settings || {}).redactActions || {});
  if (val === 'mask') delete actions[kind]; else actions[kind] = val;
  applyMaskPatch({ redactActions: actions }).then(() => {
    const e1 = document.getElementById('maskActionKind');
    if (e1) e1.value = '';
  });
}

function removeMaskAction(kind) {
  const actions = Object.assign({}, (getMaskState().settings || {}).redactActions || {});
  delete actions[kind];
  applyMaskPatch({ redactActions: actions });
}

async function runMaskPreview() {
  const text = document.getElementById('maskPreviewInput')?.value || '';
  if (!text.trim()) return toast('请输入要测试的文本', true);
  try {
    const res = await api('/api/ui/masking/preview', { method: 'POST', body: JSON.stringify({ text }) });
    const outEl = document.getElementById('maskPreviewOut');
    const hitsEl = document.getElementById('maskPreviewHits');
    const noteEl = document.getElementById('maskPreviewNote');
    if (outEl) {
      outEl.style.display = '';
      outEl.textContent = res.text || '';
    }
    if (noteEl) noteEl.textContent = res.off ? '当前脱敏总开关未开，本次按默认规则试跑' : ('命中 ' + (res.hits || []).length + ' 处');
    if (hitsEl) {
      hitsEl.innerHTML = (res.hits || []).map(h =>
        '<span class="chip mono">' + esc(h.kind + ' · ' + (h.action || 'mask') + (h.placeholder ? (' → ' + h.placeholder) : '')) + '</span>'
      ).join('');
    }
  } catch (e) {
    toast(e.message || '测试失败', true);
  }
}

async function exportMaskSet() {
  try {
    const res = await api('/api/ui/masking/export');
    if (res && res.text) {
      await navigator.clipboard.writeText(res.text);
      toast('已复制 Magpie 兼容脱敏配置 JSON 到剪贴板');
    }
  } catch (e) {
    toast(e.message || '导出失败', true);
  }
}

function openMaskImport() {
  const raw = prompt('粘贴 Magpie 导出的 magpie-masking JSON 配置：');
  if (!raw || !raw.trim()) return;
  api('/api/ui/masking/import', { method: 'POST', body: JSON.stringify({ text: raw }) }).then(res => {
    if (res && res.ok) {
      if (!state.data) state.data = {};
      state.data.masking = res;
      renderMasking();
      toast('已导入脱敏配置');
    }
  }).catch(e => toast(e.message || '导入失败', true));
}

async function refreshMaskingState() {
  try {
    const res = await api('/api/ui/masking/state');
    if (res && res.ok) {
      if (!state.data) state.data = {};
      state.data.masking = res;
      renderMasking();
    }
  } catch (e) {
    toast(e.message || '刷新失败', true);
  }
}

async function clearMaskRecords() {
  try {
    const res = await api('/api/ui/masking/clear', { method: 'POST', body: '{}' });
    if (res && res.ok) {
      if (!state.data) state.data = {};
      state.data.masking = res;
      renderMasking();
      toast('已清空脱敏记录');
    }
  } catch (e) {
    toast(e.message || '清空失败', true);
  }
}

async function allowMaskPlaceholder(ph) {
  try {
    const res = await api('/api/ui/masking/allow', { method: 'POST', body: JSON.stringify({ p: ph }) });
    if (res && res.ok) {
      if (!state.data) state.data = {};
      state.data.masking = res;
      renderMasking();
      toast('已将原始值加入永不脱敏白名单');
    }
  } catch (e) {
    toast(e.message || '加入白名单失败', true);
  }
}

function toggleAutoRefresh() {
  state.autoRefresh = !state.autoRefresh;
  document.getElementById('autoRefreshSwitch').setAttribute('aria-checked', state.autoRefresh ? 'true' : 'false');
  clearInterval(state.autoTimer);
  if (state.autoRefresh) {
    state.autoTimer = setInterval(() => loadAll(false), 3000);
    toast('已开启 3 秒自动刷新');
  }
}

/* ===== Settings Sub-Tabs & OAuth 2.1 Grants Manager ===== */
const oauthState = { grants: [], loaded: false };

function switchSettingsPane(pane) {
  const valid = ['basic', 'security', 'runtime', 'engines'];
  if (!valid.includes(pane)) pane = 'basic';
  state.settingsPane = pane;
  document.querySelectorAll('#settingsSubTabs .sub-tab').forEach(el => {
    el.classList.toggle('active', el.dataset.spane === pane);
  });
  document.querySelectorAll('#sec-settings .settings-pane').forEach(el => {
    el.classList.toggle('active', el.dataset.spane === pane);
  });
  if (pane === 'security') {
    loadOAuthGrants(false);
  }
}

function openSettingsSecurity() {
  switchSection('settings');
  switchSettingsPane('security');
}

function isOAuthGrantActive(g) {
  if (!g || g.revokedAt) return false;
  if (g.expiresAt) {
    const exp = new Date(g.expiresAt).getTime();
    if (!isNaN(exp) && exp <= Date.now()) return false;
  }
  return true;
}

async function loadOAuthGrants(showToast) {
  const listEl = document.getElementById('oauthGrantsList');
  if (!oauthState.loaded && listEl) {
    listEl.innerHTML = '<div class="empty" style="padding:18px"><span class="spin"></span> ' + esc(t('正在加载 OAuth 授权记录...')) + '</div>';
  }
  try {
    const res = await api('/api/ui/oauth/grants');
    if (!res) return;
    oauthState.grants = Array.isArray(res.grants) ? res.grants : [];
    oauthState.loaded = true;
    renderOAuthGrants();
    if (showToast) toast('已刷新 OAuth 授权会话');
  } catch (err) {
    if (listEl) listEl.innerHTML = '<div class="empty" style="padding:18px;color:var(--err)">' + esc(err.message || t('加载失败')) + '</div>';
  }
}

function renderOAuthGrants() {
  const listEl = document.getElementById('oauthGrantsList');
  const cntEl = document.getElementById('oauthGrantsCount');
  const revokeAllBtn = document.getElementById('oauthRevokeAllBtn');
  if (!listEl) return;
  const list = oauthState.grants || [];
  const activeCount = list.filter(isOAuthGrantActive).length;
  if (cntEl) cntEl.textContent = list.length ? t('{0} 有效 / {1}', activeCount, list.length) : t('0 项');
  if (revokeAllBtn) revokeAllBtn.style.display = activeCount > 0 ? '' : 'none';
  if (!list.length) {
    listEl.innerHTML = '<div class="empty" style="padding:18px">' + esc(t('暂无已授权的 OAuth 2.1 客户端会话。当 Claude / ChatGPT 等远程客户端通过 OAuth 授权接入后会显示在此处。')) + '</div>';
    return;
  }
  listEl.innerHTML = list.map((g, idx) => {
    const active = isOAuthGrantActive(g);
    const revoked = !!g.revokedAt;
    const isControl = String(g.scope || '').includes('local.control');
    const stTag = revoked
      ? '<span class="tag">' + esc(t('已撤销')) + '</span>'
      : (active ? '<span class="tag ok">' + esc(t('有效')) + '</span>' : '<span class="tag">' + esc(t('已过期')) + '</span>');
    const createdStr = g.createdAt ? new Date(g.createdAt).toLocaleString(i18nHtmlTag(), { hour12: false }) : '-';
    const expStr = g.expiresAt ? formatExpiry(g.expiresAt) : '-';
    return '<div class="row" style="' + (active ? '' : 'opacity:0.65') + '">' +
      '<div style="min-width:0;flex:1">' +
        '<div class="row-title">' +
          '<span>' + esc(g.clientName || g.clientId || 'OAuth Client') + '</span>' +
          '<span class="tag mono ' + (isControl ? 'warn' : '') + '">' + esc(g.scope || 'local.read') + '</span>' +
          stTag +
        '</div>' +
        '<div class="row-desc mono" style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap">' +
          esc('ID: ' + (g.grantId || '-') + (g.clientId && g.clientName ? (' · ' + g.clientId) : '')) +
        '</div>' +
        '<div style="font-size:11.5px;color:var(--text-3);margin-top:2px">' +
          esc(t('授权时间：{0}', createdStr)) + (active ? (' · ' + esc(t('有效期：{0}', expStr))) : '') +
        '</div>' +
      '</div>' +
      '<div class="btn-group" style="flex:none">' +
        (active ? '<button type="button" class="btn sm danger" onclick="revokeOAuthGrantByIdx(' + idx + ')">' + esc(t('撤销授权')) + '</button>' : '') +
      '</div>' +
    '</div>';
  }).join('');
}

async function revokeOAuthGrantByIdx(idx) {
  const g = oauthState.grants[idx];
  if (!g || !g.grantId) return;
  try {
    await api('/api/ui/oauth/grants/revoke', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ grantId: g.grantId })
    });
    await loadOAuthGrants(false);
    toast('已撤销该 OAuth 会话并立即失效其访问令牌');
  } catch (err) {
    toast(err.message || '撤销失败', true);
  }
}

function confirmRevokeAllOAuthGrants() {
  openConfirm(
    '撤销全部 OAuth 授权会话？',
    '将立即吊销所有已授权 OAuth 客户端的访问令牌，已连接的外部客户端需要重新完成授权。',
    async () => {
      try {
        await api('/api/ui/oauth/grants/revoke', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ all: true })
        });
        await loadOAuthGrants(false);
        toast('已撤销全部 OAuth 授权会话');
      } catch (err) {
        toast(err.message || '撤销失败', true);
      }
    },
    '全部撤销'
  );
}

/* ===== Command Palette (Ctrl+K) ===== */
const cmdkState = { open: false, activeIdx: 0, items: [] };

function buildCmdkCatalog() {
  return [
    { label: t('概览与接入'), sub: t('页面 · 接入地址与安全态势'), kw: 'overview home connect mcp url', run: () => switchSection('overview') },
    { label: t('公网隧道'), sub: t('页面 · Cloudflare / FRP / Tailscale / P2P / 本地 HTTPS'), kw: 'tunnel cloudflare frp tailscale p2p https', run: () => switchSection('tunnel') },
    { label: t('文件传输'), sub: t('页面 · 上传、下载与临时分享链接'), kw: 'files transfer upload download share', run: () => switchSection('files') },
    { label: t('权限控制'), sub: t('页面 · 只读 / 开发 / 完全控制预设'), kw: 'permissions readonly dev full shell gui', run: () => switchSection('permissions') },
    { label: t('授权目录'), sub: t('页面 · 白名单路径与磁盘管理'), kw: 'roots folder directory path whitelist', run: () => switchSection('roots') },
    { label: t('隐私脱敏'), sub: t('页面 · 密钥、个人数据与截图 OCR 脱敏'), kw: 'masking privacy redact secret ocr magpie', run: () => switchSection('masking') },
    { label: t('Skydive 桌面子系统'), sub: t('运维 · 硬件权限自检、声纹锁校准与桌面紧急熔断'), kw: 'skydive subsystem desktop vision display ink yield voiceprint circuit breaker', run: () => switchSection('skydive') },
    { label: t('外部 MCP 聚合'), sub: t('页面 · stdio / HTTP / SSE 上游服务'), kw: 'mcp external stdio upstream aggregate', run: () => switchSection('mcp') },
    { label: t('技能与规则'), sub: t('页面 · 本地 Skills 与 GUIDE.md'), kw: 'skills guide rules mesh', run: () => switchSection('skills') },
    { label: t('服务与安全 · 基础与运行'), sub: t('设置 · 节点名称、端口、窗口与开机自启'), kw: 'settings basic port autostart hide window env', run: () => { switchSection('settings'); switchSettingsPane('basic'); } },
    { label: t('服务与安全 · 鉴权与 OAuth 会话'), sub: t('设置 · Secret Key、Control PIN 与已授权客户端'), kw: 'settings security oauth grants pin secret key', run: () => openSettingsSecurity() },
    { label: t('服务与安全 · 行为与在线更新'), sub: t('设置 · Debug 日志、注解放宽与热更新'), kw: 'settings runtime debug update restart annotations', run: () => { switchSection('settings'); switchSettingsPane('runtime'); } },
    { label: t('服务与安全 · 引擎与协作节点'), sub: t('设置 · 本地 CLI 引擎与多机节点'), kw: 'settings engines collab claude codex gemini', run: () => { switchSection('settings'); switchSettingsPane('engines'); } },
    { label: t('插件系统'), sub: t('页面 · 内置模块运行时与外部 JS/ESM/沙箱页面插件'), kw: 'plugins runtime magpie opencode tools middleware page', run: () => switchSection('plugins') },
    { label: t('审计日志'), sub: t('页面 · 运行诊断与工具调用记录'), kw: 'logs audit runtime diagnostic debug', run: () => switchSection('logs') },
    { label: t('复制完整 MCP 接入地址'), sub: t('快捷操作 · 含 Secret Key'), kw: 'copy url endpoint mcp', run: () => copyMcpUrl() },
    { label: t('热重载 .env 配置文件'), sub: t('快捷操作 · 从磁盘重新读取'), kw: 'reload env config', run: () => reloadCfg() },
    { label: t('切换主题（浅色 / 自动 / 深色）'), sub: t('快捷操作 · 界面外观'), kw: 'theme dark light auto appearance', run: () => cycleTheme() },
    { label: t('检查在线版本更新'), sub: t('快捷操作 · GitHub Releases'), kw: 'check update release version', run: () => { switchSection('settings'); switchSettingsPane('runtime'); checkUpdates(); } },
    { label: t('扫描本机已配置的外部 MCP'), sub: t('快捷操作 · 导入 Claude / Cursor / Codex 配置'), kw: 'discover scan import mcp', run: () => { switchSection('mcp'); openMcpDiscoverModal(); } }
  ];
}

function openCmdk() {
  const modal = document.getElementById('cmdkModal');
  const inp = document.getElementById('cmdkInput');
  if (!modal || !inp) return;
  cmdkState.open = true;
  cmdkState.activeIdx = 0;
  inp.value = '';
  renderCmdkList();
  modal.classList.add('open');
  setTimeout(() => inp.focus(), 20);
}

function closeCmdk() {
  cmdkState.open = false;
  document.getElementById('cmdkModal')?.classList.remove('open');
}

function renderCmdkList() {
  const listEl = document.getElementById('cmdkList');
  if (!listEl) return;
  const q = (document.getElementById('cmdkInput')?.value || '').trim().toLowerCase();
  const all = buildCmdkCatalog();
  const filtered = q ? all.filter(it => (it.label + ' ' + it.sub + ' ' + it.kw).toLowerCase().includes(q)) : all;
  cmdkState.items = filtered;
  if (cmdkState.activeIdx >= filtered.length) cmdkState.activeIdx = 0;
  if (!filtered.length) {
    listEl.innerHTML = '<div class="empty" style="padding:20px">' + esc(t('没有匹配的页面或操作')) + '</div>';
    return;
  }
  listEl.innerHTML = filtered.map((it, i) =>
    '<button type="button" class="cmdk-item' + (i === cmdkState.activeIdx ? ' active' : '') + '" data-cidx="' + i + '" onclick="runCmdkItem(' + i + ')" onmouseenter="setCmdkActive(' + i + ')">' +
      '<span>' + esc(it.label) + '</span>' +
      '<span class="cmdk-item-sub">' + esc(it.sub) + '</span>' +
    '</button>'
  ).join('');
}

function setCmdkActive(i) {
  cmdkState.activeIdx = i;
  document.querySelectorAll('#cmdkList .cmdk-item').forEach((el, idx) => {
    el.classList.toggle('active', idx === i);
  });
}

function moveCmdkSelection(delta) {
  const n = cmdkState.items.length;
  if (!n) return;
  cmdkState.activeIdx = (cmdkState.activeIdx + delta + n) % n;
  document.querySelectorAll('#cmdkList .cmdk-item').forEach((el, idx) => {
    const active = idx === cmdkState.activeIdx;
    el.classList.toggle('active', active);
    if (active && el.scrollIntoView) el.scrollIntoView({ block: 'nearest' });
  });
}

function runCmdkItem(i) {
  const item = cmdkState.items[i];
  if (!item) return;
  closeCmdk();
  try { item.run(); } catch (_) {}
}

document.getElementById('cmdkInput')?.addEventListener('input', () => {
  cmdkState.activeIdx = 0;
  renderCmdkList();
});
document.getElementById('cmdkModal')?.addEventListener('click', (e) => {
  if (e.target.id === 'cmdkModal') closeCmdk();
});

function switchSection(sec, skipHash) {
  if (!sectionTitles[sec]) sec = 'overview';
  document.querySelectorAll('.section').forEach(el => el.classList.toggle('active', el.id === 'sec-' + sec));
  document.querySelectorAll('.nav-btn[data-sec]').forEach(el => el.classList.toggle('active', el.dataset.sec === sec));
  const activeMobile = document.querySelector('#mobileNav .nav-btn.active');
  if (activeMobile && activeMobile.scrollIntoView) activeMobile.scrollIntoView({ behavior: 'smooth', block: 'nearest', inline: 'center' });
  window.scrollTo({ top: 0 });
  document.getElementById('topTitle').textContent = t(sectionTitles[sec] || '控制台');
  if (sec === 'skydive') {
    loadSkydiveState(true);
  }
  if (sec === 'plugins') {
    loadPluginsState();
  }
  if (sec === 'files' && !fileState.loaded) {
    loadFileDir('');
    loadFileShares();
  }
  if (sec === 'settings' && state.settingsPane === 'security' && !oauthState.loaded) {
    loadOAuthGrants(false);
  }
  if (!skipHash && location.hash !== '#' + sec) {
    history.replaceState(null, '', '#' + sec);
  }
}
document.querySelectorAll('.nav-btn[data-sec]').forEach(btn => {
  btn.addEventListener('click', () => switchSection(btn.dataset.sec));
});
window.addEventListener('hashchange', () => {
  const sec = (location.hash || '').replace(/^#/, '');
  if (sectionTitles[sec]) switchSection(sec, true);
});
if (location.hash) {
  const initSec = location.hash.replace(/^#/, '');
  if (sectionTitles[initSec]) switchSection(initSec, true);
}

document.querySelectorAll('#snippetTabs .tab').forEach(tab => {
  tab.addEventListener('click', () => {
    state.snippet = tab.dataset.snip;
    document.querySelectorAll('#snippetTabs .tab').forEach(t => t.classList.toggle('active', t === tab));
    renderOverview();
  });
});

document.querySelectorAll('#logStatusTabs .tab').forEach(tab => {
  tab.addEventListener('click', () => {
    state.logFilter = tab.dataset.st;
    document.querySelectorAll('#logStatusTabs .tab').forEach(t => t.classList.toggle('active', t === tab));
    renderLogs();
  });
});

function setTheme(mode) {
  localStorage.setItem('localmcp-admin-theme', mode);
  localStorage.setItem('lmcp_ui_theme', mode);
  if (mode === 'auto') document.documentElement.removeAttribute('data-theme');
  else document.documentElement.setAttribute('data-theme', mode);
  document.querySelectorAll('#themeSeg button').forEach(b => b.classList.toggle('active', b.dataset.theme === mode));
}
function cycleTheme() {
  const cur = localStorage.getItem('localmcp-admin-theme') || localStorage.getItem('lmcp_ui_theme') || 'auto';
  const next = cur === 'auto' ? 'dark' : (cur === 'dark' ? 'light' : 'auto');
  setTheme(next);
  toast(t('主题已切换：{0}', t(next === 'dark' ? '深色' : next === 'light' ? '浅色' : '跟随系统')));
}
document.querySelectorAll('#themeSeg button').forEach(b => b.addEventListener('click', () => setTheme(b.dataset.theme)));
setTheme(localStorage.getItem('localmcp-admin-theme') || localStorage.getItem('lmcp_ui_theme') || 'auto');

setInterval(() => {
  if (!state.data || state.clientStopped) return;
  const elapsed = (Date.now() - state.uptimeFetchedAt) / 1000;
  document.getElementById('mUptime').textContent = formatUptime(state.uptimeBase + elapsed);
}, 1000);

renderLangSelectors();
applyI18n(document.body);
renderTunnel();
loadAll(false);
var skydivePollTimer = null;
var skydiveLoadedOnce = false;
var skydiveLastSnap = null;

async function loadSkydiveState(loadModels) {
  try {
    var r = await api('/api/ui/skydive/state');
    if (r && r.skydive) {
      renderSkydiveSnapshot(r.skydive, !skydiveLoadedOnce, r.topology || null);
      skydiveLoadedOnce = true;
    }
    if (loadModels) {
      var base = document.getElementById('skydiveBaseUrlInput')?.value || '';
      var q = base ? ('?baseUrl=' + encodeURIComponent(base)) : '';
      var mr = await api('/api/ui/skydive/models' + q);
      renderSkydiveModels(mr);
    }
  } catch (e) {
    toast(e.message || '加载 Skydive 子系统状态失败', true);
  }
}

function renderSkydiveModels(mr) {
  var sel = document.getElementById('skydiveModelSelect');
  var tSel = document.getElementById('skydiveTranscribeModelSelect');
  var tag = document.getElementById('skydiveMagpieTag');
  if (!sel || !mr) return;
  var vList = mr.models || [];
  var aList = mr.transcribeModels || [];
  var pp = mr.pluginProviders || {};
  if (tag) {
    if (mr.pluginReady) {
      tag.textContent = '内置 Magpie 插件就绪 · ' + vList.length + ' 视觉 / ' + aList.length + ' 转写模型 (无需 Magpie)';
      tag.className = 'tag ok';
    } else if (mr.gatewayReachable) {
      tag.textContent = '外部网关在线 · ' + vList.length + ' 个视觉模型';
      tag.className = 'tag ok';
    } else {
      tag.textContent = '纯 MCP 零配置直驱就绪 (无 Magpie 独立运行)';
      tag.className = 'tag ok';
    }
  }
  updateSkydiveStandaloneCards(pp, !!mr.gatewayReachable, mr.baseUrl || '');

  var cur = document.getElementById('skydiveModelInput')?.value || '';
  var html = '<option value="">自动选择首个可用内置插件或网关视觉模型</option>';
  for (var i = 0; i < vList.length; i++) {
    var m = vList[i];
    var selAttr = (m.id === cur) ? ' selected' : '';
    var freeNote = m.free ? ' · Free' : '';
    html += '<option value="' + esc(m.id) + '"' + selAttr + '>' + esc(m.label || m.id) + ' [' + esc(m.mode || 'direct') + freeNote + ']</option>';
  }
  sel.innerHTML = html;

  if (tSel) {
    var curT = document.getElementById('skydiveTranscribeModelInput')?.value || '';
    var thtml = '<option value="">自动优先内置插件 ASR，无插件时回退本机离线识别</option>';
    for (var j = 0; j < aList.length; j++) {
      var tm = aList[j];
      var tAttr = (tm.id === curT) ? ' selected' : '';
      thtml += '<option value="' + esc(tm.id) + '"' + tAttr + '>' + esc(tm.label || tm.id) + ' (' + esc(tm.id) + ')</option>';
    }
    tSel.innerHTML = thtml;
  }
}

function updateSkydiveStandaloneCards(pp, gwReachable, baseUrl) {
  pp = pp || {};
  var pTag = document.getElementById('skydiveModePluginTag');
  var pDesc = document.getElementById('skydiveModePluginDesc');
  if (pTag) {
    if ((pp.signedInProviders || 0) > 0 && ((pp.visionModels || 0) > 0 || (pp.transcribeModels || 0) > 0)) {
      pTag.textContent = '已就绪 (' + (pp.signedInProviders || 0) + ' 个服务商)';
      pTag.className = 'tag ok';
    } else if ((pp.installedProviders || 0) > 0) {
      pTag.textContent = '已安装 ' + pp.installedProviders + ' 个 · 待登录';
      pTag.className = 'tag warn';
    } else {
      pTag.textContent = '可一键安装';
      pTag.className = 'tag';
    }
  }
  if (pDesc && (pp.signedInProviders || 0) > 0) {
    var names = (pp.providerNames || []).join('、') || '内置插件';
    pDesc.innerHTML = '<strong>当前已独立激活：' + esc(names) + '</strong>（共 <strong>' + (pp.visionModels || 0) + '</strong> 个视觉工具模型、<strong>' + (pp.transcribeModels || 0) + '</strong> 个语音转写模型' + (pp.defaultAsrModel ? ('，默认 ASR：<span class="mono">' + esc(pp.defaultAsrModel) + '</span>') : '') + '）。<strong>即使本机未安装 Magpie 亦可直接运行！</strong>';
  }
  var gTag = document.getElementById('skydiveModeGatewayTag');
  if (gTag) {
    if (gwReachable) {
      var isDef = !baseUrl || baseUrl.indexOf('127.0.0.1:3425') >= 0;
      gTag.textContent = isDef ? '检测到本机 3425 网关' : '自定义网关在线';
      gTag.className = 'tag ok';
    } else {
      gTag.textContent = '未启用 (无需开启)';
      gTag.className = 'tag';
    }
  }
}

function renderSkydiveSnapshot(snap, fillInputs, topo) {
  skydiveLastSnap = snap;
  var cbTripped = !!snap.circuitBreaker;
  var directVoiceLive = !!snap.directVoice;
  var sessionLive = !!(snap.state && snap.state !== 'idle' && snap.state !== 'ended' && snap.state !== 'listening');

  var navBadge = document.getElementById('navSkydiveBadge');
  if (navBadge) {
    navBadge.textContent = cbTripped ? '已熔断' : (directVoiceLive ? '监听中' : (sessionLive ? '运行中' : '就绪'));
    navBadge.style.color = cbTripped ? 'var(--err)' : '';
  }

  var stTag = document.getElementById('skydiveStateTag');
  if (stTag) {
    if (cbTripped) {
      stTag.textContent = '已紧急熔断 (' + (snap.circuitReason || 'manual') + ')';
      stTag.className = 'tag warn';
    } else if (directVoiceLive) {
      stTag.textContent = 'MCP 实时语音监听中' + (snap.muted ? ' (已静音)' : '');
      stTag.className = snap.muted ? 'tag warn' : 'tag ok';
    } else if (sessionLive) {
      stTag.textContent = '子回路: ' + snap.state + (snap.activeModel ? (' · ' + snap.activeModel) : '');
      stTag.className = (snap.state === 'reviewing' || snap.state === 'paused' || snap.state === 'yielding') ? 'tag warn' : 'tag ok';
    } else {
      stTag.textContent = 'MCP 屏幕+语音零配置直驱就绪';
      stTag.className = 'tag ok';
    }
  }

  var cbTag = document.getElementById('skydiveCircuitTag');
  var cbBtn = document.getElementById('skydiveCircuitBtn');
  if (cbTag) {
    cbTag.textContent = cbTripped ? ('熔断锁定中' + (snap.circuitReason ? (' · ' + snap.circuitReason) : '')) : '未熔断';
    cbTag.className = cbTripped ? 'tag warn' : 'tag ok';
  }
  if (cbBtn) {
    if (cbTripped) {
      cbBtn.textContent = '解除紧急熔断 (恢复桌面控制)';
      cbBtn.className = 'btn sm primary';
    } else {
      cbBtn.textContent = '一键紧急熔断 (阻断桌面注入)';
      cbBtn.className = 'btn sm danger-solid';
    }
  }

  var mgTag = document.getElementById('skydiveMagpieTag');
  var pp = snap.pluginProviders || {};
  updateSkydiveStandaloneCards(pp, !!snap.magpieDetected, (snap.settings && snap.settings.baseUrl) || '');
  if (mgTag) {
    if ((pp.signedInProviders || 0) > 0 && ((pp.visionModels || 0) > 0 || (pp.transcribeModels || 0) > 0)) {
      mgTag.textContent = '内置 Magpie 插件就绪 (' + (pp.visionModels || 0) + ' 视觉 / ' + (pp.transcribeModels || 0) + ' 转写 · 无需 Magpie)';
      mgTag.className = 'tag ok';
    } else if (snap.magpieDetected) {
      mgTag.textContent = '外部网关在线';
      mgTag.className = 'tag ok';
    } else {
      mgTag.textContent = '纯 MCP 零配置直驱就绪 (无 Magpie 独立运行)';
      mgTag.className = 'tag ok';
    }
  }

  var hwDisp = document.getElementById('skydiveHwDisplays');
  if (hwDisp) {
    var dList = (topo && Array.isArray(topo.displays)) ? topo.displays : (snap.displays || []);
    if (dList.length === 0) {
      hwDisp.textContent = '未检测到活动物理显示器';
    } else {
      var stripTxt = dList.length > 1 ? ' · 多屏 128px 缩略条自动激活' : ' · 单屏直驱 (支持 include_strip 强制开启)';
      hwDisp.textContent = dList.length + ' 台显示器 (' + dList.map(function(d) {
        var rw = d.frameWidth || d.w || (d.rect && d.rect.w) || 0;
        var rh = d.frameHeight || d.h || (d.rect && d.rect.h) || 0;
        return '#' + d.id + ' ' + rw + 'x' + rh + (d.main ? '*' : '');
      }).join(', ') + ')' + stripTxt;
    }
  }

  var hwGrants = document.getElementById('skydiveHwGrants');
  var mh = snap.micHealth || {};
  var micNeedsUnmute = !!(mh.supported && (mh.endpointMuted || (typeof mh.endpointVolume === 'number' && mh.endpointVolume < 0.05)));
  if (hwGrants) {
    var gArr = Array.isArray(snap.grants) ? snap.grants : [];
    var micDesc = gArr[2] || '-';
    if (mh.deviceCount === 0) micDesc = '无录音设备';
    else if (mh.privacyAllowed === false) micDesc = '系统隐私已禁用';
    else if (mh.supported && mh.endpointMuted) micDesc = '系统已静音 (muted)';
    else if (mh.supported && typeof mh.endpointVolume === 'number') micDesc = '就绪 (' + Math.round(mh.endpointVolume * 100) + '%' + (mh.deviceName ? (' · ' + mh.deviceName) : '') + ')';
    hwGrants.textContent = '录屏: ' + (gArr[0] || '-') + ' · 辅助/键鼠: ' + (gArr[1] || '-') + ' · 麦克风: ' + micDesc;
  }
  var hwUnmuteBtn = document.getElementById('skydiveHwUnmuteBtn');
  if (hwUnmuteBtn) hwUnmuteBtn.style.display = micNeedsUnmute ? '' : 'none';
  var micBanner = document.getElementById('skydiveMicIssueBanner');
  var micBannerTxt = document.getElementById('skydiveMicIssueText');
  var bannerUnmuteBtn = document.getElementById('skydiveBannerUnmuteBtn');
  if (micBanner) {
    if (mh.issue) {
      micBanner.style.display = 'flex';
      if (micBannerTxt) micBannerTxt.textContent = mh.issue + (mh.deviceName ? (' [' + mh.deviceName + ']') : '');
      if (bannerUnmuteBtn) bannerUnmuteBtn.style.display = micNeedsUnmute ? '' : 'none';
    } else {
      micBanner.style.display = 'none';
    }
  }

  var hwGuards = document.getElementById('skydiveHwGuards');
  if (hwGuards) {
    var yieldState = snap.humanYielding ? '人类正在操控键鼠 (自动礼让中)' : (snap.tapActive ? '物理键鼠监听已激活' : '按需自动挂载监听');
    var inkState = snap.showsDrawings ? '屏幕透明墨迹显示中' : '无屏幕墨迹残留';
    hwGuards.textContent = yieldState + ' · ' + inkState;
  }

  var hwRun = document.getElementById('skydiveHwRuntime');
  if (hwRun) {
    if (cbTripped) {
      hwRun.textContent = '桌面注入与语音已被紧急熔断阻断';
    } else if (directVoiceLive) {
      hwRun.textContent = 'MCP 零配置实时语音监听中' + (snap.muted ? ' (已静音)' : ' · 声纹与防回声守护中');
    } else if (sessionLive) {
      hwRun.textContent = '委派子回路运行中: ' + snap.state + (snap.activeModel ? (' (' + snap.activeModel + ')') : '');
    } else {
      hwRun.textContent = 'MCP 屏幕+语音零配置直驱就绪 · 无需配置本地模型';
    }
  }

  var approveBtn = document.getElementById('skydiveApproveBtn');
  var rejectBtn = document.getElementById('skydiveRejectBtn');
  var pauseBtn = document.getElementById('skydivePauseBtn');
  var resumeBtn = document.getElementById('skydiveResumeBtn');
  var stopSubBtn = document.getElementById('skydiveStopSubloopBtn');
  var muteBtn = document.getElementById('skydiveMuteBtn');
  var heardBox = document.getElementById('skydiveLastHeardBox');

  var reviewing = snap.state === 'reviewing';
  if (approveBtn) approveBtn.style.display = reviewing ? '' : 'none';
  if (rejectBtn) rejectBtn.style.display = reviewing ? '' : 'none';
  if (pauseBtn) pauseBtn.style.display = (sessionLive && snap.state !== 'paused') ? '' : 'none';
  if (resumeBtn) resumeBtn.style.display = (snap.state === 'paused') ? '' : 'none';
  if (stopSubBtn) {
    stopSubBtn.style.display = (sessionLive || directVoiceLive) ? '' : 'none';
    stopSubBtn.textContent = directVoiceLive ? '停止语音监听' : '终止子回路';
  }
  if (muteBtn) {
    if ((sessionLive || directVoiceLive) && snap.voice) {
      muteBtn.style.display = '';
      muteBtn.textContent = snap.muted ? '取消静音' : '静音麦克风';
    } else {
      muteBtn.style.display = 'none';
    }
  }
  var hud = snap.hud || {};
  renderSkydiveLocalASR(snap.localNeuralAsr || null);
  var hudToggleBtn = document.getElementById('skydiveHudToggleBtn');
  if (hudToggleBtn) {
    hudToggleBtn.textContent = hud.visible ? '隐藏桌面悬浮窗' : '显示桌面悬浮窗';
  }
  var hudRecBtn = document.getElementById('skydiveHudRecBtn');
  if (hudRecBtn) {
    hudRecBtn.textContent = hud.recording ? '● 关闭麦克风录音' : '○ 开启麦克风录音';
    hudRecBtn.className = hud.recording ? 'btn sm primary' : 'btn sm';
  }
  if (heardBox) {
    var msgParts = [];
    if (hud.livePartial) msgParts.push('胶囊实时流式字幕：“' + hud.livePartial + '”');
    if (snap.lastHeard) msgParts.push('最近声纹放行语音：“' + snap.lastHeard + '”');
    if (snap.lastReflexAction) msgParts.push('最近本机亚秒级直执：' + snap.lastReflexAction);
    if (hud.modelReply) msgParts.push('悬浮窗当前提示：“' + hud.modelReply + '”');
    if (msgParts.length > 0) {
      heardBox.style.display = '';
      heardBox.textContent = msgParts.join('  |  ');
    } else {
      heardBox.style.display = 'none';
    }
  }

  var vp = snap.voiceprint || {};
  var ag = snap.audioGuard || {};
  var vpEngineTag = document.getElementById('skydiveVoiceEngineTag');
  var vpTag = document.getElementById('skydiveVoiceprintTag');
  var sysTag = document.getElementById('skydiveSysAudioTag');
  var legacyBanner = document.getElementById('skydiveLegacyVoiceBanner');
  var progTxt = document.getElementById('skydiveEnrollProgressText');
  var step1Btn = document.getElementById('skydiveEnrollHostBtn');
  var step2Btn = document.getElementById('skydiveAppendStep2Btn');
  var appendBtn = document.getElementById('skydiveAppendVoiceBtn');
  var verifyHostBtn = document.getElementById('skydiveVerifyHostBtn');
  var verifyBrowserBtn = document.getElementById('skydiveVerifyBrowserBtn');
  var step1Badge = document.getElementById('skydiveStep1Badge');
  var step2Badge = document.getElementById('skydiveStep2Badge');
  var step3Badge = document.getElementById('skydiveStep3Badge');
  var clearBtn = document.getElementById('skydiveClearVoiceBtn');
  var teleBox = document.getElementById('skydiveGuardTelemetryBox');
  var isNeuralProfile = vp.enrolled && vp.engine && vp.engine.indexOf('campplus') >= 0;
  var sc = vp.enrolled ? (vp.sampleCount || 1) : 0;

  if (vpEngineTag) {
    if (isNeuralProfile) {
      vpEngineTag.textContent = '3D-Speaker CAM++ · ' + (vp.embeddingDim || 192) + '维 (' + (vp.prototypeCount || 1) + ' 原型)';
      vpEngineTag.className = 'tag ok';
    } else if (vp.enrolled && vp.legacyProfile) {
      vpEngineTag.textContent = '旧版 68维 MFCC (待重录升级 CAM++)';
      vpEngineTag.className = 'tag warn';
    } else if (vp.neuralReady) {
      vpEngineTag.textContent = '3D-Speaker CAM++ 192维引擎就绪';
      vpEngineTag.className = 'tag ok';
    } else {
      vpEngineTag.textContent = vp.engineLabel || '本地声纹引擎';
      vpEngineTag.className = 'tag';
    }
  }
  if (legacyBanner) {
    legacyBanner.style.display = (vp.enrolled && vp.legacyProfile) ? '' : 'none';
  }
  if (vpTag) {
    if (vp.enrolled) {
      var pitchInfo = vp.meanPitchHz ? (' · 基频 ' + Math.round(vp.meanPitchHz) + 'Hz') : '';
      vpTag.textContent = (ag.voiceLockActive ? '声纹锁已激活' : '已录入声纹 (锁未开)') + ' · ' + sc + ' 步样本' + pitchInfo;
      vpTag.className = (ag.voiceLockActive && !vp.legacyProfile) ? 'tag ok' : 'tag warn';
    } else if (ag.voiceLockEnabled) {
      vpTag.textContent = '声纹锁已勾选 · 待录入音色';
      vpTag.className = 'tag warn';
    } else {
      vpTag.textContent = '未录入音色';
      vpTag.className = 'tag';
    }
  }
  if (progTxt) {
    if (!vp.enrolled) {
      progTxt.textContent = '当前未录入：建议依次完成第 1 → 2 → 3 步录入（共 13 秒），覆盖长句与短口令';
    } else if (vp.legacyProfile) {
      progTxt.textContent = '当前为旧版 68 维单步样本：请先点「重录第 1 步」切换至 192 维 CAM++ 深度声纹';
    } else {
      var doneSteps = Math.min(3, sc);
      progTxt.textContent = '已完成 ' + doneSteps + '/3 步（累计 ' + sc + ' 段样本 · ' + (vp.prototypeCount || 1) + ' 个长/短句原型 · 有效人声 ' + (vp.totalVoicedSec || 0) + 's）' + (sc < 3 ? ' — 建议继续补齐剩余步骤' : ' — 多原型声纹建模已达最佳状态');
    }
  }
  if (step1Badge) {
    step1Badge.textContent = (!vp.enrolled || vp.legacyProfile) ? '第 1 步必录' : '已完成 ✓';
    step1Badge.className = (!vp.enrolled || vp.legacyProfile) ? 'tag warn' : 'tag ok';
  }
  if (step2Badge) {
    step2Badge.textContent = (!vp.enrolled || vp.legacyProfile) ? '待第 1 步后' : (sc >= 2 ? '已完成 ✓' : '推荐下一步');
    step2Badge.className = (!vp.enrolled || vp.legacyProfile) ? 'tag' : (sc >= 2 ? 'tag ok' : 'tag warn');
  }
  if (step3Badge) {
    step3Badge.textContent = (!vp.enrolled || vp.legacyProfile) ? '待第 1 步后' : (sc >= 3 ? '已完成 ✓' : '建议补采');
    step3Badge.className = (!vp.enrolled || vp.legacyProfile) ? 'tag' : (sc >= 3 ? 'tag ok' : 'tag warn');
  }
  if (step1Btn) {
    step1Btn.textContent = vp.enrolled ? '重录第 1 步重置模板 (5秒)' : '录第 1 步建立基准 (5秒)';
    step1Btn.className = (!vp.enrolled || vp.legacyProfile) ? 'btn sm primary' : 'btn sm';
  }
  if (step2Btn) {
    step2Btn.disabled = !vp.enrolled || !!vp.legacyProfile;
    step2Btn.className = (vp.enrolled && !vp.legacyProfile && sc === 1) ? 'btn sm primary' : 'btn sm';
  }
  if (appendBtn) {
    appendBtn.disabled = !vp.enrolled || !!vp.legacyProfile;
    appendBtn.className = (vp.enrolled && !vp.legacyProfile && sc === 2) ? 'btn sm primary' : 'btn sm';
  }
  if (verifyHostBtn) verifyHostBtn.disabled = !vp.enrolled;
  if (verifyBrowserBtn) verifyBrowserBtn.disabled = !vp.enrolled;
  if (clearBtn) clearBtn.style.display = vp.enrolled ? '' : 'none';
  if (sysTag) {
    if (!ag.systemAudioGuard) {
      sysTag.textContent = '系统外放防误听已关闭';
      sysTag.className = 'tag';
    } else if (!ag.systemAudioSupported) {
      sysTag.textContent = '外放防误听 (当前平台仅声纹过滤)';
      sysTag.className = 'tag';
    } else if ((ag.systemAudioLevel || 0) >= 0.025) {
      sysTag.textContent = '检测到系统外放 · 峰值 ' + Math.round((ag.systemAudioLevel || 0) * 100) + '%';
      sysTag.className = 'tag warn';
    } else {
      sysTag.textContent = '系统外放防误听守护中';
      sysTag.className = 'tag ok';
    }
  }
  if (teleBox) {
    var tParts = [];
    if (ag.lastVerifyReason) {
      tParts.push(ag.lastVerifyReason);
    } else if (vp.enrolled) {
      tParts.push('声纹模板就绪（有效语音累计 ' + (vp.totalVoicedSec || 0) + 's）');
    } else {
      tParts.push('尚未录入本人声纹模板');
    }
    tParts.push('放行 ' + (ag.acceptedUtterances || 0) + ' 次');
    tParts.push('拦截异音色 ' + (ag.rejectedUtterances || 0) + ' 次');
    if (ag.systemAudioSupported) {
      tParts.push('抑制外放串音 ' + (ag.systemAudioSuppressed || 0) + ' 帧');
    }
    teleBox.textContent = tParts.join(' · ');
  }

  var errBox = document.getElementById('skydiveErrorBox');
  if (errBox) {
    if (snap.error) {
      errBox.style.display = '';
      errBox.textContent = snap.error;
    } else {
      errBox.style.display = 'none';
    }
  }

  var dispSel = document.getElementById('skydiveDisplaySelect');
  if (dispSel) {
    var wantedDisp = String((snap.settings && snap.settings.display) || 0);
    var dhtml = '<option value="0"' + (wantedDisp === '0' ? ' selected' : '') + '>自动多屏 / 主显示器 (0)</option>';
    if (Array.isArray(snap.displays)) {
      for (var i = 0; i < snap.displays.length; i++) {
        var d = snap.displays[i];
        var did = String(d.id || 0);
        if (did === '0') continue;
        var rw = (d.w || (d.rect && d.rect.w) || 0);
        var rh = (d.h || (d.rect && d.rect.h) || 0);
        dhtml += '<option value="' + esc(did) + '"' + (did === wantedDisp ? ' selected' : '') + '>显示器 #' + esc(did) + ' (' + rw + 'x' + rh + (d.main ? ' · 主屏' : '') + ')</option>';
      }
    }
    dispSel.innerHTML = dhtml;
  }

  if (fillInputs && snap.settings) {
    var s = snap.settings;
    var bu = document.getElementById('skydiveBaseUrlInput');
    if (bu) bu.value = s.baseUrl || '';
    var mi = document.getElementById('skydiveModelInput');
    if (mi) mi.value = s.model || '';
    var ms = document.getElementById('skydiveModeSelect');
    if (ms) ms.value = s.mode || 'auto';
    var sp = document.getElementById('skydiveSpeedSelect');
    if (sp) sp.value = s.speed || 'balanced';
    var ac = document.getElementById('skydiveAccountInput');
    if (ac) ac.value = s.account || '';
    var tmi = document.getElementById('skydiveTranscribeModelInput');
    if (tmi) tmi.value = s.transcribeModel || '';
    var ins = document.getElementById('skydiveInstructionsInput');
    if (ins) ins.value = s.instructions || '';
    var vc = document.getElementById('skydiveVoiceCheck');
    if (vc) vc.checked = !!s.voice;
    var vlc = document.getElementById('skydiveVoiceLockCheck');
    if (vlc) vlc.checked = !!s.voiceLock;
    var vtr = document.getElementById('skydiveVoiceThresholdRange');
    if (vtr) {
      var thVal = (typeof s.voiceThreshold === 'number' && s.voiceThreshold >= 0.5) ? s.voiceThreshold : 0.78;
      vtr.value = thVal.toFixed(2);
      updateSkydiveThresholdLabel(thVal);
    }
    var sag = document.getElementById('skydiveSystemAudioGuardCheck');
    if (sag) sag.checked = s.systemAudioGuard !== false;
    var vtc = document.getElementById('skydiveVoiceTranscribeCheck');
    if (vtc) vtc.checked = !!s.voiceTranscribe;
    var hudc = document.getElementById('skydiveHudCheck');
    if (hudc) hudc.checked = s.hud !== false;
    var rem = document.getElementById('skydiveRememberCheck');
    if (rem) rem.checked = s.remember !== false;
    var hwc = document.getElementById('skydiveHideWindowsCheck');
    if (hwc) hwc.checked = !!s.hideWindows;
    var kt = document.getElementById('skydiveKeySavedTag');
    if (kt) kt.style.display = s.hasApiKey ? '' : 'none';
  }

  var box = document.getElementById('skydiveStepsBox');
  if (box) {
    var lines = [];
    lines.push('Subsystem: Skydive MCP Chassis | Platform: ' + (snap.platform || '-') + ' | CircuitBreaker: ' + (cbTripped ? ('TRIPPED (' + (snap.circuitReason || 'manual') + ')') : 'normal') + ' | HumanYielding: ' + (snap.humanYielding ? 'yes' : 'no') + ' | ScreenInk: ' + (snap.showsDrawings ? 'active' : 'clear') + ' | HideWindows: ' + (snap.hideWindows ? 'on' : 'off (default)'));
    if (topo && Array.isArray(topo.displays) && topo.displays.length > 0) {
      lines.push('Displays & Frame Mapping: ' + topo.displays.map(function(d) {
        var r = d.rect || {};
        return '#' + d.id + ' desktop=(' + (r.x || 0) + ',' + (r.y || 0) + ' ' + (r.w || 0) + 'x' + (r.h || 0) + ') -> frame=' + d.frameWidth + 'x' + d.frameHeight + (d.stripWidth ? (' (strip=' + d.stripWidth + 'px)') : '') + (d.main ? ' [main]' : '');
      }).join(' | '));
    } else if (Array.isArray(snap.displays)) {
      lines.push('Displays: ' + snap.displays.map(function(d) {
        var rw = (d.w || (d.rect && d.rect.w) || 0);
        var rh = (d.h || (d.rect && d.rect.h) || 0);
        return '#' + d.id + ' ' + rw + 'x' + rh + (d.main ? '*' : '');
      }).join(', '));
    }
    if (sessionLive && snap.prompt) {
      lines.push('Active Delegated Sub-loop: state=' + snap.state + ' | prompt=' + snap.prompt);
    }
    if (Array.isArray(snap.steps) && snap.steps.length > 0) {
      lines.push('');
      for (var j = 0; j < snap.steps.length; j++) {
        var st = snap.steps[j];
        lines.push('[Sub-loop Step ' + st.step + '] look=' + st.lookMs + 'ms think=' + st.thinkMs + 'ms act=' + st.actMs + 'ms | ' + ((st.did || []).join(', ') || 'observe'));
        if (st.say) lines.push('  Summary: ' + st.say);
        if (st.error) lines.push('  Error: ' + st.error);
      }
    }
    box.textContent = lines.join('\n');
  }

  var asrInstalling = !!(snap.localNeuralAsr && snap.localNeuralAsr.installing);
  var active = asrInstalling || snap.state === 'connecting' || snap.state === 'working' || snap.state === 'yielding' || snap.state === 'reviewing' || (sessionLive && snap.voice);
  if (active && !skydivePollTimer) {
    skydivePollTimer = setInterval(function() {
      var sec = document.getElementById('sec-skydive');
      if (!sec || !sec.classList.contains('active')) {
        clearInterval(skydivePollTimer);
        skydivePollTimer = null;
        return;
      }
      loadSkydiveState(false);
    }, 900);
  } else if (!active && skydivePollTimer) {
    clearInterval(skydivePollTimer);
    skydivePollTimer = null;
  }
}

async function saveSkydiveConfig() {
  try {
    var payload = {
      baseUrl: document.getElementById('skydiveBaseUrlInput')?.value || '',
      apiKey: document.getElementById('skydiveApiKeyInput')?.value || '',
      account: document.getElementById('skydiveAccountInput')?.value || '',
      model: document.getElementById('skydiveModelInput')?.value || '',
      transcribeModel: document.getElementById('skydiveTranscribeModelInput')?.value || '',
      mode: document.getElementById('skydiveModeSelect')?.value || 'auto',
      speed: document.getElementById('skydiveSpeedSelect')?.value || 'balanced',
      display: parseInt(document.getElementById('skydiveDisplaySelect')?.value || '0', 10) || 0,
      voice: !!document.getElementById('skydiveVoiceCheck')?.checked,
      voiceTranscribe: !!document.getElementById('skydiveVoiceTranscribeCheck')?.checked,
      voiceLock: !!document.getElementById('skydiveVoiceLockCheck')?.checked,
      voiceThreshold: parseFloat(document.getElementById('skydiveVoiceThresholdRange')?.value || '0.78') || 0.78,
      systemAudioGuard: !!document.getElementById('skydiveSystemAudioGuardCheck')?.checked,
      remember: !!document.getElementById('skydiveRememberCheck')?.checked,
      hideWindows: !!document.getElementById('skydiveHideWindowsCheck')?.checked,
      hud: !!document.getElementById('skydiveHudCheck')?.checked,
      instructions: document.getElementById('skydiveInstructionsInput')?.value || ''
    };
    var r = await api('/api/ui/skydive/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload)
    });
    var keyEl = document.getElementById('skydiveApiKeyInput');
    if (keyEl) keyEl.value = '';
    if (r && r.skydive) renderSkydiveSnapshot(r.skydive, true, r.topology || null);
    await loadSkydiveState(true);
    toast('已保存 Skydive 子系统配置');
  } catch (e) {
    toast(e.message || '保存失败', true);
  }
}

async function unmuteSkydiveMic() {
  try {
    var r = await api('/api/ui/skydive/mic/unmute', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: '{}'
    });
    if (r && r.skydive) renderSkydiveSnapshot(r.skydive, false, r.topology || null);
    toast('已解除系统麦克风静音');
  } catch (e) {
    toast(e.message || '解除麦克风静音失败', true);
  }
}

async function toggleSkydiveCircuit() {
  var snap = skydiveLastSnap;
  var nextTrip = !(snap && snap.circuitBreaker);
  try {
    var r = await api('/api/ui/skydive/circuit', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        tripped: nextTrip,
        reason: nextTrip ? 'admin_console_circuit_breaker' : ''
      })
    });
    if (r && r.skydive) renderSkydiveSnapshot(r.skydive, false, r.topology || null);
    toast(nextTrip ? '已触发桌面紧急熔断：所有桌面键鼠注入与子回路已阻断' : '已解除紧急熔断：恢复 MCP 桌面子系统控制');
  } catch (e) {
    toast(e.message || '切换紧急熔断状态失败', true);
  }
}

async function toggleSkydiveHUDWindow() {
  var snap = skydiveLastSnap;
  var curVis = !!(snap && snap.hud && snap.hud.visible);
  try {
    var r = await api('/api/ui/skydive/hud', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ visible: !curVis })
    });
    if (r && r.skydive) renderSkydiveSnapshot(r.skydive, false, r.topology || null);
    toast(!curVis ? '已在桌面显示 Skydive 交互悬浮窗' : '已隐藏 Skydive 桌面悬浮窗');
  } catch (e) {
    toast(e.message || '切换桌面悬浮窗失败', true);
  }
}

async function toggleSkydiveHUDRecording() {
  try {
    var r = await api('/api/ui/skydive/hud', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ toggleRecording: true })
    });
    if (r && r.skydive) renderSkydiveSnapshot(r.skydive, false, r.topology || null);
    var recOn = !!(r && r.hud && r.hud.recording);
    toast(recOn ? '已开启 Skydive 麦克风实时录音监听' : '已关闭 Skydive 麦克风录音');
  } catch (e) {
    toast(e.message || '切换录音状态失败', true);
  }
}

async function toggleSkydiveMute() {
  var snap = skydiveLastSnap;
  if (!snap || !snap.voice) return;
  await orderSkydive('mute', '', !snap.muted);
}

async function orderSkydive(doCmd, textVal, onVal) {
  try {
    var payload = { do: doCmd, text: textVal || '' };
    if (typeof onVal === 'boolean') payload.on = onVal;
    var r = await api('/api/ui/skydive/order', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload)
    });
    if (r && r.skydive) renderSkydiveSnapshot(r.skydive, false, r.topology || null);
    toast('已执行子系统指令: ' + doCmd);
  } catch (e) {
    toast(e.message || '操作失败', true);
  }
}

async function forgetSkydiveMemory() {
  try {
    var r = await api('/api/ui/skydive/forget', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: '{}'
    });
    if (r && r.skydive) renderSkydiveSnapshot(r.skydive, false);
    toast('已清空 Skydive 30 天任务记忆');
  } catch (e) {
    toast(e.message || '清空记忆失败', true);
  }
}

function renderSkydiveLocalASR(asr) {
  var modeTag = document.getElementById('skydiveAsrModeTag');
  if (!modeTag) return;
  asr = asr || {};
  var hotTag = document.getElementById('skydiveAsrHotTag');
  var sumEl = document.getElementById('skydiveAsrSummary');
  var rtBox = document.getElementById('skydiveAsrRuntimeBox');
  var stBox = document.getElementById('skydiveAsrStreamingBox');
  var svBox = document.getElementById('skydiveAsrSenseVoiceBox');
  var rootBox = document.getElementById('skydiveAsrRootBox');
  var instBox = document.getElementById('skydiveAsrInstallBox');
  var dualBtn = document.getElementById('skydiveAsrInstallDualBtn');
  var spkBtn = document.getElementById('skydiveAsrInstallSpeakerBtn');

  var mode = asr.activeMode || 'not_installed';
  if (mode === 'dual_streaming_sensevoice') {
    modeTag.textContent = '双通流式+SenseVoice 已就绪';
    modeTag.className = 'tag ok';
  } else if (mode === 'streaming_zipformer') {
    modeTag.textContent = '20ms 真流式已就绪';
    modeTag.className = 'tag ok';
  } else if (mode === 'sensevoice_int8') {
    modeTag.textContent = 'SenseVoiceSmall INT8 已就绪';
    modeTag.className = 'tag ok';
  } else {
    modeTag.textContent = asr.installing ? '正在下载模型...' : '待一键安装开源模型';
    modeTag.className = 'tag warn';
  }

  if (hotTag) {
    hotTag.textContent = asr.loaded ? '内存常驻热态 (0ms 首句)' : (mode !== 'not_installed' ? '按需瞬载 / 可预热' : '未加载');
    hotTag.className = asr.loaded ? 'tag ok' : 'tag';
  }
  if (sumEl && asr.activeLabel) {
    sumEl.textContent = asr.activeLabel;
  }
  if (rtBox) {
    var spkTxt = asr.speakerModelInstalled ? ' · CAM++ 192维声纹已就绪' : ' · 声纹模型待补装';
    rtBox.textContent = asr.runtimeReady
      ? ('已就绪' + (asr.runtimeVersion ? (' · v' + asr.runtimeVersion) : '') + ' (CGO_ENABLED=0' + spkTxt + ')')
      : '未安装 DLL（点击下方一键下载自动部署）';
  }
  if (spkBtn) {
    spkBtn.disabled = !!asr.installing;
    spkBtn.style.display = (!asr.speakerModelInstalled) ? '' : 'none';
  }
  if (stBox) {
    stBox.textContent = asr.streamingInstalled
      ? '已安装 · 20ms 实时胶囊字幕 + 神经端点抗噪'
      : '未安装';
  }
  if (svBox) {
    svBox.textContent = asr.senseVoiceInstalled
      ? '已安装 · 中英粤日韩 + 自动标点 / 数字 ITN'
      : '未安装';
  }
  if (rootBox && asr.rootDir) {
    rootBox.textContent = asr.rootDir;
  }
  if (dualBtn) {
    dualBtn.disabled = !!asr.installing;
    if (asr.runtimeReady && asr.streamingInstalled && asr.senseVoiceInstalled && asr.speakerModelInstalled) {
      dualBtn.textContent = '双通+CAM++声纹全套已安装 (点击校验/修复)';
      dualBtn.className = 'btn sm';
    } else {
      dualBtn.textContent = asr.installing ? '正在下载开源语音/声纹模型...' : '一键下载/升级双通极速全套 (含 3D-Speaker 声纹 · ~433 MB)';
      dualBtn.className = 'btn sm primary';
    }
  }
  if (instBox) {
    if (asr.installing || asr.installError) {
      instBox.style.display = '';
      var pct = '';
      if (asr.installBytesTotal > 0) {
        var p = Math.min(100, Math.round((asr.installBytesDone * 100) / asr.installBytesTotal));
        var mbDone = (asr.installBytesDone / 1048576).toFixed(1);
        var mbTot = (asr.installBytesTotal / 1048576).toFixed(1);
        pct = ' [' + p + '% · ' + mbDone + ' / ' + mbTot + ' MB]';
      }
      instBox.textContent = (asr.installStep || '正在下载...') + pct;
      instBox.style.color = asr.installError ? 'var(--err)' : '';
    } else {
      instBox.style.display = 'none';
    }
  }
}

async function installSkydiveLocalASR(preset) {
  try {
    var r = await api('/api/ui/skydive/asr', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ action: 'install', preset: preset || 'dual' })
    });
    if (r && r.asr) renderSkydiveLocalASR(r.asr);
    await loadSkydiveState(false);
    toast('已启动开源 Sherpa-ONNX 语音引擎国内高速源后台安装');
  } catch (e) {
    toast(e.message || '启动安装失败', true);
  }
}

async function prewarmSkydiveLocalASR() {
  try {
    var r = await api('/api/ui/skydive/asr', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ action: 'prewarm' })
    });
    if (r && r.asr) renderSkydiveLocalASR(r.asr);
    setTimeout(function() { loadSkydiveState(false); }, 600);
    toast('已触发本机开源神经语音引擎内存预热');
  } catch (e) {
    toast(e.message || '预热失败', true);
  }
}

async function benchmarkSkydiveLocalASR() {
  var box = document.getElementById('skydiveAsrBenchBox');
  var btn = document.getElementById('skydiveAsrBenchBtn');
  if (box) {
    box.style.display = '';
    box.textContent = '正在本机 CPU 上执行 20ms 流式步进 + SenseVoiceSmall INT8 真实语音基准测试...';
  }
  if (btn) btn.disabled = true;
  try {
    var r = await api('/api/ui/skydive/asr', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ action: 'benchmark' })
    });
    if (r && r.asr) renderSkydiveLocalASR(r.asr);
    var b = (r && r.benchmark) || {};
    if (box) {
      var speedup = b.rtf > 0 ? (' (' + (1 / b.rtf).toFixed(1) + 'x 实时倍率)') : '';
      var stepInfo = b.streamingStepMs ? (' · 20ms 流式帧单步耗时: ' + b.streamingStepMs + ' ms') : '';
      var txtInfo = b.transcript ? ('\n实测识别输出: “' + b.transcript + '”') : '';
      box.textContent = '实测通过 · 引擎: ' + (b.engine || '-') + (b.runtimeVersion ? (' (v' + b.runtimeVersion + ')') : '')
        + ' | 样本时长: ' + (b.audioDurationMs || 0) + ' ms | 进程内总解码延迟: ' + (b.finalDecodeMs || 0) + ' ms | RTF: ' + (b.rtf || 0) + speedup + stepInfo + txtInfo;
      box.style.color = '';
    }
    toast('本机开源神经语音实测完成: ' + (b.finalDecodeMs || 0) + ' ms (RTF ' + (b.rtf || 0) + ')');
  } catch (e) {
    if (box) {
      box.textContent = '基准测试未通过: ' + (e.message || '请先点击左侧按钮一键下载开源语音模型');
      box.style.color = 'var(--err)';
    }
    toast(e.message || '基准测试失败', true);
  } finally {
    if (btn) btn.disabled = false;
  }
}

function updateSkydiveThresholdLabel(val) {
  var num = parseFloat(val);
  if (isNaN(num)) num = 0.78;
  var lbl = document.getElementById('skydiveVoiceThresholdLabel');
  if (lbl) lbl.textContent = Math.round(num * 100) + '%';
}

async function applySkydiveGuardQuick() {
  try {
    var payload = {
      voiceLock: !!document.getElementById('skydiveVoiceLockCheck')?.checked,
      voiceThreshold: parseFloat(document.getElementById('skydiveVoiceThresholdRange')?.value || '0.78') || 0.78,
      systemAudioGuard: !!document.getElementById('skydiveSystemAudioGuardCheck')?.checked,
      voiceTranscribe: !!document.getElementById('skydiveVoiceTranscribeCheck')?.checked,
      hud: !!document.getElementById('skydiveHudCheck')?.checked
    };
    var r = await api('/api/ui/skydive/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload)
    });
    if (r && r.skydive) renderSkydiveSnapshot(r.skydive, true, r.topology || null);
  } catch (e) {
    toast(e.message || '更新声纹防误听配置失败', true);
  }
}

function renderSkydiveVoiceVerifyResult(v, errMsg) {
  var box = document.getElementById('skydiveVoiceVerifyBox');
  if (!box) return;
  box.style.display = '';
  if (errMsg && (!v || !v.ok)) {
    box.style.borderColor = 'var(--err-border,var(--border))';
    box.style.color = 'var(--err)';
    box.textContent = '声纹自测未通过：' + errMsg;
    return;
  }
  v = v || {};
  var simPct = ((v.similarity || 0) * 100).toFixed(1);
  var thrPct = Math.round((v.threshold || 0.78) * 100);
  var badge = v.passed ? '✅ 本人音色匹配通过' : '⚠️ 低于当前拦截阈值';
  var txtLine = v.transcript ? ('\n识别文本预览：“' + v.transcript + '”（自测模式已自动挂起桌面动作）') : '';
  box.style.borderColor = v.passed ? 'var(--ok-border,var(--border))' : 'var(--warn-border,var(--err-border))';
  box.style.color = v.passed ? '' : 'var(--err)';
  box.textContent = badge + ' · 校准相似度: ' + simPct + '% (当前阈值 ' + thrPct + '%) | CAM++ 原始余弦: ' + (v.rawCosine !== undefined ? Number(v.rawCosine).toFixed(4) : '-')
    + ' | 有效人声: ' + (v.voicedSec || 0) + 's | 声纹推理: ' + (v.inferMs || 0) + ' ms | 引擎: ' + (v.engineLabel || v.engine || '-') + txtLine;
}

async function enrollSkydiveVoiceStep(stepNum, seconds, appendSample) {
  var btnId = stepNum === 1 ? 'skydiveEnrollHostBtn' : (stepNum === 2 ? 'skydiveAppendStep2Btn' : 'skydiveAppendVoiceBtn');
  var btn = document.getElementById(btnId);
  var origText = btn ? btn.textContent : '';
  var left = seconds || 4;
  var timer = null;
  try {
    var mh = skydiveLastSnap && skydiveLastSnap.micHealth;
    if (mh && mh.supported && (mh.endpointMuted || (typeof mh.endpointVolume === 'number' && mh.endpointVolume < 0.05))) {
      await api('/api/ui/skydive/mic/unmute', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: '{}'
      });
    }
    if (btn) {
      btn.disabled = true;
      btn.textContent = '请朗读第 ' + stepNum + ' 步词句 (' + left + 's)...';
      timer = setInterval(function() {
        left = Math.max(1, left - 1);
        btn.textContent = '正在采集第 ' + stepNum + ' 步 (' + left + 's)...';
      }, 1000);
    }
    var r = await api('/api/ui/skydive/voiceprint/enroll', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        mode: 'host_mic',
        seconds: seconds || 4,
        appendSample: !!appendSample,
        enableLock: true
      })
    });
    if (r && r.skydive) renderSkydiveSnapshot(r.skydive, true, r.topology || null);
    var vp = (r && r.voiceprint) || {};
    toast('第 ' + stepNum + ' 步录入成功（当前 ' + (vp.prototypeCount || 1) + ' 个声纹原型，累计有效人声 ' + (vp.totalVoicedSec || 0) + 's）');
  } catch (e) {
    toast(e.message || ('第 ' + stepNum + ' 步声纹录入失败'), true);
    loadSkydiveState(false);
  } finally {
    if (timer) clearInterval(timer);
    if (btn) {
      btn.disabled = false;
      btn.textContent = origText;
    }
    if (skydiveLastSnap) renderSkydiveSnapshot(skydiveLastSnap, false, null);
  }
}

async function enrollSkydiveVoiceHost(appendSample) {
  return enrollSkydiveVoiceStep(appendSample ? 2 : 1, appendSample ? 4 : 5, !!appendSample);
}

async function verifySkydiveVoiceHost(seconds) {
  var btn = document.getElementById('skydiveVerifyHostBtn');
  var box = document.getElementById('skydiveVoiceVerifyBox');
  var origText = btn ? btn.textContent : '';
  var left = seconds || 3;
  var timer = null;
  try {
    var mh = skydiveLastSnap && skydiveLastSnap.micHealth;
    if (mh && mh.supported && (mh.endpointMuted || (typeof mh.endpointVolume === 'number' && mh.endpointVolume < 0.05))) {
      await api('/api/ui/skydive/mic/unmute', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: '{}'
      });
    }
    if (box) {
      box.style.display = '';
      box.style.color = '';
      box.textContent = '请对着麦克风随意说一句短口令（如“打开计算器”或“往下滚一点”），正在采集 ' + left + ' 秒音频并计算 3D-Speaker CAM++ 相似度...';
    }
    if (btn) {
      btn.disabled = true;
      btn.textContent = '请说测试口令 (' + left + 's)...';
      timer = setInterval(function() {
        left = Math.max(1, left - 1);
        btn.textContent = '自测录音中 (' + left + 's)...';
      }, 1000);
    }
    var r = await api('/api/ui/skydive/voiceprint/verify', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ mode: 'host_mic', seconds: seconds || 3 })
    });
    if (r && r.skydive) renderSkydiveSnapshot(r.skydive, false, r.topology || null);
    renderSkydiveVoiceVerifyResult(r && r.verify, '');
    if (r && r.verify) {
      toast((r.verify.passed ? '自测通过：' : '自测低于阈值：') + ((r.verify.similarity || 0) * 100).toFixed(1) + '%');
    }
  } catch (e) {
    renderSkydiveVoiceVerifyResult(null, e.message || '宿主机麦克风自测失败');
    toast(e.message || '声纹自测失败', true);
  } finally {
    if (timer) clearInterval(timer);
    if (btn) {
      btn.disabled = false;
      btn.textContent = origText;
    }
  }
}

async function verifySkydiveVoiceBrowser(seconds) {
  if (!navigator.mediaDevices || !navigator.mediaDevices.getUserMedia) {
    toast('当前浏览器环境不支持网页麦克风，请使用左侧「试说 3 秒自测相似度」', true);
    return;
  }
  var btn = document.getElementById('skydiveVerifyBrowserBtn');
  var box = document.getElementById('skydiveVoiceVerifyBox');
  var origText = btn ? btn.textContent : '';
  var stream = null;
  var audioCtx = null;
  var timer = null;
  var durSec = seconds || 3;
  try {
    stream = await navigator.mediaDevices.getUserMedia({
      audio: { channelCount: { ideal: 2 }, echoCancellation: false, noiseSuppression: false, autoGainControl: true }
    });
    var AC = window.AudioContext || window.webkitAudioContext;
    audioCtx = new AC();
    if (audioCtx.state === 'suspended') await audioCtx.resume();
    var src = audioCtx.createMediaStreamSource(stream);
    var inCh = Math.min(2, Math.max(1, src.channelCount || 2));
    var proc = audioCtx.createScriptProcessor(4096, inCh, inCh);
    var silentGain = audioCtx.createGain();
    silentGain.gain.value = 0;
    var leftChunks = [];
    var rightChunks = inCh === 2 ? [] : null;
    proc.onaudioprocess = function(ev) {
      leftChunks.push(new Float32Array(ev.inputBuffer.getChannelData(0)));
      if (inCh === 2 && ev.inputBuffer.numberOfChannels >= 2) {
        rightChunks.push(new Float32Array(ev.inputBuffer.getChannelData(1)));
      } else if (rightChunks) {
        rightChunks.push(new Float32Array(ev.inputBuffer.getChannelData(0)));
      }
    };
    src.connect(proc);
    proc.connect(silentGain);
    silentGain.connect(audioCtx.destination);
    window._skydiveBrowserVerifyRec = { src: src, proc: proc, silentGain: silentGain };

    var left = durSec;
    if (box) {
      box.style.display = '';
      box.style.color = '';
      box.textContent = '浏览器麦克风自测录音中 (' + left + 's)，请随意说一句指令...';
    }
    if (btn) {
      btn.disabled = true;
      btn.textContent = '浏览器自测中 (' + left + 's)...';
      timer = setInterval(function() {
        left = Math.max(1, left - 1);
        btn.textContent = '请继续说话 (' + left + 's)...';
      }, 1000);
    }
    await new Promise(function(res) { setTimeout(res, durSec * 1000 + 120); });
    proc.disconnect();
    silentGain.disconnect();
    src.disconnect();
    window._skydiveBrowserVerifyRec = null;
    if (leftChunks.length === 0) throw new Error('浏览器未采集到麦克风音频帧');
    var sr = Math.round(audioCtx.sampleRate || 48000);
    var wavB64 = encodeAudioChunksToPCM16WAVBase64(leftChunks, rightChunks, sr);
    var r = await api('/api/ui/skydive/voiceprint/verify', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ mode: 'wav', wavBase64: wavB64 })
    });
    if (r && r.skydive) renderSkydiveSnapshot(r.skydive, false, r.topology || null);
    renderSkydiveVoiceVerifyResult(r && r.verify, '');
  } catch (e) {
    renderSkydiveVoiceVerifyResult(null, e.message || '浏览器麦克风自测失败');
    toast(e.message || '浏览器麦克风自测失败', true);
  } finally {
    window._skydiveBrowserVerifyRec = null;
    if (timer) clearInterval(timer);
    if (stream) stream.getTracks().forEach(function(t) { t.stop(); });
    if (audioCtx && audioCtx.close) { try { audioCtx.close(); } catch (_) {} }
    if (btn) {
      btn.disabled = false;
      btn.textContent = origText;
    }
  }
}

function encodeAudioChunksToPCM16WAVBase64(leftChunks, rightChunks, sampleRate) {
  var channels = (rightChunks && rightChunks.length === leftChunks.length) ? 2 : 1;
  var totalFrames = 0;
  for (var i = 0; i < leftChunks.length; i++) totalFrames += leftChunks[i].length;
  var dataBytes = totalFrames * channels * 2;
  var buf = new ArrayBuffer(44 + dataBytes);
  var view = new DataView(buf);
  function writeStr(off, s) {
    for (var j = 0; j < s.length; j++) view.setUint8(off + j, s.charCodeAt(j));
  }
  writeStr(0, 'RIFF');
  view.setUint32(4, 36 + dataBytes, true);
  writeStr(8, 'WAVE');
  writeStr(12, 'fmt ');
  view.setUint32(16, 16, true);
  view.setUint16(20, 1, true);
  view.setUint16(22, channels, true);
  view.setUint32(24, sampleRate, true);
  view.setUint32(28, sampleRate * channels * 2, true);
  view.setUint16(32, channels * 2, true);
  view.setUint16(34, 16, true);
  writeStr(36, 'data');
  view.setUint32(40, dataBytes, true);
  var offset = 44;
  for (var k = 0; k < leftChunks.length; k++) {
    var chL = leftChunks[k];
    var chR = channels === 2 ? rightChunks[k] : null;
    for (var m = 0; m < chL.length; m++) {
      var sL = Math.max(-1, Math.min(1, chL[m]));
      view.setInt16(offset, sL < 0 ? sL * 0x8000 : sL * 0x7FFF, true);
      offset += 2;
      if (channels === 2) {
        var sR = Math.max(-1, Math.min(1, chR[m]));
        view.setInt16(offset, sR < 0 ? sR * 0x8000 : sR * 0x7FFF, true);
        offset += 2;
      }
    }
  }
  var bytes = new Uint8Array(buf);
  var bin = '';
  for (var b = 0; b < bytes.length; b += 4096) {
    bin += String.fromCharCode.apply(null, bytes.subarray(b, Math.min(bytes.length, b + 4096)));
  }
  return btoa(bin);
}

async function enrollSkydiveVoiceBrowser(appendSample) {
  if (!navigator.mediaDevices || !navigator.mediaDevices.getUserMedia) {
    toast('当前浏览器环境不支持网页麦克风（需 localhost 或 HTTPS），请使用左侧「宿主机麦克风录入」', true);
    return;
  }
  var btn = document.getElementById('skydiveEnrollBrowserBtn');
  var origText = btn ? btn.textContent : '';
  var stream = null;
  var audioCtx = null;
  var timer = null;
  try {
    var mh = skydiveLastSnap && skydiveLastSnap.micHealth;
    if (mh && mh.supported && (mh.endpointMuted || (typeof mh.endpointVolume === 'number' && mh.endpointVolume < 0.05))) {
      await api('/api/ui/skydive/mic/unmute', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: '{}'
      });
    }
    stream = await navigator.mediaDevices.getUserMedia({
      audio: {
        channelCount: { ideal: 2 },
        echoCancellation: false,
        noiseSuppression: false,
        autoGainControl: true
      }
    });
    var AC = window.AudioContext || window.webkitAudioContext;
    audioCtx = new AC();
    if (audioCtx.state === 'suspended') {
      await audioCtx.resume();
    }
    var src = audioCtx.createMediaStreamSource(stream);
    var inCh = Math.min(2, Math.max(1, src.channelCount || 2));
    var proc = audioCtx.createScriptProcessor(4096, inCh, inCh);
    var silentGain = audioCtx.createGain();
    silentGain.gain.value = 0;
    var leftChunks = [];
    var rightChunks = inCh === 2 ? [] : null;
    proc.onaudioprocess = function(ev) {
      leftChunks.push(new Float32Array(ev.inputBuffer.getChannelData(0)));
      if (inCh === 2 && ev.inputBuffer.numberOfChannels >= 2) {
        rightChunks.push(new Float32Array(ev.inputBuffer.getChannelData(1)));
      } else if (rightChunks) {
        rightChunks.push(new Float32Array(ev.inputBuffer.getChannelData(0)));
      }
    };
    src.connect(proc);
    proc.connect(silentGain);
    silentGain.connect(audioCtx.destination);
    window._skydiveBrowserRec = { src: src, proc: proc, silentGain: silentGain };

    var left = 4;
    if (btn) {
      btn.disabled = true;
      btn.textContent = '浏览器录音中 (' + left + 's)...';
      timer = setInterval(function() {
        left = Math.max(1, left - 1);
        btn.textContent = '请继续自然说话 (' + left + 's)...';
      }, 1000);
    }
    await new Promise(function(res) { setTimeout(res, 4100); });
    proc.disconnect();
    silentGain.disconnect();
    src.disconnect();
    window._skydiveBrowserRec = null;
    if (leftChunks.length === 0) {
      throw new Error('浏览器未采集到麦克风音频帧，请检查浏览器麦克风权限或改用「宿主机麦克风录入」');
    }
    var sr = Math.round(audioCtx.sampleRate || 48000);
    var wavB64 = encodeAudioChunksToPCM16WAVBase64(leftChunks, rightChunks, sr);
    var r = await api('/api/ui/skydive/voiceprint/enroll', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        mode: 'wav',
        wavBase64: wavB64,
        appendSample: !!appendSample,
        enableLock: true
      })
    });
    if (r && r.skydive) renderSkydiveSnapshot(r.skydive, true, r.topology || null);
    toast('已通过浏览器录音完成音色录入并开启声纹锁');
  } catch (e) {
    toast(e.message || '浏览器麦克风录入失败', true);
    loadSkydiveState(false);
  } finally {
    window._skydiveBrowserRec = null;
    if (timer) clearInterval(timer);
    if (stream) stream.getTracks().forEach(function(t) { t.stop(); });
    if (audioCtx && audioCtx.close) { try { audioCtx.close(); } catch (_) {} }
    if (btn) {
      btn.disabled = false;
      btn.textContent = origText;
    }
  }
}

async function clearSkydiveVoiceprint() {
  try {
    var r = await api('/api/ui/skydive/voiceprint/clear', { method: 'POST', body: '{}' });
    var vbox = document.getElementById('skydiveVoiceVerifyBox');
    if (vbox) { vbox.style.display = 'none'; vbox.textContent = ''; }
    if (r && r.skydive) renderSkydiveSnapshot(r.skydive, true);
    toast('已清除本地音色声纹并关闭声纹锁');
  } catch (e) {
    toast(e.message || '清除声纹失败', true);
  }
}

async function copySkydiveReport(btn) {
  try {
    var r = await api('/api/ui/skydive/report');
    if (r && r.report) {
      copyText(r.report, '已复制 Skydive 零隐私诊断报告', btn);
    }
  } catch (e) {
    toast(e.message || '获取诊断报告失败', true);
  }
}

var pluginsUiState = {
  preset: 'all',
  builtins: [],
  plugins: [],
  providers: [],
  market: [],
  templates: [],
  activePageToken: '',
  activePageUrl: '',
  activePageTitle: '',
  authFlow: null
};

async function loadPluginsState(forceRefresh) {
  try {
    var r = await api('/api/ui/plugins/state' + (forceRefresh ? '?refresh=1' : ''));
    if (!r || !r.ok) return;
    pluginsUiState.preset = r.preset || 'all';
    pluginsUiState.builtins = r.builtins || [];
    pluginsUiState.plugins = r.plugins || [];
    pluginsUiState.providers = r.providers || [];
    pluginsUiState.market = r.market || [];
    pluginsUiState.templates = r.templates || [];
    renderPluginsAll(r);
  } catch (e) {
    toast(e.message || '加载插件状态失败', true);
  }
}

function renderPluginsAll(r) {
  var rtTag = document.getElementById('pluginJsRuntimeTag');
  if (rtTag) {
    if (r.jsRuntime) {
      rtTag.textContent = 'JS 宿主: ' + r.jsRuntime;
      rtTag.className = 'tag ok';
    } else {
      rtTag.textContent = '未检测到 Node/Bun';
      rtTag.className = 'tag warn';
      rtTag.title = r.jsRuntimeNote || '';
    }
  }
  var pAll = document.getElementById('presetAllBtn');
  var pEss = document.getElementById('presetEssBtn');
  if (pAll) pAll.className = 'btn sm' + (pluginsUiState.preset === 'all' ? ' primary' : '');
  if (pEss) pEss.className = 'btn sm' + (pluginsUiState.preset === 'essentials' ? ' primary' : '');

  var cntBadge = document.getElementById('navPluginCount');
  if (cntBadge) {
    var activeExt = (pluginsUiState.plugins || []).filter(function(p) { return p.enabled; }).length;
    cntBadge.textContent = String(activeExt);
  }

  // Sync built-in feature nav visibility (skydive, masking, mcp, files)
  var secGate = {};
  for (var i = 0; i < pluginsUiState.builtins.length; i++) {
    var b = pluginsUiState.builtins[i];
    if (b.id === 'skydive') secGate['skydive'] = b.state === 'active';
    if (b.id === 'masking') secGate['masking'] = b.state === 'active';
    if (b.id === 'upstreams') secGate['mcp'] = b.state === 'active';
    if (b.id === 'shares') secGate['files'] = b.state === 'active';
  }
  Object.keys(secGate).forEach(function(secKey) {
    document.querySelectorAll('.nav-btn[data-sec="' + secKey + '"]').forEach(function(btn) {
      btn.style.display = secGate[secKey] ? '' : 'none';
    });
  });

  renderPluginProvidersList();
  renderPluginMarketGrid();
  renderBuiltinPluginsList();
  renderPluginTemplatesGrid();
  renderInstalledPluginsList();
  renderSidebarPluginPages();
  renderEmbeddedPluginPanels();

  var logBox = document.getElementById('pluginHostLogsBox');
  if (logBox) {
    var logs = (r && r.logs) || [];
    logBox.textContent = logs.length ? logs.join('\n') : '暂无插件宿主日志。';
  }
}

function renderBuiltinPluginsList() {
  var wrap = document.getElementById('builtinPluginsList');
  if (!wrap) return;
  var list = pluginsUiState.builtins || [];
  if (!list.length) {
    wrap.innerHTML = '<div class="empty">无内置模块</div>';
    return;
  }
  var html = '';
  for (var i = 0; i < list.length; i++) {
    var b = list[i];
    var stCls = b.state === 'active' ? 'tag ok' : (b.state === 'failed' || b.state === 'pending' ? 'tag warn' : 'tag');
    var title = b.nameZh || b.name || b.id;
    var desc = b.subZh || b.sub || '';
    html += '<div class="row" style="align-items:flex-start;padding:12px 0">';
    html += '<div style="flex:1;min-width:0">';
    html += '<div style="display:flex;align-items:center;flex-wrap:wrap;gap:6px">';
    html += '<span class="row-title">' + esc(title) + '</span>';
    html += '<span class="tag mono">' + esc(b.id) + '</span>';
    html += '<span class="' + stCls + '">' + esc(b.state) + '</span>';
    if (b.essential) html += '<span class="tag">核心 (Essential)</span>';
    if (b.inUseCount > 0) html += '<span class="tag ok">使用中 (' + b.inUseCount + ')</span>';
    if (b.setAt && b.state === 'active') {
      html += '<button type="button" class="btn sm" style="padding:2px 8px;font-size:11px" onclick="switchSection(\'' + esc(b.setAt) + '\')">前往面板</button>';
    }
    html += '</div>';
    html += '<div class="row-desc" style="margin-top:4px">' + esc(desc) + '</div>';
    if (b.why) {
      html += '<div class="row-desc" style="color:var(--err);margin-top:4px">' + esc(b.why) + '</div>';
    }
    if (b.schema && b.schema.properties && b.state === 'active') {
      var order = b.schema['x-order'] || Object.keys(b.schema.properties);
      for (var k = 0; k < order.length; k++) {
        var fk = order[k];
        var prop = b.schema.properties[fk];
        if (!prop) continue;
        var curVal = (b.config && b.config[fk] !== undefined) ? b.config[fk] : prop.default;
        html += '<div style="margin-top:8px;display:flex;align-items:center;gap:8px;flex-wrap:wrap">';
        html += '<span class="sub" style="font-size:12px">' + esc(prop.title || fk) + ':</span>';
        if (prop.type === 'boolean') {
          html += '<input type="checkbox" ' + (curVal ? 'checked ' : '') + 'onchange="saveBuiltinSetting(\'' + esc(b.id) + '\',\'' + esc(fk) + '\',this.checked,\'boolean\')" />';
        } else {
          var inpType = (prop.type === 'integer' || prop.type === 'number') ? 'number' : 'text';
          html += '<input class="input mono" style="width:120px;padding:4px 8px;height:28px" type="' + inpType + '" value="' + esc(String(curVal)) + '" onchange="saveBuiltinSetting(\'' + esc(b.id) + '\',\'' + esc(fk) + '\',this.value,\'' + esc(prop.type) + '\')" />';
        }
        html += '</div>';
      }
    }
    html += '</div>';
    html += '<button type="button" class="switch' + (b.enabled ? ' on' : '') + '" role="switch" aria-checked="' + (b.enabled ? 'true' : 'false') + '" onclick="toggleBuiltinPlugin(\'' + esc(b.id) + '\',' + (!b.enabled) + ')"></button>';
    html += '</div>';
  }
  wrap.innerHTML = html;
}

function renderPluginTemplatesGrid() {
  var grid = document.getElementById('pluginTemplatesGrid');
  if (!grid) return;
  var tpls = pluginsUiState.templates || [];
  var html = '';
  for (var i = 0; i < tpls.length; i++) {
    var tp = tpls[i];
    var sum = (tp.summary && (tp.summary.zh || tp.summary.en)) || '';
    html += '<div style="padding:12px;border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--bg);display:flex;flex-direction:column;justify-content:space-between;gap:10px">';
    html += '<div>';
    html += '<div style="display:flex;align-items:center;gap:6px;flex-wrap:wrap"><strong style="font-size:13px">' + esc(tp.nameZh || tp.name) + '</strong><span class="tag mono">' + esc(tp.kind) + '</span></div>';
    html += '<div class="row-desc" style="margin-top:6px">' + esc(sum) + '</div>';
    html += '</div>';
    html += '<div><button type="button" class="btn sm primary" onclick="initPluginTemplate(\'' + esc(tp.id) + '\')">一键创建并启用</button></div>';
    html += '</div>';
  }
  grid.innerHTML = html;
}

function renderInstalledPluginsList() {
  var wrap = document.getElementById('installedPluginsList');
  if (!wrap) return;
  var list = pluginsUiState.plugins || [];
  if (!list.length) {
    wrap.innerHTML = '<div class="empty">暂无已安装外部插件，可在上方输入路径 / GitHub / npm 包安装，或点击「一键创建并启用」体验示例插件。</div>';
    return;
  }
  var html = '';
  for (var i = 0; i < list.length; i++) {
    var p = list[i];
    var optsJson = JSON.stringify(p.options || {}, null, 2);
    html += '<div style="padding:12px 0;border-bottom:1px solid var(--border)">';
    html += '<div style="display:flex;align-items:flex-start;justify-content:space-between;gap:12px">';
    html += '<div style="flex:1;min-width:0">';
    html += '<div style="display:flex;align-items:center;flex-wrap:wrap;gap:6px">';
    html += '<span class="row-title">' + esc(p.name || p.shortName) + '</span>';
    if (p.version) html += '<span class="tag mono">v' + esc(p.version) + '</span>';
    html += '<span class="tag">' + esc(p.kind) + '</span>';
    html += '<span class="tag mono">' + esc(p.sourceKind) + '</span>';
    if (p.hasMiddleware) html += '<span class="tag ok">Tool Middleware</span>';
    if (p.hasGatewayMiddleware) html += '<span class="tag ok">Gateway Middleware</span>';
    if (Array.isArray(p.provides) && p.provides.length > 0) {
      html += '<span class="tag ok">Providers: ' + esc(p.provides.join(', ')) + '</span>';
    }
    if (p.readsSkills) html += '<span class="tag">skills:read</span>';
    if (p.page) {
      html += '<button type="button" class="btn sm primary" style="padding:2px 8px;font-size:11px" onclick="openSandboxedPluginPage(\'' + esc(p.page.token) + '\')">打开扩展页面</button>';
    }
    html += '</div>';
    html += '<div class="row-desc mono" style="margin-top:4px;word-break:break-all">' + esc(p.spec) + '</div>';
    if (p.description) html += '<div class="row-desc" style="margin-top:4px">' + esc(p.description) + '</div>';
    if (p.error) html += '<div class="row-desc" style="color:var(--err);margin-top:4px">加载错误: ' + esc(p.error) + '</div>';
    if (Array.isArray(p.mcpTools) && p.mcpTools.length > 0) {
      html += '<div style="margin-top:6px;display:flex;align-items:center;flex-wrap:wrap;gap:6px">';
      html += '<span class="sub" style="font-size:12px">MCP 工具:</span>';
      for (var tIdx = 0; tIdx < p.mcpTools.length; tIdx++) {
        html += '<span class="tag mono">' + esc(p.mcpTools[tIdx]) + '</span>';
      }
      html += '<label style="margin-left:8px;font-size:12px;display:inline-flex;align-items:center;gap:4px;cursor:pointer">';
      html += '<input type="checkbox" ' + (p.toolsHidden ? 'checked ' : '') + 'onchange="setExternalPluginToolsHidden(\'' + escJsStr(p.spec) + '\',this.checked)" /> 对 Agent 隐藏工具';
      html += '</label>';
      html += '</div>';
    }
    html += '<details style="margin-top:8px"><summary class="sub" style="cursor:pointer;font-size:12px">配置插件 Options (JSON)</summary>';
    html += '<div style="margin-top:6px"><textarea id="plugOpt_' + i + '" class="textarea mono" style="min-height:74px;font-size:12px">' + esc(optsJson) + '</textarea>';
    html += '<div class="btn-group" style="margin-top:6px"><button type="button" class="btn sm primary" onclick="saveExternalPluginOptions(\'' + escJsStr(p.spec) + '\',\'plugOpt_' + i + '\')">保存 Options</button></div></div></details>';
    html += '</div>';
    html += '<div style="display:flex;align-items:center;gap:8px">';
    html += '<button type="button" class="switch' + (p.enabled ? ' on' : '') + '" role="switch" aria-checked="' + (p.enabled ? 'true' : 'false') + '" onclick="toggleExternalPlugin(\'' + escJsStr(p.spec) + '\',' + (!p.enabled) + ')"></button>';
    html += '<button type="button" class="btn sm danger" onclick="removeExternalPlugin(\'' + escJsStr(p.spec) + '\')">移除</button>';
    html += '</div>';
    html += '</div></div>';
  }
  wrap.innerHTML = html;
}

function escJsStr(s) {
  return String(s || '').replace(/\\/g, '\\\\').replace(/'/g, "\\'").replace(/"/g, '&quot;');
}

function renderSidebarPluginPages() {
  var wrap = document.getElementById('pluginPagesNavWrap');
  var listEl = document.getElementById('pluginPagesNavList');
  if (!wrap || !listEl) return;
  var pages = [];
  var list = pluginsUiState.plugins || [];
  for (var i = 0; i < list.length; i++) {
    if (list[i].enabled && list[i].page) {
      pages.push(list[i].page);
    }
  }
  if (!pages.length) {
    wrap.style.display = 'none';
    listEl.innerHTML = '';
    return;
  }
  wrap.style.display = '';
  var langKey = (I18N && I18N.lang) || 'zh';
  var html = '';
  for (var j = 0; j < pages.length; j++) {
    var pg = pages[j];
    var title = (pg.titles && (pg.titles[langKey] || pg.titles.zh || pg.titles.en)) || pg.title || 'Plugin Page';
    html += '<button type="button" class="nav-btn" onclick="openSandboxedPluginPage(\'' + esc(pg.token) + '\')">';
    html += '<span>' + esc(title) + '</span><span class="nav-badge">Page</span></button>';
  }
  listEl.innerHTML = html;
}

function openSandboxedPluginPage(token) {
  var list = pluginsUiState.plugins || [];
  var found = null;
  for (var i = 0; i < list.length; i++) {
    if (list[i].page && list[i].page.token === token) {
      found = list[i].page;
      break;
    }
  }
  if (!found) return;
  var langKey = (I18N && I18N.lang) || 'zh';
  var title = (found.titles && (found.titles[langKey] || found.titles.zh || found.titles.en)) || found.title || '扩展页面';
  pluginsUiState.activePageToken = found.token;
  pluginsUiState.activePageUrl = found.url;
  pluginsUiState.activePageTitle = title;
  var hd = document.getElementById('pluginPageHeading');
  if (hd) hd.textContent = title;
  var sub = document.getElementById('pluginPageSub');
  if (sub) sub.textContent = 'sandbox allow-scripts · permissions: ' + ((found.reads || []).join(', ') || 'none');
  switchSection('plugin-page');
  var topT = document.getElementById('topTitle');
  if (topT) topT.textContent = title;
  var frame = document.getElementById('pluginPageFrame');
  if (frame && frame.getAttribute('data-token') !== found.token) {
    frame.setAttribute('data-token', found.token);
    frame.src = found.url;
  }
}

function reloadActivePluginPage() {
  var frame = document.getElementById('pluginPageFrame');
  if (frame && pluginsUiState.activePageUrl) {
    frame.src = pluginsUiState.activePageUrl + '?t=' + Date.now();
  }
}

function sendThemeToPluginFrame(frame) {
  if (!frame || !frame.contentWindow) return;
  var cs = getComputedStyle(document.documentElement);
  frame.contentWindow.postMessage({
    event: 'theme',
    data: {
      bg: cs.getPropertyValue('--bg').trim() || '#0f172a',
      card: cs.getPropertyValue('--surface').trim() || '#1e293b',
      fg: cs.getPropertyValue('--text').trim() || '#e2e8f0',
      border: cs.getPropertyValue('--border').trim() || '#334155'
    }
  }, '*');
}

window.addEventListener('message', async function(ev) {
  var targetFrame = null;
  var tok = '';
  var pageFrame = document.getElementById('pluginPageFrame');
  if (pageFrame && ev.source === pageFrame.contentWindow) {
    targetFrame = pageFrame;
    tok = pluginsUiState.activePageToken;
  } else {
    var panelFrames = document.querySelectorAll('.plugin-panel-frame');
    for (var fi = 0; fi < panelFrames.length; fi++) {
      if (panelFrames[fi].contentWindow === ev.source) {
        targetFrame = panelFrames[fi];
        tok = panelFrames[fi].getAttribute('data-token') || '';
        break;
      }
    }
  }
  if (!targetFrame || !tok) return;
  var d = ev.data;
  if (!d || typeof d !== 'object' || (!d.localmcpPlugin && !d.magpie)) return;
  var reply = function(result, errMsg) {
    if (!d.id || !targetFrame.contentWindow) return;
    if (errMsg) targetFrame.contentWindow.postMessage({ id: d.id, error: { message: String(errMsg) } }, '*');
    else targetFrame.contentWindow.postMessage({ id: d.id, result: result }, '*');
  };
  try {
    switch (d.method) {
      case 'hello':
        sendThemeToPluginFrame(targetFrame);
        if (d.params && d.params.height > 120) {
          var isPanel = targetFrame.classList.contains('plugin-panel-frame');
          var minH = isPanel ? 160 : 480;
          targetFrame.style.minHeight = Math.min(2400, Math.max(minH, Number(d.params.height) + 24)) + 'px';
        }
        break;
      case 'options.get': {
        var r = await api('/api/ui/plugins/page-options?token=' + encodeURIComponent(tok));
        reply((r && r.options) || {}, null);
        break;
      }
      case 'options.set': {
        var opts = (d.params && d.params.options) || {};
        await api('/api/ui/plugins/page-options', { method: 'POST', body: JSON.stringify({ token: tok, options: opts }) });
        reply({ ok: true }, null);
        break;
      }
      case 'read': {
        var scope = (d.params && d.params.scope) || '';
        var rr = await api('/api/ui/plugins/page-read', { method: 'POST', body: JSON.stringify({ token: tok, scope: scope, params: (d.params && d.params.params) || {} }) });
        reply(rr ? rr.data : null, null);
        break;
      }
      case 'text.copy': {
        var txt = String((d.params && d.params.text) || '');
        if (txt.length > 0 && txt.length <= 65536) {
          copyText(txt, '已从插件页面复制文本');
          reply({ ok: true }, null);
        } else {
          reply(null, 'invalid text length');
        }
        break;
      }
      case 'url.open': {
        var u = String((d.params && d.params.url) || '');
        if (/^https?:\/\//i.test(u)) {
          window.open(u, '_blank', 'noopener,noreferrer');
          reply({ ok: true }, null);
        } else {
          reply(null, 'only http/https URLs are allowed');
        }
        break;
      }
    }
  } catch (err) {
    reply(null, err.message || 'bridge call failed');
  }
});

async function setBuiltinPreset(preset) {
  try {
    await api('/api/ui/plugins/builtin', { method: 'POST', body: JSON.stringify({ preset: preset }) });
    await loadPluginsState();
    toast('已切换内置模块预设: ' + preset);
  } catch (e) {
    toast(e.message || '切换预设失败', true);
  }
}

async function toggleBuiltinPlugin(id, enabled) {
  try {
    await api('/api/ui/plugins/builtin', { method: 'POST', body: JSON.stringify({ id: id, enabled: !!enabled }) });
    await loadPluginsState();
    toast((enabled ? '已启用模块: ' : '已关闭模块: ') + id);
  } catch (e) {
    toast(e.message || '操作失败', true);
  }
}

async function saveBuiltinSetting(id, key, rawVal, typ) {
  try {
    var v = rawVal;
    if (typ === 'integer') v = parseInt(rawVal, 10);
    else if (typ === 'number') v = parseFloat(rawVal);
    var cfg = {};
    cfg[key] = v;
    await api('/api/ui/plugins/builtin', { method: 'POST', body: JSON.stringify({ id: id, config: cfg }) });
    await loadPluginsState();
    toast('已更新模块配置');
  } catch (e) {
    toast(e.message || '配置校验失败', true);
  }
}

async function installExternalPlugin() {
  var inp = document.getElementById('pluginInstallSpecInput');
  var spec = (inp ? inp.value : '').trim();
  if (!spec) {
    toast('请输入本地插件目录、github:owner/repo 或 npm 包名', true);
    return;
  }
  try {
    toast('正在安装并加载插件...');
    await api('/api/ui/plugins/install', { method: 'POST', body: JSON.stringify({ spec: spec }) });
    if (inp) inp.value = '';
    await loadPluginsState();
    toast('插件已安装并激活');
  } catch (e) {
    toast(e.message || '安装插件失败', true);
  }
}

async function initPluginTemplate(tplId) {
  try {
    await api('/api/ui/plugins/install', { method: 'POST', body: JSON.stringify({ templateId: tplId }) });
    await loadPluginsState();
    toast('示例插件已创建并启用: ' + tplId);
  } catch (e) {
    toast(e.message || '创建示例插件失败', true);
  }
}

async function toggleExternalPlugin(spec, enabled) {
  try {
    await api('/api/ui/plugins/update', { method: 'POST', body: JSON.stringify({ spec: spec, enabled: !!enabled }) });
    await loadPluginsState();
    toast(enabled ? '已启用插件' : '已停用插件');
  } catch (e) {
    toast(e.message || '切换插件状态失败', true);
  }
}

async function setExternalPluginToolsHidden(spec, hidden) {
  try {
    await api('/api/ui/plugins/update', { method: 'POST', body: JSON.stringify({ spec: spec, toolsHidden: !!hidden }) });
    await loadPluginsState();
    toast(hidden ? '已对 Agent 隐藏该插件工具' : '已向 Agent 暴露该插件工具');
  } catch (e) {
    toast(e.message || '更新失败', true);
  }
}

async function saveExternalPluginOptions(spec, textareaId) {
  var el = document.getElementById(textareaId);
  if (!el) return;
  var parsed = {};
  try {
    parsed = JSON.parse(el.value || '{}');
  } catch (err) {
    toast('Options JSON 语法错误: ' + err.message, true);
    return;
  }
  try {
    await api('/api/ui/plugins/update', { method: 'POST', body: JSON.stringify({ spec: spec, options: parsed }) });
    await loadPluginsState();
    toast('已保存插件 Options');
  } catch (e) {
    toast(e.message || '保存 Options 失败', true);
  }
}

async function removeExternalPlugin(spec) {
  try {
    await api('/api/ui/plugins/remove', { method: 'POST', body: JSON.stringify({ spec: spec }) });
    await loadPluginsState();
    toast('已移除插件（重新安装同包名将自动恢复原 Options）');
  } catch (e) {
    toast(e.message || '移除失败', true);
  }
}

async function reloadPluginHost() {
  try {
    await api('/api/ui/plugins/reload', { method: 'POST', body: '{}' });
    await loadPluginsState();
    toast('插件宿主已重载');
  } catch (e) {
    toast(e.message || '重载失败', true);
  }
}

function copyPluginMcpEndpoint(btn) {
  var origin = window.location.origin;
  copyText(origin + '/mcp/plugins/tools', '已复制插件工具专用 MCP 端点地址', btn);
}

function renderEmbeddedPluginPanels() {
  var bySlot = { overview: [], plugins: [], settings: [] };
  var list = pluginsUiState.plugins || [];
  var langKey = (typeof I18N !== 'undefined' && I18N && I18N.lang) || 'zh';
  for (var i = 0; i < list.length; i++) {
    var p = list[i];
    if (!p.enabled || !Array.isArray(p.panels)) continue;
    for (var j = 0; j < p.panels.length; j++) {
      var pn = p.panels[j];
      if (bySlot[pn.slot]) bySlot[pn.slot].push(pn);
    }
  }
  ['overview', 'plugins', 'settings'].forEach(function(slot) {
    var wrap = document.getElementById('pluginPanelsSlot_' + slot);
    if (!wrap) return;
    var items = bySlot[slot];
    if (!items.length) {
      wrap.style.display = 'none';
      wrap.innerHTML = '';
      return;
    }
    wrap.style.display = '';
    var sig = items.map(function(x) { return x.token; }).join(',');
    if (wrap.getAttribute('data-sig') === sig) return;
    wrap.setAttribute('data-sig', sig);
    var html = '';
    for (var k = 0; k < items.length; k++) {
      var item = items[k];
      var title = (item.titles && (item.titles[langKey] || item.titles.zh || item.titles.en)) || item.title || 'Plugin Panel';
      html += '<div class="card" style="margin-bottom:12px;overflow:hidden">';
      html += '<div class="card-h"><h3>' + esc(title) + '</h3><span class="tag mono">magpie.panels · ' + esc(slot) + '</span></div>';
      html += '<iframe class="plugin-panel-frame" data-token="' + esc(item.token) + '" src="' + esc(item.url) + '" sandbox="allow-scripts" style="width:100%;min-height:220px;border:0;display:block;background:transparent"></iframe>';
      html += '</div>';
    }
    wrap.innerHTML = html;
  });
}

function renderPluginMarketGrid() {
  var grid = document.getElementById('pluginMarketGrid');
  if (!grid) return;
  var market = pluginsUiState.market || [];
  var installedSpecs = {};
  var list = pluginsUiState.plugins || [];
  for (var i = 0; i < list.length; i++) {
    installedSpecs[list[i].spec] = true;
    var bare = String(list[i].spec || '').replace(/@[^/]+$/, '');
    if (bare) installedSpecs[bare] = true;
    if (list[i].name) installedSpecs[list[i].name] = true;
  }
  var html = '';
  for (var j = 0; j < market.length; j++) {
    var m = market[j];
    var isInst = !!installedSpecs[m.package];
    var sum = (m.summary && (m.summary.zh || m.summary.en)) || '';
    html += '<div style="padding:12px;border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--bg);display:flex;flex-direction:column;justify-content:space-between;gap:10px">';
    html += '<div>';
    html += '<div style="display:flex;align-items:center;gap:6px;flex-wrap:wrap">';
    html += '<strong style="font-size:13px">' + esc(m.name) + '</strong>';
    html += '<span class="tag">' + (m.kind === 'provider' ? '模型服务商 Provider' : '网关中间件 Middleware') + '</span>';
    if (m.badge) html += '<span class="tag ok">' + esc(m.badge) + '</span>';
    html += '</div>';
    html += '<div class="mono sub" style="font-size:11.5px;margin-top:4px;word-break:break-all">' + esc(m.package) + '</div>';
    html += '<div class="row-desc" style="margin-top:6px">' + esc(sum) + '</div>';
    html += '</div>';
    html += '<div style="display:flex;align-items:center;gap:8px">';
    if (isInst) {
      html += '<span class="tag ok">已安装到 LocalMCP</span>';
      html += '<button type="button" class="btn sm" onclick="installMarketPlugin(\'' + escJsStr(m.package) + '\')">重新安装 / 更新</button>';
    } else {
      html += '<button type="button" class="btn sm primary" onclick="installMarketPlugin(\'' + escJsStr(m.package) + '\')">一键独立安装</button>';
    }
    html += '</div></div>';
  }
  grid.innerHTML = html;
}

async function installMarketPlugin(pkgSpec) {
  try {
    toast('正在从 npm / magpie-community 官方仓库安装 ' + pkgSpec + ' ...');
    var r = await api('/api/ui/plugins/install', { method: 'POST', body: JSON.stringify({ spec: pkgSpec }) });
    await loadPluginsState(true);
    if (skydiveLoadedOnce) loadSkydiveState(true);
    toast('已独立安装并激活: ' + ((r && r.plugin && r.plugin.name) || pkgSpec));
  } catch (e) {
    toast(e.message || '安装失败', true);
  }
}

async function importLocalMagpieEcosystem() {
  try {
    toast('正在扫描本机 Magpie / OpenCode 插件与登录凭证并复制独立副本...');
    var r = await api('/api/ui/plugins/import-local', { method: 'POST', body: '{}' });
    await loadPluginsState(true);
    if (skydiveLoadedOnce) loadSkydiveState(true);
    var imp = (r && r.imported) || {};
    var pCnt = (imp.importedPlugins || []).length;
    var aCnt = (imp.importedAccounts || []).length;
    if (pCnt === 0 && aCnt === 0) {
      toast('未检测到新的本机 Magpie/OpenCode 插件或未导入的新账号（可直接在下方市场一键独立安装）');
    } else {
      toast('已导入独立副本：' + pCnt + ' 个插件、' + aCnt + ' 个登录账号（卸载 Magpie 亦不受影响）');
    }
  } catch (e) {
    toast(e.message || '导入失败', true);
  }
}

async function refreshPluginProviders() {
  try {
    var r = await api('/api/ui/plugins/providers?refresh=1');
    if (r && r.ok) {
      pluginsUiState.providers = r.providers || [];
      renderPluginProvidersList();
      if (skydiveLoadedOnce) loadSkydiveState(true);
      toast('已刷新 Magpie 插件服务商与模型目录');
    }
  } catch (e) {
    toast(e.message || '刷新服务商失败', true);
  }
}

function renderPluginProvidersList() {
  var wrap = document.getElementById('pluginProvidersList');
  if (!wrap) return;
  var list = pluginsUiState.providers || [];
  if (!list.length) {
    wrap.innerHTML = '<div class="empty">当前未安装任何 Magpie Provider 模型插件。可在下方「Magpie 社区精选插件市场」一键安装（如免登录的 <span class="mono">OpenCode Zen Free</span> 或带视觉+高精度语音转写的 <span class="mono">WorkBuddy</span>），无需安装 Magpie 本体即可独立使用。</div>';
    return;
  }
  var html = '';
  for (var i = 0; i < list.length; i++) {
    var p = list[i];
    var models = p.models || [];
    var visionCnt = 0;
    var asrCnt = 0;
    for (var mIdx = 0; mIdx < models.length; mIdx++) {
      if (models[mIdx].kind === 'transcription') asrCnt++;
      else if (models[mIdx].image && models[mIdx].toolCall) visionCnt++;
    }
    html += '<div style="padding:14px 0;border-bottom:1px solid var(--border)">';
    html += '<div style="display:flex;align-items:flex-start;justify-content:space-between;gap:12px;flex-wrap:wrap">';
    html += '<div style="flex:1;min-width:260px">';
    html += '<div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap">';
    if (p.icon) {
      html += '<img src="' + esc(p.icon) + '" alt="" style="width:20px;height:20px;border-radius:4px;object-fit:contain" />';
    }
    html += '<span class="row-title" style="font-size:14px">' + esc(p.name || p.id) + '</span>';
    html += '<span class="tag mono">' + esc(p.id) + '</span>';
    if (p.signedIn) {
      var stText = p.authType === 'public' ? '公开免费凭证就绪' : ('已登录' + (p.accountId ? (' · ' + p.accountId) : ''));
      html += '<span class="tag ok">' + esc(stText) + '</span>';
    } else {
      html += '<span class="tag warn">待登录授权</span>';
    }
    if (visionCnt > 0) html += '<span class="tag ok">视觉+工具 ' + visionCnt + '</span>';
    if (asrCnt > 0) html += '<span class="tag ok">语音转写 ASR ' + asrCnt + '</span>';
    html += '<span class="tag">共 ' + models.length + ' 个模型</span>';
    html += '</div>';

    if (p.listError) {
      html += '<div class="row-desc" style="color:var(--warn,var(--err));margin-top:4px">模型列表提示: ' + esc(p.listError) + '</div>';
    }

    // Accounts list
    var accs = p.accounts || [];
    if (accs.length > 0) {
      html += '<div style="margin-top:8px;display:flex;align-items:center;gap:6px;flex-wrap:wrap">';
      html += '<span class="sub" style="font-size:12px">已保存账号:</span>';
      for (var aIdx = 0; aIdx < accs.length; aIdx++) {
        var ac = accs[aIdx];
        var acLabel = ac.accountId || ac.key;
        if (ac.hint) acLabel += ' (…' + ac.hint + ')';
        html += '<span class="tag mono" style="display:inline-flex;align-items:center;gap:6px">' + esc(acLabel) + ' [' + esc(ac.type || 'auth') + '] ';
        html += '<a href="javascript:void(0)" style="color:var(--err);text-decoration:none;font-weight:700" title="退出该账号" onclick="signOutPluginProvider(\'' + escJsStr(p.id) + '\',\'' + escJsStr(ac.key) + '\')">×</a></span>';
      }
      html += '</div>';
    }

    // Auth options switches (auth.options)
    var sws = p.options || [];
    if (sws.length > 0) {
      html += '<div style="margin-top:8px;display:flex;flex-direction:column;gap:4px">';
      for (var sIdx = 0; sIdx < sws.length; sIdx++) {
        var sw = sws[sIdx];
        var swLabel = (sw.labels && (sw.labels.zh || sw.labels.en)) || sw.label || sw.key;
        var swDesc = (sw.descriptions && (sw.descriptions.zh || sw.descriptions.en)) || sw.description || '';
        html += '<label style="display:flex;align-items:flex-start;gap:8px;font-size:12.5px;cursor:pointer">';
        html += '<input type="checkbox" ' + (sw.value ? 'checked ' : '') + 'onchange="togglePluginProviderOption(\'' + escJsStr(p.id) + '\',\'' + escJsStr(sw.key) + '\',this.checked,\'' + escJsStr(sw.confirm || '') + '\',this)" style="margin-top:2px" />';
        html += '<span><strong>' + esc(swLabel) + '</strong>' + (swDesc ? (' <span class="sub">— ' + esc(swDesc) + '</span>') : '') + '</span>';
        html += '</label>';
      }
      html += '</div>';
    }

    // Expandable model list with 1-click "Use in Skydive" buttons
    if (models.length > 0) {
      html += '<details style="margin-top:8px"><summary class="sub" style="cursor:pointer;font-size:12px">查看该插件提供的 ' + models.length + ' 个模型（支持一键设为 Skydive 视觉或语音转写模型）</summary>';
      html += '<div style="margin-top:8px;max-height:220px;overflow:auto;border:1px solid var(--border);border-radius:var(--radius-sm);padding:8px;background:var(--bg)">';
      for (var mk = 0; mk < models.length; mk++) {
        var mm = models[mk];
        html += '<div style="display:flex;align-items:center;justify-content:space-between;gap:8px;padding:5px 4px;border-bottom:1px dashed var(--border);flex-wrap:wrap">';
        html += '<div style="display:flex;align-items:center;gap:6px;flex-wrap:wrap">';
        html += '<span class="mono" style="font-size:12px;font-weight:600">' + esc(mm.fullId) + '</span>';
        if (mm.name && mm.name !== mm.id) html += '<span class="sub" style="font-size:12px">(' + esc(mm.name) + ')</span>';
        if (mm.kind === 'transcription') html += '<span class="tag ok">语音转写 ASR</span>';
        else if (mm.kind === 'tts') html += '<span class="tag">TTS</span>';
        else if (mm.image && mm.toolCall) html += '<span class="tag ok">视觉+工具</span>';
        if (mm.free) html += '<span class="tag ok">免费 Free</span>';
        html += '</div>';
        html += '<div class="btn-group">';
        if (mm.kind === 'transcription') {
          html += '<button type="button" class="btn sm primary" style="padding:2px 8px;font-size:11px" onclick="applyPluginModelToSkydive(\'transcribe\',\'' + escJsStr(mm.fullId) + '\')">设为 Skydive 转写模型</button>';
        } else if (mm.kind === 'chat') {
          html += '<button type="button" class="btn sm' + (mm.image ? ' primary' : '') + '" style="padding:2px 8px;font-size:11px" onclick="applyPluginModelToSkydive(\'vision\',\'' + escJsStr(mm.fullId) + '\')">设为 Skydive 模型</button>';
        }
        html += '</div></div>';
      }
      html += '</div></details>';
    }

    html += '<div id="provExtraBox_' + esc(p.id) + '" class="sub mono" style="display:none;margin-top:8px;padding:8px 10px;border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--bg);font-size:12px;white-space:pre-wrap"></div>';
    html += '</div>';

    // Action buttons (Sign in methods, Usage, Check-in, Sign out)
    html += '<div class="btn-group" style="flex-wrap:wrap;justify-content:flex-end">';
    var methods = p.methods || [];
    for (var mi = 0; mi < methods.length; mi++) {
      var mth = methods[mi];
      html += '<button type="button" class="btn sm primary" onclick="startProviderSignIn(\'' + escJsStr(p.id) + '\',' + mth.index + ',\'' + escJsStr(mth.type) + '\',\'' + escJsStr(mth.label) + '\',\'' + escJsStr(mth.placeholder || '') + '\')">' + esc(mth.label || '登录授权') + '</button>';
    }
    if (p.hasStoredAccount && p.usage) {
      html += '<button type="button" class="btn sm" onclick="checkPluginProviderUsage(\'' + escJsStr(p.id) + '\')">查用量</button>';
    }
    if (p.hasStoredAccount && p.checkin) {
      html += '<button type="button" class="btn sm" onclick="runPluginProviderCheckin(\'' + escJsStr(p.id) + '\')">每日签到</button>';
    }
    if (p.hasStoredAccount) {
      html += '<button type="button" class="btn sm danger" onclick="signOutPluginProvider(\'' + escJsStr(p.id) + '\',\'\')">退出全部</button>';
    }
    html += '</div></div></div>';
  }
  wrap.innerHTML = html;
}

async function applyPluginModelToSkydive(targetKind, fullModelId) {
  try {
    var payload = targetKind === 'transcribe' ? { transcribeModel: fullModelId } : { model: fullModelId };
    await api('/api/ui/skydive/config', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload)
    });
    if (targetKind === 'transcribe') {
      var ti = document.getElementById('skydiveTranscribeModelInput');
      if (ti) ti.value = fullModelId;
    } else {
      var vi = document.getElementById('skydiveModelInput');
      if (vi) vi.value = fullModelId;
    }
    await loadSkydiveState(true);
    toast('已将 ' + fullModelId + ' 设为 Skydive ' + (targetKind === 'transcribe' ? '内置语音转写模型' : '内置视觉模型') + '（无需安装 Magpie）');
  } catch (e) {
    toast(e.message || '设置失败', true);
  }
}

async function togglePluginProviderOption(provider, key, checked, confirmText, checkboxEl) {
  if (checked && confirmText) {
    if (!window.confirm(confirmText)) {
      if (checkboxEl) checkboxEl.checked = false;
      return;
    }
  }
  try {
    var r = await api('/api/ui/plugins/provider/option', {
      method: 'POST',
      body: JSON.stringify({ provider: provider, key: key, value: !!checked })
    });
    if (r && r.providers) {
      pluginsUiState.providers = r.providers;
      renderPluginProvidersList();
    }
    if (skydiveLoadedOnce) loadSkydiveState(true);
    toast('已更新服务商选项');
  } catch (e) {
    if (checkboxEl) checkboxEl.checked = !checked;
    toast(e.message || '更新选项失败', true);
  }
}

async function signOutPluginProvider(provider, account) {
  try {
    var r = await api('/api/ui/plugins/provider/signout', {
      method: 'POST',
      body: JSON.stringify({ provider: provider, account: account || '' })
    });
    if (r && r.providers) {
      pluginsUiState.providers = r.providers;
      renderPluginProvidersList();
    }
    if (skydiveLoadedOnce) loadSkydiveState(true);
    toast('已退出账号');
  } catch (e) {
    toast(e.message || '退出失败', true);
  }
}

async function checkPluginProviderUsage(provider) {
  var box = document.getElementById('provExtraBox_' + provider);
  if (box) {
    box.style.display = '';
    box.textContent = '正在查询账号套餐与额度...';
  }
  try {
    var r = await api('/api/ui/plugins/provider/usage', {
      method: 'POST',
      body: JSON.stringify({ provider: provider })
    });
    var u = (r && r.usage) || {};
    var parts = [];
    if (u.user) parts.push('账号: ' + u.user);
    if (u.plan) parts.push('套餐: ' + u.plan);
    if (u.balance) parts.push('余额: ' + u.balance);
    if (u.until) parts.push('有效期: ' + u.until);
    if (u.error) parts.push('提示: ' + u.error);
    var wins = u.windows || [];
    for (var i = 0; i < wins.length; i++) {
      var w = wins[i];
      var wLine = (w.name || '额度窗口') + ': ' + (w.display || (Math.round(w.used || 0) + '% 已用'));
      if (w.resetsAt) wLine += ' (重置: ' + w.resetsAt + ')';
      parts.push(wLine);
    }
    if (box) box.textContent = parts.length ? parts.join('  |  ') : '查询成功（无额外窗口明细）';
  } catch (e) {
    if (box) box.textContent = '查询失败: ' + (e.message || 'unknown error');
  }
}

async function runPluginProviderCheckin(provider) {
  var box = document.getElementById('provExtraBox_' + provider);
  if (box) {
    box.style.display = '';
    box.textContent = '正在执行每日签到...';
  }
  try {
    var r = await api('/api/ui/plugins/provider/checkin', {
      method: 'POST',
      body: JSON.stringify({ provider: provider })
    });
    var ci = (r && r.checkin) || {};
    var txt = '签到结果: ' + (ci.outcome || '-') + (ci.credit ? (' · 获得 +' + ci.credit) : '') + (ci.streak ? (' · 连续 ' + ci.streak + ' 天') : '') + (ci.message ? (' · ' + ci.message) : '');
    if (box) box.textContent = txt;
    toast(txt);
  } catch (e) {
    if (box) box.textContent = '签到失败: ' + (e.message || 'unknown error');
    toast(e.message || '签到失败', true);
  }
}

function closeProviderAuthFlow() {
  pluginsUiState.authFlow = null;
  var box = document.getElementById('providerAuthFlowBox');
  if (box) {
    box.style.display = 'none';
    box.innerHTML = '';
  }
}

async function startProviderSignIn(provider, methodIdx, methodType, label, placeholder) {
  pluginsUiState.authFlow = {
    provider: provider,
    method: methodIdx,
    type: methodType,
    label: label,
    placeholder: placeholder || '请输入 API Key...',
    inputs: {}
  };
  await stepProviderSignIn();
}

async function stepProviderSignIn() {
  var flow = pluginsUiState.authFlow;
  var box = document.getElementById('providerAuthFlowBox');
  if (!flow || !box) return;
  box.style.display = '';
  box.innerHTML = '<div class="sub">正在准备 <strong>' + esc(flow.provider) + '</strong> (' + esc(flow.label) + ') 授权流程...</div>';

  try {
    var pr = await api('/api/ui/plugins/provider/prompt', {
      method: 'POST',
      body: JSON.stringify({ provider: flow.provider, method: flow.method, inputs: flow.inputs })
    });
    if (pr && pr.prompt) {
      var q = pr.prompt;
      var html = '<div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:8px">';
      html += '<strong>' + esc(flow.provider) + ' · ' + esc(flow.label) + '</strong>';
      html += '<button type="button" class="btn sm" onclick="closeProviderAuthFlow()">取消</button></div>';
      html += '<div style="font-size:13px;margin-bottom:8px">' + esc(q.message || q.key) + '</div>';
      if (q.type === 'select' && Array.isArray(q.options)) {
        html += '<div style="display:flex;flex-wrap:wrap;gap:8px">';
        for (var i = 0; i < q.options.length; i++) {
          var opt = q.options[i];
          html += '<button type="button" class="btn sm primary" onclick="submitProviderPromptAnswer(\'' + escJsStr(q.key) + '\',\'' + escJsStr(opt.value) + '\')">' + esc(opt.label || opt.value) + (opt.hint ? (' (' + esc(opt.hint) + ')') : '') + '</button>';
        }
        html += '</div>';
      } else {
        html += '<div class="input-row">';
        html += '<input id="provPromptInput" class="input mono" type="text" placeholder="' + esc(q.placeholder || '') + '" />';
        html += '<button type="button" class="btn primary" onclick="submitProviderPromptAnswer(\'' + escJsStr(q.key) + '\',document.getElementById(\'provPromptInput\').value)">下一步</button>';
        html += '</div>';
      }
      box.innerHTML = html;
      return;
    }

    if (flow.type === 'api') {
      var khtml = '<div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:8px">';
      khtml += '<strong>' + esc(flow.provider) + ' · ' + esc(flow.label) + '</strong>';
      khtml += '<button type="button" class="btn sm" onclick="closeProviderAuthFlow()">取消</button></div>';
      khtml += '<div class="input-row">';
      khtml += '<input id="provApiKeyInput" class="input mono" type="password" placeholder="' + esc(flow.placeholder) + '" autocomplete="off" />';
      khtml += '<button type="button" class="btn primary" onclick="submitProviderApiKey()">验证并保存密钥</button>';
      khtml += '</div>';
      box.innerHTML = khtml;
      return;
    }

    // OAuth / Browser / Device Code / Desktop Reuse
    var ar = await api('/api/ui/plugins/provider/authorize', {
      method: 'POST',
      body: JSON.stringify({ provider: flow.provider, method: flow.method, inputs: flow.inputs })
    });
    flow.session = ar.session;
    flow.oauthMethod = ar.method || 'auto';
    var ohtml = '<div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:8px">';
    ohtml += '<strong>' + esc(flow.provider) + ' · ' + esc(flow.label) + '</strong>';
    ohtml += '<button type="button" class="btn sm" onclick="closeProviderAuthFlow()">关闭</button></div>';
    if (ar.instructions) {
      ohtml += '<div style="font-size:13px;margin-bottom:8px;white-space:pre-wrap">' + esc(ar.instructions) + '</div>';
    }
    if (ar.url) {
      ohtml += '<div style="margin-bottom:10px;display:flex;align-items:center;gap:8px;flex-wrap:wrap">';
      ohtml += '<a class="btn sm primary" href="' + esc(ar.url) + '" target="_blank" rel="noopener noreferrer">在新标签页打开官方授权链接</a>';
      ohtml += '<button type="button" class="btn sm" onclick="copyText(\'' + escJsStr(ar.url) + '\',\'已复制授权链接\')">复制链接</button>';
      ohtml += '</div>';
      if (!ar.opened) {
        try { window.open(ar.url, '_blank', 'noopener,noreferrer'); } catch (e) {}
      }
    }
    if (flow.oauthMethod === 'code') {
      ohtml += '<div class="input-row">';
      ohtml += '<input id="provOAuthCodeInput" class="input mono" type="text" placeholder="粘贴浏览器返回的授权码 (Authorization Code)..." />';
      ohtml += '<button type="button" class="btn primary" onclick="finishProviderOAuth(document.getElementById(\'provOAuthCodeInput\').value)">提交授权码完成登录</button>';
      ohtml += '</div>';
      box.innerHTML = ohtml;
    } else {
      ohtml += '<div class="sub" id="provOAuthWaitMsg">正在等待授权完成（在浏览器确认或自动读取本机桌面端凭证后将自动保存）...</div>';
      box.innerHTML = ohtml;
      void finishProviderOAuth('');
    }
  } catch (e) {
    box.innerHTML = '<div style="color:var(--err);display:flex;align-items:center;justify-content:space-between"><span>授权启动失败: ' + esc(e.message || 'unknown error') + '</span><button type="button" class="btn sm" onclick="closeProviderAuthFlow()">关闭</button></div>';
  }
}

async function submitProviderPromptAnswer(key, val) {
  if (!pluginsUiState.authFlow) return;
  pluginsUiState.authFlow.inputs[key] = val;
  await stepProviderSignIn();
}

async function submitProviderApiKey() {
  var flow = pluginsUiState.authFlow;
  if (!flow) return;
  var keyVal = (document.getElementById('provApiKeyInput')?.value || '').trim();
  try {
    var r = await api('/api/ui/plugins/provider/apikey', {
      method: 'POST',
      body: JSON.stringify({ provider: flow.provider, method: flow.method, key: keyVal, inputs: flow.inputs })
    });
    closeProviderAuthFlow();
    if (r && r.providers) {
      pluginsUiState.providers = r.providers;
      renderPluginProvidersList();
    } else {
      await loadPluginsState(true);
    }
    if (skydiveLoadedOnce) loadSkydiveState(true);
    toast('已成功登录 ' + flow.provider + '（凭证已独立保存在 LocalMCP）');
  } catch (e) {
    toast(e.message || '密钥验证失败', true);
  }
}

async function finishProviderOAuth(codeVal) {
  var flow = pluginsUiState.authFlow;
  if (!flow || !flow.session) return;
  var curSession = flow.session;
  try {
    var r = await api('/api/ui/plugins/provider/callback', {
      method: 'POST',
      body: JSON.stringify({ session: curSession, code: codeVal || '' })
    });
    if (pluginsUiState.authFlow && pluginsUiState.authFlow.session === curSession) {
      closeProviderAuthFlow();
    }
    if (r && r.providers) {
      pluginsUiState.providers = r.providers;
      renderPluginProvidersList();
    } else {
      await loadPluginsState(true);
    }
    if (skydiveLoadedOnce) loadSkydiveState(true);
    toast('已完成 ' + flow.provider + ' 授权登录（无需安装 Magpie 即可独立使用）');
  } catch (e) {
    var msgEl = document.getElementById('provOAuthWaitMsg');
    if (msgEl) msgEl.textContent = '授权未完成: ' + (e.message || 'timeout or cancelled');
    toast(e.message || '授权未完成', true);
  }
}

setTimeout(function() { loadPluginsState(false); }, 350);
</script>
</body>
</html>`
