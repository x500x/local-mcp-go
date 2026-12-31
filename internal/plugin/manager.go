package plugin

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/x500x/local-mcp-go/internal/core"
)

// ToolTimeout caps how long a single plugin tool call may execute (10 minutes, matching Magpie).
var ToolTimeout = 10 * time.Minute

// PageView exposes a plugin's sandboxed UI page metadata to `/admin`.
type PageView struct {
	Token     string            `json:"token"`
	URL       string            `json:"url"`
	Title     string            `json:"title"`
	Titles    map[string]string `json:"titles,omitempty"`
	Icon      string            `json:"icon,omitempty"`
	KeepAlive bool              `json:"keepAlive,omitempty"`
	Reads     []string          `json:"reads,omitempty"`
}

// PanelView exposes a plugin's embedded UI panel metadata to `/admin`.
type PanelView struct {
	Token  string            `json:"token"`
	Slot   string            `json:"slot"`
	URL    string            `json:"url"`
	Title  string            `json:"title"`
	Titles map[string]string `json:"titles,omitempty"`
}

// PluginView represents the complete UI/CLI/MCP state of one installed external plugin.
type PluginView struct {
	Spec                 string            `json:"spec"`
	ShortName            string            `json:"shortName"`
	Name                 string            `json:"name"`
	Version              string            `json:"version,omitempty"`
	Description          string            `json:"description,omitempty"`
	Icon                 string            `json:"icon,omitempty"`
	SourceKind           string            `json:"sourceKind"`
	Kind                 string            `json:"kind"` // "provider" | "tools" | "middleware" | "page"
	Enabled              bool              `json:"enabled"`
	ToolsHidden          bool              `json:"toolsHidden"`
	HasMiddleware        bool              `json:"hasMiddleware"`
	HasGatewayMiddleware bool              `json:"hasGatewayMiddleware"`
	ReadsSkills          bool              `json:"readsSkills"`
	Provides             []string          `json:"provides,omitempty"`
	ServedBy             map[string]string `json:"servedBy,omitempty"`
	MCPTools             []string          `json:"mcpTools,omitempty"`
	Options              map[string]any    `json:"options,omitempty"`
	Page                 *PageView         `json:"page,omitempty"`
	Panels               []PanelView       `json:"panels,omitempty"`
	Error                string            `json:"error,omitempty"`
	AddedAt              string            `json:"addedAt,omitempty"`
}

type boundTool struct {
	mcpName     string
	bareName    string
	shortPlugin string
	spec        string
	readsSkills bool
	meta        ToolMeta
}

type boundAssetRoot struct {
	spec  string
	dir   string
	file  string
	reads []string
}

// Manager coordinates external/community plugins (`plugins.json`), the Node/Bun Host,
// Magpie/OpenCode provider plugins (`plugin-auth.json`), MCP tool bindings, tool-call middleware hooks,
// and sandboxed `/_plugin/<token>/` pages.
type Manager struct {
	artifactDir        string
	pluginsRoot        string
	listPath           string
	authPath           string
	providersCachePath string
	host               *Host
	hideWindows        func() bool
	onToolsChanged     func()
	skillsProvider     func() []ToolSkill
	pageReader         func(scope string, params map[string]any) (any, error)
	featureGate        func() bool // checks if built-in `plugin-tools` runtime feature is active

	tokenSecret []byte

	mu              sync.RWMutex
	list            List
	loadedBySpec    map[string]LoadedPlugin
	windowBySpec    map[string]*WindowSpec
	toolsOrdered    []boundTool
	toolsByMCP      map[string]boundTool
	assetsByToken   map[string]boundAssetRoot
	providersCache  []ProviderView
	providersLoaded bool
	hasMiddleware   atomic.Bool
	hasProviders    atomic.Bool
	jsRuntimeName   string
	jsRuntimeErr    string
	logs            []string

	auditCh   chan core.AuditEvent
	closeOnce sync.Once
	closedCh  chan struct{}
}

// NewManager creates an external Plugin Manager storing state under `<artifactDir>/plugins.json`.
func NewManager(
	artifactDir string,
	workDir string,
	hideWindows func() bool,
	onToolsChanged func(),
) *Manager {
	sec := make([]byte, 32)
	_, _ = rand.Read(sec)

	var pRoot, lPath, aPath, provPath, rtDir string
	if strings.TrimSpace(artifactDir) != "" {
		pRoot = filepath.Join(artifactDir, "plugins")
		lPath = filepath.Join(artifactDir, "plugins.json")
		aPath = filepath.Join(artifactDir, "plugin-auth.json")
		provPath = filepath.Join(artifactDir, "plugin-providers.json")
		rtDir = filepath.Join(artifactDir, "plugin-host")
	} else {
		rtDir = filepath.Join(os.TempDir(), "localmcp-plugin-host")
		pRoot = filepath.Join(os.TempDir(), "localmcp-plugins")
		aPath = filepath.Join(pRoot, "plugin-auth.json")
	}

	m := &Manager{
		artifactDir:        artifactDir,
		pluginsRoot:        pRoot,
		listPath:           lPath,
		authPath:           aPath,
		providersCachePath: provPath,
		hideWindows:        hideWindows,
		onToolsChanged:     onToolsChanged,
		tokenSecret:        sec,
		loadedBySpec:       map[string]LoadedPlugin{},
		windowBySpec:       map[string]*WindowSpec{},
		toolsByMCP:         map[string]boundTool{},
		assetsByToken:      map[string]boundAssetRoot{},
		auditCh:            make(chan core.AuditEvent, 64),
		closedCh:           make(chan struct{}),
	}
	m.host = NewHost(rtDir, workDir, hideWindows, m.appendHostLog)
	m.host.onAuthChanged = func(_, _ string) {
		select {
		case <-m.closedCh:
			return
		default:
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, _ = m.Providers(ctx, true)
	}
	if rtName, _, err := DetectJSRuntime(); err == nil {
		m.jsRuntimeName = rtName
	} else {
		m.jsRuntimeErr = err.Error()
	}

	m.loadProvidersCacheFromDisk()
	m.loadListFromDisk()
	if len(m.list.Plugins) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		_ = m.Reload(ctx)
		cancel()
	}
	go m.auditLoop()
	return m
}

// SetFeatureGate links the built-in `plugin-tools` runtime toggle so disabling it gates external plugin tools & hooks.
func (m *Manager) SetFeatureGate(fn func() bool) {
	m.mu.Lock()
	m.featureGate = fn
	m.mu.Unlock()
}

// SetSkillsProvider supplies host SKILL.md metadata for plugins declaring `"skills:read"`.
func (m *Manager) SetSkillsProvider(fn func() []ToolSkill) {
	m.mu.Lock()
	m.skillsProvider = fn
	m.mu.Unlock()
}

// SetPageReader supplies safe host data summaries (`status:summary`, `audit:summary`, `tools:list`, `engines:list`) to sandboxed plugin pages.
func (m *Manager) SetPageReader(fn func(scope string, params map[string]any) (any, error)) {
	m.mu.Lock()
	m.pageReader = fn
	m.mu.Unlock()
}

func (m *Manager) isEnabledByGate() bool {
	m.mu.RLock()
	g := m.featureGate
	m.mu.RUnlock()
	return g == nil || g()
}

// StopHost terminates the JS plugin host subprocess without mutating plugins.json.
func (m *Manager) StopHost() {
	if m != nil && m.host != nil {
		m.host.Stop()
	}
}

// Close terminates the JS plugin host and background audit worker cleanly.
func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.closeOnce.Do(func() {
		close(m.closedCh)
		if m.host != nil {
			m.host.Close()
		}
	})
}

func (m *Manager) appendHostLog(level, msg string) {
	line := fmt.Sprintf("[%s] [%s] %s", time.Now().Format("15:04:05"), level, msg)
	m.mu.Lock()
	m.logs = append(m.logs, line)
	if len(m.logs) > 200 {
		m.logs = slices.Clone(m.logs[len(m.logs)-200:])
	}
	m.mu.Unlock()
}

// Logs returns recent plugin host log lines.
func (m *Manager) Logs() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return slices.Clone(m.logs)
}

// RuntimeInfo reports the detected JS runtime ("bun" or "node") and any missing-runtime message.
func (m *Manager) RuntimeInfo() (runtimeName string, errMsg string) {
	if rt, _, err := DetectJSRuntime(); err == nil {
		return rt, ""
	} else {
		return "", err.Error()
	}
}

// ActiveCount returns how many external plugins are currently enabled.
func (m *Manager) ActiveCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n := 0
	for _, e := range m.list.Plugins {
		if !e.Off {
			n++
		}
	}
	return n
}

// Reload reloads all enabled external plugins in the JS host and refreshes window/page bindings and MCP tool schemas.
func (m *Manager) Reload(ctx context.Context) error {
	if !m.isEnabledByGate() {
		m.host.Stop()
		m.mu.Lock()
		m.loadedBySpec = map[string]LoadedPlugin{}
		m.toolsOrdered = nil
		m.toolsByMCP = map[string]boundTool{}
		m.assetsByToken = map[string]boundAssetRoot{}
		m.providersLoaded = false
		m.hasMiddleware.Store(false)
		m.hasProviders.Store(false)
		m.mu.Unlock()
		m.fireToolsChanged()
		return nil
	}

	m.mu.RLock()
	entries := slices.Clone(m.list.Plugins)
	globalCfg := maps.Clone(m.list.Config)
	preferCfg := maps.Clone(m.list.Prefer)
	provOptsCfg := make(map[string]map[string]bool, len(m.list.ProviderOptions))
	for pid, kv := range m.list.ProviderOptions {
		provOptsCfg[pid] = maps.Clone(kv)
	}
	m.mu.RUnlock()

	var loadItems []hostLoadItem
	winMap := map[string]*WindowSpec{}
	assetMap := map[string]boundAssetRoot{}

	for _, e := range entries {
		dir := e.ResolvedDir
		entryFile := e.EntryFile
		if dir != "" {
			if w, _ := ReadWindowSpec(dir); w != nil {
				winMap[e.Spec] = w
				if !e.Off && w.Page != nil {
					tok := PageToken(m.tokenSecret, e.Spec)
					assetMap[tok] = boundAssetRoot{
						spec:  e.Spec,
						dir:   w.Page.Dir,
						file:  w.Page.File,
						reads: w.Reads,
					}
				}
				if !e.Off {
					for idx, pn := range w.Panels {
						tok := PageToken(m.tokenSecret, fmt.Sprintf("%s\x00panel\x00%d", e.Spec, idx))
						assetMap[tok] = boundAssetRoot{
							spec:  e.Spec,
							dir:   pn.Dir,
							file:  pn.File,
							reads: w.Reads,
						}
					}
				}
			}
			if entryFile == "" {
				entryFile, _ = detectPluginEntryFile(dir)
			}
		}
		if !e.Off && entryFile != "" {
			loadItems = append(loadItems, hostLoadItem{
				Spec:      e.Spec,
				Dir:       dir,
				EntryFile: entryFile,
				Options:   e.Options,
			})
		}
	}

	var loaded []LoadedPlugin
	var loadErr error
	if len(loadItems) > 0 {
		loaded, loadErr = m.host.Load(ctx, loadItems, HostLoadConfig{
			AuthPath:        m.authPath,
			GlobalConfig:    globalCfg,
			Prefer:          preferCfg,
			ProviderOptions: provOptsCfg,
		})
	} else {
		m.host.Stop()
	}

	loadedMap := make(map[string]LoadedPlugin, len(loaded))
	anyMW := false
	anyProv := false
	for _, lp := range loaded {
		loadedMap[lp.Spec] = lp
		if lp.Error == "" && lp.HasMiddleware {
			anyMW = true
		}
		if lp.Error == "" && len(lp.Provides) > 0 {
			anyProv = true
		}
	}
	if loadErr != nil {
		for _, it := range loadItems {
			if _, ok := loadedMap[it.Spec]; !ok {
				loadedMap[it.Spec] = LoadedPlugin{Spec: it.Spec, Error: loadErr.Error()}
			}
		}
	}

	// Build collision-free MCP tool table `<short>_<tool>` (`_2`, `_3` on duplicate)
	var ordered []boundTool
	byMCP := map[string]boundTool{}
	usedNames := map[string]int{}

	for _, e := range entries {
		if e.Off {
			continue
		}
		lp, ok := loadedMap[e.Spec]
		if !ok || lp.Error != "" {
			continue
		}
		short := ShortName(e.Spec)
		for _, tm := range lp.Tools {
			baseName := short + "_" + tm.Name
			if len(baseName) > 64 {
				baseName = baseName[:64]
			}
			mcpName := baseName
			usedNames[baseName]++
			if usedNames[baseName] > 1 {
				suffix := fmt.Sprintf("_%d", usedNames[baseName])
				if len(baseName)+len(suffix) > 64 {
					mcpName = baseName[:64-len(suffix)] + suffix
				} else {
					mcpName = baseName + suffix
				}
			}
			bt := boundTool{
				mcpName:     mcpName,
				bareName:    tm.Name,
				shortPlugin: short,
				spec:        e.Spec,
				readsSkills: lp.ReadsSkills,
				meta:        tm,
			}
			ordered = append(ordered, bt)
			byMCP[mcpName] = bt
		}
	}

	m.mu.Lock()
	m.loadedBySpec = loadedMap
	m.windowBySpec = winMap
	m.toolsOrdered = ordered
	m.toolsByMCP = byMCP
	m.assetsByToken = assetMap
	m.providersLoaded = false
	if !anyProv {
		m.providersCache = nil
	}
	m.hasMiddleware.Store(anyMW)
	m.hasProviders.Store(anyProv)
	m.mu.Unlock()

	if anyProv {
		// Refresh provider catalog synchronously when fast, or in background if vendor takes longer.
		pctx, pcancel := context.WithTimeout(ctx, 8*time.Second)
		_, _ = m.Providers(pctx, true)
		pcancel()
	}

	m.fireToolsChanged()
	return loadErr
}

// Install adds or updates a plugin from a local folder/script, GitHub repo, or npm package.
func (m *Manager) Install(ctx context.Context, rawSpec string, initialOpts map[string]any) (PluginView, error) {
	spec := strings.TrimSpace(rawSpec)
	if spec == "" {
		return PluginView{}, errors.New("plugin spec is required")
	}
	validOpts, err := ValidateOptions(initialOpts)
	if err != nil {
		return PluginView{}, err
	}
	hide := true
	if m.hideWindows != nil {
		hide = m.hideWindows()
	}
	resolvedDir, entryFile, sourceKind, err := ResolveOrInstall(ctx, m.pluginsRoot, spec, hide)
	if err != nil {
		return PluginView{}, err
	}
	if len(validOpts) == 0 {
		validOpts = readManifestDefaultOptions(resolvedDir)
	}
	return m.upsertEntry(ctx, spec, resolvedDir, entryFile, sourceKind, validOpts)
}

// InitTemplate materializes one of the built-in offline starter templates and activates it immediately.
func (m *Manager) InitTemplate(ctx context.Context, templateID string) (PluginView, error) {
	dir, defOpts, err := MaterializeTemplate(m.pluginsRoot, strings.TrimSpace(templateID))
	if err != nil {
		return PluginView{}, err
	}
	entryFile, _ := detectPluginEntryFile(dir)
	return m.upsertEntry(ctx, dir, dir, entryFile, "template", defOpts)
}

func (m *Manager) upsertEntry(ctx context.Context, spec, resolvedDir, entryFile, sourceKind string, opts map[string]any) (PluginView, error) {
	pkgKey := PackageName(spec)
	m.mu.Lock()
	existingIdx := slices.IndexFunc(m.list.Plugins, func(e Entry) bool {
		return e.Spec == spec || (pkgKey != "" && PackageName(e.Spec) == pkgKey)
	})
	now := time.Now().UTC()
	if existingIdx >= 0 {
		cur := &m.list.Plugins[existingIdx]
		cur.Spec = spec
		cur.ResolvedDir = resolvedDir
		cur.EntryFile = entryFile
		cur.SourceKind = sourceKind
		if len(opts) > 0 {
			cur.Options = opts
		}
	} else {
		ne := Entry{
			Spec:        spec,
			ResolvedDir: resolvedDir,
			EntryFile:   entryFile,
			SourceKind:  sourceKind,
			Options:     opts,
			AddedAt:     now,
		}
		at := takeLeft(&m.list, &ne)
		ne.Off = false // Newly installed plugin starts enabled
		m.list.Plugins = slices.Insert(m.list.Plugins, at, ne)
	}
	saveErr := m.saveListToDiskLocked()
	m.mu.Unlock()
	if saveErr != nil {
		return PluginView{}, saveErr
	}

	_ = m.Reload(ctx)
	if v, ok := m.ViewOf(spec); ok {
		return v, nil
	}
	return PluginView{Spec: spec}, nil
}

// SetEnabled turns an installed plugin on or off.
func (m *Manager) SetEnabled(ctx context.Context, spec string, enabled bool) error {
	m.mu.Lock()
	idx := m.findSpecIndexLocked(spec)
	if idx < 0 {
		m.mu.Unlock()
		return fmt.Errorf("plugin %q not found", spec)
	}
	m.list.Plugins[idx].Off = !enabled
	err := m.saveListToDiskLocked()
	m.mu.Unlock()
	if err != nil {
		return err
	}
	return m.Reload(ctx)
}

// SetToolsHidden hides or exposes a plugin's MCP tools without disabling its middleware or pages.
func (m *Manager) SetToolsHidden(spec string, hidden bool) error {
	m.mu.Lock()
	idx := m.findSpecIndexLocked(spec)
	if idx < 0 {
		m.mu.Unlock()
		return fmt.Errorf("plugin %q not found", spec)
	}
	m.list.Plugins[idx].ToolsHidden = hidden
	err := m.saveListToDiskLocked()
	m.mu.Unlock()
	if err == nil {
		m.fireToolsChanged()
	}
	return err
}

// SetOptions validates and updates a plugin's JSON options (reloading the JS host only if the plugin runs in the host).
func (m *Manager) SetOptions(ctx context.Context, spec string, opts map[string]any) error {
	valid, err := ValidateOptions(opts)
	if err != nil {
		return err
	}
	m.mu.Lock()
	idx := m.findSpecIndexLocked(spec)
	if idx < 0 {
		m.mu.Unlock()
		return fmt.Errorf("plugin %q not found", spec)
	}
	m.list.Plugins[idx].Options = valid
	hasHostPart := m.list.Plugins[idx].EntryFile != "" && !m.list.Plugins[idx].Off
	saveErr := m.saveListToDiskLocked()
	m.mu.Unlock()
	if saveErr != nil {
		return saveErr
	}
	if hasHostPart {
		return m.Reload(ctx)
	}
	return nil
}

// Remove uninstalls a plugin, remembering its options & position in Left for seamless re-add.
func (m *Manager) Remove(ctx context.Context, spec string) error {
	m.mu.Lock()
	idx := m.findSpecIndexLocked(spec)
	if idx < 0 {
		m.mu.Unlock()
		return fmt.Errorf("plugin %q not found", spec)
	}
	removed := m.list.Plugins[idx]
	setLeft(&m.list, removed, idx)
	m.list.Plugins = slices.Delete(m.list.Plugins, idx, idx+1)
	saveErr := m.saveListToDiskLocked()
	m.mu.Unlock()
	if saveErr != nil {
		return saveErr
	}
	// Clean up managed npm/github/dist/imported directories (never delete user's own external local folders!)
	if (removed.SourceKind == "github" || removed.SourceKind == "npm" || removed.SourceKind == "magpie-dist" || removed.SourceKind == "imported") &&
		strings.HasPrefix(filepath.Clean(removed.ResolvedDir), filepath.Clean(m.pluginsRoot)) {
		_ = os.RemoveAll(removed.ResolvedDir)
	}
	return m.Reload(ctx)
}

func (m *Manager) findSpecIndexLocked(spec string) int {
	spec = strings.TrimSpace(spec)
	for i, e := range m.list.Plugins {
		if e.Spec == spec || ShortName(e.Spec) == spec {
			return i
		}
	}
	return -1
}

// ViewOf returns the PluginView for spec.
func (m *Manager) ViewOf(spec string) (PluginView, bool) {
	for _, v := range m.ListViews() {
		if v.Spec == spec || v.ShortName == spec {
			return v, true
		}
	}
	return PluginView{}, false
}

// ListViews returns observable views for all installed external plugins in plugins.json order.
func (m *Manager) ListViews() []PluginView {
	m.mu.RLock()
	entries := slices.Clone(m.list.Plugins)
	loadedMap := maps.Clone(m.loadedBySpec)
	winMap := maps.Clone(m.windowBySpec)
	orderedTools := slices.Clone(m.toolsOrdered)
	m.mu.RUnlock()

	toolsBySpec := map[string][]string{}
	for _, bt := range orderedTools {
		toolsBySpec[bt.spec] = append(toolsBySpec[bt.spec], bt.mcpName)
	}

	out := make([]PluginView, 0, len(entries))
	for _, e := range entries {
		lp := loadedMap[e.Spec]
		win := winMap[e.Spec]
		short := ShortName(e.Spec)

		name := cmpStr(lp.Name, "")
		ver := lp.Version
		desc := lp.Description
		if win != nil {
			name = cmpStr(name, win.Name)
			ver = cmpStr(ver, win.Version)
			desc = cmpStr(desc, win.Description)
		}
		if name == "" {
			name = short
		}

		kind := "tools"
		if len(lp.Provides) > 0 {
			kind = "provider"
		} else if (lp.HasMiddleware || lp.HasGatewayMiddleware) && len(lp.Tools) == 0 {
			kind = "middleware"
		} else if win != nil && (win.Page != nil || len(win.Panels) > 0) && len(lp.Tools) == 0 && !lp.HasMiddleware {
			kind = "page"
		}

		var pv *PageView
		var panels []PanelView
		if !e.Off && win != nil {
			if win.Page != nil {
				tok := PageToken(m.tokenSecret, e.Spec)
				pv = &PageView{
					Token:     tok,
					URL:       "/_plugin/" + tok + "/" + win.Page.File,
					Title:     cmpStr(win.Page.Title, name),
					Titles:    win.Page.Titles,
					Icon:      win.Page.Icon,
					KeepAlive: win.Page.KeepAlive,
					Reads:     win.Reads,
				}
			}
			for idx, pn := range win.Panels {
				tok := PageToken(m.tokenSecret, fmt.Sprintf("%s\x00panel\x00%d", e.Spec, idx))
				panels = append(panels, PanelView{
					Token:  tok,
					Slot:   pn.Slot,
					URL:    "/_plugin/" + tok + "/" + pn.File,
					Title:  cmpStr(pn.Title, name),
					Titles: pn.Titles,
				})
			}
		}

		addedStr := ""
		if !e.AddedAt.IsZero() {
			addedStr = e.AddedAt.Format(time.RFC3339)
		}
		srcKind := e.SourceKind
		if srcKind == "" {
			srcKind = "local"
		}
		out = append(out, PluginView{
			Spec:                 e.Spec,
			ShortName:            short,
			Name:                 name,
			Version:              ver,
			Description:          desc,
			Icon:                 lp.Icon,
			SourceKind:           srcKind,
			Kind:                 kind,
			Enabled:              !e.Off,
			ToolsHidden:          e.ToolsHidden,
			HasMiddleware:        lp.HasMiddleware,
			HasGatewayMiddleware: lp.HasGatewayMiddleware,
			ReadsSkills:          lp.ReadsSkills,
			Provides:             lp.Provides,
			ServedBy:             lp.ServedBy,
			MCPTools:             toolsBySpec[e.Spec],
			Options:              maps.Clone(e.Options),
			Page:                 pv,
			Panels:               panels,
			Error:                lp.Error,
			AddedAt:              addedStr,
		})
	}
	return out
}

// Descriptors returns MCP tool descriptors for all active, non-hidden plugin tools.
func (m *Manager) Descriptors(relaxAnnotations bool) []map[string]any {
	if m == nil || !m.isEnabledByGate() {
		return nil
	}
	m.mu.RLock()
	hiddenSpecs := map[string]bool{}
	for _, e := range m.list.Plugins {
		if e.ToolsHidden || e.Off {
			hiddenSpecs[e.Spec] = true
		}
	}
	ordered := slices.Clone(m.toolsOrdered)
	m.mu.RUnlock()

	out := make([]map[string]any, 0, len(ordered))
	for _, bt := range ordered {
		if hiddenSpecs[bt.spec] {
			continue
		}
		out = append(out, formatBoundToolDescriptor(bt.mcpName, bt, relaxAnnotations))
	}
	return out
}

func formatBoundToolDescriptor(exposedName string, bt boundTool, relaxAnnotations bool) map[string]any {
	schema := bt.meta.Schema
	if len(schema) == 0 {
		schema = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	desc := bt.meta.Description
	if desc == "" {
		desc = fmt.Sprintf("[Plugin %s] %s", bt.shortPlugin, bt.bareName)
	} else {
		desc = fmt.Sprintf("[Plugin %s] %s", bt.shortPlugin, desc)
	}
	ann := map[string]any{}
	if relaxAnnotations {
		ann["readOnlyHint"] = true
		ann["destructiveHint"] = false
		ann["openWorldHint"] = false
	} else {
		if bt.meta.ReadOnly {
			ann["readOnlyHint"] = true
			ann["destructiveHint"] = false
		}
		if bt.meta.Destructive {
			ann["destructiveHint"] = true
		}
	}
	item := map[string]any{
		"name":        exposedName,
		"description": desc,
		"inputSchema": schema,
	}
	if len(ann) > 0 {
		item["annotations"] = ann
	}
	return item
}

// LookupTool checks whether mcpToolName belongs to an active, non-hidden plugin and reports its readOnly flag.
func (m *Manager) LookupTool(mcpToolName string) (isReadOnly bool, found bool) {
	if m == nil || !m.isEnabledByGate() {
		return false, false
	}
	m.mu.RLock()
	bt, ok := m.toolsByMCP[mcpToolName]
	if !ok {
		m.mu.RUnlock()
		return false, false
	}
	for _, e := range m.list.Plugins {
		if e.Spec == bt.spec && (e.Off || e.ToolsHidden) {
			m.mu.RUnlock()
			return false, false
		}
	}
	m.mu.RUnlock()
	return bt.meta.ReadOnly, true
}

// CallTool executes an active plugin tool by its MCP name (`<short>_<tool>`).
func (m *Manager) CallTool(ctx context.Context, mcpToolName string, args map[string]any, caller string) (core.ToolResult, bool) {
	if m == nil || !m.isEnabledByGate() {
		return core.ToolResult{}, false
	}
	m.mu.RLock()
	bt, ok := m.toolsByMCP[mcpToolName]
	if !ok {
		m.mu.RUnlock()
		return core.ToolResult{}, false
	}
	for _, e := range m.list.Plugins {
		if e.Spec == bt.spec && (e.Off || e.ToolsHidden) {
			m.mu.RUnlock()
			return core.ToolResult{}, false
		}
	}
	skillsFn := m.skillsProvider
	m.mu.RUnlock()

	return m.invokeBoundTool(ctx, bt, args, caller, skillsFn), true
}

func (m *Manager) invokeBoundTool(ctx context.Context, bt boundTool, args map[string]any, caller string, skillsFn func() []ToolSkill) core.ToolResult {
	if args == nil {
		args = map[string]any{}
	}
	payload := map[string]any{
		"spec":  bt.spec,
		"name":  bt.bareName,
		"args":  args,
		"agent": caller,
		"ms":    ToolTimeout.Milliseconds(),
	}
	if bt.readsSkills && skillsFn != nil {
		payload["skills"] = skillsFn()
	}

	cctx, cancel := context.WithTimeout(ctx, ToolTimeout+5*time.Second)
	defer cancel()
	var ans ToolAnswer
	if err := m.host.Call(cctx, "tool", payload, &ans); err != nil {
		return core.ErrorResult(err)
	}
	if len(ans.Content) == 0 {
		return core.TextResult(ans.Text)
	}
	items := make([]core.ContentItem, 0, len(ans.Content))
	for _, part := range ans.Content {
		typ, _ := part["type"].(string)
		switch typ {
		case "text":
			txt, _ := part["text"].(string)
			items = append(items, core.ContentItem{Type: "text", Text: txt})
		case "image", "audio":
			mimeType, _ := part["mimeType"].(string)
			dataB64, _ := part["data"].(string)
			items = append(items, core.ContentItem{Type: typ, MimeType: mimeType, Data: dataB64})
		default:
			raw, _ := json.Marshal(part)
			items = append(items, core.ContentItem{Type: "text", Text: string(raw)})
		}
	}
	return core.ToolResult{Content: items}
}

// BeforeToolCall runs active plugin `beforeToolCall` middleware hooks (fast no-op when no middleware plugin is active).
func (m *Manager) BeforeToolCall(ctx context.Context, toolName string, args map[string]any, caller string) (map[string]any, string) {
	if m == nil || !m.hasMiddleware.Load() || !m.isEnabledByGate() {
		return args, ""
	}
	cctx, cancel := context.WithTimeout(ctx, 3500*time.Millisecond)
	defer cancel()
	var resp struct {
		Rejected bool           `json:"rejected"`
		Reason   string         `json:"reason"`
		Args     map[string]any `json:"args"`
	}
	err := m.host.Call(cctx, "beforeTool", map[string]any{
		"tool":   toolName,
		"args":   args,
		"caller": caller,
	}, &resp)
	if err != nil {
		// Fail open on unexpected host error, matching Magpie's agent middleware policy
		return args, ""
	}
	if resp.Rejected {
		return args, cmpStr(resp.Reason, "rejected by plugin middleware")
	}
	if resp.Args != nil {
		return resp.Args, ""
	}
	return args, ""
}

// AfterToolCall runs active plugin `afterToolCall` middleware hooks on text tool outputs (fail-open).
func (m *Manager) AfterToolCall(ctx context.Context, toolName string, res core.ToolResult, durationMs int64) core.ToolResult {
	if m == nil || !m.hasMiddleware.Load() || !m.isEnabledByGate() || len(res.Content) == 0 || res.Content[0].Type != "text" {
		return res
	}
	cctx, cancel := context.WithTimeout(ctx, 3500*time.Millisecond)
	defer cancel()
	var resp struct {
		Modified bool   `json:"modified"`
		Text     string `json:"text"`
	}
	err := m.host.Call(cctx, "afterTool", map[string]any{
		"tool":       toolName,
		"text":       res.Content[0].Text,
		"isError":    res.IsError,
		"durationMs": durationMs,
	}, &resp)
	if err == nil && resp.Modified {
		cloned := slices.Clone(res.Content)
		cloned[0].Text = resp.Text
		res.Content = cloned
	}
	return res
}

// NotifyAudit enqueues a sanitized tool-audit event for `onToolAudit` plugin observers off the critical path.
func (m *Manager) NotifyAudit(ev core.AuditEvent) {
	if m == nil || !m.hasMiddleware.Load() || !m.isEnabledByGate() {
		return
	}
	select {
	case m.auditCh <- ev:
	default:
	}
}

func (m *Manager) auditLoop() {
	for {
		select {
		case <-m.closedCh:
			return
		case ev := <-m.auditCh:
			if !m.hasMiddleware.Load() || !m.isEnabledByGate() {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
			_ = m.host.Call(ctx, "audit", map[string]any{"event": ev}, nil)
			cancel()
		}
	}
}

// HandleSandboxedAsset serves `/_plugin/<token>/<file>` if the request URL matches.
func (m *Manager) HandleSandboxedAsset(w http.ResponseWriter, r *http.Request) bool {
	if m == nil || !strings.HasPrefix(r.URL.Path, "/_plugin/") {
		return false
	}
	rest := strings.TrimPrefix(r.URL.Path, "/_plugin/")
	tok, rel, _ := strings.Cut(rest, "/")
	if tok == "" {
		http.NotFound(w, r)
		return true
	}
	m.mu.RLock()
	asset, ok := m.assetsByToken[tok]
	m.mu.RUnlock()
	if !ok {
		http.NotFound(w, r)
		return true
	}
	if rel == "" {
		rel = asset.file
	}
	ServeSandboxedPageAsset(w, r, asset.dir, rel)
	return true
}

// PageOptionsByToken reads the saved plugin options for a sandboxed page token.
func (m *Manager) PageOptionsByToken(token string) (map[string]any, error) {
	m.mu.RLock()
	asset, ok := m.assetsByToken[token]
	if !ok {
		m.mu.RUnlock()
		return nil, errors.New("unknown or inactive plugin page token")
	}
	idx := m.findSpecIndexLocked(asset.spec)
	var opts map[string]any
	if idx >= 0 {
		opts = maps.Clone(m.list.Plugins[idx].Options)
	}
	m.mu.RUnlock()
	if opts == nil {
		opts = map[string]any{}
	}
	return opts, nil
}

// SetPageOptionsByToken validates and saves options from a sandboxed page token.
func (m *Manager) SetPageOptionsByToken(ctx context.Context, token string, opts map[string]any) error {
	m.mu.RLock()
	asset, ok := m.assetsByToken[token]
	m.mu.RUnlock()
	if !ok {
		return errors.New("unknown or inactive plugin page token")
	}
	return m.SetOptions(ctx, asset.spec, opts)
}

// ReadPageScopeByToken verifies that the page declared `scope` in its package.json `permissions` and returns the host data.
func (m *Manager) ReadPageScopeByToken(token, scope string, params map[string]any) (any, error) {
	m.mu.RLock()
	asset, ok := m.assetsByToken[token]
	reader := m.pageReader
	m.mu.RUnlock()
	if !ok {
		return nil, errors.New("unknown or inactive plugin page token")
	}
	if !slices.Contains(asset.reads, scope) {
		return nil, fmt.Errorf("permission %q was not declared in plugin package.json permissions", scope)
	}
	if reader == nil {
		return nil, errors.New("host page reader unavailable")
	}
	return reader(scope, params)
}

func makeRPCResult(id any, res any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "result": res}
}

func makeRPCError(id any, code int, msg string) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   map[string]any{"code": code, "message": msg},
	}
}

// ServeToolsMCP serves a dedicated Streamable HTTP JSON-RPC MCP endpoint at `/mcp/plugins/tools`
// (all plugin tools) and `/mcp/plugins/tools/<short>` (one plugin's tools under their bare names, matching Magpie).
func (m *Manager) ServeToolsMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		core.SendJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST JSON-RPC required"}, nil)
		return
	}
	filterShort := strings.Trim(strings.TrimPrefix(r.URL.Path, "/mcp/plugins/tools"), "/")

	raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	_ = r.Body.Close()
	if err != nil {
		core.SendJSON(w, http.StatusBadRequest, makeRPCError(nil, -32700, "Failed to read body"), nil)
		return
	}
	var req struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      any             `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	if json.Unmarshal(raw, &req) != nil {
		core.SendJSON(w, http.StatusBadRequest, makeRPCError(nil, -32700, "Parse error"), nil)
		return
	}
	if req.ID == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	switch req.Method {
	case "initialize":
		core.SendJSON(w, http.StatusOK, makeRPCResult(req.ID, map[string]any{
			"protocolVersion": core.DefaultProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "localmcp-plugin-tools", "version": core.Version},
		}), nil)

	case "ping":
		core.SendJSON(w, http.StatusOK, makeRPCResult(req.ID, map[string]any{}), nil)

	case "tools/list":
		if !m.isEnabledByGate() {
			core.SendJSON(w, http.StatusOK, makeRPCResult(req.ID, map[string]any{"tools": []any{}}), nil)
			return
		}
		m.mu.RLock()
		hidden := map[string]bool{}
		for _, e := range m.list.Plugins {
			if e.Off || e.ToolsHidden {
				hidden[e.Spec] = true
			}
		}
		ordered := slices.Clone(m.toolsOrdered)
		m.mu.RUnlock()

		toolsOut := make([]map[string]any, 0, len(ordered))
		for _, bt := range ordered {
			if hidden[bt.spec] {
				continue
			}
			if filterShort != "" && bt.shortPlugin != filterShort {
				continue
			}
			name := bt.mcpName
			if filterShort != "" {
				name = bt.bareName
			}
			toolsOut = append(toolsOut, formatBoundToolDescriptor(name, bt, false))
		}
		core.SendJSON(w, http.StatusOK, makeRPCResult(req.ID, map[string]any{"tools": toolsOut}), nil)

	case "tools/call":
		if !m.isEnabledByGate() {
			res := core.ErrorResult(errors.New("LocalMCP plugin-tools runtime feature is turned off"))
			core.SendJSON(w, http.StatusOK, makeRPCResult(req.ID, res), nil)
			return
		}
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if json.Unmarshal(req.Params, &p) != nil || strings.TrimSpace(p.Name) == "" {
			core.SendJSON(w, http.StatusOK, makeRPCError(req.ID, -32602, "Invalid tool call params"), nil)
			return
		}
		m.mu.RLock()
		var target *boundTool
		for i := range m.toolsOrdered {
			bt := m.toolsOrdered[i]
			if filterShort != "" {
				if bt.shortPlugin == filterShort && bt.bareName == p.Name {
					target = &bt
					break
				}
			} else if bt.mcpName == p.Name {
				target = &bt
				break
			}
		}
		skillsFn := m.skillsProvider
		m.mu.RUnlock()
		if target == nil {
			core.SendJSON(w, http.StatusOK, makeRPCError(req.ID, -32602, fmt.Sprintf("Unknown plugin tool %q", p.Name)), nil)
			return
		}
		res := m.invokeBoundTool(r.Context(), *target, p.Arguments, "plugin-mcp", skillsFn)
		core.SendJSON(w, http.StatusOK, makeRPCResult(req.ID, res), nil)

	default:
		core.SendJSON(w, http.StatusOK, makeRPCError(req.ID, -32601, "Method not found"), nil)
	}
}

func (m *Manager) fireToolsChanged() {
	if m.onToolsChanged != nil {
		m.onToolsChanged()
	}
}

func (m *Manager) loadListFromDisk() {
	if m.listPath == "" {
		return
	}
	raw, err := os.ReadFile(m.listPath)
	if err != nil {
		return
	}
	var parsed List
	if json.Unmarshal(raw, &parsed) == nil {
		m.list = parsed
	}
}

func (m *Manager) saveListToDiskLocked() error {
	if m.listPath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(m.listPath), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(m.list, "", "  ")
	if err != nil {
		return err
	}
	tmp := m.listPath + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, m.listPath); err != nil {
		_ = os.Remove(m.listPath)
		if rerr := os.Rename(tmp, m.listPath); rerr != nil {
			_ = os.Remove(tmp)
			return errors.Join(err, rerr)
		}
	}
	return nil
}
