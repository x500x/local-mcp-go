---
name: skydive
description: Operate the user's live desktop and voice loop like OpenAI ChatGPT Skydive via LocalMCP computer and skydive tools. Use whenever the user mentions Skydive, live voice desktop control, screen co-pilot, floating capsule, on-screen ink callouts, or asks you to watch their screen, listen via microphone, or interactively operate GUI apps on their host.
---
# skydive

Drive the user's live desktop and voice capsule as a high-intelligence, real-time Hybrid Skydive Co-Pilot: LocalMCP executes deterministic single-step spoken commands locally in <300ms (with Silero neural VAD + 192-dim CAM++ Speaker Lock) and streams compact `<45ms` Windows UIA element trees (`desktopView` with `e1..eN` IDs), active-window OCR, and semantic diffs straight to you so you can plan and execute complex, creative, multi-step, and Q&A desktop tasks in 1 verified round-trip.

## Core Operating Modes

### Mode 1: Live Voice + Screen Co-Pilot (Hands-Free Hybrid Loop)

When the user asks to start or test Skydive voice control (e.g. "开启 Skydive", "语音控制桌面", "再来试试"):

1. **Enter hybrid listening immediately — never walk away and never inject unrequested demo actions.**
   Call:
   `skydive(action="voice", voice=true, listen_after=true, wait_ms=25000, transcribe=true, local_reflex=true, include_ocr=true, include_ui_context=true, speak_text="Listening...")`
   - Keep `wait_ms=25000` (and `listen_next_ms=25000` on follow-ups) to stay comfortably inside Web MCP HTTP timeouts.
   - Do NOT end your assistant turn right after `voice=true`, and NEVER launch unrequested demo apps on your own.

2. **Understand Hybrid Local Reflex (`recentLocalActions`) vs Cloud Brain turns.**
   - Deterministic single-step spoken commands (`打开记事本`, `关闭计算器`, `往下滚`, `刷新`, `点击设置`, `复制`, `粘贴`, `最小化`) execute **locally on the host in <300ms** without stalling on a cloud round-trip.
   - When the user speaks a complex, creative, multi-step, or Q&A instruction, your `listen` call wakes immediately with:
     - `transcript`: the user's spoken instruction.
     - `recentLocalActions`: deterministic commands LocalMCP already executed since your last turn (use this for seamless context!).
     - `desktopView`: compact high-density snapshot containing:
       - `activeWindow`: foreground process, title, bounds `[x,y,w,h]`.
       - `focused`: currently focused control (`id`, `role`, `name`, live `value`, `len`).
       - `elements`: live Windows UIA interactive elements across Chrome, Edge, Electron (VS Code/Cursor/Feishu), WeChat, WinUI3, Settings, Notepad, formatted `"e<N>|<role>|<name>|<clickX>,<clickY>[|states][|val=...]"`.
       - `extraOCR`: active-window-prioritized OCR text not already covered by `elements`.
       - `diff`: exact state changes (`windowChanged`, `focusChanged`, `valueChanged`, `addedElements`) since the previous step.
   - **Web MCP speed rule**: For normal UI interactions, reading text, filling forms, and clicking buttons/links/tabs, act directly from `desktopView` + `screenText` **without** burning an extra sandbox `curl mediaUrl` + `view_file` round-trip. Only fetch `mediaUrl` when pixel-level visual inspection of non-text media (images, diagrams, charts, videos, icon-only canvases) is genuinely required.

3. **Execute accurately in 1 batched round-trip using semantic self-verifying actions.**
   Always track `lastSeq = utteranceSeq` (or `latestUtteranceSeq`) and pass `after_seq=lastSeq` on every follow-up call:
   - **Spoken stop**: If `listening` is `false` (0ms local stop fired on "你可以停了" / "算了停了吧") or the user asks to stop ("停止监听", "结束语音", "stop"), call `skydive(action="stop")` if still listening and finish your turn cleanly.
   - **Multi-step desktop workflows (1 round-trip!)**: Combine steps in `computer(action="batch", steps=[...], after_seq=lastSeq, capture_after=true, include_ocr=true, include_ui_context=true, hud_text="✓ <concise status>", listen_next_ms=25000)`:
     - Prefer semantic actions over blind pixel guessing:
       - `{"action": "focus_window", "app": "msedge"}` (or `{"action": "open", "target": "..."}`)
       - `{"action": "wait_until", "app": "msedge", "query": "搜索", "timeout_ms": 4000}`
       - `{"action": "fill_element", "element_id": "e4", "text": "...", "clear": true, "press_enter": true}` (or `"app": "notepad", "clear": true, "text": "..."` for atomic Notepad writing; automatically uses UIA ValuePattern / RichEdit direct write / clipboard paste + readback verification!)
       - `{"action": "click_element", "element_id": "e7"}` (or `"query": "发送", "role": "button"` — tries native UIA Invoke/Select/Toggle, falls back to exact UIA/OCR click, and reports `verified` + `changeSummary`)
       - `{"action": "close_window", "app": "calc"}`
     - Only fall back to raw `click(x, y)` / `drag` / `scroll` / `key` when targeting canvas/non-UIA coordinates from `extraOCR` or an inspected image.
   - **Spoken Q&A**: When the user asks a direct question ("为什么…", "屏幕上报错是什么", "帮我解释一下"), optionally highlight the area with `computer(action="ink", ...)` and answer via `skydive(action="speak", text="<1-2 concise sentences>", tts=true, after_seq=lastSeq, listen_after=true, wait_ms=25000)` so the user hears the answer aloud AND sees it pinned below the top-center capsule. Keep `tts=false` for routine actions.

4. **Stay in the continuous loop until stopped or idle.**
   Keep looping `listen -> semantic batch act (capture_after + listen_next_ms=25000)` while the voice session is active; if a `listen` window times out with `heard: false` while the user is still mid-session (e.g. `recentLocalActions` shows they just ran local reflexes!), re-enter `skydive(action="listen", after_seq=latestUtteranceSeq, wait_ms=25000)` seamlessly rather than abandoning them.

### Mode 2: Direct Chat-Driven Desktop Task (No Microphone Needed)

1. **Perceive fast first.**
   - Call `computer(action="fast_ui")` (~45ms, returns full UIA `desktopView` with `e1..eN` IDs + live editor text) when operating structured apps/browsers/editors, OR `computer(action="screenshot", wait_still=true, include_ui_context=true, include_ocr=true)` when you also need OCR/visuals.
2. **Batch the whole visible workflow into 1 semantic call.**
   Use `click_element`, `fill_element`, `focus_window`, `close_window`, `wait_until`, and `key` inside `computer(action="batch", steps=[...], capture_after=true, hud_text="...")`.
3. **Highlight visually when explaining.**
   Use `computer(action="ink", shape="rect", x=..., y=..., w=..., h=..., color="#22c55e", text="...")` and clear with `computer(action="clear_ink")`.
4. **Verify from `verified` + `desktopView.diff`.**
   Check `verified`, `actualValuePreview`, and `desktopView.diff`; if an action did not change state, switch strategy instead of repeating the same blind click.

## Safety & Accuracy Principles

- **Action-silent, Q&A-audible**: Keep `tts=false` for desktop actions; set `tts=true` for direct spoken Q&A.
- **Human-takeover yield**: Keep `yield_on_human=true` so physical mouse/keyboard input always wins.
- **Confirm irreversible actions**: Ask before deleting files, sending external messages/emails, submitting payments, or overwriting unsaved user documents they did not ask to replace.
