# Upstream Sync Log

- **Upstream Repository**: `ssesweb/local-mcp`
- **Synced Upstream Version**: `0.3.1-beta.36` (cherry-picked P0 security fixes, `/admin` `LOCALMCP_RELAX_TOOL_ANNOTATIONS` toggle, P2P STUN/UPnP hardening, 100-skill `instructions` catalog budget, `computer` auto-batch & granular `(tool, action)` OAuth scope gating, Antigravity `transcript_full.jsonl` preference, Windows native `doubao.exe` preference, event-driven `agent_dispatch`/`agent_notify` `wait_ms`+`after_seq`, OpenCode 2.x Rune/SQLite v2 & Cursor `stream-json`, 4-skill `localmcp-mesh` split, and Android accessibility/pause/DNS enhancements)
- **Synced Upstream Commit**: `5539169` (`2026-12-26`)
- **Synced At**: `2026-12-26`

## Synced Commits (`2026-12-22` `dce6659` .. `2026-12-26` `5539169`)

| Local Commit | Upstream Ref | Summary |
| --- | --- | --- |
| *(this commit)* | `d4196a3`, `c50a30f`, `95c3504`, `717376f`, `8a3fd65`, `5f5109c`, `16279ea` | **P0 Security & Line Endings**: Replaced SSH tunnel `InsecureIgnoreHostKey` with TOFU SHA-256 host-key pinning (`<artifactDir>/ssh-known-hosts.json`, mode `0600`, constant-time compare); added Windows `cmd.exe` BatBadBut argument injection guard (`ValidateWindowsBatchArgs` / `BuildWindowsCmdCommandLine`); enforced canonical sensitive-path and symlink root boundary checks across `search_files` (filename & content) and `list_directory`; protected OAuth revocation tombstones against active-grant pruning and persisted fail-closed `revokedBeforeMs` watermark in `oauth-grants.json` without breaking older still-active grants; pinned `*.sh`/`gradlew` LF endings in `.gitattributes` (`internal/core/ssh_tunnel.go`, `internal/core/tunnel.go`, `internal/core/shell_resolve.go`, `internal/tools/system.go`, `internal/core/fast_search.go`, `internal/tools/filesystem.go`, `internal/core/oauth_grants.go`, `internal/core/auth.go`, `.gitattributes`) |
| *(this commit)* | `2c02c67`, `4236e3f`, `c82529d`, `d1dee03`, `6a749c7` | **P1 Core Tools, Admin UI, P2P & Instructions**: Added `/admin` UI toggle & `/api/ui/admin/config` persistence for `LOCALMCP_RELAX_TOOL_ANNOTATIONS`; replaced dead `stun.miwifi.com` with CN-direct priority STUN servers (`bilibili`/`cdnbye`/`qq`) and hardened UPnP-IGD with RFC1918 LAN-only `LOCATION` SSRF check plus error `725` permanent-lease & `718` port-conflict retries; expanded MCP `instructions` skill catalog to 100 skills with 60-char folded descriptions, zh/en/ja hints, and 8000-char names-only fallback budget; added `computer` auto-batch (`steps`/`actions` without `action`) and granular `(tool, action)` OAuth `local.read` vs `local.control` scope gating in `Registry.CallTool` (`internal/ui/api.go`, `internal/ui/admin_page.go`, `internal/p2p/stun.go`, `internal/p2p/portmap.go`, `internal/core/context_discovery.go`, `internal/tools/computer.go`, `internal/tools/registry.go`) |
| *(this commit)* | `ee1978e`, `2e0517c`, `878b183`, `0f8ffc6`, `3db04a1`, `4ae380b` | **P2 Multi-Agent, Sessions & Mesh Skills**: Preferred Antigravity `transcript_full.jsonl` over compact `transcript.jsonl` across `conversations` and `antigravity-cli/brain`; preferred Windows bundled native `doubao.exe` over `.cmd` shims (`DOUBAO_BIN` override + fallback); added event-driven `wait_ms` (0–20000), `after_seq`, and `next_poll_ms` to `agent_dispatch` & `agent_notify`; added OpenCode 2.x Rune CLI numeric-semver discovery + SQLite `session_v2`/`session_message`/`session_part` reader and headless Cursor `stream-json` dispatch/error parsing; split `localmcp-mesh` into 4 managed skills (`localmcp-mesh`, `localmcp-search`, `localmcp-sessions`, `localmcp-notify`) with `.localmcp-managed` user-ownership guard (`internal/sessions/readers.go`, `internal/sessions/index.go`, `internal/agents/availability.go`, `internal/agents/hub.go`, `internal/tools/agents.go`, `internal/core/mesh.go`) |
| *(this commit)* | `d47da3d`, `7f5fe6d`, `4a11a41`, `6a749c7` | **Android Enhancements**: Added notification & floating-overlay Pause/Resume toggle (`ACTION_TOGGLE_PAUSE`) rejecting remote control/capture endpoints while keeping `/health` non-blocking; injected Android 11+ `LOCALMCP_ANDROID_INTERFACES`/`DEFAULT_IFACE`/`DEFAULT_GW` env & added friendly `tsfunnel` `netlinkrib`/`MagicDNS` diagnostics; added Accessibility `scroll` -> edge-safe (`>=24px`, `350ms`) gesture swipe fallback, 3-tier `set_value`/`type` fallback (`ACTION_SET_TEXT` -> `ACTION_PASTE` with API 33+ `EXTRA_IS_SENSITIVE` & `finally` clipboard restore -> tap+retry) with password masking, and parent-child deduplication + occluded-node filtering (`internal/core/tunnel.go`, `internal/tools/android_bridge.go`, `android/app/src/main/java/com/x500x/localmcp/`) |

## Synced Commits (`2026-12-21` `4051976` .. `2026-12-22` `dce6659`)

| Local Commit | Upstream Ref | Summary |
| --- | --- | --- |
| *(this commit)* | `19aacee`, `71b77ba`, `c255ebe`, `46d71d5`, `1c09ffd`, `c2f35a6` | Consolidated `run_powershell` & `run_applescript` into `run_shell` (preserving hidden aliases), added validated `env`, strict mode (`strict` default `true`), `0o600` exclusive temp script execution, Session-0 safe PowerShell Console encoding `try/catch` & ExecutionPolicy fallback; added macOS `LaunchDaemon` and Linux `systemd` `--pre-login` headless boot autostart; added `serverInfo.websiteUrl`, feedback instructions, and enriched tool return-field descriptions; added Android `SensitiveAppGuard` (31 default banking/payment/wallet/2FA packages with `!pkg` exemption) guarding screenshot/inspect/act endpoints (`internal/core/shell_resolve.go`, `internal/tools/system.go`, `internal/tools/registry.go`, `internal/tools/filesystem.go`, `internal/tools/agents.go`, `internal/core/service_collab.go`, `internal/core/protocol.go`, `internal/core/context_discovery.go`, `android/app/src/main/java/com/x500x/localmcp/SensitiveAppGuard.java`) |

## Synced Commits (`2026-12-20` `5ce805a` .. `2026-12-21` `4051976`)

| Local Commit | Upstream Ref | Summary |
| --- | --- | --- |
| `ec884d8` | `31965fe`, `938a67f`, `54f6c79`, `e1724cf`, `d04aaa3` | Added `read_file` batch mode (`files[]`, bounded total budget, per-file error isolation), unified `computer` tool (`screenshot`/`inspect`/`act`/`open`/`click`/`move`/`cursor`/`press`/`type`) while preserving 9 legacy tool names as hidden backward-compatible aliases, and added `LOCALMCP_RELAX_TOOL_ANNOTATIONS` opt-in flag (`internal/tools/read_file_batch.go`, `internal/tools/computer.go`, `internal/tools/registry.go`, `internal/core/config.go`) |
| `df65f9f` | `90bec2e` | Hardened OAuth 2.1 authorization: logged-in owner session (`lmcp_ui_sess`) one-click Approve/Deny with HMAC CSRF token + strict same-origin `Origin`/`Referer` check + `Cache-Control: no-store` / `X-Frame-Options: DENY`, default scope tightened to `local.read`, persistent `oauth-grants.json` (protected by `SENSITIVE_PATH_GUARD`) with `lmcp_tok_v2.` revocation checks, and `/api/ui/oauth/grants` + `/api/ui/oauth/grants/revoke` management endpoints (`internal/core/oauth_grants.go`, `internal/core/auth.go`, `internal/core/pages.go`, `internal/ui/api.go`) |
| `bc16ca1` | `2ffa3ba`, `4e8f0a7` | Preserved Cloudflare `http2` preference across TUN/Fake-IP (`198.18.0.0/15`) QUIC/UDP timeouts, added `TUNNEL_PROXY_MODE` (`auto`/`proxy`/`direct`) with explicit direct proxy-env stripping, and logged a one-time Chinese TUN bypass diagnostic hint (`internal/core/tunnel_proxy.go`, `internal/core/tunnel.go`) |
| `ad8a014` | `cc5d029`, `5c7f233`, `5f82074`, `8284dbf`, `8e6aade`, `afd013e`, `e3c71ef`, `4051976` | Added Xiaomi `mimo` CLI engine discovery/catalog/`mimo run --format json` dispatch, Windows WSL `/mnt/<drive>/...` & `\\wsl$\`/`\\wsl.localhost\` UNC path normalization, unified quota/rate-limit error detection with secret redaction & empty-reply false-completion guard, DSH/ACP non-assistant event filtering, Antigravity `gemini-4-*` -> `gemini-*` model normalization + explicit `cwd` validation, and Hermes cron/scheduled task session filtering (`internal/core/wsl_path.go`, `internal/agents/quota_guard.go`, `internal/agents/antigravity_catalog.go`, `internal/agents/availability.go`, `internal/agents/hub.go`, `internal/sessions/`) |
| *(this commit)* | `069d6a5`, `e885f46`, `8c72070`, `d737a46` | Added Windows pre-login headless boot autostart (`localmcp service install --pre-login`) via Task Scheduler `BootTrigger` XML (`PT0S`, `IgnoreNew`, `RestartOnFailure`, `start --no-tray --no-open --resume`) and clean uninstall (`internal/core/service_collab.go`, `internal/cli/service.go`, `cmd/localmcp/main.go`) |

## Synced Commits (`2026-12-19` `e3aed5d` .. `2026-12-20` `5ce805a`)
| Upstream Ref | Summary |
| --- | --- |
| `9cae09f` | Rate-limit `/oauth/register` (20 req/60s -> HTTP 429 + `Retry-After`), cap registered OAuth clients (256 -> HTTP 503), and expire pending unauthorized clients after 30 minutes while protecting authorized clients (`internal/core/auth.go`) |
| `19d49e5` | Tighten `PublicOrigin` resolution: ignore forged `Host` and `X-Forwarded-*` headers when `PUBLIC_MCP_URL` is unset, and validate direct request `Host`/port against the active listener (`internal/core/auth.go`) |
| `336bbdd` | Add read-only `agent_notify` `action="session_read"` supporting `<engine>:<sessionId>`, short engine prefixes (`ag:`, `cc:`, `cx:`, `oc:`, `db:`, etc.), bare UUIDs, and `localmcp://` / `/remote/chat/...` deep links with tool/thinking noise filtering, ~14,000-char compact budget, and `before`/`nextBefore` pagination (`internal/sessions/session_read.go`, `internal/agents/hub.go`, `internal/tools/agents.go`) |
| `ffd57d6`, `6a172ac`, `c29d3df` | Filter empty Codex drafts (only `session_meta`) and archived Codex sessions (`state_5.sqlite` `threads.archived != 0`), support newer DSH `session_projcache` title structures (`rows.title.val` string & `rows.titleSnapshot.val.title`), add Windows non-default drive & PATH DSH CLI discovery, and include Doubao CLI sessions in `sessions.Index.Refresh()` (`internal/sessions/readers.go`, `internal/sessions/index.go`, `internal/agents/availability.go`) |

## Synced Commits (`2026-12-17` `ea1dedb` .. `2026-12-19` `e3aed5d`)

| Upstream Ref | Summary |
| --- | --- |
| `48ec637` | `take_screenshot` single-window background capture (`window_id`/`app` via Windows `PrintWindow` + minimized TopMost-shield restore, macOS `screencapture -l`, Linux X11 `import`/`maim`) & `open_target(background: true)` focus-shielded `HWND_BOTTOM` launch |
| `0b51a6f` | `search_files` multi-word AND / `\|` OR / `keywords` pushdown to Everything & Spotlight, multi-root search, explicit `content` search with default text-extension guard & 10s budget, safe hidden fallback, and `authoritativeZero` preservation |
| `4cf743b` | Chromium/Electron transient popup menu (`Menu`/`MenuItem`) CUA detection & `_localmcpCompat.popupMenuActive` foreground fallback hint + `localmcp-mesh` CUA practical guardrails |
| `722bd93`, `2af2433` | MCP `2026-07-28` protocol compatibility (`tools/list` `ttlMs: 0` & `cacheScope: "private"`, modern `resultType: "complete"`) and repeatable/delimited `--root` multi-root CLI support |
| `c25f69e`, `d0f1398` | Default `SENSITIVE_PATH_GUARD` (always enforced in read-only mode, opt-out via `SENSITIVE_PATH_GUARD=0` in full-control mode) and Windows `\\?\` / `\\?\UNC\` verbatim path prefix stripping |
| `a2c1538` | Cloudflare TUN/FakeIP `context canceled` storm detection & auto-rebuild (45s window, 7-event threshold, 120s cooldown, 3/hr cap), isolated cancel log noise suppression, and `originRequest` keepalive config |
| `9054e1f`, `d26af93`, `29f31e8`, `5f6eff5`, `6240eac`, `df9d042` | Doubao CLI engine & ACP v1 (`DOUBAO_CLI_NO_UPDATE_CHECK=1`), dynamic multi-engine model catalog enrichment + Antigravity `tagTitle`/`description`/`MODEL_PLACEHOLDER_M556..M559` metadata, Antigravity dual-dir (`conversations` + `antigravity-cli/brain`) counting, DSH nested `{event:{type,data}}` envelope & string content unwrapping, and `mesh` `ANTIGRAVITY_CONVERSATION_ID` + cross-device `@<deviceId>/` `reply_to` prefixing |

## Synced Commits (since `2026-12-16` `37e4262`)

| Upstream Ref | Summary |
| --- | --- |
| `2511783` | Added `core.BuildSilentCLIEnv` defaulting `AGY_CLI_DISABLE_AUTO_UPDATE=true` & `NO_UPDATE_NOTIFIER=1` (preserving explicit values) and wired it + `core.HideWindow` into `antigravity_catalog.go` and `hub.go` CLI spawns to prevent Windows console flashes |
| `ea99f54` | Relaxed `agy models --json` CLI cold-start timeout from 4s to 12s (`agyCLIColdStartTimeout`) |
| `112a5c2` | Desktop CUA enhancements: Gemini desktop detection & `_localmcpCompat` hints in `desktop_inspect` (`windows` & `tree`), Chromium/Electron cold-start empty-shell UIA tree 320ms retry (`chromiumAxAwakened`), `set_value` automatic foreground focus restoration (`restoreFocus` / `LOCAL_MCP_CUA_RESTORE_FOCUS`), and Stable connector reply guidance in `mesh.go` |
| `f4aeb75` | Upgraded GitHub Actions in `.github/workflows/release.yml` to Node 24 major versions (`checkout@v7`, `setup-go@v7`, `upload-artifact@v7`, `download-artifact@v8`, `setup-java@v6`, `setup-gradle@v6`) |

## Synced Commits (`2026-12-14` `f2224e7` .. `2026-12-16` `37e4262`)

| Local Commit | Upstream Ref | Summary |
| --- | --- | --- |
| `012b9bb` | `c6ac1a2` | Echo `Mcp-Session-Id` on non-initialize POST `/mcp` responses (including 202 notifications) and set explicit 120s `IdleTimeout` |
| `c571f84` | `2a7c2fb`, `56f25f0`, `233a6de` | System proxy fallback (env / Windows registry / macOS `scutil`), `cloudflared` `--protocol http2` under proxy, proxy URL credential redaction, and `cloudflared tunnel list` `null` handling |
| `f9542c3` | `c2c31f7`, `d191395` | Tailscale Funnel FakeIP (`198.18.0.0/15`) filtering with DoH public IPv4 + SNI probe, `cert_ready` event wakeup, and low-frequency 3-minute fallback retry + wake recovery |
| `9388648` | `c422585` | Desktop CUA enhancements: `window_state`/`desktop_state` aliases, Qt/custom-rendered & large-window `_localmcpCompat` hints, `focusFirst`, and `delay_ms`/`wait_ms` step pacing |
| `4eba39f` | `65ac685` | Cross-desktop Linux adapter (`LOCALMCP_LINUX_DESKTOP` / `LOCALMCP_HYPRLAND_TOOLS`, `systemctl --user` env fill, Hyprland/KDE/GNOME/X11 screenshot & window control with `--` flag-injection guards) |
| `876ced8` | `c7dbda7` | Cursor / Grok Build session discovery (`state.vscdb` + `agent-transcripts`), `grokbuild`/`grok-build` alias, and `cursor://` background-agent deeplink parser/builder |
| `fdc0b27` | `6974661` | Antigravity online Hub model catalog discovery (`GetCascadeModelConfigData` / `GetUserStatus`, `clientModelSorts`, `disabled` filter) with 30s CLI failure cooldown |

## Intentionally Skipped / Already Covered

- `4ec1966` (embedded Everything `LocalMCPIndex` retirement & `tsk_*.log` cleanup): `local-mcp-go` calls Windows Everything IPC natively via Win32 syscalls (no embedded Everything server/DB or C# helper exe) and keeps dispatched tasks in-memory with a 32-item cap (no disk `tsk_*.log` files).
- `c608f7c` (`.gitattributes` LF for `*.sh`): repository already has `.gitattributes`.
- `b791427`, `92093a0` (plain HTTP `Secure` cookie drop): `internal/core/auth.go` already sets `Secure` strictly from `r.TLS != nil || X-Forwarded-Proto == "https"`.
- `0bd56a2` (P2P `tools/call` bearer auth): `local-mcp-go` does not include the WebRTC P2P gateway.
- `37f2a3e` (Linux Electron installer / `.desktop` / `localmcp://` handler), Remote Workbench Group Chat & Bot UI (`v0.3.1-beta.1`..`beta.36`), A2UI renderer, Flutter/React Native clients, Electron desktop shell, WebRTC/SCTP/DTLS P2P gateway, Node/MSI hot-updater, and 9-language workbench i18n: intentionally excluded by `local-mcp-go` architecture (`cbd0f5b`).
