package plugin

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/x500x/local-mcp-go/internal/core"
)

//go:embed host.mjs
var embeddedHostScript []byte

const maxWireLineBytes = 16 << 20 // 16 MiB

// ToolMeta describes one MCP tool exported by a loaded JS/ESM plugin.
type ToolMeta struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	ReadOnly    bool           `json:"readOnly,omitempty"`
	Destructive bool           `json:"destructive,omitempty"`
	Schema      map[string]any `json:"schema,omitempty"`
}

// LoadedPlugin summarizes one plugin loaded by the JS host subprocess.
type LoadedPlugin struct {
	Spec                 string            `json:"spec"`
	Name                 string            `json:"name,omitempty"`
	Version              string            `json:"version,omitempty"`
	Description          string            `json:"description,omitempty"`
	Icon                 string            `json:"icon,omitempty"`
	ReadsSkills          bool              `json:"readsSkills,omitempty"`
	HasMiddleware        bool              `json:"hasMiddleware,omitempty"`
	HasGatewayMiddleware bool              `json:"hasGatewayMiddleware,omitempty"`
	Provides             []string          `json:"provides,omitempty"`
	ServedBy             map[string]string `json:"servedBy,omitempty"`
	Tools                []ToolMeta        `json:"tools,omitempty"`
	Error                string            `json:"error,omitempty"`
}

// ToolSkill represents a host SKILL.md entry passed to a plugin that declared `"skills:read"`.
type ToolSkill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source"`
	Manual      bool   `json:"manual,omitempty"`
	File        string `json:"file"`
}

// ToolAnswer is the raw result returned by a plugin tool execution.
type ToolAnswer struct {
	Text    string           `json:"text"`
	Content []map[string]any `json:"content,omitempty"`
}

type hostLoadItem struct {
	Spec      string         `json:"spec"`
	Dir       string         `json:"dir"`
	EntryFile string         `json:"entryFile"`
	Options   map[string]any `json:"options,omitempty"`
}

type rpcError struct {
	Message string `json:"message"`
}

type rpcEnvelope struct {
	ID       *int64          `json:"id,omitempty"`
	Event    string          `json:"event,omitempty"`
	Level    string          `json:"level,omitempty"`
	Message  string          `json:"message,omitempty"`
	Provider string          `json:"provider,omitempty"`
	Account  string          `json:"account,omitempty"`
	Result   json.RawMessage `json:"result,omitempty"`
	Error    *rpcError       `json:"error,omitempty"`
}

type pendingCall struct {
	res json.RawMessage
	err error
}

// HostLoadConfig bundles configuration passed to the JS host `load` RPC.
type HostLoadConfig struct {
	AuthPath        string
	GlobalConfig    map[string]any
	Prefer          map[string]string
	ProviderOptions map[string]map[string]bool
}

// Host manages the single out-of-process Node.js/Bun plugin runner over stdin/stdout JSON-RPC.
type Host struct {
	runtimeDir    string
	workDir       string
	hideWindows   func() bool
	onLog         func(level, msg string)
	onAuthChanged func(provider, account string)

	mu         sync.Mutex
	closed     atomic.Bool
	cmd        *exec.Cmd
	procTree   *core.ProcTree
	doneCh     chan struct{}
	stdin      io.WriteCloser
	runtimeBin string
	nextID     atomic.Int64
	pendingMu  sync.Mutex
	pending    map[int64]chan pendingCall
	writeMu    sync.Mutex
}

// NewHost constructs a plugin Host writing its embedded host.mjs helper into runtimeDir.
func NewHost(runtimeDir, workDir string, hideWindows func() bool, onLog func(level, msg string)) *Host {
	return &Host{
		runtimeDir:  runtimeDir,
		workDir:     workDir,
		hideWindows: hideWindows,
		onLog:       onLog,
		pending:     make(map[int64]chan pendingCall),
	}
}

// DetectJSRuntime locates `bun` or `node` on PATH or standard platform install directories
// (so macOS GUI/.app LaunchAgents, Linux systemd services, Android Termux, and Windows tray runs still find Node/Bun).
func DetectJSRuntime() (name string, binPath string, err error) {
	if p := lookupToolBinary("bun"); p != "" {
		return "bun", p, nil
	}
	if p := lookupToolBinary("node"); p != "" {
		return "node", p, nil
	}
	return "", "", errors.New("neither node nor bun was found on PATH (install Node.js >= 18 or Bun to run JS/ESM plugins)")
}

func lookupToolBinary(base string) string {
	if p, err := exec.LookPath(base); err == nil && p != "" {
		return p
	}
	home, _ := os.UserHomeDir()
	inAndroidApp := strings.TrimSpace(os.Getenv("LOCALMCP_NATIVE_LIB_DIR")) != "" ||
		strings.TrimSpace(os.Getenv("LOCALMCP_ANDROID_BRIDGE")) != ""
	var candidates []string
	if runtime.GOOS == "windows" {
		if home != "" {
			candidates = append(candidates,
				filepath.Join(home, ".bun", "bin", base+".exe"),
				filepath.Join(home, ".volta", "bin", base+".exe"),
			)
		}
		candidates = append(candidates,
			filepath.Join(`C:\Program Files\nodejs`, base+".exe"),
			filepath.Join(`C:\Program Files\nodejs`, base+".cmd"),
		)
	} else {
		if home != "" {
			candidates = append(candidates,
				filepath.Join(home, ".bun", "bin", base),
				filepath.Join(home, ".volta", "bin", base),
				filepath.Join(home, ".local", "share", "fnm", "aliases", "default", "bin", base),
			)
		}
		candidates = append(candidates,
			filepath.Join("/opt/homebrew/bin", base),
			filepath.Join("/usr/local/bin", base),
		)
		// Only probe Termux's private prefix when running inside Termux itself;
		// another Android app UID cannot execute /data/data/com.termux/... under SELinux.
		if !inAndroidApp {
			candidates = append(candidates, filepath.Join("/data/data/com.termux/files/usr/bin", base))
		}
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			if runtime.GOOS != "windows" && st.Mode()&0o111 == 0 {
				continue
			}
			return c
		}
	}
	return ""
}

func (h *Host) ensureStartedLocked() error {
	if h.closed.Load() {
		return errors.New("plugin host is closed")
	}
	if h.cmd != nil && h.stdin != nil {
		return nil
	}
	rtName, binPath, err := DetectJSRuntime()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(h.runtimeDir, 0o755); err != nil {
		return err
	}
	scriptPath := filepath.Join(h.runtimeDir, "localmcp-plugin-host.mjs")
	if err := os.WriteFile(scriptPath, embeddedHostScript, 0o600); err != nil {
		return err
	}

	var cmd *exec.Cmd
	if rtName == "bun" {
		cmd = exec.Command(binPath, "run", scriptPath)
	} else {
		cmd = exec.Command(binPath, "--no-warnings", scriptPath)
	}
	if h.workDir != "" {
		cmd.Dir = h.workDir
	}
	hide := true
	if h.hideWindows != nil {
		hide = h.hideWindows()
	}
	if hide {
		core.HideWindow(cmd)
	}
	core.PrepareProcTree(cmd)

	inPipe, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	outPipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	errPipe, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	pt := core.AttachProcTree(cmd)
	doneCh := make(chan struct{})
	h.cmd = cmd
	h.procTree = pt
	h.doneCh = doneCh
	h.stdin = inPipe
	h.runtimeBin = rtName

	go h.readStdout(cmd, pt, doneCh, outPipe)
	go h.drainStderr(errPipe)
	return nil
}

func (h *Host) drainStderr(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if h.onLog != nil && line != "" {
			h.onLog("stderr", line)
		}
	}
}

func (h *Host) readStdout(cmd *exec.Cmd, pt *core.ProcTree, doneCh chan struct{}, r io.Reader) {
	defer close(doneCh)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), maxWireLineBytes+1024)
	for sc.Scan() {
		raw := sc.Bytes()
		if len(raw) == 0 {
			continue
		}
		var env rpcEnvelope
		if json.Unmarshal(raw, &env) != nil {
			continue
		}
		if env.ID == nil {
			if env.Event == "log" && h.onLog != nil && env.Message != "" {
				h.onLog(env.Level, env.Message)
			} else if env.Event == "auth" && h.onAuthChanged != nil && !h.closed.Load() {
				go h.onAuthChanged(env.Provider, env.Account)
			}
			continue
		}
		id := *env.ID
		h.pendingMu.Lock()
		ch, ok := h.pending[id]
		if ok {
			delete(h.pending, id)
		}
		h.pendingMu.Unlock()
		if ok {
			var callErr error
			if env.Error != nil {
				callErr = errors.New(env.Error.Message)
			}
			ch <- pendingCall{res: env.Result, err: callErr}
		}
	}
	_ = cmd.Wait()
	if pt != nil {
		pt.Close()
	}

	h.mu.Lock()
	if h.cmd == cmd {
		h.cmd = nil
		h.procTree = nil
		h.doneCh = nil
		h.stdin = nil
	}
	h.mu.Unlock()

	h.pendingMu.Lock()
	for id, ch := range h.pending {
		delete(h.pending, id)
		ch <- pendingCall{err: errors.New("plugin host process exited")}
	}
	h.pendingMu.Unlock()
}

// Stop terminates the running JS plugin host subprocess tree if active and waits for exit.
func (h *Host) Stop() {
	h.mu.Lock()
	cmd := h.cmd
	pt := h.procTree
	doneCh := h.doneCh
	in := h.stdin
	h.cmd = nil
	h.procTree = nil
	h.doneCh = nil
	h.stdin = nil
	h.mu.Unlock()

	if in != nil {
		_ = in.Close()
	}
	if pt != nil {
		pt.Kill()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	if doneCh != nil {
		select {
		case <-doneCh:
		case <-time.After(2 * time.Second):
		}
	}
}

// Close permanently shuts down the plugin Host and prevents subsequent respawns.
func (h *Host) Close() {
	h.closed.Store(true)
	h.Stop()
}

// Call executes a JSON-RPC call on the JS plugin host, starting it on demand and sending `abort` if ctx cancels.
func (h *Host) Call(ctx context.Context, method string, params any, dst any) error {
	h.mu.Lock()
	err := h.ensureStartedLocked()
	in := h.stdin
	h.mu.Unlock()
	if err != nil {
		return err
	}

	id := h.nextID.Add(1)
	ch := make(chan pendingCall, 1)
	h.pendingMu.Lock()
	h.pending[id] = ch
	h.pendingMu.Unlock()

	reqBytes, err := json.Marshal(map[string]any{
		"id":     id,
		"method": method,
		"params": params,
	})
	if err != nil {
		h.pendingMu.Lock()
		delete(h.pending, id)
		h.pendingMu.Unlock()
		return err
	}

	h.writeMu.Lock()
	_, werr := in.Write(append(reqBytes, '\n'))
	h.writeMu.Unlock()
	if werr != nil {
		h.pendingMu.Lock()
		delete(h.pending, id)
		h.pendingMu.Unlock()
		h.Stop()
		return werr
	}

	select {
	case out := <-ch:
		if out.err != nil {
			return out.err
		}
		if dst != nil && len(out.res) > 0 {
			return json.Unmarshal(out.res, dst)
		}
		return nil
	case <-ctx.Done():
		h.pendingMu.Lock()
		delete(h.pending, id)
		h.pendingMu.Unlock()
		// Best-effort abort notification to cancel in-flight AbortController in host.mjs
		if abortBytes, merr := json.Marshal(map[string]any{
			"method": "abort",
			"params": map[string]any{"id": id},
		}); merr == nil {
			h.writeMu.Lock()
			_, _ = in.Write(append(abortBytes, '\n'))
			h.writeMu.Unlock()
		}
		return ctx.Err()
	}
}

// Running reports whether the JS plugin host subprocess is currently running.
func (h *Host) Running() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	ok := h.cmd != nil && h.stdin != nil
	h.mu.Unlock()
	return ok
}

// Load instructs the JS host to load the given active plugin entries and returns their discovered tools, providers & hooks.
func (h *Host) Load(ctx context.Context, items []hostLoadItem, cfg HostLoadConfig) ([]LoadedPlugin, error) {
	if len(items) == 0 {
		h.Stop()
		return nil, nil
	}
	cctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	var resp struct {
		Loaded []LoadedPlugin `json:"loaded"`
	}
	err := h.Call(cctx, "load", map[string]any{
		"lineMax":         maxWireLineBytes,
		"directory":       h.workDir,
		"authPath":        cfg.AuthPath,
		"config":          cfg.GlobalConfig,
		"prefer":          cfg.Prefer,
		"providerOptions": cfg.ProviderOptions,
		"plugins":         items,
	}, &resp)
	if err != nil {
		return nil, err
	}
	return resp.Loaded, nil
}
