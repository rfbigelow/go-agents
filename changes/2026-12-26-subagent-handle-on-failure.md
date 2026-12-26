# Change Request: Return the Session Handle When a Sub-Agent Fails

**Date:** 2026-12-26
**Status:** Accepted

## Ask

Let the parent resume a multi-turn sub-agent whose first call failed
([#34](https://github.com/rfbigelow/go-agents/issues/34)).

## Analysis

A failed run keeps its completed turns (S2.2), but S2.11 said that error results
carry no session handle. When the first call failed, the parent could not reach
the kept turns. It had to start over, and could repeat side effects.

**When to include the handle.** Options were:

1. **When the session holds a completed turn (chosen).** A handle then always
   means that there is work to go on from.
2. **Always.** Simpler to state, but invites the parent to resume an empty session.
3. **Only when the first call fails.** The parent already has the handle after
   that, but the rule is harder to explain, and repeating it costs little.

**What the parent can do with it.** It sends a new prompt, which the sub-agent
receives after any pending tool results (S2.6). Continuing without a prompt
(S2.22) would need another tool argument, and a prompt such as "continue" does
nearly the same.

**Unreachable sessions.** A session is discarded if the call that created it does
not return its handle.

Consequences of the choice:

- **The rule covers incomplete responses that are errors**, not only failed runs,
  because tool turns before them are kept. This replaces the earlier decision to
  leave the handle out.
- **Refusals are the exception and carry no handle.** The refused turn stays in the
  session, and the API documentation says that such a conversation keeps getting
  refusals from the same model. Tool work done before a refusal is therefore still
  lost to the parent.
- **The handle has the same form as in successful results**, and the generated
  tool description explains what it means on an error.
- **A panic of the shared approval callback carries no handle.** It ends the
  parent's run, so the parent model never sees the result.
- **A handle does not promise that resuming works.** The cause of the failure may
  still be there, and the parent can start a new session instead.

## PEGS Impact

- **S2.11 (Sub-Agent Composition):** defines when an error result carries the
  handle, and when a session is discarded.
- **S3.5 (Sub-Agent API):** the documented handle format covers errors.
- **S4.3 (Sub-Agent Failure Isolation):** adds the resume-after-failure flow.
- **S6.33 (Multi-Turn Sub-Agent), S6.42 (Incomplete Sub-Agent Response):**
  updated.
