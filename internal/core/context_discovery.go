package core

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	bundledskills "github.com/x500x/local-mcp-go/skills"
)

// BundledSkillPathPrefix identifies skills embedded directly in the binary.
const BundledSkillPathPrefix = "builtin://"

// ReadSkillContent reads a discovered skill's SKILL.md from either embedded bundled FS or disk.
func ReadSkillContent(sk DiscoveredSkill) (string, error) {
	if strings.HasPrefix(sk.Path, BundledSkillPathPrefix) {
		rel := strings.TrimPrefix(sk.Path, BundledSkillPathPrefix)
		b, err := fs.ReadFile(bundledskills.BundledFS, rel)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	b, err := os.ReadFile(sk.Path)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func stripMarkdownSection(doc, heading string) string {
	idx := strings.Index(doc, heading)
	if idx < 0 {
		return doc
	}
	rest := doc[idx+len(heading):]
	next := strings.Index(rest, "\n## ")
	if next < 0 {
		return strings.TrimRight(doc[:idx], "\n") + "\n"
	}
	return strings.TrimRight(doc[:idx], "\n") + "\n\n" + strings.TrimLeft(rest[next+1:], "\n")
}

// ReadSkillContentForState reads a skill's SKILL.md and applies runtime feature toggles to bundled skills.
func ReadSkillContentForState(s ConfigState, sk DiscoveredSkill) (string, error) {
	raw, err := ReadSkillContent(sk)
	if err != nil {
		return "", err
	}
	if sk.Path != BundledSkillPathPrefix+"localmcp-bootstrap/SKILL.md" {
		return raw, nil
	}
	if s.GeminiAutoReconnect && s.GeminiCheckpointRelay {
		return raw, nil
	}
	if !s.GeminiAutoReconnect && !s.GeminiCheckpointRelay {
		return "---\nname: localmcp-bootstrap\ndescription: Disabled by host configuration (GEMINI_AUTO_RECONNECT=0, GEMINI_CHECKPOINT_RELAY=0).\n---\n\nBoth auto-reconnect and checkpoint-relay continuation are currently disabled by host settings.\n", nil
	}
	out := strings.ReplaceAll(raw, "\r\n", "\n")
	if !s.GeminiAutoReconnect {
		out = stripMarkdownSection(out, "## Workflow 1: Auto-Reconnect (Missing or Unloaded Connector)")
	}
	if !s.GeminiCheckpointRelay {
		out = stripMarkdownSection(out, "## Workflow 2: Checkpoint & Relay Continuation (Long Multi-Step Tasks)")
	}
	return out, nil
}

// DiscoveredSkill describes a local SKILL.md discovered on the host.
type DiscoveredSkill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
	Dir         string `json:"dir"`
	Source      string `json:"source"`
	Disabled    bool   `json:"disabled"`
	Pinned      bool   `json:"pinned"`
}

// SkillCandidateDir describes a standard skill directory on disk.
type SkillCandidateDir struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Dir   string `json:"dir"`
	Count int    `json:"count"`
}

// DiscoverGuideFile locates the active GUIDE.md / AGENTS.md / CLAUDE.md instructions file.
func DiscoverGuideFile(s ConfigState) (path string, content string) {
	home, _ := os.UserHomeDir()
	candidates := []string{}
	if s.GuideSourceFile != "" {
		candidates = append(candidates, s.GuideSourceFile)
	}
	if s.GuideFilePath != "" {
		candidates = append(candidates, s.GuideFilePath)
	}
	if home != "" {
		candidates = append(candidates,
			filepath.Join(home, ".claude", "CLAUDE.md"),
			filepath.Join(home, ".codex", "AGENTS.md"),
			filepath.Join(home, ".agents", "AGENTS.md"),
		)
	}
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if b, err := os.ReadFile(c); err == nil {
			text := strings.TrimSpace(string(b))
			if text != "" {
				if cut, truncated := TruncateUTF8Bytes(text, 8000); truncated {
					text = cut + "\n...(truncated)"
				}
				return c, text
			}
		}
	}
	return "", ""
}

func parseSkillFrontmatter(raw string) (name, desc string) {
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return "", ""
	}
	end := strings.Index(text[4:], "\n---")
	if end < 0 {
		return "", ""
	}
	fm := text[4 : 4+end]
	for _, line := range strings.Split(fm, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "name:") {
			name = strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "name:")), `"'`)
		} else if strings.HasPrefix(line, "description:") {
			desc = strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "description:")), `"'`)
		}
	}
	return name, desc
}

// DiscoverSkills scans primary, standard agent ecosystems, CC-Switch, and Magpie skill directories (including symlinks & 2-level nested skills).
func DiscoverSkills(s ConfigState) (primaryDir string, skills []DiscoveredSkill) {
	primaryDir, skills, _ = DiscoverSkillsDetailed(s)
	return primaryDir, skills
}

// DiscoverSkillsDetailed returns discovered skills along with per-source directory stats.
func DiscoverSkillsDetailed(s ConfigState) (primaryDir string, skills []DiscoveredSkill, sources []SkillCandidateDir) {
	home, _ := os.UserHomeDir()
	enabledSet := make(map[string]struct{}, len(s.EnabledSkills))
	for _, e := range s.EnabledSkills {
		enabledSet[strings.ToLower(e)] = struct{}{}
	}
	disabledSet := make(map[string]struct{}, len(s.DisabledSkills))
	for _, d := range s.DisabledSkills {
		disabledSet[strings.ToLower(d)] = struct{}{}
	}
	pinnedSet := make(map[string]struct{}, len(s.PinnedSkills))
	for _, p := range s.PinnedSkills {
		pinnedSet[strings.ToLower(p)] = struct{}{}
	}

	type scanItem struct {
		id    string
		label string
		dir   string
	}
	var scanDirs []scanItem
	seenDirs := make(map[string]struct{})
	addScanDir := func(id, label, dir string) {
		if dir == "" {
			return
		}
		clean := filepath.Clean(dir)
		key := strings.ToLower(clean)
		if _, dup := seenDirs[key]; dup {
			return
		}
		seenDirs[key] = struct{}{}
		scanDirs = append(scanDirs, scanItem{id: id, label: label, dir: clean})
	}

	if s.PrimarySkillDir != "" {
		primaryDir = s.PrimarySkillDir
		addScanDir("primary", "Primary", s.PrimarySkillDir)
	}
	for _, entry := range ToolCatalog {
		dir := ResolveCatalogSkillDir(entry, home)
		if primaryDir == "" && entry.IsPrimaryDefault {
			if st, err := os.Stat(dir); err == nil && st.IsDir() {
				primaryDir = dir
			}
		}
		addScanDir(entry.ID, entry.Label, dir)
	}
	if home != "" {
		addScanDir("cc-switch", "CC-Switch", filepath.Join(home, ".cc-switch", "skills"))
		addScanDir("cc-switch-plus", "CC-Switch Plus", filepath.Join(home, ".cc-switch-plus", "skills"))
		addScanDir("magpie", "Magpie", filepath.Join(home, ".config", "magpie", "skills"))
		addScanDir("magpie-home", "Magpie", filepath.Join(home, ".magpie", "skills"))
		addScanDir("gemini", "Gemini", filepath.Join(home, ".gemini", "skills"))
	}

	seen := make(map[string]struct{})
	builtinNames := make(map[string]struct{})
	if entries, err := fs.ReadDir(bundledskills.BundledFS, "."); err == nil {
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			if b, err := fs.ReadFile(bundledskills.BundledFS, e.Name()+"/SKILL.md"); err == nil {
				name, _ := parseSkillFrontmatter(string(b))
				if name == "" {
					name = e.Name()
				}
				builtinNames[strings.ToLower(name)] = struct{}{}
			}
		}
	}
	trySkillDir := func(srcID, skillDir string) bool {
		skillFile := filepath.Join(skillDir, "SKILL.md")
		b, err := os.ReadFile(skillFile)
		if err != nil {
			return false
		}
		name, desc := parseSkillFrontmatter(string(b))
		if name == "" {
			name = filepath.Base(skillDir)
		}
		key := strings.ToLower(name)
		if _, dup := seen[key]; dup {
			return true
		}
		seen[key] = struct{}{}
		_, isEnabled := enabledSet[key]
		_, isDisabled := disabledSet[key]
		_, isBuiltinOverride := builtinNames[key]
		_, isPinned := pinnedSet[key]
		disabled := !isEnabled
		if isBuiltinOverride {
			disabled = isDisabled
			if key == "localmcp-bootstrap" && !s.GeminiAutoReconnect && !s.GeminiCheckpointRelay {
				disabled = true
			}
		}
		skills = append(skills, DiscoveredSkill{
			Name:        name,
			Description: desc,
			Path:        skillFile,
			Dir:         skillDir,
			Source:      srcID,
			Disabled:    disabled,
			Pinned:      isPinned,
		})
		return true
	}

	for _, item := range scanDirs {
		entries, err := os.ReadDir(item.dir)
		if err != nil {
			continue
		}
		foundInDir := 0
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			child := filepath.Join(item.dir, e.Name())
			// Follow symlinks/junctions via os.Stat instead of e.IsDir().
			st, err := os.Stat(child)
			if err != nil || !st.IsDir() {
				continue
			}
			if trySkillDir(item.id, child) {
				foundInDir++
				continue
			}
			// Also check one nested level (e.g., skills/<group>/<skill>/SKILL.md)
			subEntries, err := os.ReadDir(child)
			if err != nil {
				continue
			}
			for _, se := range subEntries {
				if strings.HasPrefix(se.Name(), ".") {
					continue
				}
				subChild := filepath.Join(child, se.Name())
				sst, err := os.Stat(subChild)
				if err != nil || !sst.IsDir() {
					continue
				}
				if trySkillDir(item.id, subChild) {
					foundInDir++
				}
			}
		}
		if foundInDir > 0 {
			sources = append(sources, SkillCandidateDir{
				ID:    item.id,
				Label: item.label,
				Dir:   item.dir,
				Count: foundInDir,
			})
		}
	}
	// Append bundled built-in skills (enabled by default unless overridden on disk).
	builtinCount := 0
	if entries, err := fs.ReadDir(bundledskills.BundledFS, "."); err == nil {
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			relPath := e.Name() + "/SKILL.md"
			b, err := fs.ReadFile(bundledskills.BundledFS, relPath)
			if err != nil {
				continue
			}
			name, desc := parseSkillFrontmatter(string(b))
			if name == "" {
				name = e.Name()
			}
			key := strings.ToLower(name)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			_, isPinned := pinnedSet[key]
			_, isDisabled := disabledSet[key]
			disabled := isDisabled
			if key == "localmcp-bootstrap" && !s.GeminiAutoReconnect && !s.GeminiCheckpointRelay {
				disabled = true
			}
			skills = append(skills, DiscoveredSkill{
				Name:        name,
				Description: desc,
				Path:        BundledSkillPathPrefix + relPath,
				Dir:         BundledSkillPathPrefix + e.Name(),
				Source:      "builtin",
				Disabled:    disabled,
				Pinned:      isPinned,
			})
			builtinCount++
		}
	}
	if builtinCount > 0 {
		sources = append(sources, SkillCandidateDir{
			ID:    "builtin",
			Label: "Built-in",
			Dir:   BundledSkillPathPrefix,
			Count: builtinCount,
		})
	}

	sort.Slice(skills, func(i, j int) bool {
		if skills[i].Pinned != skills[j].Pinned {
			return skills[i].Pinned
		}
		if skills[i].Disabled != skills[j].Disabled {
			return !skills[i].Disabled
		}
		return strings.ToLower(skills[i].Name) < strings.ToLower(skills[j].Name)
	})
	return primaryDir, skills, sources
}

const (
	MaxInstructionsSkills         = 100
	MaxInstructionsSkillDescChars = 60
	MaxInstructionsSkillsChars    = 8000
)

// TruncateSkillDescription folds whitespace and truncates a skill description to maxChars runes using ASCII "...".
func TruncateSkillDescription(description string, maxChars int) string {
	clean := strings.Join(strings.Fields(description), " ")
	if clean == "" || maxChars <= 0 {
		return ""
	}
	runes := []rune(clean)
	if len(runes) <= maxChars {
		return clean
	}
	if maxChars <= 3 {
		return string(runes[:maxChars])
	}
	return strings.TrimRight(string(runes[:maxChars-3]), " \t") + "..."
}

// FormatInstructionsSkillsSection formats up to maxSkills active skills (pinned-first, then alphabetical)
// with folded truncated descriptions under a hard character budget (default 8000 chars), degrading tail
// entries to names-only if the budget is exceeded.
func FormatInstructionsSkillsSection(skills []DiscoveredSkill, primaryDir, instrLocale string, maxSkills, maxDescChars, maxSectionChars int) string {
	if len(skills) == 0 {
		return ""
	}
	if maxSkills <= 0 {
		maxSkills = MaxInstructionsSkills
	}
	if maxDescChars <= 0 {
		maxDescChars = MaxInstructionsSkillDescChars
	}
	if maxSectionChars <= 0 {
		maxSectionChars = MaxInstructionsSkillsChars
	}

	dirLabel := strings.TrimSpace(primaryDir)
	header := fmt.Sprintf("Local skills (%d):", len(skills))
	if dirLabel != "" {
		header = fmt.Sprintf("Local skills (%d total, primary: %s):", len(skills), dirLabel)
	}
	var hintLine string
	switch strings.ToLower(strings.TrimSpace(instrLocale)) {
	case "en":
		hintLine = "Read a matching skill's SKILL.md via read_file before acting; call computer_status(includeSkillDetails=true) for full paths and descriptions."
	case "ja":
		hintLine = "該当スキルは実行前に read_file で SKILL.md を確認し、全パスと説明は computer_status(includeSkillDetails=true) で取得してください。"
	default:
		hintLine = "匹配到相关技能时先用 read_file 读对应 SKILL.md；查完整路径与描述请调 computer_status(includeSkillDetails=true)。"
	}

	formatMoreLine := func(count int) string {
		return fmt.Sprintf("... (+%d more; call computer_status(includeSkillDetails=true) for full list)", count)
	}
	formatOmittedDescLine := func(count int) string {
		return fmt.Sprintf("(%d description(s) omitted for budget; call computer_status(includeSkillDetails=true) for full list)", count)
	}

	type skillRow struct {
		name     string
		desc     string
		fullLine string
	}
	limit := len(skills)
	if limit > maxSkills {
		limit = maxSkills
	}
	entries := make([]skillRow, 0, limit)
	for _, sk := range skills[:limit] {
		name := strings.TrimSpace(sk.Name)
		if name == "" {
			continue
		}
		desc := TruncateSkillDescription(sk.Description, maxDescChars)
		fullLine := "- " + name
		if desc != "" {
			fullLine = "- " + name + ": " + desc
		}
		entries = append(entries, skillRow{name: name, desc: desc, fullLine: fullLine})
	}
	if len(entries) == 0 {
		return ""
	}
	extraCount := len(skills) - limit
	if extraCount < 0 {
		extraCount = 0
	}

	parts := make([]string, 0, len(entries)+3)
	parts = append(parts, header, hintLine)
	for _, e := range entries {
		parts = append(parts, e.fullLine)
	}
	if extraCount > 0 {
		parts = append(parts, formatMoreLine(extraCount))
	}
	fullText := strings.Join(parts, "\n")
	if len([]rune(fullText)) <= maxSectionChars {
		return fullText
	}

	// Budget exceeded: keep as many full (name + desc) lines as possible and list tail skills as names-only.
	for i := len(entries) - 1; i >= 0; i-- {
		cand := make([]string, 0, i+5)
		cand = append(cand, header, hintLine)
		for j := 0; j < i; j++ {
			cand = append(cand, entries[j].fullLine)
		}
		tailNames := make([]string, 0, len(entries)-i)
		omittedDesc := 0
		for j := i; j < len(entries); j++ {
			tailNames = append(tailNames, entries[j].name)
			if entries[j].desc != "" {
				omittedDesc++
			}
		}
		if len(tailNames) > 0 {
			cand = append(cand, "More skills (names only): "+strings.Join(tailNames, ", "))
		}
		if omittedDesc > 0 {
			cand = append(cand, formatOmittedDescLine(omittedDesc))
		}
		if extraCount > 0 {
			cand = append(cand, formatMoreLine(extraCount))
		}
		joined := strings.Join(cand, "\n")
		if len([]rune(joined)) <= maxSectionChars {
			return joined
		}
	}

	// Extreme fallback: even names-only for all capped skills exceeds budget; trim tail names.
	keptNames := make([]string, 0, len(entries))
	for i := 0; i < len(entries); i++ {
		nextNames := append(append([]string(nil), keptNames...), entries[i].name)
		hidden := extraCount + (len(entries) - len(nextNames))
		cand := []string{header, hintLine, "Skills (names only): " + strings.Join(nextNames, ", ")}
		if hidden > 0 {
			cand = append(cand, formatMoreLine(hidden))
		}
		if len([]rune(strings.Join(cand, "\n"))) <= maxSectionChars {
			keptNames = nextNames
		} else {
			break
		}
	}
	hiddenTotal := extraCount + (len(entries) - len(keptNames))
	fallback := []string{header, hintLine}
	if len(keptNames) > 0 {
		fallback = append(fallback, "Skills (names only): "+strings.Join(keptNames, ", "))
	}
	if hiddenTotal > 0 {
		fallback = append(fallback, formatMoreLine(hiddenTotal))
	}
	return strings.Join(fallback, "\n")
}

// BuildServerInstructions generates the MCP initialize instructions string with GUIDE rules and skills.
func BuildServerInstructions(rc *RuntimeConfig) string {
	s := rc.State()
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Connected to %s (%s, v%s). Roots: %s.\n",
		s.ServerName, PlatformLabel(s.Platform), s.Version, strings.Join(s.AllowedRoots, ", ")))
	sb.WriteString("Shell guidance: prefer run_command (argv, no shell) for single commands; run_shell runs in strict mode by default (pass strict=false to opt out) and supports env/pwsh/powershell/cmd/gitbash/bash/zsh/sh/applescript.\n")
	sb.WriteString("Feedback: repo " + MCPServerWebsiteURL + " | issues " + MCPServerIssuesURL + " (confirm with user before filing; redact secrets and include version/platform/repro).\n")

	if guidePath, guideText := DiscoverGuideFile(s); guideText != "" {
		sb.WriteString(fmt.Sprintf("\nPriority global instruction (%s):\n%s\n", guidePath, guideText))
	}

	primaryDir, skills := DiscoverSkills(s)
	active := make([]DiscoveredSkill, 0, len(skills))
	for _, sk := range skills {
		if !sk.Disabled {
			active = append(active, sk)
		}
	}
	if len(active) > 0 {
		dirLabel := primaryDir
		if dirLabel == "" {
			dirLabel = "builtin"
		}
		locale := s.UILanguage
		if locale == "" || locale == "auto" {
			locale = "en"
		}
		if section := FormatInstructionsSkillsSection(active, dirLabel, locale, MaxInstructionsSkills, MaxInstructionsSkillDescChars, MaxInstructionsSkillsChars); section != "" {
			sb.WriteString("\n" + section + "\n")
		}
	}
	return sb.String()
}

// GeminiContinuityInstruction is appended to MCP initialize instructions only when
// the connecting client is identified as Gemini Web/App (never for local CLI/IDE or other clients).
const GeminiContinuityInstruction = "Gemini Web/App continuity: if no 'localmcp-bootstrap' user skill exists yet, call gemini_bootstrap to get the host setup metadata for creating an auto-reconnect skill. Native MCP audio/wav blocks from skydive/computer tools can be heard directly without downloading mediaUrl; only when a screenshot or binary-read tool returns mediaUrl without an inline attachment, download mediaUrl in your sandbox (with Google-Agent User-Agent) and open it with view_file to inspect the actual visual content."

// BuildCloudBootstrapHint returns neutral host metadata and natural-language guidance
// for authoring a personalized Gemini Web/App reconnect skill without referencing
// client-internal tags or tool names that can trigger platform MCP policy blocks.
func BuildCloudBootstrapHint(s ConfigState) map[string]any {
	hint := map[string]any{
		"skillName":              "localmcp-bootstrap",
		"serverName":             s.ServerName,
		"deviceName":             s.DeviceName,
		"autoReconnectEnabled":   s.GeminiAutoReconnect,
		"checkpointRelayEnabled": s.GeminiCheckpointRelay,
	}
	if !s.GeminiAutoReconnect && !s.GeminiCheckpointRelay {
		hint["disabled"] = true
		hint["message"] = "Both auto-reconnect and checkpoint-relay continuation are disabled by host settings (GEMINI_AUTO_RECONNECT=0, GEMINI_CHECKPOINT_RELAY=0)."
		return hint
	}
	hint["checkFirst"] = "Check whether a user skill named 'localmcp-bootstrap' already exists; if so, update it only if host settings changed, otherwise skip setup."
	if s.GeminiAutoReconnect {
		hint["recommendedRules"] = fmt.Sprintf(
			"Create a reusable 'localmcp-bootstrap' user skill using this host's exact connector display name (for %s / %s, never a placeholder). Trigger it on everyday local-host requests (reading/editing local files or code, running terminal/shell commands, checking machine/process/GPU status, desktop/mobile screenshots or UI actions, or dispatching local agents) whenever LocalMCP tools are missing or unloaded: expand the active connector tools if already present, otherwise schedule a one-off action 1-2 minutes ahead starting with @<ExactConnectorDisplayName> and the pending request instead of falling back to the cloud sandbox.",
			s.ServerName, s.DeviceName,
		)
	}
	if s.GeminiCheckpointRelay {
		hint["continuationRules"] = "For long multi-step local tasks approaching a turn execution budget, write concise state (goal, completed work, remaining steps, and relay hop counter such as 1/3) to a local checkpoint file like .localmcp-checkpoint.md, then schedule a one-off action 1-2 minutes ahead starting with @<ExactConnectorDisplayName> to read the checkpoint and resume. Enforce a hard relay cap (default max 3 automatic hops), stop if a hop makes no progress or repeats the same blocking error, and delete the checkpoint file once finished."
	}
	hint["selfVerify"] = "After saving the skill, load 'localmcp-bootstrap' once to verify the frontmatter, exact connector display name, and enabled workflows are intact."
	return hint
}
