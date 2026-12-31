package core

import (
	"bufio"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/x500x/local-mcp-go/internal/i18n"
	"github.com/x500x/local-mcp-go/internal/steady"
)

// Version is the Go LocalMCP version (synced with upstream local-mcp v0.3.3-beta.5 @ 57b6c1f).
const Version = "0.2.53-go"

var (
	privatePathSegmentRe = regexp.MustCompile(`(?i)^(?:\.env(?:\..*)?|\.mcp-(?:audit|artifacts|logs))$`)
	stripEnvKeyRe        = regexp.MustCompile(`(?i)^(SECRET_KEY|LOCAL_CONTROL_PIN|SKYDIVE_API_KEY|MCP_GUIDE_FILE|DOTENV_CONFIG_PATH|ELECTRON_RUN_AS_NODE|NODE_CHANNEL_FD|NODE_CHANNEL_SERIALIZATION_MODE)$`)
	defaultModelEnvRe    = regexp.MustCompile(`^(?:(?:LOCALMCP_)?DEFAULT_AGENT_(?:MODELS|EFFORTS)|(?:LOCALMCP_)?[A-Z0-9_]+_DEFAULT_(?:MODEL|EFFORT))$`)
)

var defaultSafeExecutables = []string{
	"pwd", "ls", "find", "cat", "head", "tail", "wc", "du", "df", "ps",
	"whoami", "hostname", "git", "git.exe", "node", "node.exe",
	"npm", "npm.cmd", "npx", "npx.cmd", "python", "python.exe",
	"python3", "python3.exe", "go", "go.exe", "rg", "rg.exe",
	"sed", "where", "where.exe", "ipconfig", "tasklist",
}

// Capabilities exposes enabled permission flags.
type Capabilities struct {
	Writes                bool `json:"writes"`
	Shell                 bool `json:"shell"`
	UnsafeShell           bool `json:"unsafeShell"`
	Screenshot            bool `json:"screenshot"`
	Open                  bool `json:"open"`
	AppleScript           bool `json:"appleScript"`
	Gui                   bool `json:"gui"`
	Agents                bool `json:"agents"`
	PowerShell            bool `json:"powerShell"`
	ReadToolsRequireAuth  bool `json:"readToolsRequireAuth"`
	OAuth                 bool `json:"oauth"`
	PinFallbackForControl bool `json:"pinFallbackForControl"`
}

// ConfigState holds the live runtime configuration.
type ConfigState struct {
	Cwd                     string
	Platform                string
	InstanceID              string
	DeviceID                string
	DeviceName              string
	Version                 string
	StartedAt               time.Time
	EnvFilePath             string
	ArtifactDir             string
	AuditDir                string
	GuideFilePath           string
	Port                    int
	ConnectionMode          string
	LocalHTTPS              bool
	LocalTLSCert            string
	LocalTLSKey             string
	LocalTLSHosts           []string
	PrimarySkillDir         string
	EnabledSkills           []string
	DisabledSkills          []string
	PinnedSkills            []string
	DisabledSessionEngines  []string
	Host                    string
	McpPath                 string
	SecretKey               string
	PublicMcpURL            string
	CustomIconPath          string
	TunnelMode              string
	TunnelProxyMode         string
	FrpProxyType            string
	QuickTunnel             bool
	AutoOpenBrowser         bool
	HideWindow              bool
	HideTaskWindows         bool
	DebugMode               bool
	CFTunnelToken           string
	CFTunnelHostname        string
	FRPServerAddr           string
	FRPServerPort           int
	FRPAuthToken            string
	FRPCustomDomain         string
	TSAuthKey               string
	TSHostname              string
	P2PPort                 int
	P2PSignalURL            string
	P2PSTUNServers          string
	P2PUPnP                 bool
	P2PExternalHost         string
	P2PExternalPort         int
	ServerName              string
	UILanguage              string
	DefaultShell            string
	GuideSourceMode         string
	GuideSourceFile         string
	AllowedRoots            []string
	AllowWrites             bool
	AllowShell              bool
	AllowUnsafeShell        bool
	AllowScreenshot         bool
	AllowOpen               bool
	AllowAppleScript        bool
	AllowGui                bool
	AllowAgents             bool
	RelaxToolAnnotations    bool
	GeminiAutoReconnect     bool
	GeminiCheckpointRelay   bool
	SensitivePathGuard      bool
	SkydiveBaseURL          string
	SkydiveAPIKey           string
	SkydiveAccount          string
	SkydiveModel            string
	SkydiveTranscribeModel  string
	SkydiveMode             string
	SkydiveSpeed            string
	SkydiveDisplay          int
	SkydiveVoice            bool
	SkydiveVoiceSpeak       bool
	SkydiveVoiceTranscribe  bool
	SkydiveVoiceLock        bool
	SkydiveVoiceThreshold   float64
	SkydiveSystemAudioGuard bool
	SkydiveRemember         bool
	SkydiveHideWindows      bool
	SkydiveHUD              bool
	SkydiveInstructions     string
	ControlPin              string
	RequireOAuthApprovalPin bool
	OAuthTokenTTLSeconds    int
	MaxCommandOutputChars   int
	MaxReadBytes            int
	MaxDirectoryEntries     int
	CommandTimeoutMs        int
	SafeExecutables         map[string]struct{}
	DefaultModelEnv         map[string]string
	ConfigGeneration        int
	LastReloadError         string
}

// SecretRotationEvent is fired when SECRET_KEY or LOCAL_CONTROL_PIN changes on reload.
type SecretRotationEvent struct {
	PrevSecret string
	NextSecret string
	PrevPin    string
	NextPin    string
}

// RuntimeConfig manages live configuration and path authorization.
type RuntimeConfig struct {
	mu                sync.RWMutex
	baseEnv           map[string]string
	overrides         map[string]string
	envValues         map[string]string
	envPublicMcpURL   string
	state             ConfigState
	lastEnvMtime      time.Time
	lastEnvSize       int64
	lastReloadCheckAt time.Time
	secretListeners   []func(SecretRotationEvent)
	reloadListeners   []func(ConfigState)
}

// IsPrivateRuntimeSegment reports whether a single file or directory name is a private LocalMCP runtime path.
func IsPrivateRuntimeSegment(name string) bool {
	seg := name
	if runtime.GOOS == "windows" {
		if idx := strings.IndexByte(seg, ':'); idx >= 0 {
			seg = seg[:idx]
		}
		seg = strings.TrimRight(seg, ". ")
	}
	return privatePathSegmentRe.MatchString(seg)
}

// TruncateUTF8Bytes truncates s to at most maxBytes without splitting a multi-byte UTF-8 rune.
func TruncateUTF8Bytes(s string, maxBytes int) (string, bool) {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s, false
	}
	cut := maxBytes
	for cut > 0 && cut > maxBytes-4 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	if cut == 0 && !utf8.RuneStart(s[0]) {
		cut = maxBytes
	}
	return s[:cut], true
}

// TrimUTF8TailBytes keeps at most the trailing maxBytes of s, advancing past any partial leading UTF-8 rune.
func TrimUTF8TailBytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

// PlatformLabel returns a human-readable OS label.
func PlatformLabel(goos string) string {
	switch goos {
	case "darwin":
		return "macOS"
	case "windows", "win32":
		return "Windows"
	case "android":
		return "Android"
	case "linux":
		return "Linux"
	default:
		return goos
	}
}

// NodePlatform maps Go GOOS to Node.js process.platform naming for UI/API compatibility.
func NodePlatform(goos string) string {
	if goos == "windows" {
		return "win32"
	}
	return goos
}

// StripWindowsVerbatimPrefix strips Windows verbatim path prefixes (`\\?\`, `\\?\UNC\`,
// `//?/`, `//?/UNC/`) so legitimate paths are not misclassified as outside LOCAL_CONTROL_ROOTS.
func StripWindowsVerbatimPrefix(inputPath string) string {
	s := inputPath
	if s == "" {
		return s
	}
	lower := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lower, `\\?\unc\`):
		return `\\` + s[8:]
	case strings.HasPrefix(lower, `//?/unc/`):
		return `//` + s[8:]
	case strings.HasPrefix(s, `\\?\`):
		return s[4:]
	case strings.HasPrefix(s, `//?/`):
		return s[4:]
	default:
		return s
	}
}

var sensitivePathDirNames = map[string]struct{}{
	".ssh": {}, ".gnupg": {}, ".aws": {}, ".kube": {}, ".azure": {},
	".password-store": {}, ".1password": {},
}

var sensitivePathFileNames = map[string]struct{}{
	".npmrc": {}, ".pypirc": {}, ".netrc": {}, "_netrc": {},
	".git-credentials": {}, "id_rsa": {}, "id_ed25519": {}, "id_ecdsa": {}, "id_dsa": {},
	"credentials.json": {}, "master.key": {}, "oauth-grants.json": {},
}

var sensitiveSubpathFragments = []string{
	"/.docker/config.json",
	"/appdata/roaming/microsoft/credentials",
	"/appdata/local/microsoft/credentials",
	"/appdata/roaming/microsoft/vault",
	"/appdata/roaming/microsoft/protect",
	"/appdata/local/google/chrome/user data",
	"/appdata/local/microsoft/edge/user data",
	"/appdata/local/bravesoftware/brave-browser/user data",
	"/library/keychains",
	"/library/application support/google/chrome",
	"/library/application support/microsoft edge",
	"/etc/shadow",
	"/etc/gshadow",
	"/etc/sudoers",
}

// IsSensitivePath reports whether p points to a well-known credential, key, or
// browser secret directory/file guarded by SENSITIVE_PATH_GUARD.
func IsSensitivePath(p string) bool {
	cleaned := StripWindowsVerbatimPrefix(strings.TrimSpace(p))
	if cleaned == "" {
		return false
	}
	norm := strings.ToLower(strings.ReplaceAll(filepath.Clean(cleaned), `\`, "/"))
	for _, frag := range sensitiveSubpathFragments {
		if strings.Contains(norm, frag) && (strings.HasSuffix(norm, frag) || strings.Contains(norm, frag+"/")) {
			return true
		}
	}
	parts := strings.Split(norm, "/")
	for i, seg := range parts {
		if seg == "" {
			continue
		}
		if _, ok := sensitivePathDirNames[seg]; ok {
			return true
		}
		if i == len(parts)-1 {
			if _, ok := sensitivePathFileNames[seg]; ok {
				return true
			}
			if strings.HasPrefix(seg, ".env") && (seg == ".env" || strings.HasPrefix(seg, ".env.")) {
				return true
			}
		}
	}
	return false
}

// ExpandHome expands leading ~ or ~/ / ~\ to the user's home directory and strips Windows verbatim prefixes.
func ExpandHome(inputPath string) string {
	inputPath = StripWindowsVerbatimPrefix(inputPath)
	if inputPath == "" {
		return inputPath
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return inputPath
	}
	if inputPath == "~" {
		return home
	}
	if strings.HasPrefix(inputPath, "~/") || strings.HasPrefix(inputPath, `~\`) {
		return filepath.Join(home, inputPath[2:])
	}
	return inputPath
}

var silentCLIEnvDefaults = [][2]string{
	{"AGY_CLI_DISABLE_AUTO_UPDATE", "true"},
	{"NO_UPDATE_NOTIFIER", "1"},
	{"DOUBAO_CLI_NO_UPDATE_CHECK", "1"},
}

// ChildEnvironment returns a sanitized environment slice for child processes.
func ChildEnvironment() []string {
	return sanitizeEnvSlice(os.Environ())
}

// BuildSilentCLIEnv returns a sanitized environment slice for background CLI
// probes and agent invocations with auto-updater / update-notifier flags
// defaulted off unless explicitly set by the caller.
func BuildSilentCLIEnv(baseEnv []string) []string {
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	out := sanitizeEnvSlice(baseEnv)
	present := make(map[string]bool, len(silentCLIEnvDefaults))
	for _, entry := range out {
		idx := strings.IndexByte(entry, '=')
		if idx <= 0 {
			continue
		}
		k := strings.ToUpper(entry[:idx])
		v := entry[idx+1:]
		if v != "" {
			present[k] = true
		}
	}
	for _, kv := range silentCLIEnvDefaults {
		if !present[strings.ToUpper(kv[0])] {
			out = append(out, kv[0]+"="+kv[1])
		}
	}
	return out
}

func sanitizeEnvSlice(raw []string) []string {
	out := make([]string, 0, len(raw))
	for _, entry := range raw {
		idx := strings.IndexByte(entry, '=')
		if idx <= 0 {
			continue
		}
		key := entry[:idx]
		if stripEnvKeyRe.MatchString(key) {
			continue
		}
		out = append(out, entry)
	}
	return out
}

// ParseEnvFlag parses boolean-like environment flags (1/true/yes/on vs 0/false/no/off).
func ParseEnvFlag(value string, defaultValue bool) bool {
	v := strings.ToLower(strings.TrimSpace(value))
	if v == "" {
		return defaultValue
	}
	return v == "1" || v == "true" || v == "yes" || v == "on"
}

// NormalizeTunnelProxyMode normalizes TUNNEL_PROXY_MODE into "auto", "proxy", or "direct".
func NormalizeTunnelProxyMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "proxy", "include", "prefer_proxy":
		return "proxy"
	case "direct", "exclude", "bypass":
		return "direct"
	default:
		return "auto"
	}
}

// IsQuickTunnelMode checks if tunnelMode is an ephemeral quick-tunnel provider.
func IsQuickTunnelMode(rawMode string) bool {
	switch strings.ToLower(strings.TrimSpace(rawMode)) {
	case "cloudflare", "cloudflare_quick", "tunnl_gg", "localhost_run":
		return true
	default:
		return false
	}
}

func decodeDotEnvBytes(raw []byte) string {
	if len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF {
		return string(raw[3:])
	}
	if len(raw) >= 2 && ((raw[0] == 0xFF && raw[1] == 0xFE) || (raw[0] == 0xFE && raw[1] == 0xFF)) {
		bigEndian := raw[0] == 0xFE && raw[1] == 0xFF
		body := raw[2:]
		n := len(body) / 2
		u16 := make([]uint16, n)
		for i := 0; i < n; i++ {
			if bigEndian {
				u16[i] = binary.BigEndian.Uint16(body[i*2 : i*2+2])
			} else {
				u16[i] = binary.LittleEndian.Uint16(body[i*2 : i*2+2])
			}
		}
		return string(utf16.Decode(u16))
	}
	return string(raw)
}

func parseDotEnvValue(rawVal string) string {
	val := strings.TrimSpace(rawVal)
	if val == "" {
		return ""
	}
	if val[0] == '"' {
		var ub strings.Builder
		ub.Grow(len(val))
		for i := 1; i < len(val); i++ {
			if val[i] == '\\' && i+1 < len(val) {
				i++
				switch val[i] {
				case 'n':
					ub.WriteByte('\n')
				case 'r':
					ub.WriteByte('\r')
				case 't':
					ub.WriteByte('\t')
				case '"':
					ub.WriteByte('"')
				case '\\':
					ub.WriteByte('\\')
				default:
					ub.WriteByte('\\')
					ub.WriteByte(val[i])
				}
				continue
			}
			if val[i] == '"' {
				rest := strings.TrimSpace(val[i+1:])
				if rest == "" || strings.HasPrefix(rest, "#") {
					return ub.String()
				}
				break
			}
			ub.WriteByte(val[i])
		}
	} else if val[0] == '\'' {
		if end := strings.IndexByte(val[1:], '\''); end >= 0 {
			rest := strings.TrimSpace(val[end+2:])
			if rest == "" || strings.HasPrefix(rest, "#") {
				return val[1 : end+1]
			}
		}
	}
	// Strip inline comments preceded by whitespace in unquoted values (preserve `#` inside tokens/URLs).
	for i := 1; i < len(val); i++ {
		if val[i] == '#' && (val[i-1] == ' ' || val[i-1] == '\t') {
			return strings.TrimSpace(val[:i])
		}
	}
	return val
}

// ParseDotEnv parses a .env file into a key-value map.
// Handles UTF-8/UTF-16 BOMs, export prefixes, quoted escapes, inline comments,
// and transient Windows file-replace locks.
func ParseDotEnv(path string) (map[string]string, error) {
	raw, err := steady.ReadFile(path)
	if err != nil {
		return nil, err
	}
	res := make(map[string]string)
	scanner := bufio.NewScanner(strings.NewReader(decodeDotEnvBytes(raw)))
	scanner.Buffer(make([]byte, 0, 4*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(scanner.Text(), "\uFEFF"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") || strings.HasPrefix(line, "export\t") {
			line = strings.TrimSpace(line[len("export"):])
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		key := strings.TrimSpace(strings.TrimPrefix(line[:eq], "\uFEFF"))
		if key == "" {
			continue
		}
		res[key] = parseDotEnvValue(line[eq+1:])
	}
	return res, scanner.Err()
}

var (
	strictLocalMCPEnvKeys = map[string]struct{}{
		"SECRET_KEY":                      {},
		"LOCAL_CONTROL_ROOTS":             {},
		"ALLOW_WRITES":                    {},
		"ALLOW_SHELL":                     {},
		"ALLOW_UNSAFE_SHELL":              {},
		"ALLOW_SCREENSHOT":                {},
		"ALLOW_OPEN":                      {},
		"ALLOW_APPLESCRIPT":               {},
		"ALLOW_GUI":                       {},
		"ALLOW_AGENTS":                    {},
		"CONNECTION_MODE":                 {},
		"TUNNEL_MODE":                     {},
		"TUNNEL_PROXY_MODE":               {},
		"MCP_SERVER_NAME":                 {},
		"MCP_PATH":                        {},
		"PUBLIC_MCP_URL":                  {},
		"AUTO_OPEN_BROWSER":               {},
		"HIDE_WINDOW":                     {},
		"HIDE_TASK_WINDOWS":               {},
		"LOCAL_MCP_DEBUG":                 {},
		"LOCAL_HTTPS":                     {},
		"LOCAL_TLS_CERT":                  {},
		"LOCAL_TLS_KEY":                   {},
		"LOCAL_TLS_HOSTS":                 {},
		"CF_TUNNEL_TOKEN":                 {},
		"CF_TUNNEL_HOSTNAME":              {},
		"FRP_SERVER_ADDR":                 {},
		"FRP_SERVER_PORT":                 {},
		"FRP_AUTH_TOKEN":                  {},
		"FRP_CUSTOM_DOMAIN":               {},
		"FRP_PROXY_TYPE":                  {},
		"TS_AUTHKEY":                      {},
		"TS_HOSTNAME":                     {},
		"P2P_PORT":                        {},
		"P2P_SIGNAL_URL":                  {},
		"P2P_STUN_SERVERS":                {},
		"P2P_UPNP":                        {},
		"P2P_EXTERNAL_HOST":               {},
		"P2P_EXTERNAL_PORT":               {},
		"LOCAL_CONTROL_PIN":               {},
		"UI_LANGUAGE":                     {},
		"LOCALMCP_UI_LANGUAGE":            {},
		"GEMINI_AUTO_RECONNECT":           {},
		"GEMINI_CHECKPOINT_RELAY":         {},
		"SENSITIVE_PATH_GUARD":            {},
		"SKYDIVE_BASE_URL":                {},
		"SKYDIVE_API_KEY":                 {},
		"SKYDIVE_ACCOUNT":                 {},
		"SKYDIVE_HIDE_WINDOWS":            {},
		"SKYDIVE_HUD":                     {},
		"SKYDIVE_VOICE":                   {},
		"SKYDIVE_VOICE_SPEAK":             {},
		"SKYDIVE_VOICE_TRANSCRIBE":        {},
		"SKYDIVE_VOICE_LOCK":              {},
		"SKYDIVE_VOICE_THRESHOLD":         {},
		"SKYDIVE_SYSTEM_AUDIO_GUARD":      {},
		"SKYDIVE_TRANSCRIBE_MODEL":        {},
		"SKYDIVE_MODEL":                   {},
		"SKYDIVE_MODE":                    {},
		"SKYDIVE_SPEED":                   {},
		"SKYDIVE_DISPLAY":                 {},
		"SKYDIVE_MEMORY":                  {},
		"SKYDIVE_INSTRUCTIONS":            {},
		"LOCALMCP_INSTANCE_ID":            {},
		"LOCALMCP_RUNTIME_DIR":            {},
		"LOCALMCP_RELAX_TOOL_ANNOTATIONS": {},
		"ENABLED_SKILLS":                  {},
		"DISABLED_SKILLS":                 {},
		"PINNED_SKILLS":                   {},
		"PRIMARY_SKILL_DIR":               {},
		"LOCAL_MCP_CUSTOM_ICON":           {},
		"DEFAULT_SHELL":                   {},
		"GUIDE_SOURCE_MODE":               {},
		"GUIDE_SOURCE_FILE":               {},
		"MCP_GUIDE_FILE":                  {},
		"OAUTH_REQUIRE_APPROVAL_PIN":      {},
		"OAUTH_TOKEN_TTL_SECONDS":         {},
		"SAFE_EXECUTABLES":                {},
		"DISABLED_SESSION_ENGINES":        {},
		"LOCALMCP_NO_OPEN":                {},
		"LOCALMCP_DEVICE_NAME":            {},
		"LOCALMCP_GITHUB_MIRROR":          {},
		"LOCAL_MCP_GITHUB_MIRROR":         {},
		"LOCALMCP_DOWNLOAD_CONCURRENCY":   {},
		"LOCALMCP_UPDATE_REPO":            {},
		"LOCALMCP_UPDATE_API_BASE":        {},
		"LOCAL_MCP_CF_PROTOCOL":           {},
		"LOCAL_MCP_TUNNEL_SYSTEM_PROXY":   {},
		"LOCAL_MCP_CUA_RESTORE_FOCUS":     {},
		"LOCALMCP_LINUX_DESKTOP":          {},
		"LOCALMCP_HYPRLAND_TOOLS":         {},
		"LOCALMCP_DNS_SERVERS":            {},
		"MIMOCODE_BIN_PATH":               {},
		"MAX_COMMAND_OUTPUT_CHARS":        {},
		"MAX_READ_BYTES":                  {},
		"MAX_DIRECTORY_ENTRIES":           {},
		"COMMAND_TIMEOUT_MS":              {},
		"REDACT":                          {},
		"REDACT_SHAPE":                    {},
		"REDACT_PERSONAL":                 {},
		"REDACT_WORDS":                    {},
		"REDACT_WORDS_ANY_CASE":           {},
		"REDACT_WORDS_WHOLE":              {},
		"REDACT_ALLOW":                    {},
		"REDACT_IMAGES_OFF":               {},
		"REDACT_IMAGES_STRICT":            {},
	}
	broadLocalMCPEnvKeys = map[string]struct{}{
		"PORT":       {},
		"HOST":       {},
		"DEBUG_MODE": {},
	}
)

// IsLocalMCPEnvFile reports whether path is an existing .env file containing LocalMCP configuration keys.
// When strict is true, generic keys like PORT/HOST alone do not match (preventing hijacking of unrelated project .env files).
func IsLocalMCPEnvFile(path string, strict bool) bool {
	parsed, err := ParseDotEnv(path)
	if err != nil {
		return false
	}
	for k := range parsed {
		if _, ok := strictLocalMCPEnvKeys[k]; ok {
			return true
		}
		if defaultModelEnvRe.MatchString(k) {
			return true
		}
		if !strict {
			if _, ok := broadLocalMCPEnvKeys[k]; ok {
				return true
			}
		}
	}
	return false
}

// WriteDotEnv atomically writes key-value pairs to a .env file.
func WriteDotEnv(path string, values map[string]string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	cleaned := make(map[string]string, len(values))
	for k, v := range values {
		ck := strings.TrimSpace(strings.TrimPrefix(k, "\uFEFF"))
		if ck == "" {
			continue
		}
		cleaned[ck] = v
	}
	keys := make([]string, 0, len(cleaned))
	for k := range cleaned {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	for _, k := range keys {
		v := cleaned[k]
		if strings.ContainsAny(v, " \t\r\n#\"'") {
			escaped := strings.ReplaceAll(v, `\`, `\\`)
			escaped = strings.ReplaceAll(escaped, `"`, `\"`)
			escaped = strings.ReplaceAll(escaped, "\r", `\r`)
			escaped = strings.ReplaceAll(escaped, "\n", `\n`)
			escaped = strings.ReplaceAll(escaped, "\t", `\t`)
			sb.WriteString(fmt.Sprintf("%s=\"%s\"\n", k, escaped))
		} else {
			sb.WriteString(fmt.Sprintf("%s=%s\n", k, v))
		}
	}
	data := []byte(sb.String())
	if err := steady.WriteFile(path, data, 0o600); err != nil {
		// Fallback for single-file bind mounts where creating a sibling temp file is forbidden.
		if werr := os.WriteFile(path, data, 0o600); werr != nil {
			return err
		}
	}
	return nil
}

func resolveServerName(rawValue, goos, deviceName string) string {
	custom := strings.TrimSpace(rawValue)
	if custom != "" {
		custom, _ = TruncateUTF8Bytes(custom, 80)
		return custom
	}
	if name := strings.TrimSpace(deviceName); name != "" {
		return fmt.Sprintf("LocalMCP (%s)", name)
	}
	return fmt.Sprintf("LocalMCP (%s)", PlatformLabel(goos))
}

// DetectLocalDrives returns all existing local drive roots on Windows (e.g. C:\, D:\)
// or ["/"] on Unix-like systems.
func DetectLocalDrives() []string {
	if runtime.GOOS == "windows" {
		drives := make([]string, 0, 8)
		for ch := 'A'; ch <= 'Z'; ch++ {
			root := fmt.Sprintf("%c:\\", ch)
			if _, err := os.Stat(root); err == nil {
				drives = append(drives, root)
			}
		}
		return drives
	}
	return []string{"/"}
}

// NormalizeRoots cleans, resolves to absolute paths, and deduplicates a list of root paths.
func NormalizeRoots(cwd string, raw []string) []string {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		// On Windows, normalize bare drive letter like "E:" to "E:\"
		if runtime.GOOS == "windows" && len(p) == 2 && p[1] == ':' &&
			((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) {
			p = strings.ToUpper(p[:1]) + `:\`
		}
		expanded := ExpandHome(p)
		if !filepath.IsAbs(expanded) {
			expanded = filepath.Join(cwd, expanded)
		}
		abs, err := filepath.Abs(expanded)
		if err != nil {
			continue
		}
		key := abs
		if runtime.GOOS == "windows" {
			key = strings.ToLower(abs)
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, abs)
	}
	return out
}

func parseRoots(cwd, rawValue string, configured bool) []string {
	if !configured {
		drives := DetectLocalDrives()
		if len(drives) > 0 {
			return drives
		}
		return []string{cwd}
	}
	if strings.TrimSpace(rawValue) == "" {
		return []string{}
	}
	return NormalizeRoots(cwd, strings.Split(rawValue, string(os.PathListSeparator)))
}

func parseCSV(raw string, lower bool, maxItems int) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if lower {
			p = strings.ToLower(p)
		}
		out = append(out, p)
		if maxItems > 0 && len(out) >= maxItems {
			break
		}
	}
	return out
}

func parseSafeExecutables(raw string) map[string]struct{} {
	list := defaultSafeExecutables
	if strings.TrimSpace(raw) != "" {
		list = parseCSV(raw, false, 0)
	}
	m := make(map[string]struct{}, len(list))
	for _, item := range list {
		m[item] = struct{}{}
		if runtime.GOOS == "windows" {
			m[strings.ToLower(item)] = struct{}{}
		}
	}
	return m
}

func parseIntEnv(raw string, fallback int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && v > 0 {
		return v
	}
	return fallback
}

func normalizeSkydiveVoiceThreshold(raw string) float64 {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0.78
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v <= 0 {
		return 0.78
	}
	if v < 0.50 {
		return 0.50
	}
	if v > 0.95 {
		return 0.95
	}
	return float64(int(v*100+0.5)) / 100
}

// NewRuntimeConfig initializes RuntimeConfig from cwd and environment/.env.
func NewRuntimeConfig(cwd string) *RuntimeConfig {
	return NewRuntimeConfigWithOverrides(cwd, nil)
}

// NewRuntimeConfigWithOverrides initializes RuntimeConfig with explicit CLI flag overrides
// that take precedence over .env and OS environment variables until modified via PersistToEnv.
// Precedence matches Reload: CLI overrides > .env file > OS environment > defaults.
func NewRuntimeConfigWithOverrides(cwd string, overrides map[string]string) *RuntimeConfig {
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if cwd != "" {
		if absCwd, err := filepath.Abs(cwd); err == nil {
			cwd = absCwd
		}
	}
	baseEnv := make(map[string]string)
	for _, kv := range os.Environ() {
		if idx := strings.IndexByte(kv, '='); idx > 0 {
			baseEnv[kv[:idx]] = kv[idx+1:]
		}
	}
	var ovCopy map[string]string
	if len(overrides) > 0 {
		ovCopy = make(map[string]string, len(overrides))
		for k, v := range overrides {
			ovCopy[k] = v
		}
	}

	envFilePath := filepath.Join(cwd, ".env")
	customDotEnv := strings.TrimSpace(ovCopy["DOTENV_CONFIG_PATH"])
	if customDotEnv == "" {
		customDotEnv = strings.TrimSpace(baseEnv["DOTENV_CONFIG_PATH"])
	}
	if customDotEnv != "" {
		customDotEnv = ExpandHome(customDotEnv)
		if filepath.IsAbs(customDotEnv) {
			envFilePath = filepath.Clean(customDotEnv)
		} else {
			envFilePath = filepath.Clean(filepath.Join(cwd, customDotEnv))
		}
	}

	merged := make(map[string]string, len(baseEnv)+32)
	for k, v := range baseEnv {
		merged[k] = v
	}
	var initReloadErr string
	if parsed, err := ParseDotEnv(envFilePath); err == nil {
		for k, v := range parsed {
			merged[k] = v
		}
	} else if !os.IsNotExist(err) {
		initReloadErr = err.Error()
	}
	for k, v := range ovCopy {
		merged[k] = v
	}

	runtimeDir := strings.TrimSpace(merged["LOCALMCP_RUNTIME_DIR"])
	if runtimeDir == "" {
		runtimeDir = cwd
	} else {
		runtimeDir = ExpandHome(runtimeDir)
		if !filepath.IsAbs(runtimeDir) {
			runtimeDir = filepath.Join(cwd, runtimeDir)
		}
		runtimeDir = filepath.Clean(runtimeDir)
	}
	artifactDir := filepath.Join(runtimeDir, ".mcp-artifacts")
	auditDir := filepath.Join(runtimeDir, ".mcp-audit")
	guideFilePath := ExpandHome(strings.TrimSpace(merged["MCP_GUIDE_FILE"]))
	if guideFilePath == "" {
		guideFilePath = filepath.Join(cwd, "GUIDE.md")
	}

	secretKey := strings.TrimSpace(merged["SECRET_KEY"])
	if secretKey == "" {
		keyFile := filepath.Join(artifactDir, "secret-key.txt")
		if b, err := os.ReadFile(keyFile); err == nil && strings.TrimSpace(string(b)) != "" {
			secretKey = strings.TrimSpace(string(b))
		} else {
			buf := make([]byte, 24)
			_, _ = rand.Read(buf)
			secretKey = hex.EncodeToString(buf)
			_ = os.MkdirAll(artifactDir, 0o700)
			_ = os.WriteFile(keyFile, []byte(secretKey), 0o600)
		}
	}

	runtimeOS := DetectRuntimeOS(merged)
	deviceName := ResolveDeviceName(merged, runtimeOS)
	instanceID := SanitizeProfileSlug(merged["LOCALMCP_INSTANCE_ID"])
	ident := ResolveOrCreateDeviceIDWithEnv(artifactDir, runtimeOS, instanceID, merged)
	connMode := "tunnel"
	if strings.EqualFold(strings.TrimSpace(merged["CONNECTION_MODE"]), "local") {
		connMode = "local"
	}
	host := strings.TrimSpace(merged["HOST"])
	if host == "" || connMode == "local" {
		host = "127.0.0.1"
	}
	mcpPath := strings.TrimSpace(merged["MCP_PATH"])
	if mcpPath == "" {
		mcpPath = "/mcp"
	}
	allowApple := ParseEnvFlag(merged["ALLOW_APPLESCRIPT"], runtime.GOOS == "darwin")
	allowAgents := ParseEnvFlag(merged["ALLOW_AGENTS"], true)
	geminiAutoReconnect := ParseEnvFlag(merged["GEMINI_AUTO_RECONNECT"], true)
	geminiCheckpointRelay := ParseEnvFlag(merged["GEMINI_CHECKPOINT_RELAY"], true)
	sensitiveGuard := ParseEnvFlag(merged["SENSITIVE_PATH_GUARD"], true)
	tunnelMode := strings.ToLower(strings.TrimSpace(merged["TUNNEL_MODE"]))
	frpProxyType := strings.ToLower(strings.TrimSpace(merged["FRP_PROXY_TYPE"]))
	if frpProxyType == "" {
		frpProxyType = "http"
	}
	uiLangRaw := merged["UI_LANGUAGE"]
	if strings.TrimSpace(uiLangRaw) == "" {
		uiLangRaw = merged["LOCALMCP_UI_LANGUAGE"]
	}
	uiLang := i18n.NormalizeSetting(uiLangRaw)
	if uiLang == "" {
		uiLang = "auto"
	}
	i18n.SetDefault(uiLang)

	defaultModelEnv := make(map[string]string)
	for k, v := range merged {
		if defaultModelEnvRe.MatchString(k) && strings.TrimSpace(v) != "" {
			defaultModelEnv[k] = strings.TrimSpace(v)
		}
	}

	rootsRaw, rootsConfigured := merged["LOCAL_CONTROL_ROOTS"]
	autoOpenBrowser := ParseEnvFlag(merged["AUTO_OPEN_BROWSER"], true)
	if ParseEnvFlag(merged["LOCALMCP_NO_OPEN"], false) {
		autoOpenBrowser = false
	}
	hideWindow := ParseEnvFlag(merged["HIDE_WINDOW"], false)
	hideTaskWindows := ParseEnvFlag(merged["HIDE_TASK_WINDOWS"], true)
	debugMode := false
	if v, ok := merged["LOCAL_MCP_DEBUG"]; ok && strings.TrimSpace(v) != "" {
		debugMode = ParseEnvFlag(v, false)
	} else if v, ok := merged["DEBUG_MODE"]; ok && strings.TrimSpace(v) != "" {
		debugMode = ParseEnvFlag(v, false)
	}
	SetDebugMode(debugMode)

	pubURL := strings.TrimSpace(merged["PUBLIC_MCP_URL"])
	rc := &RuntimeConfig{
		baseEnv:         baseEnv,
		overrides:       ovCopy,
		envValues:       merged,
		envPublicMcpURL: pubURL,
		state: ConfigState{
			Cwd:                     cwd,
			Platform:                NodePlatform(runtimeOS),
			InstanceID:              instanceID,
			DeviceID:                ident.DeviceID,
			DeviceName:              deviceName,
			Version:                 Version,
			StartedAt:               time.Now().UTC(),
			EnvFilePath:             envFilePath,
			ArtifactDir:             artifactDir,
			AuditDir:                auditDir,
			GuideFilePath:           guideFilePath,
			Port:                    parseIntEnv(merged["PORT"], 8787),
			ConnectionMode:          connMode,
			LocalHTTPS:              ParseEnvFlag(merged["LOCAL_HTTPS"], false),
			LocalTLSCert:            ExpandHome(strings.TrimSpace(merged["LOCAL_TLS_CERT"])),
			LocalTLSKey:             ExpandHome(strings.TrimSpace(merged["LOCAL_TLS_KEY"])),
			LocalTLSHosts:           parseCSV(merged["LOCAL_TLS_HOSTS"], false, 32),
			PrimarySkillDir:         ExpandHome(merged["PRIMARY_SKILL_DIR"]),
			EnabledSkills:           parseCSV(merged["ENABLED_SKILLS"], false, 0),
			DisabledSkills:          parseCSV(merged["DISABLED_SKILLS"], false, 0),
			PinnedSkills:            parseCSV(merged["PINNED_SKILLS"], false, 10),
			DisabledSessionEngines:  parseCSV(merged["DISABLED_SESSION_ENGINES"], true, 0),
			Host:                    host,
			McpPath:                 mcpPath,
			SecretKey:               secretKey,
			PublicMcpURL:            pubURL,
			CustomIconPath:          ExpandHome(strings.TrimSpace(merged["LOCAL_MCP_CUSTOM_ICON"])),
			TunnelMode:              tunnelMode,
			TunnelProxyMode:         NormalizeTunnelProxyMode(merged["TUNNEL_PROXY_MODE"]),
			FrpProxyType:            frpProxyType,
			QuickTunnel:             connMode != "local" && IsQuickTunnelMode(tunnelMode),
			AutoOpenBrowser:         autoOpenBrowser,
			HideWindow:              hideWindow,
			HideTaskWindows:         hideTaskWindows,
			DebugMode:               debugMode,
			CFTunnelToken:           strings.TrimSpace(merged["CF_TUNNEL_TOKEN"]),
			CFTunnelHostname:        strings.TrimSpace(merged["CF_TUNNEL_HOSTNAME"]),
			FRPServerAddr:           strings.TrimSpace(merged["FRP_SERVER_ADDR"]),
			FRPServerPort:           parseIntEnv(merged["FRP_SERVER_PORT"], 7000),
			FRPAuthToken:            strings.TrimSpace(merged["FRP_AUTH_TOKEN"]),
			FRPCustomDomain:         strings.TrimSpace(merged["FRP_CUSTOM_DOMAIN"]),
			TSAuthKey:               strings.TrimSpace(merged["TS_AUTHKEY"]),
			TSHostname:              strings.TrimSpace(merged["TS_HOSTNAME"]),
			P2PPort:                 parseIntEnv(merged["P2P_PORT"], 0),
			P2PSignalURL:            strings.TrimSpace(merged["P2P_SIGNAL_URL"]),
			P2PSTUNServers:          strings.TrimSpace(merged["P2P_STUN_SERVERS"]),
			P2PUPnP:                 ParseEnvFlag(merged["P2P_UPNP"], false),
			P2PExternalHost:         strings.TrimSpace(merged["P2P_EXTERNAL_HOST"]),
			P2PExternalPort:         parseIntEnv(merged["P2P_EXTERNAL_PORT"], 0),
			ServerName:              resolveServerName(merged["MCP_SERVER_NAME"], runtimeOS, deviceName),
			UILanguage:              uiLang,
			DefaultShell:            NormalizeDefaultShell(merged["DEFAULT_SHELL"]),
			GuideSourceMode:         strings.ToLower(strings.TrimSpace(merged["GUIDE_SOURCE_MODE"])),
			GuideSourceFile:         ExpandHome(strings.TrimSpace(merged["GUIDE_SOURCE_FILE"])),
			AllowedRoots:            parseRoots(cwd, rootsRaw, rootsConfigured),
			AllowWrites:             ParseEnvFlag(merged["ALLOW_WRITES"], false),
			AllowShell:              ParseEnvFlag(merged["ALLOW_SHELL"], false),
			AllowUnsafeShell:        ParseEnvFlag(merged["ALLOW_UNSAFE_SHELL"], false),
			AllowScreenshot:         ParseEnvFlag(merged["ALLOW_SCREENSHOT"], false),
			AllowOpen:               ParseEnvFlag(merged["ALLOW_OPEN"], false),
			AllowAppleScript:        allowApple,
			AllowGui:                ParseEnvFlag(merged["ALLOW_GUI"], false),
			AllowAgents:             allowAgents,
			RelaxToolAnnotations:    ParseEnvFlag(merged["LOCALMCP_RELAX_TOOL_ANNOTATIONS"], false),
			GeminiAutoReconnect:     geminiAutoReconnect,
			GeminiCheckpointRelay:   geminiCheckpointRelay,
			SensitivePathGuard:      sensitiveGuard,
			SkydiveBaseURL:          strings.TrimSpace(merged["SKYDIVE_BASE_URL"]),
			SkydiveAPIKey:           strings.TrimSpace(merged["SKYDIVE_API_KEY"]),
			SkydiveAccount:          strings.TrimSpace(merged["SKYDIVE_ACCOUNT"]),
			SkydiveModel:            strings.TrimSpace(merged["SKYDIVE_MODEL"]),
			SkydiveTranscribeModel:  strings.TrimSpace(merged["SKYDIVE_TRANSCRIBE_MODEL"]),
			SkydiveMode:             normalizeSkydiveMode(merged["SKYDIVE_MODE"]),
			SkydiveSpeed:            normalizeSkydiveSpeed(merged["SKYDIVE_SPEED"]),
			SkydiveDisplay:          max(0, parseIntEnv(merged["SKYDIVE_DISPLAY"], 0)),
			SkydiveVoice:            ParseEnvFlag(merged["SKYDIVE_VOICE"], false),
			SkydiveVoiceSpeak:       ParseEnvFlag(merged["SKYDIVE_VOICE_SPEAK"], false),
			SkydiveVoiceTranscribe:  ParseEnvFlag(merged["SKYDIVE_VOICE_TRANSCRIBE"], false),
			SkydiveVoiceLock:        ParseEnvFlag(merged["SKYDIVE_VOICE_LOCK"], false),
			SkydiveVoiceThreshold:   normalizeSkydiveVoiceThreshold(merged["SKYDIVE_VOICE_THRESHOLD"]),
			SkydiveSystemAudioGuard: ParseEnvFlag(merged["SKYDIVE_SYSTEM_AUDIO_GUARD"], true),
			SkydiveRemember:         ParseEnvFlag(merged["SKYDIVE_MEMORY"], true),
			SkydiveHideWindows:      ParseEnvFlag(merged["SKYDIVE_HIDE_WINDOWS"], false),
			SkydiveHUD:              ParseEnvFlag(merged["SKYDIVE_HUD"], true),
			SkydiveInstructions:     strings.TrimSpace(merged["SKYDIVE_INSTRUCTIONS"]),
			ControlPin:              merged["LOCAL_CONTROL_PIN"],
			RequireOAuthApprovalPin: ParseEnvFlag(merged["OAUTH_REQUIRE_APPROVAL_PIN"], false),
			OAuthTokenTTLSeconds:    parseIntEnv(merged["OAUTH_TOKEN_TTL_SECONDS"], 2592000),
			MaxCommandOutputChars:   parseIntEnv(merged["MAX_COMMAND_OUTPUT_CHARS"], 20000),
			MaxReadBytes:            parseIntEnv(merged["MAX_READ_BYTES"], 262144),
			MaxDirectoryEntries:     parseIntEnv(merged["MAX_DIRECTORY_ENTRIES"], 500),
			CommandTimeoutMs:        parseIntEnv(merged["COMMAND_TIMEOUT_MS"], 15000),
			SafeExecutables:         parseSafeExecutables(merged["SAFE_EXECUTABLES"]),
			DefaultModelEnv:         defaultModelEnv,
			ConfigGeneration:        1,
			LastReloadError:         initReloadErr,
		},
	}
	if st, err := steady.Stat(envFilePath); err == nil {
		rc.lastEnvMtime = st.ModTime()
		rc.lastEnvSize = st.Size()
	}
	return rc
}

// Env returns an effective environment value from overrides, .env, or startup OS environment.
func (rc *RuntimeConfig) Env(key string) (string, bool) {
	if rc == nil {
		return os.LookupEnv(key)
	}
	rc.mu.RLock()
	defer rc.mu.RUnlock()
	v, ok := rc.envValues[key]
	return v, ok
}

// EnvLookup returns an effective environment value from RuntimeConfig (.env + overrides + startup env),
// falling back to live os.Getenv when absent.
func (rc *RuntimeConfig) EnvLookup(key string) string {
	if rc != nil {
		rc.mu.RLock()
		v, ok := rc.envValues[key]
		rc.mu.RUnlock()
		if ok {
			return v
		}
	}
	return os.Getenv(key)
}

// EnvSnapshot returns a shallow copy of the effective merged environment map.
func (rc *RuntimeConfig) EnvSnapshot() map[string]string {
	if rc == nil {
		return nil
	}
	rc.mu.RLock()
	defer rc.mu.RUnlock()
	cp := make(map[string]string, len(rc.envValues))
	for k, v := range rc.envValues {
		cp[k] = v
	}
	return cp
}

// OnReload registers a listener called after Reload applies updated settings from .env.
func (rc *RuntimeConfig) OnReload(fn func(ConfigState)) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.reloadListeners = append(rc.reloadListeners, fn)
}

// State returns a snapshot copy of the current ConfigState.
func (rc *RuntimeConfig) State() ConfigState {
	rc.mu.RLock()
	defer rc.mu.RUnlock()
	cp := rc.state
	cp.AllowedRoots = append([]string(nil), rc.state.AllowedRoots...)
	cp.EnabledSkills = append([]string(nil), rc.state.EnabledSkills...)
	cp.DisabledSkills = append([]string(nil), rc.state.DisabledSkills...)
	cp.PinnedSkills = append([]string(nil), rc.state.PinnedSkills...)
	cp.DisabledSessionEngines = append([]string(nil), rc.state.DisabledSessionEngines...)
	return cp
}

// UpdateState mutates runtime config fields safely (used by admin API / CLI).
func (rc *RuntimeConfig) UpdateState(fn func(s *ConfigState)) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	fn(&rc.state)
	SetDebugMode(rc.state.DebugMode)
	rc.state.ConfigGeneration++
}

// SetSecretKey updates SECRET_KEY in memory, syncs secret-key.txt if present,
// and notifies registered rotation listeners.
func (rc *RuntimeConfig) SetSecretKey(nextKey string) {
	rc.mu.Lock()
	prevSecret := rc.state.SecretKey
	prevPin := rc.state.ControlPin
	rc.state.SecretKey = nextKey
	rc.state.ConfigGeneration++
	artifactDir := rc.state.ArtifactDir
	listeners := append([]func(SecretRotationEvent){}, rc.secretListeners...)
	rc.mu.Unlock()

	if artifactDir != "" {
		_ = os.MkdirAll(artifactDir, 0o700)
		_ = os.WriteFile(filepath.Join(artifactDir, "secret-key.txt"), []byte(nextKey), 0o600)
	}
	if prevSecret != nextKey {
		ev := SecretRotationEvent{
			PrevSecret: prevSecret,
			NextSecret: nextKey,
			PrevPin:    prevPin,
			NextPin:    prevPin,
		}
		for _, fn := range listeners {
			fn(ev)
		}
	}
}

// OnSecretRotated registers a listener called whenever SECRET_KEY or LOCAL_CONTROL_PIN changes.
func (rc *RuntimeConfig) OnSecretRotated(fn func(SecretRotationEvent)) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.secretListeners = append(rc.secretListeners, fn)
}

// Reload checks the .env file and hot-reloads mutable settings if modified.
func (rc *RuntimeConfig) Reload(force bool) bool {
	rc.mu.Lock()
	now := time.Now()
	if !force && now.Sub(rc.lastReloadCheckAt) < 50*time.Millisecond {
		rc.mu.Unlock()
		return false
	}
	rc.lastReloadCheckAt = now
	envPath := rc.state.EnvFilePath
	st, err := steady.Stat(envPath)
	if err != nil {
		rc.mu.Unlock()
		return false
	}
	if !force && st.ModTime().Equal(rc.lastEnvMtime) && st.Size() == rc.lastEnvSize {
		rc.mu.Unlock()
		return false
	}
	parsed, err := ParseDotEnv(envPath)
	if err != nil {
		rc.state.LastReloadError = err.Error()
		rc.mu.Unlock()
		return false
	}
	rc.lastEnvMtime = st.ModTime()
	rc.lastEnvSize = st.Size()

	merged := make(map[string]string, len(rc.baseEnv)+len(parsed)+len(rc.overrides))
	for k, v := range rc.baseEnv {
		merged[k] = v
	}
	for k, v := range parsed {
		merged[k] = v
	}
	for k, v := range rc.overrides {
		merged[k] = v
	}
	rc.envValues = merged

	pick := func(key string) (string, bool) {
		v, ok := merged[key]
		return v, ok
	}
	pickVal := func(key string) string {
		return merged[key]
	}

	prevSecret := rc.state.SecretKey
	prevPin := rc.state.ControlPin

	rc.state.Port = parseIntEnv(pickVal("PORT"), 8787)
	rc.state.AllowWrites = ParseEnvFlag(pickVal("ALLOW_WRITES"), false)
	rc.state.AllowShell = ParseEnvFlag(pickVal("ALLOW_SHELL"), false)
	rc.state.AllowUnsafeShell = ParseEnvFlag(pickVal("ALLOW_UNSAFE_SHELL"), false)
	rc.state.AllowScreenshot = ParseEnvFlag(pickVal("ALLOW_SCREENSHOT"), false)
	rc.state.AllowOpen = ParseEnvFlag(pickVal("ALLOW_OPEN"), false)
	rc.state.AllowAppleScript = ParseEnvFlag(pickVal("ALLOW_APPLESCRIPT"), runtime.GOOS == "darwin")
	rc.state.AllowGui = ParseEnvFlag(pickVal("ALLOW_GUI"), false)
	rc.state.AllowAgents = ParseEnvFlag(pickVal("ALLOW_AGENTS"), true)
	rc.state.RelaxToolAnnotations = ParseEnvFlag(pickVal("LOCALMCP_RELAX_TOOL_ANNOTATIONS"), false)
	rc.state.GeminiAutoReconnect = ParseEnvFlag(pickVal("GEMINI_AUTO_RECONNECT"), true)
	rc.state.GeminiCheckpointRelay = ParseEnvFlag(pickVal("GEMINI_CHECKPOINT_RELAY"), true)
	rc.state.SensitivePathGuard = ParseEnvFlag(pickVal("SENSITIVE_PATH_GUARD"), true)
	rc.state.SkydiveBaseURL = strings.TrimSpace(pickVal("SKYDIVE_BASE_URL"))
	rc.state.SkydiveAPIKey = strings.TrimSpace(pickVal("SKYDIVE_API_KEY"))
	rc.state.SkydiveAccount = strings.TrimSpace(pickVal("SKYDIVE_ACCOUNT"))
	rc.state.SkydiveModel = strings.TrimSpace(pickVal("SKYDIVE_MODEL"))
	rc.state.SkydiveTranscribeModel = strings.TrimSpace(pickVal("SKYDIVE_TRANSCRIBE_MODEL"))
	rc.state.SkydiveMode = normalizeSkydiveMode(pickVal("SKYDIVE_MODE"))
	rc.state.SkydiveSpeed = normalizeSkydiveSpeed(pickVal("SKYDIVE_SPEED"))
	rc.state.SkydiveDisplay = max(0, parseIntEnv(pickVal("SKYDIVE_DISPLAY"), 0))
	rc.state.SkydiveVoice = ParseEnvFlag(pickVal("SKYDIVE_VOICE"), false)
	rc.state.SkydiveVoiceSpeak = ParseEnvFlag(pickVal("SKYDIVE_VOICE_SPEAK"), false)
	rc.state.SkydiveVoiceTranscribe = ParseEnvFlag(pickVal("SKYDIVE_VOICE_TRANSCRIBE"), false)
	rc.state.SkydiveVoiceLock = ParseEnvFlag(pickVal("SKYDIVE_VOICE_LOCK"), false)
	rc.state.SkydiveVoiceThreshold = normalizeSkydiveVoiceThreshold(pickVal("SKYDIVE_VOICE_THRESHOLD"))
	rc.state.SkydiveSystemAudioGuard = ParseEnvFlag(pickVal("SKYDIVE_SYSTEM_AUDIO_GUARD"), true)
	rc.state.SkydiveRemember = ParseEnvFlag(pickVal("SKYDIVE_MEMORY"), true)
	rc.state.SkydiveHideWindows = ParseEnvFlag(pickVal("SKYDIVE_HIDE_WINDOWS"), false)
	rc.state.SkydiveHUD = ParseEnvFlag(pickVal("SKYDIVE_HUD"), true)
	rc.state.SkydiveInstructions = strings.TrimSpace(pickVal("SKYDIVE_INSTRUCTIONS"))
	rc.state.ControlPin = pickVal("LOCAL_CONTROL_PIN")
	rc.state.RequireOAuthApprovalPin = ParseEnvFlag(pickVal("OAUTH_REQUIRE_APPROVAL_PIN"), false)
	rc.state.CustomIconPath = ExpandHome(strings.TrimSpace(pickVal("LOCAL_MCP_CUSTOM_ICON")))
	rc.state.PrimarySkillDir = ExpandHome(pickVal("PRIMARY_SKILL_DIR"))
	rc.state.EnabledSkills = parseCSV(pickVal("ENABLED_SKILLS"), false, 0)
	rc.state.DisabledSkills = parseCSV(pickVal("DISABLED_SKILLS"), false, 0)
	rc.state.PinnedSkills = parseCSV(pickVal("PINNED_SKILLS"), false, 10)
	rc.state.DisabledSessionEngines = parseCSV(pickVal("DISABLED_SESSION_ENGINES"), true, 0)
	if sk := strings.TrimSpace(pickVal("SECRET_KEY")); sk != "" {
		rc.state.SecretKey = sk
	}
	if strings.EqualFold(strings.TrimSpace(pickVal("CONNECTION_MODE")), "local") {
		rc.state.ConnectionMode = "local"
	} else {
		rc.state.ConnectionMode = "tunnel"
	}
	host := strings.TrimSpace(pickVal("HOST"))
	if host == "" || rc.state.ConnectionMode == "local" {
		host = "127.0.0.1"
	}
	rc.state.Host = host
	if v, ok := pick("PUBLIC_MCP_URL"); ok {
		pub := strings.TrimSpace(v)
		rc.state.PublicMcpURL = pub
		rc.envPublicMcpURL = pub
	} else if rc.envPublicMcpURL != "" {
		if rc.state.PublicMcpURL == rc.envPublicMcpURL {
			rc.state.PublicMcpURL = ""
		}
		rc.envPublicMcpURL = ""
	} else if rc.state.ConnectionMode == "local" {
		rc.state.PublicMcpURL = ""
	}
	rc.state.LocalHTTPS = ParseEnvFlag(pickVal("LOCAL_HTTPS"), false)
	rc.state.LocalTLSCert = ExpandHome(strings.TrimSpace(pickVal("LOCAL_TLS_CERT")))
	rc.state.LocalTLSKey = ExpandHome(strings.TrimSpace(pickVal("LOCAL_TLS_KEY")))
	rc.state.LocalTLSHosts = parseCSV(pickVal("LOCAL_TLS_HOSTS"), false, 32)
	rc.state.TunnelMode = strings.ToLower(strings.TrimSpace(pickVal("TUNNEL_MODE")))
	rc.state.TunnelProxyMode = NormalizeTunnelProxyMode(pickVal("TUNNEL_PROXY_MODE"))
	frpProxyType := strings.ToLower(strings.TrimSpace(pickVal("FRP_PROXY_TYPE")))
	if frpProxyType == "" {
		frpProxyType = "http"
	}
	rc.state.FrpProxyType = frpProxyType
	rc.state.QuickTunnel = rc.state.ConnectionMode != "local" && IsQuickTunnelMode(rc.state.TunnelMode)
	autoOpenBrowser := ParseEnvFlag(pickVal("AUTO_OPEN_BROWSER"), true)
	if ParseEnvFlag(pickVal("LOCALMCP_NO_OPEN"), false) {
		autoOpenBrowser = false
	}
	rc.state.AutoOpenBrowser = autoOpenBrowser
	rc.state.HideWindow = ParseEnvFlag(pickVal("HIDE_WINDOW"), false)
	rc.state.HideTaskWindows = ParseEnvFlag(pickVal("HIDE_TASK_WINDOWS"), true)
	debugMode := false
	if v, ok := pick("LOCAL_MCP_DEBUG"); ok && strings.TrimSpace(v) != "" {
		debugMode = ParseEnvFlag(v, false)
	} else if v, ok := pick("DEBUG_MODE"); ok && strings.TrimSpace(v) != "" {
		debugMode = ParseEnvFlag(v, false)
	}
	rc.state.DebugMode = debugMode
	SetDebugMode(rc.state.DebugMode)
	rc.state.CFTunnelToken = strings.TrimSpace(pickVal("CF_TUNNEL_TOKEN"))
	rc.state.CFTunnelHostname = strings.TrimSpace(pickVal("CF_TUNNEL_HOSTNAME"))
	rc.state.FRPServerAddr = strings.TrimSpace(pickVal("FRP_SERVER_ADDR"))
	rc.state.FRPServerPort = parseIntEnv(pickVal("FRP_SERVER_PORT"), 7000)
	rc.state.FRPAuthToken = strings.TrimSpace(pickVal("FRP_AUTH_TOKEN"))
	rc.state.FRPCustomDomain = strings.TrimSpace(pickVal("FRP_CUSTOM_DOMAIN"))
	rc.state.TSAuthKey = strings.TrimSpace(pickVal("TS_AUTHKEY"))
	rc.state.TSHostname = strings.TrimSpace(pickVal("TS_HOSTNAME"))
	rc.state.P2PPort = parseIntEnv(pickVal("P2P_PORT"), 0)
	rc.state.P2PSignalURL = strings.TrimSpace(pickVal("P2P_SIGNAL_URL"))
	rc.state.P2PSTUNServers = strings.TrimSpace(pickVal("P2P_STUN_SERVERS"))
	rc.state.P2PUPnP = ParseEnvFlag(pickVal("P2P_UPNP"), false)
	rc.state.P2PExternalHost = strings.TrimSpace(pickVal("P2P_EXTERNAL_HOST"))
	rc.state.P2PExternalPort = parseIntEnv(pickVal("P2P_EXTERNAL_PORT"), 0)
	runtimeOS := DetectRuntimeOS(merged)
	rc.state.DeviceName = ResolveDeviceName(merged, runtimeOS)
	rc.state.ServerName = resolveServerName(pickVal("MCP_SERVER_NAME"), runtimeOS, rc.state.DeviceName)
	uiLangRaw := pickVal("UI_LANGUAGE")
	if strings.TrimSpace(uiLangRaw) == "" {
		uiLangRaw = pickVal("LOCALMCP_UI_LANGUAGE")
	}
	lang := i18n.NormalizeSetting(uiLangRaw)
	if lang == "" {
		lang = "auto"
	}
	rc.state.UILanguage = lang
	i18n.SetDefault(lang)
	rc.state.DefaultShell = NormalizeDefaultShell(pickVal("DEFAULT_SHELL"))
	rc.state.GuideSourceMode = strings.ToLower(strings.TrimSpace(pickVal("GUIDE_SOURCE_MODE")))
	rc.state.GuideSourceFile = ExpandHome(strings.TrimSpace(pickVal("GUIDE_SOURCE_FILE")))
	if roots, ok := pick("LOCAL_CONTROL_ROOTS"); ok {
		rc.state.AllowedRoots = parseRoots(rc.state.Cwd, roots, true)
	} else {
		rc.state.AllowedRoots = parseRoots(rc.state.Cwd, "", false)
	}
	rc.state.OAuthTokenTTLSeconds = parseIntEnv(pickVal("OAUTH_TOKEN_TTL_SECONDS"), 2592000)
	rc.state.MaxCommandOutputChars = parseIntEnv(pickVal("MAX_COMMAND_OUTPUT_CHARS"), 20000)
	rc.state.MaxReadBytes = parseIntEnv(pickVal("MAX_READ_BYTES"), 262144)
	rc.state.MaxDirectoryEntries = parseIntEnv(pickVal("MAX_DIRECTORY_ENTRIES"), 500)
	rc.state.CommandTimeoutMs = parseIntEnv(pickVal("COMMAND_TIMEOUT_MS"), 15000)
	rc.state.SafeExecutables = parseSafeExecutables(pickVal("SAFE_EXECUTABLES"))
	defaultModelEnv := make(map[string]string)
	for k, v := range merged {
		if defaultModelEnvRe.MatchString(k) && strings.TrimSpace(v) != "" {
			defaultModelEnv[k] = strings.TrimSpace(v)
		}
	}
	rc.state.DefaultModelEnv = defaultModelEnv
	rc.state.ConfigGeneration++
	rc.state.LastReloadError = ""

	rotated := prevSecret != rc.state.SecretKey || prevPin != rc.state.ControlPin
	ev := SecretRotationEvent{
		PrevSecret: prevSecret,
		NextSecret: rc.state.SecretKey,
		PrevPin:    prevPin,
		NextPin:    rc.state.ControlPin,
	}
	listeners := append([]func(SecretRotationEvent){}, rc.secretListeners...)
	reloadListeners := append([]func(ConfigState){}, rc.reloadListeners...)
	snapshot := rc.state
	snapshot.AllowedRoots = append([]string(nil), rc.state.AllowedRoots...)
	snapshot.EnabledSkills = append([]string(nil), rc.state.EnabledSkills...)
	snapshot.DisabledSkills = append([]string(nil), rc.state.DisabledSkills...)
	snapshot.PinnedSkills = append([]string(nil), rc.state.PinnedSkills...)
	snapshot.DisabledSessionEngines = append([]string(nil), rc.state.DisabledSessionEngines...)
	rc.mu.Unlock()

	if rotated {
		for _, fn := range listeners {
			fn(ev)
		}
	}
	for _, fn := range reloadListeners {
		fn(snapshot)
	}
	return true
}

// HasConfiguredControlPin returns true if a non-default control PIN is set.
func (rc *RuntimeConfig) HasConfiguredControlPin() bool {
	s := rc.State()
	return s.ControlPin != "" && s.ControlPin != "change-me-to-a-long-random-secret"
}

// Capabilities returns the current server capability flags.
func (rc *RuntimeConfig) Capabilities() Capabilities {
	s := rc.State()
	return Capabilities{
		Writes:                s.AllowWrites,
		Shell:                 s.AllowShell,
		UnsafeShell:           s.AllowUnsafeShell,
		Screenshot:            s.AllowScreenshot,
		Open:                  s.AllowOpen,
		AppleScript:           s.AllowAppleScript,
		Gui:                   s.AllowGui,
		Agents:                s.AllowAgents,
		PowerShell:            runtime.GOOS == "windows",
		ReadToolsRequireAuth:  s.ConnectionMode != "local",
		OAuth:                 s.ConnectionMode != "local" && !s.QuickTunnel,
		PinFallbackForControl: rc.HasConfiguredControlPin(),
	}
}

// IsReadOnlyMode reports whether the server is currently running in read-only mode.
func (s ConfigState) IsReadOnlyMode() bool {
	return !s.AllowWrites && !s.AllowShell
}

// EffectiveSensitivePathGuard reports whether sensitive path blocking is active.
// Always enforced in read-only mode; enabled by default in full-control mode unless SENSITIVE_PATH_GUARD=0.
func (s ConfigState) EffectiveSensitivePathGuard() bool {
	return s.IsReadOnlyMode() || s.SensitivePathGuard
}

// IsSensitivePathGuarded reports whether p should be blocked/skipped under the current SensitivePathGuard policy.
func (rc *RuntimeConfig) IsSensitivePathGuarded(p string) bool {
	if rc == nil {
		return IsSensitivePath(p)
	}
	s := rc.State()
	if !s.EffectiveSensitivePathGuard() {
		return false
	}
	return IsSensitivePath(p)
}

// IsPathInside reports whether target is equal to or inside root.
func IsPathInside(root, target string) bool {
	rClean := filepath.Clean(StripWindowsVerbatimPrefix(root))
	tClean := filepath.Clean(StripWindowsVerbatimPrefix(target))
	if runtime.GOOS == "windows" {
		rClean = strings.ToLower(rClean)
		tClean = strings.ToLower(tClean)
	}
	rel, err := filepath.Rel(rClean, tClean)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

func (rc *RuntimeConfig) assertPublicPath(candidate string) error {
	s := rc.State()
	clean := filepath.Clean(candidate)
	vol := filepath.VolumeName(clean)
	rest := strings.TrimPrefix(clean, vol)
	for _, part := range strings.Split(rest, string(filepath.Separator)) {
		if part == "" {
			continue
		}
		if runtime.GOOS == "windows" && strings.ContainsRune(part, ':') {
			return errors.New("private runtime path")
		}
		if IsPrivateRuntimeSegment(part) {
			return errors.New("private runtime path")
		}
	}
	for _, priv := range []string{s.EnvFilePath, s.ArtifactDir, s.AuditDir} {
		if priv == "" {
			continue
		}
		privClean := filepath.Clean(priv)
		if IsPathInside(privClean, clean) {
			return errors.New("private runtime path")
		}
		if privReal, err := filepath.EvalSymlinks(privClean); err == nil && IsPathInside(privReal, clean) {
			return errors.New("private runtime path")
		}
	}
	return nil
}

// resolveNonExistentPath resolves symlinks (including dangling symlinks) for a target path that may not exist yet.
func resolveNonExistentPath(candidate string) (string, error) {
	cur := candidate
	for depth := 0; depth < 40; depth++ {
		probe := cur
		for {
			fi, err := os.Lstat(probe)
			if err == nil {
				if fi.Mode()&os.ModeSymlink != 0 {
					if realBase, err := filepath.EvalSymlinks(probe); err == nil {
						rel, _ := filepath.Rel(probe, cur)
						return filepath.Join(realBase, rel), nil
					}
					linkTarget, rerr := os.Readlink(probe)
					if rerr != nil {
						return "", rerr
					}
					if !filepath.IsAbs(linkTarget) {
						linkTarget = filepath.Join(filepath.Dir(probe), linkTarget)
					}
					rel, _ := filepath.Rel(probe, cur)
					cur = filepath.Clean(filepath.Join(linkTarget, rel))
					break
				}
				realBase, err := filepath.EvalSymlinks(probe)
				if err != nil {
					realBase = probe
				}
				rel, _ := filepath.Rel(probe, cur)
				return filepath.Join(realBase, rel), nil
			}
			parent := filepath.Dir(probe)
			if parent == probe {
				return cur, nil
			}
			probe = parent
		}
	}
	return "", errors.New("too many levels of symbolic links")
}

// ResolveAllowedPath validates and resolves a path against LOCAL_CONTROL_ROOTS (and skill/guide read roots).
func (rc *RuntimeConfig) ResolveAllowedPath(inputPath string, mustExist bool, accessMode string) (string, error) {
	s := rc.State()
	if inputPath == "" {
		if len(s.AllowedRoots) > 0 {
			inputPath = s.AllowedRoots[0]
		} else {
			inputPath = s.Cwd
		}
	}
	inputPath = NormalizeCrossPlatformPath(inputPath)
	expanded := ExpandHome(inputPath)
	if !filepath.IsAbs(expanded) {
		expanded = filepath.Join(s.Cwd, expanded)
	}
	candidate, err := filepath.Abs(expanded)
	if err != nil {
		return "", err
	}
	if err := rc.assertPublicPath(candidate); err != nil {
		return "", err
	}

	var finalPath string
	if mustExist {
		if _, err := os.Stat(candidate); err != nil {
			return "", err
		}
		real, err := filepath.EvalSymlinks(candidate)
		if err != nil {
			real = candidate
		}
		finalPath = real
	} else {
		resolved, rerr := resolveNonExistentPath(candidate)
		if rerr != nil {
			return "", rerr
		}
		finalPath = resolved
	}

	if err := rc.assertPublicPath(finalPath); err != nil {
		return "", err
	}
	if rc.IsSensitivePathGuarded(candidate) || rc.IsSensitivePathGuarded(finalPath) {
		return "", errors.New("access denied: sensitive path protected by SENSITIVE_PATH_GUARD")
	}

	// Allow reading/editing the configured guide file directly.
	if s.GuideFilePath != "" {
		guideReal, err := filepath.EvalSymlinks(s.GuideFilePath)
		if err != nil {
			guideReal = filepath.Clean(s.GuideFilePath)
		}
		if IsPathInside(guideReal, finalPath) && IsPathInside(finalPath, guideReal) {
			return finalPath, nil
		}
	}

	roots := append([]string(nil), s.AllowedRoots...)
	if accessMode == "read" {
		home, _ := os.UserHomeDir()
		for _, entry := range ToolCatalog {
			dir := ResolveCatalogSkillDir(entry, home)
			if _, err := os.Stat(dir); err == nil {
				roots = append(roots, dir)
			}
		}
		if s.PrimarySkillDir != "" {
			if _, err := os.Stat(s.PrimarySkillDir); err == nil {
				roots = append(roots, s.PrimarySkillDir)
			}
		}
	}

	for _, root := range roots {
		realRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			realRoot = root
		}
		if IsPathInside(realRoot, finalPath) {
			return finalPath, nil
		}
	}
	return "", fmt.Errorf("path %q is outside LOCAL_CONTROL_ROOTS", finalPath)
}

func boolEnvStr(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func skydiveThreshStr(v float64) string {
	if v <= 0 {
		return "0.78"
	}
	if v < 0.50 {
		v = 0.50
	}
	if v > 0.95 {
		v = 0.95
	}
	return strconv.FormatFloat(v, 'f', 2, 64)
}

// PersistToEnv writes current mutable runtime configuration back to EnvFilePath
// while preserving any custom user-defined keys already present in the .env file.
func (rc *RuntimeConfig) PersistToEnv() error {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	envPath := rc.state.EnvFilePath
	if envPath == "" {
		return nil
	}
	existing, err := ParseDotEnv(envPath)
	if err != nil {
		existing = make(map[string]string)
	}
	s := rc.state
	existing["PORT"] = strconv.Itoa(s.Port)
	existing["AUTO_OPEN_BROWSER"] = boolEnvStr(s.AutoOpenBrowser)
	existing["HIDE_WINDOW"] = boolEnvStr(s.HideWindow)
	existing["HIDE_TASK_WINDOWS"] = boolEnvStr(s.HideTaskWindows)
	if s.DebugMode {
		existing["LOCAL_MCP_DEBUG"] = "1"
		delete(existing, "DEBUG_MODE")
	} else {
		delete(existing, "LOCAL_MCP_DEBUG")
		delete(existing, "DEBUG_MODE")
	}
	existing["MCP_SERVER_NAME"] = s.ServerName
	if s.UILanguage != "" {
		existing["UI_LANGUAGE"] = s.UILanguage
	}
	if s.InstanceID != "" {
		existing["LOCALMCP_INSTANCE_ID"] = s.InstanceID
	} else {
		delete(existing, "LOCALMCP_INSTANCE_ID")
	}
	existing["LOCAL_CONTROL_ROOTS"] = strings.Join(s.AllowedRoots, string(os.PathListSeparator))
	existing["ALLOW_WRITES"] = boolEnvStr(s.AllowWrites)
	existing["ALLOW_SHELL"] = boolEnvStr(s.AllowShell)
	existing["ALLOW_UNSAFE_SHELL"] = boolEnvStr(s.AllowUnsafeShell)
	existing["ALLOW_SCREENSHOT"] = boolEnvStr(s.AllowScreenshot)
	existing["ALLOW_OPEN"] = boolEnvStr(s.AllowOpen)
	existing["ALLOW_APPLESCRIPT"] = boolEnvStr(s.AllowAppleScript)
	existing["ALLOW_GUI"] = boolEnvStr(s.AllowGui)
	existing["ALLOW_AGENTS"] = boolEnvStr(s.AllowAgents)
	existing["GEMINI_AUTO_RECONNECT"] = boolEnvStr(s.GeminiAutoReconnect)
	existing["GEMINI_CHECKPOINT_RELAY"] = boolEnvStr(s.GeminiCheckpointRelay)
	setOrDel := func(k, v string) {
		if strings.TrimSpace(v) != "" {
			existing[k] = strings.TrimSpace(v)
		} else {
			delete(existing, k)
		}
	}
	setOrDel("SKYDIVE_BASE_URL", s.SkydiveBaseURL)
	setOrDel("SKYDIVE_API_KEY", s.SkydiveAPIKey)
	setOrDel("SKYDIVE_ACCOUNT", s.SkydiveAccount)
	setOrDel("SKYDIVE_MODEL", s.SkydiveModel)
	setOrDel("SKYDIVE_TRANSCRIBE_MODEL", s.SkydiveTranscribeModel)
	if m := normalizeSkydiveMode(s.SkydiveMode); m != "auto" {
		existing["SKYDIVE_MODE"] = m
	} else {
		delete(existing, "SKYDIVE_MODE")
	}
	if sp := normalizeSkydiveSpeed(s.SkydiveSpeed); sp != "balanced" {
		existing["SKYDIVE_SPEED"] = sp
	} else {
		delete(existing, "SKYDIVE_SPEED")
	}
	if s.SkydiveDisplay > 0 {
		existing["SKYDIVE_DISPLAY"] = strconv.Itoa(s.SkydiveDisplay)
	} else {
		delete(existing, "SKYDIVE_DISPLAY")
	}
	if !s.SkydiveRemember {
		existing["SKYDIVE_MEMORY"] = "0"
	} else if _, had := existing["SKYDIVE_MEMORY"]; had {
		existing["SKYDIVE_MEMORY"] = "1"
	}
	if s.SkydiveVoice {
		existing["SKYDIVE_VOICE"] = "1"
	} else if _, had := existing["SKYDIVE_VOICE"]; had {
		existing["SKYDIVE_VOICE"] = "0"
	}
	if s.SkydiveVoiceSpeak {
		existing["SKYDIVE_VOICE_SPEAK"] = "1"
	} else if _, had := existing["SKYDIVE_VOICE_SPEAK"]; had {
		existing["SKYDIVE_VOICE_SPEAK"] = "0"
	}
	if s.SkydiveVoiceTranscribe {
		existing["SKYDIVE_VOICE_TRANSCRIBE"] = "1"
	} else if _, had := existing["SKYDIVE_VOICE_TRANSCRIBE"]; had {
		existing["SKYDIVE_VOICE_TRANSCRIBE"] = "0"
	}
	if s.SkydiveVoiceLock {
		existing["SKYDIVE_VOICE_LOCK"] = "1"
	} else if _, had := existing["SKYDIVE_VOICE_LOCK"]; had {
		existing["SKYDIVE_VOICE_LOCK"] = "0"
	}
	if vt := skydiveThreshStr(s.SkydiveVoiceThreshold); vt != "0.78" {
		existing["SKYDIVE_VOICE_THRESHOLD"] = vt
	} else if _, had := existing["SKYDIVE_VOICE_THRESHOLD"]; had {
		existing["SKYDIVE_VOICE_THRESHOLD"] = vt
	}
	if !s.SkydiveSystemAudioGuard {
		existing["SKYDIVE_SYSTEM_AUDIO_GUARD"] = "0"
	} else if _, had := existing["SKYDIVE_SYSTEM_AUDIO_GUARD"]; had {
		existing["SKYDIVE_SYSTEM_AUDIO_GUARD"] = "1"
	}
	if s.SkydiveHideWindows {
		existing["SKYDIVE_HIDE_WINDOWS"] = "1"
	} else if _, had := existing["SKYDIVE_HIDE_WINDOWS"]; had {
		existing["SKYDIVE_HIDE_WINDOWS"] = "0"
	}
	if !s.SkydiveHUD {
		existing["SKYDIVE_HUD"] = "0"
	} else if _, had := existing["SKYDIVE_HUD"]; had {
		existing["SKYDIVE_HUD"] = "1"
	}
	setOrDel("SKYDIVE_INSTRUCTIONS", strings.TrimSpace(strings.ReplaceAll(s.SkydiveInstructions, "\n", " ")))
	if !s.SensitivePathGuard {
		existing["SENSITIVE_PATH_GUARD"] = "0"
	} else if _, had := existing["SENSITIVE_PATH_GUARD"]; had {
		existing["SENSITIVE_PATH_GUARD"] = "1"
	}
	if s.RelaxToolAnnotations {
		existing["LOCALMCP_RELAX_TOOL_ANNOTATIONS"] = "1"
	} else if _, had := existing["LOCALMCP_RELAX_TOOL_ANNOTATIONS"]; had {
		existing["LOCALMCP_RELAX_TOOL_ANNOTATIONS"] = "0"
	}
	existing["CONNECTION_MODE"] = s.ConnectionMode
	if s.LocalHTTPS {
		existing["LOCAL_HTTPS"] = "1"
	} else {
		delete(existing, "LOCAL_HTTPS")
	}
	if s.LocalTLSCert != "" {
		existing["LOCAL_TLS_CERT"] = s.LocalTLSCert
	} else {
		delete(existing, "LOCAL_TLS_CERT")
	}
	if s.LocalTLSKey != "" {
		existing["LOCAL_TLS_KEY"] = s.LocalTLSKey
	} else {
		delete(existing, "LOCAL_TLS_KEY")
	}
	if len(s.LocalTLSHosts) > 0 {
		existing["LOCAL_TLS_HOSTS"] = strings.Join(s.LocalTLSHosts, ",")
	} else {
		delete(existing, "LOCAL_TLS_HOSTS")
	}
	if s.TunnelMode != "" {
		existing["TUNNEL_MODE"] = s.TunnelMode
	} else {
		delete(existing, "TUNNEL_MODE")
	}
	if s.TunnelProxyMode != "" && s.TunnelProxyMode != "auto" {
		existing["TUNNEL_PROXY_MODE"] = s.TunnelProxyMode
	} else if _, had := existing["TUNNEL_PROXY_MODE"]; had {
		existing["TUNNEL_PROXY_MODE"] = "auto"
	}
	if s.CFTunnelToken != "" {
		existing["CF_TUNNEL_TOKEN"] = s.CFTunnelToken
	} else {
		delete(existing, "CF_TUNNEL_TOKEN")
	}
	if s.CFTunnelHostname != "" {
		existing["CF_TUNNEL_HOSTNAME"] = s.CFTunnelHostname
	} else {
		delete(existing, "CF_TUNNEL_HOSTNAME")
	}
	if s.FRPServerAddr != "" {
		existing["FRP_SERVER_ADDR"] = s.FRPServerAddr
	} else {
		delete(existing, "FRP_SERVER_ADDR")
	}
	if s.FRPServerPort > 0 {
		existing["FRP_SERVER_PORT"] = strconv.Itoa(s.FRPServerPort)
	} else {
		delete(existing, "FRP_SERVER_PORT")
	}
	if s.FRPAuthToken != "" {
		existing["FRP_AUTH_TOKEN"] = s.FRPAuthToken
	} else {
		delete(existing, "FRP_AUTH_TOKEN")
	}
	if s.FRPCustomDomain != "" {
		existing["FRP_CUSTOM_DOMAIN"] = s.FRPCustomDomain
	} else {
		delete(existing, "FRP_CUSTOM_DOMAIN")
	}
	if s.TSAuthKey != "" {
		existing["TS_AUTHKEY"] = s.TSAuthKey
	} else {
		delete(existing, "TS_AUTHKEY")
	}
	if s.TSHostname != "" {
		existing["TS_HOSTNAME"] = s.TSHostname
	} else {
		delete(existing, "TS_HOSTNAME")
	}
	if s.P2PPort > 0 {
		existing["P2P_PORT"] = strconv.Itoa(s.P2PPort)
	} else {
		delete(existing, "P2P_PORT")
	}
	if s.P2PSignalURL != "" {
		existing["P2P_SIGNAL_URL"] = s.P2PSignalURL
	} else {
		delete(existing, "P2P_SIGNAL_URL")
	}
	if s.P2PSTUNServers != "" {
		existing["P2P_STUN_SERVERS"] = s.P2PSTUNServers
	} else {
		delete(existing, "P2P_STUN_SERVERS")
	}
	if s.P2PUPnP {
		existing["P2P_UPNP"] = "1"
	} else {
		delete(existing, "P2P_UPNP")
	}
	if s.P2PExternalHost != "" {
		existing["P2P_EXTERNAL_HOST"] = s.P2PExternalHost
	} else {
		delete(existing, "P2P_EXTERNAL_HOST")
	}
	if s.P2PExternalPort > 0 {
		existing["P2P_EXTERNAL_PORT"] = strconv.Itoa(s.P2PExternalPort)
	} else {
		delete(existing, "P2P_EXTERNAL_PORT")
	}
	if s.SecretKey != "" {
		existing["SECRET_KEY"] = s.SecretKey
	}
	if s.ControlPin != "" {
		existing["LOCAL_CONTROL_PIN"] = s.ControlPin
	} else {
		delete(existing, "LOCAL_CONTROL_PIN")
	}
	if len(s.EnabledSkills) > 0 {
		existing["ENABLED_SKILLS"] = strings.Join(s.EnabledSkills, ",")
	} else {
		delete(existing, "ENABLED_SKILLS")
	}
	if len(s.DisabledSkills) > 0 {
		existing["DISABLED_SKILLS"] = strings.Join(s.DisabledSkills, ",")
	} else {
		delete(existing, "DISABLED_SKILLS")
	}
	if len(s.PinnedSkills) > 0 {
		existing["PINNED_SKILLS"] = strings.Join(s.PinnedSkills, ",")
	} else {
		delete(existing, "PINNED_SKILLS")
	}
	if s.CustomIconPath != "" {
		existing["LOCAL_MCP_CUSTOM_ICON"] = s.CustomIconPath
	} else {
		delete(existing, "LOCAL_MCP_CUSTOM_ICON")
	}
	if err := WriteDotEnv(envPath, existing); err != nil {
		return err
	}
	rc.overrides = nil
	merged := make(map[string]string, len(rc.baseEnv)+len(existing))
	for k, v := range rc.baseEnv {
		merged[k] = v
	}
	for k, v := range existing {
		merged[k] = v
	}
	rc.envValues = merged
	if st, err := steady.Stat(envPath); err == nil {
		rc.lastEnvMtime = st.ModTime()
		rc.lastEnvSize = st.Size()
	}
	return nil
}

func normalizeSkydiveMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "direct":
		return "direct"
	case "live", "realtime", "gemini-live", "openai-realtime":
		return "live"
	case "webrtc":
		return "webrtc"
	default:
		return "auto"
	}
}

func normalizeSkydiveSpeed(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "deliberate":
		return "deliberate"
	case "fast":
		return "fast"
	default:
		return "balanced"
	}
}
