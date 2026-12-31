package plugin

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// PageReads lists the zero-secret host data scopes a plugin page or panel may declare in `permissions`.
var PageReads = []string{
	"status:summary",
	"audit:summary",
	"tools:list",
	"engines:list",
	"usage:summary",
	"usage:day",
	"providers:list",
}

// PanelSlots lists the UI slots where a plugin panel can embed inside `/admin`.
var PanelSlots = []string{"overview", "plugins", "settings"}

// PageSpec describes a sandboxed custom Web page contributed by a plugin (`localmcp.page` or `magpie.page`).
type PageSpec struct {
	Title     string            `json:"title"`
	Titles    map[string]string `json:"titles,omitempty"`
	Icon      string            `json:"icon,omitempty"`
	File      string            `json:"file"`
	Dir       string            `json:"-"`
	KeepAlive bool              `json:"keepAlive,omitempty"`
}

// PanelSpec describes an embedded sandboxed card panel (`localmcp.panels` or `magpie.panels`).
type PanelSpec struct {
	Slot   string            `json:"slot"`
	Title  string            `json:"title"`
	Titles map[string]string `json:"titles,omitempty"`
	File   string            `json:"file"`
	Dir    string            `json:"-"`
}

// WindowSpec holds all UI extensions and declared permissions from a plugin's package.json.
type WindowSpec struct {
	Name        string      `json:"name,omitempty"`
	Version     string      `json:"version,omitempty"`
	Description string      `json:"description,omitempty"`
	Page        *PageSpec   `json:"page,omitempty"`
	Panels      []PanelSpec `json:"panels,omitempty"`
	Reads       []string    `json:"reads,omitempty"`
	PageOnly    bool        `json:"pageOnly,omitempty"`
}

// ReadWindowSpec parses `package.json` inside pluginDir for `localmcp.{page,panels,permissions}`
// or `magpie.{page,panels,permissions}` (100% compatible with yetone/magpie page plugins).
func ReadWindowSpec(pluginDir string) (*WindowSpec, bool) {
	st, err := os.Stat(pluginDir)
	if err != nil || !st.IsDir() {
		return nil, false
	}
	raw, err := os.ReadFile(filepath.Join(pluginDir, "package.json"))
	if err != nil {
		return nil, false
	}
	type rawPart struct {
		Title     string            `json:"title"`
		Titles    map[string]string `json:"titles"`
		File      string            `json:"file"`
		Icon      string            `json:"icon"`
		Slot      string            `json:"slot"`
		KeepAlive bool              `json:"keepAlive"`
	}
	type rawBlock struct {
		Name        string    `json:"name"`
		Page        *rawPart  `json:"page"`
		Panels      []rawPart `json:"panels"`
		Permissions []string  `json:"permissions"`
	}
	var pkg struct {
		Name        string          `json:"name"`
		Version     string          `json:"version"`
		Description string          `json:"description"`
		Main        string          `json:"main"`
		Exports     json.RawMessage `json:"exports"`
		LocalMCP    rawBlock        `json:"localmcp"`
		Magpie      rawBlock        `json:"magpie"`
	}
	if json.Unmarshal(raw, &pkg) != nil {
		return nil, false
	}

	blk := pkg.LocalMCP
	if blk.Page == nil && len(blk.Panels) == 0 && len(blk.Permissions) == 0 {
		blk = pkg.Magpie
	}

	w := &WindowSpec{
		Name:        strings.TrimSpace(cmpStr(blk.Name, pkg.Name)),
		Version:     strings.TrimSpace(pkg.Version),
		Description: strings.TrimSpace(pkg.Description),
	}

	if blk.Page != nil {
		if absHTML, ok := safeHTMLInside(pluginDir, blk.Page.File); ok {
			dir := filepath.Dir(absHTML)
			relHTML, _ := filepath.Rel(dir, absHTML)
			ps := &PageSpec{
				Title:     strings.TrimSpace(cmpStr(blk.Page.Title, w.Name)),
				Titles:    cleanTitles(blk.Page.Titles),
				File:      filepath.ToSlash(relHTML),
				Dir:       dir,
				KeepAlive: blk.Page.KeepAlive,
			}
			if blk.Page.Icon != "" {
				if iconAbs, iok := safePathInside(pluginDir, blk.Page.Icon); iok {
					if relIcon, rerr := filepath.Rel(dir, iconAbs); rerr == nil && !strings.HasPrefix(relIcon, "..") {
						ps.Icon = filepath.ToSlash(relIcon)
					}
				}
			}
			w.Page = ps
		}
	}

	for _, pn := range blk.Panels {
		if len(w.Panels) >= 8 {
			break
		}
		slot := strings.TrimSpace(pn.Slot)
		if !slices.Contains(PanelSlots, slot) {
			continue
		}
		if absHTML, ok := safeHTMLInside(pluginDir, pn.File); ok {
			dir := filepath.Dir(absHTML)
			relHTML, _ := filepath.Rel(dir, absHTML)
			w.Panels = append(w.Panels, PanelSpec{
				Slot:   slot,
				Title:  strings.TrimSpace(cmpStr(pn.Title, w.Name)),
				Titles: cleanTitles(pn.Titles),
				File:   filepath.ToSlash(relHTML),
				Dir:    dir,
			})
		}
	}

	for _, perm := range append(pkg.LocalMCP.Permissions, pkg.Magpie.Permissions...) {
		perm = strings.TrimSpace(perm)
		if slices.Contains(PageReads, perm) && !slices.Contains(w.Reads, perm) {
			w.Reads = append(w.Reads, perm)
		}
	}

	entryFile, _ := detectPluginEntryFile(pluginDir)
	w.PageOnly = entryFile == ""
	if w.Page == nil && len(w.Panels) == 0 {
		return nil, w.PageOnly
	}
	return w, w.PageOnly
}

func safeHTMLInside(root, rel string) (string, bool) {
	p, ok := safePathInside(root, rel)
	if !ok || strings.ToLower(filepath.Ext(p)) != ".html" {
		return "", false
	}
	st, err := os.Stat(p)
	if err != nil || st.IsDir() {
		return "", false
	}
	return p, true
}

func cleanTitles(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := map[string]string{}
	for k, v := range in {
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if k != "" && v != "" && len(k) <= 16 {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func cmpStr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

// PageToken computes a per-run HMAC-SHA256 capability token for serving a sandboxed plugin page or panel.
func PageToken(secret []byte, spec string) string {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte("localmcp-plugin-page:" + spec))
	return hex.EncodeToString(mac.Sum(nil))[:32]
}

// pluginBridgeScript is injected into sandboxed plugin HTML pages (`window.localmcp` & `window.magpie` compatible).
const pluginBridgeScript = `<script>
(function(){
  var reqId = 0;
  var pending = {};
  var visListeners = [];
  var themeListeners = [];
  var api = {
    visible: true,
    theme: {},
    context: {},
    onVisibility: function(fn){ if(typeof fn==='function') visListeners.push(fn); },
    onTheme: function(fn){ if(typeof fn==='function') themeListeners.push(fn); },
    callParent: function(method, params){
      return new Promise(function(resolve, reject){
        var id = ++reqId;
        pending[id] = { resolve: resolve, reject: reject };
        window.parent.postMessage({ localmcpPlugin: 1, magpie: 1, id: id, method: method, params: params || {} }, '*');
        setTimeout(function(){
          if(pending[id]){
            delete pending[id];
            reject(new Error(method + ' timed out'));
          }
        }, 10000);
      });
    },
    options: {
      get: function(){ return api.callParent('options.get', {}); },
      set: function(opts){ return api.callParent('options.set', { options: opts || {} }); }
    },
    read: function(scope, params){
      return api.callParent('read', { scope: scope, params: params || {} });
    },
    copy: function(text){
      return api.callParent('text.copy', { text: String(text || '') });
    },
    open: function(url){
      return api.callParent('url.open', { url: String(url || '') });
    },
    busy: function(on){
      window.parent.postMessage({ localmcpPlugin: 1, magpie: 1, method: 'busy', params: { busy: !!on } }, '*');
    }
  };
  window.addEventListener('message', function(ev){
    var d = ev && ev.data;
    if(!d || typeof d !== 'object') return;
    if(d.id && pending[d.id]){
      var p = pending[d.id];
      delete pending[d.id];
      if(d.error) p.reject(new Error(d.error.message || String(d.error)));
      else p.resolve(d.result);
      return;
    }
    if(d.event === 'theme' && d.data){
      api.theme = d.data;
      var root = document.documentElement;
      Object.keys(d.data).forEach(function(k){
        root.style.setProperty('--magpie-' + k, d.data[k]);
        root.style.setProperty('--localmcp-' + k, d.data[k]);
      });
      themeListeners.forEach(function(fn){ try{ fn(d.data); }catch(e){} });
    } else if(d.event === 'visibility' && d.data){
      api.visible = !!d.data.visible;
      visListeners.forEach(function(fn){ try{ fn(api.visible); }catch(e){} });
    }
  });
  window.localmcp = api;
  window.magpie = api;
  window.addEventListener('DOMContentLoaded', function(){
    window.parent.postMessage({ localmcpPlugin: 1, magpie: 1, method: 'hello', params: { height: document.documentElement.scrollHeight } }, '*');
  });
})();
</script>`

// ServeSandboxedPageAsset serves static files inside pageDir under strict `sandbox allow-scripts` CSP.
func ServeSandboxedPageAsset(w http.ResponseWriter, r *http.Request, pageDir, relPath string) {
	if relPath == "" || strings.HasSuffix(relPath, "/") {
		relPath += "index.html"
	}
	target, ok := safePathInside(pageDir, relPath)
	if !ok {
		http.NotFound(w, r)
		return
	}
	st, err := os.Stat(target)
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	raw, err := os.ReadFile(target)
	if err != nil {
		http.Error(w, "failed to read plugin asset", http.StatusInternalServerError)
		return
	}

	w.Header().Set("X-Frame-Options", "SAMEORIGIN")
	w.Header().Set("Content-Security-Policy", "sandbox allow-scripts; default-src 'self' 'unsafe-inline' data: blob:; img-src 'self' data: blob:; connect-src 'none'; frame-ancestors 'self'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")

	ext := strings.ToLower(filepath.Ext(target))
	if ext == ".html" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		htmlStr := string(raw)
		if idx := strings.Index(strings.ToLower(htmlStr), "<head>"); idx >= 0 {
			pos := idx + len("<head>")
			htmlStr = htmlStr[:pos] + pluginBridgeScript + htmlStr[pos:]
		} else {
			htmlStr = pluginBridgeScript + htmlStr
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(htmlStr))
		return
	}

	ct := mime.TypeByExtension(ext)
	if ct == "" {
		switch ext {
		case ".js", ".mjs":
			ct = "application/javascript; charset=utf-8"
		case ".css":
			ct = "text/css; charset=utf-8"
		case ".svg":
			ct = "image/svg+xml"
		default:
			ct = "application/octet-stream"
		}
	}
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}
