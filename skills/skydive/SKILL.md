---
name: skydive
description: Operate the user's live desktop and voice loop like OpenAI ChatGPT Skydive via LocalMCP computer and skydive tools. Use whenever the user mentions Skydive, live voice desktop control, screen co-pilot, floating capsule, on-screen ink callouts, or asks you to watch their screen, listen via microphone, or interactively operate GUI apps on their host.
---
# skydive

Drive the user's live desktop and voice capsule as the single active Skydive brain - seeing live 1:1 frames, OCR text, and editor buffers, acting in batched steps with floating-capsule feedback and transparent screen ink, and staying in a continuous `listen -> act -> listen` loop during voice sessions.

## When to Use

- The user asks to start, test, or use Skydive, voice desktop control, or screen co-pilot mode.
- The user asks you to look at their screen, point something out on screen, or operate desktop GUI apps interactively.
- The user wants hands-free spoken interaction where you listen through the host microphone and act on their screen in real time.

## Core Operating Modes

### Mode 1: Live Voice + Screen Co-Pilot (Hands-Free Skydive Loop)

When the user asks to start or test Skydive voice control (for example, "开启 Skydive", "语音控制桌面", "再来试试"):

1. **Enter listening immediately - never walk away and never inject demo actions.**
   Call `skydive(action="voice", voice=true, listen_after=true, wait_ms=35000, transcribe=true, include_ocr=true, include_ui_context=true, speak_text="Listening...")`.
   Do NOT end your assistant turn right after `voice=true`, and NEVER launch unrequested demo apps on your own.

2. **Observe the live screen on every utterance - never pass `includeImage=false`.**
   Keep `includeImage=true` (default) and `include_ocr=true` so every `listen` and `capture_after` response provides:
   - `uiContext`: live window `bounds` (re-read every step in case the user moved or resized a window) plus `focusedControl.textLength` and `focusedControl.valuePreview` (live document text inside `Notepad` / `Edit` / `RichEdit`).
   - `screenText`: live WinRT OCR visible text phrases with exact 1:1 `(clickX, clickY)` pixel coordinates.
   - Live `frame` / `screenshot` image: inspect the captured frame whenever visual layout, icons, graphics, or non-text UI state matters.

3. **Act directly on what the user spoke, always passing `after_seq` and compounding the next listen.**
   Track `lastSeq = utteranceSeq` (or `latestUtteranceSeq`) and pass `after_seq=lastSeq` on every follow-up `computer` or `skydive` call so multi-breath utterances spoken while you act are coalesced in order without skipping:
   - **Spoken stop**: If `listening` is already `false` in the response (0ms local stop triggered on "你可以停了") or the user asks to stop ("可以停了", "停止监听", "结束语音", "stop"), call `skydive(action="stop")` if still listening and conclude your turn cleanly.
   - **Desktop or writing action**: Execute via `computer` (using `batch` for multi-step sequences) with `after_seq=lastSeq`, `capture_after=true`, `include_ocr=true`, `include_ui_context=true`, `hud_text="✓ <concise status>"`, and `listen_next_ms=35000`.
   - **Atomic Notepad / editor writing (focus + clear + write)**: When writing fresh or replacement content into Notepad (`记事本`) or an editor (and the user did NOT ask to continue/append via "继续", "接着", "续写"):
     - Prefer `computer(action="type", app="notepad", clear=true, restoreClipboard=true, text="...", after_seq=lastSeq, capture_after=true, include_ocr=true, include_ui_context=true, hud_text="✓ 已写入记事本", listen_next_ms=35000)` — this automatically launches or focuses Notepad, clears stale session-restored text, and writes directly into `RichEditD2DPT` without clipboard or IME glitches.
     - On older binaries or non-Win32 editors (Typora, VS Code, browser textareas), click the editor interior (`clickX, clickY`), send `{action:"key", keys:["CTRL","A"]}` + `{action:"key", keys:["BACKSPACE"]}`, then `{action:"type", restoreClipboard=true, text:"..."}`.
   - **Spoken question**: When the user asks a direct question expecting an answer ("为什么…", "你回答问题", "屏幕上这是什么"), highlight the relevant area with `computer(action="ink", ...)` if helpful, and answer via `skydive(action="speak", text="<1-2 concise sentences>", tts=true, after_seq=lastSeq, listen_after=true, wait_ms=35000)` so the user hears your answer aloud AND sees it pinned in the detached whisper platter below the top-center capsule. Keep `tts=false` for routine desktop actions.

4. **Keep looping inside the same turn while the conversation is active.**
   Continue `listen -> act (capture_after + listen_next_ms)` until the user says to stop (`listening: false`) or a `listen` window times out with `heard: false` after the requested task is complete.

### Mode 2: Direct Chat-Driven Desktop Task (No Microphone Needed)

When the user types a desktop task directly in chat without requesting live microphone listening:

1. **Look first.**
   Call `computer(action="screenshot", wait_still=true, include_ui_context=true, include_ocr=true)` to inspect the settled 1:1 frame, UI controls, and OCR coordinates.
2. **Batch every visible step into one action call.**
   Combine visible steps (or pass `app="notepad", clear=true` on `action="type"` for Notepad writing) into one `computer` call with `capture_after=true, wait_still=true, hud_text="..."`.
3. **Point things out visually with transparent screen ink.**
   Use `computer(action="ink", shape="rect", x=..., y=..., w=..., h=..., color="#22c55e", text="...")` and clear stale ink with `computer(action="clear_ink")`.
4. **Verify from the post-action snapshot.**
   Confirm the expected window or text change in `capture_after`'s `uiContext` (`focusedControl.textLength` / `valuePreview`), `screenText`, and frame; if unchanged, switch methods rather than repeating failed coordinates.

## Skydive Principles & Gotchas

- **Action-silent, Q&A-audible**: Keep `tts=false` for desktop actions (status shown on the top-center capsule); set `tts=true` for direct spoken Q&A so answers aren't missed while the user looks at their app window.
- **1:1 live coordinates**: Always use fresh `(clickX, clickY)` from the latest `uiContext` or `screenText` (`coord_space="desktop"`).
- **Human-takeover yield**: Keep `yield_on_human=true` so physical mouse or keyboard input by the user always takes priority.
- **Confirm irreversible actions**: Ask before deleting files, sending external messages or emails, submitting payments, or discarding unsaved user documents they didn't ask to replace.
