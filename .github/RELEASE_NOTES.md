## What's Changed

### Built-In Toggleable Skills (`localmcp-bootstrap` & `skydive`)
- **内置 `skydive` 与 `localmcp-bootstrap` 技能（支持按需关闭）**：
  - 将 `skills/skydive/SKILL.md` 与 `skills/localmcp-bootstrap/SKILL.md` 随二进制默认内置（`source: "builtin"`），开箱即用。
  - 支持通过 `DISABLED_SKILLS` 及 `/admin` 技能面板开关独立禁用或重新启用任意内置技能，禁用后自动从默认 `local_skills` 与 MCP 指令列表中隐藏。

### Skydive Desktop & Voice Subsystem
- **单脑事件驱动 Skydive 桌面语音与视觉子系统**：
  - 集成进程内 Sherpa-ONNX 双通流式 Zipformer + SenseVoiceSmall 本地中文 ASR（锁定 `zh` + ITN、前端降噪与静音端点优化），以及 3D-Speaker CAM++ 192 维声纹锁与三步引导录入/自检。
  - 新增 `<250ms` 一级流式反射与二级流式 Ghostwriter 编辑器直写、实时编辑器文本读取（`WM_GETTEXT`）+ 云端桥接 WinRT OCR 感知、45 秒单脑 MCP 租约与多句合并、`0ms` 复合语音停止指令，以及顶部液态玻璃悬浮胶囊与透明屏幕墨迹。
  - 修复 Win11 XAML 记事本焦点抢占、旧内容未清除与直写可靠性：按进程/类名严格匹配应用窗口（防止标题含“记事本”的浏览器标签页抢走焦点）、`CreateProcessW` 直投 `WinSta0\Default` + `VK_MENU`+`0xE8` 解锁 `SetForegroundWindow` 真前台聚焦、对 `RichEditD2DPT`/`Edit` 通过 `EM_SETSEL` + `EM_REPLACESEL` 原生清空与直写（支持 `computer(action="type", app="notepad", clear=true)` 与“打开记事本写个小说”复合流式代笔），彻底绕过剪贴板竞态与中文输入法拦截。
  - 修复 Win11 XAML 记事本关闭与修饰组合键发送、`open_target` 裸应用名与中文别名解析，以及纯文本 MCP 桥接下的临时媒体令牌（`?media=<token>`）回传。

### Standalone Magpie / OpenCode Plugin Host & 3-Mode Admin UI
- **独立 Magpie / OpenCode 兼容插件宿主**：零外部 Magpie 依赖运行 JS/ESM 工具插件、调用中间件与 Provider 网关，并与 Skydive 视觉/转写能力进程内打通。

**Full Changelog**: https://github.com/x500x/local-mcp-go/compare/v0.2.53-go...v0.2.54-go
