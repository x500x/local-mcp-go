---
name: skydive
description: Operate the user's live desktop and voice loop like OpenAI ChatGPT Skydive via LocalMCP computer and skydive tools. Use whenever the user mentions Skydive, live voice desktop control, screen co-pilot, floating capsule, on-screen ink callouts, or asks you to watch their screen, listen via microphone, or interactively operate GUI apps on their host.
---
# skydive

Drive the user's live desktop and voice capsule as an **Audio-First, Zero-Magpie Continuous Skydive Co-Pilot**: LocalMCP runs Silero neural VAD + 192-dim CAM++ Speaker Lock + system-audio anti-echo on the host and streams lossless 16 kHz `audio/wav` blocks directly to you (`0ms` ASR stall, zero ASR mishearing) alongside `<45ms` Windows UIA element trees (`desktopView` with `e1..eN` IDs), active-window OCR, and semantic diffs so you hear the user's exact voice and act in 1 verified round-trip.

## Core Operating Modes

### Mode 1: Audio-First Live Voice + Screen Co-Pilot (Continuous Single-Turn Loop)

When the user asks to start or test Skydive voice control (e.g. "开启 Skydive", "语音控制桌面", "继续监听"):

1. **Start Audio-First listening immediately — never output chat text and never inject unrequested demo actions.**
   Call:
   `skydive(action="voice", voice=true, listen_after=true, wait_ms=45000, includeAudio=true, include_ui_context=true)`
   - Do **NOT** pass `transcribe=true` or `local_reflex=true` unless explicitly requested: you hear the attached `audio/wav` block natively with zero ASR delay and zero homophone errors.
   - Do **NOT** pass `speak_text="Listening..."` (stay silent on startup like OpenAI Skydive).
   - `POST /mcp` streams SSE keepalives / `notifications/progress` automatically for long waits (up to `180000ms`; default `45000ms` stays safely inside strict proxy/connector timeouts while cutting quiet polls in half).

2. **STRICT CONTINUOUS-TURN RULE (Critical for Gemini Web & MCP sessions):**
   - **While `listening=true`, NEVER output a normal chat message and NEVER end your assistant turn!** Outputting chat text terminates the turn and breaks hands-free voice listening.
   - **Quiet timeout (`heard=false`, `keepListeningRequired=true`)**: output **NO text** and immediately call:
     `skydive(action="listen", after_seq=latestUtteranceSeq, wait_ms=45000, includeAudio=true, include_ui_context=true)`
   - **SILENCE & RELEVANCE RULE (like OpenAI Skydive)**: Listen directly to the attached `audio/wav` block (hearing tone, emotion, and background audio). If the audio is ambient sound, video/game playback, side-talk to someone else, or self-muttering not directed at you: output **NO text**, do **NO TTS**, do **NO HUD update**, and immediately call:
     `skydive(action="listen", after_seq=utteranceSeq, wait_ms=45000, includeAudio=true, include_ui_context=true)`

3. **Execute in 1 compound round-trip and stay inside the loop.**
   Always track `lastSeq = utteranceSeq` (or `latestUtteranceSeq`) and pass `after_seq=lastSeq` on every follow-up call:
   - **Spoken stop**: If `listening` is `false` (0ms local stop fired on "停止监听" / "别听了" / "算了停了吧") or the user explicitly asks to stop ("结束语音", "stop"), call `skydive(action="stop")` if still listening, then give a 1-line confirmation and end your turn cleanly.
   - **Desktop actions (silent, 1 round-trip!)**: Combine steps in `computer(action="batch", steps=[...], after_seq=lastSeq, capture_after=true, include_ui_context=true, hud_text="✓ <concise status>", listen_next_ms=45000, includeAudio=true)`:
     - Prefer semantic actions over blind pixel guessing using `desktopView` (`e1..eN` IDs + `activeWindow` + `focused` + `extraOCR` + `diff`):
       - `{"action": "focus_window", "app": "msedge"}` (or `{"action": "open", "target": "..."}`)
       - `{"action": "wait_until", "app": "msedge", "query": "搜索", "timeout_ms": 4000}`
       - `{"action": "fill_element", "element_id": "e4", "text": "...", "clear": true, "press_enter": true}` (or `"app": "notepad", "clear": true, "text": "..."` for atomic Notepad writing)
       - `{"action": "click_element", "element_id": "e7"}` (or `"query": "发送", "role": "button"`)
       - `{"action": "close_window", "app": "calc"}`
     - Only fall back to raw `click(x, y)` / `drag` / `scroll` / `key` when targeting canvas/non-UIA coordinates.
     - Keep `tts=false` for routine desktop actions; use `hud_text` for subtle visual feedback.
     - Notice: `computer(batch, listen_next_ms=45000)` returns the next `audio/wav` + warm screenshot + `desktopView` (or `keepListeningRequired=true` on quiet pause) in the **same single MCP round-trip**.
   - **Direct spoken Q&A / screen explanation (NEVER reply in chat text!)**:
     - Optionally highlight on screen with `computer(action="ink", ...)`.
     - Reply aloud AND keep listening in 1 call via:
       `skydive(action="speak", text="<1-2 concise spoken sentences>", tts=true, after_seq=lastSeq, listen_after=true, wait_ms=45000, includeAudio=true, include_ui_context=true)`
     - This speaks through the host speakers, shows the text below the floating capsule, and immediately resumes waiting for the user's next utterance without ending your turn.
   - **Speed rule**: Act directly from the inline `audio/wav`, `desktopView`, `screenText`, and inline screenshot without wasting sandbox `curl mediaUrl` round-trips unless an inline visual attachment is missing and pixel-level inspection is genuinely required.
   - **Graceful step-budget wrap-up**: Only if the platform forces you to finish the turn due to a per-turn step limit while `listening=true`, leave `listening=true` (do NOT call `stop` so any follow-up speech stays buffered on the host), display a brief HUD hint (`skydive(action="hud", text="单轮步数已满，回复「继续」续听")`), and inform the user in 1 short line.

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

- **Action-silent, Q&A-audible**: Keep `tts=false` for desktop actions; set `tts=true` for direct spoken Q&A via `skydive(action="speak", ..., listen_after=true)`.
- **Human-takeover yield**: Keep `yield_on_human=true` so physical mouse/keyboard input always wins.
- **Confirm irreversible actions**: Ask before deleting files, sending external messages/emails, submitting payments, or overwriting unsaved user documents they did not ask to replace.
