# S6: Verification and Acceptance Criteria

## Verification Strategy

The library is verified at two levels:

- **Unit tests** with mocked API responses verify individual requirements.
  The Anthropic API (E2.1) is mocked to provide deterministic, repeatable
  test scenarios without network dependencies or API costs.
- **Example application** serves as acceptance test, verifying that the
  library's capabilities work together in a realistic agent application
  against the live Anthropic API.

## Unit Test Criteria

### S6.1: Simple Conversation

**Verifies:** S2.1, S2.2, S2.3, S2.6
**Method:** Test with mocked API responses.
**Pass condition:** An Agent created with a system prompt can send a message,
stream the mocked response, and maintain conversation history across multiple
turns. Conversation state contains the correct message sequence after each turn.

### S6.2: Tool Registration and Dispatch

**Verifies:** S2.4, S2.5
**Method:** Test with mocked API responses containing tool-use requests.
**Pass condition:** Registered tools are included in API requests. When the
mocked API returns tool-use blocks, the Agent dispatches to the correct tool
implementations and appends results to conversation state. Multiple tool calls
in a single response execute in parallel.

### S6.3: Agent Loop Termination

**Verifies:** S2.2
**Method:** Test with mocked API responses that chain multiple tool-call turns
before a final response.
**Pass condition:** The Agent loops through tool-call/result turns and returns
when the mocked API produces a response with no tool-use requests. The final
response is returned to the caller.

### S6.4: Maximum Iteration Guard

**Verifies:** S2.2 (loop termination), S4.2 (max iterations reached)
**Method:** Test with mocked API responses that always request tool calls.
**Pass condition:** The Agent stops after the configured maximum iteration count
and returns an error to the caller. Conversation state is preserved up to the
last completed turn, so it ends with pending tool results (S2.6).

### S6.5: Unknown Tool Handling

**Verifies:** S2.5, S4.2 (unknown tool)
**Method:** Test with a mocked API response requesting a tool not in the registry.
**Pass condition:** The Agent sends an error tool result back to the LLM. The
agent loop continues (no crash, no propagation to the consumer).

### S6.6: Tool Error Handling

**Verifies:** S2.5, S4.2 (tool returns error)
**Method:** Test with a tool implementation that returns an error.
**Pass condition:** The error is converted to an error tool result sent back to
the LLM. The agent loop continues.

### S6.7: Tool Panic Recovery

**Verifies:** S2.5, S4.2 (tool panics)
**Method:** Test with a tool implementation that panics.
**Pass condition:** The Agent recovers the panic, converts it to an error tool
result, and continues the agent loop. Other concurrent tool calls are
unaffected.

### S6.47: Rich Tool Results

**Verifies:** S2.4, S2.5, S2.10, S2.15, S2.17, S2.21, S4.2 (tool returns content the
API would reject)
**Method:** Test with mocked API responses that request tools returning text, images,
documents and search results, with and without hooks.
**Pass condition:**
- The next request carries the blocks each tool returned, unchanged and in order. A
  result without content is valid.
- A `PostToolUse` hook receives every block. After `Continue` all blocks are sent;
  after `Modify` exactly the hook's blocks are sent. A result substituted at
  `PreToolUse` can also carry any type of block.
- An error result with other blocks than text is sent with its text and a note about
  the removed blocks.
- A block with no content type set, or search results mixed with other blocks, gives
  an error result with the reason, whether it came from a tool or a hook. Sibling
  results are unaffected and the agent loop continues.
- The conversation breakpoint is placed on the `tool_result` block. The stored
  conversation and the blocks the tool returned are not modified.
- A history with rich results is the same after a JSON round trip and is accepted by
  `new_agent_with_history`.
- The hybrid strategy's summary request contains the text of search results and
  plain-text documents, a placeholder for each image and PDF, and no image or PDF
  data.

### S6.48: Tools with Typed Input

**Verifies:** S2.4, S2.5, S4.2 (arguments don't fit)
**Method:** Unit tests of the constructor, and tests with mocked API responses that
request tools with typed input.
**Pass condition:**
- The request carries a schema with the struct's fields in order, their JSON names,
  types, descriptions and constraints, and the required fields. Nested structs are
  included. A struct without fields gives an object schema without properties.
- The function receives the decoded arguments. It can return a string, which gives a
  text result, or content blocks, which are passed on unchanged. An error it returns
  gives an error result.
- Arguments that can't be decoded give an error result that names the problem. The
  function is not called and the agent loop continues.
- Defining a tool fails with an error, not a panic, if the function is missing or the
  input type is not a struct, is recursive, contains a type JSON can't represent, or
  gives a schema that is not a plain object schema.
- The HITL flag can be set on the resulting tool definition.

### S6.40: Tool Call Not Run

**Verifies:** S2.2, S2.6
**Method:** Test with mocked API responses that contain `tool_use` blocks but
stop for a reason other than tool use or refusal (e.g., max_tokens). S6.45 covers
refusals.
**Pass condition:** The tool is not executed. The committed response has no
`tool_use` blocks and keeps its text and thinking blocks; a response that
contained only tool calls is committed as placeholder text. A following `run`
sends no unanswered `tool_use`, and `messages` is accepted by
`new_agent_with_history`. A warning is logged.

### S6.41: Run Result

**Verifies:** S2.2, S4.1 (response cut off or refused)
**Method:** Test with mocked API responses for each stop reason, an
unrecognized one, and a hook-substituted message with none. Include a run with
a tool-call turn before its final response, and runs that fail.
**Pass condition:** `run` returns no error for any final response. The result
carries the stop reason, the stop details of a refusal, and the text of the
final response only. It reports end_turn, stop_sequence and no stop reason as
complete, and all others as incomplete. A run that returns an error returns an
empty result. After an incomplete response, a following `run` succeeds.

### S6.42: Incomplete Sub-Agent Response

**Verifies:** S2.11, S4.3 (sub-agent response cut off, sub-agent refuses)
**Method:** Test one-shot and multi-turn sub-agents with mocked API responses
that stop at a token limit, refuse, or stop for an unrecognized reason.
**Pass condition:** At a token limit, the parent receives a successful tool
result with the partial text and a note that it was cut off. In the multi-turn
case it ends with the session handle, and a call with that handle resumes the
same instance. For the other reasons, the parent receives an error tool result
that names the stop reason, with the category and explanation of a refusal. In the
multi-turn case it ends with the session handle if the session holds a completed
turn. A refusal in the first turn of a new session therefore carries none, and the
session is discarded. After a refusal that follows a tool turn, a call with the
handle sends that turn without the refused response. The parent's agent loop
continues.

### S6.8: API Error Propagation

**Verifies:** S2.2, S2.7, S4.1 (API error)
**Method:** Test with mocked API returning non-transient errors.
**Pass condition:** The error is returned to the consumer. When the first call of
a run fails, conversation state does not include the message that prompted the
error, and prior conversation history is preserved. S6.43 covers later calls.

### S6.9: Transient Error Retry

**Verifies:** S2.7
**Method:** Test with mocked API returning transient errors followed by success
(or exhausting retries).
**Pass condition:** Transient errors are retried per the SDK's retry behavior.
If retries succeed, the conversation continues normally. If retries are exhausted,
the error propagates to the consumer per S6.8.

### S6.43: Failed Run Keeps Completed Turns

**Verifies:** S2.2, S2.6, S2.8, S2.10, S4.2 (run fails after a tool turn)
**Method:** Test with mocked API responses that request a tool, then fail the run
in each of these ways: maximum iterations, API error, cancellation, failed
proactive compaction (other than S6.46), hook abort, hook handler error, hook panic, and approval
callback panic. Repeat all except maximum iterations with the failure in the first
turn.
**Pass condition:**
- After a completed tool turn, `messages` ends with that turn's tool results, holds
  nothing from the turn in progress, and is accepted by `new_agent_with_history`.
- When the first turn fails, `messages` equals the history before the run. This
  includes a history that ended with pending tool results.
- A following `run` succeeds. Its request alternates roles, and the pending
  results and the new text are in one user message, results first.

### S6.44: Continuing a Run

**Verifies:** S2.22, S4.2 (maximum iterations reached, run fails after a tool turn)
**Method:** Test with mocked API responses, continuing after a failed run both on
the same Agent and on one created from its persisted history.
**Pass condition:**
- The first request carries the history unchanged, with no added message. The tools
  whose results are pending are not run again.
- The loop goes on through further tool turns to a final response, with a full
  iteration limit. The run result, events, hooks and last-run usage are as for
  `run`.
- If `continue` fails, history is kept as S6.43 describes, and a second `continue`
  can succeed.
- `can_continue` is true only when history ends with pending tool results. When it
  is false, including for an empty history, `continue` returns an identifiable
  error, makes no LLM call and leaves the conversation unchanged.

### S6.45: Refused Turn Is Not Kept

**Verifies:** S2.2, S2.6, S2.19, S4.1 (response refused), S4.2 (refusal after a
tool turn)
**Method:** Test with mocked API responses that refuse before any output, partway
through text, and after a tool call. Repeat with the refusal in the first turn and
after a completed tool turn, starting from an empty history, an answered one, and
one that ends with pending tool results.
**Pass condition:**
- `run` returns no error, and the result carries the refused response's text, stop
  reason and stop details. A tool call in the refused response is not run. A
  warning is logged.
- `messages` equals the history before the run plus any completed tool turns, with
  the user message only if there are any. It is accepted by
  `new_agent_with_history`.
- A following `run` sends that history and the new message, in alternating roles.
- The refused call counts toward usage, but not toward the conversation size that
  triggers proactive compaction.

### S6.10: Sub-Agent Composition

**Verifies:** S2.11, S4.3
**Method:** Test with a tool that creates and runs a sub-agent using mocked API
responses.
**Pass condition:** The sub-agent runs its own agent loop with its own
conversation state. Its result is returned as a tool result to the parent agent.
The parent's agent loop continues.

### S6.11: Sub-Agent Failure Isolation

**Verifies:** S2.11, S4.3 (sub-agent error, sub-agent panic)
**Method:** Test with sub-agents that return errors and sub-agents that panic.
**Pass condition:** Failures are converted to error tool results for the parent.
The parent's agent loop continues. Exception: a panic of the shared approval
gate is fatal to the parent run (S6.39).

### S6.12: Sub-Agent Nesting Rejection

**Verifies:** S2.11, S4.3 (nesting attempt), G6.3
**Method:** Test with a sub-agent that attempts to spawn another sub-agent.
**Pass condition:** The nested spawn is rejected with an error. The sub-agent
receives an error tool result and can continue its own loop.

### S6.33: Multi-Turn Sub-Agent

**Verifies:** S2.11, S4.3 (multi-turn sub-agent fails after completing work)
**Method:** Test a multi-turn sub-agent tool with mocked API responses. Invoke
it once without a session handle, then again with the returned handle. Repeat
with invocations that fail before and after completing a turn.
**Pass condition:** The first invocation mints a session handle and returns it
with the result. The second invocation resumes the same live instance with its
prior conversation history intact (the resumed run observes earlier turns). A
one-shot sub-agent, by contrast, starts fresh on every invocation.

For failed invocations:

- When the first invocation fails after a completed tool turn, its error result
  ends with the session handle. An invocation with that handle sends the
  completed turn and the new prompt, and does not run the tool again.
- When the first invocation fails in its first turn, the error carries no handle.
- When a later invocation fails in its first turn, the error carries the same
  handle, and the earlier turns are kept.
- When the shared approval callback panics, the error carries no handle, and a
  session created by that invocation is discarded.

### S6.34: Sub-Agent HITL Propagation

**Verifies:** S2.11, S2.8
**Method:** Test a sub-agent whose tool set includes a HITL-flagged tool, with
the parent configured with an approval callback and no callback set on the
sub-agent. Mock API responses drive the sub-agent to call the HITL tool.
**Pass condition:** The parent's approval callback is invoked for the
sub-agent's HITL tool call and can identify it as a sub-agent call. Denial
surfaces as an error tool result inside the sub-agent's loop.

### S6.39: Sub-Agent Shared-Gate Approval Panic Propagation

**Verifies:** S2.8, S2.11
**Method:** Test a sub-agent with a HITL-flagged tool under two
configurations, with mocked API responses driving the sub-agent to call the
HITL tool. (a) Shared gate: no callback on the sub-agent definition, the
parent's approval callback panics when invoked for the sub-agent's call.
(b) Local gate: the sub-agent definition carries its own approval callback,
which panics; the parent's callback is healthy.
**Pass condition:** (a) The parent's `run` returns an error that matches the
approval-panic error type; the parent's partial turn is rolled back
(conversation preserved up to the last completed turn); the sub-agent's
gated tool never executes. (b) The parent's run continues: the sub-agent
tool yields an error tool result containing the panic description, the
parent's loop proceeds to a final response, and the parent's conversation
retains the full turn (per S6.11 failure isolation).

### S6.35: Sub-Agent Stream Isolation and Forwarding

**Verifies:** S2.11, S2.3
**Method:** Test a sub-agent with streaming events under two configurations:
default (isolated) and forwarding enabled. For forwarding, run two sub-agents in
parallel against a shared event handler under the race detector.
**Pass condition:** By default the sub-agent's events do not reach the parent's
handler. With forwarding, they reach it tagged with the sub-agent's name and
nesting depth (depth 1), top-level events carry empty attribution, and parallel
forwarding never invokes the handler concurrently.

### S6.18: HITL Approval

**Verifies:** S2.8, S2.5
**Method:** Test with a HITL-flagged tool and an approval callback that
returns approve. Mock API returns a tool-use request for the HITL tool.
**Pass condition:** The approval callback is invoked with the correct tool
name and arguments. The tool executes normally after approval. The tool
result is sent back to the LLM.

### S6.19: HITL Denial

**Verifies:** S2.8, S2.5
**Method:** Test with a HITL-flagged tool and an approval callback that
returns deny. Mock API returns a tool-use request for the HITL tool.
**Pass condition:** The tool does not execute. An error tool result
indicating user denial is sent back to the LLM. The agent loop
continues — the LLM receives the denial and can respond.

### S6.20: HITL Mixed Parallel Tool Calls

**Verifies:** S2.8, S2.5
**Method:** Test with a mix of HITL and non-HITL tools. Mock API returns
a response requesting both in a single turn. Approval callback approves
the HITL tool.
**Pass condition:** The HITL callback is invoked before any tool executes.
After approval, both tools execute in parallel. Results for both are sent
back to the LLM.

### S6.21: HITL Missing Callback Validation

**Verifies:** S2.4, S2.8
**Method:** Attempt to register a HITL-flagged tool with no approval
callback on the Tool Registry.
**Pass condition:** Registration fails with an error indicating that
an approval callback is required when HITL-flagged tools are present.

### S6.22: HITL Callback Panic Propagation

**Verifies:** S2.8, S4.5
**Method:** Test with a HITL-flagged tool and an approval callback that
panics. Mock API returns a tool-use request for the HITL tool.
**Pass condition:** The Agent does not recover the panic. `run` returns an
error representing the panic. Conversation state is preserved up to the turn
before the callback invocation — the partial turn (LLM tool-use response, and the
user message if this is the run's first turn) is not retained. Log output
includes the panic details (per S2.13).

### S6.25: Extended Thinking

**Verifies:** S2.9
**Method:** Test with mocked API responses, exercising the multiple thinking
modes, the streaming surface, and multi-turn preservation.
**Pass condition:**
- An Agent configured with `thinking.type` set to `enabled`,
  `adaptive`, or `disabled` includes the configured value verbatim on each
  Completer request, with no library-side validation against the model.
  Configuring `thinking` with an unrecognized `type` is also passed through
  unchanged.
- When the application configures `thinking.type` as `enabled` or
  `adaptive` without specifying `display`, the request includes
  `display: "omitted"`. When the application sets `display: "summarized"`,
  that value is passed through. When the application sets
  `thinking.type: "disabled"`, the request omits `display` entirely.
- When the application does not configure `thinking`, the request omits the
  parameter.
- For a mocked streamed response containing a `thinking` content block, the
  event stream surfaces `thinking_delta` events (when the mock provides
  thinking text) and a `signature_delta` event before
  `content_block_stop`, in the order the mock emits them.
- After a turn whose mocked response contains both `thinking` and
  `tool_use` blocks, conversation state retains the thinking blocks
  (including their `signature` fields) within the assistant message, and
  the next Completer request — the one carrying the `tool_result` —
  includes those thinking blocks ahead of any later content, with
  signatures unchanged.
- For a turn whose response contains only `thinking` and `text` blocks, the
  thinking block is appended to conversation state with its signature
  unchanged.

### S6.26: Effort

**Verifies:** S2.16
**Method:** Test with mocked API responses.
**Pass condition:**
- An Agent configured with an `effort` value (e.g., `"low"`, `"medium"`,
  `"high"`, `"xhigh"`, `"max"`, or any other string) includes that value
  verbatim on each Completer request under `output_config.effort`, with no
  library-side validation against the model.
- An Agent with no `effort` configured omits the `output_config.effort`
  parameter from each Completer request.
- The presence or absence of a `thinking` configuration does not affect how
  `effort` is forwarded; effort and thinking are configured and propagated
  independently.

### S6.24: Conversation Resumption

**Verifies:** S2.15, S2.6 (round-trip contract)
**Method:** Test with mocked API responses, exercising successful resume,
round-trip through the read interface, and rejection of malformed histories.
**Pass condition:**
- An Agent constructed with a valid prior history (empty, or ending with an
  assistant message or pending tool results, and otherwise satisfying the five
  S2.15 invariants)
  initializes its conversation state to that history; a subsequent `run`
  extends from the supplied history and the API request includes the prior
  messages.
- An empty history is accepted and yields an Agent equivalent to one created
  via the basic constructor.
- Round-trip through the read interface: for an Agent A produced by any
  combination of `new_agent` and one or more `run` calls, constructing
  Agent B via `new_agent_with_history(c, r, cfg, messages(A))` succeeds and
  satisfies `messages(B) = messages(A)`. The round-trip is exercised against
  histories that include text-only assistant turns, tool-use turns, and pending
  tool results left by a failed run.
- Thinking-bearing turn round-trip: for a history whose assistant turn
  contains both `thinking` blocks (with non-empty `signature` fields) and
  `tool_use` blocks, construction succeeds, `messages` on the resulting
  Agent returns the supplied history with the thinking blocks intact and
  signatures unchanged, and the next Completer request — the one carrying
  the corresponding `tool_result` — includes those thinking blocks ahead of
  any later content with their signatures unchanged.
- An Agent constructed with each of the following malformed histories
  yields a constructor error identifying the violated rule, and no Agent
  is returned:
  (1) a history ending with a user message that contains text, alone or after
      `tool_result` blocks, and one ending with an empty user message;
  (2) a history beginning with an assistant message, and a history with two
      consecutive same-role messages;
  (3) a history containing an assistant `tool_use` block whose ID has no
      matching `tool_result` in the immediately following user message;
  (4) a history containing a `tool_result` block whose ID has no matching
      `tool_use` in the immediately preceding assistant message;
  (5) a history ending with an assistant message that contains one or
      more `tool_use` blocks.

### S6.36: Conversation Compaction

**Verifies:** S2.18, S2.21
**Method:** Test with mocked API responses and a configured compaction strategy.
**Pass condition:**
- With no strategy configured, history is never compacted: `messages` after a
  multi-turn run equals the full unaltered history.
- With a committing strategy configured and its trigger met, the committed
  history is replaced by the compacted form; `messages` on the resulting Agent
  satisfies the five S2.15 invariants and round-trips through
  `new_agent_with_history` (S2.6).
- Compaction cuts only on safe boundaries: no `tool_use` is separated from its
  `tool_result`.
- With pending tool results, each provided strategy compacts older turns and keeps
  the results and the message that requested them, for each trigger (S2.19) and
  for both `run` and `continue`. A custom strategy that replaces either one gets
  an error, and history is unchanged.
- Against a mock that rejects any thinking block whose preceding content changed
  since it was produced, runs succeed after a compaction with each provided
  strategy: later in the same run (including mid tool loop), in later runs, and
  after resuming from the persisted history. Thinking produced since the
  compaction is retained.
- When `thinking.type` is `enabled`, a retained tool-use turn keeps its
  `thinking` blocks and signatures verbatim (S2.9).
- The replaced prefix is delivered to the registered archival callback in the
  SDK-native representation before being discarded; with no callback registered,
  compaction still succeeds and the prefix is dropped.
- The hybrid strategy (S2.21) invokes the Completer to produce a summary message
  and is committed; the sliding-window strategy cuts on safe boundaries and makes
  no Completer call.

### S6.37: Compaction Triggers

**Verifies:** S2.19
**Method:** Test with mocked API responses, including a simulated context-window
overflow error.
**Pass condition:**
- Proactive: with a token threshold configured, compaction is applied before the
  LLM call once usage (S2.20) crosses the threshold, and not before.
- Reactive: when a call overflows and a strategy is configured, the library
  compacts and retries the call once, and the retried request reflects the
  compacted history. If it still overflows, or if no strategy is configured, the
  error is returned to the consumer and the offending message is not appended
  (S4.1).
- Manual: `compact` applies the configured strategy immediately as a committed
  compaction — the committed history is mutated and the replaced prefix is
  delivered to the archival callback even for a strategy that may run
  transiently (S2.18) — and is a no-op when none is configured.

### S6.46: Incomplete Summary

**Verifies:** S2.19, S2.21, S4.1 (no complete summary)
**Method:** Test the hybrid strategy with mocked summary responses that are refused
before and partway through output, cut off at max_tokens, stopped for an
unrecognized reason, or empty.
**Pass condition:** In every case history is unchanged, nothing is delivered to the
archival callback, and the summary call counts toward usage.
- Manual: `compact` returns an identifiable error that gives the reason.
- Proactive: the run succeeds with the full history and logs a warning. A later turn
  of the same run does not request a summary again; the next run does.
- Reactive: `run` returns the original overflow error.

### S6.38: Token Usage Reporting

**Verifies:** S2.20
**Method:** Test with mocked API responses carrying known usage fields.
**Pass condition:**
- After a run, the `usage` query returns the per-run and cumulative input,
  output, and cache (creation/read) token counts matching the mocked responses.
- Cumulative usage accumulates across successive runs in the same conversation.
- Reporting does not alter conversation state or behavior.

## Non-Functional Verification

### S6.13: Platform Agnosticism

**Verifies:** E3.3
**Method:** Inspection.
**Pass condition:** The library has no build tags, import paths, or runtime
checks specific to any OS, cloud platform, or deployment environment.

### S6.14: Minimal Dependencies

**Verifies:** E3.2
**Method:** Inspection of `go.mod`.
**Pass condition:** Direct dependencies are limited to the Go standard library,
the Anthropic Go SDK, the OpenTelemetry Trace API, and
`github.com/invopop/jsonschema` (E2.5). Any additional
dependency has explicit justification.

## Observability Verification

### S6.16: Trace Span Structure

**Verifies:** S2.12
**Method:** Test with an in-memory OTEL span exporter and mocked API
responses.
**Pass condition:** An agent run produces a span tree with the expected
structure: a root Agent.Run span with child spans for each LLM call and
tool dispatch. Tool dispatch spans have child spans for individual tool
executions. Sub-agent tool executions produce nested Agent.Run spans with
their own LLM call and tool spans as children. Spans carry expected
attributes (tool name, model, turn number). Failed operations record errors
on their spans.

### S6.17: Structured Log Output

**Verifies:** S2.13
**Method:** Test with a custom slog handler that captures log records, using
mocked API responses.
**Pass condition:** An agent run emits structured log entries at expected
lifecycle points (run started, LLM call, tool dispatched, run completed).
Log entries include expected contextual attributes (agent identifier, tool
name, turn number). Error events are logged at Error level. Debug-level
entries include operational detail. When tracing is active, log entries
include trace and span ID attributes.

## Acceptance Test (Example Applications)

### S6.15: Tool-Use Example Application

**Verifies:** All Must-priority requirements (S5), E6.1 (application controls
execution flow).
**Method:** Demonstration — an example application runs against the live
Anthropic API.
**Pass condition:** The example application can hold a multi-turn conversation
with tool use, demonstrating that the library's core capabilities work together
in a realistic setting. The application controls the interaction loop — obtaining
user input, calling the Agent, and displaying responses. The application
configures an OTEL SDK exporter and slog handler, demonstrating that traces
and structured logs are emitted during agent execution.

### S6.23: HITL Example Application

**Verifies:** S2.8, and integration of S2.4 (registration with HITL flag) and
S2.5 (dispatch with approval gate).
**Method:** Demonstration — a separate example application exercising
tool-level human approval runs against the live Anthropic API.
**Pass condition:** Within a single session, the example exercises both an
approval path (the approval callback returns approve, the tool executes, and
its result is returned to the LLM) and a denial path (the callback returns
deny, a denial error is returned to the LLM, and the agent loop continues to
a final response). The application surfaces each approval request to a human
with the tool name and arguments, and conveys the human's decision to the
callback. The application configures a slog handler so that approval-gate
decisions (including the "tool denied" record on the denial path) are
observable in structured logs. Trace observability is exercised by the
library's own instrumentation (S2.12) and verified by S6.16; the example does
not need to wire up an OTEL exporter, which would drown the interactive chat
loop in span output.

### S6.27: PreLLMCall Hook Decisions

**Verifies:** S2.10, S4.6 (message rewriting, synthetic assistant response)
**Method:** Test with mocked API responses and a `PreLLMCallHook` handler,
exercising each decision variant.
**Pass condition:**
- With a handler returning `Continue`, the Completer receives the original
  message list and call parameters unchanged.
- With a handler returning `Modify` carrying a rewritten message list or
  call parameters, the Completer receives the rewritten payload.
- With a handler returning `Substitute` carrying a synthetic assistant
  message, the Completer is not invoked. The synthetic message is appended
  to conversation state and processed by the agent loop as if it were
  the LLM's response, including any tool-use blocks it contains.
- With a handler returning `Abort` carrying a reason, `run` returns that
  reason wrapped to identify it as a hook-requested abort. Conversation
  state is preserved up to the last completed turn — the partial turn that
  invoked the hook is not retained.

### S6.28: PreToolUse Hook and HITL Ordering

**Verifies:** S2.10, S2.8, S4.6 (argument rewriting, cached result
substitution, HITL ordering at PreToolUse)
**Method:** Test with mocked API responses requesting tool calls, a
`PreToolUseHook` handler, and (for the ordering case) a HITL-flagged
tool with an approval callback.
**Pass condition:**
- With a handler returning `Continue` for a non-HITL tool, the tool
  executes with the original arguments.
- With a handler returning `Modify` carrying rewritten arguments, the
  tool executes with the modified arguments.
- With a handler returning `Substitute` carrying a synthetic tool result,
  the tool implementation is not invoked. The synthetic result is sent
  back to the LLM and carries `Synthesized: true` when observed at
  `PostToolUse` and in tracing/logging.
- With a handler returning `Abort` carrying a reason, `run` returns that
  reason wrapped to identify it as a hook-requested abort. Conversation
  state is preserved up to the last completed turn.
- For a HITL-flagged tool with both a `PreToolUseHook` and an approval
  callback registered: the hook fires first. The approval callback is
  invoked only when the hook returns `Continue` or `Modify`. `Substitute`
  and `Abort` short-circuit before the approval callback runs.

### S6.29: PostToolUse Hook and Synthesized Flag Propagation

**Verifies:** S2.10, S4.6 (result redaction, Synthesized stickiness)
**Method:** Test with mocked API responses requesting tool calls and a
`PostToolUseHook` handler, exercising decision variants and observing
the `Synthesized` flag across `PreToolUse → PostToolUse`.
**Pass condition:**
- With a handler returning `Continue`, the original tool result is sent
  back to the LLM unchanged.
- With a handler returning `Modify` carrying a rewritten result, the
  modified result is sent back to the LLM.
- With a handler returning `Abort` carrying a reason, `run` returns that
  reason wrapped to identify it as a hook-requested abort. Conversation
  state is preserved up to the last completed turn.
- When `PreToolUse` returned `Substitute`, `PostToolUse` is invoked with
  `Synthesized: true` on the result. A subsequent `Modify` at
  `PostToolUse` preserves `Synthesized: true` on the rewritten result.

### S6.30: Hook Handler Panic Propagation

**Verifies:** S2.10, S4.6 (hook handler panic)
**Method:** Test with mocked API responses and a handler at each hook
point (`PreLLMCall`, `PreToolUse`, `PostToolUse`) that panics.
**Pass condition:** The Agent does not recover the panic. `run` returns
an error wrapped to identify it as a hook handler panic, distinguishable
(via `errors.As` against the wrapper type) from a hook-requested abort
(S6.27/S6.28/S6.29) and from a hook handler failure (S6.31). Conversation
state is preserved up to the turn before the hook invocation — the
partial turn in which the hook fired is not retained. Log output includes
the panic details (per S2.13).

### S6.31: Hook Handler Error Return

**Verifies:** S2.10, S4.6 (hook handler failure)
**Method:** Test with mocked API responses and a handler at each hook
point (`PreLLMCall`, `PreToolUse`, `PostToolUse`) that returns a non-nil
error alongside its decision.
**Pass condition:** The Agent discards the returned decision and `run`
returns the error wrapped to identify it as a hook handler failure,
distinguishable (via `errors.As` against the wrapper type) from a
hook-requested abort (S6.27/S6.28/S6.29) and from a hook handler panic
(S6.30). Conversation state is preserved up to the last completed turn —
the partial turn that invoked the hook is not retained.

### S6.32: Prompt Caching

**Verifies:** S2.17
**Method:** Test with mocked API responses, inspecting the
CompletionRequest passed to the Completer and the resulting spans and
log entries.
**Pass condition:**
- With prompt caching enabled (the default), the CompletionRequest sent
  to the Completer carries a cache control breakpoint on the last system
  text block and on the last tool definition. When only a system prompt
  is present (no tools), only the system block carries a breakpoint.
  When only tools are present (no system prompt), only the last tool
  carries a breakpoint. When neither is present, no breakpoints are
  placed.
- When the messages array contains two or more messages, a cache control
  breakpoint is placed on the last content block of the second-to-last
  message. When the messages array contains fewer than two messages, no
  conversation breakpoint is placed.
- In a multi-turn tool-use run, the conversation breakpoint advances
  with each turn — always on the second-to-last message of the growing
  conversation.
- The conversation breakpoint does not mutate the stored conversation
  state. Reading the Agent's conversation after a run does not expose
  cache control markers on any message content block.
- With prompt caching disabled via the configuration flag, no cache
  control breakpoints are placed on any content block (system, tools,
  or conversation).
- Regardless of the configuration flag, the `agent.llm_call` span
  carries `agent.cache_creation_input_tokens` and
  `agent.cache_read_input_tokens` as int64 attributes reflecting the
  values from the mocked API response's usage.
- Regardless of the configuration flag, the per-call structured log
  entry includes `cache_creation_input_tokens` and
  `cache_read_input_tokens` as attributes reflecting the values from the
  mocked API response's usage.

## Verification Coverage

| Requirement | Verified by |
|-------------|-------------|
| S2.1 | S6.1, S6.15 |
| S2.2 | S6.1, S6.3, S6.4, S6.8, S6.15, S6.40, S6.41, S6.43 |
| S2.3 | S6.1, S6.15, S6.35 |
| S2.4 | S6.2, S6.21, S6.15, S6.23, S6.47, S6.48 |
| S2.5 | S6.2, S6.5, S6.6, S6.7, S6.18, S6.19, S6.20, S6.15, S6.23, S6.47, S6.48 |
| S2.6 | S6.1, S6.15, S6.24 (round-trip rule), S6.40, S6.43 |
| S2.7 | S6.8, S6.9 |
| S2.8 | S6.18, S6.19, S6.20, S6.21, S6.22, S6.23, S6.28, S6.34, S6.39, S6.43 |
| S2.9 | S6.25 |
| S2.10 | S6.27, S6.28, S6.29, S6.30, S6.31, S6.43, S6.47 |
| S2.11 | S6.10, S6.11, S6.12, S6.33, S6.34, S6.35, S6.39, S6.42 |
| S2.12 | S6.16, S6.14 |
| S2.13 | S6.17 |
| S2.15 | S6.24, S6.47 |
| S2.16 | S6.26 |
| S2.17 | S6.32, S6.47 |
| S2.22 | S6.44 |
