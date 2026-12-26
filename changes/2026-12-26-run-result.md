# Change Request: Return a Result From Run

**Date:** 2026-12-26
**Status:** Accepted

## Ask

Let applications tell a finished answer from a refusal or a cutoff
([#24](https://github.com/rfbigelow/go-agents/issues/24)).

## Analysis

`run` returned no error for every stop reason other than `tool_use`, and the
reason was only logged. An application could show a truncated answer as if it were
complete, and a parent agent received a cut-off sub-agent's partial text as a
normal result.

Options were:

1. **Return a result value from `run` (chosen).** Stopping early is an outcome
   callers should expect, and the API also reports it in a successful response.
2. **Return a typed error.** Hard to miss, but treats an expected outcome as a
   failure.
3. **Add a query for the last stop reason**, like `usage`. Not breaking, but
   existing callers would stay wrong without noticing.
4. **Carry the stop reason on the done event.** Not breaking, but the event fires
   on every LLM call, and callers without a handler get nothing.

Consequences of the choice:

- **An error means that no final response was reached.** Reaching the maximum
  iterations therefore stays an error.
- **It is a breaking change.** Every `run` call must accept the result.
- **A caller can still ignore the result.** A single completeness check makes the
  right thing easy, and the examples use it.
- **Unknown stop reasons count as incomplete**, so a reason the API adds later is
  not mistaken for a finished answer.
- **Sub-agent cutoffs are successful results, with a note.** An error result would
  lose the partial text and the session handle needed to continue. Refusals and
  other reasons are error results.
- **The session handle stays in the tool result's text.** The parent model needs
  it and sees only that text. A top-level Agent has no session, so the handle is
  not part of the run result.

What is committed to history does not change.

## PEGS Impact

- **S2.2 (Agent Loop Execution):** adds the run result and the meaning of an
  error; the Agent ADT's `run` returns it.
- **Completer ADT (S1.2):** completes the list of stop reasons and adds stop
  details to the response message.
- **S2.11 (Sub-Agent Composition):** defines what the parent receives for an
  incomplete response.
- **S3.1, S3.5 (Agent and Sub-Agent API):** mention the results.
- **S4.1, S4.3:** add the cutoff and refusal flows.
- **S6.41 (Run Result), S6.42 (Incomplete Sub-Agent Response):** new.
