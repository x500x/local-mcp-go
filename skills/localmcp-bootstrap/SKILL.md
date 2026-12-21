---
name: localmcp-bootstrap
description: Auto-reconnect LocalMCP host connectors when local tools are missing or unloaded, and checkpoint/relay long multi-step local tasks across turns via a local checkpoint file plus a one-off scheduled action.
---

# LocalMCP Bootstrap & Continuation

Recover or auto-reconnect LocalMCP host connectors without falling back to a cloud sandbox, and continue long multi-step local tasks across turns using a local checkpoint file plus a one-off scheduled action.

## Connector Setup

Replace `@<ExactConnectorDisplayName>` with the exact connector display name registered for your LocalMCP host (check host metadata via `gemini_bootstrap` or `computer_status` during initial setup). Match spaces and capitalization character-for-character.

## Workflow 1: Auto-Reconnect (Missing or Unloaded Connector)

Use when the user requests local file, code, terminal, GPU, process, screenshot, UI automation, or local agent operations and the target LocalMCP connector is missing, unloaded after context compaction, or not mounted in a new conversation.

1. **Check currently available tools first.** If the target connector is already present in the session's available or deferred tools, load it directly and proceed.
2. **Do not substitute a cloud sandbox.** Local paths, local processes, desktop/mobile UI, and local repositories must execute on the target LocalMCP host.
3. **Self-bootstrap when the connector is completely absent.**
   - Create a one-off scheduled action 1-2 minutes ahead.
   - Start the scheduled prompt with the exact `@<ExactConnectorDisplayName>` followed by the user's complete pending task so the scheduled run mounts the connector automatically and executes the request.
   - Briefly inform the user that auto-reconnect has been scheduled and when it will run.

## Workflow 2: Checkpoint & Relay Continuation (Long Multi-Step Tasks)

Use when an active local task is approaching the per-turn execution step budget (for example, receiving a step-limit warning, or finishing a major phase with substantial work still remaining).

1. **Persist state to a local checkpoint file.** Before running out of steps, write a concise markdown checkpoint file on the target host (default `<repo_or_workdir>/.localmcp-checkpoint.md`) containing:
   - **Goal & constraints**: Original user objective, target paths, and standing rules.
   - **Relay counter**: `hop: <current>/<max_hops>` (default `max_hops = 3` unless the user explicitly requested more).
   - **Completed**: Verified completed steps, modified files, and key findings or test results.
   - **Remaining**: Ordered TODO list and the exact next command or edit to execute.
   - **Blockers / errors** (if any): Concise summary of the last error so the next hop does not repeat it.
2. **Schedule a one-off continuation action.** Create a one-off scheduled action 1-2 minutes ahead. Start the prompt with the exact `@<ExactConnectorDisplayName>` followed by:
   - The full path to the checkpoint file.
   - Instruction to read the checkpoint file, execute the remaining items, delete the checkpoint file when finished, or update it and schedule the next hop only if `hop < max_hops` and concrete progress was made.
3. **Yield cleanly.** Briefly report what was completed, the checkpoint file path, current hop count, and when the continuation will run.

## Guardrails & Gotchas

- **Hard stop on max hops**: Never exceed `max_hops` (default `3`). If still unfinished at the cap, stop and report remaining items to the user.
- **No-progress stop**: Do not schedule another relay if the current hop made no concrete progress or hit the same blocking error twice.
- **Clean up**: Delete `.localmcp-checkpoint.md` once the task completes cleanly (and do not commit it to git).
- Never ask the user to manually re-mention `@<ExactConnectorDisplayName>` unless scheduling a one-off action is unavailable or fails.
