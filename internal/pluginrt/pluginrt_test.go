package pluginrt_test

import (
	"slices"
	"testing"

	"github.com/x500x/local-mcp-go/internal/pluginrt"
)

type sampleSettings struct {
	MaxItems int    `json:"maxItems" title:"Max Items" min:"1" max:"100"`
	Mode     string `json:"mode" title:"Mode" enum:"fast,safe"`
	Verbose  bool   `json:"verbose" title:"Verbose"`
}

func TestRuntimeTopologicalOrderDisposeAndPanicIsolation(t *testing.T) {
	var events []string

	manifests := []pluginrt.Manifest{
		{
			ID:       "consumer",
			API:      "^1",
			Requires: []string{"config", "svc.base"},
			Apply: func(ctx *pluginrt.Ctx) error {
				events = append(events, "apply:consumer")
				ctx.OnDispose(func() { events = append(events, "dispose:consumer") })
				return nil
			},
		},
		{
			ID:       "base",
			API:      "^1.0",
			Requires: []string{"config"},
			Provides: []string{"svc.base"},
			Apply: func(ctx *pluginrt.Ctx) error {
				events = append(events, "apply:base")
				ctx.OnDispose(func() { events = append(events, "dispose:base") })
				return nil
			},
		},
		{
			ID:  "broken",
			API: "^1",
			Apply: func(ctx *pluginrt.Ctx) error {
				ctx.OnDispose(func() { events = append(events, "undo:broken") })
				panic("boom")
			},
		},
		{
			ID:  "future-api",
			API: "^2.0",
		},
	}

	rt := pluginrt.New(manifests)
	rt.Reconcile(map[string]bool{
		"base":       true,
		"consumer":   true,
		"broken":     true,
		"future-api": true,
	}, nil)

	if !rt.Active("base") || !rt.Active("consumer") {
		t.Fatalf("expected base and consumer active, got statuses=%+v", rt.Statuses())
	}
	if rt.Active("broken") || rt.Active("future-api") {
		t.Fatalf("expected broken and future-api to fail without stopping others")
	}
	wantApply := []string{"undo:broken", "apply:base", "apply:consumer"}
	for _, w := range wantApply {
		if !slices.Contains(events, w) {
			t.Fatalf("missing expected lifecycle event %q in %v", w, events)
		}
	}
	if slices.Index(events, "apply:base") > slices.Index(events, "apply:consumer") {
		t.Fatalf("expected base to apply before consumer: %v", events)
	}

	// Turning off base must dispose consumer first, then base (newest-first dependency cascade)
	events = nil
	rt.Reconcile(map[string]bool{"base": false, "consumer": true}, nil)
	if rt.Active("base") || rt.Active("consumer") {
		t.Fatalf("expected consumer to leave active when base service was withdrawn: %+v", rt.Statuses())
	}
	if !slices.Equal(events, []string{"dispose:consumer", "dispose:base"}) {
		t.Fatalf("expected reverse disposal [dispose:consumer dispose:base], got %v", events)
	}
}

func TestControllerPresetsSchemaAndInUse(t *testing.T) {
	tmp := t.TempDir()
	inUseVal := 0
	var appliedMax int64

	ctrl := pluginrt.NewController(tmp, []pluginrt.Manifest{
		{
			ID:        "core-mod",
			Essential: true,
			Name:      "Core Mod",
			Settings:  sampleSettings{MaxItems: 20, Mode: "safe", Verbose: true},
			Apply: func(ctx *pluginrt.Ctx) error {
				appliedMax, _ = ctx.Config["maxItems"].(int64)
				return nil
			},
		},
		{
			ID:        "extra-mod",
			Essential: false,
			Name:      "Extra Mod",
			InUse:     func() (int, error) { return inUseVal, nil },
		},
	}, nil)
	defer ctrl.Close()

	if !ctrl.Active("core-mod") || !ctrl.Active("extra-mod") || appliedMax != 20 {
		t.Fatalf("expected both modules active under default 'all' preset (appliedMax=%d)", appliedMax)
	}

	// Switch to essentials preset -> extra-mod turns off when InUse == 0
	if err := ctrl.SetPreset(pluginrt.PresetEssentials); err != nil {
		t.Fatalf("SetPreset: %v", err)
	}
	if !ctrl.Active("core-mod") || ctrl.Active("extra-mod") {
		t.Fatalf("expected extra-mod off under essentials when unused")
	}

	// When InUse > 0, extra-mod automatically stays active under essentials
	inUseVal = 2
	ctrl.Refresh()
	if !ctrl.Active("extra-mod") {
		t.Fatalf("expected extra-mod active when InUse > 0")
	}

	// Validate schema coercion & bounds checking
	if err := ctrl.SetConfig("core-mod", map[string]any{"maxItems": float64(50), "mode": "fast"}); err != nil {
		t.Fatalf("SetConfig valid failed: %v", err)
	}
	if appliedMax != 50 {
		t.Fatalf("expected re-applied maxItems=50, got %d", appliedMax)
	}
	if err := ctrl.SetConfig("core-mod", map[string]any{"maxItems": float64(999)}); err == nil {
		t.Fatalf("expected out-of-range maxItems=999 to be rejected")
	}
	if err := ctrl.SetConfig("core-mod", map[string]any{"mode": "invalid"}); err == nil {
		t.Fatalf("expected invalid enum mode to be rejected")
	}
}
