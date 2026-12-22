## What's Changed

### New Features & Security Hardening
- **合并 `run_powershell` / `run_applescript` 至 `run_shell` 并启用严格模式与无头加固** (`055d318`)：
  - `run_powershell` 与 `run_applescript` 收入 `run_shell` 的 `shell` 枚举，原工具名保留为隐藏向后兼容别名，进一步精简 `tools/list` 体积。
  - `run_shell` 与 `run_command` 新增结构化 `env` 传参及安全校验（键名/保留键拦截、64 键 / 16KB 单值 / 64KB 总量上限、Windows 大小写重复检查）。
  - 统一改用 `0o600` + `O_EXCL` 独占临时脚本文件执行：PowerShell 采用双 UTF-8 BOM `.ps1` + `-File`（默认开启 `Set-StrictMode -Version Latest`、`ErrorActionPreference='Stop'`、`PSNativeCommandArgumentPassing='Windows'`，提供 `strict: false` 逃生；策略阻塞时自动回退一次 `-ExecutionPolicy Bypass`；`try/catch` 包裹 `[Console]::InputEncoding/OutputEncoding` 兼容 Session 0 无头服务）；POSIX shell 默认 `set -euo pipefail`（`sh` 回退 `set -eu`）。
- **补齐 macOS 与 Linux 预登录无头自启** (`055d318`)：
  - `localmcp service install --pre-login` 新增 macOS `LaunchDaemon`（`/Library/LaunchDaemons/com.x500x.localmcp.prelogin.plist`，含未托管 plist 保护）与 Linux 系统级 `systemd`（`/etc/systemd/system/localmcp-go.service`，支持 `pkexec` 提权），三平台自启与卸载行为对齐。
- **Android 敏感应用保护（Sensitive App Guard）** (`055d318`)：
  - 新增 `SensitiveAppGuard`（默认开启，内置 31 个银行/支付/钱包/密码管理与 2FA 应用包名，支持自定义规则与 `!pkg` 豁免），在前台为受保护应用时自动拦截远程截屏、UI 树读取与输入控制。
- **MCP 协议规范与工具描述补全** (`055d318`)：
  - `initialize` 返回的 `serverInfo` 新增 `websiteUrl`，服务端 `instructions` 补充壳工具规范与仓库/Issue 反馈指引。
  - 补全 `computer_status`、`localmcp_info`、`run_shell`、`run_command`、`write_file`、`transfer_file`、`agent_*` 的关键返回字段说明。

### Documentation & Sync
- 同步上游 `ssesweb/local-mcp` 至 `dce6659`（2026-12-22），更新 `UPSTREAM_SYNC.md`。

**Full Changelog**: https://github.com/x500x/local-mcp-go/compare/v0.2.49-go...v0.2.50-go
