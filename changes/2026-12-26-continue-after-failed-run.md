# Change Request: Continue After a Failed Run

**Date:** 2026-12-26
**Status:** Accepted

## Ask

Make the history of a failed run resumable
([#29](https://github.com/rfbigelow/go-agents/issues/29)).

## Analysis

A run that failed after a completed tool turn left history ending with tool
results. `new_agent_with_history` rejected it, and the next `run` sent two user
messages in a row, although S2.6 promises that `messages` can always be resumed.

The issue names two exits, the iteration limit and an API error on a later turn.
Tests with a mocked Completer found more:

- **Cancellation between turns** and **a failed proactive compaction** on a later
  turn leave the same history.
- **Cancellation before the first call** leaves the unanswered user message.
- **A hook abort, hook failure or approval panic** discards the whole run,
  including completed tool turns. That history is valid, but S2.8 and S2.10 say
  state is kept up to the last completed turn.

Options were:

1. **Allow history to end with tool results (chosen).** Keeps a record of work
   that already ran.
2. **Roll back to the last assistant response.** Leaves the invariants alone, but
   the model forgets side effects and may repeat them.
3. **Commit a placeholder assistant message.** Keeps the work and the invariants,
   but attributes words to the model that it did not produce.

Tool results have the user role in the API, but come from the application, not
the person. History that ends with them is waiting for the model, so there are two
ways to go on: `continue` adds nothing and lets the model answer the results, and
`run` adds a new user message.

Consequences of the choice:

- **`continue` is a separate command.** Giving an empty `run` message this meaning
  would hide mistakes. `can_continue` tells an application which state a loaded
  session is in.
- **`run` puts the new text in the same message as the results**, after them,
  because roles must alternate and the API requires results to come first.
- **All failures follow one rule.** Completed turns are kept, and the turn in
  progress is not. For hook and approval failures this changes behavior to match
  what S2.8 and S2.10 already say.
- **A turn is committed only when it is complete.** No failure needs cleanup. Code
  that reads `messages` during a run, such as a hook, no longer sees the user
  message or tool calls of the turn in progress.
- **The turn in progress can still lose work.** If a `PostToolUse` hook aborts,
  the tools of that turn have run, but their results are not kept.
- **Compaction must leave the pending results and their tool calls in place.** The
  provided strategies already do, because they keep the latest turns.
- **The provided strategies can't shrink one very long unfinished run**, because
  they cut only between user messages. If that run alone exceeds the context
  window, `continue` fails the same way each time, and the application needs a
  custom strategy or a shorter history.
- **The change is additive for callers**, but `messages` can now be relied on to
  end with tool results after a failure. Applications that assume a final
  assistant message must check.

Not included: when the first call to a multi-turn sub-agent fails, the error
doesn't carry its session handle, so the parent can't reach the kept work.

## PEGS Impact

- **S2.2 (Agent Loop Execution):** defines what a failed run keeps.
- **Agent ADT (S2.1):** adds `continue` and `can_continue`.
- **S2.6 (Conversation State Management):** adds pending tool results, and how
  `run` adds text to them.
- **S2.15 (Conversation Resumption):** relaxes invariant 1.
- **S2.18, S3.6 (Compaction):** protect pending tool results.
- **S2.22 (Continuing a Run):** new.
- **S3.1, S4.1, S4.2, S5, E1:** follow the above.
- **S6.4, S6.8, S6.22, S6.24, S6.36:** updated.
- **S6.43 (Failed Run Keeps Completed Turns), S6.44 (Continuing a Run):** new.
