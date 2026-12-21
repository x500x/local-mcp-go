package core

import (
	"path/filepath"
	"runtime"
	"strings"
)

// NormalizeCrossPlatformPath normalizes WSL /mnt/<drive>/... and WSL UNC paths
// (\\wsl$\..., \\wsl.localhost\..., //wsl$/..., //wsl.localhost/...) for the host OS.
func NormalizeCrossPlatformPath(raw string) string {
	return NormalizeCrossPlatformPathForOS(raw, runtime.GOOS)
}

// NormalizeCrossPlatformPathForOS normalizes cross-platform WSL/Windows paths for a target GOOS.
func NormalizeCrossPlatformPathForOS(raw, goos string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if goos != "windows" {
		return p
	}

	// Strip Windows verbatim UNC prefix \\?\UNC\ -> \\
	lower := strings.ToLower(p)
	if strings.HasPrefix(lower, `\\?\unc\`) {
		p = `\\` + p[8:]
		lower = strings.ToLower(p)
	}

	// Normalize forward-slash WSL UNC prefixes: //wsl$/... or //wsl.localhost/...
	if strings.HasPrefix(lower, "//wsl$/") || strings.HasPrefix(lower, "//wsl.localhost/") {
		p = strings.ReplaceAll(p, "/", `\`)
		lower = strings.ToLower(p)
	}

	// Normalize backslash WSL UNC paths and unwrap \\wsl.localhost\<distro>\mnt\<drive>\... -> <DRIVE>:\...
	if strings.HasPrefix(lower, `\\wsl$\`) || strings.HasPrefix(lower, `\\wsl.localhost\`) {
		norm := strings.ReplaceAll(p, "/", `\`)
		prefixLen := len(`\\wsl$\`)
		canonPrefix := `\\wsl.localhost\`
		if strings.HasPrefix(strings.ToLower(norm), `\\wsl.localhost\`) {
			prefixLen = len(`\\wsl.localhost\`)
		}
		rest := strings.TrimLeft(norm[prefixLen:], `\`)
		parts := strings.SplitN(rest, `\`, 2)
		if len(parts) == 2 && parts[0] != "" {
			sub := strings.TrimLeft(parts[1], `\`)
			if winPath, ok := convertWSLMntToWindows("/" + strings.ReplaceAll(sub, `\`, "/")); ok {
				return winPath
			}
			cleanSub := strings.TrimRight(sub, `\`)
			if cleanSub == "" {
				return canonPrefix + parts[0]
			}
			return canonPrefix + parts[0] + `\` + cleanSub
		}
		if len(parts) == 1 && parts[0] != "" {
			return canonPrefix + parts[0]
		}
		return norm
	}

	// Convert POSIX WSL mount paths: /mnt/<drive> or /mnt/<drive>/...
	if winPath, ok := convertWSLMntToWindows(p); ok {
		return winPath
	}

	return p
}

func convertWSLMntToWindows(p string) (string, bool) {
	if !strings.HasPrefix(p, "/mnt/") && !strings.HasPrefix(strings.ToLower(p), "/mnt/") {
		return "", false
	}
	rest := p[5:]
	if len(rest) == 0 {
		return "", false
	}
	drv := rest[0]
	if !((drv >= 'a' && drv <= 'z') || (drv >= 'A' && drv <= 'Z')) {
		return "", false
	}
	if len(rest) > 1 && rest[1] != '/' && rest[1] != '\\' {
		return "", false
	}
	driveLetter := strings.ToUpper(string(drv))
	if len(rest) == 1 {
		return driveLetter + `:\`, true
	}
	tail := strings.TrimLeft(rest[2:], `/\`)
	if tail == "" {
		return driveLetter + `:\`, true
	}
	tail = strings.ReplaceAll(tail, "/", `\`)
	// Clean relative segments safely using forward slashes then convert back.
	cleaned := filepath.Clean(driveLetter + `:\` + tail)
	cleaned = strings.ReplaceAll(cleaned, "/", `\`)
	return cleaned, true
}
