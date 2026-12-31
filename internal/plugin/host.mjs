// LocalMCP Go Standalone JS/ESM Plugin Host (100% compatible with OpenCode v1 & yetone/magpie plugins).
// Runs standalone on Node.js >= 18 or Bun over stdin/stdout JSON-RPC without requiring Magpie installed.

import { AsyncLocalStorage } from "node:async_hooks";
import childProcess from "node:child_process";
import { randomUUID } from "node:crypto";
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

// Keep stdout 100% pure JSON-RPC: redirect any plugin console.* or process.stdout.write to log/stderr.
const sendLog = (level, parts) => {
  const text = parts.map((p) => {
    if (typeof p === "string") return p;
    try { return JSON.stringify(p); } catch { return String(p); }
  }).join(" ");
  void send({ event: "log", level, message: text.slice(0, 4000) });
};
console.log = (...a) => sendLog("info", a);
console.info = (...a) => sendLog("info", a);
console.debug = (...a) => sendLog("info", a);
console.warn = (...a) => sendLog("warn", a);
console.error = (...a) => sendLog("error", a);
process.stdout.write = (chunk, enc, cb) => process.stderr.write(chunk, enc, cb);

// Guard child processes spawned by plugins (e.g. CLI auth helpers) so they cannot steal JSON-RPC stdin/stdout.
const inheritsStdio = (v, fd) => v === "inherit" || v === fd || v === (fd ? process.stdout : process.stdin);
function guardSpawnOptions(opts) {
  if (!opts || typeof opts !== "object") {
    return { stdio: ["ignore", 2, 2] };
  }
  const next = { ...opts };
  if (Array.isArray(next.stdio)) {
    next.stdio = [...next.stdio];
    if (inheritsStdio(next.stdio[0], 0)) next.stdio[0] = "ignore";
    if (inheritsStdio(next.stdio[1], 1)) next.stdio[1] = 2;
  } else if (next.stdio === "inherit") {
    next.stdio = ["ignore", 2, 2];
  }
  return next;
}
const origSpawn = childProcess.spawn;
childProcess.spawn = function patchedSpawn(cmd, args, opts) {
  if (args && !Array.isArray(args) && typeof args === "object") {
    return origSpawn.call(this, cmd, guardSpawnOptions(args));
  }
  return origSpawn.call(this, cmd, args, guardSpawnOptions(opts));
};
if (typeof globalThis.Bun !== "undefined") {
  for (const fnName of ["spawn", "spawnSync"]) {
    const origBun = globalThis.Bun[fnName];
    if (typeof origBun === "function") {
      globalThis.Bun[fnName] = function patchedBunSpawn(a, b) {
        if (Array.isArray(a)) return origBun.call(this, a, guardSpawnOptions(b));
        if (a && typeof a === "object") {
          const copy = { ...a };
          if (inheritsStdio(copy.stdin, 0)) copy.stdin = "ignore";
          if (inheritsStdio(copy.stdout, 1)) copy.stdout = 2;
          return origBun.call(this, copy);
        }
        return origBun.call(this, a, b);
      };
    }
  }
}

// Strip internal Magpie work-dir headers before outbound vendor HTTP fetches.
const MAGPIE_INTERNAL_HEADERS = ["x-magpie-work-dir", "x-magpie-work-git"];
const nativeFetch = globalThis.fetch;
if (typeof nativeFetch === "function") {
  globalThis.fetch = Object.assign(function wrappedFetch(input, init) {
    if (typeof Request !== "undefined" && input instanceof Request && MAGPIE_INTERNAL_HEADERS.some((k) => input.headers.has(k))) {
      const h = new Headers(input.headers);
      for (const k of MAGPIE_INTERNAL_HEADERS) h.delete(k);
      input = new Request(input, { headers: h });
    }
    if (init?.headers) {
      const h = new Headers(init.headers);
      if (MAGPIE_INTERNAL_HEADERS.some((k) => h.has(k))) {
        for (const k of MAGPIE_INTERNAL_HEADERS) h.delete(k);
        init = { ...init, headers: h };
      }
    }
    return nativeFetch(input, init);
  }, nativeFetch);
}

// Portable `$` template-tag shell runner for OpenCode/Magpie plugins on both Bun and Node.js.
function makeShellTag() {
  if (typeof globalThis.Bun !== "undefined" && typeof globalThis.Bun.$ === "function") {
    return globalThis.Bun.$;
  }
  return function nodeShellTag(strings, ...values) {
    let cmd = "";
    for (let i = 0; i < strings.length; i++) {
      cmd += strings[i];
      if (i < values.length) cmd += String(values[i] ?? "");
    }
    let noThrow = false;
    let cwd = hostDirectory;
    const run = () => new Promise((resolve, reject) => {
      childProcess.exec(cmd, { cwd, windowsHide: true, maxBuffer: 8 << 20 }, (err, stdout, stderr) => {
        const exitCode = err && typeof err.code === "number" ? err.code : (err ? 1 : 0);
        const outBuf = Buffer.from(stdout ?? "", "utf8");
        const errBuf = Buffer.from(stderr ?? "", "utf8");
        if (err && !noThrow) {
          reject(Object.assign(err, { stdout: outBuf, stderr: errBuf, exitCode }));
          return;
        }
        resolve({
          stdout: outBuf,
          stderr: errBuf,
          exitCode,
          text: () => outBuf.toString("utf8"),
          json: () => JSON.parse(outBuf.toString("utf8")),
        });
      });
    });
    const chain = {
      quiet() { return chain; },
      nothrow() { noThrow = true; return chain; },
      cwd(dir) { cwd = dir; return chain; },
      async text() { return (await run()).text(); },
      async json() { return (await run()).json(); },
      then(onFulfilled, onRejected) { return run().then(onFulfilled, onRejected); },
      catch(onRejected) { return run().catch(onRejected); },
    };
    return chain;
  };
}

const TOOL_NAME = /^[A-Za-z0-9_-]{1,48}$/;
const OPTION_KEY = /^[a-z0-9_-]{1,40}$/;
const MAX_PROVIDER_OPTIONS = 16;
const toolPartTypes = new Set(["text", "image", "audio", "resource", "resource_link"]);
const MODALITIES = ["text", "image", "audio", "video", "pdf"];
const NPM_DEFAULT_BASE = {
  "@ai-sdk/anthropic": "https://api.anthropic.com/v1",
  "@ai-sdk/openai": "https://api.openai.com/v1",
  "@ai-sdk/google": "https://generativelanguage.googleapis.com/v1beta",
  "@ai-sdk/github-copilot": "https://api.githubcopilot.com",
  "@ai-sdk/xai": "https://api.x.ai/v1",
  "@ai-sdk/mistral": "https://api.mistral.ai/v1",
  "@ai-sdk/groq": "https://api.groq.com/openai/v1",
  "@ai-sdk/deepseek": "https://api.deepseek.com/v1",
};

function shown(s, maxLen = 2000) {
  if (typeof s !== "string") return "";
  const t = s.trim();
  return t.length > maxLen ? t.slice(0, maxLen) : t;
}

function readJSONFile(fp) {
  try {
    return JSON.parse(fs.readFileSync(fp, "utf8"));
  } catch {
    return undefined;
  }
}

function pauseSync(ms) {
  Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, ms);
}

// ---------------- Durable plugin-auth.json Store (OpenCode & Magpie compatible) ----------------

let authPath = "";
let authCache = null; // { mtimeMs, size, all }
const AUTH_LOCK_STALE_MS = 10_000;
const accountScope = new AsyncLocalStorage(); // { provider, key }
const listingScope = new AsyncLocalStorage();

const providerOfKey = (key) => String(key ?? "").split("#")[0];

function accountsOf(all, provider) {
  return Object.keys(all ?? {})
    .filter((k) => k === provider || k.startsWith(provider + "#"))
    .sort((a, b) => (a === provider ? -1 : b === provider ? 1 : a < b ? -1 : a > b ? 1 : 0));
}

function keyForProvider(id) {
  const s = accountScope.getStore();
  return s && s.provider === id ? s.key : id;
}

function resolveAccountKey(provider, account) {
  if (account && providerOfKey(account) === provider) return account;
  return accountsOf(readAuth(), provider)[0] ?? provider;
}

function freshAccountKey(provider) {
  const all = readAuth();
  if (!(provider in all)) return provider;
  for (;;) {
    const k = provider + "#" + Math.random().toString(36).slice(2, 8);
    if (!(k in all)) return k;
  }
}

function inAccountScope(provider, key, fn) {
  return accountScope.run({ provider, key }, fn);
}

function parseAuthObj(rawText) {
  try {
    const v = JSON.parse(rawText);
    return v && typeof v === "object" && !Array.isArray(v) ? v : null;
  } catch {
    return null;
  }
}

function readAuth() {
  if (!authPath) return {};
  let st = null;
  try { st = fs.statSync(authPath); } catch {}
  if (!st) {
    authCache = null;
    return {};
  }
  if (authCache && authCache.mtimeMs === st.mtimeMs && authCache.size === st.size) {
    return authCache.all;
  }
  let raw = null;
  for (let i = 0; i < 20; i++) {
    try {
      raw = fs.readFileSync(authPath, "utf8");
      break;
    } catch (e) {
      if (e?.code === "ENOENT") return {};
      pauseSync(10);
    }
  }
  if (raw != null) {
    const parsed = parseAuthObj(raw);
    if (parsed) {
      authCache = { mtimeMs: st.mtimeMs, size: st.size, all: parsed };
      return parsed;
    }
  }
  try {
    const bak = parseAuthObj(fs.readFileSync(authPath + ".bak", "utf8"));
    if (bak) return bak;
  } catch {}
  return {};
}

function authCopy(key) {
  const all = readAuth();
  const v = key === undefined ? all : all[key];
  return v === undefined ? undefined : structuredClone(v);
}

function writeDurable(fp, buf) {
  fs.mkdirSync(path.dirname(fp), { recursive: true });
  const tmp = `${fp}.tmp-${process.pid}-${Date.now()}`;
  const fd = fs.openSync(tmp, "w", 0o600);
  try {
    fs.writeSync(fd, buf, 0, buf.length);
    fs.fsyncSync(fd);
  } finally {
    fs.closeSync(fd);
  }
  for (let i = 0; ; i++) {
    try {
      fs.renameSync(tmp, fp);
      return;
    } catch (e) {
      if (i >= 30 || !["EPERM", "EACCES", "EBUSY"].includes(e?.code)) {
        try { fs.unlinkSync(tmp); } catch {}
        throw e;
      }
      pauseSync(10);
    }
  }
}

function lockAuthFile() {
  if (!authPath) return () => {};
  const lockFp = authPath + ".lock";
  fs.mkdirSync(path.dirname(authPath), { recursive: true });
  const start = Date.now();
  for (;;) {
    try {
      fs.closeSync(fs.openSync(lockFp, "wx", 0o600));
      return () => { try { fs.unlinkSync(lockFp); } catch {} };
    } catch (e) {
      if (!["EEXIST", "EPERM", "EACCES"].includes(e?.code)) throw e;
    }
    let stale = false;
    try { stale = Date.now() - fs.statSync(lockFp).mtimeMs > AUTH_LOCK_STALE_MS; } catch {}
    if (stale || Date.now() - start > 2 * AUTH_LOCK_STALE_MS) {
      try { fs.unlinkSync(lockFp); } catch {}
    }
    pauseSync(5);
  }
}

function changeAuth(mutator) {
  if (!authPath) return false;
  const unlock = lockAuthFile();
  try {
    let curRaw = null;
    try { curRaw = fs.readFileSync(authPath); } catch {}
    const all = curRaw ? (parseAuthObj(curRaw.toString("utf8")) ?? {}) : {};
    const res = mutator(all);
    if (res !== false) {
      if (curRaw && parseAuthObj(curRaw.toString("utf8"))) {
        try { writeDurable(authPath + ".bak", curRaw); } catch {}
      }
      writeDurable(authPath, Buffer.from(JSON.stringify(all, null, 2) + "\n", "utf8"));
      authCache = null;
    }
    return res;
  } finally {
    unlock();
  }
}

// ---------------- Zod / JSON Schema & Tool Helpers ----------------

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
    case "number": return desc({ type: d.format === "safeint" || d.checks?.some?.((c) => c.kind === "int" || c._zod?.def?.format === "safeint") ? "integer" : "number" });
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
    case "readonly":
    case "catch":
    case "prefault": {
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

// ---------------- Active State: Tools, Middleware, Providers & Loaders ----------------

const loadedPlugins = new Map(); // spec -> { spec, dir, options, readsSkills, tools: Map, beforeHooks: [], afterHooks: [], auditHooks: [] }
const allHooks = [];             // { spec, dir, hooks }
const gatewayMiddlewares = [];   // { spec, options, onRequest, onEvent, onResponse }
const loaders = new Map();       // accountKey -> loader result { baseURL, apiKey, headers, fetch }
const infos = new Map();         // accountKey -> { gen, info }
const oauthSessions = new Map(); // sessionId -> { provider, key, authRes, inputs }
const renewing = new Map();      // accountKey -> Promise
const unrenewed = new Map();     // accountKey -> { at, secret, gone }
const inFlight = new Map();      // rpcId -> AbortController

let hostDirectory = process.cwd();
let globalConfig = {};
let providerConfig = { provider: {} };
let preferPlugin = {};           // providerId -> spec
let chosenProviderOptions = {};  // providerId -> { optionKey: bool }
let infoGen = 0;
let nextOAuthSession = 1;

function forgetAccount(key) {
  loaders.delete(key);
  infos.delete(key);
  infoGen++;
}

function setAuth(key, info) {
  changeAuth((all) => { all[key] = info; });
  forgetAccount(key);
  void send({ event: "auth", provider: providerOfKey(key), account: key });
}

function removeAuth(key) {
  changeAuth((all) => { delete all[key]; });
  forgetAccount(key);
  void send({ event: "auth", provider: providerOfKey(key), account: key });
}

function stubClientProxy(name) {
  return new Proxy(async () => ({ data: undefined }), {
    get(_, key) {
      if (key === "then") return undefined;
      return stubClientProxy(`${name}.${String(key)}`);
    },
    apply() {
      return Promise.resolve({ data: undefined });
    },
  });
}

function makeOpenCodeClient() {
  const known = {
    auth: {
      set: async (opts) => {
        const id = opts?.path?.id ?? opts?.id ?? opts?.providerID;
        const body = opts?.body ?? opts?.auth;
        if (typeof id === "string" && body && typeof body === "object") {
          const key = keyForProvider(id);
          const kept = changeAuth((all) => {
            if (JSON.stringify(all[key]) === JSON.stringify(body)) return false;
            all[key] = body;
          });
          if (kept !== false) {
            forgetAccount(key);
            void send({ event: "auth", provider: providerOfKey(key), account: key });
          }
        }
        return { data: true };
      },
      remove: async (opts) => {
        const id = opts?.path?.id ?? opts?.id;
        if (typeof id === "string") removeAuth(keyForProvider(id));
        return { data: true };
      },
    },
    tui: {
      showToast: async (opts) => {
        const b = opts?.body ?? (typeof opts === "object" && opts ? opts : { message: String(opts ?? "") });
        void send({ event: "toast", title: b.title ?? "", message: String(b.message ?? ""), variant: b.variant ?? "info" });
        return { data: true };
      },
    },
    app: {
      log: async (opts) => {
        const b = opts?.body ?? opts;
        if (b && typeof b === "object" && "message" in b) {
          sendLog(b.level ?? "info", [`[${b.service ?? "plugin"}] ${b.message ?? ""}`]);
        } else {
          sendLog("info", [opts]);
        }
        return { data: true };
      },
    },
    config: {
      get: async () => ({ data: providerConfig }),
    },
  };
  const wrap = (obj, name) => new Proxy(obj, {
    get(target, key) {
      if (key in target) {
        const v = target[key];
        return v && typeof v === "object" ? wrap(v, `${name}.${String(key)}`) : v;
      }
      if (key === "then") return undefined;
      return stubClientProxy(`${name}.${String(key)}`);
    },
  });
  return wrap(known, "client");
}

function activeAuthMap() {
  const m = new Map();
  for (const h of allHooks) {
    if (h.hooks?.auth?.provider) {
      m.set(h.hooks.auth.provider, { spec: h.spec, dir: h.dir, auth: h.hooks.auth });
    }
  }
  for (const h of allHooks) {
    const id = h.hooks?.auth?.provider;
    if (id && preferPlugin[id] === h.spec) {
      m.set(id, { spec: h.spec, dir: h.dir, auth: h.hooks.auth });
    }
  }
  return m;
}

function providerSwitchesOf(auth) {
  const out = [];
  if (!Array.isArray(auth?.options)) return out;
  for (const o of auth.options) {
    if (out.length >= MAX_PROVIDER_OPTIONS) break;
    if (!o || typeof o !== "object" || typeof o.key !== "string" || !OPTION_KEY.test(o.key)) continue;
    if (out.some((x) => x.key === o.key)) continue;
    const label = shown(o.label, 80);
    if (!label) continue;
    const cleanLangMap = (m, cap) => {
      if (!m || typeof m !== "object") return undefined;
      const res = {};
      for (const [k, v] of Object.entries(m)) {
        const sv = shown(v, cap);
        if (k && sv) res[k] = sv;
      }
      return Object.keys(res).length ? res : undefined;
    };
    out.push({
      key: o.key,
      label,
      labels: cleanLangMap(o.labels, 80),
      description: shown(o.description, 400),
      descriptions: cleanLangMap(o.descriptions, 400),
      default: o.default === true,
      confirm: shown(o.confirm, 300),
    });
  }
  return out;
}

function providerOptionValues(provider) {
  const own = chosenProviderOptions?.[provider] ?? {};
  const out = {};
  for (const o of providerSwitchesOf(activeAuthMap().get(provider)?.auth)) {
    out[o.key] = typeof own[o.key] === "boolean" ? own[o.key] : o.default;
  }
  return out;
}

function providerOptionValue(provider, key) {
  return providerOptionValues(provider)[key] === true;
}

function readManifestMeta(dir) {
  const pkg = readJSONFile(path.join(dir, "package.json"));
  if (!pkg || typeof pkg !== "object") {
    return { name: "", version: "", description: "", readsSkills: false, gwFiles: [], v1Entries: [], icon: "" };
  }
  const perms = [
    ...(Array.isArray(pkg?.localmcp?.permissions) ? pkg.localmcp.permissions : []),
    ...(Array.isArray(pkg?.magpie?.permissions) ? pkg.magpie.permissions : []),
  ];
  const gwFiles = [];
  for (const rel of [pkg?.localmcp?.hooks, pkg?.magpie?.hooks, pkg?.localmcp?.middleware, pkg?.magpie?.middleware]) {
    if (typeof rel === "string" && rel.trim()) {
      const p = path.resolve(dir, rel.trim());
      if (fs.existsSync(p) && !gwFiles.includes(p)) gwFiles.push(p);
    }
  }
  const v1Entries = [];
  const addEntry = (v) => {
    if (typeof v !== "string" || !v.trim()) return;
    const p = path.resolve(dir, v.trim());
    if (fs.existsSync(p) && !gwFiles.includes(p) && !v1Entries.includes(p)) v1Entries.push(p);
  };
  const pickExp = (x) => (typeof x === "string" ? x : x?.import ?? x?.default);
  const ex = pkg.exports && typeof pkg.exports === "object" && !Array.isArray(pkg.exports) ? pkg.exports : undefined;
  addEntry(pkg?.localmcp?.entry);
  if (ex) addEntry(pickExp(ex["./server"]));
  addEntry(pkg.main);
  addEntry(pkg.module);
  if (ex) addEntry(pickExp(ex["."]));
  if (typeof pkg.exports === "string") addEntry(pkg.exports);
  for (const fb of ["opencode.mjs", "index.mjs", "index.js", "index.cjs"]) {
    addEntry(fb);
  }
  const rawIcon = typeof pkg?.localmcp?.icon === "string" ? pkg.localmcp.icon : (typeof pkg?.magpie?.icon === "string" ? pkg.magpie.icon : "");
  const icon = rawIcon.length <= (3 << 19) && /^(https:\/\/|data:image\/)/i.test(rawIcon.trim()) ? rawIcon.trim() : "";
  return {
    name: typeof pkg.name === "string" ? pkg.name : "",
    version: typeof pkg.version === "string" ? pkg.version : "",
    description: typeof pkg.description === "string" ? pkg.description : "",
    readsSkills: perms.includes("skills:read"),
    defaultOptions: (pkg?.localmcp?.options && typeof pkg.localmcp.options === "object")
      ? pkg.localmcp.options
      : ((pkg?.magpie?.options && typeof pkg.magpie.options === "object") ? pkg.magpie.options : null),
    gwFiles,
    v1Entries,
    icon,
  };
}

function importFreshModule(filePath) {
  let mtime = Date.now();
  try { mtime = fs.statSync(filePath).mtimeMs; } catch {}
  return import(pathToFileURL(filePath).href + `?t=${Math.trunc(mtime)}`);
}

// Extracts OpenCode v1 / Magpie plugin factories or plain hook objects from an imported ES module.
function extractPluginUnits(mod) {
  const isGatewayOnly =
    (typeof mod.onRequest === "function" || typeof mod.onResponse === "function" || typeof mod.onEvent === "function") &&
    mod.default === undefined &&
    mod.plugin === undefined;
  if (isGatewayOnly) return { factories: [], objects: [], isGatewayMod: true };

  const d = mod.default;
  if (d && typeof d === "object") {
    if ("server" in d || "id" in d || "tui" in d) {
      return { factories: typeof d.server === "function" ? [d.server] : [], objects: [], isGatewayMod: false };
    }
    if ("setup" in d && typeof d.setup === "function") {
      // OpenCode 2.x wrapper module (`opencode2.mjs`) — caller should prefer `opencode.mjs` (`main`).
      return { factories: [], objects: [], isGatewayMod: false };
    }
    return { factories: [], objects: [d], isGatewayMod: false };
  }
  if (typeof d === "function") {
    return { factories: [d], objects: [], isGatewayMod: false };
  }
  if (typeof mod.plugin === "function") {
    return { factories: [mod.plugin], objects: [], isGatewayMod: false };
  }
  if (mod.plugin && typeof mod.plugin === "object") {
    return { factories: [], objects: [mod.plugin], isGatewayMod: false };
  }

  // Named OpenCode v1 function exports (e.g. `export { WorkBuddyAIAuthPlugin, WorkBuddyAuthPlugin }`)
  const factories = [];
  const seen = new Set();
  for (const [exportName, v] of Object.entries(mod)) {
    if (exportName.startsWith("_") || seen.has(v)) continue;
    seen.add(v);
    if (typeof v === "function") factories.push(v);
    else if (v && typeof v === "object" && typeof v.server === "function") factories.push(v.server);
  }
  if (factories.length > 0) {
    return { factories, objects: [], isGatewayMod: false };
  }
  return { factories: [], objects: [mod], isGatewayMod: false };
}

async function loadAll(params) {
  if (typeof params?.lineMax === "number" && params.lineMax >= 65536) {
    wireLineMax = params.lineMax;
  }
  if (typeof params?.directory === "string" && params.directory) {
    hostDirectory = params.directory;
  }
  if (typeof params?.authPath === "string") {
    authPath = params.authPath;
    authCache = null;
  }
  globalConfig = (params?.config && typeof params.config === "object") ? params.config : {};
  preferPlugin = (params?.prefer && typeof params.prefer === "object") ? params.prefer : {};
  chosenProviderOptions = (params?.providerOptions && typeof params.providerOptions === "object") ? params.providerOptions : {};

  loadedPlugins.clear();
  allHooks.length = 0;
  gatewayMiddlewares.length = 0;
  loaders.clear();
  infos.clear();
  infoGen++;

  const items = Array.isArray(params?.plugins) ? params.plugins : [];
  const summary = [];
  const shellTag = makeShellTag();
  const sharedClient = makeOpenCodeClient();

  for (const item of items) {
    const spec = String(item.spec ?? "");
    const dir = String(item.dir ?? hostDirectory);
    const entryFile = String(item.entryFile ?? "");
    const meta = readManifestMeta(dir);
    const rawOpts = (item.options && typeof item.options === "object" && Object.keys(item.options).length > 0)
      ? item.options
      : (meta.defaultOptions ?? {});
    const options = (rawOpts && typeof rawOpts === "object") ? rawOpts : {};

    if (!entryFile && meta.gwFiles.length === 0 && meta.v1Entries.length === 0) {
      summary.push({
        spec,
        name: meta.name,
        version: meta.version,
        description: meta.description,
        readsSkills: meta.readsSkills,
        hasMiddleware: false,
        hasGatewayMiddleware: false,
        provides: [],
        tools: [],
      });
      continue;
    }

    try {
      const pluginInput = {
        directory: dir,
        worktree: hostDirectory,
        project: { id: "localmcp", worktree: hostDirectory, time: { created: Date.now() } },
        experimental_workspace: { register() {} },
        serverUrl: new URL("http://127.0.0.1:4096"),
        $: shellTag,
        magpie: { option: providerOptionValue, options: providerOptionValues },
        client: sharedClient,
      };

      const candidates = [];
      let hasGatewayMW = false;

      // 1. Load declared Magpie gateway hooks / middleware modules (`magpie.hooks`, `magpie.middleware`)
      for (const gwFile of meta.gwFiles) {
        const gwMod = await importFreshModule(gwFile);
        if (typeof gwMod.onRequest === "function" || typeof gwMod.onEvent === "function" || typeof gwMod.onResponse === "function") {
          gatewayMiddlewares.push({
            spec,
            options,
            onRequest: typeof gwMod.onRequest === "function" ? gwMod.onRequest : null,
            onEvent: typeof gwMod.onEvent === "function" ? gwMod.onEvent : null,
            onResponse: typeof gwMod.onResponse === "function" ? gwMod.onResponse : null,
          });
          hasGatewayMW = true;
        }
      }

      // 2. Load OpenCode v1 / LocalMCP entry script(s)
      const entryCandidates = [...meta.v1Entries];
      if (entryFile && !meta.gwFiles.includes(path.resolve(entryFile)) && !entryCandidates.includes(path.resolve(entryFile))) {
        entryCandidates.unshift(path.resolve(entryFile));
      }
      for (const candFile of entryCandidates) {
        const mod = await importFreshModule(candFile);
        const extracted = extractPluginUnits(mod);
        if (extracted.isGatewayMod) {
          gatewayMiddlewares.push({
            spec,
            options,
            onRequest: typeof mod.onRequest === "function" ? mod.onRequest : null,
            onEvent: typeof mod.onEvent === "function" ? mod.onEvent : null,
            onResponse: typeof mod.onResponse === "function" ? mod.onResponse : null,
          });
          hasGatewayMW = true;
          break;
        }
        if (extracted.factories.length > 0 || extracted.objects.length > 0) {
          for (const fn of extracted.factories) {
            const res = await fn(pluginInput, options);
            if (res && typeof res === "object") candidates.push(res);
          }
          for (const obj of extracted.objects) {
            if (obj && typeof obj === "object") candidates.push(obj);
          }
          break;
        }
      }

      const tools = new Map();
      const beforeHooks = [];
      const afterHooks = [];
      const auditHooks = [];
      const provides = [];

      for (const h of candidates) {
        if (!h || typeof h !== "object") continue;
        allHooks.push({ spec, dir, hooks: h, icon: meta.icon });
        if (typeof h.auth?.provider === "string" && h.auth.provider && !provides.includes(h.auth.provider)) {
          provides.push(h.auth.provider);
        }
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
        icon: meta.icon,
        readsSkills: meta.readsSkills,
        hasMiddleware: beforeHooks.length > 0 || afterHooks.length > 0 || auditHooks.length > 0,
        hasGatewayMiddleware: hasGatewayMW,
        provides,
        tools: toolMetas,
      });
    } catch (err) {
      summary.push({
        spec,
        name: meta.name,
        version: meta.version,
        description: meta.description,
        error: String(err?.message || err),
        provides: [],
        tools: [],
      });
    }
  }

  // Run all loaded `config(cfg)` hooks to populate `providerConfig.provider`
  providerConfig = { provider: {}, ...structuredClone(globalConfig) };
  for (const h of allHooks) {
    if (typeof h.hooks?.config !== "function") continue;
    try {
      await h.hooks.config(providerConfig);
    } catch (e) {
      sendLog("warn", [`${h.spec}: config hook error: ${e?.message || e}`]);
    }
  }

  const activeAuths = activeAuthMap();
  for (const item of summary) {
    if (Array.isArray(item.provides) && item.provides.length > 0) {
      const servedBy = {};
      for (const pid of item.provides) {
        const winner = activeAuths.get(pid);
        if (winner && winner.spec !== item.spec) {
          servedBy[pid] = winner.spec;
        }
      }
      if (Object.keys(servedBy).length > 0) item.servedBy = servedBy;
    }
  }

  return { loaded: summary };
}

// ---------------- Provider Model Discovery, Auth Sign-in, Renewal, Usage & Check-in ----------------

const modalitiesObj = (list) => Object.fromEntries(MODALITIES.map((k) => [k, (list ?? ["text"]).includes(k)]));
const trueModalityKinds = (c) => (c && typeof c === "object" ? Object.keys(c).filter((k) => c[k] === true) : undefined);

function costObj(c) {
  return {
    input: Number(c?.input) || 0,
    output: Number(c?.output) || 0,
    cache: {
      read: Number(c?.cache_read ?? c?.cache?.read) || 0,
      write: Number(c?.cache_write ?? c?.cache?.write) || 0,
    },
  };
}

function classifyModelKind(id, inputs, outputs) {
  const low = String(id ?? "").toLowerCase();
  const inArr = Array.isArray(inputs) ? inputs : [];
  const outArr = Array.isArray(outputs) ? outputs : [];
  if ((inArr.includes("audio") && !inArr.includes("text")) || /transcri|whisper|\basr\b/.test(low)) {
    return "transcription";
  }
  if ((outArr.includes("audio") && !outArr.includes("text")) || /\btts\b|-speech$/.test(low)) {
    return "tts";
  }
  return "chat";
}

function whoOfAuth(a) {
  return a?.accountId ?? a?.name ?? a?.metadata?.email ?? a?.email ?? a?.account ?? "";
}

function hintOfAuth(a) {
  return a?.type === "api" && typeof a.key === "string" && a.key.length >= 10 ? a.key.slice(-4) : "";
}

function secretOfAuth(a) {
  return a?.type === "oauth" ? (a.refresh ?? a.access ?? "") : (a?.key ?? "");
}

const RENEW_LEAD_MS = 5 * 60 * 1000;
const RENEW_WAIT_MS = 15 * 1000;
const RENEW_RETRY_MS = 30 * 1000;

function renewDueAt(authHook, stored) {
  if (typeof authHook?.refresh !== "function" || stored?.type !== "oauth") return 0;
  const exp = Number(stored.expires);
  const lead = Number.isFinite(authHook.refreshLead) && authHook.refreshLead >= 0
    ? Math.min(authHook.refreshLead, 24 * 3600e3)
    : RENEW_LEAD_MS;
  return Number.isFinite(exp) && exp > 0 ? Math.max(1, exp - lead) : 0;
}

async function ensureFreshToken(provider, key) {
  const authHook = activeAuthMap().get(provider)?.auth;
  const stored = readAuth()[key];
  const due = renewDueAt(authHook, stored);
  if (!due || Date.now() < due) return;
  const fail = unrenewed.get(key);
  if (fail && fail.secret === secretOfAuth(stored) && (fail.gone || Date.now() - fail.at < RENEW_RETRY_MS)) return;
  let task = renewing.get(key);
  if (!task) {
    task = (async () => {
      const was = readAuth()[key];
      if (!renewDueAt(authHook, was) || Date.now() < renewDueAt(authHook, was)) return;
      try {
        const got = await inAccountScope(provider, key, () => authHook.refresh(structuredClone(was), provider));
        if (!got || typeof got !== "object") return;
        const { type: _t, ...fields } = got;
        const kept = changeAuth((all) => {
          const now = all[key];
          if (!now || secretOfAuth(now) !== secretOfAuth(was) || now.access !== was.access) return false;
          all[key] = { ...was, ...fields, type: "oauth" };
        });
        if (kept !== false) {
          unrenewed.delete(key);
          forgetAccount(key);
          void send({ event: "auth", provider, account: key });
        }
      } catch (e) {
        unrenewed.set(key, { at: Date.now(), secret: secretOfAuth(was), gone: e?.signIn === "expired" });
        sendLog("warn", [`${provider}: auth.refresh failed: ${e?.message || e}`]);
      }
    })().finally(() => renewing.delete(key));
    renewing.set(key, task);
  }
  let timer = null;
  await Promise.race([task, new Promise((r) => { timer = setTimeout(r, RENEW_WAIT_MS); })]);
  if (timer) clearTimeout(timer);
}

async function buildProviderInfo(id, accountKeyOpt) {
  const cfg = providerConfig.provider?.[id] ?? {};
  const out = {
    id,
    name: cfg.name ?? id,
    source: "config",
    env: cfg.env ?? [],
    options: { ...(cfg.options ?? {}) },
    npm: cfg.npm ?? "@ai-sdk/openai-compatible",
    api: cfg.api ?? cfg.options?.baseURL ?? "",
    decide: cfg.decide === true,
    searches: cfg.searches === true,
    models: {},
  };
  for (const [mKey, m] of Object.entries(cfg.models ?? {})) {
    const npm = m.provider?.npm ?? cfg.npm ?? "@ai-sdk/openai-compatible";
    out.models[mKey] = {
      id: mKey,
      providerID: id,
      name: m.name ?? mKey,
      status: m.status ?? "active",
      api: { id: m.id ?? mKey, url: m.provider?.api ?? cfg.api ?? cfg.options?.baseURL ?? "", npm },
      cost: costObj(m.cost),
      limit: { context: Number(m.limit?.context) || 0, input: Number(m.limit?.input) || 0, output: Number(m.limit?.output) || 0 },
      options: { ...(m.options ?? {}) },
      headers: { ...(m.headers ?? {}) },
      capabilities: {
        temperature: m.temperature ?? true,
        reasoning: Boolean(m.reasoning),
        attachment: Boolean(m.attachment),
        toolcall: m.tool_call ?? true,
        input: m.modalities?.input ? modalitiesObj(m.modalities.input) : { text: true, image: false, audio: false, video: false, pdf: false },
        output: m.modalities?.output ? modalitiesObj(m.modalities.output) : { text: true, image: false, audio: false, video: false, pdf: false },
      },
      variants: m.variants ?? {},
      free: m.free === true,
      rate: m.rate,
    };
  }

  const activeMap = activeAuthMap();
  const servingSpec = activeMap.get(id)?.spec;
  for (const h of allHooks) {
    const ph = h.hooks?.provider;
    if (ph?.id !== id || typeof ph.models !== "function") continue;
    if (servingSpec && h.spec !== servingSpec) continue;
    const k = accountKeyOpt ?? accountsOf(readAuth(), id)[0] ?? id;
    await ensureFreshToken(id, k);
    try {
      const given = structuredClone(out);
      const lState = { tried: false, lastOk: false, said: "" };
      const nextModels = await listingScope.run(lState, () =>
        inAccountScope(id, k, () => ph.models(given, { auth: authCopy(k) }))
      );
      if (nextModels?.[Symbol.for("magpie.fellBack")] === true) {
        out.fellBack = true;
        out.listError = "vendor model list unavailable; showing fallback models";
      }
      if (nextModels && typeof nextModels === "object") {
        out.models = Object.fromEntries(
          Object.entries(nextModels).map(([mk, mv]) => [mk, { ...mv, id: mk, providerID: id }])
        );
      }
    } catch (e) {
      out.fellBack = true;
      out.listError = String(e?.message || e);
      sendLog("warn", [`${h.spec}: provider.models(${id}) error: ${out.listError}`]);
    }
  }
  for (const [mk, mv] of Object.entries(cfg.models ?? {})) {
    if (mv?.disabled) delete out.models[mk];
  }
  return out;
}

async function cachedProviderInfo(id, key) {
  const cached = infos.get(key);
  if (cached && cached.gen === infoGen) return cached.info;
  const gen = infoGen;
  const p = await buildProviderInfo(id, key);
  if (gen === infoGen) infos.set(key, { gen, info: p });
  return p;
}

function parseRate(v) {
  const n = typeof v === "string" ? Number(v.trim().replace(/^[x×]\s*|\s*[x×]$/gi, "")) : v;
  return typeof n === "number" && Number.isFinite(n) && n > 0 ? n : 0;
}

function providerIconOf(entry) {
  const ok = (v) => (typeof v === "string" && v.trim().length <= (3 << 19) && /^(https:\/\/|data:image\/)/i.test(v.trim()) ? v.trim() : "");
  return ok(entry.auth?.icon) || ok(entry.icon) || "";
}

async function listProviders() {
  const stored = readAuth();
  const activeMap = activeAuthMap();
  // Also include providers declared purely via `config` hook (e.g. keyless/public providers without an `auth` block)
  const providerIDs = new Set([...activeMap.keys(), ...Object.keys(providerConfig.provider ?? {})]);
  const out = [];

  for (const id of providerIDs) {
    const authEntry = activeMap.get(id);
    const keys = accountsOf(stored, id);
    const primaryKey = keys[0] ?? id;
    const gen = infoGen;
    const p = await buildProviderInfo(id, primaryKey);
    if (gen === infoGen) infos.set(primaryKey, { gen, info: p });

    const firstAuth = stored[keys[0]];
    const requiresAuth = Boolean(authEntry && Array.isArray(authEntry.auth?.methods) && authEntry.auth.methods.length > 0);
    // Some plugins (like opencode-zen-free) work with a public credential even before explicit sign-in!
    const publicReady = !requiresAuth || (keys.length === 0 && Object.keys(p.models ?? {}).length > 0 && !authEntry?.auth?.methods?.every((m) => m.type === "oauth" || m.type === "api"));

    const methodsList = (authEntry?.auth?.methods ?? []).map((m, idx) => ({
      index: idx,
      type: String(m.type ?? "oauth"),
      label: shown(m.label, 120) || (m.type === "api" ? `${p.name} API Key` : `Sign in to ${p.name}`),
      ...(m.type === "api" && shown(m.placeholder, 200) ? { placeholder: shown(m.placeholder, 200) } : {}),
      hasPrompts: (Array.isArray(m.prompts) && m.prompts.length > 0) || typeof m.ask === "function",
    }));

    const models = Object.values(p.models ?? {})
      .filter((m) => m && m.status !== "deprecated")
      .map((m) => {
        const inputs = trueModalityKinds(m.capabilities?.input) ?? (Array.isArray(m.modalities?.input) ? m.modalities.input : ["text"]);
        const outputs = trueModalityKinds(m.capabilities?.output) ?? (Array.isArray(m.modalities?.output) ? m.modalities.output : ["text"]);
        const image = Boolean(m.capabilities?.input?.image || inputs.includes("image"));
        const toolCall = m.capabilities?.toolcall !== false && m.tool_call !== false;
        const kind = classifyModelKind(m.id, inputs, outputs);
        return {
          id: m.id,
          fullId: `${id}/${m.id}`,
          name: m.name ?? m.id,
          npm: m.api?.npm ?? p.npm ?? "@ai-sdk/openai-compatible",
          url: m.api?.url ?? p.api ?? "",
          apiId: m.api?.id ?? m.id,
          context: Number(m.limit?.context) || 0,
          output: Number(m.limit?.output) || 0,
          reasoning: Boolean(m.capabilities?.reasoning),
          image,
          toolCall,
          kind,
          inputs,
          outputs,
          free: m.free === true,
          rate: parseRate(m.rate),
        };
      });

    const spec = authEntry?.spec ?? allHooks.find((h) => typeof h.hooks?.config === "function")?.spec ?? "";
    const switches = providerSwitchesOf(authEntry?.auth);
    const currentSwitchValues = providerOptionValues(id);

    out.push({
      id,
      spec,
      name: p.name || id,
      npm: p.npm ?? "",
      api: p.api ?? "",
      icon: authEntry ? providerIconOf(authEntry) : "",
      methods: methodsList,
      usage: typeof authEntry?.auth?.usage === "function",
      checkin: typeof authEntry?.auth?.checkin === "function",
      options: switches.map((sw) => ({ ...sw, value: currentSwitchValues[sw.key] === true })),
      signedIn: keys.length > 0 || publicReady,
      hasStoredAccount: keys.length > 0,
      authType: firstAuth?.type ?? (publicReady && !keys.length ? "public" : ""),
      accountId: whoOfAuth(firstAuth),
      fellBack: keys.length > 0 && Boolean(p.fellBack),
      listError: keys.length > 0 && p.fellBack ? (p.listError ?? "") : "",
      accounts: keys.map((k) => ({
        key: k,
        type: stored[k]?.type ?? "",
        accountId: whoOfAuth(stored[k]),
        hint: hintOfAuth(stored[k]),
      })),
      models,
    });
  }
  return out;
}

function authHookOf(provider) {
  const a = activeAuthMap().get(provider);
  if (!a) throw new Error(`no loaded plugin serves provider "${provider}"`);
  return a.auth;
}

function promptApplies(prompt, inputs) {
  if (prompt.when) {
    const v = inputs[prompt.when.key];
    if (v === undefined) return false;
    const eq = v === prompt.when.value;
    if (prompt.when.op === "eq" ? !eq : eq) return false;
  }
  if (typeof prompt.condition === "function" && !prompt.condition(inputs)) return false;
  return true;
}

async function nextAuthPrompt({ provider, method, inputs = {} }) {
  const m = authHookOf(provider).methods?.[method];
  if (!m) throw new Error(`sign-in method #${method} not found for ${provider}`);
  if (typeof m.ask === "function") return { prompt: (await m.ask(inputs)) ?? null };
  for (const p of m.prompts ?? []) {
    if (p.key in inputs) continue;
    if (!promptApplies(p, inputs)) continue;
    return {
      prompt: {
        type: p.type ?? "text",
        key: p.key,
        message: p.message ?? p.key,
        placeholder: p.placeholder ?? "",
        options: p.type === "select" && Array.isArray(p.options)
          ? p.options.map((o) => ({ label: o.label ?? o.value, value: o.value, hint: o.hint ?? "" }))
          : undefined,
      },
    };
  }
  return { prompt: null };
}

function settleSavedAccount(provider, key) {
  const authHook = activeAuthMap().get(provider)?.auth;
  const merged = changeAuth((all) => {
    const now = all[key];
    if (!now) return false;
    const who = whoOfAuth(now);
    const secret = secretOfAuth(now);
    for (const k of accountsOf(all, provider)) {
      if (k === key) continue;
      const was = all[k];
      let isSame = false;
      if (typeof authHook?.same === "function") {
        try { isSame = Boolean(authHook.same(now, was)); } catch {}
      } else {
        const diffUID = typeof now.uid === "string" && typeof was?.uid === "string" && now.uid && was.uid && now.uid !== was.uid;
        isSame = Boolean((who && whoOfAuth(was) === who && !diffUID) || (!who && !whoOfAuth(was) && secret && secretOfAuth(was) === secret));
      }
      if (isSame) {
        all[k] = now;
        delete all[key];
        return k;
      }
    }
    return false;
  });
  if (merged) {
    forgetAccount(merged);
    forgetAccount(key);
    void send({ event: "auth", provider, account: merged });
    return merged;
  }
  return key;
}

function saveAuthResult(provider, key, result, inputs, fallbackKey) {
  const targetProvider = result?.provider ?? provider;
  if (targetProvider !== provider) key = freshAccountKey(targetProvider);
  if ("refresh" in result || "access" in result || result?.type === "oauth" || result?.source) {
    const { type: _t, provider: _p, ...rest } = result;
    setAuth(key, { type: "oauth", ...rest });
  } else if ("key" in result || fallbackKey) {
    const md = { ...(inputs && Object.keys(inputs).length ? inputs : {}), ...(result?.metadata ?? {}) };
    setAuth(key, {
      type: "api",
      key: result?.key ?? fallbackKey,
      ...(result?.accountId ? { accountId: result.accountId } : {}),
      ...(Object.keys(md).length ? { metadata: md } : {}),
    });
  }
  return { provider: targetProvider, account: settleSavedAccount(targetProvider, key) };
}

function targetSignInKey(provider, account) {
  return account && account !== "new" && providerOfKey(account) === provider ? account : freshAccountKey(provider);
}

async function authorizeOAuth({ provider, method = 0, inputs, account }) {
  const m = authHookOf(provider).methods?.[method];
  if (!m) throw new Error(`no sign-in method #${method} for ${provider}`);
  if (m.type !== "oauth") throw new Error(`method #${method} for ${provider} is ${m.type}, not oauth`);
  const key = targetSignInKey(provider, account);
  const hasQuestions = (Array.isArray(m.prompts) && m.prompts.length > 0) || typeof m.ask === "function";
  const authRes = await inAccountScope(provider, key, () => m.authorize(hasQuestions ? (inputs ?? {}) : undefined));
  const session = String(nextOAuthSession++);
  oauthSessions.set(session, { provider, key, authRes, inputs });
  return {
    session,
    url: authRes?.url ?? "",
    instructions: authRes?.instructions ?? "",
    method: authRes?.method ?? "auto",
    opened: authRes?.opened === true,
  };
}

async function completeOAuth({ session, code }) {
  const s = oauthSessions.get(String(session ?? ""));
  if (!s) throw new Error("OAuth sign-in session expired or not found");
  oauthSessions.delete(String(session));
  const r = await inAccountScope(s.provider, s.key, () =>
    s.authRes?.method === "code" ? s.authRes.callback(String(code ?? "")) : s.authRes.callback()
  );
  if (!r || r.type !== "success") {
    const why = typeof r?.error === "string" ? r.error.trim() : (r?.error?.message ?? "sign-in did not succeed");
    return { ok: false, error: why.slice(0, 500) };
  }
  return { ok: true, ...saveAuthResult(s.provider, s.key, r, s.inputs, "") };
}

async function signInAPIKey({ provider, method = 0, inputs, key, account }) {
  const methods = authHookOf(provider).methods ?? [];
  let m = methods[method];
  if (!m || m.type !== "api") {
    m = methods.find((x) => x.type === "api");
  }
  if (!m) throw new Error(`${provider} does not declare an API key sign-in method`);
  const at = targetSignInKey(provider, account);
  if (typeof m.authorize !== "function") {
    if (!key || !String(key).trim()) throw new Error("API key cannot be empty");
    const md = inputs && Object.keys(inputs).length ? { metadata: inputs } : {};
    setAuth(at, { type: "api", key: String(key).trim(), ...md });
    return { ok: true, provider, account: settleSavedAccount(provider, at) };
  }
  const cleanKey = String(key ?? "").trim();
  const mergedInputs = { ...(inputs ?? {}), ...(cleanKey ? { key: cleanKey, apiKey: cleanKey } : {}) };
  const r = await inAccountScope(provider, at, () => m.authorize(mergedInputs, cleanKey));
  if (!r || r.type !== "success") {
    const why = typeof r?.error === "string" ? r.error.trim() : (r?.error?.message ?? "API key verification failed");
    return { ok: false, error: why.slice(0, 500) };
  }
  return { ok: true, ...saveAuthResult(provider, at, r, inputs, String(key ?? "").trim()) };
}

function signOutProvider({ provider, account }) {
  const keys = account ? [account] : accountsOf(readAuth(), provider);
  for (const k of keys) removeAuth(k);
  return { ok: true, removed: keys };
}

async function queryProviderUsage({ provider, account }) {
  const authHook = authHookOf(provider);
  if (typeof authHook.usage !== "function") throw new Error(`${provider} plugin does not support usage queries`);
  const key = resolveAccountKey(provider, account);
  if (!readAuth()[key]) throw new Error(`${provider} is not signed in`);
  await ensureFreshToken(provider, key);
  const p = await cachedProviderInfo(provider, key);
  const u = (await inAccountScope(provider, key, () => authHook.usage(async () => authCopy(key), structuredClone(p)))) ?? {};
  return {
    plan: typeof u.plan === "string" ? u.plan : "",
    user: typeof u.user === "string" ? u.user : "",
    balance: typeof u.balance === "string" ? u.balance : "",
    until: u.until ? String(u.until) : "",
    error: typeof u.error === "string" ? u.error : "",
    windows: Array.isArray(u.windows) ? u.windows : [],
  };
}

async function runProviderCheckin({ provider, account }) {
  const authHook = authHookOf(provider);
  if (typeof authHook.checkin !== "function") throw new Error(`${provider} plugin does not support daily check-in`);
  const key = resolveAccountKey(provider, account);
  if (!readAuth()[key]) throw new Error(`${provider} is not signed in`);
  await ensureFreshToken(provider, key);
  const p = await cachedProviderInfo(provider, key);
  const r = (await inAccountScope(provider, key, () => authHook.checkin(async () => authCopy(key), structuredClone(p)))) ?? {};
  return {
    outcome: typeof r.outcome === "string" ? r.outcome : "failed",
    credit: typeof r.credit === "number" ? r.credit : 0,
    streak: typeof r.streak === "number" ? r.streak : 0,
    message: typeof r.message === "string" ? r.message : "",
  };
}

// ---------------- Provider Loader & OpenAI Chat / Transcription Execution ----------------

async function getLoaderOptions(provider, key) {
  await ensureFreshToken(provider, key);
  if (loaders.has(key)) return loaders.get(key);
  const authHook = activeAuthMap().get(provider)?.auth;
  const stored = readAuth()[key];
  let opts = {};
  if (typeof authHook?.loader === "function") {
    const p = await cachedProviderInfo(provider, key);
    // Pass getAuth even when stored is undefined so keyless/public plugins (e.g. zen-free) can initialize their loader!
    opts = (await inAccountScope(provider, key, () => authHook.loader(async () => authCopy(key), structuredClone(p)))) ?? {};
  }
  if (!opts.apiKey && stored?.type === "api") {
    opts = { ...opts, apiKey: stored.key };
  }
  loaders.set(key, opts);
  return opts;
}

function sdkAuthHeaders(npm, apiKey) {
  if (!apiKey) return {};
  if (npm === "@ai-sdk/anthropic" || npm === "@ai-sdk/google-vertex/anthropic") return { "x-api-key": apiKey };
  if (npm === "@ai-sdk/google") return { "x-goog-api-key": apiKey };
  return { authorization: `Bearer ${apiKey}` };
}

async function resolveProviderAndModel(requestedModel, wantKind = "chat") {
  const clean = String(requestedModel ?? "").trim();
  const activeMap = activeAuthMap();
  const allIDs = [...new Set([...activeMap.keys(), ...Object.keys(providerConfig.provider ?? {})])];

  if (clean.includes("/")) {
    const slash = clean.indexOf("/");
    const pid = clean.slice(0, slash);
    const mid = clean.slice(slash + 1);
    if (allIDs.includes(pid)) {
      const key = accountsOf(readAuth(), pid)[0] ?? pid;
      const p = await cachedProviderInfo(pid, key);
      const m = p.models?.[mid] ?? { id: mid, providerID: pid, api: { id: mid, url: p.api ?? "", npm: p.npm ?? "@ai-sdk/openai-compatible" } };
      return { provider: pid, modelKey: mid, model: m, providerInfo: p };
    }
  }

  for (const pid of allIDs) {
    const keys = accountsOf(readAuth(), pid);
    const key = keys[0] ?? pid;
    const p = await cachedProviderInfo(pid, key);
    if (clean && clean !== "auto" && p.models?.[clean]) {
      return { provider: pid, modelKey: clean, model: p.models[clean], providerInfo: p };
    }
    if ((!clean || clean === "auto") && wantKind === "transcription") {
      for (const [mk, mv] of Object.entries(p.models ?? {})) {
        const inputs = trueModalityKinds(mv.capabilities?.input);
        const outputs = trueModalityKinds(mv.capabilities?.output);
        if (classifyModelKind(mk, inputs, outputs) === "transcription") {
          return { provider: pid, modelKey: mk, model: mv, providerInfo: p };
        }
      }
    }
  }
  throw new Error(clean ? `no loaded Magpie provider plugin serves model "${clean}"` : `no loaded Magpie provider plugin serves a ${wantKind} model`);
}

async function applyChatHeaders(provider, key, providerInfo, modelObj, loaderOpts, sessionID, headers) {
  const chatHeaderHooks = allHooks.filter((x) => typeof x.hooks?.["chat.headers"] === "function");
  for (const x of chatHeaderHooks) {
    const out = { headers: {} };
    try {
      await x.hooks["chat.headers"](
        {
          sessionID: sessionID || "",
          agent: "build",
          model: modelObj,
          provider: { source: "custom", info: providerInfo, options: loaderOpts },
          message: {
            id: "",
            sessionID: sessionID || "",
            role: "user",
            time: { created: Date.now() },
            agent: "build",
            model: { providerID: provider, modelID: modelObj.id },
          },
        },
        out
      );
      for (const [hk, hv] of Object.entries(out.headers ?? {})) {
        headers.set(hk, String(hv));
      }
    } catch (e) {
      sendLog("warn", [`${x.spec}: chat.headers error: ${e?.message || e}`]);
    }
  }
}

function applyGatewayEventMiddlewares(ev, mwRuns) {
  let cur = ev;
  for (const run of mwRuns) {
    if (typeof run.mw.onEvent !== "function") continue;
    try {
      const next = run.mw.onEvent(structuredClone(cur), run.ctx);
      if (next && typeof next === "object") cur = next;
    } catch {}
  }
  return cur;
}

async function assembleOpenAIChatSSE(res, fallbackModel, mwRuns) {
  const text = await res.text();
  let content = "";
  let reasoning = "";
  let finishReason = "stop";
  const toolCallsByIdx = new Map();

  for (const rawLine of text.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line.startsWith("data:")) continue;
    const dataStr = line.slice(5).trim();
    if (!dataStr || dataStr === "[DONE]") continue;
    let ev;
    try { ev = JSON.parse(dataStr); } catch { continue; }
    ev = applyGatewayEventMiddlewares(ev, mwRuns);
    const choice = Array.isArray(ev?.choices) ? ev.choices[0] : null;
    if (!choice) continue;
    if (choice.finish_reason) finishReason = choice.finish_reason;
    const delta = choice.delta ?? choice.message;
    if (!delta) continue;
    if (typeof delta.content === "string") content += delta.content;
    if (typeof delta.reasoning_content === "string") reasoning += delta.reasoning_content;
    else if (typeof delta.reasoning === "string") reasoning += delta.reasoning;
    if (Array.isArray(delta.tool_calls)) {
      for (const tc of delta.tool_calls) {
        const idx = typeof tc.index === "number" ? tc.index : toolCallsByIdx.size;
        let cur = toolCallsByIdx.get(idx);
        if (!cur) {
          cur = { id: tc.id || `call_${idx}`, type: "function", function: { name: "", arguments: "" } };
          toolCallsByIdx.set(idx, cur);
        }
        if (tc.id) cur.id = tc.id;
        if (tc.function?.name) cur.function.name += tc.function.name;
        if (tc.function?.arguments) cur.function.arguments += tc.function.arguments;
      }
    }
  }

  const toolCalls = [...toolCallsByIdx.entries()].sort((a, b) => a[0] - b[0]).map(([, v]) => v);
  const message = { role: "assistant", content };
  if (reasoning) message.reasoning_content = reasoning;
  if (toolCalls.length > 0) message.tool_calls = toolCalls;
  return {
    id: "chatcmpl_" + randomUUID().slice(0, 12),
    object: "chat.completion",
    created: Math.floor(Date.now() / 1000),
    model: fallbackModel,
    choices: [{ index: 0, message, finish_reason: toolCalls.length > 0 ? "tool_calls" : finishReason }],
  };
}

function openAIToAnthropicPayload(chatBody, apiModelId) {
  let systemText = "";
  const messages = [];
  for (const m of chatBody.messages ?? []) {
    if (m.role === "system" || m.role === "developer") {
      const txt = typeof m.content === "string"
        ? m.content
        : (Array.isArray(m.content) ? m.content.map((p) => p?.text ?? "").join("\n") : "");
      if (txt) systemText = systemText ? `${systemText}\n\n${txt}` : txt;
      continue;
    }
    if (m.role === "tool") {
      messages.push({
        role: "user",
        content: [{ type: "tool_result", tool_use_id: m.tool_call_id || "call_0", content: String(m.content ?? "") }],
      });
      continue;
    }
    const blocks = [];
    if (typeof m.content === "string" && m.content) {
      blocks.push({ type: "text", text: m.content });
    } else if (Array.isArray(m.content)) {
      for (const part of m.content) {
        if (part?.type === "text" && part.text) {
          blocks.push({ type: "text", text: part.text });
        } else if (part?.type === "image_url") {
          const url = String(part.image_url?.url ?? "");
          const match = /^data:(image\/[\w.+-]+);base64,(.+)$/s.exec(url);
          if (match) {
            blocks.push({ type: "image", source: { type: "base64", media_type: match[1], data: match[2] } });
          }
        }
      }
    }
    if (m.role === "assistant" && Array.isArray(m.tool_calls)) {
      for (const tc of m.tool_calls) {
        let inputObj = {};
        try { inputObj = JSON.parse(tc.function?.arguments || "{}"); } catch {}
        blocks.push({ type: "tool_use", id: tc.id || `toolu_${randomUUID().slice(0, 8)}`, name: tc.function?.name ?? "", input: inputObj });
      }
    }
    if (blocks.length > 0) messages.push({ role: m.role === "assistant" ? "assistant" : "user", content: blocks });
  }
  const out = {
    model: apiModelId,
    max_tokens: Number(chatBody.max_tokens ?? chatBody.max_completion_tokens) || 4096,
    messages,
    stream: true,
  };
  if (systemText) out.system = systemText;
  if (Array.isArray(chatBody.tools) && chatBody.tools.length > 0) {
    out.tools = chatBody.tools.map((t) => ({
      name: t.function?.name ?? t.name,
      description: t.function?.description ?? t.description ?? "",
      input_schema: t.function?.parameters ?? { type: "object", properties: {} },
    }));
  }
  return out;
}

async function parseAnthropicToOpenAI(res, ctype, modelId) {
  const blocks = [];
  if (ctype.includes("text/event-stream")) {
    const text = await res.text();
    const byIdx = new Map();
    for (const rawLine of text.split(/\r?\n/)) {
      const line = rawLine.trim();
      if (!line.startsWith("data:")) continue;
      let ev;
      try { ev = JSON.parse(line.slice(5).trim()); } catch { continue; }
      if (ev.type === "content_block_start" && ev.content_block) {
        byIdx.set(ev.index, { ...ev.content_block, _json: "" });
      } else if (ev.type === "content_block_delta" && ev.delta) {
        const b = byIdx.get(ev.index);
        if (!b) continue;
        if (ev.delta.type === "text_delta") b.text = (b.text || "") + (ev.delta.text || "");
        else if (ev.delta.type === "input_json_delta") b._json += ev.delta.partial_json || "";
      }
    }
    for (const [, b] of [...byIdx.entries()].sort((a, x) => a[0] - x[0])) {
      if (b.type === "tool_use" && b._json) {
        try { b.input = JSON.parse(b._json); } catch {}
      }
      blocks.push(b);
    }
  } else {
    const j = await res.json();
    if (Array.isArray(j?.content)) blocks.push(...j.content);
  }
  let textOut = "";
  const toolCalls = [];
  for (const b of blocks) {
    if (b?.type === "text" && b.text) textOut += (textOut ? "\n" : "") + b.text;
    else if (b?.type === "tool_use" && b.name) {
      toolCalls.push({
        id: b.id || `call_${toolCalls.length}`,
        type: "function",
        function: { name: b.name, arguments: JSON.stringify(b.input ?? {}) },
      });
    }
  }
  const msg = { role: "assistant", content: textOut };
  if (toolCalls.length > 0) msg.tool_calls = toolCalls;
  return {
    id: "chatcmpl_" + randomUUID().slice(0, 12),
    object: "chat.completion",
    created: Math.floor(Date.now() / 1000),
    model: modelId,
    choices: [{ index: 0, message: msg, finish_reason: toolCalls.length > 0 ? "tool_calls" : "stop" }],
  };
}

function openAIToResponsesPayload(chatBody, apiModelId) {
  let instructions = "";
  const input = [];
  for (const m of chatBody.messages ?? []) {
    if (m.role === "system" || m.role === "developer") {
      const txt = typeof m.content === "string"
        ? m.content
        : (Array.isArray(m.content) ? m.content.map((p) => p?.text ?? "").join("\n") : "");
      if (txt) instructions = instructions ? `${instructions}\n\n${txt}` : txt;
      continue;
    }
    if (m.role === "tool") {
      input.push({ type: "function_call_output", call_id: m.tool_call_id || "call_0", output: String(m.content ?? "") });
      continue;
    }
    const contentParts = [];
    const textType = m.role === "assistant" ? "output_text" : "input_text";
    if (typeof m.content === "string" && m.content) {
      contentParts.push({ type: textType, text: m.content });
    } else if (Array.isArray(m.content)) {
      for (const part of m.content) {
        if (part?.type === "text" && part.text) contentParts.push({ type: textType, text: part.text });
        else if (part?.type === "image_url" && part.image_url?.url) {
          contentParts.push({ type: "input_image", image_url: String(part.image_url.url) });
        }
      }
    }
    if (contentParts.length > 0) input.push({ role: m.role === "assistant" ? "assistant" : "user", content: contentParts });
    if (m.role === "assistant" && Array.isArray(m.tool_calls)) {
      for (const tc of m.tool_calls) {
        input.push({
          type: "function_call",
          call_id: tc.id || "call_0",
          name: tc.function?.name ?? "",
          arguments: tc.function?.arguments ?? "{}",
        });
      }
    }
  }
  const out = { model: apiModelId, input, stream: true };
  if (instructions) out.instructions = instructions;
  if (Array.isArray(chatBody.tools) && chatBody.tools.length > 0) {
    out.tools = chatBody.tools.map((t) => ({
      type: "function",
      name: t.function?.name ?? t.name,
      description: t.function?.description ?? "",
      parameters: t.function?.parameters ?? { type: "object", properties: {} },
    }));
  }
  return out;
}

async function parseResponsesToOpenAI(res, ctype, modelId) {
  let outputItems = [];
  let deltaText = "";
  if (ctype.includes("text/event-stream")) {
    const text = await res.text();
    for (const rawLine of text.split(/\r?\n/)) {
      const line = rawLine.trim();
      if (!line.startsWith("data:")) continue;
      let ev;
      try { ev = JSON.parse(line.slice(5).trim()); } catch { continue; }
      if (ev.type === "response.output_text.delta" && typeof ev.delta === "string") deltaText += ev.delta;
      else if (ev.type === "response.output_item.done" && ev.item) outputItems.push(ev.item);
      else if (ev.type === "response.completed" && Array.isArray(ev.response?.output)) outputItems = ev.response.output;
    }
  } else {
    const j = await res.json();
    if (Array.isArray(j?.output)) outputItems = j.output;
  }
  let textOut = "";
  const toolCalls = [];
  for (const it of outputItems) {
    if (it?.type === "message" && Array.isArray(it.content)) {
      for (const c of it.content) {
        if ((c?.type === "output_text" || c?.type === "text") && c.text) textOut += c.text;
      }
    } else if (it?.type === "function_call" && it.name) {
      toolCalls.push({
        id: it.call_id || it.id || `call_${toolCalls.length}`,
        type: "function",
        function: { name: it.name, arguments: typeof it.arguments === "string" ? it.arguments : JSON.stringify(it.arguments ?? {}) },
      });
    }
  }
  if (!textOut && deltaText) textOut = deltaText;
  const msg = { role: "assistant", content: textOut };
  if (toolCalls.length > 0) msg.tool_calls = toolCalls;
  return {
    id: "chatcmpl_" + randomUUID().slice(0, 12),
    object: "chat.completion",
    created: Math.floor(Date.now() / 1000),
    model: modelId,
    choices: [{ index: 0, message: msg, finish_reason: toolCalls.length > 0 ? "tool_calls" : "stop" }],
  };
}

async function execProviderChat(rpcId, params) {
  const payload = params?.payload && typeof params.payload === "object" ? structuredClone(params.payload) : {};
  const requestedModel = String(params?.model ?? payload.model ?? "");
  const resolved = await resolveProviderAndModel(requestedModel, "chat");
  const { provider, model, providerInfo } = resolved;
  const key = resolveAccountKey(provider, params?.account);
  const ac = new AbortController();
  inFlight.set(rpcId, ac);

  try {
    return await inAccountScope(provider, key, async () => {
      const loaderOpts = await getLoaderOptions(provider, key);
      const npm = model.api?.npm ?? providerInfo.npm ?? "@ai-sdk/openai-compatible";
      const apiModelId = model.api?.id ?? model.id;
      const base = String(loaderOpts.baseURL || model.api?.url || providerInfo.api || NPM_DEFAULT_BASE[npm] || "").replace(/\/+$/, "");
      if (!base) {
        throw new Error(`provider "${provider}" returned no endpoint URL (verify account sign-in)`);
      }

      // Run gateway `onRequest` middlewares
      let reqBodyObj = { ...payload, model: apiModelId };
      const mwRuns = [];
      for (const mw of gatewayMiddlewares) {
        const ctx = { provider, model: apiModelId, options: structuredClone(mw.options ?? {}), state: {}, signal: ac.signal };
        mwRuns.push({ mw, ctx });
        if (typeof mw.onRequest === "function") {
          try {
            const next = await mw.onRequest(structuredClone(reqBodyObj), ctx);
            if (next && typeof next === "object" && !Array.isArray(next)) reqBodyObj = next;
          } catch (e) {
            sendLog("warn", [`${mw.spec}: onRequest ignored: ${e?.message || e}`]);
          }
        }
      }

      const headers = new Headers();
      headers.set("content-type", "application/json");
      headers.set("accept", "text/event-stream, application/json");
      for (const [hk, hv] of Object.entries(sdkAuthHeaders(npm, loaderOpts.apiKey))) headers.set(hk, hv);
      for (const [hk, hv] of Object.entries(model.headers ?? {})) headers.set(hk, String(hv));
      for (const [hk, hv] of Object.entries(loaderOpts.headers ?? {})) headers.set(hk, String(hv));
      if (hostDirectory) headers.set("x-magpie-work-dir", encodeURIComponent(hostDirectory));
      await applyChatHeaders(provider, key, providerInfo, model, loaderOpts, params?.session, headers);

      const doFetch = typeof loaderOpts.fetch === "function" ? loaderOpts.fetch : globalThis.fetch;
      let targetURL = `${base}/chat/completions`;
      let wirePayload = { ...reqBodyObj, stream: true };

      const isAnthropic = npm === "@ai-sdk/anthropic" || npm === "@ai-sdk/google-vertex/anthropic";
      const isResponses = npm === "@ai-sdk/openai" || npm === "@ai-sdk/azure";
      if (isAnthropic) {
        targetURL = `${base}/messages`;
        headers.set("anthropic-version", "2023-06-01");
        wirePayload = openAIToAnthropicPayload(reqBodyObj, apiModelId);
      } else if (isResponses) {
        targetURL = `${base}/responses`;
        wirePayload = openAIToResponsesPayload(reqBodyObj, apiModelId);
      }

      const res = await doFetch(targetURL, {
        method: "POST",
        headers,
        body: JSON.stringify(wirePayload),
        signal: ac.signal,
      });

      const ctype = (res.headers.get("content-type") ?? "").toLowerCase();
      if (res.status < 200 || res.status >= 300) {
        const errText = await res.text();
        return { status: res.status, body: errText };
      }

      let completionObj;
      if (isAnthropic) {
        completionObj = await parseAnthropicToOpenAI(res, ctype, requestedModel || apiModelId);
      } else if (isResponses) {
        completionObj = await parseResponsesToOpenAI(res, ctype, requestedModel || apiModelId);
      } else if (ctype.includes("text/event-stream")) {
        completionObj = await assembleOpenAIChatSSE(res, requestedModel || apiModelId, mwRuns);
      } else {
        const rawText = await res.text();
        const trimmed = rawText.trim();
        if (trimmed.startsWith("data:")) {
          completionObj = await assembleOpenAIChatSSE(new Response(rawText), requestedModel || apiModelId, mwRuns);
        } else {
          completionObj = JSON.parse(rawText);
        }
      }

      for (const run of mwRuns) {
        if (typeof run.mw.onResponse !== "function") continue;
        try {
          run.ctx.status = res.status;
          run.ctx.success = true;
          const next = await run.mw.onResponse(structuredClone(completionObj), run.ctx);
          if (next && typeof next === "object") completionObj = next;
        } catch {}
      }

      return { status: 200, body: JSON.stringify(completionObj) };
    });
  } finally {
    inFlight.delete(rpcId);
  }
}

async function execProviderTranscribe(rpcId, params) {
  const requestedModel = String(params?.model ?? "");
  const resolved = await resolveProviderAndModel(requestedModel, "transcription");
  const { provider, model, providerInfo } = resolved;
  const key = resolveAccountKey(provider, params?.account);
  const ac = new AbortController();
  inFlight.set(rpcId, ac);

  try {
    return await inAccountScope(provider, key, async () => {
      const loaderOpts = await getLoaderOptions(provider, key);
      const npm = model.api?.npm ?? providerInfo.npm ?? "@ai-sdk/openai-compatible";
      const apiModelId = model.api?.id ?? model.id;
      const base = String(loaderOpts.baseURL || model.api?.url || providerInfo.api || NPM_DEFAULT_BASE[npm] || "").replace(/\/+$/, "");
      if (!base) {
        throw new Error(`provider "${provider}" returned no endpoint URL for audio transcription`);
      }

      const wavBuf = Buffer.from(String(params?.wavBase64 ?? ""), "base64");
      if (wavBuf.length === 0) throw new Error("empty WAV audio payload");

      // Build clean standard OpenAI multipart/form-data body using web FormData + Response -> raw ArrayBuffer
      // so both native HTTP vendors and custom plugin fetch parsers (e.g. WorkBuddy hearAsk) read `file` & `model` identically.
      const fd = new FormData();
      fd.append("file", new Blob([wavBuf], { type: "audio/wav" }), "speech.wav");
      fd.append("model", apiModelId);
      const lang = String(params?.language ?? "").trim();
      if (lang) {
        const short = lang.split("-")[0];
        if (short.length === 2) fd.append("language", short.toLowerCase());
      }
      const packedReq = new Response(fd);
      const ctype = packedReq.headers.get("content-type") ?? "";
      const rawMultipart = new Uint8Array(await packedReq.arrayBuffer());

      const headers = new Headers();
      headers.set("content-type", ctype);
      for (const [hk, hv] of Object.entries(sdkAuthHeaders(npm, loaderOpts.apiKey))) headers.set(hk, hv);
      for (const [hk, hv] of Object.entries(loaderOpts.headers ?? {})) headers.set(hk, String(hv));
      await applyChatHeaders(provider, key, providerInfo, model, loaderOpts, "", headers);

      const doFetch = typeof loaderOpts.fetch === "function" ? loaderOpts.fetch : globalThis.fetch;
      const res = await doFetch(`${base}/audio/transcriptions`, {
        method: "POST",
        headers,
        body: rawMultipart,
        signal: ac.signal,
      });
      const rawText = await res.text();
      if (res.status < 200 || res.status >= 300) {
        return { status: res.status, text: "", error: rawText.slice(0, 1000) };
      }
      let transcript = rawText.trim();
      try {
        const parsed = JSON.parse(rawText);
        if (typeof parsed?.text === "string") transcript = parsed.text.trim();
      } catch {}
      return { status: 200, model: `${provider}/${model.id}`, text: transcript };
    });
  } finally {
    inFlight.delete(rpcId);
  }
}

// ---------------- MCP Tool Execution & Tool Middleware Hooks ----------------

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
      sessionID: "",
      messageID: "",
      callID: "",
      agent: String(params?.agent ?? ""),
      directory: entry.dir,
      worktree: hostDirectory,
      options: entry.options,
      abort: ac.signal,
      metadata() {},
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
          result = { ok: true, runtime: typeof globalThis.Bun !== "undefined" ? "bun" : "node", version: process.version };
          break;
        case "load":
          result = await loadAll(params);
          break;
        case "providers":
          result = { providers: await listProviders() };
          break;
        case "prompt":
          result = await nextAuthPrompt(params);
          break;
        case "authorize":
          result = await authorizeOAuth(params);
          break;
        case "callback":
          result = await completeOAuth(params);
          break;
        case "apiKey":
          result = await signInAPIKey(params);
          break;
        case "signOut":
          result = signOutProvider(params);
          break;
        case "setProviderOptions":
          chosenProviderOptions = (params?.options && typeof params.options === "object") ? params.options : {};
          infos.clear();
          infoGen++;
          result = { ok: true };
          break;
        case "setPrefer":
          preferPlugin = (params?.prefer && typeof params.prefer === "object") ? params.prefer : {};
          loaders.clear();
          infos.clear();
          infoGen++;
          result = { ok: true };
          break;
        case "usage":
          result = await queryProviderUsage(params);
          break;
        case "checkin":
          result = await runProviderCheckin(params);
          break;
        case "providerChat":
          result = await execProviderChat(id, params);
          break;
        case "providerTranscribe":
          result = await execProviderTranscribe(id, params);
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
