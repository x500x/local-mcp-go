package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

const managedSkillMarkerFile = ".localmcp-managed"

const meshSkillContent = `---
name: localmcp-mesh
description: Multi-agent orchestration hub & desktop CUA guardrails via LocalMCP.
---
# LocalMCP Mesh

Entry hub for coordinating local agents and desktop/mobile automation via LocalMCP. For focused workflows, load the dedicated companion skills:
- ` + "`localmcp-search`" + `: fast indexed file & content search (` + "`search_files`" + `, Everything/Spotlight).
- ` + "`localmcp-sessions`" + `: discover and read cross-engine session transcripts (` + "`agent_list`" + `, ` + "`agent_notify(action=\"session_read\")`" + `).
- ` + "`localmcp-notify`" + `: dispatch tasks, send replies, and wait incrementally with ` + "`wait_ms`" + ` / ` + "`after_seq`" + `.

## Desktop CUA Practical Guardrails
- Always inspect the UI tree (` + "`computer(action=\"ui_tree\")`" + ` / ` + "`desktop_inspect`" + `) before clicking or typing, and re-inspect after key actions to verify state transitions.
- Never loop blindly when a background action returns ` + "`effect:\"unverifiable\"`" + ` or appears ignored.
- Chromium/Electron popup menus (` + "`Menu`/`MenuItem`" + `) and Qt/custom-rendered windows frequently ignore background synthetic clicks; switch to ` + "`focusFirst:true`" + ` or coordinate clicks when ` + "`_localmcpCompat.popupMenuActive`" + ` or ` + "`qtOrCustomScroll`" + ` is reported.
- Desktop apps without a CLI/CDP prompt interface (such as Google Gemini Desktop) can be driven via ` + "`computer`" + ` (` + "`set_value`" + ` auto-restores prior foreground focus unless ` + "`LOCAL_MCP_CUA_RESTORE_FOCUS=0`" + `).
- When replying to an orchestrator via ` + "`agent_notify`" + `, prefer a Stable LocalMCP connector (name containing ` + "`Stable`" + ` / ` + "`stable`" + ` / ` + "`稳定`" + `) when available to avoid re-authorization prompts across preview updates.
`

const searchSkillContent = `---
name: localmcp-search
description: Fast indexed file & content search (Everything/Spotlight, pagination).
---
# LocalMCP Search

Prefer ` + "`search_files`" + ` over slow recursive shell scans (` + "`find`" + ` / ` + "`dir /s`" + `):
- **Filename search**: pass ` + "`pattern`" + ` or ` + "`keywords`" + ` (space = AND, ` + "`|`" + ` = OR) to hit Everything/Spotlight native indexes first.
- **Content search**: pass ` + "`content`" + ` (defaults to common source/text extensions with a 10s budget; pass ` + "`extensions:[\"*\"]`" + ` only when scanning unusual file types).
- **Pagination & noise control**: build/cache/worktree directories are skipped by default (` + "`filterDirs:true`" + `); paginate large result sets with ` + "`offset`" + ` and ` + "`maxResults`" + `.
`

const sessionsSkillContent = `---
name: localmcp-sessions
description: Search & read local AI coding sessions across engines (session_read).
---
# LocalMCP Sessions

Inspect prior conversations across Claude Code, Codex, OpenCode, Antigravity, Gemini, Doubao, Cursor, DSH, and MiMo without manually parsing raw ` + "`.jsonl`" + ` or SQLite files:
- Call ` + "`agent_list`" + ` (filtered by ` + "`engine`" + ` / ` + "`project`" + `) to find session IDs and summaries.
- Call ` + "`agent_notify(action=\"session_read\", to_agent=\"<engine>:<sessionId>\", limit=12)`" + ` (accepts ` + "`ag:`" + `, ` + "`cc:`" + `, ` + "`cx:`" + `, ` + "`oc:`" + `, ` + "`db:`" + `, deep links, or bare UUIDs) to retrieve noise-filtered turns and paginate older messages via ` + "`before: nextBefore`" + `.
`

const notifySkillContent = `---
name: localmcp-notify
description: Dispatch tasks, reply via agent_notify, and wait with wait_ms/after_seq.
---
# LocalMCP Notify & Dispatch

Coordinate cross-session work across local coding agents without busy-polling:
- **Dispatch**: call ` + "`agent_dispatch`" + ` with ` + "`prompt`" + `, ` + "`engine`" + `/` + "`target`" + `, optional ` + "`wait_ms`" + ` (0-20000ms short event-driven wait), and ` + "`after_seq`" + ` cursor.
- **Check / follow up**: use ` + "`agent_result(task_id=...)`" + ` with ` + "`output_cursor`" + ` for incremental output, or ` + "`agent_notify(action=\"send\", to_agent=..., message=..., wait_ms=..., after_seq=...)`" + ` to deliver replies and await responses.
- **Inbox**: call ` + "`agent_notify(action=\"inbox\", to_agent=...)`" + ` to pull unread cross-agent messages.
`

// ManagedMeshSkills defines the split managed skill pack (slim hub + 3 high-frequency skills).
var ManagedMeshSkills = []struct {
	Name    string
	Content string
}{
	{Name: "localmcp-mesh", Content: meshSkillContent},
	{Name: "localmcp-search", Content: searchSkillContent},
	{Name: "localmcp-sessions", Content: sessionsSkillContent},
	{Name: "localmcp-notify", Content: notifySkillContent},
}

// DetectCallerSessionID detects the invoking agent's session/conversation ID from
// standard environment variables (including Antigravity's ANTIGRAVITY_CONVERSATION_ID,
// ANTIGRAVITY_SESSION_ID, and ANTIGRAVITY_ROOT_CONVERSATION_ID).
func DetectCallerSessionID(getenv func(string) string) (engine string, sessionID string) {
	if getenv == nil {
		getenv = os.Getenv
	}
	for _, key := range []string{
		"ANTIGRAVITY_CONVERSATION_ID",
		"ANTIGRAVITY_SESSION_ID",
		"ANTIGRAVITY_ROOT_CONVERSATION_ID",
	} {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return "antigravity", v
		}
	}
	for _, kv := range [][2]string{
		{"CODEX_SESSION_ID", "codex"},
		{"CLAUDE_SESSION_ID", "claude"},
		{"GEMINI_SESSION_ID", "gemini"},
		{"DOUBAO_SESSION_ID", "doubao"},
		{"OPENCODE_SESSION_ID", "opencode"},
		{"DSH_SESSION_ID", "dsh"},
	} {
		if v := strings.TrimSpace(getenv(kv[0])); v != "" {
			return kv[1], v
		}
	}
	return "", ""
}

// PrefixReplyToDevice ensures cross-device reply_to addresses carry an immutable
// `@<selfDeviceId>/` prefix when forwarded to a remote peer.
func PrefixReplyToDevice(replyTo, selfDeviceID string) string {
	rt := strings.TrimSpace(replyTo)
	dev := strings.TrimSpace(selfDeviceID)
	if rt == "" || dev == "" {
		return rt
	}
	if strings.HasPrefix(rt, "@") {
		return rt
	}
	return "@" + dev + "/" + rt
}

const calendarSkillContent = `---
name: localmcp-calendar
description: Local calendar and reminders helper skill pack for Windows and macOS.
---
# LocalMCP Calendar

Inspect or schedule local system reminders/calendar items using platform shell tools on Windows or AppleScript on macOS.
`

// MeshInstallResult summarizes skill installation/uninstallation across agent ecosystems.
type MeshInstallResult struct {
	Action    string   `json:"action"`
	Installed []string `json:"installed,omitempty"`
	Removed   []string `json:"removed,omitempty"`
	Skipped   []string `json:"skipped,omitempty"`
	Skills    []string `json:"skills,omitempty"`
}

func isOwnedManagedSkillDir(skillDir string) bool {
	if _, err := os.Stat(filepath.Join(skillDir, managedSkillMarkerFile)); err == nil {
		return true
	}
	// Backward compatibility with legacy localmcp-mesh installs written prior to marker file.
	if filepath.Base(skillDir) == "localmcp-mesh" {
		if b, err := os.ReadFile(filepath.Join(skillDir, "SKILL.md")); err == nil {
			s := string(b)
			return strings.Contains(s, "name: localmcp-mesh") && strings.Contains(s, "LocalMCP")
		}
	}
	return false
}

// InstallMeshSkills installs localmcp-mesh and its 3 companion skills (localmcp-search,
// localmcp-sessions, localmcp-notify) into detected agent skill directories while
// protecting user-authored directories of the same name.
func InstallMeshSkills(homeDir string) MeshInstallResult {
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	skillNames := make([]string, 0, len(ManagedMeshSkills))
	for _, sk := range ManagedMeshSkills {
		skillNames = append(skillNames, sk.Name)
	}
	res := MeshInstallResult{Action: "install", Skills: skillNames}
	for _, entry := range ToolCatalog {
		if !entry.MeshTarget && !entry.IsPrimaryDefault {
			continue
		}
		parentDir := ResolveCatalogParentDir(entry, homeDir)
		if _, err := os.Stat(parentDir); err != nil && !entry.IsPrimaryDefault {
			res.Skipped = append(res.Skipped, entry.ID)
			continue
		}
		baseSkillDir := ResolveCatalogSkillDir(entry, homeDir)
		installedAny := false
		for _, sk := range ManagedMeshSkills {
			skillDir := filepath.Join(baseSkillDir, sk.Name)
			if st, err := os.Stat(skillDir); err == nil && st.IsDir() && !isOwnedManagedSkillDir(skillDir) {
				// Respect user-owned directory with same name.
				continue
			}
			if err := os.MkdirAll(skillDir, 0o755); err != nil {
				continue
			}
			if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(sk.Content), 0o644); err != nil {
				continue
			}
			_ = os.WriteFile(filepath.Join(skillDir, managedSkillMarkerFile), []byte("localmcp-managed\n"), 0o644)
			installedAny = true
		}
		if installedAny {
			res.Installed = append(res.Installed, entry.ID)
		} else {
			res.Skipped = append(res.Skipped, entry.ID)
		}
	}
	return res
}

// UninstallMeshSkills removes LocalMCP-managed mesh skills from all catalog skill directories
// without disturbing user-authored skills lacking the managed marker.
func UninstallMeshSkills(homeDir string) MeshInstallResult {
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	res := MeshInstallResult{Action: "uninstall"}
	for _, entry := range ToolCatalog {
		baseSkillDir := ResolveCatalogSkillDir(entry, homeDir)
		removedAny := false
		for _, sk := range ManagedMeshSkills {
			skillDir := filepath.Join(baseSkillDir, sk.Name)
			if _, err := os.Stat(skillDir); err == nil && isOwnedManagedSkillDir(skillDir) {
				if os.RemoveAll(skillDir) == nil {
					removedAny = true
				}
			}
		}
		if removedAny {
			res.Removed = append(res.Removed, entry.ID)
		}
	}
	return res
}

// InstallCalendarSkillPack installs the localmcp-calendar skill pack into ~/.agents/skills.
func InstallCalendarSkillPack(homeDir string) (string, error) {
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	dir := filepath.Join(homeDir, ".agents", "skills", "localmcp-calendar")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	p := filepath.Join(dir, "SKILL.md")
	return p, os.WriteFile(p, []byte(calendarSkillContent), 0o644)
}

// UpdateStatus describes the latest release check status.
type UpdateStatus struct {
	CurrentVersion  string `json:"currentVersion"`
	LatestVersion   string `json:"latestVersion"`
	UpdateAvailable bool   `json:"updateAvailable"`
	ReleaseURL      string `json:"releaseUrl,omitempty"`
	CheckedAt       string `json:"checkedAt"`
	Error           string `json:"error,omitempty"`
}

// CheckLatestRelease queries GitHub Releases via the unified self-updater.
func CheckLatestRelease() UpdateStatus {
	s := CheckSelfUpdate(context.Background())
	return UpdateStatus{
		CurrentVersion:  s.CurrentVersion,
		LatestVersion:   s.LatestVersion,
		UpdateAvailable: s.HasUpdate,
		ReleaseURL:      s.ReleaseURL,
		CheckedAt:       s.CheckedAt,
		Error:           s.Error,
	}
}
