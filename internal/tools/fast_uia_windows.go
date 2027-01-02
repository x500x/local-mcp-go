//go:build windows

package tools

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const winUIANoWindow = 0x08000000

const csFastUIAEngineSource = `using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Text;
using System.Threading;
using System.Windows;
using System.Windows.Automation;

public class LmcpFastUIAEngine {
    [DllImport("user32.dll")]
    private static extern IntPtr GetForegroundWindow();
    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    private static extern int GetClassName(IntPtr hWnd, StringBuilder lpClassName, int nMaxCount);
    [DllImport("user32.dll", SetLastError = true)]
    private static extern IntPtr SendMessageTimeout(IntPtr hWnd, uint Msg, UIntPtr wParam, IntPtr lParam, uint fuFlags, uint uTimeout, out UIntPtr lpdwResult);
    [DllImport("user32.dll")]
    private static extern uint GetWindowThreadProcessId(IntPtr hWnd, out uint lpdwProcessId);

    private static readonly Dictionary<string, AutomationElement> _cache = new Dictionary<string, AutomationElement>();
    private static readonly Dictionary<string, ElemMeta> _meta = new Dictionary<string, ElemMeta>();
    private static long _cacheHwnd = 0;

    private class ElemMeta {
        public string Id;
        public string Role;
        public string Name;
        public string AutomationId;
        public string ClassName;
        public string Value;
        public int ValueLen;
        public List<string> States;
        public List<string> Patterns;
        public int X, Y, W, H, ClickX, ClickY;
    }

    private static string Esc(string s) {
        if (string.IsNullOrEmpty(s)) return "";
        var sb = new StringBuilder(s.Length + 8);
        for (int i = 0; i < s.Length; i++) {
            char c = s[i];
            switch (c) {
                case '\\': sb.Append("\\\\"); break;
                case '"': sb.Append("\\\""); break;
                case '\n': sb.Append("\\n"); break;
                case '\r': sb.Append("\\r"); break;
                case '\t': sb.Append("\\t"); break;
                default:
                    if (c < 0x20) sb.Append("\\u" + ((int)c).ToString("x4"));
                    else sb.Append(c);
                    break;
            }
        }
        return sb.ToString();
    }

    private static string Clip(string s, int maxLen) {
        if (string.IsNullOrEmpty(s)) return "";
        s = s.Trim();
        if (s.Length <= maxLen) return s;
        return s.Substring(0, maxLen - 3) + "...";
    }

    private static string NormRole(ControlType ct) {
        if (ct == null) return "";
        string p = ct.ProgrammaticName ?? "";
        if (p.StartsWith("ControlType.")) p = p.Substring(12);
        switch (p.ToLowerInvariant()) {
            case "button": return "button";
            case "edit": return "edit";
            case "document": return "document";
            case "hyperlink": return "link";
            case "tabitem": return "tab";
            case "menuitem": return "menuitem";
            case "checkbox": return "checkbox";
            case "radiobutton": return "radio";
            case "combobox": return "combobox";
            case "listitem": return "listitem";
            case "treeitem": return "treeitem";
            case "splitbutton": return "splitbutton";
            case "slider": return "slider";
            case "dataitem": return "dataitem";
            case "text": return "text";
            case "headeritem": return "header";
            case "titlebar": return "titlebar";
            default: return p.ToLowerInvariant();
        }
    }

    private static bool IsInteractiveRole(string role) {
        switch (role) {
            case "button":
            case "edit":
            case "document":
            case "link":
            case "tab":
            case "menuitem":
            case "checkbox":
            case "radio":
            case "combobox":
            case "listitem":
            case "treeitem":
            case "splitbutton":
            case "slider":
            case "dataitem":
                return true;
            default:
                return false;
        }
    }

    private static bool IsIgnoredClass(string cls) {
        if (string.IsNullOrEmpty(cls)) return false;
        return cls.StartsWith("LocalMCPSkydive") || cls.StartsWith("Skydive") || cls.StartsWith("ShellHandwritingCanvas");
    }

    private static void ExtractValueAndPatterns(AutomationElement el, bool useCached, ElemMeta m) {
        m.States = new List<string>();
        m.Patterns = new List<string>();
        try {
            bool enabled = useCached ? el.Cached.IsEnabled : el.Current.IsEnabled;
            if (!enabled) m.States.Add("disabled");
        } catch {}
        try {
            bool focused = useCached ? el.Cached.HasKeyboardFocus : el.Current.HasKeyboardFocus;
            if (focused) m.States.Add("focused");
        } catch {}

        object patObj;
        try {
            bool hasVal = useCached ? el.TryGetCachedPattern(ValuePattern.Pattern, out patObj) : el.TryGetCurrentPattern(ValuePattern.Pattern, out patObj);
            var vp = patObj as ValuePattern;
            if (hasVal && vp != null) {
                m.Patterns.Add("value");
                try {
                    string v = useCached ? vp.Cached.Value : vp.Current.Value;
                    if (!string.IsNullOrEmpty(v)) {
                        m.ValueLen = v.Length;
                        m.Value = Clip(v, 220);
                    }
                } catch {}
            }
        } catch {}

        if (m.ValueLen == 0 && (m.Role == "edit" || m.Role == "document")) {
            try {
                if (el.TryGetCurrentPattern(TextPattern.Pattern, out patObj)) {
                    var tp = patObj as TextPattern;
                    if (tp != null) {
                        string docTxt = tp.DocumentRange.GetText(260);
                        if (!string.IsNullOrEmpty(docTxt)) {
                            m.ValueLen = docTxt.Length;
                            m.Value = Clip(docTxt, 220);
                        }
                    }
                }
            } catch {}
        }

        try {
            bool hasInv = useCached ? el.TryGetCachedPattern(InvokePattern.Pattern, out patObj) : el.TryGetCurrentPattern(InvokePattern.Pattern, out patObj);
            if (hasInv) m.Patterns.Add("invoke");
        } catch {}

        try {
            bool hasTog = useCached ? el.TryGetCachedPattern(TogglePattern.Pattern, out patObj) : el.TryGetCurrentPattern(TogglePattern.Pattern, out patObj);
            var tgp = patObj as TogglePattern;
            if (hasTog && tgp != null) {
                m.Patterns.Add("toggle");
                try {
                    var ts = useCached ? tgp.Cached.ToggleState : tgp.Current.ToggleState;
                    if (ts == ToggleState.On) m.States.Add("checked");
                    else if (ts == ToggleState.Indeterminate) m.States.Add("indeterminate");
                } catch {}
            }
        } catch {}

        try {
            bool hasSel = useCached ? el.TryGetCachedPattern(SelectionItemPattern.Pattern, out patObj) : el.TryGetCurrentPattern(SelectionItemPattern.Pattern, out patObj);
            var sip = patObj as SelectionItemPattern;
            if (hasSel && sip != null) {
                m.Patterns.Add("select");
                try {
                    if (useCached ? sip.Cached.IsSelected : sip.Current.IsSelected) m.States.Add("selected");
                } catch {}
            }
        } catch {}

        try {
            bool hasExp = useCached ? el.TryGetCachedPattern(ExpandCollapsePattern.Pattern, out patObj) : el.TryGetCurrentPattern(ExpandCollapsePattern.Pattern, out patObj);
            var ecp = patObj as ExpandCollapsePattern;
            if (hasExp && ecp != null) {
                m.Patterns.Add("expand");
                try {
                    var es = useCached ? ecp.Cached.ExpandCollapseState : ecp.Current.ExpandCollapseState;
                    if (es == ExpandCollapseState.Expanded) m.States.Add("expanded");
                    else if (es == ExpandCollapseState.Collapsed) m.States.Add("collapsed");
                } catch {}
            }
        } catch {}
    }

    private static void WriteMetaJson(StringBuilder sb, ElemMeta m) {
        sb.Append("{\"id\":\"").Append(Esc(m.Id)).Append("\"");
        sb.Append(",\"role\":\"").Append(Esc(m.Role)).Append("\"");
        if (!string.IsNullOrEmpty(m.Name)) sb.Append(",\"name\":\"").Append(Esc(m.Name)).Append("\"");
        if (!string.IsNullOrEmpty(m.AutomationId) && m.AutomationId != m.Name) sb.Append(",\"automationId\":\"").Append(Esc(m.AutomationId)).Append("\"");
        if (!string.IsNullOrEmpty(m.ClassName)) sb.Append(",\"className\":\"").Append(Esc(m.ClassName)).Append("\"");
        if (!string.IsNullOrEmpty(m.Value)) sb.Append(",\"value\":\"").Append(Esc(m.Value)).Append("\"");
        if (m.ValueLen > 0) sb.Append(",\"valueLen\":").Append(m.ValueLen);
        if (m.States != null && m.States.Count > 0) {
            sb.Append(",\"states\":[");
            for (int i = 0; i < m.States.Count; i++) {
                if (i > 0) sb.Append(',');
                sb.Append('"').Append(Esc(m.States[i])).Append('"');
            }
            sb.Append(']');
        }
        if (m.Patterns != null && m.Patterns.Count > 0) {
            sb.Append(",\"patterns\":[");
            for (int i = 0; i < m.Patterns.Count; i++) {
                if (i > 0) sb.Append(',');
                sb.Append('"').Append(Esc(m.Patterns[i])).Append('"');
            }
            sb.Append(']');
        }
        sb.Append(",\"x\":").Append(m.X);
        sb.Append(",\"y\":").Append(m.Y);
        sb.Append(",\"w\":").Append(m.W);
        sb.Append(",\"h\":").Append(m.H);
        sb.Append(",\"clickX\":").Append(m.ClickX);
        sb.Append(",\"clickY\":").Append(m.ClickY);
        sb.Append('}');
    }

    private static CacheRequest MakeChildCacheRequest() {
        var cr = new CacheRequest();
        cr.Add(AutomationElement.NameProperty);
        cr.Add(AutomationElement.ControlTypeProperty);
        cr.Add(AutomationElement.AutomationIdProperty);
        cr.Add(AutomationElement.ClassNameProperty);
        cr.Add(AutomationElement.BoundingRectangleProperty);
        cr.Add(AutomationElement.IsEnabledProperty);
        cr.Add(AutomationElement.IsOffscreenProperty);
        cr.Add(AutomationElement.HasKeyboardFocusProperty);
        cr.TreeScope = TreeScope.Element | TreeScope.Children;
        cr.TreeFilter = Automation.ControlViewCondition;
        return cr;
    }

    private static bool TryBuildMeta(AutomationElement el, bool useCached, Rect winRect, string id, bool fetchPatterns, out ElemMeta meta) {
        meta = null;
        try {
            bool offscreen = useCached ? el.Cached.IsOffscreen : el.Current.IsOffscreen;
            if (offscreen) return false;
            Rect r = useCached ? el.Cached.BoundingRectangle : el.Current.BoundingRectangle;
            if (r.IsEmpty || double.IsInfinity(r.X) || double.IsInfinity(r.Y) || r.Width < 4 || r.Height < 4) return false;
            if (!winRect.IsEmpty && (r.Right < winRect.Left - 8 || r.Left > winRect.Right + 8 || r.Bottom < winRect.Top - 8 || r.Top > winRect.Bottom + 8)) return false;

            var ct = useCached ? el.Cached.ControlType : el.Current.ControlType;
            string role = NormRole(ct);
            string name = Clip(useCached ? el.Cached.Name : el.Current.Name, 84);
            string aid = Clip(useCached ? el.Cached.AutomationId : el.Current.AutomationId, 48);
            string cls = Clip(useCached ? el.Cached.ClassName : el.Current.ClassName, 48);

            var m = new ElemMeta {
                Id = id,
                Role = role,
                Name = name,
                AutomationId = aid,
                ClassName = cls,
                States = new List<string>(),
                Patterns = new List<string>(),
                X = (int)Math.Round(r.X),
                Y = (int)Math.Round(r.Y),
                W = Math.Max(1, (int)Math.Round(r.Width)),
                H = Math.Max(1, (int)Math.Round(r.Height)),
            };
            m.ClickX = m.X + m.W / 2;
            m.ClickY = m.Y + m.H / 2;
            try {
                bool enabled = useCached ? el.Cached.IsEnabled : el.Current.IsEnabled;
                if (!enabled) m.States.Add("disabled");
            } catch {}
            try {
                bool focused = useCached ? el.Cached.HasKeyboardFocus : el.Current.HasKeyboardFocus;
                if (focused) m.States.Add("focused");
            } catch {}
            if (fetchPatterns) {
                ExtractValueAndPatterns(el, false, m);
            }
            meta = m;
            return true;
        } catch {
            return false;
        }
    }

    private static void WalkWindow(AutomationElement root, Rect winRect, int maxElements, int maxDepth, int budgetMs,
        List<ElemMeta> collected, Dictionary<string, AutomationElement> newCache, Dictionary<string, ElemMeta> newMeta,
        out int visited, out bool truncated) {
        visited = 0;
        truncated = false;
        int labelBudget = Math.Max(10, maxElements / 5);
        int labelsAdded = 0;
        var sw = Stopwatch.StartNew();
        var cr = MakeChildCacheRequest();

        var q = new Queue<Tuple<AutomationElement, int>>();
        q.Enqueue(Tuple.Create(root, 0));

        while (q.Count > 0) {
            if (sw.ElapsedMilliseconds >= budgetMs || visited >= 360 || collected.Count >= maxElements) {
                truncated = true;
                break;
            }
            var pair = q.Dequeue();
            AutomationElement cur = pair.Item1;
            int depth = pair.Item2;
            visited++;

            AutomationElement cachedNode;
            try {
                cachedNode = cur.GetUpdatedCache(cr);
            } catch {
                continue;
            }

            if (depth > 0) {
                ElemMeta m;
                string nextId = "e" + (collected.Count + 1);
                if (TryBuildMeta(cachedNode, true, winRect, nextId, false, out m)) {
                    bool interactive = IsInteractiveRole(m.Role);
                    bool keep = false;
                    if (interactive && (!string.IsNullOrEmpty(m.Name) || !string.IsNullOrEmpty(m.AutomationId) || m.Role == "edit" || m.Role == "document" || m.Role == "combobox")) {
                        keep = true;
                    } else if (m.Role == "text" && !string.IsNullOrEmpty(m.Name) && labelsAdded < labelBudget && m.Name.Length >= 2) {
                        keep = true;
                        labelsAdded++;
                    }
                    if (keep) {
                        // Only query Value/Text/Toggle/Select patterns on kept interactive input/stateful elements
                        if (m.Role == "edit" || m.Role == "document" || m.Role == "combobox" || m.Role == "checkbox" || m.Role == "radio" || m.Role == "tab") {
                            ExtractValueAndPatterns(cachedNode, false, m);
                        }
                        collected.Add(m);
                        newCache[m.Id] = cachedNode;
                        newMeta[m.Id] = m;
                    }
                }
            }

            if (depth < maxDepth) {
                try {
                    var children = cachedNode.CachedChildren;
                    if (children != null) {
                        for (int i = 0; i < children.Count; i++) {
                            q.Enqueue(Tuple.Create(children[i], depth + 1));
                        }
                    }
                } catch {}
            }
        }
    }

    public static string Inspect(long hwndArg, int maxElements, int maxDepth, int budgetMs) {
        var sw = Stopwatch.StartNew();
        if (maxElements <= 0) maxElements = 72;
        if (maxDepth <= 0) maxDepth = 10;
        if (budgetMs <= 0) budgetMs = 180;

        IntPtr hWnd = hwndArg > 0 ? new IntPtr(hwndArg) : GetForegroundWindow();
        if (hWnd == IntPtr.Zero) {
            return "{\"ok\":false,\"error\":\"no foreground window\"}";
        }
        var clsSb = new StringBuilder(128);
        GetClassName(hWnd, clsSb, clsSb.Capacity);
        string winClass = clsSb.ToString();
        if (IsIgnoredClass(winClass)) {
            return "{\"ok\":false,\"error\":\"foreground is overlay\"}";
        }

        AutomationElement root = null;
        try {
            root = AutomationElement.FromHandle(hWnd);
        } catch (Exception ex) {
            return "{\"ok\":false,\"error\":\"" + Esc(ex.Message) + "\"}";
        }
        if (root == null) {
            return "{\"ok\":false,\"error\":\"FromHandle returned null\"}";
        }

        string winTitle = "";
        Rect winRect = Rect.Empty;
        uint pid = 0;
        string procName = "";
        try { winTitle = Clip(root.Current.Name, 120); } catch {}
        try { winRect = root.Current.BoundingRectangle; } catch {}
        try {
            GetWindowThreadProcessId(hWnd, out pid);
            if (pid > 0) {
                using (var p = Process.GetProcessById((int)pid)) {
                    procName = p.ProcessName + ".exe";
                }
            }
        } catch {}

        var collected = new List<ElemMeta>();
        var newCache = new Dictionary<string, AutomationElement>();
        var newMeta = new Dictionary<string, ElemMeta>();
        int visited;
        bool truncated;
        bool chromiumAwakened = false;

        WalkWindow(root, winRect, maxElements, maxDepth, budgetMs, collected, newCache, newMeta, out visited, out truncated);

        // Wake Chromium/Electron accessibility tree on demand if only a bare shell appeared.
        if (collected.Count <= 3 && (winClass.IndexOf("Chrome_WidgetWin", StringComparison.OrdinalIgnoreCase) >= 0)) {
            UIntPtr res;
            SendMessageTimeout(hWnd, 0x003D, UIntPtr.Zero, new IntPtr(-4), 0x0002, 60, out res);
            Thread.Sleep(45);
            collected.Clear();
            newCache.Clear();
            newMeta.Clear();
            WalkWindow(root, winRect, maxElements, maxDepth, budgetMs, collected, newCache, newMeta, out visited, out truncated);
            if (collected.Count > 3) chromiumAwakened = true;
        }

        // Capture focused element directly (fast 1ms call, ensures deep editors/inputs are always exposed).
        ElemMeta focusedMeta = null;
        try {
            var foc = AutomationElement.FocusedElement;
            if (foc != null) {
                int fPid = 0;
                try { fPid = foc.Current.ProcessId; } catch {}
                if (pid == 0 || fPid == (int)pid) {
                    ElemMeta fm;
                    if (TryBuildMeta(foc, false, winRect, "e0", true, out fm)) {
                        // Reuse existing element ID if focused element already appeared in tree
                        foreach (var em in collected) {
                            if (em.Role == fm.Role && Math.Abs(em.ClickX - fm.ClickX) <= 8 && Math.Abs(em.ClickY - fm.ClickY) <= 8) {
                                fm.Id = em.Id;
                                if (fm.ValueLen > em.ValueLen) {
                                    em.Value = fm.Value;
                                    em.ValueLen = fm.ValueLen;
                                }
                                break;
                            }
                        }
                        if (fm.Id == "e0") {
                            newCache["e0"] = foc;
                            newMeta["e0"] = fm;
                        }
                        focusedMeta = fm;
                    }
                }
            }
        } catch {}

        _cache.Clear();
        foreach (var kv in newCache) _cache[kv.Key] = kv.Value;
        _meta.Clear();
        foreach (var kv in newMeta) _meta[kv.Key] = kv.Value;
        _cacheHwnd = hWnd.ToInt64();

        var sb = new StringBuilder(4096);
        sb.Append("{\"ok\":true,\"engine\":\"win-uia-fast-daemon\"");
        sb.Append(",\"hwnd\":").Append(hWnd.ToInt64());
        sb.Append(",\"pid\":").Append(pid);
        sb.Append(",\"process\":\"").Append(Esc(procName)).Append("\"");
        sb.Append(",\"title\":\"").Append(Esc(winTitle)).Append("\"");
        sb.Append(",\"className\":\"").Append(Esc(winClass)).Append("\"");
        sb.Append(",\"elapsedMs\":").Append(sw.ElapsedMilliseconds);
        sb.Append(",\"visitedNodes\":").Append(visited);
        if (truncated) sb.Append(",\"truncated\":true");
        if (chromiumAwakened) sb.Append(",\"chromiumAxAwakened\":true");
        if (focusedMeta != null) {
            sb.Append(",\"focused\":");
            WriteMetaJson(sb, focusedMeta);
        }
        sb.Append(",\"elements\":[");
        for (int i = 0; i < collected.Count; i++) {
            if (i > 0) sb.Append(',');
            WriteMetaJson(sb, collected[i]);
        }
        sb.Append("]}");
        return sb.ToString();
    }

    public static string Act(string action, string elemId, long hwndArg, string query, string roleFilter, string valStr, bool clearFirst) {
        var sw = Stopwatch.StartNew();
        action = (action ?? "").Trim().ToLowerInvariant();
        elemId = (elemId ?? "").Trim().ToLowerInvariant();
        query = (query ?? "").Trim();
        roleFilter = (roleFilter ?? "").Trim().ToLowerInvariant();

        if (_cache.Count == 0 || (hwndArg > 0 && _cacheHwnd != hwndArg && string.IsNullOrEmpty(elemId))) {
            Inspect(hwndArg, 72, 10, 180);
        }

        AutomationElement target = null;
        ElemMeta meta = null;
        if (!string.IsNullOrEmpty(elemId) && _cache.ContainsKey(elemId)) {
            target = _cache[elemId];
            meta = _meta[elemId];
        } else if (!string.IsNullOrEmpty(query) || !string.IsNullOrEmpty(roleFilter)) {
            string qLow = query.ToLowerInvariant();
            int bestScore = 0;
            string bestId = null;
            foreach (var kv in _meta) {
                var m = kv.Value;
                if (!string.IsNullOrEmpty(roleFilter)) {
                    bool roleOk = m.Role.IndexOf(roleFilter, StringComparison.OrdinalIgnoreCase) >= 0 ||
                        ((roleFilter == "input" || roleFilter == "textbox") && (m.Role == "edit" || m.Role == "document" || m.Role == "combobox"));
                    if (!roleOk) continue;
                }
                int sc = 0;
                if (string.IsNullOrEmpty(qLow)) {
                    sc = 50;
                    if (m.States != null && m.States.Contains("focused")) sc += 25;
                } else {
                    string nLow = (m.Name ?? "").ToLowerInvariant();
                    string aLow = (m.AutomationId ?? "").ToLowerInvariant();
                    if (nLow == qLow || aLow == qLow) sc = 100;
                    else if (nLow.StartsWith(qLow) || nLow.EndsWith(qLow)) sc = 85;
                    else if (nLow.Contains(qLow) || aLow.Contains(qLow)) sc = 72;
                }
                if (sc > bestScore) {
                    bestScore = sc;
                    bestId = kv.Key;
                }
            }
            if (bestId != null && _cache.ContainsKey(bestId)) {
                target = _cache[bestId];
                meta = _meta[bestId];
            }
        }

        if (target == null || meta == null) {
            return "{\"ok\":false,\"needsFallback\":true,\"error\":\"element not found in UIA snapshot\"}";
        }

        // Refresh live bounding rect before acting in case window scrolled/moved.
        try {
            Rect lr = target.Current.BoundingRectangle;
            if (!lr.IsEmpty && lr.Width >= 4 && lr.Height >= 4) {
                meta.ClickX = (int)Math.Round(lr.X + lr.Width / 2.0);
                meta.ClickY = (int)Math.Round(lr.Y + lr.Height / 2.0);
            }
        } catch {}

        bool ok = false;
        bool verified = false;
        bool needsFallback = false;
        string method = "";
        string newState = "";
        string actualVal = "";
        int actualLen = 0;
        string errMsg = "";
        object patObj;

        try {
            if (action == "invoke" || action == "click") {
                if (target.TryGetCurrentPattern(InvokePattern.Pattern, out patObj) && (patObj as InvokePattern) != null) {
                    ((InvokePattern)patObj).Invoke();
                    ok = true; verified = true; method = "uia_invoke";
                } else if (target.TryGetCurrentPattern(SelectionItemPattern.Pattern, out patObj) && (patObj as SelectionItemPattern) != null) {
                    ((SelectionItemPattern)patObj).Select();
                    ok = true; verified = true; method = "uia_select"; newState = "selected";
                } else if (target.TryGetCurrentPattern(TogglePattern.Pattern, out patObj) && (patObj as TogglePattern) != null) {
                    var tgp = (TogglePattern)patObj;
                    tgp.Toggle();
                    ok = true; verified = true; method = "uia_toggle";
                    try { newState = tgp.Current.ToggleState.ToString().ToLowerInvariant(); } catch {}
                } else if (target.TryGetCurrentPattern(ExpandCollapsePattern.Pattern, out patObj) && (patObj as ExpandCollapsePattern) != null) {
                    var ecp = (ExpandCollapsePattern)patObj;
                    if (ecp.Current.ExpandCollapseState == ExpandCollapseState.Expanded) ecp.Collapse();
                    else ecp.Expand();
                    ok = true; verified = true; method = "uia_expand";
                    try { newState = ecp.Current.ExpandCollapseState.ToString().ToLowerInvariant(); } catch {}
                } else {
                    needsFallback = true;
                    errMsg = "element lacks Invoke/Select/Toggle UIA pattern";
                }
            } else if (action == "set_value") {
                try { target.SetFocus(); } catch {}
                if (target.TryGetCurrentPattern(ValuePattern.Pattern, out patObj) && (patObj as ValuePattern) != null) {
                    var vp = (ValuePattern)patObj;
                    if (!vp.Current.IsReadOnly) {
                        string writeVal = valStr ?? "";
                        if (!clearFirst) {
                            string prev = "";
                            try { prev = vp.Current.Value ?? ""; } catch {}
                            writeVal = prev + writeVal;
                        }
                        vp.SetValue(writeVal);
                        ok = true; method = "uia_value";
                        try {
                            string rb = vp.Current.Value ?? "";
                            actualLen = rb.Length;
                            actualVal = Clip(rb, 220);
                            verified = (writeVal.Length == 0 && rb.Length == 0) || rb.Contains(valStr ?? "");
                        } catch { verified = true; }
                    } else {
                        needsFallback = true;
                        errMsg = "element ValuePattern is read-only";
                    }
                } else {
                    needsFallback = true;
                    errMsg = "element lacks writable ValuePattern";
                }
            } else if (action == "toggle") {
                if (target.TryGetCurrentPattern(TogglePattern.Pattern, out patObj) && (patObj as TogglePattern) != null) {
                    var tgp = (TogglePattern)patObj;
                    tgp.Toggle();
                    ok = true; verified = true; method = "uia_toggle";
                    try { newState = tgp.Current.ToggleState.ToString().ToLowerInvariant(); } catch {}
                } else {
                    needsFallback = true; errMsg = "no TogglePattern";
                }
            } else if (action == "select") {
                if (target.TryGetCurrentPattern(SelectionItemPattern.Pattern, out patObj) && (patObj as SelectionItemPattern) != null) {
                    ((SelectionItemPattern)patObj).Select();
                    ok = true; verified = true; method = "uia_select"; newState = "selected";
                } else {
                    needsFallback = true; errMsg = "no SelectionItemPattern";
                }
            } else if (action == "expand") {
                if (target.TryGetCurrentPattern(ExpandCollapsePattern.Pattern, out patObj) && (patObj as ExpandCollapsePattern) != null) {
                    var ecp = (ExpandCollapsePattern)patObj;
                    ecp.Expand();
                    ok = true; verified = true; method = "uia_expand"; newState = "expanded";
                } else {
                    needsFallback = true; errMsg = "no ExpandCollapsePattern";
                }
            } else if (action == "focus") {
                target.SetFocus();
                ok = true; verified = true; method = "uia_focus";
            } else {
                needsFallback = true; errMsg = "unsupported uia action";
            }
        } catch (Exception ex) {
            needsFallback = true;
            errMsg = ex.Message;
        }

        var sb = new StringBuilder(512);
        sb.Append("{\"ok\":").Append(ok ? "true" : "false");
        sb.Append(",\"action\":\"").Append(Esc(action)).Append("\"");
        sb.Append(",\"id\":\"").Append(Esc(meta.Id)).Append("\"");
        sb.Append(",\"role\":\"").Append(Esc(meta.Role)).Append("\"");
        sb.Append(",\"name\":\"").Append(Esc(meta.Name)).Append("\"");
        if (!string.IsNullOrEmpty(method)) sb.Append(",\"method\":\"").Append(Esc(method)).Append("\"");
        if (verified) sb.Append(",\"verified\":true");
        if (!string.IsNullOrEmpty(actualVal)) sb.Append(",\"actualValuePreview\":\"").Append(Esc(actualVal)).Append("\"");
        if (actualLen > 0) sb.Append(",\"actualValueLen\":").Append(actualLen);
        if (!string.IsNullOrEmpty(newState)) sb.Append(",\"newState\":\"").Append(Esc(newState)).Append("\"");
        sb.Append(",\"clickX\":").Append(meta.ClickX);
        sb.Append(",\"clickY\":").Append(meta.ClickY);
        if (needsFallback) sb.Append(",\"needsFallback\":true");
        sb.Append(",\"elapsedMs\":").Append(sw.ElapsedMilliseconds);
        if (!string.IsNullOrEmpty(errMsg)) sb.Append(",\"error\":\"").Append(Esc(errMsg)).Append("\"");
        sb.Append('}');
        return sb.ToString();
    }
}
`

const csFastUIAMainEntry = `
public static class LmcpFastUIAWorkerMain {
    [STAThread]
    public static void Main() {
        Console.InputEncoding = Encoding.UTF8;
        Console.OutputEncoding = Encoding.UTF8;
        try {
            var _ = AutomationElement.RootElement;
            Console.Out.WriteLine("READY");
            Console.Out.Flush();
        } catch (Exception ex) {
            Console.Out.WriteLine("NONE:" + ex.Message);
            Console.Out.Flush();
            return;
        }
        string line;
        while ((line = Console.In.ReadLine()) != null) {
            if (line.Length == 0) continue;
            try {
                string[] parts = line.Split('\t');
                string op = parts.Length > 0 ? parts[0] : "";
                if (op == "INSPECT" && parts.Length >= 5) {
                    long hwnd = long.Parse(parts[1]);
                    int maxEl = int.Parse(parts[2]);
                    int maxDepth = int.Parse(parts[3]);
                    int budgetMs = int.Parse(parts[4]);
                    Console.Out.WriteLine(LmcpFastUIAEngine.Inspect(hwnd, maxEl, maxDepth, budgetMs));
                } else if (op == "ACT" && parts.Length >= 8) {
                    string act = parts[1];
                    string eid = parts[2];
                    long hwnd = long.Parse(parts[3]);
                    string q = parts[4].Length > 0 ? Encoding.UTF8.GetString(Convert.FromBase64String(parts[4])) : "";
                    string role = parts[5];
                    string val = parts[6].Length > 0 ? Encoding.UTF8.GetString(Convert.FromBase64String(parts[6])) : "";
                    bool clr = (parts[7] == "1");
                    Console.Out.WriteLine(LmcpFastUIAEngine.Act(act, eid, hwnd, q, role, val, clr));
                } else {
                    Console.Out.WriteLine("{\"ok\":false,\"error\":\"unknown op\"}");
                }
                Console.Out.Flush();
            } catch {
                Console.Out.WriteLine("{\"ok\":false,\"needsFallback\":true,\"error\":\"worker exception\"}");
                Console.Out.Flush();
            }
        }
    }
}
`

var psFastUIAWorkerScript = "\n[Console]::InputEncoding = [System.Text.Encoding]::UTF8\n" +
	"[Console]::OutputEncoding = [System.Text.Encoding]::UTF8\n" +
	"try {\n" +
	"  Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes\n" +
	"  $cs = @'\n" + csFastUIAEngineSource + "\n'@\n" + `  Add-Type -TypeDefinition $cs -ReferencedAssemblies UIAutomationClient, UIAutomationTypes, WindowsBase
  [Console]::Out.WriteLine('READY')
  [Console]::Out.Flush()
} catch {
  [Console]::Out.WriteLine('NONE:' + $_.Exception.Message)
  [Console]::Out.Flush()
  exit 0
}

while ($null -ne ($line = [Console]::In.ReadLine())) {
  if ($line -eq '') { continue }
  try {
    $parts = $line.Split([char]9)
    $op = $parts[0]
    if ($op -eq 'INSPECT') {
      $hwnd = [int64]$parts[1]
      $maxEl = [int]$parts[2]
      $maxDepth = [int]$parts[3]
      $budgetMs = [int]$parts[4]
      $res = [LmcpFastUIAEngine]::Inspect($hwnd, $maxEl, $maxDepth, $budgetMs)
      [Console]::Out.WriteLine($res)
    } elseif ($op -eq 'ACT') {
      $act = $parts[1]
      $eid = $parts[2]
      $hwnd = [int64]$parts[3]
      $q = if ($parts[4].Length -gt 0) { [System.Text.Encoding]::UTF8.GetString([System.Convert]::FromBase64String($parts[4])) } else { '' }
      $role = $parts[5]
      $val = if ($parts[6].Length -gt 0) { [System.Text.Encoding]::UTF8.GetString([System.Convert]::FromBase64String($parts[6])) } else { '' }
      $clr = ($parts[7] -eq '1')
      $res = [LmcpFastUIAEngine]::Act($act, $eid, $hwnd, $q, $role, $val, $clr)
      [Console]::Out.WriteLine($res)
    } else {
      [Console]::Out.WriteLine('{"ok":false,"error":"unknown op"}')
    }
    [Console]::Out.Flush()
  } catch {
    [Console]::Out.WriteLine('{"ok":false,"needsFallback":true,"error":"worker exception"}')
    [Console]::Out.Flush()
  }
}
`

type winUIADaemon struct {
	mu          sync.Mutex
	cmd         *exec.Cmd
	stdin       io.WriteCloser
	stdout      *bufio.Reader
	starting    bool
	readyCh     chan struct{}
	gen         uint64
	unavailable bool
}

var (
	sharedFastUIA winUIADaemon

	fastUIAHookMu      sync.RWMutex
	fastUIAInspectHook func(ctx context.Context, hwnd int64, maxElements int) *FastUIASnapshot
	fastUIAActHook     func(ctx context.Context, req FastUIAActRequest) *FastUIAActResult

	lastFastUIAMu   sync.RWMutex
	lastFastUIASnap *FastUIASnapshot
	lastFastUIAAt   time.Time
)

// SetFastUIAHooksForTest overrides the persistent Windows UIA daemon for deterministic tests.
func SetFastUIAHooksForTest(
	inspectFn func(ctx context.Context, hwnd int64, maxElements int) *FastUIASnapshot,
	actFn func(ctx context.Context, req FastUIAActRequest) *FastUIAActResult,
) {
	fastUIAHookMu.Lock()
	fastUIAInspectHook = inspectFn
	fastUIAActHook = actFn
	fastUIAHookMu.Unlock()
}

// PrewarmFastUIA asynchronously boots and JIT-compiles the persistent Windows UIA daemon
// so the very first voice utterance or screenshot perceives Chrome/Electron/WinUI3 elements in <45ms.
func PrewarmFastUIA() {
	sharedFastUIA.mu.Lock()
	sharedFastUIA.kickStartLocked()
	sharedFastUIA.mu.Unlock()
}

// CloseFastUIA terminates the warm background Windows UIA worker process.
func CloseFastUIA() {
	sharedFastUIA.mu.Lock()
	sharedFastUIA.resetLocked()
	sharedFastUIA.mu.Unlock()
}

func (d *winUIADaemon) resetLocked() {
	if d.stdin != nil {
		_ = d.stdin.Close()
		d.stdin = nil
	}
	if d.cmd != nil && d.cmd.Process != nil {
		_ = d.cmd.Process.Kill()
		_, _ = d.cmd.Process.Wait()
	}
	d.cmd = nil
	d.stdout = nil
	d.starting = false
	d.readyCh = nil
	d.gen++
}

func findNetFrameworkCscAndWPF() (cscPath, wpfDir string, ok bool) {
	winDir := strings.TrimSpace(os.Getenv("SystemRoot"))
	if winDir == "" {
		winDir = `C:\Windows`
	}
	for _, archDir := range []string{"Framework64", "Framework"} {
		base := filepath.Join(winDir, "Microsoft.NET", archDir, "v4.0.30319")
		csc := filepath.Join(base, "csc.exe")
		wpf := filepath.Join(base, "WPF")
		if _, err := os.Stat(csc); err != nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(wpf, "UIAutomationClient.dll")); err != nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(wpf, "UIAutomationTypes.dll")); err != nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(wpf, "WindowsBase.dll")); err != nil {
			continue
		}
		return csc, wpf, true
	}
	return "", "", false
}

// ensureCompiledFastUIAHelper compiles the standalone .NET Framework UIA STA worker executable once
// into %TEMP% (keyed by source hash) so restarts boot in ~400ms instead of ~3.5s PowerShell Add-Type JIT.
func ensureCompiledFastUIAHelper() (string, error) {
	fullSrc := csFastUIAEngineSource + csFastUIAMainEntry
	sum := sha256.Sum256([]byte(fullSrc))
	hashHex := hex.EncodeToString(sum[:8])
	exePath := filepath.Join(os.TempDir(), "localmcp-fast-uia-"+hashHex+".exe")
	if st, err := os.Stat(exePath); err == nil && st.Size() > 4096 {
		return exePath, nil
	}
	csc, wpf, ok := findNetFrameworkCscAndWPF()
	if !ok {
		return "", errors.New("csc.exe or WPF UIAutomation assemblies not found")
	}
	csPath := filepath.Join(os.TempDir(), fmt.Sprintf("localmcp-fast-uia-%s-%d.cs", hashHex, time.Now().UnixNano()))
	tmpExe := filepath.Join(os.TempDir(), fmt.Sprintf("localmcp-fast-uia-%s-%d.tmp.exe", hashHex, time.Now().UnixNano()))
	if err := os.WriteFile(csPath, []byte(fullSrc), 0o600); err != nil {
		return "", err
	}
	defer os.Remove(csPath)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, csc,
		"/nologo",
		"/optimize+",
		"/target:exe",
		"/out:"+tmpExe,
		"/r:"+filepath.Join(wpf, "UIAutomationClient.dll"),
		"/r:"+filepath.Join(wpf, "UIAutomationTypes.dll"),
		"/r:"+filepath.Join(wpf, "WindowsBase.dll"),
		csPath,
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: winUIANoWindow}
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		_ = os.Remove(tmpExe)
		return "", err
	}
	if err := os.Rename(tmpExe, exePath); err != nil {
		if st, serr := os.Stat(exePath); serr == nil && st.Size() > 4096 {
			_ = os.Remove(tmpExe)
			return exePath, nil
		}
		_ = os.Remove(tmpExe)
		return "", err
	}
	return exePath, nil
}

func startFastUIACmd(cmd *exec.Cmd, readyTimeout time.Duration) (io.WriteCloser, *bufio.Reader, string, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: winUIANoWindow}
	cmd.Stderr = io.Discard
	inPipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, "", err
	}
	outPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = inPipe.Close()
		return nil, nil, "", err
	}
	if err := cmd.Start(); err != nil {
		_ = inPipe.Close()
		return nil, nil, "", err
	}
	rd := bufio.NewReaderSize(outPipe, 256*1024)
	readyLineCh := make(chan string, 1)
	go func() {
		line, rerr := rd.ReadString('\n')
		if rerr != nil {
			readyLineCh <- "NONE:eof"
			return
		}
		readyLineCh <- strings.TrimSpace(line)
	}()
	select {
	case <-time.After(readyTimeout):
		_ = inPipe.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
		return nil, nil, "", errors.New("fast UIA worker startup timed out")
	case st := <-readyLineCh:
		if st != "READY" {
			_ = inPipe.Close()
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
				_, _ = cmd.Process.Wait()
			}
			return nil, nil, st, fmt.Errorf("fast UIA worker init failed: %s", st)
		}
		return inPipe, rd, st, nil
	}
}

func materializeFastUIAWorkerScript() (string, error) {
	sum := sha256.Sum256([]byte(psFastUIAWorkerScript))
	name := "localmcp-fast-uia-" + hex.EncodeToString(sum[:8]) + ".ps1"
	p := filepath.Join(os.TempDir(), name)
	if st, err := os.Stat(p); err == nil && st.Size() == int64(len(psFastUIAWorkerScript)) {
		return p, nil
	}
	if err := os.WriteFile(p, []byte(psFastUIAWorkerScript), 0o600); err != nil {
		return "", err
	}
	return p, nil
}

// kickStartLocked starts one background boot goroutine (decoupled from short per-request contexts
// so a tight caller timeout NEVER kills a daemon mid-startup!).
// Prefers a cached standalone .NET Framework helper (~400ms cold boot) and falls back to PowerShell -STA.
func (d *winUIADaemon) kickStartLocked() chan struct{} {
	if d.unavailable || (d.cmd != nil && d.stdin != nil && d.stdout != nil) {
		return nil
	}
	if d.starting && d.readyCh != nil {
		return d.readyCh
	}
	d.starting = true
	ch := make(chan struct{})
	d.readyCh = ch
	myGen := d.gen
	go func() {
		defer close(ch)

		// 1. Fast path: cached standalone .NET Framework STA executable (~400ms startup vs ~3.5s PowerShell Add-Type).
		if helperExe, err := ensureCompiledFastUIAHelper(); err == nil && helperExe != "" {
			cmd := exec.Command(helperExe)
			if inPipe, rd, _, serr := startFastUIACmd(cmd, 8*time.Second); serr == nil {
				d.mu.Lock()
				if d.gen != myGen {
					d.mu.Unlock()
					_ = inPipe.Close()
					if cmd.Process != nil {
						_ = cmd.Process.Kill()
						_, _ = cmd.Process.Wait()
					}
					return
				}
				d.cmd = cmd
				d.stdin = inPipe
				d.stdout = rd
				d.starting = false
				d.mu.Unlock()
				return
			}
		}

		// 2. Fallback: PowerShell -STA worker script (works even when csc.exe or %TEMP% exe execution is blocked).
		ps, err := exec.LookPath("powershell.exe")
		if err != nil {
			d.mu.Lock()
			if d.gen == myGen {
				d.unavailable = true
				d.starting = false
			}
			d.mu.Unlock()
			return
		}
		scriptPath, err := materializeFastUIAWorkerScript()
		if err != nil {
			d.mu.Lock()
			if d.gen == myGen {
				d.starting = false
			}
			d.mu.Unlock()
			return
		}
		cmd := exec.Command(ps, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-STA", "-File", scriptPath)
		inPipe, rd, st, serr := startFastUIACmd(cmd, 15*time.Second)
		if serr != nil {
			d.mu.Lock()
			if d.gen == myGen {
				if strings.HasPrefix(st, "NONE:") && st != "NONE:eof" {
					d.unavailable = true
				}
				d.starting = false
			}
			d.mu.Unlock()
			return
		}
		d.mu.Lock()
		if d.gen != myGen {
			d.mu.Unlock()
			_ = inPipe.Close()
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
				_, _ = cmd.Process.Wait()
			}
			return
		}
		d.cmd = cmd
		d.stdin = inPipe
		d.stdout = rd
		d.starting = false
		d.mu.Unlock()
	}()
	return ch
}

func (d *winUIADaemon) requestLine(ctx context.Context, line string, timeout time.Duration) (string, error) {
	d.mu.Lock()
	if d.unavailable {
		d.mu.Unlock()
		return "", errors.New("Windows fast UIA daemon unavailable")
	}
	if d.cmd == nil || d.stdin == nil || d.stdout == nil {
		waitCh := d.kickStartLocked()
		d.mu.Unlock()
		if waitCh != nil {
			select {
			case <-waitCh:
			case <-ctx.Done():
				// Do NOT kill the booting daemon on caller timeout!
				return "", ctx.Err()
			}
		}
		d.mu.Lock()
	}
	if d.unavailable || d.cmd == nil || d.stdin == nil || d.stdout == nil {
		d.mu.Unlock()
		return "", errors.New("Windows fast UIA daemon not ready")
	}
	defer d.mu.Unlock()

	if _, err := io.WriteString(d.stdin, line+"\n"); err != nil {
		d.resetLocked()
		return "", err
	}
	type resp struct {
		line string
		err  error
	}
	ch := make(chan resp, 1)
	rd := d.stdout
	go func() {
		out, rerr := rd.ReadString('\n')
		ch <- resp{line: strings.TrimSpace(out), err: rerr}
	}()
	select {
	case <-ctx.Done():
		// Give the worker 400ms grace to finish writing its line cleanly so we don't kill a warm worker on tight caller deadlines.
		select {
		case r := <-ch:
			if r.err != nil {
				d.resetLocked()
			}
		case <-time.After(400 * time.Millisecond):
			d.resetLocked()
		}
		return "", ctx.Err()
	case <-time.After(timeout):
		d.resetLocked()
		return "", errors.New("fast UIA request timed out")
	case r := <-ch:
		if r.err != nil {
			d.resetLocked()
			return "", r.err
		}
		return r.line, nil
	}
}

// CaptureFastUIAWindow captures up to maxElements interactive UIA controls from hwnd (0 = foreground window)
// in ~20-60ms warm, supporting Chrome, Edge, Electron, WinUI3, Qt, and Win32 windows.
func CaptureFastUIAWindow(ctx context.Context, hwnd int64, maxElements int) *FastUIASnapshot {
	if maxElements <= 0 {
		maxElements = 72
	}
	fastUIAHookMu.RLock()
	hook := fastUIAInspectHook
	fastUIAHookMu.RUnlock()
	if hook != nil {
		snap := hook(ctx, hwnd, maxElements)
		if snap != nil && snap.OK {
			lastFastUIAMu.Lock()
			lastFastUIASnap = snap
			lastFastUIAAt = time.Now()
			lastFastUIAMu.Unlock()
		}
		return snap
	}

	reqLine := fmt.Sprintf("INSPECT\t%d\t%d\t%d\t%d", hwnd, maxElements, 10, 180)
	raw, err := sharedFastUIA.requestLine(ctx, reqLine, 1200*time.Millisecond)
	if err != nil || raw == "" {
		return nil
	}
	var snap FastUIASnapshot
	if json.Unmarshal([]byte(raw), &snap) != nil || !snap.OK {
		return nil
	}
	lastFastUIAMu.Lock()
	lastFastUIASnap = &snap
	lastFastUIAAt = time.Now()
	lastFastUIAMu.Unlock()
	return &snap
}

// ActFastUIAElement executes a native UIA pattern action (invoke/set_value/toggle/select/expand/focus)
// by element ID ("e5") or semantic query via the warm persistent UIA daemon.
func ActFastUIAElement(ctx context.Context, req FastUIAActRequest) *FastUIAActResult {
	fastUIAHookMu.RLock()
	hook := fastUIAActHook
	fastUIAHookMu.RUnlock()
	if hook != nil {
		return hook(ctx, req)
	}

	qB64 := base64.StdEncoding.EncodeToString([]byte(req.Query))
	vB64 := base64.StdEncoding.EncodeToString([]byte(req.Value))
	clr := "0"
	if req.Clear {
		clr = "1"
	}
	reqLine := strings.Join([]string{
		"ACT",
		strings.TrimSpace(req.Action),
		strings.TrimSpace(req.ID),
		strconv.FormatInt(req.HWND, 10),
		qB64,
		strings.TrimSpace(req.Role),
		vB64,
		clr,
	}, "\t")
	raw, err := sharedFastUIA.requestLine(ctx, reqLine, 1500*time.Millisecond)
	if err != nil || raw == "" {
		return &FastUIAActResult{OK: false, NeedsFallback: true, Error: fmt.Sprintf("fast UIA act failed: %v", err)}
	}
	var res FastUIAActResult
	if uerr := json.Unmarshal([]byte(raw), &res); uerr != nil {
		return &FastUIAActResult{OK: false, NeedsFallback: true, Error: "invalid fast UIA act JSON"}
	}
	return &res
}

// GetLastFastUIASnapshot returns the most recently captured FastUIASnapshot if fresh (<= 20s).
func GetLastFastUIASnapshot() *FastUIASnapshot {
	lastFastUIAMu.RLock()
	defer lastFastUIAMu.RUnlock()
	if lastFastUIASnap == nil || time.Since(lastFastUIAAt) > 20*time.Second {
		return nil
	}
	return lastFastUIASnap
}

// LookupCachedFastUIAElement resolves an element by exact ID (e.g. "e5") or scored (query, role) from the latest UIA snapshot.
func LookupCachedFastUIAElement(idOrQuery, roleFilter string) (FastUIAElement, int64, bool) {
	snap := GetLastFastUIASnapshot()
	if snap == nil {
		return FastUIAElement{}, 0, false
	}
	clean := strings.TrimSpace(idOrQuery)
	low := strings.ToLower(clean)
	if strings.HasPrefix(low, "e") && len(low) >= 2 && low[1] >= '0' && low[1] <= '9' {
		if snap.Focused != nil && strings.EqualFold(snap.Focused.ID, low) {
			return *snap.Focused, snap.HWND, true
		}
		for _, el := range snap.Elements {
			if strings.EqualFold(el.ID, low) {
				return el, snap.HWND, true
			}
		}
	}
	bestScore := 0.0
	var best FastUIAElement
	for _, el := range snap.Elements {
		sc := ScoreUIAElementMatch(el, clean, roleFilter)
		if sc > bestScore {
			bestScore = sc
			best = el
		}
	}
	if snap.Focused != nil {
		if sc := ScoreUIAElementMatch(*snap.Focused, clean, roleFilter); sc > bestScore {
			bestScore = sc
			best = *snap.Focused
		}
	}
	if bestScore >= 60 {
		return best, snap.HWND, true
	}
	return FastUIAElement{}, snap.HWND, false
}
