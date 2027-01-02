package com.x500x.localmcp;

import android.accessibilityservice.AccessibilityService;
import android.accessibilityservice.GestureDescription;
import android.content.ClipData;
import android.content.ClipDescription;
import android.content.ClipboardManager;
import android.content.Context;
import android.content.Intent;
import android.graphics.Bitmap;
import android.graphics.Path;
import android.graphics.Rect;
import android.os.Build;
import android.os.Bundle;
import android.os.PersistableBundle;
import android.util.DisplayMetrics;
import android.view.Display;
import android.view.WindowManager;
import android.view.accessibility.AccessibilityEvent;
import android.view.accessibility.AccessibilityNodeInfo;
import android.view.accessibility.AccessibilityWindowInfo;
import org.json.JSONArray;
import org.json.JSONObject;
import java.io.ByteArrayOutputStream;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Comparator;
import java.util.HashSet;
import java.util.List;
import java.util.Locale;
import java.util.Set;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicReference;

public class LocalMcpAccessibilityService extends AccessibilityService {
    private static volatile LocalMcpAccessibilityService instance;

    public static LocalMcpAccessibilityService getInstance() {
        return instance;
    }

    @Override
    protected void onServiceConnected() {
        super.onServiceConnected();
        instance = this;
        // Keep-alive watchdog: ensure LocalMcpService is running if user hasn't explicitly stopped it.
        if (LocalMcpService.shouldAutoStart(this) && !LocalMcpService.isRunning()) {
            try {
                Intent svc = new Intent(this, LocalMcpService.class).setAction(LocalMcpService.ACTION_START);
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                    startForegroundService(svc);
                } else {
                    startService(svc);
                }
            } catch (Exception ignored) {}
        }
    }

    @Override
    public void onAccessibilityEvent(AccessibilityEvent event) {
        // On-demand inspection via AndroidBridgeServer.
    }

    @Override
    public void onInterrupt() {}

    @Override
    public void onDestroy() {
        if (instance == this) {
            instance = null;
        }
        super.onDestroy();
    }

    public Bitmap captureScreenshotBitmap() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.R) return null;
        CountDownLatch latch = new CountDownLatch(1);
        AtomicReference<Bitmap> ref = new AtomicReference<>(null);
        takeScreenshot(
            Display.DEFAULT_DISPLAY,
            getMainExecutor(),
            new TakeScreenshotCallback() {
                @Override
                public void onSuccess(ScreenshotResult result) {
                    try {
                        Bitmap hw = Bitmap.wrapHardwareBuffer(result.getHardwareBuffer(), result.getColorSpace());
                        result.getHardwareBuffer().close();
                        if (hw != null) {
                            Bitmap sw = hw.copy(Bitmap.Config.ARGB_8888, false);
                            hw.recycle();
                            ref.set(sw);
                        }
                    } catch (Exception ignored) {}
                    latch.countDown();
                }

                @Override
                public void onFailure(int errorCode) {
                    latch.countDown();
                }
            }
        );
        try {
            latch.await(10, TimeUnit.SECONDS);
        } catch (InterruptedException ignored) {}
        return ref.get();
    }

    public byte[] captureScreenshotPng() {
        Bitmap bmp = captureScreenshotBitmap();
        if (bmp == null) return null;
        try {
            ByteArrayOutputStream baos = new ByteArrayOutputStream();
            bmp.compress(Bitmap.CompressFormat.PNG, 95, baos);
            return baos.toByteArray();
        } finally {
            bmp.recycle();
        }
    }

    public String getForegroundPackage() {
        try {
            AccessibilityNodeInfo root = getRootInActiveWindow();
            if (root != null) {
                CharSequence pkg = root.getPackageName();
                root.recycle();
                if (pkg != null && pkg.length() > 0) {
                    return pkg.toString();
                }
            }
        } catch (Throwable ignored) {}
        return "";
    }

    public int[] getScreenSize() {
        DisplayMetrics dm = new DisplayMetrics();
        WindowManager wm = (WindowManager) getSystemService(Context.WINDOW_SERVICE);
        if (wm != null && wm.getDefaultDisplay() != null) {
            wm.getDefaultDisplay().getRealMetrics(dm);
        } else {
            dm = getResources().getDisplayMetrics();
        }
        return new int[]{Math.max(1, dm.widthPixels), Math.max(1, dm.heightPixels)};
    }

    public String getFocusedWindowTitle() {
        List<AccessibilityWindowInfo> winList = getWindows();
        if (winList != null) {
            for (AccessibilityWindowInfo w : winList) {
                if (w.isFocused() && w.getTitle() != null) {
                    return w.getTitle().toString();
                }
            }
        }
        return "";
    }

    private static final int DEFAULT_GESTURE_DURATION_MS = 350;
    private static final int SCROLL_EDGE_MARGIN_PX = 24;

    private static final class CollectedNode {
        final int parentIndex;
        final String label;
        final String resId;
        final Rect bounds;
        final boolean clickable;
        final boolean interactive;
        final int richness;
        final JSONObject json;

        CollectedNode(
            int parentIndex,
            String label,
            String resId,
            Rect bounds,
            boolean clickable,
            boolean interactive,
            int richness,
            JSONObject json
        ) {
            this.parentIndex = parentIndex;
            this.label = label;
            this.resId = resId;
            this.bounds = bounds;
            this.clickable = clickable;
            this.interactive = interactive;
            this.richness = richness;
            this.json = json;
        }
    }

    public JSONObject captureUiElementsSummary(int screenW, int screenH) throws Exception {
        AccessibilityNodeInfo root = getRootInActiveWindow();
        if (root == null) {
            return new JSONObject().put("ok", false).put("error", "no active window");
        }
        if (screenW <= 0 || screenH <= 0) {
            int[] sz = getScreenSize();
            screenW = sz[0];
            screenH = sz[1];
        }
        List<CollectedNode> rawNodes = new ArrayList<>();
        walkNodes(root, -1, 0, "interactive", "", "", 32, 260, false, screenW, screenH, rawNodes);
        List<CollectedNode> filtered = finalizeCollectedNodes(root, rawNodes, screenW, screenH, 220);
        List<JSONObject> collected = new ArrayList<>(filtered.size());
        for (CollectedNode cn : filtered) {
            collected.add(cn.json);
        }
        collected.sort(Comparator
            .comparingInt((JSONObject o) -> {
                JSONObject b = o.optJSONObject("bounds");
                return b != null ? b.optInt("y", 0) / 24 : 0;
            })
            .thenComparingInt(o -> {
                JSONObject b = o.optJSONObject("bounds");
                return b != null ? b.optInt("x", 0) : 0;
            }));
        JSONArray arr = new JSONArray();
        for (JSONObject item : collected) {
            arr.put(item);
        }
        String pkg = root.getPackageName() != null ? root.getPackageName().toString() : "";
        return new JSONObject()
            .put("ok", true)
            .put("package", pkg)
            .put("windowTitle", getFocusedWindowTitle())
            .put("count", arr.length())
            .put("elements", arr);
    }

    public JSONObject inspectUi(
        String mode,
        String appFilter,
        String queryFilter,
        String controlTypeFilter,
        int maxDepth,
        int maxNodes,
        boolean includeEmpty
    ) throws Exception {
        String appF = safeLower(appFilter);
        String qF = safeLower(queryFilter);
        String ctF = safeLower(controlTypeFilter);

        if ("windows".equals(mode)) {
            JSONArray arr = new JSONArray();
            List<AccessibilityWindowInfo> winList = getWindows();
            if (winList != null) {
                for (AccessibilityWindowInfo w : winList) {
                    AccessibilityNodeInfo root = w.getRoot();
                    String pkg = root != null && root.getPackageName() != null ? root.getPackageName().toString() : "";
                    String title = w.getTitle() != null ? w.getTitle().toString() : "";
                    if (!appF.isEmpty() && !pkg.toLowerCase(Locale.ROOT).contains(appF)) continue;
                    Rect bounds = new Rect();
                    w.getBoundsInScreen(bounds);
                    arr.put(new JSONObject()
                        .put("hwnd", w.getId())
                        .put("process", pkg)
                        .put("title", title)
                        .put("isFocused", w.isFocused())
                        .put("bounds", rectToJson(bounds)));
                }
            }
            return new JSONObject()
                .put("ok", true)
                .put("mode", "windows")
                .put("count", arr.length())
                .put("windows", arr);
        }

        AccessibilityNodeInfo root = getRootInActiveWindow();
        if (root == null) {
            return new JSONObject().put("ok", false).put("error", "no active window");
        }

        int[] sz = getScreenSize();
        int walkLimit = Math.min(800, Math.max(maxNodes + 80, maxNodes * 2));
        List<CollectedNode> rawNodes = new ArrayList<>();
        walkNodes(root, -1, 0, mode, qF, ctF, maxDepth, walkLimit, includeEmpty, sz[0], sz[1], rawNodes);
        List<CollectedNode> finalNodes = includeEmpty
            ? (rawNodes.size() > maxNodes ? rawNodes.subList(0, maxNodes) : rawNodes)
            : finalizeCollectedNodes(root, rawNodes, sz[0], sz[1], maxNodes);
        JSONArray nodes = new JSONArray();
        for (CollectedNode item : finalNodes) {
            nodes.put(item.json);
        }
        String pkg = root.getPackageName() != null ? root.getPackageName().toString() : "";
        return new JSONObject()
            .put("ok", true)
            .put("mode", mode)
            .put("package", pkg)
            .put("windowTitle", getFocusedWindowTitle())
            .put("screenWidth", sz[0])
            .put("screenHeight", sz[1])
            .put("count", nodes.length())
            .put("nodes", nodes);
    }

    private void walkNodes(
        AccessibilityNodeInfo node,
        int parentCollectedIdx,
        int depth,
        String mode,
        String qF,
        String ctF,
        int maxDepth,
        int maxNodes,
        boolean includeEmpty,
        int screenW,
        int screenH,
        List<CollectedNode> out
    ) throws Exception {
        if (out.size() >= maxNodes || depth > maxDepth) return;
        boolean isPwd = node.isPassword();
        String text = (!isPwd && node.getText() != null) ? node.getText().toString().trim() : "";
        String desc = node.getContentDescription() != null ? node.getContentDescription().toString().trim() : "";
        String hint = (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && node.getHintText() != null)
            ? node.getHintText().toString().trim() : "";
        String viewId = node.getViewIdResourceName() != null ? node.getViewIdResourceName() : "";
        String cls = node.getClassName() != null ? node.getClassName().toString() : "";
        String name = !text.isEmpty() ? text : (!desc.isEmpty() ? desc : hint);

        boolean clickable = node.isClickable();
        boolean longClickable = node.isLongClickable();
        boolean editable = node.isEditable();
        boolean scrollable = node.isScrollable();
        boolean checkable = node.isCheckable();
        boolean interactive = clickable || longClickable || editable || scrollable || checkable;

        Rect bounds = new Rect();
        node.getBoundsInScreen(bounds);
        boolean validBounds = bounds.width() > 0 && bounds.height() > 0
            && bounds.right > 0 && bounds.bottom > 0
            && bounds.left < screenW && bounds.top < screenH;

        boolean hasContent = !name.isEmpty() || !viewId.isEmpty();
        boolean isMeaningful = hasContent || interactive;

        boolean matchesQuery = qF.isEmpty()
            || text.toLowerCase(Locale.ROOT).contains(qF)
            || desc.toLowerCase(Locale.ROOT).contains(qF)
            || hint.toLowerCase(Locale.ROOT).contains(qF)
            || viewId.toLowerCase(Locale.ROOT).contains(qF);
        boolean matchesType = ctF.isEmpty() || cls.toLowerCase(Locale.ROOT).contains(ctF);

        boolean shouldEmit;
        if ("interactive".equals(mode)) {
            shouldEmit = validBounds && (interactive || !name.isEmpty());
        } else if ("find".equals(mode)) {
            shouldEmit = validBounds && matchesQuery && matchesType && isMeaningful;
        } else {
            // tree mode: skip empty non-interactive layout wrappers by default so WebView/deep trees don't exhaust maxNodes
            shouldEmit = matchesQuery && matchesType && (includeEmpty || (validBounds && isMeaningful));
        }

        int currentIdx = parentCollectedIdx;
        if (shouldEmit) {
            int dot = cls.lastIndexOf('.');
            String shortCls = dot >= 0 ? cls.substring(dot + 1) : cls;
            JSONObject obj = new JSONObject()
                .put("depth", depth)
                .put("name", name)
                .put("text", text)
                .put("contentDesc", desc)
                .put("automationId", viewId)
                .put("controlType", shortCls)
                .put("clickable", clickable)
                .put("editable", editable)
                .put("enabled", node.isEnabled())
                .put("bounds", rectToJson(bounds))
                .put("center", new JSONObject().put("x", bounds.centerX()).put("y", bounds.centerY()));
            if (!hint.isEmpty()) obj.put("hint", hint);
            if (longClickable) obj.put("longClickable", true);
            if (scrollable) obj.put("scrollable", true);
            if (isPwd) obj.put("password", true);
            if (checkable) {
                obj.put("checkable", true);
                obj.put("checked", node.isChecked());
            }
            if (node.isFocused()) obj.put("focused", true);
            if (node.isSelected()) obj.put("selected", true);

            int richness = 0;
            if (!viewId.isEmpty()) richness += 2;
            if (!text.isEmpty()) richness++;
            if (!desc.isEmpty()) richness++;
            if (!hint.isEmpty()) richness++;
            if (clickable) richness++;
            if (longClickable) richness++;
            if (editable) richness++;
            if (scrollable) richness++;
            if (checkable) richness++;
            if (node.isFocused()) richness++;
            if (node.isSelected()) richness++;
            if (!node.isEnabled()) richness++;
            if (isPwd) richness++;

            currentIdx = out.size();
            out.add(new CollectedNode(
                parentCollectedIdx,
                normalizeLabel(name),
                viewId,
                new Rect(bounds),
                clickable,
                interactive,
                richness,
                obj
            ));
        }

        int childCount = node.getChildCount();
        for (int i = 0; i < childCount && out.size() < maxNodes; i++) {
            AccessibilityNodeInfo child = node.getChild(i);
            if (child != null) {
                walkNodes(child, currentIdx, depth + 1, mode, qF, ctF, maxDepth, maxNodes, includeEmpty, screenW, screenH, out);
            }
        }
    }

    private List<CollectedNode> finalizeCollectedNodes(
        AccessibilityNodeInfo root,
        List<CollectedNode> rawNodes,
        int screenW,
        int screenH,
        int maxNodes
    ) {
        if (rawNodes.isEmpty()) return rawNodes;
        List<CollectedNode> deduped = dedupeParentChild(rawNodes);
        List<Rect> occluding = collectOccludingWindows(getWindows(), root, screenW, screenH);
        List<CollectedNode> visible = filterOccludedNodes(deduped, occluding);
        if (visible.size() > maxNodes) {
            return new ArrayList<>(visible.subList(0, maxNodes));
        }
        return visible;
    }

    private static String normalizeLabel(String raw) {
        if (raw == null) return "";
        return raw.trim().replaceAll("\\s+", " ").toLowerCase(Locale.ROOT);
    }

    private static boolean boundsNearIdentical(Rect a, Rect b) {
        if (a.width() <= 0 || a.height() <= 0 || b.width() <= 0 || b.height() <= 0) return false;
        if (Math.abs(a.left - b.left) <= 6
                && Math.abs(a.top - b.top) <= 6
                && Math.abs(a.right - b.right) <= 6
                && Math.abs(a.bottom - b.bottom) <= 6) {
            return true;
        }
        int il = Math.max(a.left, b.left);
        int it = Math.max(a.top, b.top);
        int ir = Math.min(a.right, b.right);
        int ib = Math.min(a.bottom, b.bottom);
        if (ir <= il || ib <= it) return false;
        long interArea = (long) (ir - il) * (long) (ib - it);
        long maxArea = Math.max((long) a.width() * (long) a.height(), (long) b.width() * (long) b.height());
        return maxArea > 0 && interArea * 10L >= maxArea * 9L;
    }

    private static boolean shouldKeepChildOverParent(CollectedNode parent, CollectedNode child) {
        if (parent.interactive != child.interactive) {
            return child.interactive;
        }
        if (parent.clickable) {
            return false;
        }
        if (!child.resId.isEmpty()) {
            return true;
        }
        return child.richness > parent.richness;
    }

    private static List<CollectedNode> dedupeParentChild(List<CollectedNode> nodes) {
        if (nodes.size() < 2) return nodes;
        Set<Integer> dropped = new HashSet<>();
        for (int i = 0; i < nodes.size(); i++) {
            if (dropped.contains(i)) continue;
            CollectedNode n = nodes.get(i);
            if (n.label.isEmpty()) continue;
            int ancIdx = n.parentIndex;
            while (ancIdx >= 0 && ancIdx < nodes.size()) {
                if (!dropped.contains(ancIdx)) {
                    CollectedNode anc = nodes.get(ancIdx);
                    if (n.label.equals(anc.label) && boundsNearIdentical(anc.bounds, n.bounds)) {
                        if (shouldKeepChildOverParent(anc, n)) {
                            dropped.add(ancIdx);
                        } else {
                            dropped.add(i);
                            break;
                        }
                    }
                }
                ancIdx = nodes.get(ancIdx).parentIndex;
            }
        }
        if (dropped.isEmpty()) return nodes;
        List<CollectedNode> out = new ArrayList<>(nodes.size() - dropped.size());
        for (int i = 0; i < nodes.size(); i++) {
            if (!dropped.contains(i)) out.add(nodes.get(i));
        }
        return out;
    }

    private static boolean isOccludingWindowCandidate(
        int windowId,
        int activeWindowId,
        int windowType,
        boolean windowFocused,
        boolean activeWindowFocused,
        Rect bounds,
        int screenW,
        int screenH
    ) {
        if (windowId == activeWindowId) return false;
        if (windowType == AccessibilityWindowInfo.TYPE_ACCESSIBILITY_OVERLAY) return false;
        int ww = bounds.width();
        int wh = bounds.height();
        if (ww <= 0 || wh <= 0) return false;
        // Guard against OEM full-screen transparent non-focused TYPE_SYSTEM overlays (e.g. vivo OriginOS)
        // when the active app window holds focus.
        if (windowType == AccessibilityWindowInfo.TYPE_SYSTEM && !windowFocused && activeWindowFocused) {
            long screenArea = (long) screenW * (long) screenH;
            long winArea = (long) ww * (long) wh;
            if (screenArea > 0 && winArea * 100L >= screenArea * 95L) {
                return false;
            }
        }
        return windowType == AccessibilityWindowInfo.TYPE_INPUT_METHOD
            || windowType == AccessibilityWindowInfo.TYPE_APPLICATION
            || windowType == AccessibilityWindowInfo.TYPE_SYSTEM;
    }

    private static List<Rect> collectOccludingWindows(
        List<AccessibilityWindowInfo> windows,
        AccessibilityNodeInfo root,
        int screenW,
        int screenH
    ) {
        if (windows == null || windows.isEmpty() || root == null) {
            return Collections.emptyList();
        }
        int activeWindowId = root.getWindowId();
        int activeLayer = -1;
        boolean activeFocused = false;
        for (AccessibilityWindowInfo w : windows) {
            if (w != null && w.getId() == activeWindowId) {
                activeLayer = w.getLayer();
                activeFocused = w.isFocused();
                break;
            }
        }
        if (activeLayer < 0) return Collections.emptyList();
        List<Rect> occluding = new ArrayList<>();
        for (AccessibilityWindowInfo w : windows) {
            if (w == null || w.getLayer() <= activeLayer) continue;
            Rect r = new Rect();
            w.getBoundsInScreen(r);
            if (isOccludingWindowCandidate(w.getId(), activeWindowId, w.getType(), w.isFocused(), activeFocused, r, screenW, screenH)) {
                occluding.add(r);
            }
        }
        return occluding;
    }

    private static List<CollectedNode> filterOccludedNodes(List<CollectedNode> nodes, List<Rect> occluding) {
        if (occluding == null || occluding.isEmpty() || nodes.isEmpty()) return nodes;
        List<CollectedNode> out = new ArrayList<>(nodes.size());
        for (CollectedNode cn : nodes) {
            int cx = cn.bounds.centerX();
            int cy = cn.bounds.centerY();
            boolean covered = false;
            for (Rect r : occluding) {
                if (cx >= r.left && cx < r.right && cy >= r.top && cy < r.bottom) {
                    covered = true;
                    break;
                }
            }
            if (!covered) {
                out.add(cn);
            }
        }
        return out;
    }

    public JSONObject performUiAction(
        String action,
        String name,
        String automationId,
        String controlType,
        String value,
        int x,
        int y,
        int endX,
        int endY,
        int durationMs,
        String direction
    ) throws Exception {
        String act = safeLower(action);
        if ("close".equals(act) || "back".equals(act)) {
            return new JSONObject().put("ok", performGlobalAction(GLOBAL_ACTION_BACK)).put("action", "back");
        }
        if ("minimize".equals(act) || "home".equals(act)) {
            return new JSONObject().put("ok", performGlobalAction(GLOBAL_ACTION_HOME)).put("action", "home");
        }
        if ("recents".equals(act)) {
            return new JSONObject().put("ok", performGlobalAction(GLOBAL_ACTION_RECENTS)).put("action", "recents");
        }
        if ("notifications".equals(act)) {
            return new JSONObject().put("ok", performGlobalAction(GLOBAL_ACTION_NOTIFICATIONS)).put("action", "notifications");
        }
        if ("swipe".equals(act) || "scroll".equals(act) || "drag".equals(act)) {
            int[] sz = getScreenSize();
            int w = sz[0], h = sz[1];
            int sx = x, sy = y, ex = endX, ey = endY;
            String dir = safeLower(direction);
            if (dir.isEmpty() && value != null) dir = safeLower(value);
            boolean hasExplicitCoords = sx >= 0 && sy >= 0 && ex >= 0 && ey >= 0;

            // For scroll without explicit coordinates, try AccessibilityNodeInfo ACTION_SCROLL_* first,
            // then fall back to an edge-safe gesture swipe if unsupported or if layout/bounds did not move.
            if ("scroll".equals(act) && !hasExplicitCoords) {
                AccessibilityNodeInfo scrollRoot = getRootInActiveWindow();
                AccessibilityNodeInfo scrollTarget = null;
                if (scrollRoot != null) {
                    if (!safeLower(name).isEmpty() || !safeLower(automationId).isEmpty()) {
                        scrollTarget = findMatchingNode(scrollRoot, safeLower(name), safeLower(automationId), safeLower(controlType));
                    }
                    if (scrollTarget == null || !scrollTarget.isScrollable()) {
                        scrollTarget = findScrollableNode(scrollRoot);
                    }
                }
                if (scrollTarget != null) {
                    int scrollAction = resolveScrollAction(scrollTarget, dir);
                    if (scrollAction != 0) {
                        String beforeSig = captureLayoutFingerprint(scrollRoot);
                        boolean a11yOk = scrollTarget.performAction(scrollAction);
                        if (a11yOk) {
                            sleepQuietly(120L);
                            AccessibilityNodeInfo afterRoot = getRootInActiveWindow();
                            String afterSig = afterRoot != null ? captureLayoutFingerprint(afterRoot) : "";
                            if (beforeSig.isEmpty() || afterSig.isEmpty() || !beforeSig.equals(afterSig)) {
                                return new JSONObject()
                                    .put("ok", true)
                                    .put("action", act)
                                    .put("direction", dir.isEmpty() ? "up" : dir)
                                    .put("method", "accessibility_scroll");
                            }
                        }
                    }
                }
            }

            if (!hasExplicitCoords) {
                Rect area = computeSafeGestureArea(w, h);
                int edgeInset = Math.min(SCROLL_EDGE_MARGIN_PX, Math.max(0, w / 8));
                int maxAreaX = Math.max(area.left, area.right - 1);
                int minSafeX = clampCoord(edgeInset, area.left, maxAreaX);
                int maxSafeX = Math.min(maxAreaX, Math.max(minSafeX, w - 1 - edgeInset));
                switch (dir) {
                    case "down":
                        // swipe finger down to scroll content up
                        sx = area.centerX(); sy = area.top + area.height() * 26 / 100;
                        ex = area.centerX(); ey = area.top + area.height() * 76 / 100;
                        break;
                    case "left":
                        sx = clampCoord(area.left + area.width() * 80 / 100, minSafeX, maxSafeX);
                        sy = area.centerY();
                        ex = clampCoord(area.left + area.width() * 20 / 100, minSafeX, maxSafeX);
                        ey = area.centerY();
                        break;
                    case "right":
                        sx = clampCoord(area.left + area.width() * 20 / 100, minSafeX, maxSafeX);
                        sy = area.centerY();
                        ex = clampCoord(area.left + area.width() * 80 / 100, minSafeX, maxSafeX);
                        ey = area.centerY();
                        break;
                    case "up":
                    default:
                        // swipe finger up to scroll content down
                        sx = area.centerX(); sy = area.top + area.height() * 76 / 100;
                        ex = area.centerX(); ey = area.top + area.height() * 26 / 100;
                        break;
                }
            }
            int dur = durationMs > 0 ? Math.max(50, Math.min(5000, durationMs)) : DEFAULT_GESTURE_DURATION_MS;
            boolean ok = swipeCoordinates(sx, sy, ex, ey, dur);
            return new JSONObject()
                .put("ok", ok)
                .put("action", act)
                .put("method", ("scroll".equals(act) && !hasExplicitCoords) ? "gesture_swipe_fallback" : "gesture_swipe")
                .put("x", sx).put("y", sy)
                .put("endX", ex).put("endY", ey)
                .put("durationMs", dur);
        }
        if ("click".equals(act) && x >= 0 && y >= 0 && safeLower(name).isEmpty() && safeLower(automationId).isEmpty()) {
            boolean ok = tapCoordinate(x, y, 60L);
            return new JSONObject().put("ok", ok).put("action", "click").put("x", x).put("y", y);
        }
        if ("long_click".equals(act) && x >= 0 && y >= 0 && safeLower(name).isEmpty() && safeLower(automationId).isEmpty()) {
            int dur = durationMs > 0 ? Math.max(300, Math.min(3000, durationMs)) : 650;
            boolean ok = tapCoordinate(x, y, dur);
            return new JSONObject().put("ok", ok).put("action", "long_click").put("x", x).put("y", y).put("durationMs", dur);
        }

        AccessibilityNodeInfo root = getRootInActiveWindow();
        if (root == null) {
            return new JSONObject().put("ok", false).put("error", "no active window");
        }
        String nameF = safeLower(name);
        String idF = safeLower(automationId);
        String typeF = safeLower(controlType);
        AccessibilityNodeInfo target = null;
        if (("type".equals(act) || "set_value".equals(act)) && nameF.isEmpty() && idF.isEmpty() && typeF.isEmpty()) {
            target = findFocusedEditableNode(root);
        }
        if (target == null) {
            target = findMatchingNode(root, nameF, idF, typeF);
        }
        if (target == null) {
            return new JSONObject().put("ok", false).put("error", "matching node not found");
        }

        boolean ok;
        switch (act) {
            case "click":
            case "invoke":
            case "toggle":
            case "select":
                AccessibilityNodeInfo cur = target;
                boolean clicked = false;
                while (cur != null && !clicked) {
                    if (cur.isClickable()) {
                        clicked = cur.performAction(AccessibilityNodeInfo.ACTION_CLICK);
                    }
                    cur = cur.getParent();
                }
                if (!clicked) {
                    Rect r = new Rect();
                    target.getBoundsInScreen(r);
                    clicked = tapCoordinate(r.exactCenterX(), r.exactCenterY(), 60L);
                }
                ok = clicked;
                break;
            case "long_click":
                ok = target.performAction(AccessibilityNodeInfo.ACTION_LONG_CLICK);
                if (!ok) {
                    Rect r = new Rect();
                    target.getBoundsInScreen(r);
                    ok = tapCoordinate(r.exactCenterX(), r.exactCenterY(), 650L);
                }
                break;
            case "set_value":
            case "type": {
                String textVal = value == null ? "" : value;
                boolean isPwd = target.isPassword();
                String method = "set_text";

                // Tier 1: ACTION_FOCUS + ACTION_SET_TEXT with brief verification.
                Bundle args = new Bundle();
                args.putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, textVal);
                target.performAction(AccessibilityNodeInfo.ACTION_FOCUS);
                ok = target.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT, args);
                if (ok && !verifyNodeTextMatches(target, textVal, isPwd, 180L)) {
                    ok = false;
                }

                // Tier 2: ACTION_PASTE via ClipboardManager with API 33+ EXTRA_IS_SENSITIVE and guaranteed restore.
                if (!ok) {
                    if (tryPasteWithRestore(target, textVal, isPwd)) {
                        ok = true;
                        method = "paste";
                    }
                }

                // Tier 3: Tap center to activate WebView/custom IME input connection, then re-try SET_TEXT / PASTE.
                if (!ok) {
                    Rect r = new Rect();
                    target.getBoundsInScreen(r);
                    tapCoordinate(r.exactCenterX(), r.exactCenterY(), 60L);
                    sleepQuietly(120L);
                    AccessibilityNodeInfo refreshedRoot = getRootInActiveWindow();
                    AccessibilityNodeInfo focusedTarget = refreshedRoot != null ? findFocusedEditableNode(refreshedRoot) : null;
                    AccessibilityNodeInfo activeNode = focusedTarget != null ? focusedTarget : target;
                    boolean activePwd = isPwd || activeNode.isPassword();
                    if (activeNode.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT, args)
                            && verifyNodeTextMatches(activeNode, textVal, activePwd, 180L)) {
                        ok = true;
                        method = "tap_set_text";
                    } else if (tryPasteWithRestore(activeNode, textVal, activePwd)) {
                        ok = true;
                        method = "tap_paste";
                    }
                    isPwd = activePwd;
                }

                JSONObject setRes = new JSONObject()
                    .put("ok", ok)
                    .put("action", act)
                    .put("method", method);
                if (isPwd) {
                    setRes.put("value_masked", true);
                }
                return setRes;
            }
            case "focus":
                ok = target.performAction(AccessibilityNodeInfo.ACTION_FOCUS);
                break;
            default:
                return new JSONObject().put("ok", false).put("error", "unsupported action: " + action);
        }
        return new JSONObject().put("ok", ok).put("action", act);
    }

    private AccessibilityNodeInfo findMatchingNode(
        AccessibilityNodeInfo node,
        String nameF,
        String idF,
        String typeF
    ) {
        String text = node.getText() != null ? node.getText().toString().toLowerCase(Locale.ROOT) : "";
        String desc = node.getContentDescription() != null ? node.getContentDescription().toString().toLowerCase(Locale.ROOT) : "";
        String hint = (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && node.getHintText() != null)
            ? node.getHintText().toString().toLowerCase(Locale.ROOT) : "";
        String viewId = node.getViewIdResourceName() != null ? node.getViewIdResourceName().toLowerCase(Locale.ROOT) : "";
        String cls = node.getClassName() != null ? node.getClassName().toString().toLowerCase(Locale.ROOT) : "";

        boolean matchName = nameF.isEmpty() || text.contains(nameF) || desc.contains(nameF) || hint.contains(nameF);
        boolean matchId = idF.isEmpty() || viewId.contains(idF);
        boolean matchType = typeF.isEmpty() || cls.contains(typeF);

        if ((!nameF.isEmpty() || !idF.isEmpty()) && matchName && matchId && matchType) {
            return node;
        }
        int childCount = node.getChildCount();
        for (int i = 0; i < childCount; i++) {
            AccessibilityNodeInfo child = node.getChild(i);
            if (child != null) {
                AccessibilityNodeInfo found = findMatchingNode(child, nameF, idF, typeF);
                if (found != null) return found;
            }
        }
        return null;
    }

    private boolean tapCoordinate(float x, float y, long durationMs) {
        Path path = new Path();
        path.moveTo(x, y);
        return dispatchPathGesture(path, durationMs);
    }

    private boolean swipeCoordinates(float x1, float y1, float x2, float y2, long durationMs) {
        Path path = new Path();
        path.moveTo(x1, y1);
        path.lineTo(x2, y2);
        return dispatchPathGesture(path, durationMs);
    }

    private boolean dispatchPathGesture(Path path, long durationMs) {
        GestureDescription.StrokeDescription stroke = new GestureDescription.StrokeDescription(path, 0L, Math.max(1L, durationMs));
        GestureDescription gesture = new GestureDescription.Builder().addStroke(stroke).build();
        CountDownLatch latch = new CountDownLatch(1);
        AtomicBoolean done = new AtomicBoolean(false);
        boolean dispatched = dispatchGesture(
            gesture,
            new GestureResultCallback() {
                @Override
                public void onCompleted(GestureDescription gestureDescription) {
                    done.set(true);
                    latch.countDown();
                }

                @Override
                public void onCancelled(GestureDescription gestureDescription) {
                    latch.countDown();
                }
            },
            null
        );
        if (!dispatched) return false;
        try {
            latch.await(Math.max(3000L, durationMs + 2000L), TimeUnit.MILLISECONDS);
        } catch (InterruptedException ignored) {}
        return done.get();
    }

    private static int clampCoord(int value, int min, int max) {
        if (value < min) return min;
        if (value > max) return max;
        return value;
    }

    private static void sleepQuietly(long ms) {
        if (ms <= 0) return;
        try {
            Thread.sleep(ms);
        } catch (InterruptedException ignored) {
            Thread.currentThread().interrupt();
        }
    }

    private Rect computeSafeGestureArea(int screenW, int screenH) {
        Rect area = new Rect(0, 0, Math.max(1, screenW), Math.max(1, screenH));
        List<AccessibilityWindowInfo> windows = getWindows();
        if (windows != null) {
            for (AccessibilityWindowInfo w : windows) {
                if (w != null && w.getType() == AccessibilityWindowInfo.TYPE_INPUT_METHOD) {
                    Rect ime = new Rect();
                    w.getBoundsInScreen(ime);
                    if (ime.top > area.top + 80 && ime.top < area.bottom) {
                        area.bottom = ime.top;
                    }
                }
            }
        }
        return area;
    }

    private static AccessibilityNodeInfo findScrollableNode(AccessibilityNodeInfo node) {
        if (node == null) return null;
        if (node.isScrollable()) return node;
        int childCount = node.getChildCount();
        for (int i = 0; i < childCount; i++) {
            AccessibilityNodeInfo child = node.getChild(i);
            if (child != null) {
                AccessibilityNodeInfo found = findScrollableNode(child);
                if (found != null) return found;
            }
        }
        return null;
    }

    private static int resolveScrollAction(AccessibilityNodeInfo node, String dir) {
        if (node == null) return 0;
        String d = dir == null ? "" : dir;
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
            List<AccessibilityNodeInfo.AccessibilityAction> actions = node.getActionList();
            if (actions != null) {
                int preferred = switch (d) {
                    case "down" -> AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_UP.getId();
                    case "left" -> AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_RIGHT.getId();
                    case "right" -> AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_LEFT.getId();
                    default -> AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_DOWN.getId();
                };
                for (AccessibilityNodeInfo.AccessibilityAction a : actions) {
                    if (a != null && a.getId() == preferred) {
                        return preferred;
                    }
                }
            }
        }
        boolean backward = "down".equals(d) || "right".equals(d);
        int fallback = backward ? AccessibilityNodeInfo.ACTION_SCROLL_BACKWARD : AccessibilityNodeInfo.ACTION_SCROLL_FORWARD;
        if ((node.getActions() & fallback) != 0) {
            return fallback;
        }
        return 0;
    }

    private static String captureLayoutFingerprint(AccessibilityNodeInfo root) {
        if (root == null) return "";
        StringBuilder sb = new StringBuilder(512);
        appendLayoutFingerprint(root, 0, sb, new int[]{0});
        return sb.toString();
    }

    private static void appendLayoutFingerprint(AccessibilityNodeInfo node, int depth, StringBuilder sb, int[] count) {
        if (node == null || depth > 14 || count[0] >= 48) return;
        CharSequence t = node.isPassword() ? null : node.getText();
        CharSequence d = node.getContentDescription();
        if ((t != null && t.length() > 0) || (d != null && d.length() > 0)) {
            Rect r = new Rect();
            node.getBoundsInScreen(r);
            sb.append(r.left).append(',').append(r.top).append(':');
            if (t != null && t.length() > 0) {
                sb.append(t, 0, Math.min(24, t.length()));
            } else if (d != null) {
                sb.append(d, 0, Math.min(24, d.length()));
            }
            sb.append('|');
            count[0]++;
        }
        int childCount = node.getChildCount();
        for (int i = 0; i < childCount && count[0] < 48; i++) {
            AccessibilityNodeInfo child = node.getChild(i);
            if (child != null) {
                appendLayoutFingerprint(child, depth + 1, sb, count);
            }
        }
    }

    private static AccessibilityNodeInfo findFocusedEditableNode(AccessibilityNodeInfo node) {
        if (node == null) return null;
        if (node.isEditable() && node.isFocused()) return node;
        int childCount = node.getChildCount();
        for (int i = 0; i < childCount; i++) {
            AccessibilityNodeInfo child = node.getChild(i);
            if (child != null) {
                AccessibilityNodeInfo found = findFocusedEditableNode(child);
                if (found != null) return found;
            }
        }
        return null;
    }

    private static boolean verifyNodeTextMatches(AccessibilityNodeInfo target, String expected, boolean isPwd, long waitMs) {
        if (target == null) return false;
        long deadline = System.currentTimeMillis() + Math.max(0L, waitMs);
        while (true) {
            if (!target.refresh()) {
                return true; // Node disappeared (e.g. form auto-submitted)
            }
            if (isPwd || target.isPassword()) {
                CharSequence shown = target.getText();
                boolean showingHint = Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && target.isShowingHintText();
                int displayedLen = (shown == null || showingHint)
                    ? 0
                    : Character.codePointCount(shown, 0, shown.length());
                if (displayedLen == expected.codePointCount(0, expected.length())) {
                    return true;
                }
            } else {
                CharSequence cur = target.getText();
                boolean showingHint = Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && target.isShowingHintText();
                String actual = (cur == null || showingHint) ? "" : cur.toString();
                if (actual.equals(expected)) {
                    return true;
                }
            }
            if (System.currentTimeMillis() >= deadline) {
                return false;
            }
            sleepQuietly(45L);
        }
    }

    private boolean tryPasteWithRestore(AccessibilityNodeInfo target, String textVal, boolean isPwd) {
        ClipboardManager cm = (ClipboardManager) getSystemService(Context.CLIPBOARD_SERVICE);
        if (cm == null || target == null) return false;

        // Select existing text on non-password fields so ACTION_PASTE replaces rather than appending.
        if (!isPwd && !target.isPassword()) {
            CharSequence cur = target.getText();
            boolean showingHint = Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && target.isShowingHintText();
            if (cur != null && !showingHint && cur.length() > 0) {
                Bundle sel = new Bundle();
                sel.putInt(AccessibilityNodeInfo.ACTION_ARGUMENT_SELECTION_START_INT, 0);
                sel.putInt(AccessibilityNodeInfo.ACTION_ARGUMENT_SELECTION_END_INT, cur.length());
                target.performAction(AccessibilityNodeInfo.ACTION_SET_SELECTION, sel);
            }
        }

        ClipData previousClip = null;
        try {
            if (cm.hasPrimaryClip()) {
                previousClip = cm.getPrimaryClip();
            }
        } catch (RuntimeException ignored) {
            previousClip = null;
        }

        ClipData clip = ClipData.newPlainText("localmcp", textVal);
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            PersistableBundle extras = new PersistableBundle();
            extras.putBoolean(ClipDescription.EXTRA_IS_SENSITIVE, true);
            clip.getDescription().setExtras(extras);
        }

        boolean clipWritten = false;
        try {
            cm.setPrimaryClip(clip);
            clipWritten = true;
            target.performAction(AccessibilityNodeInfo.ACTION_FOCUS);
            boolean pasted = target.performAction(AccessibilityNodeInfo.ACTION_PASTE);
            if (pasted) {
                // Allow target app's UI thread to consume clipboard asynchronously before restoring.
                verifyNodeTextMatches(target, textVal, isPwd, 250L);
            }
            return pasted;
        } catch (RuntimeException ignored) {
            return false;
        } finally {
            if (clipWritten) {
                restoreClipboard(cm, previousClip);
            }
        }
    }

    private static void restoreClipboard(ClipboardManager cm, ClipData previousClip) {
        try {
            if (previousClip != null) {
                cm.setPrimaryClip(previousClip);
            } else if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
                cm.clearPrimaryClip();
            } else {
                cm.setPrimaryClip(ClipData.newPlainText("", ""));
            }
        } catch (RuntimeException ignored) {}
    }

    private static String safeLower(String s) {
        return s == null ? "" : s.trim().toLowerCase(Locale.ROOT);
    }

    private static JSONObject rectToJson(Rect r) throws Exception {
        return new JSONObject()
            .put("x", r.left)
            .put("y", r.top)
            .put("width", r.width())
            .put("height", r.height());
    }
}
