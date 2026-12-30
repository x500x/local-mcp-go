package ui

import (
	"cmp"
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/x500x/local-mcp-go/internal/core"
	"github.com/x500x/local-mcp-go/internal/skydive"
)

// SetSkydive attaches the Skydive visual desktop computer-use manager to the UI router.
func (u *Router) SetSkydive(m *skydive.Manager) {
	u.skydive = m
}

func (u *Router) handleSkydiveAPI(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path
	if !strings.HasPrefix(p, "/api/ui/skydive/") {
		return false
	}
	if u.skydive == nil {
		core.SendJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "skydive manager not initialized"}, nil)
		return true
	}
	st := u.config.State()

	switch {
	case r.Method == http.MethodGet && p == "/api/ui/skydive/state":
		ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
		defer cancel()
		core.SendJSON(w, http.StatusOK, map[string]any{
			"ok":              true,
			"skydive":         u.skydive.Status(ctx),
			"allowGui":        st.AllowGui,
			"allowScreenshot": st.AllowScreenshot,
		}, nil)
		return true

	case r.Method == http.MethodGet && p == "/api/ui/skydive/models":
		baseURL := cmp.Or(strings.TrimSpace(r.URL.Query().Get("baseUrl")), st.SkydiveBaseURL, skydive.DefaultMagpieGateway)
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		ok, models, err := skydive.ProbeLocalMagpie(ctx, baseURL, st.SkydiveAPIKey)
		errStr := ""
		if err != nil {
			errStr = err.Error()
		}
		if models == nil {
			models = []skydive.ModelOption{}
		}
		core.SendJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"baseUrl":   baseURL,
			"reachable": ok,
			"models":    models,
			"error":     errStr,
		}, nil)
		return true

	case r.Method == http.MethodPost && p == "/api/ui/skydive/config":
		var body struct {
			BaseURL         *string `json:"baseUrl"`
			APIKey          *string `json:"apiKey"`
			ClearAPIKey     bool    `json:"clearApiKey"`
			Account         *string `json:"account"`
			Model           *string `json:"model"`
			TranscribeModel *string `json:"transcribeModel"`
			Mode            *string `json:"mode"`
			Speed           *string `json:"speed"`
			Display         *int    `json:"display"`
			Voice           *bool   `json:"voice"`
			Remember        *bool   `json:"remember"`
			HideWindows     *bool   `json:"hideWindows"`
			Instructions    *string `json:"instructions"`
		}
		if err := readJSONBody(r, &body); err != nil {
			core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
			return true
		}
		u.config.UpdateState(func(cs *core.ConfigState) {
			if body.BaseURL != nil {
				cs.SkydiveBaseURL = cmp.Or(strings.TrimSpace(*body.BaseURL), skydive.DefaultMagpieGateway)
			}
			if body.ClearAPIKey {
				cs.SkydiveAPIKey = ""
			} else if body.APIKey != nil && strings.TrimSpace(*body.APIKey) != "" {
				cs.SkydiveAPIKey = strings.TrimSpace(*body.APIKey)
			}
			if body.Account != nil {
				cs.SkydiveAccount = strings.TrimSpace(*body.Account)
			}
			if body.Model != nil {
				cs.SkydiveModel = strings.TrimSpace(*body.Model)
			}
			if body.TranscribeModel != nil {
				cs.SkydiveTranscribeModel = strings.TrimSpace(*body.TranscribeModel)
			}
			if body.Mode != nil {
				m := strings.ToLower(strings.TrimSpace(*body.Mode))
				if m == "auto" || m == "direct" || m == "webrtc" {
					cs.SkydiveMode = m
				}
			}
			if body.Speed != nil {
				sp := strings.ToLower(strings.TrimSpace(*body.Speed))
				if sp == "deliberate" || sp == "balanced" || sp == "fast" {
					cs.SkydiveSpeed = sp
				}
			}
			if body.Display != nil && *body.Display >= 0 {
				cs.SkydiveDisplay = *body.Display
			}
			if body.Voice != nil {
				cs.SkydiveVoice = *body.Voice
			}
			if body.Remember != nil {
				cs.SkydiveRemember = *body.Remember
			}
			if body.HideWindows != nil {
				cs.SkydiveHideWindows = *body.HideWindows
			}
			if body.Instructions != nil {
				cs.SkydiveInstructions = strings.TrimSpace(*body.Instructions)
			}
		})
		if body.HideWindows != nil {
			u.skydive.SetActiveHideWindows(*body.HideWindows)
		}
		if body.Voice != nil && u.skydive.IsActive() {
			vctx, vcancel := context.WithTimeout(r.Context(), 2*time.Second)
			u.skydive.Order(vctx, skydive.Order{Do: "voice", On: *body.Voice})
			vcancel()
		}
		if err := u.config.PersistToEnv(); err != nil {
			core.SendJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()}, nil)
			return true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		core.SendJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"savedAt": time.Now().Format(time.RFC3339),
			"skydive": u.skydive.Status(ctx),
		}, nil)
		return true

	case r.Method == http.MethodPost && p == "/api/ui/skydive/start":
		if !st.AllowGui {
			core.SendJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "GUI automation is disabled (ALLOW_GUI=0)"}, nil)
			return true
		}
		if !st.AllowScreenshot {
			core.SendJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "Screenshots are disabled (ALLOW_SCREENSHOT=0)"}, nil)
			return true
		}
		var body struct {
			Prompt          string  `json:"prompt"`
			Model           string  `json:"model"`
			TranscribeModel string  `json:"transcribeModel"`
			BaseURL         string  `json:"baseUrl"`
			Account         string  `json:"account"`
			Mode            string  `json:"mode"`
			Speed           string  `json:"speed"`
			Display         *uint32 `json:"display"`
			Voice           *bool   `json:"voice"`
			Muted           bool    `json:"muted"`
			Instructions    string  `json:"instructions"`
			Folder          string  `json:"folder"`
			HideWindows     *bool   `json:"hideWindows"`
			NewSession      bool    `json:"newSession"`
		}
		if err := readJSONBody(r, &body); err != nil {
			core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
			return true
		}
		folder := ""
		if strings.TrimSpace(body.Folder) != "" {
			resolved, err := u.config.ResolveAllowedPath(body.Folder, true, "read")
			if err != nil {
				core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
				return true
			}
			folder = resolved
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		snap, err := u.skydive.Start(ctx, skydive.StartRequest{
			Prompt:          body.Prompt,
			Model:           body.Model,
			TranscribeModel: body.TranscribeModel,
			BaseURL:         body.BaseURL,
			Account:         body.Account,
			Mode:            body.Mode,
			Speed:           skydive.Speed(strings.ToLower(strings.TrimSpace(body.Speed))),
			Display:         body.Display,
			Voice:           body.Voice,
			Muted:           body.Muted,
			Instructions:    body.Instructions,
			Folder:          folder,
			HideWindows:     body.HideWindows,
			NewSession:      body.NewSession,
		})
		if err != nil {
			core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error(), "skydive": snap}, nil)
			return true
		}
		core.SendJSON(w, http.StatusOK, map[string]any{"ok": true, "skydive": snap}, nil)
		return true

	case r.Method == http.MethodPost && p == "/api/ui/skydive/order":
		var body skydive.Order
		if err := readJSONBody(r, &body); err != nil {
			core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()}, nil)
			return true
		}
		do := strings.ToLower(strings.TrimSpace(body.Do))
		switch do {
		case "text", "resume", "approve":
			if !st.AllowGui || !st.AllowScreenshot {
				core.SendJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "ALLOW_GUI=1 and ALLOW_SCREENSHOT=1 are required"}, nil)
				return true
			}
		case "voice":
			if body.On && (!st.AllowGui || !st.AllowScreenshot) {
				core.SendJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "ALLOW_GUI=1 and ALLOW_SCREENSHOT=1 are required"}, nil)
				return true
			}
		case "mute", "pause", "stop", "end", "reject", "clear", "speed", "display", "letgo":
		default:
			core.SendJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "unsupported order"}, nil)
			return true
		}
		body.Do = do
		ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
		defer cancel()
		snap := u.skydive.Order(ctx, body)
		core.SendJSON(w, http.StatusOK, map[string]any{"ok": true, "skydive": snap}, nil)
		return true

	case r.Method == http.MethodPost && p == "/api/ui/skydive/forget":
		if err := u.skydive.Forget(); err != nil {
			core.SendJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()}, nil)
			return true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		core.SendJSON(w, http.StatusOK, map[string]any{"ok": true, "forgotten": true, "skydive": u.skydive.Status(ctx)}, nil)
		return true

	case r.Method == http.MethodGet && p == "/api/ui/skydive/report":
		core.SendJSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"report": u.skydive.DiagnosticReport(st.Version),
		}, nil)
		return true
	}
	return false
}
