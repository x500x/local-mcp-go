## What's Changed

### UI / UX Overhaul
- **管理控制台与认证页全面重构与去 AI 化设计升级** (`d62a381`)：
  - 采用统一克制的 **Paper & Ink（浅色）/ Carbon & Graphite（深色）** 设计系统，统一 1px 细线边框、等宽数字对齐（`tabular-nums`）与全套 14–16px 线性 SVG 图标，修复桌面端 `.grid-2` 塌陷、`.row-sub` 及 `--bg-1`/`--bg-2` 缺失等既有样式问题。
  - 重组侧边栏三分组并新增实时连接状态指示条；概览页升级为宽屏双栏仪表台，右侧新增实时**安全态势检查**与**常用操作**六宫格直达入口。
  - 「服务与安全」拆分为「基础与运行 / 鉴权与 OAuth / 行为与更新 / 引擎与协作」四个子页签，正式暴露 **OAuth 2.1 授权会话管理**（查看 Scope 与有效期、单条撤销与全部吊销）。
  - 新增全局 **`Ctrl+K` 快捷命令面板**、权限控制三栏预设卡片、文件传输可点击面包屑导航、运行诊断日志按级别着色与实时关键词过滤。

### Performance & Reliability
- **中国大陆网络环境内置下载全面提速** (`118a38c`)：
  - 刷新国内 GitHub 镜像池（移除失效节点，接入实测支持 Range 206 的多路 CDN/镜像），国内镜像自动直连绕过海外代理并与代理直连并行竞速。
  - 探测升级为 64 KiB 真实吞吐测速与多数一致文件大小校验；新增多 Range 并行分块窃取 + 多镜像条带化下载 + 慢尾对冲（Tail Hedging）+ `.chunks.json` 持久化断点续传（可通过 `LOCALMCP_DOWNLOAD_CONCURRENCY` 调整并发度）。
  - 热更新版本检查与校验和拉取全面并行竞速，为 `cloudflared` / `frpc` / `tsfunnel` / `ssh` 启用持久化断点续传。
- **修复 Windows 11 默认终端（Windows Terminal / `wt.exe`）隐藏窗口无效问题** (`a9b9d31`)：
  - 识别独立单标签 Windows Terminal 窗口（`CASCADIA_HOSTING_WINDOW_CLASS`）并支持原地隐藏/恢复；从交互式终端或共享多标签页隐藏时自动以 `CREATE_NO_WINDOW` 后台重启无缝脱离，不影响同窗口其他标签页；修复 `--hide-window` 覆写与重启标志优先级问题。
- **修复 `.env` 配置读写与热重载边界问题** (`e1c3f2d`)：
  - 修复 `.env` 路径发现、UTF-8 BOM 与行内注释解析、环境变量优先级覆盖、热重载同步及持久化回写链路。

### Security, Tools, Agents & Android (Upstream Sync)
- **同步上游 `ssesweb/local-mcp` 至 `v0.3.1-beta.36` (`5539169`)** (`cd494a3`)：
  - **P0 安全加固**：SSH 隧道 TOFU 主机密钥钉扎、Windows `cmd.exe` BatBadBut 参数注入拦截、`search_files`/`list_directory` 符号链接与敏感路径边界加固、OAuth 吊销墓碑保护与持久化 `revokedBeforeMs` 水位线。
  - **核心 / 协议 / P2P**：控制台新增 `LOCALMCP_RELAX_TOOL_ANNOTATIONS` 开关、国内直连 STUN 清理与 UPnP LAN SSRF 加固、100 技能 MCP 指令目录与 8000 字符预算、`computer` 动作自动批处理与细粒度 `(tool, action)` OAuth 权限校验。
  - **多智能体与 Mesh**：Antigravity 优先读取 `transcript_full.jsonl`、Windows 原生 `doubao.exe` 优先、事件驱动 `agent_dispatch`/`agent_notify`（`wait_ms` + `after_seq`）、OpenCode 2.x SQLite v2 与 Cursor `stream-json` 支持、`localmcp-mesh` 拆分为 4 技能并增加所有权标记。
  - **Android 增强**：通知栏与悬浮窗暂停/恢复守护、Android 11+ 网络接口环境变量与 `tsfunnel` 诊断、无障碍滚动手势兜底、三级粘贴回退（含 `EXTRA_IS_SENSITIVE` 与剪贴板还原）以及父子节点去重与遮挡过滤。

**Full Changelog**: https://github.com/x500x/local-mcp-go/compare/v0.2.50-go...v0.2.51-go
