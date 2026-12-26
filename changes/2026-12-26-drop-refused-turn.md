# Change Request: Keep Refused Turns Out of History

**Date:** 2026-12-26
**Status:** Accepted

## Ask

Stop one refusal from causing later runs to be refused too
([#38](https://github.com/rfbigelow/go-agents/issues/38)).

## Analysis

A refused response was committed to history like any other final response. The
[API documentation](https://platform.claude.com/docs/en/build-with-claude/refusals-and-fallback/reference/responses)
says that adding turns to a conversation that still holds the declined turn usually
returns another refusal, and that output produced before a refusal is incomplete
and should be discarded. This has not been reproduced with a real refusal.

**What to drop.** Options were:

1. **The refused turn (chosen).** The same rule as for a failed run (S2.2). If the
   first turn is refused, this removes the user message too.
2. **The whole run.** Also removes the user message after a tool turn, but loses
   the record of tools that ran, so the model may repeat side effects.
3. **Only the response.** Leaves the declined message in history, and history that
   ends with a user message is not resumable (S2.15).

**Whether it is automatic.** Always. An application that wants the refused text has
it in the run result. An option to keep the turn would serve no known use.

Consequences of the choice:

- **A refusal after a tool turn can still repeat.** The user message or the tool
  results that stay may be what was declined. The library can't tell, and dropping
  completed work can't be undone, so it leaves this to the application, which can
  go back to the history it had before the run.
- **A refusal is still a successful run**, with the same result as before.
- **`can_continue` can be true after a successful run**, when a refusal follows a
  tool turn or a run started from pending tool results. In the first case
  `continue` sends the refused request again, so `run` with a new message is
  usually better.
- **Sub-agent refusals follow the general handle rule.** The error carries the
  handle if the session holds a completed turn. This replaces the exception made
  in [the change for #34](2026-12-26-subagent-handle-on-failure.md).
- **A refused call doesn't update the conversation size** used by the proactive
  compaction trigger. Otherwise a large declined message could cause a compaction
  after it is gone. The call still counts toward usage.
- **Applications that assumed a refused message stays in history must change**, for
  example by saving it themselves.

## PEGS Impact

- **S2.2 (Agent Loop Execution):** defines what a refused run keeps.
- **S2.6 (Conversation State Management), S2.22 (Continuing a Run), E1 (Pending
  Tool Results):** cover refused runs.
- **S2.11 (Sub-Agent Composition):** removes the refusal exception.
- **S2.19 (Compaction Triggers):** excludes refused calls from the size signal.
- **S4.1, S4.2, S4.3:** add or update the refusal flows.
- **S6.40, S6.42:** updated.
- **S6.45 (Refused Turn Is Not Kept):** new.
