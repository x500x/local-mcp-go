package core

import (
	"testing"
	"time"
)

func TestTunnelProxyModeAndFakeIPDetection(t *testing.T) {
	if got := NormalizeTunnelProxyMode("direct"); got != "direct" {
		t.Fatalf("expected direct, got %q", got)
	}
	if got := NormalizeTunnelProxyMode("proxy"); got != "proxy" {
		t.Fatalf("expected proxy, got %q", got)
	}
	if got := NormalizeTunnelProxyMode("unknown"); got != "auto" {
		t.Fatalf("expected auto fallback, got %q", got)
	}

	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:7897")
	_, usingDirect := buildTunnelEnvWithMode("direct")
	if usingDirect {
		t.Fatalf("direct mode must not inject proxy env vars")
	}
	_, usingProxy := buildTunnelEnvWithMode("proxy")
	if !usingProxy {
		t.Fatalf("proxy mode must inject detected proxy env vars")
	}

	cases := []struct {
		line string
		want bool
	}{
		{"ERR read tcp 198.18.0.1:51234->198.18.0.2:443: i/o timeout", true},
		{"WRN dial tcp 198.19.12.34:7844: connectex timeout", true},
		{"INF Connected to edge 198.41.192.7:443", false},
	}
	for _, tc := range cases {
		if got := CloudflaredFakeIPDetected(tc.line); got != tc.want {
			t.Fatalf("CloudflaredFakeIPDetected(%q) = %v, want %v", tc.line, got, tc.want)
		}
	}

	tracker := newCFCancelStormTracker()
	now := time.Now()
	tracker.ObserveLine("ERR read tcp 198.18.0.1:51234->198.18.0.2:443: i/o timeout", now)
	if !tracker.fakeIPSeen {
		t.Fatalf("expected fakeIPSeen=true on read tcp -> 198.18.x.x log")
	}
	if hint := BuildTUNBypassDiagnosticHint(); hint == "" {
		t.Fatalf("expected non-empty TUN diagnostic hint")
	}
}
