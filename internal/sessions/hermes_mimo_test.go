package sessions

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHermesScheduledTaskFilteringAndMimoAlias(t *testing.T) {
	if got := NormalizeSessionReadEngine("mimocode"); got != "mimo" {
		t.Fatalf("NormalizeSessionReadEngine(mimocode) = %q, want mimo", got)
	}

	home := t.TempDir()
	hermesDir := filepath.Join(home, ".hermes", "sessions")
	if err := os.MkdirAll(filepath.Join(hermesDir, "cron"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Normal interactive session
	if err := os.WriteFile(
		filepath.Join(hermesDir, "sess-normal.jsonl"),
		[]byte(`{"role":"user","content":"Refactor auth module"}`+"\n"),
		0o644,
	); err != nil {
		t.Fatal(err)
	}
	// Scheduled cron sessions (by dir, filename, and title prefix)
	if err := os.WriteFile(
		filepath.Join(hermesDir, "cron", "daily-check.jsonl"),
		[]byte(`{"role":"user","content":"Run daily health check"}`+"\n"),
		0o644,
	); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(hermesDir, "cron_hourly.jsonl"),
		[]byte(`{"role":"user","content":"Hourly sync"}`+"\n"),
		0o644,
	); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(hermesDir, "sess-tagged.jsonl"),
		[]byte(`{"role":"user","content":"[cron] Weekly backup"}`+"\n"),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	pc := newTransientPeekCache("")
	list := scanHermesSessions(home, pc)
	if len(list) != 1 || list[0].SessionID != "sess-normal" {
		t.Fatalf("expected only normal Hermes session, got %+v", list)
	}
}
