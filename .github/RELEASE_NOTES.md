## What's Changed

### New Features
- **统一 `computer` 桌面/移动自动化工具与 `read_file` 批量读取** (`ec884d8`)：
  - `read_file` 新增 `files[]` 批量读取模式（内置总字节预算与单文件错误隔离，一次调用读取多文件）。
  - 新增统一 `computer` 工具整合截屏、无障碍树检查/操作、后台启动与键鼠控制，同时保留 9 个历史工具名作为隐藏向后兼容别名；新增 `LOCALMCP_RELAX_TOOL_ANNOTATIONS` 注解放宽开关。
- **OAuth 2.1 授权安全加固与授权管理** (`df65f9f`)：
  - 已登录 `/admin` 会话（`lmcp_ui_sess`）支持一键批准/拒绝 OAuth 授权，附带 HMAC CSRF Token、严格同源 `Origin`/`Referer` 校验与 `Cache-Control: no-store` / `X-Frame-Options: DENY`。
  - 默认 OAuth scope 收紧为 `local.read`；持久化 `oauth-grants.json`（纳入 `SENSITIVE_PATH_GUARD` 保护），升级 `lmcp_tok_v2.` 令牌支持随时撤销，新增 `/api/ui/oauth/grants` 与 `/api/ui/oauth/grants/revoke` 管理接口。
- **Cloudflare 隧道 TUN/Fake-IP 稳定性增强** (`bc16ca1`)：
  - 在 TUN/Fake-IP（`198.18.0.0/15`）环境下 QUIC/UDP 超时时保留 `http2` 偏好，不再盲目退回 QUIC。
  - 新增 `TUNNEL_PROXY_MODE`（`auto` / `proxy` / `direct`）与一次性中文 TUN 分流诊断提示。
- **多智能体引擎升级与 WSL 跨平台路径归一化** (`ad8a014`)：
  - 新增小米 `mimo` CLI 引擎探测、模型目录、`mimo run --format json` 派单与会话索引。
  - 新增 Windows WSL `/mnt/<drive>/...` 及 `\\wsl$\` / `\\wsl.localhost\` UNC 路径归一化。
  - 统一额度/限流错误识别（带凭据脱敏）与空回复假完成守卫；过滤 DSH/ACP 非助手事件与 Hermes 定时任务会话；支持 Antigravity `gemini-4-*` → `gemini-*` 模型归一化与显式 `cwd` 校验。
- **Windows 开机预登录无头自启** (`6c7d827`)：
  - 新增 `localmcp service install --pre-login`（基于 Windows Task Scheduler `BootTrigger` XML，支持无超时限制 `PT0S`、防重入 `IgnoreNew` 与失败自动重启）。

### Refactoring & Cleanup
- **移除 `expose_port` 工具与端口代理（`/p/`、`/r/`）** (`96c4a54`)：精简 MCP 工具面与 HTTP 路由，减少非必要攻击面。

### Documentation & Sync
- 同步上游 `ssesweb/local-mcp` 至 `v0.3.1-beta.9+` (`4051976`)，更新 `UPSTREAM_SYNC.md` 及中英文 `README.md` / `README_EN.md`（内置工具列表更新为 24 个可见工具 + 9 个隐藏兼容别名）。

**Full Changelog**: https://github.com/x500x/local-mcp-go/compare/v0.2.47-go...v0.2.48-go
