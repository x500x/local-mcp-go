//go:build !windows

package core

import (
	"context"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func detectOSSystemProxy() SystemProxyInfo {
	switch runtime.GOOS {
	case "darwin":
		return detectDarwinSystemProxy()
	case "linux":
		return detectLinuxSystemProxy()
	default:
		return SystemProxyInfo{}
	}
}

func detectDarwinSystemProxy() SystemProxyInfo {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, "scutil", "--proxy").Output()
	if err != nil {
		return SystemProxyInfo{}
	}
	return parseDarwinScutilProxy(string(out))
}

func parseDarwinScutilProxy(raw string) SystemProxyInfo {
	vals := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		vals[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	var info SystemProxyInfo
	if vals["HTTPEnable"] == "1" && vals["HTTPProxy"] != "" && vals["HTTPPort"] != "" {
		info.HTTPProxy = normalizeProxyURL(vals["HTTPProxy"]+":"+vals["HTTPPort"], "http")
	}
	if vals["HTTPSEnable"] == "1" && vals["HTTPSProxy"] != "" && vals["HTTPSPort"] != "" {
		info.HTTPSProxy = normalizeProxyURL(vals["HTTPSProxy"]+":"+vals["HTTPSPort"], "http")
	}
	if vals["SOCKSEnable"] == "1" && vals["SOCKSProxy"] != "" && vals["SOCKSPort"] != "" {
		info.AllProxy = normalizeProxyURL(vals["SOCKSProxy"]+":"+vals["SOCKSPort"], "socks5")
	}
	return info
}

func detectLinuxSystemProxy() SystemProxyInfo {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	if _, err := exec.LookPath("gsettings"); err == nil {
		readGS := func(schema, key string) string {
			out, err := exec.CommandContext(ctx, "gsettings", "get", schema, key).Output()
			if err != nil {
				return ""
			}
			return cleanGSettingsString(string(out))
		}
		if strings.EqualFold(readGS("org.gnome.system.proxy", "mode"), "manual") {
			var info SystemProxyInfo
			if h, p := readGS("org.gnome.system.proxy.http", "host"), readGS("org.gnome.system.proxy.http", "port"); h != "" && isPositivePort(p) {
				info.HTTPProxy = normalizeProxyURL(h+":"+p, "http")
			}
			if h, p := readGS("org.gnome.system.proxy.https", "host"), readGS("org.gnome.system.proxy.https", "port"); h != "" && isPositivePort(p) {
				info.HTTPSProxy = normalizeProxyURL(h+":"+p, "http")
			}
			if h, p := readGS("org.gnome.system.proxy.socks", "host"), readGS("org.gnome.system.proxy.socks", "port"); h != "" && isPositivePort(p) {
				info.AllProxy = normalizeProxyURL(h+":"+p, "socks5")
			}
			if info.HTTPProxy != "" || info.HTTPSProxy != "" || info.AllProxy != "" {
				return info
			}
		}
	}
	for _, kread := range []string{"kreadconfig6", "kreadconfig5"} {
		if _, err := exec.LookPath(kread); err != nil {
			continue
		}
		readKDE := func(key string) string {
			out, err := exec.CommandContext(ctx, kread, "--file", "kioslaverc", "--group", "Proxy Settings", "--key", key).Output()
			if err != nil {
				return ""
			}
			return strings.TrimSpace(string(out))
		}
		if readKDE("ProxyType") == "1" {
			var info SystemProxyInfo
			if v := normalizeKDEProxyEntry(readKDE("httpProxy"), "http"); v != "" {
				info.HTTPProxy = v
			}
			if v := normalizeKDEProxyEntry(readKDE("httpsProxy"), "http"); v != "" {
				info.HTTPSProxy = v
			}
			if v := normalizeKDEProxyEntry(readKDE("socksProxy"), "socks5"); v != "" {
				info.AllProxy = v
			}
			return info
		}
	}
	return SystemProxyInfo{}
}

func cleanGSettingsString(s string) string {
	s = strings.TrimSpace(s)
	// Strip GVariant type annotations like "uint32 7890" if any
	if fields := strings.Fields(s); len(fields) == 2 && (fields[0] == "uint32" || fields[0] == "int32") {
		s = fields[1]
	}
	return strings.Trim(s, "'\"")
}

func isPositivePort(s string) bool {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	return err == nil && n > 0 && n <= 65535
}

func normalizeKDEProxyEntry(raw, defaultScheme string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	// KDE sometimes stores "http://127.0.0.1 7890" with a space before port
	if fields := strings.Fields(raw); len(fields) == 2 && isPositivePort(fields[1]) && !strings.Contains(strings.TrimPrefix(strings.TrimPrefix(fields[0], "http://"), "https://"), ":") {
		raw = fields[0] + ":" + fields[1]
	}
	return normalizeProxyURL(raw, defaultScheme)
}
