## What's Changed

### Zero-Dependency Office/ZIP Extraction & Binary UTF-8 Dump Guard
- **`read_file` 原生提取 Office / ZIP 文档与内嵌图片标记** (`6e28095`，同步上游 `52198bb`)：
  - 基于 Go 标准库 `archive/zip` 与 `encoding/xml` 新增零外部依赖的 `internal/tools/document_extract.go`，自动将 `.docx`（标题、段落、表格）、`.xlsx`/`.xlsm`（自动剔除 `<rPh>` 拼音注音并转为 Markdown 表格）与 `.pptx`（逐页幻灯片文本）解析为干净的 UTF-8 Markdown。
  - **内嵌媒体标记与汇总**：自动解析 OOXML 关系表，在正文原位标注 `[Embedded Image: 路径, 字节数]`，并在末尾与 `structuredContent` 附带 `## Embedded Media` 列表及 `embeddedMediaCount`。
  - **`.zip` 索引与二进制防乱码拦截**：对 `.zip` 输出条目索引并内置解压膨胀上限与加密条目检测；在默认 `utf8` 模式下自动拦截 `.pdf`、旧版 OLE2 Office、音视频图片及含 `NUL` 字节的二进制乱码直吐，返回可操作指引（完整保留 `encoding="base64"`、`byteOffset` 与批量 `paths[]` 原有行为）。

### macOS Screen-Lock Guard & Desktop CUA Hardening
- **macOS 锁屏状态探测与无效截图/CUA 拦截** (`6e28095`，同步上游 `1b363e6`)：
  - `computer_status` 新增只读 `macDesktop` 控制台状态（不暴露账户隐私、不执行自动解锁）。
  - 在 macOS 锁屏或非当前活跃控制台会话时，前置拦截 `take_screenshot`、`desktop_inspect`、`desktop_act`、光标/键鼠调用及 `computer` 批量操作，明确返回 `MAC_SCREEN_LOCKED` 并保留批量失败步骤明细，防止黑屏或空控件树误导上层智能体。

### Multi-Agent Orchestration, Native Codex CLI & WorkBuddy Isolation
- **Windows 直调原生 `codex.exe` 防黑框弹窗与 WorkBuddy 续聊隔离** (`6e28095`，同步上游 `cc6ec92`, `f2b1f9d`)：
  - 新增 `ResolveNpmCodexNativeBin`，在 Windows 下自动穿透 npm `@openai/codex` 的 `.cmd` 包装脚本直调包内原生 `vendor/<triple>/{bin,codex}/codex.exe`（支持 x64/arm64 及嵌套/提升/单体布局），消除 `bin/codex.js` 二次启动引发的空白 `conhost` 终端弹窗。
  - 补齐 WorkBuddy 会话目录上下文解析（自动为 `~/.workbuddy/projects` 会话注入 `CODEBUDDY_CONFIG_DIR`）、`*-free` 计费路由后缀与档位占位模型名清洗、`stream-json` 错误事件回执解析，以及 `WorkBuddy-app` / `CodeBuddy-app` 窗口识别。
- **统一任务派发信封、同会话自通知防环路与 Codex 队列实时引导** (`6e28095`，同步上游 `eee016e`, `edb68b1`, `551830c`, `c5736b8`)：
  - 所有非人类网页直发的 `agent_dispatch` 任务统一包裹 `[Task <taskId> | from: <source>]\n<prompt>\n[/Task]` 成对信封；外部 MCP 客户端显式传入 `from_agent` 时强制保留 `(via <clientName>)` 防来源冒充。
  - `agent_notify` 发送路径前置 `IsSameAgentNotifyTarget` 拦截同会话自发自收（含引擎短别名与 UUID 前缀匹配），返回 `delivery: "skipped_self"` 避免死循环回复。
  - 新增互斥串行化的 Codex Desktop 运行中队列 UIA 实时引导（`SteerQueuedCodexDesktopMessage`），严格校验同行配对多语种「删除队列消息」按钮与提示词特征词，并严格尊重 `headless` 模式。

### Bidirectional QR File Drop (`/drop/<token>`), Scoped Preview & Cloud Continuity Skill Pack
- **双向扫码文件快传 `/drop/<token>` 与单文件作用域预览** (`6e28095`，同步上游 `d8cbcae`, `fbf80de`, `309e69e`, `3d82904`, `9418aea`)：
  - 新增 `>=256-bit` CSPRNG 令牌驱动的免装客户端 `/drop/<token>` 双向快传页与 `/api/ui/admin/files/drops` 管理接口，支持拖拽/选图流式上传、剪贴板截图/文字投递、重启持久化（`file-drop-rooms.json`）及 HTTP `Range 206` 断点续传下载。
  - 全链路采用不透明 `itemId` 零宿主机路径泄露、上传文件名清洗与冲突自动重命名、每次读流重验 `ResolveAllowedPath` + 敏感路径守卫、强制 `Content-Security-Policy: sandbox` + `X-Content-Type-Options: nosniff`，以及绑定单条目的 HMAC `?pt=` 在线预览令牌。
- **可选客户端中立「云端连续性」技能包** (`6e28095`，同步上游 `0f930e0`)：
  - 新增默认关闭的 `localmcp-cloud-continuity` 技能包（支持 `zh`/`en`/`ja` 本地化 LF `SKILL.md` 与 `/api/ui/admin/skill-packs` 启停管理），规范离线退避重连上限（2 次）与 `.mcp-artifacts/relay-checkpoint.md` 非权威状态备忘接力（上限 3 跳）。

**Full Changelog**: https://github.com/x500x/local-mcp-go/compare/v0.2.52-go...v0.2.53-go
