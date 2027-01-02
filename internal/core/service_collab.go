package core

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/x500x/local-mcp-go/internal/i18n"
)

// CollabNode represents a peer LocalMCP node in a multi-machine mesh.
type CollabNode struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	URL      string `json:"url"`
	Icon     string `json:"icon,omitempty"`
	Platform string `json:"platform,omitempty"`
	AddedAt  string `json:"addedAt,omitempty"`
}

// ListCollabNodes reads saved peer nodes from artifactDir/collab-nodes.json.
func ListCollabNodes(artifactDir string) []CollabNode {
	p := filepath.Join(artifactDir, "collab-nodes.json")
	b, err := os.ReadFile(p)
	if err != nil {
		return []CollabNode{}
	}
	var nodes []CollabNode
	if json.Unmarshal(b, &nodes) != nil || nodes == nil {
		return []CollabNode{}
	}
	return nodes
}

// SaveCollabNodes persists peer nodes to artifactDir/collab-nodes.json.
func SaveCollabNodes(artifactDir string, nodes []CollabNode) error {
	p := filepath.Join(artifactDir, "collab-nodes.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(nodes, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, b, 0o600)
}

func windowsStartupDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	appData := os.Getenv("APPDATA")
	if appData == "" {
		appData = filepath.Join(home, "AppData", "Roaming")
	}
	return filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs", "Startup"), nil
}

func windowsLegacyVBSPath() string {
	dir, err := windowsStartupDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "LocalMCP-Go.vbs")
}

func autostartUnitPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch runtime.GOOS {
	case "windows":
		dir, err := windowsStartupDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(dir, "LocalMCP-Go.lnk"), nil
	case "darwin":
		return filepath.Join(home, "Library", "LaunchAgents", "com.x500x.localmcp.plist"), nil
	default:
		return filepath.Join(home, ".config", "systemd", "user", "localmcp-go.service"), nil
	}
}

// AutostartOptions configures how LocalMCP registers OS startup behavior.
type AutostartOptions struct {
	// HeadlessPreLogin registers a BootTrigger scheduled task / LaunchDaemon / systemd service
	// so LocalMCP starts headless before user logon (`start --no-tray --no-open --resume`).
	HeadlessPreLogin bool
}

const (
	windowsPreLoginTaskName  = "LocalMCP-Go-PreLogin"
	macOSLoginLabel          = "com.x500x.localmcp"
	macOSPreLoginLabel       = "com.x500x.localmcp.prelogin"
	macOSPreLoginPlistPath   = "/Library/LaunchDaemons/com.x500x.localmcp.prelogin.plist"
	linuxPreLoginServiceName = "localmcp-go.service"
	linuxPreLoginUnitPath    = "/etc/systemd/system/localmcp-go.service"
)

func buildMacOSLaunchdPath(home string) string {
	var parts []string
	if h := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(home), `\`, "/"), "/"); h != "" {
		parts = append(parts,
			h+"/.local/bin",
			h+"/.cargo/bin",
			h+"/.bun/bin",
		)
	}
	parts = append(parts,
		"/opt/homebrew/bin",
		"/opt/homebrew/sbin",
		"/usr/local/bin",
		"/usr/local/sbin",
		"/usr/bin",
		"/bin",
		"/usr/sbin",
		"/sbin",
	)
	return strings.Join(parts, ":")
}

// BuildMacOSLoginPlist generates a macOS user LaunchAgent plist with rich Homebrew/user PATH
// so upstream stdio MCP servers and CLI coding agents (node, npx, uvx, git, claude, codex) resolve reliably.
func BuildMacOSLoginPlist(exePath, workDir, homeDir string) string {
	escExe := html.EscapeString(strings.TrimSpace(exePath))
	escDir := html.EscapeString(strings.TrimSpace(workDir))
	escPath := html.EscapeString(buildMacOSLaunchdPath(homeDir))
	homeEntry := ""
	if h := strings.TrimSpace(homeDir); h != "" {
		homeEntry = fmt.Sprintf("<key>HOME</key><string>%s</string>\n", html.EscapeString(h))
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>%s</string>
<key>ProgramArguments</key><array><string>%s</string><string>start</string><string>--no-open</string></array>
<key>WorkingDirectory</key><string>%s</string>
<key>EnvironmentVariables</key><dict>
<key>PATH</key><string>%s</string>
%s</dict>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
</dict></plist>
`, macOSLoginLabel, escExe, escDir, escPath, homeEntry)
}

// BuildMacOSPreLoginPlist generates a macOS system LaunchDaemon plist for pre-login headless boot startup.
func BuildMacOSPreLoginPlist(exePath, workDir, userName string) string {
	escExe := html.EscapeString(strings.TrimSpace(exePath))
	escDir := html.EscapeString(strings.TrimSpace(workDir))
	userBlock := ""
	homeDir := ""
	if u := strings.TrimSpace(userName); u != "" {
		userBlock = fmt.Sprintf("<key>UserName</key><string>%s</string>\n", html.EscapeString(u))
		if runtime.GOOS == "darwin" {
			if usr, err := user.Lookup(u); err == nil && usr.HomeDir != "" {
				homeDir = usr.HomeDir
			}
		}
		if homeDir == "" && u != "root" {
			homeDir = "/Users/" + u
		}
	}
	escPath := html.EscapeString(buildMacOSLaunchdPath(homeDir))
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>%s</string>
%s<key>ProgramArguments</key><array><string>%s</string><string>start</string><string>--no-tray</string><string>--no-open</string><string>--resume</string></array>
<key>WorkingDirectory</key><string>%s</string>
<key>EnvironmentVariables</key><dict>
<key>PATH</key><string>%s</string>
</dict>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
</dict></plist>
`, macOSPreLoginLabel, userBlock, escExe, escDir, escPath)
}

// BuildLinuxPreLoginUnit generates a Linux system-level systemd unit for pre-login headless boot startup.
func BuildLinuxPreLoginUnit(exePath, workDir, userName string) string {
	userLine := ""
	if u := strings.TrimSpace(userName); u != "" {
		userLine = fmt.Sprintf("User=%s\n", u)
	}
	return fmt.Sprintf("[Unit]\nDescription=LocalMCP Go Pre-Login Headless Service\nAfter=network-online.target\nWants=network-online.target\n\n[Service]\nType=simple\n%sWorkingDirectory=%q\nExecStart=%q start --no-tray --no-open --resume\nRestart=on-failure\nRestartSec=5\n\n[Install]\nWantedBy=multi-user.target\n",
		userLine, strings.TrimSpace(workDir), strings.TrimSpace(exePath))
}

func currentUsername() string {
	if u, err := user.Current(); err == nil && strings.TrimSpace(u.Username) != "" {
		return strings.TrimSpace(u.Username)
	}
	return strings.TrimSpace(os.Getenv("USER"))
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func preLoginInstalled() bool {
	switch runtime.GOOS {
	case "windows":
		return HideWindow(exec.Command("schtasks", "/Query", "/TN", windowsPreLoginTaskName)).Run() == nil
	case "darwin":
		b, err := os.ReadFile(macOSPreLoginPlistPath)
		return err == nil && strings.Contains(string(b), macOSPreLoginLabel)
	case "linux":
		b, err := os.ReadFile(linuxPreLoginUnitPath)
		return err == nil && strings.Contains(string(b), "LocalMCP Go")
	default:
		return false
	}
}

// BuildWindowsPreLoginTaskXML generates a Windows Task Scheduler XML definition
// for pre-login headless boot startup with zero execution timeout and auto-restart.
func BuildWindowsPreLoginTaskXML(exePath, workDir string) string {
	escExe := html.EscapeString(strings.TrimSpace(exePath))
	escDir := html.EscapeString(strings.TrimSpace(workDir))
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>LocalMCP Go Pre-Login Headless Service</Description>
  </RegistrationInfo>
  <Triggers>
    <BootTrigger>
      <Enabled>true</Enabled>
    </BootTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>S-1-5-18</UserId>
      <RunLevel>HighestAvailable</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowHardTerminate>true</AllowHardTerminate>
    <StartWhenAvailable>true</StartWhenAvailable>
    <RunOnlyIfNetworkAvailable>false</RunOnlyIfNetworkAvailable>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Enabled>true</Enabled>
    <Hidden>true</Hidden>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <RestartOnFailure>
      <Interval>PT1M</Interval>
      <Count>3</Count>
    </RestartOnFailure>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>%s</Command>
      <Arguments>start --no-tray --no-open --resume</Arguments>
      <WorkingDirectory>%s</WorkingDirectory>
    </Exec>
  </Actions>
</Task>
`, escExe, escDir)
}

// AutostartStatus reports whether the OS login or pre-login autostart entry is installed.
func AutostartStatus() map[string]any {
	if runtime.GOOS == "android" || isAndroidAppRuntime() {
		return map[string]any{
			"installed":         isAndroidAppRuntime(),
			"preLoginInstalled": false,
			"path":              "Android BootReceiver",
			"platform":          "android",
		}
	}
	p, err := autostartUnitPath()
	if err != nil {
		return map[string]any{"installed": false, "platform": runtime.GOOS}
	}
	_, statErr := os.Stat(p)
	legacyInstalled := false
	if runtime.GOOS == "windows" && statErr != nil {
		if legacy := windowsLegacyVBSPath(); legacy != "" {
			if _, lerr := os.Stat(legacy); lerr == nil {
				legacyInstalled = true
				p = legacy
			}
		}
	}
	preLogin := preLoginInstalled()
	return map[string]any{
		"installed":         statErr == nil || legacyInstalled || preLogin,
		"preLoginInstalled": preLogin,
		"path":              p,
		"platform":          runtime.GOOS,
	}
}

// InstallAutostart registers LocalMCP Go to launch automatically at OS login.
func InstallAutostart(workDir string) (string, error) {
	return InstallAutostartWithOptions(workDir, AutostartOptions{})
}

// InstallAutostartWithOptions registers OS startup (login or pre-login headless boot).
func InstallAutostartWithOptions(workDir string, opts AutostartOptions) (string, error) {
	if runtime.GOOS == "android" || isAndroidAppRuntime() {
		return "", fmt.Errorf("Android autostart is managed natively by the LocalMCP Android app (BootReceiver / KeepAlive); systemd is unsupported on Android")
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "linux" {
		if appImg := strings.TrimSpace(os.Getenv("APPIMAGE")); appImg != "" {
			if st, aerr := os.Stat(appImg); aerr == nil && !st.IsDir() {
				exe = appImg
			}
		}
	}
	p, err := autostartUnitPath()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", err
	}
	switch runtime.GOOS {
	case "windows":
		if opts.HeadlessPreLogin {
			xmlBody := BuildWindowsPreLoginTaskXML(exe, workDir)
			tmpFile, err := os.CreateTemp("", "localmcp-prelogin-*.xml")
			if err != nil {
				return "", err
			}
			tmpPath := tmpFile.Name()
			_, writeErr := tmpFile.WriteString(xmlBody)
			_ = tmpFile.Close()
			defer os.Remove(tmpPath)
			if writeErr != nil {
				return "", writeErr
			}
			cmd := HideWindow(exec.Command("schtasks", "/Create", "/TN", windowsPreLoginTaskName, "/XML", tmpPath, "/F"))
			if out, err := cmd.CombinedOutput(); err != nil {
				return "", fmt.Errorf("failed to register Windows pre-login task (Administrator privileges required): %v (%s)", err, strings.TrimSpace(string(out)))
			}
			return fmt.Sprintf("Installed Windows pre-login headless startup task: %s", windowsPreLoginTaskName), nil
		}
		// Write a native Windows Shell Link (.lnk) via IShellLinkW COM — works on Windows 11 24H2+
		// where VBScript (wscript.exe / .vbs) is deprecated/removed by default.
		if err := CreateWindowsShortcutLNK(p, exe, "tray --hide-window", workDir, "LocalMCP Go Startup"); err != nil {
			return "", err
		}
		// Clean up any legacy LocalMCP-Go.vbs from earlier versions so it does not double-launch.
		if legacy := windowsLegacyVBSPath(); legacy != "" {
			_ = os.Remove(legacy)
		}
		return i18n.T("autostart.installed.windows", p), nil
	case "darwin":
		if opts.HeadlessPreLogin {
			if existing, rerr := os.ReadFile(macOSPreLoginPlistPath); rerr == nil && !strings.Contains(string(existing), macOSPreLoginLabel) {
				return "", fmt.Errorf("refusing to overwrite unmanaged plist at %s", macOSPreLoginPlistPath)
			}
			plist := BuildMacOSPreLoginPlist(exe, workDir, currentUsername())
			tmpFile, err := os.CreateTemp("", "localmcp-prelogin-*.plist")
			if err != nil {
				return "", err
			}
			tmpPath := tmpFile.Name()
			_, writeErr := tmpFile.WriteString(plist)
			_ = tmpFile.Close()
			defer os.Remove(tmpPath)
			if writeErr != nil {
				return "", writeErr
			}
			shCmd := fmt.Sprintf("cp %s %s && chown root:wheel %s && chmod 644 %s && (launchctl bootout system/%s 2>/dev/null || true) && (launchctl bootstrap system %s || launchctl load -w %s)",
				shellSingleQuote(tmpPath), shellSingleQuote(macOSPreLoginPlistPath),
				shellSingleQuote(macOSPreLoginPlistPath), shellSingleQuote(macOSPreLoginPlistPath),
				macOSPreLoginLabel, shellSingleQuote(macOSPreLoginPlistPath), shellSingleQuote(macOSPreLoginPlistPath))
			appleScript := fmt.Sprintf(`do shell script "%s" with administrator privileges`, strings.ReplaceAll(strings.ReplaceAll(shCmd, `\`, `\\`), `"`, `\"`))
			if out, err := exec.Command("osascript", "-e", appleScript).CombinedOutput(); err != nil {
				if strings.Contains(string(out), "-128") {
					return "", fmt.Errorf("macOS administrator authorization cancelled by user")
				}
				return "", fmt.Errorf("failed to install macOS LaunchDaemon: %v (%s)", err, strings.TrimSpace(string(out)))
			}
			return fmt.Sprintf("Installed macOS pre-login LaunchDaemon: %s", macOSPreLoginPlistPath), nil
		}
		home, _ := os.UserHomeDir()
		plist := BuildMacOSLoginPlist(exe, workDir, home)
		if err := os.WriteFile(p, []byte(plist), 0o644); err != nil {
			return "", err
		}
		domain := "gui/" + strconv.Itoa(os.Getuid())
		_ = exec.Command("launchctl", "bootout", domain+"/"+macOSLoginLabel).Run()
		_ = exec.Command("launchctl", "bootout", domain, p).Run()
		if err := exec.Command("launchctl", "bootstrap", domain, p).Run(); err != nil {
			_ = exec.Command("launchctl", "unload", p).Run()
			_ = exec.Command("launchctl", "load", "-w", p).Run()
		}
		return i18n.T("autostart.installed.macos", p), nil
	default:
		if opts.HeadlessPreLogin {
			unit := BuildLinuxPreLoginUnit(exe, workDir, currentUsername())
			tmpFile, err := os.CreateTemp("", "localmcp-prelogin-*.service")
			if err != nil {
				return "", err
			}
			tmpPath := tmpFile.Name()
			_, writeErr := tmpFile.WriteString(unit)
			_ = tmpFile.Close()
			defer os.Remove(tmpPath)
			if writeErr != nil {
				return "", writeErr
			}
			shCmd := fmt.Sprintf("install -m 644 %s %s && systemctl daemon-reload && systemctl enable --now %s",
				shellSingleQuote(tmpPath), shellSingleQuote(linuxPreLoginUnitPath), linuxPreLoginServiceName)
			var cmd *exec.Cmd
			if os.Geteuid() == 0 {
				cmd = exec.Command("sh", "-c", shCmd)
			} else {
				cmd = exec.Command("pkexec", "sh", "-c", shCmd)
			}
			if out, err := cmd.CombinedOutput(); err != nil {
				if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 126 {
					return "", fmt.Errorf("Linux administrator authorization cancelled by user")
				}
				return "", fmt.Errorf("failed to install Linux system systemd service: %v (%s)", err, strings.TrimSpace(string(out)))
			}
			return fmt.Sprintf("Installed Linux pre-login systemd service: %s", linuxPreLoginUnitPath), nil
		}
		unit := fmt.Sprintf("[Unit]\nDescription=LocalMCP Go Server\nAfter=network.target\n\n[Service]\nType=simple\nWorkingDirectory=%q\nExecStart=%q start --no-open\nRestart=on-failure\n\n[Install]\nWantedBy=default.target\n", workDir, exe)
		if err := os.WriteFile(p, []byte(unit), 0o644); err != nil {
			return "", err
		}
		_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
		_ = exec.Command("systemctl", "--user", "enable", "--now", "localmcp-go.service").Run()
		return i18n.T("autostart.installed.linux", p), nil
	}
}

// UninstallAutostart removes the OS login and pre-login autostart entries.
func UninstallAutostart() (string, error) {
	if runtime.GOOS == "android" || isAndroidAppRuntime() {
		return "", fmt.Errorf("Android autostart is managed natively by the LocalMCP Android app (tap Stop in app to disable auto-start)")
	}
	p, err := autostartUnitPath()
	if err != nil {
		return "", err
	}
	switch runtime.GOOS {
	case "windows":
		_ = HideWindow(exec.Command("schtasks", "/Delete", "/TN", "LocalMCP-Go", "/F")).Run()
		_ = HideWindow(exec.Command("schtasks", "/Delete", "/TN", windowsPreLoginTaskName, "/F")).Run()
		if legacy := windowsLegacyVBSPath(); legacy != "" {
			_ = os.Remove(legacy)
		}
	case "darwin":
		domain := "gui/" + strconv.Itoa(os.Getuid())
		if err := exec.Command("launchctl", "bootout", domain+"/"+macOSLoginLabel).Run(); err != nil {
			_ = exec.Command("launchctl", "unload", "-w", p).Run()
		}
		if preLoginInstalled() {
			shCmd := fmt.Sprintf("(launchctl bootout system/%s 2>/dev/null || launchctl unload -w %s 2>/dev/null || true) && rm -f %s",
				macOSPreLoginLabel, shellSingleQuote(macOSPreLoginPlistPath), shellSingleQuote(macOSPreLoginPlistPath))
			appleScript := fmt.Sprintf(`do shell script "%s" with administrator privileges`, strings.ReplaceAll(strings.ReplaceAll(shCmd, `\`, `\\`), `"`, `\"`))
			_ = exec.Command("osascript", "-e", appleScript).Run()
		}
	case "linux":
		_ = exec.Command("systemctl", "--user", "disable", "--now", "localmcp-go.service").Run()
		if preLoginInstalled() {
			shCmd := fmt.Sprintf("systemctl disable --now %s 2>/dev/null || true; rm -f %s && systemctl daemon-reload",
				linuxPreLoginServiceName, shellSingleQuote(linuxPreLoginUnitPath))
			if os.Geteuid() == 0 {
				_ = exec.Command("sh", "-c", shCmd).Run()
			} else {
				_ = exec.Command("pkexec", "sh", "-c", shCmd).Run()
			}
		}
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return "", err
	}
	return i18n.T("autostart.uninstalled"), nil
}

// CheckUpstreamRelease queries GitHub Releases via the unified self-updater.
func CheckUpstreamRelease(ctx context.Context) SelfUpdateStatus {
	return CheckSelfUpdate(ctx)
}
