package plugin

import (
	"fmt"
	"os"
	"path/filepath"
)

// TemplateInfo describes a built-in one-click starter plugin template or curated Discover item.
type TemplateInfo struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	NameZh      string            `json:"nameZh"`
	Kind        string            `json:"kind"` // "tools" | "middleware" | "page"
	Summary     map[string]string `json:"summary"`
	Permissions []string          `json:"permissions,omitempty"`
}

// BuiltinTemplates returns the offline-ready starter plugin templates users can create in 1 click.
func BuiltinTemplates() []TemplateInfo {
	return []TemplateInfo{
		{
			ID:     "starter-tools",
			Name:   "HTTP Probe & JSON Query Tools",
			NameZh: "HTTP 探针与 JSON 提取工具包",
			Kind:   "tools",
			Summary: map[string]string{
				"en": "Adds read-only MCP tools (`tools_http_probe` & `tools_json_pick`) demonstrating OpenCode/Magpie-compatible custom tool hooks.",
				"zh": "提供 `tools_http_probe`（接口延迟与状态头探测）和 `tools_json_pick`（JSON 路径提取）两个扩展 MCP 工具，演示兼容 Magpie/OpenCode 的 tool 钩子写法。",
			},
		},
		{
			ID:     "starter-guard",
			Name:   "Tool Call Policy Guard & Audit Middleware",
			NameZh: "工具调用策略护栏与审计中间件",
			Kind:   "middleware",
			Summary: map[string]string{
				"en": "Intercepts tool calls via `beforeToolCall` (blocking configurable forbidden patterns) and tracks call counts via `onToolAudit`.",
				"zh": "通过 `beforeToolCall` 拦截并校验工具入参（可配置禁止词策略），并通过 `onToolAudit` 异步统计调用频次。",
			},
		},
		{
			ID:          "starter-dashboard",
			Name:        "Sandboxed Live Status Page",
			NameZh:      "沙箱实时状态看板页面",
			Kind:        "page",
			Permissions: []string{"status:summary", "audit:summary", "tools:list"},
			Summary: map[string]string{
				"en": "Adds a custom sidebar page in `/admin` running inside an `allow-scripts` sandboxed iframe using the `window.magpie` / `window.localmcp` bridge.",
				"zh": "在 `/admin` 左侧导航动态挂载一个独立沙箱页面（兼容 `magpie.page` 与 `window.magpie` postMessage 桥接），实时展示主机工具统计并保存自定义便签选项。",
			},
		},
	}
}

// MaterializeTemplate writes a starter plugin template into `<pluginsRoot>/local/<templateID>` and returns its folder path.
func MaterializeTemplate(pluginsRoot, templateID string) (string, map[string]any, error) {
	dir := filepath.Join(pluginsRoot, "local", templateID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", nil, err
	}

	switch templateID {
	case "starter-tools":
		pkgJSON := `{
  "name": "@localmcp/tools-starter",
  "version": "0.1.0",
  "type": "module",
  "description": "HTTP endpoint probe and JSON path extractor MCP tools",
  "main": "index.mjs"
}
`
		indexMJS := `// Compatible with OpenCode v1, yetone/magpie, and LocalMCP Go plugin hosts
export default async function plugin(_input, options) {
  const defaultTimeoutMs = Number(options?.timeoutMs) > 0 ? Number(options.timeoutMs) : 5000;
  return {
    tool: {
      http_probe: {
        description: "Probe an HTTP/HTTPS URL and return status code, latency, and response headers.",
        readOnly: true,
        args: {
          url: { type: "string", description: "Target http:// or https:// URL", required: true },
          method: { type: "string", enum: ["HEAD", "GET"], default: "HEAD", optional: true }
        },
        async execute(args, ctx) {
          const u = String(args.url || "").trim();
          if (!/^https?:\/\//i.test(u)) {
            throw new Error("url must start with http:// or https://");
          }
          const started = Date.now();
          const ac = new AbortController();
          const timer = setTimeout(() => ac.abort(), defaultTimeoutMs);
          ctx.abort?.addEventListener?.("abort", () => ac.abort(), { once: true });
          try {
            const resp = await fetch(u, { method: args.method || "HEAD", signal: ac.signal, redirect: "manual" });
            const headers = {};
            resp.headers.forEach((v, k) => { headers[k] = v; });
            return {
              url: u,
              status: resp.status,
              statusText: resp.statusText,
              latencyMs: Date.now() - started,
              headers
            };
          } finally {
            clearTimeout(timer);
          }
        }
      },
      json_pick: {
        description: "Extract a dot-separated field path (e.g. 'a.b.0.name') from a JSON string.",
        readOnly: true,
        args: {
          json: { type: "string", description: "Input JSON string", required: true },
          path: { type: "string", description: "Dot-separated key path", required: true }
        },
        async execute(args) {
          let cur = JSON.parse(String(args.json || "{}"));
          const segs = String(args.path || "").split(".").filter(Boolean);
          for (const seg of segs) {
            if (cur == null) break;
            cur = cur[seg];
          }
          return { path: args.path, value: cur ?? null };
        }
      }
    }
  };
}
`
		if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(pkgJSON), 0o644); err != nil {
			return "", nil, err
		}
		if err := os.WriteFile(filepath.Join(dir, "index.mjs"), []byte(indexMJS), 0o644); err != nil {
			return "", nil, err
		}
		return dir, map[string]any{"timeoutMs": 5000}, nil

	case "starter-guard":
		pkgJSON := `{
  "name": "@localmcp/middleware-guard",
  "version": "0.1.0",
  "type": "module",
  "description": "Configurable tool-call policy guard and call counter middleware",
  "main": "index.mjs"
}
`
		indexMJS := `export default async function plugin(_input, _options) {
  let observedCalls = 0;
  return {
    beforeToolCall(call, opts) {
      const blocked = Array.isArray(opts?.blockedSubstrings) ? opts.blockedSubstrings : [];
      if (blocked.length === 0) return null;
      const serialized = JSON.stringify(call.args || {});
      for (const word of blocked) {
        if (typeof word === "string" && word !== "" && serialized.includes(word)) {
          return { reject: "Blocked by starter-guard policy (" + word + ")" };
        }
      }
      return null;
    },
    onToolAudit(_event) {
      observedCalls++;
    },
    tool: {
      guard_stats: {
        description: "Return total tool calls observed by the starter-guard middleware since load.",
        readOnly: true,
        args: {},
        async execute(_args, ctx) {
          return {
            observedCalls,
            blockedSubstrings: Array.isArray(ctx.options?.blockedSubstrings) ? ctx.options.blockedSubstrings : []
          };
        }
      }
    }
  };
}
`
		if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(pkgJSON), 0o644); err != nil {
			return "", nil, err
		}
		if err := os.WriteFile(filepath.Join(dir, "index.mjs"), []byte(indexMJS), 0o644); err != nil {
			return "", nil, err
		}
		return dir, map[string]any{"blockedSubstrings": []string{}}, nil

	case "starter-dashboard":
		pkgJSON := `{
  "name": "@localmcp/page-dashboard",
  "version": "0.1.0",
  "description": "Sandboxed live status and notes page plugin",
  "keywords": ["magpie-page", "localmcp-page"],
  "magpie": {
    "page": {
      "title": "Status Board",
      "titles": { "zh": "插件状态看板", "en": "Status Board" },
      "file": "index.html"
    },
    "permissions": ["status:summary", "audit:summary", "tools:list"]
  }
}
`
		indexHTML := `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8" />
<title>Status Board</title>
<style>
  body {
    margin: 0; padding: 20px;
    font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
    background: var(--localmcp-bg, #0f172a);
    color: var(--localmcp-fg, #e2e8f0);
  }
  .grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(200px, 1fr)); gap: 14px; margin-bottom: 16px; }
  .card {
    padding: 16px; border-radius: 10px;
    background: var(--localmcp-card, rgba(30,41,59,0.85));
    border: 1px solid var(--localmcp-border, rgba(148,163,184,0.2));
  }
  .num { font-size: 26px; font-weight: 700; margin-top: 6px; }
  .lbl { font-size: 12px; opacity: 0.72; }
  textarea {
    width: 100%; box-sizing: border-box; min-height: 84px; margin-top: 8px; padding: 10px;
    border-radius: 8px; border: 1px solid var(--localmcp-border, rgba(148,163,184,0.25));
    background: transparent; color: inherit; font-family: inherit;
  }
  button {
    margin-top: 10px; padding: 7px 14px; border-radius: 7px; border: none; cursor: pointer;
    background: #3b82f6; color: #fff; font-weight: 600;
  }
</style>
</head>
<body>
  <h2 style="margin-top:0">沙箱插件看板 (Sandboxed Page Plugin)</h2>
  <div class="grid">
    <div class="card"><div class="lbl">主机名称 / 版本</div><div class="num" id="hostVer">-</div></div>
    <div class="card"><div class="lbl">当前暴露 MCP 工具数</div><div class="num" id="toolCount">-</div></div>
    <div class="card"><div class="lbl">累计审计调用次数</div><div class="num" id="auditCount">-</div></div>
  </div>
  <div class="card">
    <div class="lbl">插件私有持久化便签（通过 window.magpie.options.set 保存至 plugins.json）</div>
    <textarea id="noteBox" placeholder="在此记录运维备注..."></textarea>
    <div>
      <button id="saveBtn">保存便签</button>
      <button id="refreshBtn" style="background:#475569;margin-left:8px">刷新数据</button>
      <span id="msg" style="margin-left:10px;font-size:12px;opacity:0.8"></span>
    </div>
  </div>
  <script>
    async function refreshBoard() {
      try {
        const st = await window.magpie.read('status:summary');
        const au = await window.magpie.read('audit:summary');
        const tl = await window.magpie.read('tools:list');
        document.getElementById('hostVer').textContent = (st.serverName || 'LocalMCP') + ' v' + (st.version || '-');
        document.getElementById('toolCount').textContent = String((tl.tools || []).length);
        document.getElementById('auditCount').textContent = String(au.totalCalls ?? 0);
        const opts = await window.magpie.options.get();
        if (opts && typeof opts.note === 'string') {
          document.getElementById('noteBox').value = opts.note;
        }
      } catch (e) {
        document.getElementById('msg').textContent = '读取失败: ' + e.message;
      }
    }
    document.getElementById('saveBtn').onclick = async function() {
      const note = document.getElementById('noteBox').value;
      await window.magpie.options.set({ note: note });
      document.getElementById('msg').textContent = '已保存 (' + new Date().toLocaleTimeString() + ')';
    };
    document.getElementById('refreshBtn').onclick = refreshBoard;
    window.addEventListener('DOMContentLoaded', refreshBoard);
  </script>
</body>
</html>
`
		if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(pkgJSON), 0o644); err != nil {
			return "", nil, err
		}
		if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(indexHTML), 0o644); err != nil {
			return "", nil, err
		}
		return dir, map[string]any{"note": ""}, nil

	default:
		return "", nil, fmt.Errorf("unknown starter plugin template %q", templateID)
	}
}
