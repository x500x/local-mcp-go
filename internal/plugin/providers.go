package plugin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// ProviderMethod describes one authentication method offered by a Magpie/OpenCode provider plugin.
type ProviderMethod struct {
	Index       int    `json:"index"`
	Type        string `json:"type"` // "oauth" | "api"
	Label       string `json:"label"`
	Placeholder string `json:"placeholder,omitempty"`
	HasPrompts  bool   `json:"hasPrompts,omitempty"`
}

// ProviderSwitch describes a boolean configuration switch declared by a provider plugin (`auth.options`).
type ProviderSwitch struct {
	Key          string            `json:"key"`
	Label        string            `json:"label"`
	Labels       map[string]string `json:"labels,omitempty"`
	Description  string            `json:"description,omitempty"`
	Descriptions map[string]string `json:"descriptions,omitempty"`
	Default      bool              `json:"default,omitempty"`
	Confirm      string            `json:"confirm,omitempty"`
	Value        bool              `json:"value"`
}

// ProviderAccount summarizes one signed-in account for a provider plugin (`plugin-auth.json`).
type ProviderAccount struct {
	Key       string `json:"key"`
	Type      string `json:"type"`
	AccountID string `json:"accountId,omitempty"`
	Hint      string `json:"hint,omitempty"`
}

// ProviderModel describes one model served by an installed Magpie/OpenCode provider plugin.
type ProviderModel struct {
	ID        string   `json:"id"`
	FullID    string   `json:"fullId"` // "<provider>/<id>"
	Name      string   `json:"name"`
	NPM       string   `json:"npm,omitempty"`
	URL       string   `json:"url,omitempty"`
	APIID     string   `json:"apiId,omitempty"`
	Context   int      `json:"context,omitempty"`
	Output    int      `json:"output,omitempty"`
	Reasoning bool     `json:"reasoning,omitempty"`
	Image     bool     `json:"image,omitempty"`
	ToolCall  bool     `json:"toolCall,omitempty"`
	Kind      string   `json:"kind"` // "chat" | "transcription" | "tts"
	Inputs    []string `json:"inputs,omitempty"`
	Outputs   []string `json:"outputs,omitempty"`
	Free      bool     `json:"free,omitempty"`
	Rate      float64  `json:"rate,omitempty"`
}

// ProviderView represents a model provider registered by an active Magpie/OpenCode plugin inside LocalMCP.
type ProviderView struct {
	ID               string            `json:"id"`
	Spec             string            `json:"spec"`
	Name             string            `json:"name"`
	NPM              string            `json:"npm,omitempty"`
	API              string            `json:"api,omitempty"`
	Icon             string            `json:"icon,omitempty"`
	Methods          []ProviderMethod  `json:"methods,omitempty"`
	Usage            bool              `json:"usage,omitempty"`
	Checkin          bool              `json:"checkin,omitempty"`
	Options          []ProviderSwitch  `json:"options,omitempty"`
	SignedIn         bool              `json:"signedIn"`
	HasStoredAccount bool              `json:"hasStoredAccount"`
	AuthType         string            `json:"authType,omitempty"`
	AccountID        string            `json:"accountId,omitempty"`
	FellBack         bool              `json:"fellBack,omitempty"`
	ListError        string            `json:"listError,omitempty"`
	Accounts         []ProviderAccount `json:"accounts,omitempty"`
	Models           []ProviderModel   `json:"models,omitempty"`
}

// PromptOption is one choice inside a `"select"` auth prompt.
type PromptOption struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Hint  string `json:"hint,omitempty"`
}

// AuthPrompt describes one interactive question asked by a provider plugin's sign-in method.
type AuthPrompt struct {
	Type        string         `json:"type"` // "text" | "select"
	Key         string         `json:"key"`
	Message     string         `json:"message"`
	Placeholder string         `json:"placeholder,omitempty"`
	Options     []PromptOption `json:"options,omitempty"`
}

// OAuthStartResult contains the browser authorization URL / device instructions for an OAuth plugin sign-in.
type OAuthStartResult struct {
	Session      string `json:"session"`
	URL          string `json:"url"`
	Instructions string `json:"instructions,omitempty"`
	Method       string `json:"method"` // "auto" | "code"
	Opened       bool   `json:"opened,omitempty"`
}

// AuthCompleteResult summarizes the completion of an OAuth or API-key plugin sign-in.
type AuthCompleteResult struct {
	OK       bool   `json:"ok"`
	Provider string `json:"provider,omitempty"`
	Account  string `json:"account,omitempty"`
	Error    string `json:"error,omitempty"`
}

// ProviderUsageResult holds quota / plan allowance info returned by a provider plugin's `auth.usage` hook.
type ProviderUsageResult struct {
	Plan    string           `json:"plan,omitempty"`
	User    string           `json:"user,omitempty"`
	Balance string           `json:"balance,omitempty"`
	Until   string           `json:"until,omitempty"`
	Error   string           `json:"error,omitempty"`
	Windows []map[string]any `json:"windows,omitempty"`
}

// ProviderCheckinResult holds daily check-in status returned by a provider plugin's `auth.checkin` hook.
type ProviderCheckinResult struct {
	Outcome string  `json:"outcome"`
	Credit  float64 `json:"credit,omitempty"`
	Streak  float64 `json:"streak,omitempty"`
	Message string  `json:"message,omitempty"`
}

// LocalEcosystemImportResult reports plugins and auth accounts imported from an existing local Magpie/OpenCode folder.
type LocalEcosystemImportResult struct {
	ScannedDirs      []string `json:"scannedDirs,omitempty"`
	ImportedPlugins  []string `json:"importedPlugins,omitempty"`
	ImportedAccounts []string `json:"importedAccounts,omitempty"`
}

func (m *Manager) loadProvidersCacheFromDisk() {
	if m.providersCachePath == "" {
		return
	}
	raw, err := os.ReadFile(m.providersCachePath)
	if err != nil {
		return
	}
	var cached []ProviderView
	if json.Unmarshal(raw, &cached) == nil && len(cached) > 0 {
		m.mu.Lock()
		m.providersCache = cached
		m.mu.Unlock()
	}
}

func (m *Manager) saveProvidersCacheToDisk(ps []ProviderView) {
	if m.providersCachePath == "" {
		return
	}
	if b, err := json.MarshalIndent(ps, "", "  "); err == nil {
		_ = os.MkdirAll(filepath.Dir(m.providersCachePath), 0o755)
		_ = os.WriteFile(m.providersCachePath, append(b, '\n'), 0o600)
	}
}

// CachedProviders returns the most recently discovered Magpie/OpenCode plugin providers without blocking on network I/O.
func (m *Manager) CachedProviders() []ProviderView {
	if m == nil || !m.isEnabledByGate() {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return slices.Clone(m.providersCache)
}

// Providers queries all active Magpie/OpenCode provider plugins for their sign-in state and model catalogs.
func (m *Manager) Providers(ctx context.Context, forceRefresh bool) ([]ProviderView, error) {
	if m == nil || !m.isEnabledByGate() {
		return nil, nil
	}
	if !forceRefresh {
		m.mu.RLock()
		hasProv := m.hasProviders.Load()
		cached := slices.Clone(m.providersCache)
		ready := m.providersLoaded
		m.mu.RUnlock()
		if !hasProv {
			return nil, nil
		}
		if ready {
			return cached, nil
		}
	}

	if !m.hasProviders.Load() {
		m.mu.Lock()
		m.providersCache = nil
		m.providersLoaded = true
		m.mu.Unlock()
		return nil, nil
	}

	cctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	var resp struct {
		Providers []ProviderView `json:"providers"`
	}
	if err := m.host.Call(cctx, "providers", map[string]any{}, &resp); err != nil {
		return m.CachedProviders(), err
	}

	// Preserve previous non-fallback model list if a vendor transiently failed (`fellBack: true`).
	m.mu.Lock()
	prevByID := make(map[string]ProviderView, len(m.providersCache))
	for _, p := range m.providersCache {
		prevByID[p.ID] = p
	}
	for i := range resp.Providers {
		cur := &resp.Providers[i]
		if prev, ok := prevByID[cur.ID]; ok && cur.FellBack && !prev.FellBack && len(prev.Models) > 0 {
			cur.Models = prev.Models
		}
	}
	m.providersCache = slices.Clone(resp.Providers)
	m.providersLoaded = true
	m.mu.Unlock()

	m.saveProvidersCacheToDisk(resp.Providers)
	return resp.Providers, nil
}

// NextAuthPrompt fetches the next interactive question for a provider sign-in method (or nil when ready to authorize).
func (m *Manager) NextAuthPrompt(ctx context.Context, provider string, method int, inputs map[string]any) (*AuthPrompt, error) {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var resp struct {
		Prompt *AuthPrompt `json:"prompt"`
	}
	err := m.host.Call(cctx, "prompt", map[string]any{
		"provider": strings.TrimSpace(provider),
		"method":   method,
		"inputs":   inputs,
	}, &resp)
	if err != nil {
		return nil, err
	}
	return resp.Prompt, nil
}

// AuthorizeOAuth starts a browser OAuth / device-code / desktop-import sign-in flow on a Magpie provider plugin.
func (m *Manager) AuthorizeOAuth(ctx context.Context, provider string, method int, inputs map[string]any, account string) (OAuthStartResult, error) {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var res OAuthStartResult
	err := m.host.Call(cctx, "authorize", map[string]any{
		"provider": strings.TrimSpace(provider),
		"method":   method,
		"inputs":   inputs,
		"account":  strings.TrimSpace(account),
	}, &res)
	return res, err
}

// CompleteOAuth finishes an OAuth / device-code sign-in session (polling or exchanging the authorization code)
// and refreshes the provider model catalog.
func (m *Manager) CompleteOAuth(ctx context.Context, session, code string) (AuthCompleteResult, error) {
	// Browser OAuth polling (e.g. WorkBuddy / Qoder / Devin) can wait up to 5 minutes for user approval.
	cctx, cancel := context.WithTimeout(ctx, 5*time.Minute+15*time.Second)
	defer cancel()
	var res AuthCompleteResult
	err := m.host.Call(cctx, "callback", map[string]any{
		"session": strings.TrimSpace(session),
		"code":    strings.TrimSpace(code),
	}, &res)
	if err != nil {
		return AuthCompleteResult{OK: false, Error: err.Error()}, err
	}
	if res.OK {
		rctx, rcancel := context.WithTimeout(context.Background(), 20*time.Second)
		_, _ = m.Providers(rctx, true)
		rcancel()
	}
	return res, nil
}

// SignInAPIKey authenticates a Magpie provider plugin using an API key and refreshes its model list.
func (m *Manager) SignInAPIKey(ctx context.Context, provider string, method int, key string, inputs map[string]any, account string) (AuthCompleteResult, error) {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var res AuthCompleteResult
	err := m.host.Call(cctx, "apiKey", map[string]any{
		"provider": strings.TrimSpace(provider),
		"method":   method,
		"key":      strings.TrimSpace(key),
		"inputs":   inputs,
		"account":  strings.TrimSpace(account),
	}, &res)
	if err != nil {
		return AuthCompleteResult{OK: false, Error: err.Error()}, err
	}
	if res.OK {
		rctx, rcancel := context.WithTimeout(context.Background(), 20*time.Second)
		_, _ = m.Providers(rctx, true)
		rcancel()
	}
	return res, nil
}

// SignOutProvider removes one signed-in account (or all accounts when account == "") for provider.
func (m *Manager) SignOutProvider(ctx context.Context, provider, account string) error {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := m.host.Call(cctx, "signOut", map[string]any{
		"provider": strings.TrimSpace(provider),
		"account":  strings.TrimSpace(account),
	}, nil); err != nil {
		return err
	}
	_, _ = m.Providers(ctx, true)
	return nil
}

// SetProviderOption toggles a provider switch (`auth.options` / `input.magpie.option(provider, key)`).
func (m *Manager) SetProviderOption(ctx context.Context, provider, key string, val bool) error {
	provider = strings.TrimSpace(provider)
	key = strings.TrimSpace(key)
	if provider == "" || key == "" {
		return errors.New("provider and option key are required")
	}
	m.mu.Lock()
	if m.list.ProviderOptions == nil {
		m.list.ProviderOptions = map[string]map[string]bool{}
	}
	if m.list.ProviderOptions[provider] == nil {
		m.list.ProviderOptions[provider] = map[string]bool{}
	}
	m.list.ProviderOptions[provider][key] = val
	optsCopy := make(map[string]map[string]bool, len(m.list.ProviderOptions))
	for pid, kv := range m.list.ProviderOptions {
		optsCopy[pid] = maps.Clone(kv)
	}
	saveErr := m.saveListToDiskLocked()
	m.mu.Unlock()
	if saveErr != nil {
		return saveErr
	}
	if m.host.Running() {
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		_ = m.host.Call(cctx, "setProviderOptions", map[string]any{"options": optsCopy}, nil)
		cancel()
		_, _ = m.Providers(ctx, true)
	}
	return nil
}

// SetPreferredPlugin chooses which installed plugin serves provider when multiple plugins register the same ID.
func (m *Manager) SetPreferredPlugin(ctx context.Context, provider, spec string) error {
	provider = strings.TrimSpace(provider)
	spec = strings.TrimSpace(spec)
	if provider == "" {
		return errors.New("provider ID is required")
	}
	m.mu.Lock()
	if m.list.Prefer == nil {
		m.list.Prefer = map[string]string{}
	}
	if spec == "" {
		delete(m.list.Prefer, provider)
	} else {
		m.list.Prefer[provider] = spec
	}
	prefCopy := maps.Clone(m.list.Prefer)
	saveErr := m.saveListToDiskLocked()
	m.mu.Unlock()
	if saveErr != nil {
		return saveErr
	}
	if m.host.Running() {
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		_ = m.host.Call(cctx, "setPrefer", map[string]any{"prefer": prefCopy}, nil)
		cancel()
		_, _ = m.Providers(ctx, true)
	}
	return nil
}

// ProviderUsage queries account quota/allowance usage via a provider plugin's `auth.usage` hook.
func (m *Manager) ProviderUsage(ctx context.Context, provider, account string) (ProviderUsageResult, error) {
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var res ProviderUsageResult
	err := m.host.Call(cctx, "usage", map[string]any{
		"provider": strings.TrimSpace(provider),
		"account":  strings.TrimSpace(account),
	}, &res)
	return res, err
}

// ProviderCheckin triggers daily check-in (`签到`) via a provider plugin's `auth.checkin` hook.
func (m *Manager) ProviderCheckin(ctx context.Context, provider, account string) (ProviderCheckinResult, error) {
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var res ProviderCheckinResult
	err := m.host.Call(cctx, "checkin", map[string]any{
		"provider": strings.TrimSpace(provider),
		"account":  strings.TrimSpace(account),
	}, &res)
	return res, err
}

// ServesModel reports whether any active, signed-in (or public keyless) Magpie provider plugin serves model
// (accepting either `<provider>/<modelId>` or bare `<modelId>`).
func (m *Manager) ServesModel(model string) bool {
	if m == nil || !m.isEnabledByGate() || !m.hasProviders.Load() {
		return false
	}
	clean := strings.TrimSpace(model)
	if clean == "" {
		return false
	}
	var wantProv, wantModel string
	if idx := strings.IndexByte(clean, '/'); idx > 0 {
		wantProv = clean[:idx]
		wantModel = clean[idx+1:]
	} else {
		wantModel = clean
	}
	for _, p := range m.CachedProviders() {
		if !p.SignedIn {
			continue
		}
		if wantProv != "" && p.ID != wantProv {
			continue
		}
		for _, pm := range p.Models {
			if pm.ID == wantModel || pm.FullID == clean {
				return true
			}
		}
		if wantProv != "" && p.ID == wantProv {
			return true
		}
	}
	return false
}

// ChatCompletions executes an OpenAI-compatible `/v1/chat/completions` request directly through
// LocalMCP's standalone Magpie provider plugin host (zero external Magpie installation needed).
func (m *Manager) ChatCompletions(ctx context.Context, payload map[string]any, account string) ([]byte, int, error) {
	if m == nil || !m.isEnabledByGate() {
		return nil, 0, errors.New("plugin runtime is disabled")
	}
	modelName, _ := payload["model"].(string)
	var resp struct {
		Status int    `json:"status"`
		Body   string `json:"body"`
	}
	err := m.host.Call(ctx, "providerChat", map[string]any{
		"model":   strings.TrimSpace(modelName),
		"account": strings.TrimSpace(account),
		"payload": payload,
	}, &resp)
	if err != nil {
		return nil, 0, err
	}
	status := resp.Status
	if status == 0 {
		status = http.StatusOK
	}
	return []byte(resp.Body), status, nil
}

// AudioTranscriptions executes an OpenAI-compatible `/v1/audio/transcriptions` speech-to-text call
// directly through LocalMCP's standalone Magpie provider plugin host (e.g. `workbuddy/workbuddy-transcribe`).
func (m *Manager) AudioTranscriptions(ctx context.Context, model, language, account string, wav []byte) (string, error) {
	if m == nil || !m.isEnabledByGate() {
		return "", errors.New("plugin runtime is disabled")
	}
	if len(wav) == 0 {
		return "", errors.New("empty WAV audio")
	}
	var resp struct {
		Status int    `json:"status"`
		Model  string `json:"model"`
		Text   string `json:"text"`
		Error  string `json:"error"`
	}
	err := m.host.Call(ctx, "providerTranscribe", map[string]any{
		"model":     strings.TrimSpace(model),
		"language":  strings.TrimSpace(language),
		"account":   strings.TrimSpace(account),
		"wavBase64": base64.StdEncoding.EncodeToString(wav),
	}, &resp)
	if err != nil {
		return "", err
	}
	if resp.Status < 200 || resp.Status >= 300 {
		return "", fmt.Errorf("plugin audio transcription HTTP %d: %s", resp.Status, strings.TrimSpace(resp.Error))
	}
	return strings.TrimSpace(resp.Text), nil
}

// ImportLocalEcosystem optionally imports already-downloaded plugin folders and auth credentials from
// local Magpie (`~/.config/magpie`) or OpenCode (`~/.local/share/opencode`) directories on disk into
// LocalMCP's own standalone store so they continue working even if Magpie is closed or uninstalled.
func (m *Manager) ImportLocalEcosystem(ctx context.Context) (LocalEcosystemImportResult, error) {
	var out LocalEcosystemImportResult
	home, _ := os.UserHomeDir()
	appData := os.Getenv("APPDATA")
	localAppData := os.Getenv("LOCALAPPDATA")

	candidateRoots := []string{}
	if home != "" {
		candidateRoots = append(candidateRoots,
			filepath.Join(home, ".config", "magpie"),
			filepath.Join(home, ".local", "share", "opencode"),
			filepath.Join(home, "Library", "Application Support", "magpie"),
		)
	}
	if appData != "" {
		candidateRoots = append(candidateRoots, filepath.Join(appData, "magpie"))
	}
	if localAppData != "" {
		candidateRoots = append(candidateRoots, filepath.Join(localAppData, "magpie"))
	}

	// 1. Merge auth credentials (`plugin-auth.json` or `auth.json`) non-destructively into LocalMCP's `plugin-auth.json`.
	existingAuth := map[string]any{}
	if m.authPath != "" {
		if raw, err := os.ReadFile(m.authPath); err == nil {
			_ = json.Unmarshal(raw, &existingAuth)
		}
	}
	authChanged := false

	seenDir := map[string]bool{}
	for _, root := range candidateRoots {
		root = filepath.Clean(root)
		if seenDir[root] {
			continue
		}
		seenDir[root] = true
		st, err := os.Stat(root)
		if err != nil || !st.IsDir() {
			continue
		}
		out.ScannedDirs = append(out.ScannedDirs, root)

		for _, authFile := range []string{"plugin-auth.json", "auth.json"} {
			af := filepath.Join(root, authFile)
			raw, rerr := os.ReadFile(af)
			if rerr != nil {
				continue
			}
			var extAuth map[string]any
			if json.Unmarshal(raw, &extAuth) != nil {
				continue
			}
			for k, v := range extAuth {
				if _, exists := existingAuth[k]; !exists && v != nil {
					existingAuth[k] = v
					out.ImportedAccounts = append(out.ImportedAccounts, k)
					authChanged = true
				}
			}
		}

		// 2. Discover installed plugin packages under `<root>/plugins/node_modules` and copy them into LocalMCP's standalone store!
		nmRoot := filepath.Join(root, "plugins", "node_modules")
		pkgJSONPath := filepath.Join(root, "plugins", "package.json")
		rawPkg, perr := os.ReadFile(pkgJSONPath)
		if perr != nil {
			continue
		}
		var slotPkg struct {
			Dependencies map[string]string `json:"dependencies"`
		}
		if json.Unmarshal(rawPkg, &slotPkg) != nil {
			continue
		}
		for depName := range slotPkg.Dependencies {
			srcDir := filepath.Join(nmRoot, filepath.FromSlash(depName))
			if st, serr := os.Stat(srcDir); serr != nil || !st.IsDir() {
				continue
			}
			// Copy package into LocalMCP's own `.mcp-artifacts/plugins/imported/<short>-<hash>` so deleting Magpie later never breaks it!
			destDir := filepath.Join(m.pluginsRoot, "imported", ShortName(depName)+"-"+slugHash(depName))
			if err := copyPluginDirStandalone(srcDir, destDir); err != nil {
				continue
			}
			entryFile, _ := detectPluginEntryFile(destDir)
			defOpts := readManifestDefaultOptions(destDir)
			if _, uerr := m.upsertEntry(ctx, depName, destDir, entryFile, "imported", defOpts); uerr == nil {
				out.ImportedPlugins = append(out.ImportedPlugins, depName)
			}
		}
	}

	if authChanged && m.authPath != "" {
		if b, merr := json.MarshalIndent(existingAuth, "", "  "); merr == nil {
			_ = os.MkdirAll(filepath.Dir(m.authPath), 0o755)
			_ = os.WriteFile(m.authPath, append(b, '\n'), 0o600)
		}
	}
	if len(out.ImportedPlugins) > 0 || authChanged {
		_ = m.Reload(ctx)
		_, _ = m.Providers(ctx, true)
	}
	return out, nil
}

func copyPluginDirStandalone(srcDir, destDir string) error {
	_ = os.RemoveAll(destDir)
	return filepath.WalkDir(srcDir, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		target := filepath.Join(destDir, rel)
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return os.MkdirAll(target, 0o755)
		}
		info, ierr := d.Info()
		if ierr != nil || !info.Mode().IsRegular() || info.Size() > 32<<20 {
			return nil
		}
		data, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}
