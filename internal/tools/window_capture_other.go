//go:build !windows

package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// WindowCaptureMeta holds metadata for a single-window screenshot capture.
type WindowCaptureMeta struct {
	WindowID int64  `json:"window_id"`
	Title    string `json:"title,omitempty"`
	AppName  string `json:"app_name,omitempty"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	Method   string `json:"captureMethod,omitempty"`
}

func captureVirtualScreenPNGWindows(_ int) ([]byte, int, int, error) {
	return nil, 0, 0, fmt.Errorf("windows virtual screen capture unsupported on %s", runtime.GOOS)
}

func captureSingleWindow(ctx context.Context, windowID int64, appQuery string) ([]byte, WindowCaptureMeta, error) {
	switch runtime.GOOS {
	case "darwin":
		return captureSingleWindowDarwin(ctx, windowID, appQuery)
	case "linux":
		return captureSingleWindowLinux(ctx, windowID, appQuery)
	default:
		return nil, WindowCaptureMeta{}, fmt.Errorf("single-window screenshot is not supported on %s", runtime.GOOS)
	}
}

func captureSingleWindowDarwin(ctx context.Context, windowID int64, appQuery string) ([]byte, WindowCaptureMeta, error) {
	meta := WindowCaptureMeta{WindowID: windowID, AppName: appQuery, Method: "screencapture"}
	if windowID <= 0 {
		jxa := `ObjC.import("CoreGraphics");
ObjC.import("Foundation");
const list = ObjC.deepUnwrap($.CGWindowListCopyWindowInfo($.kCGWindowListOptionOnScreenOnly | $.kCGWindowListExcludeDesktopElements, 0));
const rawQ = $.NSProcessInfo.processInfo.environment.objectForKey("LMCP_APP_QUERY");
const q = String(ObjC.unwrap(rawQ) || "").toLowerCase();
let best = null;
for (const w of list || []) {
  if (w.kCGWindowLayer !== 0) continue;
  const owner = String(w.kCGWindowOwnerName || "");
  const name = String(w.kCGWindowName || "");
  const ol = owner.toLowerCase(), nl = name.toLowerCase();
  let score = 0;
  if (q && ol === q) score = 100;
  else if (q && ol.includes(q)) score = 70;
  else if (q && nl.includes(q)) score = 50;
  if (!score) continue;
  const b = w.kCGWindowBounds || {};
  const area = (b.Width || 0) * (b.Height || 0);
  if (!best || score > best.score || (score === best.score && area > best.area)) {
    best = { id: w.kCGWindowNumber, title: name, app: owner, score, area };
  }
}
JSON.stringify(best || {});`
		cmd := exec.CommandContext(ctx, "osascript", "-l", "JavaScript", "-e", jxa)
		cmd.Env = append(os.Environ(), "LMCP_APP_QUERY="+appQuery)
		out, err := cmd.Output()
		if err != nil {
			return nil, meta, fmt.Errorf("failed to resolve macOS window for app %q: %w", appQuery, err)
		}
		var found struct {
			ID    int64  `json:"id"`
			Title string `json:"title"`
			App   string `json:"app"`
		}
		if json.Unmarshal(bytes.TrimSpace(out), &found) != nil || found.ID <= 0 {
			return nil, meta, fmt.Errorf("no macOS window matched app %q", appQuery)
		}
		windowID = found.ID
		meta.WindowID = found.ID
		meta.Title = found.Title
		meta.AppName = found.App
	}

	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("localmcp-win-%d.png", time.Now().UnixNano()))
	defer os.Remove(tmp)
	cmd := exec.CommandContext(ctx, "screencapture", "-x", "-o", "-l", strconv.FormatInt(windowID, 10), tmp)
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, meta, fmt.Errorf("screencapture -l %d failed: %v (%s)", windowID, err, strings.TrimSpace(string(out)))
	}
	data, err := os.ReadFile(tmp)
	if err != nil {
		return nil, meta, err
	}
	if cfg, err := png.DecodeConfig(bytes.NewReader(data)); err == nil {
		meta.Width = cfg.Width
		meta.Height = cfg.Height
	}
	return data, meta, nil
}

func captureSingleWindowLinux(ctx context.Context, windowID int64, appQuery string) ([]byte, WindowCaptureMeta, error) {
	meta := WindowCaptureMeta{WindowID: windowID, AppName: appQuery}
	env := resolveLinuxDisplayEnv(ctx)
	envMap := envSliceToMap(env)
	backend := detectLinuxDesktopBackend(envMap)

	// Native Hyprland Wayland single-window capture via `hyprctl clients -j` geometry + `grim -g`.
	if backend == "hyprland" {
		if _, err := exec.LookPath("grim"); err == nil {
			res, herr := hyprlandDesktopInspect(ctx, env, "windows", appQuery, "", int(windowID))
			if herr == nil {
				m, _ := res.(map[string]any)
				wins, _ := m["windows"].([]map[string]any)
				if len(wins) == 0 && appQuery != "" {
					if res2, herr2 := hyprlandDesktopInspect(ctx, env, "windows", "", appQuery, int(windowID)); herr2 == nil {
						m2, _ := res2.(map[string]any)
						wins, _ = m2["windows"].([]map[string]any)
					}
				}
				if len(wins) > 0 {
					w0 := wins[0]
					bounds, _ := w0["bounds"].(map[string]int)
					bw, bh := bounds["width"], bounds["height"]
					if bw > 0 && bh > 0 {
						if wid, ok := w0["hwnd"].(int64); ok {
							meta.WindowID = wid
						}
						meta.Title, _ = w0["title"].(string)
						meta.AppName, _ = w0["process"].(string)
						meta.Method = "grim"
						tmp := filepath.Join(os.TempDir(), fmt.Sprintf("localmcp-win-%d.png", time.Now().UnixNano()))
						defer os.Remove(tmp)
						geom := fmt.Sprintf("%d,%d %dx%d", bounds["x"], bounds["y"], bw, bh)
						if out, gerr := runLinuxEnvCmd(ctx, env, "grim", "-g", geom, tmp); gerr != nil {
							return nil, meta, fmt.Errorf("grim -g %q failed: %v (%s)", geom, gerr, strings.TrimSpace(string(out)))
						}
						data, rerr := os.ReadFile(tmp)
						if rerr != nil {
							return nil, meta, rerr
						}
						if cfg, cerr := png.DecodeConfig(bytes.NewReader(data)); cerr == nil {
							meta.Width = cfg.Width
							meta.Height = cfg.Height
						}
						return data, meta, nil
					}
				}
			}
			return nil, meta, fmt.Errorf("no Hyprland window matched window_id=%d app=%q", windowID, appQuery)
		}
	}

	if envMap["WAYLAND_DISPLAY"] != "" && envMap["DISPLAY"] == "" {
		return nil, meta, fmt.Errorf("single-window screenshot on %s Wayland requires Hyprland (grim) or an X11/XWayland DISPLAY", backend)
	}

	var widNum int64
	if windowID > 0 {
		widNum = windowID
	} else {
		q := strings.ToLower(strings.TrimSpace(appQuery))
		if _, err := exec.LookPath("wmctrl"); err == nil {
			if out, werr := runLinuxEnvCmd(ctx, env, "wmctrl", "-lp"); werr == nil {
				for _, line := range strings.Split(string(out), "\n") {
					fields := strings.Fields(line)
					if len(fields) < 4 {
						continue
					}
					pid, _ := strconv.Atoi(fields[2])
					procName := strings.ToLower(linuxProcName(pid))
					if strings.Contains(procName, q) || strings.Contains(strings.ToLower(line), q) {
						if n, nerr := strconv.ParseInt(fields[0], 0, 64); nerr == nil && n > 0 {
							widNum = n
							meta.WindowID = n
							if len(fields) >= 5 {
								meta.Title = strings.Join(fields[4:], " ")
							}
							break
						}
					}
				}
			}
		}
		if widNum <= 0 {
			if _, err := exec.LookPath("xdotool"); err == nil {
				if out, xerr := runLinuxEnvCmd(ctx, env, "xdotool", "search", "--onlyvisible", "--name", q); xerr == nil {
					for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
						if id := strings.TrimSpace(line); id != "" {
							if n, nerr := strconv.ParseInt(id, 0, 64); nerr == nil && n > 0 {
								widNum = n
								meta.WindowID = n
								break
							}
						}
					}
				}
			}
		}
		if widNum <= 0 {
			return nil, meta, fmt.Errorf("no X11 window matched app %q (ensure wmctrl or xdotool is installed)", appQuery)
		}
	}

	widDec := strconv.FormatInt(widNum, 10)
	widHex := fmt.Sprintf("0x%x", widNum)
	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("localmcp-win-%d.png", time.Now().UnixNano()))
	defer os.Remove(tmp)
	if _, err := exec.LookPath("import"); err == nil {
		meta.Method = "import"
		if out, ierr := runLinuxEnvCmd(ctx, env, "import", "-window", widHex, tmp); ierr != nil {
			return nil, meta, fmt.Errorf("import -window %s failed: %v (%s)", widHex, ierr, strings.TrimSpace(string(out)))
		}
	} else if _, err := exec.LookPath("maim"); err == nil {
		meta.Method = "maim"
		// Always pass decimal window ID to `maim -i`, as maim parses base-10 integer IDs on several Linux distros.
		if out, merr := runLinuxEnvCmd(ctx, env, "maim", "-i", widDec, tmp); merr != nil {
			return nil, meta, fmt.Errorf("maim -i %s failed: %v (%s)", widDec, merr, strings.TrimSpace(string(out)))
		}
	} else {
		return nil, meta, fmt.Errorf("single-window X11 capture requires ImageMagick 'import' or 'maim'")
	}

	data, err := os.ReadFile(tmp)
	if err != nil {
		return nil, meta, err
	}
	if cfg, err := png.DecodeConfig(bytes.NewReader(data)); err == nil {
		meta.Width = cfg.Width
		meta.Height = cfg.Height
	}
	return data, meta, nil
}

func openTargetBackground(target string) error {
	if runtime.GOOS == "darwin" {
		return exec.Command("open", "-g", target).Start()
	}
	return OpenInOS(target)
}
