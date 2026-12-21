package agents

import (
	"fmt"
	"regexp"
	"strings"
)

// QuotaErrorSignal describes a unified quota, rate-limit, or spending-limit failure
// detected from CLI/ACP/RPC output.
type QuotaErrorSignal struct {
	Code       string `json:"code"` // "quota_exceeded", "rate_limited", "spending_limit"
	Model      string `json:"model,omitempty"`
	ResetAt    string `json:"resetAt,omitempty"`
	Summary    string `json:"summary"`
	RawSnippet string `json:"rawSnippet,omitempty"`
}

var (
	quotaResetPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)(?:resets?\s+(?:at|in|on)\s+[^\n.;,]{3,48})`),
		regexp.MustCompile(`(?i)(?:try\s+again\s+(?:in|at|after)\s+[^\n.;,]{3,48})`),
		regexp.MustCompile(`(?i)(?:retry[- ]after[:\s]+[^\n.;,]{2,32})`),
		regexp.MustCompile(`\b20\d{2}-\d{2}-\d{2}[T ]\d{2}:\d{2}(?::\d{2})?(?:Z|[+-]\d{2}:?\d{2})?\b`),
	}
	redactSecretPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)(Bearer\s+)[A-Za-z0-9._\-]{8,}`),
		regexp.MustCompile(`\b(sk-[A-Za-z0-9_\-]{8,})\b`),
		regexp.MustCompile(`\b(AIza[0-9A-Za-z_\-]{12,})\b`),
		regexp.MustCompile(`(?i)((?:api[_-]?key|token|secret)\s*[:=]\s*["']?)[^\s"',;]{6,}`),
	}
)

func redactQuotaSnippet(s string) string {
	out := strings.TrimSpace(s)
	if out == "" {
		return ""
	}
	for i, re := range redactSecretPatterns {
		if i == 1 || i == 2 {
			out = re.ReplaceAllString(out, "[REDACTED]")
		} else {
			out = re.ReplaceAllString(out, "${1}[REDACTED]")
		}
	}
	out = strings.Join(strings.Fields(out), " ")
	runes := []rune(out)
	if len(runes) > 220 {
		out = string(runes[:220]) + "..."
	}
	return out
}

// DetectQuotaOrRateLimitError inspects combined CLI/ACP/RPC text for quota, rate-limit,
// or spending-limit signals, preserving model, recovery hint, and a redacted snippet.
func DetectQuotaOrRateLimitError(output, stderr, model string) *QuotaErrorSignal {
	combined := strings.TrimSpace(output)
	if s := strings.TrimSpace(stderr); s != "" {
		if combined != "" {
			combined += "\n" + s
		} else {
			combined = s
		}
	}
	if combined == "" {
		return nil
	}

	// Scan line by line so we can capture the exact matching line for the redacted snippet.
	lines := strings.Split(combined, "\n")
	var matchedLine string
	code := ""
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		low := strings.ToLower(line)
		switch {
		case strings.Contains(low, "spending limit") ||
			strings.Contains(low, "billing hard limit") ||
			strings.Contains(low, "credit balance is too low") ||
			strings.Contains(low, "credits exhausted") ||
			strings.Contains(low, "out of credits") ||
			strings.Contains(line, "余额不足") ||
			strings.Contains(line, "消费上限"):
			code = "spending_limit"
			matchedLine = line
		case strings.Contains(low, "resource_exhausted") ||
			strings.Contains(low, "quota exceeded") ||
			strings.Contains(low, "insufficient_quota") ||
			strings.Contains(low, "usage limit") ||
			strings.Contains(low, "you've hit your limit") ||
			strings.Contains(low, "hit your limit") ||
			strings.Contains(low, "daily limit reached") ||
			strings.Contains(low, "monthly limit reached") ||
			strings.Contains(line, "额度已用尽") ||
			strings.Contains(line, "配额不足") ||
			strings.Contains(line, "配额已用完") ||
			strings.Contains(line, "达到使用上限"):
			code = "quota_exceeded"
			matchedLine = line
		case strings.Contains(low, "rate limit") ||
			strings.Contains(low, "rate_limit_exceeded") ||
			strings.Contains(low, "too many requests") ||
			strings.Contains(low, "http 429") ||
			strings.Contains(low, "status 429") ||
			strings.Contains(low, "error 429") ||
			strings.Contains(low, "429 too many") ||
			strings.Contains(line, "请求过于频繁") ||
			strings.Contains(line, "触发限流"):
			code = "rate_limited"
			matchedLine = line
		}
		if code != "" {
			break
		}
	}
	if code == "" {
		return nil
	}

	resetAt := ""
	for _, re := range quotaResetPatterns {
		if m := re.FindString(matchedLine); m != "" {
			resetAt = strings.TrimSpace(m)
			break
		}
	}
	if resetAt == "" {
		for _, re := range quotaResetPatterns {
			if m := re.FindString(combined); m != "" {
				resetAt = strings.TrimSpace(m)
				break
			}
		}
	}

	snippet := redactQuotaSnippet(matchedLine)
	var parts []string
	switch code {
	case "spending_limit":
		parts = append(parts, "spending/billing limit reached")
	case "quota_exceeded":
		parts = append(parts, "quota/usage limit exceeded")
	default:
		parts = append(parts, "rate limit reached (429)")
	}
	if strings.TrimSpace(model) != "" {
		parts = append(parts, "model="+strings.TrimSpace(model))
	}
	if resetAt != "" {
		parts = append(parts, resetAt)
	}
	summary := strings.Join(parts, "; ")
	if snippet != "" {
		summary += " | " + snippet
	}

	return &QuotaErrorSignal{
		Code:       code,
		Model:      strings.TrimSpace(model),
		ResetAt:    resetAt,
		Summary:    summary,
		RawSnippet: snippet,
	}
}

// ValidateAssistantCompletion enforces unified quota error detection and guards against
// empty assistant replies falsely completing a dispatched task.
func ValidateAssistantCompletion(engine, output string, runErr error, model string) (error, *QuotaErrorSignal) {
	errText := ""
	if runErr != nil {
		errText = runErr.Error()
	}
	sig := DetectQuotaOrRateLimitError(output, errText, model)
	if sig != nil {
		return fmt.Errorf("%s (%s): %s", engine, sig.Code, sig.Summary), sig
	}
	if runErr != nil {
		return runErr, nil
	}
	if strings.TrimSpace(output) == "" {
		return fmt.Errorf("engine %q exited without assistant output (empty reply guard)", engine), nil
	}
	return nil, nil
}
