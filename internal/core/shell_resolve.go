package core

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// ShellChoice describes a resolved shell executable and argument convention.
type ShellChoice struct {
	Name       string `json:"name"`
	Executable string `json:"executable"`
	Available  bool   `json:"available"`
}

// NormalizeDefaultShell normalizes a user-configured default shell string.
func NormalizeDefaultShell(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "", "auto", "default":
		return "auto"
	case "pwsh", "powershell7", "pwsh.exe":
		return "pwsh"
	case "powershell", "powershell.exe", "windows-powershell":
		return "powershell"
	case "cmd", "cmd.exe":
		return "cmd"
	case "gitbash", "git-bash":
		return "gitbash"
	case "bash":
		if runtime.GOOS == "windows" {
			return "gitbash"
		}
		return "bash"
	case "zsh":
		return "zsh"
	case "sh":
		return "sh"
	case "applescript":
		return "applescript"
	default:
		return "auto"
	}
}

func isWSLSystemBash(p string) bool {
	low := strings.ToLower(strings.ReplaceAll(filepath.Clean(p), "/", `\`))
	return strings.HasSuffix(low, `\windows\system32\bash.exe`) ||
		strings.HasSuffix(low, `\windows\sysnative\bash.exe`)
}

func findGitBash() string {
	return findGitBashWith(exec.LookPath, os.Getenv, os.Stat)
}

func findGitBashWith(
	lookPath func(string) (string, error),
	getenv func(string) string,
	statFn func(string) (os.FileInfo, error),
) string {
	var candidates []string
	addGitRoot := func(root string) {
		root = strings.TrimSpace(root)
		if root == "" {
			return
		}
		candidates = append(candidates,
			filepath.Join(root, "bin", "bash.exe"),
			filepath.Join(root, "usr", "bin", "bash.exe"),
		)
	}

	// Derive Git root dynamically from git.exe on PATH (covers custom drives like D:\Git, Scoop, PortableGit).
	for _, gitBin := range []string{"git.exe", "git"} {
		if gp, err := lookPath(gitBin); err == nil && strings.TrimSpace(gp) != "" {
			resolved := gp
			if real, rerr := filepath.EvalSymlinks(gp); rerr == nil && real != "" {
				resolved = real
			}
			dir := filepath.Dir(resolved)
			for depth := 0; depth < 3 && dir != "" && dir != "." && dir != filepath.Dir(dir); depth++ {
				addGitRoot(dir)
				dir = filepath.Dir(dir)
			}
			break
		}
	}

	if pf := getenv("ProgramFiles"); pf != "" {
		addGitRoot(filepath.Join(pf, "Git"))
	}
	if pfx86 := getenv("ProgramFiles(x86)"); pfx86 != "" {
		addGitRoot(filepath.Join(pfx86, "Git"))
	}
	if localApp := getenv("LOCALAPPDATA"); localApp != "" {
		addGitRoot(filepath.Join(localApp, "Programs", "Git"))
	}
	if home := getenv("USERPROFILE"); home != "" {
		addGitRoot(filepath.Join(home, "scoop", "apps", "git", "current"))
	}
	addGitRoot(`C:\Program Files\Git`)
	addGitRoot(`C:\Program Files (x86)\Git`)

	for _, c := range candidates {
		if isWSLSystemBash(c) {
			continue
		}
		if st, err := statFn(c); err == nil && !st.IsDir() {
			return c
		}
	}
	if p, err := lookPath("bash.exe"); err == nil && !isWSLSystemBash(p) {
		return p
	}
	return ""
}

// ResolveShell selects the concrete shell executable for the requested mode.
func ResolveShell(requested, defaultShell string) ShellChoice {
	mode := NormalizeDefaultShell(requested)
	if mode == "auto" {
		mode = NormalizeDefaultShell(defaultShell)
	}
	if runtime.GOOS == "windows" {
		switch mode {
		case "pwsh":
			if p, err := exec.LookPath("pwsh.exe"); err == nil {
				return ShellChoice{Name: "pwsh", Executable: p, Available: true}
			}
			if p, err := exec.LookPath("powershell.exe"); err == nil {
				return ShellChoice{Name: "powershell", Executable: p, Available: true}
			}
		case "powershell":
			if p, err := exec.LookPath("powershell.exe"); err == nil {
				return ShellChoice{Name: "powershell", Executable: p, Available: true}
			}
		case "cmd":
			if p, err := exec.LookPath("cmd.exe"); err == nil {
				return ShellChoice{Name: "cmd", Executable: p, Available: true}
			}
			return ShellChoice{Name: "cmd", Executable: "cmd.exe", Available: true}
		case "gitbash":
			if p := findGitBash(); p != "" {
				return ShellChoice{Name: "gitbash", Executable: p, Available: true}
			}
		default: // auto
			if p, err := exec.LookPath("pwsh.exe"); err == nil {
				return ShellChoice{Name: "pwsh", Executable: p, Available: true}
			}
			if p, err := exec.LookPath("powershell.exe"); err == nil {
				return ShellChoice{Name: "powershell", Executable: p, Available: true}
			}
			return ShellChoice{Name: "cmd", Executable: "cmd.exe", Available: true}
		}
		return ShellChoice{Name: "cmd", Executable: "cmd.exe", Available: true}
	}

	// Unix / macOS / Android
	order := []string{mode}
	if mode == "auto" || mode == "gitbash" {
		order = []string{"zsh", "bash", "sh"}
		if sh := os.Getenv("SHELL"); sh != "" {
			if st, err := os.Stat(sh); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
				return ShellChoice{Name: filepath.Base(sh), Executable: sh, Available: true}
			}
		}
	}
	for _, name := range order {
		if p, err := exec.LookPath(name); err == nil {
			return ShellChoice{Name: name, Executable: p, Available: true}
		}
	}
	if st, err := os.Stat("/bin/sh"); err != nil || st.IsDir() || st.Mode()&0o111 == 0 {
		if st2, err2 := os.Stat("/system/bin/sh"); err2 == nil && !st2.IsDir() && st2.Mode()&0o111 != 0 {
			return ShellChoice{Name: "sh", Executable: "/system/bin/sh", Available: true}
		}
	}
	return ShellChoice{Name: "sh", Executable: "/bin/sh", Available: true}
}

// BuildShellCommand builds an exec.Cmd for running a shell script safely with UTF-8 output.
func BuildShellCommand(choice ShellChoice, script string) (string, []string) {
	switch choice.Name {
	case "pwsh", "powershell":
		// Use UTF-8 encoding preamble via -NoProfile -NonInteractive -Command
		preamble := "try { [Console]::InputEncoding = [System.Text.UTF8Encoding]::new($false); [Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false) } catch {}; $OutputEncoding = [System.Text.UTF8Encoding]::new($false); "
		if runtime.GOOS == "windows" {
			preamble += `function global:Start-Process { [CmdletBinding()] param([Parameter(Position=0,Mandatory=$true)][Alias('PSPath','Path')][string]$FilePath, [Parameter(Position=1)][Alias('Args')][string[]]$ArgumentList, [string]$WorkingDirectory, [Alias('nnw')][switch]$NoNewWindow, [switch]$Wait, [switch]$PassThru, [Alias('Lup')][switch]$LoadUserProfile, [switch]$UseNewEnvironment, [System.Diagnostics.ProcessWindowStyle]$WindowStyle, [string]$Verb, [Alias('RunAs')][pscredential]$Credential, [Alias('RSI')][string]$RedirectStandardInput, [Alias('RSO')][string]$RedirectStandardOutput, [Alias('RSE')][string]$RedirectStandardError, [hashtable]$Environment); if (-not $NoNewWindow) { $PSBoundParameters['WindowStyle'] = [System.Diagnostics.ProcessWindowStyle]::Hidden }; Microsoft.PowerShell.Management\Start-Process @PSBoundParameters }; `
			return choice.Executable, []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", preamble + script}
		}
		return choice.Executable, []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command", preamble + script}
	case "cmd":
		return choice.Executable, []string{"/d", "/s", "/c", script}
	case "gitbash", "bash", "zsh", "sh":
		return choice.Executable, []string{"-lc", script}
	default:
		return choice.Executable, []string{"-c", script}
	}
}

var (
	envKeyRe       = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	blockedEnvKeys = map[string]struct{}{
		"LD_PRELOAD":                       {},
		"LD_LIBRARY_PATH":                  {},
		"DYLD_INSERT_LIBRARIES":            {},
		"DYLD_LIBRARY_PATH":                {},
		"NODE_OPTIONS":                     {},
		"PYTHONSTARTUP":                    {},
		"PERL5OPT":                         {},
		"RUBYOPT":                          {},
		"BASH_ENV":                         {},
		"ENV":                              {},
		"IFS":                              {},
		"PROMPT_COMMAND":                   {},
		"PS4":                              {},
		"SHELLOPTS":                        {},
		"BASHOPTS":                         {},
		"COMSPEC":                          {},
		"PATHEXT":                          {},
		"SECRET_KEY":                       {},
		"LOCAL_CONTROL_PIN":                {},
		"MCP_GUIDE_FILE":                   {},
		"DOTENV_CONFIG_PATH":               {},
		"ELECTRON_RUN_AS_NODE":             {},
		"NODE_CHANNEL_FD":                  {},
		"NODE_CHANNEL_SERIALIZATION_MODE":  {},
	}
)

const (
	maxToolEnvKeys       = 64
	maxToolEnvValueBytes = 16 * 1024
	maxToolEnvTotalBytes = 64 * 1024
)

// ValidateToolEnv validates an optional env map supplied to run_shell or run_command.
func ValidateToolEnv(raw map[string]any) (map[string]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if len(raw) > maxToolEnvKeys {
		return nil, fmt.Errorf("env has too many keys (%d > max %d)", len(raw), maxToolEnvKeys)
	}
	out := make(map[string]string, len(raw))
	seenLower := make(map[string]string, len(raw))
	totalBytes := 0
	for k, v := range raw {
		if !envKeyRe.MatchString(k) {
			return nil, fmt.Errorf("invalid env variable name %q", k)
		}
		upper := strings.ToUpper(k)
		if _, blocked := blockedEnvKeys[upper]; blocked {
			return nil, fmt.Errorf("env variable %q is reserved and cannot be overridden", k)
		}
		if runtime.GOOS == "windows" {
			lower := strings.ToLower(k)
			if prev, dup := seenLower[lower]; dup && prev != k {
				return nil, fmt.Errorf("duplicate Windows env key %q and %q", prev, k)
			}
			seenLower[lower] = k
		}
		sv, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("env variable %q value must be a string", k)
		}
		if strings.ContainsRune(sv, '\x00') {
			return nil, fmt.Errorf("env variable %q contains NUL byte", k)
		}
		if len(sv) > maxToolEnvValueBytes {
			return nil, fmt.Errorf("env variable %q value exceeds %d bytes", k, maxToolEnvValueBytes)
		}
		totalBytes += len(k) + len(sv)
		if totalBytes > maxToolEnvTotalBytes {
			return nil, fmt.Errorf("total env size exceeds %d bytes", maxToolEnvTotalBytes)
		}
		out[k] = sv
	}
	return out, nil
}

// MergeChildEnvironment merges validated extra environment variables onto ChildEnvironment().
func MergeChildEnvironment(extra map[string]string) []string {
	base := ChildEnvironment()
	if len(extra) == 0 {
		return base
	}
	if runtime.GOOS == "windows" {
		extraLower := make(map[string]struct{}, len(extra))
		for k := range extra {
			extraLower[strings.ToLower(k)] = struct{}{}
		}
		filtered := make([]string, 0, len(base)+len(extra))
		for _, entry := range base {
			if idx := strings.IndexByte(entry, '='); idx > 0 {
				if _, ok := extraLower[strings.ToLower(entry[:idx])]; ok {
					continue
				}
			}
			filtered = append(filtered, entry)
		}
		for k, v := range extra {
			filtered = append(filtered, k+"="+v)
		}
		return filtered
	}
	filtered := make([]string, 0, len(base)+len(extra))
	for _, entry := range base {
		if idx := strings.IndexByte(entry, '='); idx > 0 {
			if _, ok := extra[entry[:idx]]; ok {
				continue
			}
		}
		filtered = append(filtered, entry)
	}
	for k, v := range extra {
		filtered = append(filtered, k+"="+v)
	}
	return filtered
}

// PreparedShellCommand holds an executable, argv, optional ExecutionPolicy bypass argv, and cleanup func.
type PreparedShellCommand struct {
	Executable string
	Argv       []string
	BypassArgv []string
	Cleanup    func()
}

func writeExclusiveTempScript(prefix, ext string, content []byte) (string, error) {
	dir := os.TempDir()
	var randBuf [8]byte
	for i := 0; i < 8; i++ {
		if _, err := rand.Read(randBuf[:]); err != nil {
			return "", err
		}
		p := filepath.Join(dir, fmt.Sprintf("%s-%s%s", prefix, hex.EncodeToString(randBuf[:]), ext))
		f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			if os.IsExist(err) {
				continue
			}
			return "", err
		}
		_, werr := f.Write(content)
		cerr := f.Close()
		if werr != nil {
			_ = os.Remove(p)
			return "", werr
		}
		if cerr != nil {
			_ = os.Remove(p)
			return "", cerr
		}
		return p, nil
	}
	return "", fmt.Errorf("failed to create exclusive temporary script")
}

// IsPowerShellPolicyBlocked reports whether stderr indicates PowerShell ExecutionPolicy blocked script execution.
func IsPowerShellPolicyBlocked(stderr string) bool {
	low := strings.ToLower(stderr)
	return strings.Contains(low, "running scripts is disabled") ||
		strings.Contains(low, "pssecurityexception") ||
		strings.Contains(low, "executionpolicy") ||
		strings.Contains(low, "not digitally signed")
}

// IsWindowsBatchExecutable reports whether exe points to a Windows .cmd or .bat batch script
// (checking both explicit extension and PATH resolution on Windows).
func IsWindowsBatchExecutable(exe string) bool {
	checkExt := func(p string) bool {
		ext := strings.ToLower(filepath.Ext(strings.TrimSpace(p)))
		return ext == ".cmd" || ext == ".bat"
	}
	if checkExt(exe) {
		return true
	}
	if runtime.GOOS == "windows" {
		if resolved, err := exec.LookPath(strings.TrimSpace(exe)); err == nil && checkExt(resolved) {
			return true
		}
	}
	return false
}

func quoteWindowsCmdArg(arg string, isExecutable bool) (string, error) {
	if strings.ContainsAny(arg, "\r\n\x00") {
		return "", fmt.Errorf("command arguments for Windows batch execution must not contain newlines or NUL bytes")
	}
	if strings.ContainsRune(arg, '"') {
		return "", fmt.Errorf("command arguments for Windows batch execution must not contain double quotes (\") to prevent cmd.exe argument injection")
	}
	if strings.ContainsAny(arg, "%!") {
		return "", fmt.Errorf("command arguments for Windows batch execution must not contain percent or delayed-expansion characters (%% or !)")
	}
	if isExecutable && strings.ContainsAny(arg, "&|<>^") {
		return "", fmt.Errorf("executable path for Windows batch execution contains unsafe cmd.exe metacharacters")
	}
	if arg == "" {
		return `""`, nil
	}
	if !strings.ContainsAny(arg, " \t&|<>^();,=") {
		return arg, nil
	}
	// Double trailing backslashes so the closing quote cannot be escaped.
	trailing := 0
	for i := len(arg) - 1; i >= 0 && arg[i] == '\\'; i-- {
		trailing++
	}
	if trailing > 0 {
		return `"` + arg + strings.Repeat(`\`, trailing) + `"`, nil
	}
	return `"` + arg + `"`, nil
}

// BuildWindowsCmdCommandLine constructs a BatBadBut-hardened cmd.exe /d /c command line
// for Windows .cmd/.bat execution, rejecting quote breakout, env expansion, and newline/NUL payloads.
func BuildWindowsCmdCommandLine(executable string, argv []string) (string, error) {
	parts := make([]string, 0, len(argv)+1)
	exeQuoted, err := quoteWindowsCmdArg(executable, true)
	if err != nil {
		return "", err
	}
	parts = append(parts, exeQuoted)
	for _, a := range argv {
		q, err := quoteWindowsCmdArg(a, false)
		if err != nil {
			return "", err
		}
		parts = append(parts, q)
	}
	return `"` + strings.Join(parts, " ") + `"`, nil
}

// ValidateWindowsBatchArgs validates executable and arguments before invoking a Windows .cmd/.bat file
// directly (blocking BatBadBut quote breakout, %/! expansion, newlines/NUL, and unsafe cmd.exe metacharacters).
func ValidateWindowsBatchArgs(executable string, argv []string, strictMetachars bool) error {
	if strings.ContainsAny(executable, "\r\n\x00\"%!&|<>^") {
		return fmt.Errorf("Windows batch executable path contains unsafe cmd.exe metacharacters")
	}
	for _, a := range argv {
		if strings.ContainsAny(a, "\r\n\x00") {
			return fmt.Errorf("command arguments for Windows batch execution must not contain newlines or NUL bytes")
		}
		if strings.ContainsRune(a, '"') {
			return fmt.Errorf("command arguments for Windows batch execution must not contain double quotes (\") to prevent cmd.exe argument injection")
		}
		if strings.ContainsAny(a, "%!") {
			return fmt.Errorf("command arguments for Windows batch execution must not contain percent or delayed-expansion characters (%% or !)")
		}
		if strictMetachars && strings.ContainsAny(a, "&|<>^()") {
			return fmt.Errorf("command arguments for Windows batch execution contain unsafe cmd.exe metacharacters")
		}
	}
	return nil
}

// PrepareShellCommand writes the script to an exclusive 0600 temporary file and returns
// the invocation arguments with strict-mode safeguards and headless-safe UTF-8 setup.
func PrepareShellCommand(choice ShellChoice, script string, strict bool) (PreparedShellCommand, error) {
	switch choice.Name {
	case "pwsh", "powershell":
		utf8BOM := []byte{0xEF, 0xBB, 0xBF}
		userPath, err := writeExclusiveTempScript("localmcp-ps-user", ".ps1", append(utf8BOM, []byte(script)...))
		if err != nil {
			return PreparedShellCommand{}, err
		}
		var boot strings.Builder
		boot.WriteString("try { [Console]::InputEncoding = [System.Text.UTF8Encoding]::new($false); [Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false) } catch {}\r\n")
		boot.WriteString("$OutputEncoding = [System.Text.UTF8Encoding]::new($false)\r\n")
		boot.WriteString("try { $PSNativeCommandArgumentPassing = 'Windows' } catch {}\r\n")
		if runtime.GOOS == "windows" {
			boot.WriteString("function global:Start-Process { [CmdletBinding()] param([Parameter(Position=0,Mandatory=$true)][Alias('PSPath','Path')][string]$FilePath, [Parameter(Position=1)][Alias('Args')][string[]]$ArgumentList, [string]$WorkingDirectory, [Alias('nnw')][switch]$NoNewWindow, [switch]$Wait, [switch]$PassThru, [Alias('Lup')][switch]$LoadUserProfile, [switch]$UseNewEnvironment, [System.Diagnostics.ProcessWindowStyle]$WindowStyle, [string]$Verb, [Alias('RunAs')][pscredential]$Credential, [Alias('RSI')][string]$RedirectStandardInput, [Alias('RSO')][string]$RedirectStandardOutput, [Alias('RSE')][string]$RedirectStandardError, [hashtable]$Environment); if (-not $NoNewWindow) { $PSBoundParameters['WindowStyle'] = [System.Diagnostics.ProcessWindowStyle]::Hidden }; Microsoft.PowerShell.Management\\Start-Process @PSBoundParameters }\r\n")
		}
		if strict {
			boot.WriteString("Set-StrictMode -Version Latest\r\n")
			boot.WriteString("$ErrorActionPreference = 'Stop'\r\n")
		}
		escUser := strings.ReplaceAll(userPath, "'", "''")
		boot.WriteString(fmt.Sprintf("$global:LASTEXITCODE = 0\r\n& '%s'\r\nif ($null -ne $LASTEXITCODE -and $LASTEXITCODE -ne 0) { exit $LASTEXITCODE }\r\n", escUser))

		bootPath, err := writeExclusiveTempScript("localmcp-ps-boot", ".ps1", append([]byte{0xEF, 0xBB, 0xBF}, []byte(boot.String())...))
		if err != nil {
			_ = os.Remove(userPath)
			return PreparedShellCommand{}, err
		}
		cleanup := func() {
			_ = os.Remove(bootPath)
			_ = os.Remove(userPath)
		}
		if runtime.GOOS == "windows" {
			argv := []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-File", bootPath}
			bypass := []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-ExecutionPolicy", "Bypass", "-File", bootPath}
			return PreparedShellCommand{Executable: choice.Executable, Argv: argv, BypassArgv: bypass, Cleanup: cleanup}, nil
		}
		argv := []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-File", bootPath}
		return PreparedShellCommand{Executable: choice.Executable, Argv: argv, Cleanup: cleanup}, nil

	case "cmd":
		body := "@echo off\r\nchcp 65001 >nul\r\n" + strings.ReplaceAll(strings.ReplaceAll(script, "\r\n", "\n"), "\n", "\r\n") + "\r\n"
		tmpPath, err := writeExclusiveTempScript("localmcp-cmd", ".cmd", []byte(body))
		if err != nil {
			return PreparedShellCommand{}, err
		}
		return PreparedShellCommand{
			Executable: choice.Executable,
			Argv:       []string{"/d", "/c", tmpPath},
			Cleanup:    func() { _ = os.Remove(tmpPath) },
		}, nil

	case "gitbash", "bash", "zsh", "sh":
		var body strings.Builder
		if strict {
			if choice.Name == "sh" {
				body.WriteString("set -eu\n")
			} else {
				body.WriteString("set -euo pipefail\n")
			}
		}
		body.WriteString(strings.ReplaceAll(script, "\r\n", "\n"))
		body.WriteString("\n")
		tmpPath, err := writeExclusiveTempScript("localmcp-sh", ".sh", []byte(body.String()))
		if err != nil {
			return PreparedShellCommand{}, err
		}
		return PreparedShellCommand{
			Executable: choice.Executable,
			Argv:       []string{tmpPath},
			Cleanup:    func() { _ = os.Remove(tmpPath) },
		}, nil

	case "applescript":
		tmpPath, err := writeExclusiveTempScript("localmcp-as", ".applescript", []byte(script))
		if err != nil {
			return PreparedShellCommand{}, err
		}
		return PreparedShellCommand{
			Executable: "osascript",
			Argv:       []string{tmpPath},
			Cleanup:    func() { _ = os.Remove(tmpPath) },
		}, nil

	default:
		return PreparedShellCommand{
			Executable: choice.Executable,
			Argv:       []string{"-c", script},
			Cleanup:    func() {},
		}, nil
	}
}
