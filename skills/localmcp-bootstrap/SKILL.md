---
name: localmcp-bootstrap
description: Auto-reconnect LocalMCP host connectors when local tools are missing, unloaded, or temporarily offline (with retry cap), and checkpoint/relay long multi-step local tasks across turns via a local checkpoint file or inline handoff plus a one-off scheduled action.
---

# LocalMCP Bootstrap & Continuation

Recover or auto-reconnect LocalMCP host connectors without falling back to a cloud sandbox, and continue long multi-step local tasks across turns using a local checkpoint file (or inline handoff under tight step budgets) plus a one-off scheduled action.

## Connector Setup

Replace `@<ExactConnectorDisplayName>` with the exact connector display name registered for your LocalMCP host (check host metadata via `gemini_bootstrap` or `computer_status` during initial setup). Match spaces and capitalization character-for-character.

## Workflow 1: Auto-Reconnect (Missing, Unloaded, or Offline Connector)

Use when the user requests local file, code, terminal, GPU, process, screenshot, UI automation, or local agent operations and the target LocalMCP connector is missing, unloaded after context compaction, not mounted in a new conversation, or temporarily unreachable.

1. **Check currently available tools first.** If the target connector is already present in the session's available or deferred tools, load it directly and proceed.
2. **Do not substitute a cloud sandbox.** Local paths, local processes, desktop/mobile UI, and local repositories must execute on the target LocalMCP host.
3. **Self-bootstrap when the connector is missing or unloaded (host expected online).**
   - Create a one-off scheduled action 1-2 minutes ahead.
   - Start the scheduled prompt with the exact `@<ExactConnectorDisplayName>` followed by the user's complete pending task so the scheduled run mounts the connector automatically and executes the request.
   - Briefly inform the user that auto-reconnect has been scheduled and when it will run.
4. **Distinguish an offline host or tunnel from an unloaded connector.**
   - If the connector is mounted or already retried once, yet tool calls fail with transport/host-unreachable errors (such as 502/503, connection refused, tunnel offline, or host asleep/timeout), treat it as an offline host rather than a missing connector.
   - Cap automatic offline reconnect retries at **1-2 attempts** with brief backoff (e.g., 2-3 minutes apart). If the host remains unreachable, stop scheduling retries and report clearly to the user that the host or tunnel appears offline.

## Workflow 2: Checkpoint & Relay Continuation (Long Multi-Step Tasks)

Use when an active local task is approaching the per-turn execution step budget (for example, receiving a remaining-step warning with 3-5 calls left, or finishing a major phase with substantial work still remaining).

1. **Freeze immediately on a step-limit warning.** As soon as a remaining-step warning appears, stop starting new business actions, exploratory debugging, or risky scripts. Reserve the remaining calls strictly for state handoff and scheduling—never gamble the final 1-2 calls.
2. **Persist state (checkpoint file or low-budget inline fallback).**
   - **Standard (`>= 3` calls remaining):** Write a concise markdown checkpoint file on the target host (default `<repo_or_workdir>/.localmcp-checkpoint.md`) containing:
     - **Goal & constraints**: Original user objective, target paths, and standing rules.
     - **Relay counter**: `hop: <current>/<max_hops>` (default `max_hops = 3` unless the user explicitly requested more).
     - **Completed**: Verified completed steps, modified files, and key findings or test results.
     - **Remaining**: Ordered TODO list and the exact next command or edit to execute.
     - **Blockers / errors** (if any): Concise summary of the last error so the next hop does not repeat it.
   - **Low-budget inline fallback (`<= 2` calls remaining):** Skip writing `.localmcp-checkpoint.md` and embed the concise progress, hop counter, and remaining checklist directly inside the one-off scheduled prompt so the last call is not exhausted before scheduling.
3. **Stabilize metered or high-cost remote sessions.** Before yielding, stop or safely pause metered/high-cost processes started during the task (such as cloud-gaming browsers, paid GPU jobs, or idle remote sessions) unless the next relay hop will actively reuse them within 1-2 minutes.
4. **Schedule a one-off continuation action.** Create a one-off scheduled action 1-2 minutes ahead. Start the prompt with the exact `@<ExactConnectorDisplayName>` followed by:
   - Either the full path to `.localmcp-checkpoint.md` or the inline handoff state.
   - Instruction to resume the remaining items, delete the checkpoint file when finished, or update it and schedule the next hop only if `hop < max_hops` and concrete progress was made.
5. **Yield cleanly.** Briefly report what was completed, the checkpoint file path (or inline handoff), current hop count, and when the continuation will run.

## Guardrails & Gotchas

- **Hard stop on max hops**: Never exceed `max_hops` (default `3`). If still unfinished at the cap, stop and report remaining items to the user.
- **Offline retry cap**: Never loop indefinitely when a host or tunnel is offline (502/timeout/sleep); stop after 1-2 failed reconnect attempts and notify the user.
- **No-progress stop**: Do not schedule another relay if the current hop made no concrete progress or hit the same blocking error twice.
- **Clean up**: Delete `.localmcp-checkpoint.md` once the task completes cleanly (and do not commit it to git).
- Never ask the user to manually re-mention `@<ExactConnectorDisplayName>` unless scheduling a one-off action is unavailable or fails.
