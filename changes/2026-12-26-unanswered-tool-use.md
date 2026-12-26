# Change Request: Don't Commit Tool Calls That Were Not Run

**Date:** 2026-12-26
**Status:** Accepted

## Ask

Fix conversations that break when a response is cut off during a tool call
([#25](https://github.com/rfbigelow/go-agents/issues/25)).

## Analysis

S2.6 already promised that committed state never contains an unresolved
`tool_use` block, but the loop committed any response that ended the run as it
was. When max_tokens cut off a tool call, the block stayed in history with no
result. The API rejected every later request, and `new_agent_with_history`
rejected the history.

Options were:

1. **Remove the blocks before committing (chosen).** Keeps the rest of the
   response, and the history stays valid.
2. **Answer them with error results.** The history would end with a user message,
   which breaks S2.15 invariants 1 and 2 on the next `run`.
3. **Roll back the turn and return an error.** Loses text that was already
   streamed to the application.

Consequences of the choice:

- **The calls are never run.** Their arguments may be incomplete; the SDK replaces
  arguments cut off partway with an empty object.
- **The model doesn't see that it attempted the call.** The attempt is only
  logged, as a warning.
- **Thinking is kept.** The API accepts an assistant message that holds only
  thinking.
- **A message left empty gets the placeholder text** already used by compaction
  (S2.18), to preserve alternation.
- **`run` still returns no error.** Reporting why the model stopped is
  [#24](https://github.com/rfbigelow/go-agents/issues/24).

The library also ignored errors from assembling streamed events into a message.
These now end the stream with an error, so a partial message is not committed.

The failure was reproduced against the live API with Claude Opus 5.6 and Haiku
5.5. Thinking-only messages were accepted by those models and by Haiku 4.5 with
`enabled` thinking.

## PEGS Impact

- **S2.2 (Agent Loop Execution):** tool calls run only when the response stopped
  to use tools.
- **S2.6 (Conversation State Management):** adds the removal rule, and that a
  stream event that cannot be accumulated is an error (Completer section).
- **S6.40 (Tool Call Not Run):** new; verifies both S2.2 and S2.6 rules.
