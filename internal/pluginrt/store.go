package pluginrt

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	PresetAll        = "all"
	PresetEssentials = "essentials"
)

// SavedPlugin holds user overrides for one built-in plugin in builtin-plugins.json.
type SavedPlugin struct {
	ID        string         `json:"id"`
	Enabled   *bool          `json:"enabled,omitempty"`
	Installed bool           `json:"installed,omitempty"` // for Optional plugins
	Config    map[string]any `json:"config,omitempty"`
}

// SavedFile is the persisted builtin-plugins.json representation.
type SavedFile struct {
	Preset  string        `json:"preset"` // "all" (default) or "essentials"
	Plugins []SavedPlugin `json:"plugins,omitempty"`
}

// BuiltinView combines a built-in plugin's Manifest, persisted config, InUse count, and live Runtime Status for UI/CLI/MCP.
type BuiltinView struct {
	ID            string         `json:"id"`
	API           string         `json:"api"`
	Name          string         `json:"name"`
	NameZh        string         `json:"nameZh,omitempty"`
	Sub           string         `json:"sub"`
	SubZh         string         `json:"subZh,omitempty"`
	About         string         `json:"about,omitempty"`
	SetAt         string         `json:"setAt,omitempty"`
	Essential     bool           `json:"essential"`
	Optional      bool           `json:"optional"`
	Installed     bool           `json:"installed"`
	Enabled       bool           `json:"enabled"`
	ForcedByInUse bool           `json:"forcedByInUse,omitempty"`
	InUseCount    int            `json:"inUseCount"`
	State         State          `json:"state"`
	Why           string         `json:"why,omitempty"`
	Requires      []string       `json:"requires,omitempty"`
	Provides      []string       `json:"provides,omitempty"`
	Parts         []Part         `json:"parts,omitempty"`
	Schema        *Schema        `json:"schema,omitempty"`
	Config        map[string]any `json:"config,omitempty"`
}

// Controller binds a Runtime to persistent storage (builtin-plugins.json) and notifies listeners on change.
type Controller struct {
	mu       sync.Mutex
	rt       *Runtime
	filePath string
	saved    SavedFile
	onChange func()
}

// NewController creates a Controller backed by artifactDir/builtin-plugins.json and immediately reconciles the Runtime.
func NewController(artifactDir string, manifests []Manifest, onChange func()) *Controller {
	var fp string
	if strings.TrimSpace(artifactDir) != "" {
		fp = filepath.Join(artifactDir, "builtin-plugins.json")
	}
	c := &Controller{
		rt:       New(manifests),
		filePath: fp,
		saved:    SavedFile{Preset: PresetAll},
		onChange: onChange,
	}
	c.loadDiskLocked()
	c.reconcileLocked()
	return c
}

// Runtime returns the underlying Runtime.
func (c *Controller) Runtime() *Runtime {
	if c == nil {
		return nil
	}
	return c.rt
}

// Active reports whether built-in plugin id is currently active.
func (c *Controller) Active(id string) bool {
	if c == nil || c.rt == nil {
		return true
	}
	return c.rt.Active(id)
}

// Preset returns the current preset ("all" or "essentials").
func (c *Controller) Preset() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.saved.Preset == PresetEssentials {
		return PresetEssentials
	}
	return PresetAll
}

// SetPreset switches between "all" and "essentials", reconciles, and persists to disk.
func (c *Controller) SetPreset(preset string) error {
	p := strings.ToLower(strings.TrimSpace(preset))
	if p != PresetAll && p != PresetEssentials {
		return fmt.Errorf("preset must be %q or %q", PresetAll, PresetEssentials)
	}
	c.mu.Lock()
	c.saved.Preset = p
	err := c.saveDiskLocked()
	c.reconcileLocked()
	cb := c.onChange
	c.mu.Unlock()
	if cb != nil {
		cb()
	}
	return err
}

// SetEnabled sets a built-in plugin's explicit enabled state (running Leave first when disabling an Optional/active plugin).
func (c *Controller) SetEnabled(id string, enabled bool) error {
	m, ok := c.rt.ManifestOf(id)
	if !ok {
		return fmt.Errorf("unknown built-in plugin %q", id)
	}
	if !enabled && m.Leave != nil {
		if err := m.Leave(); err != nil {
			return err
		}
	}
	c.mu.Lock()
	row := c.ensureRowLocked(id)
	v := enabled
	row.Enabled = &v
	if m.Optional {
		row.Installed = enabled
	}
	err := c.saveDiskLocked()
	c.reconcileLocked()
	cb := c.onChange
	c.mu.Unlock()
	if cb != nil {
		cb()
	}
	return err
}

// SetConfig validates and persists custom settings for built-in plugin id, then re-applies its configuration.
func (c *Controller) SetConfig(id string, cfg map[string]any) error {
	m, ok := c.rt.ManifestOf(id)
	if !ok {
		return fmt.Errorf("unknown built-in plugin %q", id)
	}
	sch := m.Schema()
	if sch == nil {
		return fmt.Errorf("built-in plugin %q has no configurable settings", id)
	}
	validated, err := sch.Validate(cfg)
	if err != nil {
		return err
	}
	c.mu.Lock()
	row := c.ensureRowLocked(id)
	if row.Config == nil {
		row.Config = map[string]any{}
	}
	for k, v := range validated {
		row.Config[k] = v
	}
	// If already active, bounce once so Apply sees updated Config
	if c.rt.Active(id) {
		on, composed := c.composeLocked()
		offMap := maps.Clone(on)
		offMap[id] = false
		c.rt.Reconcile(offMap, composed)
	}
	saveErr := c.saveDiskLocked()
	c.reconcileLocked()
	cb := c.onChange
	c.mu.Unlock()
	if cb != nil {
		cb()
	}
	return saveErr
}

// Refresh re-evaluates InUse counts and reconciles active plugins.
func (c *Controller) Refresh() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.reconcileLocked()
	c.mu.Unlock()
}

// Close disposes all active built-in plugins cleanly.
func (c *Controller) Close() {
	if c == nil || c.rt == nil {
		return
	}
	c.rt.Stop()
}

// Views returns full observable metadata and live status for every registered built-in plugin.
func (c *Controller) Views() []BuiltinView {
	c.mu.Lock()
	manifests := c.rt.Manifests()
	statuses := c.rt.Statuses()
	statusMap := make(map[string]Status, len(statuses))
	for _, st := range statuses {
		statusMap[st.ID] = st
	}
	onMap, cfgMap := c.composeLocked()
	savedMap := make(map[string]SavedPlugin, len(c.saved.Plugins))
	for _, sp := range c.saved.Plugins {
		savedMap[sp.ID] = sp
	}
	preset := c.saved.Preset
	c.mu.Unlock()

	out := make([]BuiltinView, 0, len(manifests))
	for _, m := range manifests {
		st := statusMap[m.ID]
		sp := savedMap[m.ID]
		inUse := 0
		if m.InUse != nil {
			n, err := m.InUse()
			if err != nil {
				inUse = 1
			} else if n > 0 {
				inUse = n
			}
		}
		installed := !m.Optional || sp.Installed || inUse > 0
		baseEnabled := true
		if m.Optional {
			baseEnabled = installed
		} else if preset == PresetEssentials && !m.Essential {
			baseEnabled = false
		}
		userExplicitOff := sp.Enabled != nil && !*sp.Enabled
		forced := !m.Optional && !userExplicitOff && !baseEnabled && inUse > 0
		apiStr := m.API
		if apiStr == "" {
			apiStr = "^1"
		}
		out = append(out, BuiltinView{
			ID:            m.ID,
			API:           apiStr,
			Name:          m.Name,
			NameZh:        m.NameZh,
			Sub:           m.Sub,
			SubZh:         m.SubZh,
			About:         m.About,
			SetAt:         m.SetAt,
			Essential:     m.Essential,
			Optional:      m.Optional,
			Installed:     installed,
			Enabled:       onMap[m.ID],
			ForcedByInUse: forced,
			InUseCount:    inUse,
			State:         st.State,
			Why:           st.Why,
			Requires:      m.Requires,
			Provides:      m.Provides,
			Parts:         st.Parts,
			Schema:        m.Schema(),
			Config:        cfgMap[m.ID],
		})
	}
	return out
}

func (c *Controller) ensureRowLocked(id string) *SavedPlugin {
	for i := range c.saved.Plugins {
		if c.saved.Plugins[i].ID == id {
			return &c.saved.Plugins[i]
		}
	}
	c.saved.Plugins = append(c.saved.Plugins, SavedPlugin{ID: id})
	return &c.saved.Plugins[len(c.saved.Plugins)-1]
}

func (c *Controller) composeLocked() (map[string]bool, map[string]map[string]any) {
	manifests := c.rt.Manifests()
	savedMap := make(map[string]SavedPlugin, len(c.saved.Plugins))
	for _, sp := range c.saved.Plugins {
		savedMap[sp.ID] = sp
	}
	on := make(map[string]bool, len(manifests))
	configs := make(map[string]map[string]any, len(manifests))

	for _, m := range manifests {
		sp := savedMap[m.ID]
		inUse := 0
		if m.InUse != nil {
			n, err := m.InUse()
			if err != nil || n > 0 {
				inUse = max(1, n)
			}
		}

		// Layer 1 & 2: Manifest defaults + Preset ("all" vs "essentials")
		want := true
		if m.Optional {
			want = sp.Installed || inUse > 0
		} else if c.saved.Preset == PresetEssentials && !m.Essential {
			want = false
		}

		// Layer 3: User explicit override + InUse guard when no explicit off override was set
		if sp.Enabled != nil {
			want = *sp.Enabled
		} else if !want && !m.Optional && inUse > 0 {
			want = true
		}
		on[m.ID] = want

		composed := maps.Clone(m.Defaults)
		if composed == nil {
			composed = map[string]any{}
		}
		if len(sp.Config) > 0 {
			if sch := m.Schema(); sch != nil {
				for k, v := range sp.Config {
					if prop := sch.Properties[k]; prop != nil {
						if coerced, err := prop.coerce(v); err == nil {
							composed[k] = coerced
						}
					}
				}
			} else {
				for k, v := range sp.Config {
					composed[k] = v
				}
			}
		}
		configs[m.ID] = composed
	}
	return on, configs
}

func (c *Controller) reconcileLocked() {
	on, configs := c.composeLocked()
	c.rt.Reconcile(on, configs)
}

func (c *Controller) loadDiskLocked() {
	if c.filePath == "" {
		return
	}
	raw, err := os.ReadFile(c.filePath)
	if err != nil {
		return
	}
	var parsed SavedFile
	if json.Unmarshal(raw, &parsed) != nil {
		return
	}
	if parsed.Preset != PresetEssentials {
		parsed.Preset = PresetAll
	}
	c.saved = parsed
}

func (c *Controller) saveDiskLocked() error {
	if c.filePath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(c.filePath), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c.saved, "", "  ")
	if err != nil {
		return err
	}
	tmp := c.filePath + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, c.filePath); err != nil {
		_ = os.Remove(c.filePath)
		if rerr := os.Rename(tmp, c.filePath); rerr != nil {
			_ = os.Remove(tmp)
			return errors.Join(err, rerr)
		}
	}
	return nil
}
