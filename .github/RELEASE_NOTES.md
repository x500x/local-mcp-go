## What's Changed

### Skydive Visual Desktop, Real-Time Voice & Anti-Mishearing Guards
- **集成 Skydive 视觉桌面智能体引擎** (`27da17f`, `be08e78`)：
  - 基于 `yetone/magpie`（MIT）完整移植零 CGo 跨平台 Skydive 视觉桌面计算引擎（`internal/skydive`），打通 MCP `skydive` 工具、`agent_dispatch(engine="skydive")`、`/admin` 控制台实时桌面预览面板及 `localmcp skydive "<task>"` CLI 命令。
  - 新增独立的 `SKYDIVE_HIDE_WINDOWS` 配置项（默认 `false`，在可见交互桌面上运行），与全局后台任务隐藏开关 `HIDE_TASK_WINDOWS` 解耦。
- **零 CGo 双向实时语音对话、本地 68 维音色声纹锁与系统外放防误听** (`03af987`, `292a603`)：
  - 支持 WebRTC `48kHz Opus` 实时流与 Direct 纯 Go `utteranceVAD` + `/v1/audio/transcriptions` 自动模型发现（及 Windows 离线 SAPI 兜底），内置常驻 `System.Speech` 语音播报、`40ms` RMS 回声跟踪与 `<5ms` 说话瞬时打断（Barge-in）。
  - **本地音色声纹锁（`SKYDIVE_VOICE_LOCK`、`SKYDIVE_VOICE_THRESHOLD` 默认 `0.78`）**：纯 Go 提取 68 维增益不变说话人特征向量（`C1..C20` MFCC 均值/标准差/一阶差分 + 自相关基频谐波度 + 8 频段生理子带对数能量比），支持在 `/admin` 浏览器录音或本机麦克风 4 秒录入最多 5 组本人声纹原型，在送往语音识别前实时拦截他人人声。
  - **系统外放防误听（`SKYDIVE_SYSTEM_AUDIO_GUARD` 默认 `true`）**：基于零 CGo Windows Core Audio COM `IMMDeviceEnumerator` -> `IAudioMeterInformation` 实时监测系统外放峰值并动态学习外放串音比，有效抑制外放视频/会议人声误触发，佩戴耳机时自动收敛至零惩罚。

### Dual-Layer Modular & Community Plugin System
- **新增双层插件架构（内置模块化运行时 + 外部 JS/ESM/中间件/沙箱页面插件宿主）** (`a0c4291`)：
  - **第一层内置模块运行时（`internal/pluginrt`）**：支持 `Requires`/`Provides` 拓扑排序与循环依赖检测、`OnDispose` LIFO 逆序异常隔离释放、`InUse` 热占用保护、反射 JSON Schema 配置校验以及 `all` / `essentials` 预设切换，统一编排 `masking`、`agents`、`upstreams`、`plugin-tools`、`skydive` 与 `shares` 模块。
  - **第二层外部插件宿主（`internal/plugin`）**：兼容 OpenCode 与 Magpie 社区插件格式，通过 `bun`/`node` JSON-RPC 承载外部 JS/ESM 工具（挂载为 `<short>_<tool>` 及 `/mcp/plugins/tools` 独立端点）、`beforeToolCall`/`afterToolCall`/`onToolAudit` 拦截审计中间件（`plugins` 管理工具自豁免防锁死）以及 `/_plugin/<hmac-token>/*` CSP 沙箱自定义页面；内置 `starter-tools`、`starter-guard`、`starter-dashboard` 三套离线脚手架模板，支持 `/admin` 插件中心、MCP `plugins` 工具与 `localmcp plugin` CLI 全生命周期管理。

### Cross-Platform Reliability & Bug Fixes (Windows / macOS / Linux / Android)
- **全面修复原版核心代码与新增子系统的 23 项跨平台缺陷** (`3704d6e`, `495a55a`)：
  - **macOS (`darwin`)**：修复 `search_files` 将 Everything `path:"..."` 语法误传给 Spotlight `mdfind` 导致文件名检索恒返回 0 条结果的问题（新增 `toSpotlightQuery()` 生成 `kMDItemFSName == "*term*"cd` 并在 0 命中时自动回退 `go-walk`）；自更新支持识别 `LocalMCP.app` 优先拉取签名 `.zip` 包通过 `ditto -x -k` 保留代码签名与公证票据（及裸二进制替换后自动 `codesign` 修复）；修复 JXA `AXCloseButton` 漏写 `()` 崩溃、`captureSingleWindowDarwin` 漏导入 `Foundation` 及空环境变量崩溃、`darwinDesktopInspect`/`Act` 吞掉 `ok:false` 错误、`type_text` 覆盖用户剪贴板以及 LaunchAgent/LaunchDaemon 缺失 Homebrew/用户 `PATH` 与 `launchctl bootout` 重载问题。
  - **Linux (`X11 / Wayland / Hyprland / systemd`)**：为 `gui_other.go`、`desktop_cua_unix.go`、`window_capture_other.go` 全面注入 `resolveLinuxDisplayEnv()`；补齐 Wayland/Hyprland `hyprctl`、`wtype`、`ydotool` 键鼠输入以及 `grim -g` 原生单窗口截图与窗口最大化/最小化/还原；修复 `wmctrl`/`xdotool` 未读取 `/proc/<pid>/comm` 匹配进程名及 `maim -i` 十六进制窗口 ID 报错；支持 `$APPIMAGE` 宿主机外层文件自更新/重启、`/usr/bin` 只读系统目录临时暂存与 `sudo -n install` 提权回退，以及 GNOME `gsettings` / KDE `kreadconfig` 系统代理自动探测。
  - **跨平台进程树回收**：新增 `core.ProcTree`（Unix `Setpgid` 负进程组 `SIGKILL` + Windows `KILL_ON_JOB_CLOSE` Job Object）接入 `agent_dispatch` 与 `runExecOnCurrentDesktop`，配合管道超时强制关闭机制，彻底消除任务取消或超时后的孤儿进程泄漏与 `wg.Wait()` 管道死锁。
  - **Windows & Android**：Windows 登录自启动由 Win11 24H2+ 弃用的 `.vbs`（`wscript.exe`）迁移为原生零 CGo COM `IShellLinkW` `.lnk` 快捷方式并自动清理旧 `.vbs`；`gitbash` 支持从 `PATH` 中的 `git.exe` 动态反推自定义安装目录并跳过 WSL `System32\bash.exe` 存根；Android 打通 `localmcp_info(action="apply")` 应用内 APK 自更新，并修复 Shizuku 提权模式下 `run_shell`/`run_command` 丢失 `env` 环境变量与 `strict` 严格模式的问题。

**Full Changelog**: https://github.com/x500x/local-mcp-go/compare/v0.2.51-go...v0.2.52-go
