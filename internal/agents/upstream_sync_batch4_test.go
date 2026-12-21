package agents

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeAndResolveAntigravityModel(t *testing.T) {
	if got := NormalizeAntigravityModelID("gemini-4-helium-high"); got != "gemini-helium-high" {
		t.Fatalf("NormalizeAntigravityModelID = %q, want gemini-helium-high", got)
	}
	if got := NormalizeAntigravityModelID("MODEL_PLACEHOLDER_M558"); got != "MODEL_PLACEHOLDER_M558" {
		t.Fatalf("placeholder should stay unchanged, got %q", got)
	}

	catalog := []ModelInfo{
		{ID: "gemini-helium-high", Label: "Gemini Helium (High)"},
		{ID: "MODEL_PLACEHOLDER_M556", Label: "Gemini Helium (Low)", PlaceholderID: "MODEL_PLACEHOLDER_M556"},
	}
	if got := ResolveAntigravityRequestedModel("gemini-4-helium-high", catalog); got != "gemini-helium-high" {
		t.Fatalf("ResolveAntigravityRequestedModel normalized match = %q", got)
	}
	if got := ResolveAntigravityRequestedModel("nonexistent-model-xyz", catalog); got != "" {
		t.Fatalf("unknown model should return empty string to allow omission, got %q", got)
	}
}

func TestQuotaGuardAndEmptyReplyDetection(t *testing.T) {
	// Quota error with secret redaction
	raw := "Error 429 RESOURCE_EXHAUSTED: You've hit your limit for claude-opus-4-1. Resets at 2026-12-22T00:00:00Z Bearer secret_token_1234567890"
	err, sig := ValidateAssistantCompletion("claude", raw, nil, "claude-opus-4-1")
	if err == nil || sig == nil {
		t.Fatalf("expected quota error signal even on exit 0")
	}
	if sig.Code != "quota_exceeded" {
		t.Fatalf("expected quota_exceeded, got %q", sig.Code)
	}
	if strings.Contains(sig.RawSnippet, "secret_token_1234567890") {
		t.Fatalf("expected bearer token redacted, got %q", sig.RawSnippet)
	}
	if sig.ResetAt == "" {
		t.Fatalf("expected reset time extracted, got empty")
	}

	// Empty reply guard on exit 0
	err, sig = ValidateAssistantCompletion("dsh", "   \n\t ", nil, "")
	if err == nil || sig != nil {
		t.Fatalf("expected empty reply guard error without quota signal, got err=%v sig=%+v", err, sig)
	}
	if !strings.Contains(err.Error(), "empty reply guard") {
		t.Fatalf("unexpected empty reply error: %v", err)
	}

	// Normal reply succeeds
	err, sig = ValidateAssistantCompletion("codex", "All tests passed.", nil, "gpt-5.4")
	if err != nil || sig != nil {
		t.Fatalf("expected clean completion, got err=%v sig=%+v", err, sig)
	}

	// Underlying command error preserved
	err, _ = ValidateAssistantCompletion("codex", "some output", errors.New("exit status 1"), "")
	if err == nil || !strings.Contains(err.Error(), "exit status 1") {
		t.Fatalf("expected underlying error preserved, got %v", err)
	}
}

func TestExtractStreamTextFiltersNonAssistantEvents(t *testing.T) {
	if got := extractStreamText(`{"type":"turn_started","text":"ignored"}`); got != "" {
		t.Fatalf("turn_started should be ignored, got %q", got)
	}
	if got := extractStreamText(`{"event":{"type":"user_message","data":{"text":"user echo"}}}`); got != "" {
		t.Fatalf("nested user_message should be ignored, got %q", got)
	}
	if got := extractStreamText(`{"message":{"role":"user","content":"echo"}}`); got != "" {
		t.Fatalf("user role message should be ignored, got %q", got)
	}
	if got := extractStreamText(`{"message":{"role":"assistant","content":"real reply"}}`); got != "real reply\n" {
		t.Fatalf("assistant reply should be preserved, got %q", got)
	}
}

func TestFindMimoBinaryViaEnvAndCatalog(t *testing.T) {
	tmp := t.TempDir()
	fakeBin := filepath.Join(tmp, "mimo.exe")
	if err := os.WriteFile(fakeBin, []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MIMOCODE_BIN_PATH", fakeBin)
	if got := findMimoBinary(tmp); got != fakeBin {
		t.Fatalf("findMimoBinary = %q, want %q", got, fakeBin)
	}
	cat := GetModelCatalog()
	if len(cat["mimo"]) == 0 || cat["mimo"][0].ID != "xiaomimimo/mimo-v2.6-pro" {
		t.Fatalf("expected mimo default model in catalog, got %+v", cat["mimo"])
	}
}
