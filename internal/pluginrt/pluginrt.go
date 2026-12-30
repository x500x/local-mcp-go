// Package pluginrt implements LocalMCP Go's built-in modular feature plugin runtime,
// modeled after yetone/magpie's internal/pluginrt (MIT License).
//
// Each optional or modular built-in subsystem registers a Manifest with topological
// Requires/Provides service dependencies, an API caret range ("^1"), an optional
// typed Settings struct (reflected into JSON Schema via SchemaOf), InUse detection,
// and an Apply(*Ctx) lifecycle with reverse-order, panic-isolated OnDispose hooks.
package pluginrt

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// API is the host plugin runtime API version plugins target via caret ranges ("^1", "^1.0").
const API = "1.0"

// Core lists the base host services always provided by LocalMCP Go before any plugin applies.
var Core = []string{"config", "registry", "server", "ui"}

// Part identifies a UI or tool slot contributed while a plugin is active (e.g. Slot="nav.sec", Key="skydive").
type Part struct {
	Slot string `json:"slot"`
	Key  string `json:"key"`
}

// State represents the runtime lifecycle state of a built-in plugin.
type State string

const (
	Off      State = "off"
	Pending  State = "pending"
	Active   State = "active"
	Failed   State = "failed"
	Disposed State = "disposed"
)

// Manifest describes one built-in modular plugin.
type Manifest struct {
	ID        string
	API       string // host API caret range, default "^1"
	Requires  []string
	Provides  []string
	Essential bool // kept on under the "essentials" preset
	Optional  bool // off until explicitly installed/enabled by the user
	Leave     func() error
	Name      string
	NameZh    string
	Sub       string
	SubZh     string
	About     string
	SetAt     string // target /admin section id (e.g. "skydive", "masking")
	InUse     func() (int, error)
	Apply     func(*Ctx) error
	Parts     []Part
	Defaults  map[string]any
	Settings  any
	schema    *Schema
}

// Schema returns the JSON Schema derived from Manifest.Settings, or nil if none.
func (m Manifest) Schema() *Schema { return m.schema }

// Prepared validates and initializes a Manifest's Settings schema and Defaults map.
func Prepared(m Manifest) Manifest {
	if m.ID == "" {
		panic("pluginrt: manifest with empty ID")
	}
	if m.Settings != nil {
		var defs map[string]any
		m.schema, defs = SchemaOf(m.Settings)
		d := maps.Clone(m.Defaults)
		if d == nil {
			d = map[string]any{}
		}
		for k, v := range defs {
			if _, ok := d[k]; !ok {
				d[k] = v
			}
		}
		m.Defaults = d
	}
	return m
}

// Ctx is passed to Manifest.Apply; everything registered via Ctx is undone in reverse when disposed.
type Ctx struct {
	ID       string
	Config   map[string]any
	rt       *Runtime
	disposes []func()
	parts    []Part
	provided []string
}

// OnDispose registers a cleanup callback executed in LIFO order when the plugin turns off or stops.
func (c *Ctx) OnDispose(f func()) {
	if f != nil {
		c.disposes = append(c.disposes, f)
	}
}

// Contribute records an active UI or capability slot part while this plugin is active.
func (c *Ctx) Contribute(slot, key string) {
	c.parts = append(c.parts, Part{Slot: slot, Key: key})
}

// Provide publishes a named service for downstream plugins and withdraws it automatically on dispose.
func (c *Ctx) Provide(name string, v any) {
	c.rt.services[name] = v
	c.provided = append(c.provided, name)
	c.OnDispose(func() { delete(c.rt.services, name) })
}

// Service looks up a service provided by Core or an already-active plugin.
func (c *Ctx) Service(name string) any {
	return c.rt.services[name]
}

// Status describes the live runtime state of one built-in plugin.
type Status struct {
	ID    string `json:"id"`
	State State  `json:"state"`
	Why   string `json:"why,omitempty"`
	Parts []Part `json:"parts,omitempty"`
}

type running struct {
	m      Manifest
	state  State
	why    string
	ctx    *Ctx
	wanted bool
}

// Runtime manages topological activation and reverse disposal of built-in plugins.
type Runtime struct {
	mu         sync.Mutex
	plugins    map[string]*running
	order      []string
	services   map[string]any
	reconciled bool
}

// New constructs a Runtime for the given manifests (none applied until Reconcile).
func New(manifests []Manifest) *Runtime {
	rt := &Runtime{
		plugins:  make(map[string]*running, len(manifests)),
		services: make(map[string]any, len(Core)+len(manifests)),
	}
	for _, s := range Core {
		rt.services[s] = struct{}{}
	}
	for _, raw := range manifests {
		m := Prepared(raw)
		if _, dup := rt.plugins[m.ID]; dup {
			panic("pluginrt: duplicate plugin ID " + m.ID)
		}
		rt.plugins[m.ID] = &running{m: m, state: Off}
	}
	return rt
}

// Manifests returns the registered manifests sorted by ID.
func (rt *Runtime) Manifests() []Manifest {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	out := make([]Manifest, 0, len(rt.plugins))
	for _, p := range rt.plugins {
		out = append(out, p.m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// ManifestOf returns the Manifest for id if registered.
func (rt *Runtime) ManifestOf(id string) (Manifest, bool) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	p, ok := rt.plugins[id]
	if !ok {
		return Manifest{}, false
	}
	return p.m, true
}

// Reconcile converges active plugins to `on` with composed per-plugin `config`.
// Departing plugins (and dependents requiring services they provided) are disposed newest-first
// before newly wanted plugins are applied in dependency order.
func (rt *Runtime) Reconcile(on map[string]bool, config map[string]map[string]any) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.reconciled = true
	for id, p := range rt.plugins {
		p.wanted = on[id]
	}

	going := map[string]bool{}
	for {
		more := false
		for _, id := range rt.order {
			p := rt.plugins[id]
			if going[id] {
				continue
			}
			if !p.wanted || rt.needsGoing(p, going) {
				going[id], more = true, true
			}
		}
		if !more {
			break
		}
	}
	for i := len(rt.order) - 1; i >= 0; i-- {
		if id := rt.order[i]; going[id] {
			rt.disposeLocked(rt.plugins[id])
		}
	}

	ids := make([]string, 0, len(rt.plugins))
	for id := range rt.plugins {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	// Clear stale Failed state when re-reconciling a wanted plugin so config fixes can recover it.
	for _, id := range ids {
		p := rt.plugins[id]
		if p.wanted && p.state == Failed {
			p.state, p.why = Off, ""
		}
	}

	for {
		applied := false
		for _, id := range ids {
			p := rt.plugins[id]
			if !p.wanted || p.state == Active || p.state == Failed {
				continue
			}
			if !Compatible(p.m.API) {
				p.state = Failed
				p.why = fmt.Sprintf("requires host API %s (current %s)", p.m.API, API)
				continue
			}
			if missing := rt.missingLocked(p.m); len(missing) > 0 {
				p.state = Pending
				p.why = "waiting for service: " + strings.Join(missing, ", ")
				continue
			}
			rt.applyLocked(p, config[id])
			if p.state == Active {
				applied = true
			}
		}
		if !applied {
			break
		}
	}

	for _, p := range rt.plugins {
		if !p.wanted && p.state != Disposed {
			p.state, p.why = Off, ""
		}
	}
}

func (rt *Runtime) needsGoing(p *running, going map[string]bool) bool {
	for id := range going {
		if q := rt.plugins[id]; q != nil && q.ctx != nil {
			for _, s := range q.ctx.provided {
				if slices.Contains(p.m.Requires, s) {
					return true
				}
			}
		}
	}
	return false
}

func (rt *Runtime) missingLocked(m Manifest) []string {
	var out []string
	for _, req := range m.Requires {
		if _, ok := rt.services[req]; !ok {
			out = append(out, req)
		}
	}
	return out
}

func (rt *Runtime) applyLocked(p *running, cfg map[string]any) {
	clonedCfg := maps.Clone(cfg)
	if clonedCfg == nil {
		clonedCfg = map[string]any{}
	}
	ctx := &Ctx{
		ID:     p.m.ID,
		Config: clonedCfg,
		rt:     rt,
		parts:  slices.Clone(p.m.Parts),
	}
	for _, srv := range p.m.Provides {
		if _, exists := rt.services[srv]; !exists {
			ctx.Provide(srv, struct{}{})
		}
	}
	err := func() (err error) {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("panic: %v", r)
			}
		}()
		if p.m.Apply != nil {
			return p.m.Apply(ctx)
		}
		return nil
	}()
	if err != nil {
		undoDisposes(ctx)
		p.state, p.why, p.ctx = Failed, err.Error(), nil
		return
	}
	p.state, p.why, p.ctx = Active, "", ctx
	rt.order = append(rt.order, p.m.ID)
}

func (rt *Runtime) disposeLocked(p *running) {
	if p.ctx != nil {
		undoDisposes(p.ctx)
	}
	p.ctx, p.state, p.why = nil, Disposed, ""
	rt.order = slices.DeleteFunc(rt.order, func(id string) bool { return id == p.m.ID })
}

func undoDisposes(ctx *Ctx) {
	for i := len(ctx.disposes) - 1; i >= 0; i-- {
		fn := ctx.disposes[i]
		func() {
			defer func() { _ = recover() }()
			fn()
		}()
	}
	ctx.disposes = nil
}

// Stop disposes all active plugins in reverse activation order.
func (rt *Runtime) Stop() {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	for len(rt.order) > 0 {
		lastID := rt.order[len(rt.order)-1]
		rt.disposeLocked(rt.plugins[lastID])
	}
}

// Active reports whether built-in plugin id is currently Active (returns true if id is unknown or before first Reconcile).
func (rt *Runtime) Active(id string) bool {
	if rt == nil {
		return true
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if !rt.reconciled {
		return true
	}
	p, ok := rt.plugins[id]
	if !ok {
		return true
	}
	return p.state == Active
}

// ConfigOf returns a copy of the active composed config for plugin id.
func (rt *Runtime) ConfigOf(id string) map[string]any {
	if rt == nil {
		return nil
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	p := rt.plugins[id]
	if p == nil || p.ctx == nil {
		return nil
	}
	return maps.Clone(p.ctx.Config)
}

// Statuses returns current statuses sorted by plugin ID.
func (rt *Runtime) Statuses() []Status {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	out := make([]Status, 0, len(rt.plugins))
	for id, p := range rt.plugins {
		st := Status{ID: id, State: p.state, Why: p.why}
		if p.ctx != nil {
			st.Parts = slices.Clone(p.ctx.parts)
		}
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Compatible checks whether a plugin targeting caret range `want` (e.g. "^1", "^1.0") runs on API.
func Compatible(want string) bool {
	if strings.TrimSpace(want) == "" {
		want = "^1"
	}
	rest, ok := strings.CutPrefix(strings.TrimSpace(want), "^")
	if !ok {
		return false
	}
	wMaj, wMin, ok1 := parseMajorMinor(rest)
	hMaj, hMin, ok2 := parseMajorMinor(API)
	return ok1 && ok2 && wMaj == hMaj && wMin <= hMin
}

func parseMajorMinor(v string) (int, int, bool) {
	majStr, minStr, _ := strings.Cut(v, ".")
	maj, err := strconv.Atoi(majStr)
	if err != nil {
		return 0, 0, false
	}
	if minStr == "" {
		return maj, 0, true
	}
	minStr, _, _ = strings.Cut(minStr, ".")
	minV, err := strconv.Atoi(minStr)
	return maj, minV, err == nil
}
