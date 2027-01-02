package tools

import (
	"math"
	"strings"
	"unicode"
)

// FastUIAElement describes one visible, actionable UI Automation element inside the foreground window
// with a short session-scoped ID (e.g. "e1", "e2") for zero-guess semantic clicking and filling.
type FastUIAElement struct {
	ID           string   `json:"id"`
	Role         string   `json:"role"`
	Name         string   `json:"name,omitempty"`
	AutomationID string   `json:"automationId,omitempty"`
	ClassName    string   `json:"className,omitempty"`
	Value        string   `json:"value,omitempty"`
	ValueLen     int      `json:"valueLen,omitempty"`
	States       []string `json:"states,omitempty"`
	Patterns     []string `json:"patterns,omitempty"`
	X            int      `json:"x"`
	Y            int      `json:"y"`
	Width        int      `json:"w"`
	Height       int      `json:"h"`
	ClickX       int      `json:"clickX"`
	ClickY       int      `json:"clickY"`
}

// FastUIASnapshot is a low-latency (<60ms warm) UI Automation capture of the active Windows desktop window.
type FastUIASnapshot struct {
	OK                 bool             `json:"ok"`
	Engine             string           `json:"engine,omitempty"`
	HWND               int64            `json:"hwnd"`
	PID                uint32           `json:"pid,omitempty"`
	Process            string           `json:"process,omitempty"`
	Title              string           `json:"title,omitempty"`
	ClassName          string           `json:"className,omitempty"`
	ElapsedMs          int64            `json:"elapsedMs"`
	VisitedNodes       int              `json:"visitedNodes,omitempty"`
	Truncated          bool             `json:"truncated,omitempty"`
	ChromiumAxAwakened bool             `json:"chromiumAxAwakened,omitempty"`
	Focused            *FastUIAElement  `json:"focused,omitempty"`
	Elements           []FastUIAElement `json:"elements,omitempty"`
	Error              string           `json:"error,omitempty"`
}

// FastUIAActRequest specifies a semantic UIA action by element ID or label query.
type FastUIAActRequest struct {
	Action string // invoke, set_value, toggle, select, expand, focus
	ID     string // e.g. "e5"
	HWND   int64  // optional target window hint
	Query  string // optional name/label match when ID is omitted
	Role   string // optional role filter (button, edit, tab, link, menuitem...)
	Value  string // text payload for set_value
	Clear  bool   // clear existing value before writing
}

// FastUIAActResult reports the execution outcome, verification state, and fallback click coordinates.
type FastUIAActResult struct {
	OK                 bool   `json:"ok"`
	Action             string `json:"action,omitempty"`
	ID                 string `json:"id,omitempty"`
	Role               string `json:"role,omitempty"`
	Name               string `json:"name,omitempty"`
	Method             string `json:"method,omitempty"`
	Verified           bool   `json:"verified,omitempty"`
	ActualValuePreview string `json:"actualValuePreview,omitempty"`
	ActualValueLen     int    `json:"actualValueLen,omitempty"`
	NewState           string `json:"newState,omitempty"`
	ClickX             int    `json:"clickX,omitempty"`
	ClickY             int    `json:"clickY,omitempty"`
	NeedsFallback      bool   `json:"needsFallback,omitempty"`
	ElapsedMs          int64  `json:"elapsedMs,omitempty"`
	Error              string `json:"error,omitempty"`
}

func normSemanticLabel(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// ScoreUIAElementMatch scores how well el matches (query, roleFilter). Returns 0 when unmatched.
func ScoreUIAElementMatch(el FastUIAElement, query, roleFilter string) float64 {
	qNorm := normSemanticLabel(query)
	rFilter := strings.ToLower(strings.TrimSpace(roleFilter))
	if rFilter != "" && !strings.Contains(strings.ToLower(el.Role), rFilter) {
		// Allow "input" / "textbox" aliases to match "edit" / "document" / "combobox"
		inputAlias := (rFilter == "input" || rFilter == "textbox" || rFilter == "textarea") &&
			(el.Role == "edit" || el.Role == "document" || el.Role == "combobox")
		if !inputAlias {
			return 0
		}
	}
	if qNorm == "" {
		// Role-only match: prefer focused, enabled, larger interactive controls
		if rFilter == "" {
			return 0
		}
		sc := 50.0
		for _, st := range el.States {
			if st == "focused" {
				sc += 25
			} else if st == "disabled" {
				sc -= 40
			}
		}
		return max(1, sc)
	}
	best := 0.0
	for _, cand := range []string{el.Name, el.AutomationID, el.Value} {
		cNorm := normSemanticLabel(cand)
		if cNorm == "" {
			continue
		}
		var sc float64
		switch {
		case cNorm == qNorm:
			sc = 100
		case strings.HasPrefix(cNorm, qNorm) || strings.HasSuffix(cNorm, qNorm):
			ratio := float64(len([]rune(qNorm))) / float64(max(1, len([]rune(cNorm))))
			sc = 84 + 12*ratio
		case strings.Contains(cNorm, qNorm):
			ratio := float64(len([]rune(qNorm))) / float64(max(1, len([]rune(cNorm))))
			sc = 72 + 14*ratio
		case len([]rune(qNorm)) >= 2 && len([]rune(cNorm)) >= 2 && strings.Contains(qNorm, cNorm):
			ratio := float64(len([]rune(cNorm))) / float64(max(1, len([]rune(qNorm))))
			if ratio >= 0.6 {
				sc = 64 + 10*ratio
			}
		}
		if sc > best {
			best = sc
		}
	}
	if best <= 0 {
		return 0
	}
	// Prefer interactive roles over plain static text labels when both carry the same wording.
	switch el.Role {
	case "button", "menuitem", "tab", "link", "hyperlink", "edit", "combobox", "checkbox", "radio", "splitbutton", "listitem":
		best += 8
	case "text", "label":
		best -= 4
	}
	for _, st := range el.States {
		if st == "disabled" {
			best -= 30
		}
	}
	return best
}

// PrioritizeAndDedupScreenText keeps visible OCR phrases inside the active window first (preventing background
// windows/taskbar from starving the cap) and drops phrases already represented at the same coordinates in UIA.
func PrioritizeAndDedupScreenText(items []ScreenTextItem, activeX, activeY, activeW, activeH int, uia []FastUIAElement, maxTotal int) []ScreenTextItem {
	if len(items) == 0 {
		return nil
	}
	if maxTotal <= 0 {
		maxTotal = 80
	}
	hasActive := activeW > 20 && activeH > 20
	isDupOfUIA := func(it ScreenTextItem) bool {
		if len(uia) == 0 {
			return false
		}
		nTxt := normSemanticLabel(it.Text)
		if nTxt == "" {
			return true
		}
		for _, el := range uia {
			if math.Abs(float64(it.ClickX-el.ClickX)) > 36 || math.Abs(float64(it.ClickY-el.ClickY)) > 24 {
				continue
			}
			en := normSemanticLabel(el.Name)
			if en != "" && (en == nTxt || strings.Contains(en, nTxt) || strings.Contains(nTxt, en)) {
				return true
			}
		}
		return false
	}

	inWin := make([]ScreenTextItem, 0, len(items))
	outWin := make([]ScreenTextItem, 0, len(items)/2)
	for _, it := range items {
		if isDupOfUIA(it) {
			continue
		}
		if hasActive &&
			it.ClickX >= activeX && it.ClickX <= activeX+activeW &&
			it.ClickY >= activeY && it.ClickY <= activeY+activeH {
			inWin = append(inWin, it)
		} else {
			outWin = append(outWin, it)
		}
	}
	out := make([]ScreenTextItem, 0, min(maxTotal, len(inWin)+len(outWin)))
	out = append(out, inWin...)
	if len(out) > maxTotal {
		return out[:maxTotal]
	}
	rem := maxTotal - len(out)
	if rem > 0 && len(outWin) > 0 {
		if len(outWin) > rem {
			outWin = outWin[:rem]
		}
		out = append(out, outWin...)
	}
	return out
}
