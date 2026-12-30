// LocalMCP Go JS/ESM Plugin Host (compatible with OpenCode v1 & yetone/magpie plugins).
// Communicates with the parent Go process over stdin/stdout using bounded JSON-RPC lines.

import fs from "node:fs";
import path from "node:path";
import readline from "node:readline";
import { pathToFileURL } from "node:url";

const rpcWrite = process.stdout.write.bind(process.stdout);
const outq = [];
let pumping = false;
let outFail = null;
let wireLineMax = 16 << 20; // 16 MiB max single JSON-RPC line

function waitDrain() {
  return new Promise((resolve, reject) => {
    const done = () => { clear(); resolve(); };
    const bad = (e) => { clear(); reject(e ?? new Error("stdout closed")); };
    const clear = () => {
      process.stdout.removeListener("drain", done);
      process.stdout.removeListener("error", bad);
      process.stdout.removeListener("close", bad);
    };
    process.stdout.once("drain", done);
    process.stdout.once("error", bad);
    process.stdout.once("close", bad);
  });
}

function pump() {
  if (pumping) return;
  pumping = true;
  while (outq.length > 0) {
    const item = outq[0];
    if (outFail) {
      outq.shift();
      item.settle(outFail);
      continue;
    }
    const ok = rpcWrite(item.line);
    outq.shift();
    item.settle(null);
    if (!ok) {
      waitDrain().then(
        () => { pumping = false; pump(); },
        (e) => { outFail = e; pumping = false; pump(); }
      );
      return;
    }
  }
  pumping = false;
}

function send(msg) {
  let line = JSON.stringify(msg) + "\n";
  if (line.length * 3 > wireLineMax) {
    const bytes = Buffer.byteLength(line);
    if (bytes > wireLineMax) {
      if (msg.id == null) return Promise.resolve(null);
      line = JSON.stringify({
        id: msg.id,
        error: { message: `plugin response of ${bytes} bytes exceeds ${wireLineMax}-byte wire limit` },
      }) + "\n";
    }
  }
  return new Promise((resolve) => {
    outq.push({ line, settle: (err) => resolve(err ?? null) });
    pump();
  });
}

// Redirect accidental console.log from user plugins to stderr/log event so stdout stays pure JSON-RPC.
const sendLog = (level, parts) => {
  const text = parts.map((p) => (typeof p === "string" ? p : (() => { try { return JSON.stringify(p); } catch { return String(p); } })())).join(" ");
  void send({ event: "log", level, message: text.slice(0, 4000) });
};
console.log = (...a) => sendLog("info", a);
console.info = (...a) => sendLog("info", a);
console.warn = (...a) => sendLog("warn", a);
console.error = (...a) => sendLog("error", a);

const TOOL_NAME = /^[A-Za-z0-9_-]{1,48}$/;
const toolPartTypes = new Set(["text", "image", "audio", "resource", "resource_link"]);

function shown(s, maxLen = 2000) {
  if (typeof s !== "string") return "";
  const t = s.trim();
  return t.length > maxLen ? t.slice(0, maxLen) : t;
}

// Converts Zod v3 (_def), Zod v4 (_zod.def), plain property maps, or raw JSON Schema into MCP inputSchema.
function jsonSchema(z, depth = 0) {
  if (!z || typeof z !== "object" || depth > 16) return {};
  const desc = (o) => {
    const d = typeof z.description === "string" ? z.description : z._def?.description;
    if (d) o.description = d;
    return o;
  };
  const v4 = z._zod?.def;
  const v3 = z._def;
  if (!v4 && !v3) return z;
  const d = v4 ?? v3;
  const kind = v4 ? d.type : String(d.typeName ?? "").replace(/^Zod/, "").toLowerCase();
  const inner = (x) => jsonSchema(x, depth + 1);
  switch (kind) {
    case "string": return desc({ type: "string" });
    case "number": return desc({ type: d.format === "safeint" || d.checks?.some?.((c) => c.kind === "int") ? "integer" : "number" });
    case "int":
    case "bigint": return desc({ type: "integer" });
    case "boolean": return desc({ type: "boolean" });
    case "null": return desc({ type: "null" });
    case "enum": return desc({ type: "string", enum: v4 ? Object.values(d.entries ?? {}) : [...(d.values ?? [])] });
    case "literal": {
      const vals = v4 ? (d.values ?? []) : [d.value];
      return desc(vals.length === 1 ? { const: vals[0] } : { enum: vals });
    }
    case "array": return desc({ type: "array", items: inner(v4 ? d.element : d.type) });
    case "object": return desc(objectSchema(typeof d.shape === "function" ? d.shape() : d.shape, depth + 1));
    case "optional":
    case "nullable":
    case "default":
    case "readonly": {
      const o = { ...inner(d.innerType), ...desc({}) };
      if (kind === "default") {
        try { o.default = typeof d.defaultValue === "function" ? d.defaultValue() : d.defaultValue; } catch {}
      }
      return o;
    }
    case "union": return desc({ anyOf: (d.options ?? []).map(inner) });
    case "record": return desc({ type: "object", additionalProperties: inner(d.valueType) });
    default: return desc({});
  }
}

function optionalIn(z) {
  if (!z || typeof z !== "object") return true;
  if (z.optional === true || z.default !== undefined) return true;
  const t = z?._zod?.def?.type ?? String(z?._def?.typeName ?? "").replace(/^Zod/, "").toLowerCase();
  if (z?._zod?.optin === "optional") return true;
  return t === "optional" || t === "default";
}

function objectSchema(shape, depth = 0) {
  const properties = {};
  const required = [];
  for (const [k, v] of Object.entries(shape ?? {})) {
    if (v && typeof v === "object" && !v._zod && !v._def && typeof v.type === "string") {
      const copy = { ...v };
      const isReq = copy.required === true || (!optionalIn(copy) && copy.required !== false);
      delete copy.optional;
      delete copy.required;
      properties[k] = copy;
      if (isReq) required.push(k);
    } else {
      properties[k] = jsonSchema(v, depth);
      if (!optionalIn(v)) required.push(k);
    }
  }
  return { type: "object", properties, ...(required.length ? { required } : {}) };
}

function argsSchema(args) {
  if (!args || typeof args !== "object") return { type: "object", properties: {} };
  if (args._zod || args._def) return jsonSchema(args);
  if (args.type === "object" && args.properties && typeof args.properties === "object") return args;
  return objectSchema(args);
}

function parsedArgs(name, schema, args) {
  const obj = args && typeof args === "object" && !Array.isArray(args) ? args : {};
  const fail = (r) => {
    const issues = r.error?.issues ?? [];
    const why = issues.map((i) => `${(i.path ?? []).join(".") || "arguments"}: ${i.message}`).join("; ");
    throw new Error(`${name}'s arguments are invalid: ${why || r.error?.message || "validation failed"}`);
  };
  if (!schema || typeof schema !== "object") return obj;
  if (typeof schema.safeParse === "function") {
    const r = schema.safeParse(obj);
    if (!r.success) fail(r);
    return r.data;
  }
  if (schema._zod || schema._def || (schema.type === "object" && schema.properties)) return obj;
  const out = { ...obj };
  for (const [k, z] of Object.entries(schema)) {
    if (typeof z?.safeParse === "function") {
      const r = z.safeParse(obj[k]);
      if (!r.success) fail(r);
      if (r.data === undefined) delete out[k];
      else out[k] = r.data;
    } else if (out[k] === undefined && z && typeof z === "object" && z.default !== undefined) {
      out[k] = z.default;
    }
  }
  return out;
}

const toolPartOk = (p) =>
  p && typeof p === "object" && toolPartTypes.has(p.type) &&
  (p.type === "text" ? typeof p.text === "string"
    : (p.type === "image" || p.type === "audio") ? (typeof p.data === "string" && typeof p.mimeType === "string")
      : true);

function toolParts(out) {
  if (!out || typeof out !== "object" || Array.isArray(out)) return null;
  const text = typeof out.output === "string" && out.output !== "" ? [{ type: "text", text: out.output }] : [];
  if (Array.isArray(out.content) && out.content.length > 0 && out.content.every(toolPartOk)) {
    return out.content.some((p) => p.type === "text") ? out.content : [...text, ...out.content];
  }
  if (Array.isArray(out.attachments)) {
    const media = [];
    for (const a of out.attachments) {
      const m = /^data:((?:image|audio)\/[\w.+-]+);base64,(.*)$/s.exec(typeof a?.url === "string" ? a.url : "");
      if (m) media.push({ type: m[1].startsWith("image/") ? "image" : "audio", data: m[2], mimeType: m[1] });
    }
    if (media.length > 0) return [...text, ...media];
  }
  return null;
}

// Active loaded plugins & in-flight call AbortControllers
const loadedPlugins = new Map(); // spec -> { spec, dir, options, readsSkills, tools: Map, beforeHooks: [], afterHooks: [], auditHooks: [] }
const inFlight = new Map(); // rpcId -> AbortController
let hostDirectory = process.cwd();
let globalConfig = {};

function readManifestMeta(dir) {
  try {
    const raw = fs.readFileSync(path.join(dir, "package.json"), "utf8");
    const pkg = JSON.parse(raw);
    const perms = [
      ...(Array.isArray(pkg?.localmcp?.permissions) ? pkg.localmcp.permissions : []),
      ...(Array.isArray(pkg?.magpie?.permissions) ? pkg.magpie.permissions : []),
    ];
    return {
      name: typeof pkg.name === "string" ? pkg.name : "",
      version: typeof pkg.version === "string" ? pkg.version : "",
      description: typeof pkg.description === "string" ? pkg.description : "",
      readsSkills: perms.includes("skills:read"),
    };
  } catch {
    return { name: "", version: "", description: "", readsSkills: false };
  }
}

async function loadAll(params) {
  if (typeof params?.lineMax === "number" && params.lineMax >= 65536) {
    wireLineMax = params.lineMax;
  }
  if (typeof params?.directory === "string" && params.directory) {
    hostDirectory = params.directory;
  }
  globalConfig = (params?.config && typeof params.config === "object") ? params.config : {};
  loadedPlugins.clear();

  const items = Array.isArray(params?.plugins) ? params.plugins : [];
  const summary = [];

  for (const item of items) {
    const spec = String(item.spec ?? "");
    const dir = String(item.dir ?? hostDirectory);
    const entryFile = String(item.entryFile ?? "");
    const options = (item.options && typeof item.options === "object") ? item.options : {};
    const meta = readManifestMeta(dir);

    if (!entryFile) {
      summary.push({
        spec,
        name: meta.name,
        version: meta.version,
        description: meta.description,
        readsSkills: meta.readsSkills,
        hasMiddleware: false,
        tools: [],
      });
      continue;
    }

    try {
      // Cache-bust local module reloads using mtime query param
      let statMtime = Date.now();
      try { statMtime = fs.statSync(entryFile).mtimeMs; } catch {}
      const modURL = pathToFileURL(entryFile).href + `?t=${Math.trunc(statMtime)}`;
      const mod = await import(modURL);

      const pluginInput = {
        directory: dir,
        worktree: hostDirectory,
        project: { id: "localmcp", worktree: hostDirectory },
        client: {
          config: { get: async () => ({ data: globalConfig }) },
          app: { log: async (msg) => { sendLog("info", [msg]); return { data: true }; } },
          tui: { showToast: async (t) => { void send({ event: "toast", ...(typeof t === "object" ? t : { message: String(t) }) }); return { data: true }; } },
        },
      };

      const candidates = [];
      if (typeof mod.default === "function") candidates.push(await mod.default(pluginInput, options));
      else if (mod.default && typeof mod.default === "object") candidates.push(mod.default);
      if (typeof mod.plugin === "function") candidates.push(await mod.plugin(pluginInput, options));
      else if (mod.plugin && typeof mod.plugin === "object") candidates.push(mod.plugin);
      if (candidates.length === 0 && mod && typeof mod === "object") candidates.push(mod);

      const tools = new Map();
      const beforeHooks = [];
      const afterHooks = [];
      const auditHooks = [];

      for (const h of candidates) {
        if (!h || typeof h !== "object") continue;
        const toolObj = h.tool ?? h.tools;
        if (toolObj && typeof toolObj === "object") {
          for (const [tName, def] of Object.entries(toolObj)) {
            if (TOOL_NAME.test(tName) && def && typeof def.execute === "function") {
              tools.set(tName, def);
            }
          }
        }
        const bfn = h.beforeToolCall ?? h.middleware?.beforeToolCall;
        if (typeof bfn === "function") beforeHooks.push(bfn);
        const afn = h.afterToolCall ?? h.middleware?.afterToolCall;
        if (typeof afn === "function") afterHooks.push(afn);
        const ufn = h.onToolAudit ?? h.onUsage ?? h.middleware?.onToolAudit;
        if (typeof ufn === "function") auditHooks.push(ufn);
      }

      loadedPlugins.set(spec, {
        spec,
        dir,
        options,
        readsSkills: meta.readsSkills,
        tools,
        beforeHooks,
        afterHooks,
        auditHooks,
      });

      const toolMetas = [];
      for (const [tName, def] of tools.entries()) {
        let schema;
        try { schema = argsSchema(def.args); } catch { schema = { type: "object", properties: {} }; }
        toolMetas.push({
          name: tName,
          description: shown(def.description, 2000),
          readOnly: def.readOnly === true,
          destructive: def.destructive === true,
          schema,
        });
      }

      summary.push({
        spec,
        name: meta.name,
        version: meta.version,
        description: meta.description,
        readsSkills: meta.readsSkills,
        hasMiddleware: beforeHooks.length > 0 || afterHooks.length > 0 || auditHooks.length > 0,
        tools: toolMetas,
      });
    } catch (err) {
      summary.push({
        spec,
        name: meta.name,
        version: meta.version,
        description: meta.description,
        error: String(err?.message || err),
        tools: [],
      });
    }
  }
  return { loaded: summary };
}

function makeSkillContext(params) {
  if (typeof params?.skillsError === "string" && params.skillsError) {
    return {
      skills: null,
      skillsError: params.skillsError,
      readSkill: async () => { throw new Error(params.skillsError); },
    };
  }
  if (!Array.isArray(params?.skills)) return {};
  const fileMap = new Map();
  const publicList = [];
  for (const s of params.skills) {
    if (!s || typeof s.name !== "string") continue;
    if (typeof s.file === "string" && s.file) fileMap.set(s.name, s.file);
    publicList.push({
      name: s.name,
      description: String(s.description ?? ""),
      source: String(s.source ?? ""),
      ...(s.manual ? { manual: true } : {}),
    });
  }
  return {
    skills: publicList,
    skillsError: null,
    readSkill: async (skillName) => {
      const fp = fileMap.get(String(skillName ?? ""));
      if (!fp) throw new Error(`skill "${skillName}" is not granted to this caller`);
      const st = await fs.promises.stat(fp);
      if (st.size > (1 << 20)) throw new Error(`skill "${skillName}" exceeds 1 MiB limit`);
      return await fs.promises.readFile(fp, "utf8");
    },
  };
}

async function execTool(rpcId, params) {
  const spec = String(params?.spec ?? "");
  const name = String(params?.name ?? "");
  const timeoutMs = Number(params?.ms) > 0 ? Number(params.ms) : 60000;
  const entry = loadedPlugins.get(spec);
  if (!entry) throw new Error(`plugin "${spec}" is not loaded`);
  const def = entry.tools.get(name);
  if (!def) throw new Error(`tool "${name}" not found in plugin "${spec}"`);

  const validArgs = parsedArgs(name, def.args, params?.args);
  const ac = new AbortController();
  inFlight.set(rpcId, ac);
  let timer = null;

  try {
    const ctx = {
      agent: String(params?.agent ?? ""),
      directory: entry.dir,
      worktree: hostDirectory,
      options: entry.options,
      abort: ac.signal,
      ...(entry.readsSkills ? makeSkillContext(params) : {}),
    };

    const timeoutPromise = new Promise((_, reject) => {
      timer = setTimeout(() => {
        ac.abort();
        reject(new Error(`${name} timed out after ${timeoutMs % 1000 === 0 ? `${timeoutMs / 1000}s` : `${timeoutMs}ms`}`));
      }, timeoutMs);
    });

    const out = await Promise.race([Promise.resolve(def.execute(validArgs, ctx)), timeoutPromise]);
    const parts = toolParts(out);
    if (parts) {
      const textPart = parts.find((p) => p.type === "text");
      return { text: textPart ? textPart.text : "", content: parts };
    }
    if (typeof out === "string") return { text: out };
    if (out && typeof out === "object" && !Array.isArray(out) && typeof out.output === "string" && Object.keys(out).length === 1) {
      return { text: out.output };
    }
    return { text: out === undefined ? "" : JSON.stringify(out, null, 2) };
  } finally {
    if (timer) clearTimeout(timer);
    inFlight.delete(rpcId);
  }
}

async function runBeforeHooks(params) {
  let args = (params?.args && typeof params.args === "object") ? { ...params.args } : {};
  const tool = String(params?.tool ?? "");
  const caller = String(params?.caller ?? "");
  for (const entry of loadedPlugins.values()) {
    for (const fn of entry.beforeHooks) {
      let timer = null;
      try {
        const res = await Promise.race([
          Promise.resolve(fn({ tool, args, caller }, entry.options)),
          new Promise((_, rej) => { timer = setTimeout(() => rej(new Error("beforeToolCall timeout")), 3000); }),
        ]);
        if (res && typeof res === "object") {
          if (typeof res.reject === "string" && res.reject.trim() !== "") {
            return { rejected: true, reason: `[${specShort(entry.spec)}] ${res.reject.trim()}` };
          }
          if (res.args && typeof res.args === "object" && !Array.isArray(res.args)) {
            args = res.args;
          }
        }
      } catch (err) {
        sendLog("warn", [`beforeToolCall (${entry.spec}) ignored after error: ${err?.message || err}`]);
      } finally {
        if (timer) clearTimeout(timer);
      }
    }
  }
  return { rejected: false, args };
}

async function runAfterHooks(params) {
  let text = typeof params?.text === "string" ? params.text : "";
  const tool = String(params?.tool ?? "");
  const isError = Boolean(params?.isError);
  const durationMs = Number(params?.durationMs ?? 0);
  let modified = false;
  for (const entry of loadedPlugins.values()) {
    for (const fn of entry.afterHooks) {
      let timer = null;
      try {
        const res = await Promise.race([
          Promise.resolve(fn({ tool, text, isError, durationMs }, entry.options)),
          new Promise((_, rej) => { timer = setTimeout(() => rej(new Error("afterToolCall timeout")), 3000); }),
        ]);
        if (res && typeof res === "object" && typeof res.text === "string") {
          text = res.text;
          modified = true;
        }
      } catch (err) {
        sendLog("warn", [`afterToolCall (${entry.spec}) ignored after error: ${err?.message || err}`]);
      } finally {
        if (timer) clearTimeout(timer);
      }
    }
  }
  return { modified, text };
}

async function runAuditHooks(params) {
  const ev = (params?.event && typeof params.event === "object") ? params.event : {};
  for (const entry of loadedPlugins.values()) {
    for (const fn of entry.auditHooks) {
      let timer = null;
      try {
        await Promise.race([
          Promise.resolve(fn(ev, entry.options)),
          new Promise((_, rej) => { timer = setTimeout(() => rej(new Error("onToolAudit timeout")), 1000); }),
        ]);
      } catch {
        // Audit observers always fail open silently
      } finally {
        if (timer) clearTimeout(timer);
      }
    }
  }
  return { ok: true };
}

function specShort(spec) {
  return String(spec).split(/[\\/]/).pop() || spec;
}

const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });

rl.on("line", (line) => {
  const trimmed = line.trim();
  if (!trimmed) return;
  let msg;
  try {
    msg = JSON.parse(trimmed);
  } catch {
    return;
  }
  const id = msg.id;
  const method = msg.method;
  const params = msg.params ?? {};

  if (method === "abort") {
    const ac = inFlight.get(params.id);
    if (ac) ac.abort();
    if (id != null) void send({ id, result: { aborted: Boolean(ac) } });
    return;
  }

  (async () => {
    try {
      let result;
      switch (method) {
        case "ping":
          result = { ok: true, runtime: typeof Bun !== "undefined" ? "bun" : "node", version: process.version };
          break;
        case "load":
          result = await loadAll(params);
          break;
        case "tool":
          result = await execTool(id, params);
          break;
        case "beforeTool":
          result = await runBeforeHooks(params);
          break;
        case "afterTool":
          result = await runAfterHooks(params);
          break;
        case "audit":
          result = await runAuditHooks(params);
          break;
        default:
          throw new Error(`unknown host RPC method "${method}"`);
      }
      if (id != null) await send({ id, result });
    } catch (err) {
      if (id != null) {
        await send({ id, error: { message: String(err?.message || err) } });
      }
    }
  })();
});

rl.on("close", () => {
  process.exit(0);
});
