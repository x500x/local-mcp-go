package skydive

import "context"

// PluginModelInfo describes one model exposed by LocalMCP's standalone Magpie/OpenCode plugin host.
type PluginModelInfo struct {
	ID           string `json:"id"`           // "<provider>/<modelId>"
	Provider     string `json:"provider"`     // e.g. "workbuddy"
	ProviderName string `json:"providerName"` // e.g. "WorkBuddy"
	ModelID      string `json:"modelId"`      // e.g. "glm-5.3-flash" or "workbuddy-transcribe"
	Label        string `json:"label"`
	Kind         string `json:"kind"` // "chat" | "transcription" | "tts"
	Vision       bool   `json:"vision"`
	Tools        bool   `json:"tools"`
	Free         bool   `json:"free,omitempty"`
}

// PluginGatewaySummary reports standalone Magpie provider plugin readiness inside LocalMCP
// (allowing Skydive vision & speech transcription to run even when external Magpie is not installed).
type PluginGatewaySummary struct {
	InstalledProviders int      `json:"installedProviders"`
	SignedInProviders  int      `json:"signedInProviders"`
	VisionModels       int      `json:"visionModels"`
	TranscribeModels   int      `json:"transcribeModels"`
	ProviderNames      []string `json:"providerNames,omitempty"`
	DefaultVisionModel string   `json:"defaultVisionModel,omitempty"`
	DefaultASRModel    string   `json:"defaultAsrModel,omitempty"`
}

// PluginGateway decouples Skydive from internal/plugin while allowing direct in-process execution
// of `/v1/chat/completions` and `/v1/audio/transcriptions` through installed Magpie provider plugins.
type PluginGateway interface {
	Summary() PluginGatewaySummary
	Models(ctx context.Context, refresh bool) ([]PluginModelInfo, error)
	ServesModel(model string) bool
	ChatCompletions(ctx context.Context, payload map[string]any, account string) ([]byte, int, error)
	AudioTranscriptions(ctx context.Context, model, language, account string, wav []byte) (string, error)
}
