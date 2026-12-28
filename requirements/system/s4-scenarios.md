# S4: Detailed Usage Scenarios

## S4.1: Simple Conversation with Error Recovery

**Elaborates:** G5.1
**Preconditions:** Agent created with a Completer and system prompt. No tools
registered.
**Actor:** Library consumer (G7.2)

**Main flow:**

1. The consumer sends a user message to the Agent (S2.2).
2. The Agent sends the message and conversation history to the LLM via the
   Completer (S1.2).
3. The Completer streams the response back (S2.3).
4. The Agent appends the user message and assistant response to Conversation
   State (S1.4) and returns the response to the consumer.
5. The consumer sends follow-up messages; conversation history grows across
   turns.

**Alternate flows:**

- **Context window exceeded:** The conversation history plus the new message
  exceeds the model's context window and the API returns an error. If a
  compaction strategy is configured (S2.18, S2.19), the Agent compacts the
  history and retries the call once; if the request still overflows, or if no
  strategy is configured, the Agent returns the error to the consumer without
  appending the new message to history. The consumer can then apply its own
  conversation management strategy (clear, compaction) and retry.
- **No complete summary:** The history crosses the configured threshold, but the
  model refuses to summarize it or is cut off. The Agent logs a warning and sends
  the full history (S2.19). If that overflows, the flow above applies.
- **Response cut off or refused:** The model stops before finishing its answer
  (e.g., it reaches max tokens, or refuses). `run` succeeds, and its result
  reports that the response is incomplete and why (S2.2). The consumer decides
  what to do, such as marking the text as cut off or asking the model to
  continue. After a refusal, conversation history is as it was before the run, so
  the consumer can send a rephrased or different message.

**Error cases:**

- **API error on any turn:** The Completer receives a non-transient error from
  the Anthropic API (e.g., invalid request, authentication failure). The Agent
  returns the error to the consumer. No tools are registered here, so no turn was
  completed: conversation history is as it was before the run, without the message
  that prompted the error (S2.2). For an error after tool use, see S4.2.
- **Transient API error:** The Completer receives a transient error (rate limit,
  timeout, server error). Retry behavior per S2.7 applies. If retries are
  exhausted, the error propagates to the consumer as above.

## S4.2: Tool Execution — Errors, Panics, and Loop Limits

**Elaborates:** G5.2
**Preconditions:** Agent created with one or more tools registered (S2.4).
**Actor:** Library consumer (G7.2)

**Main flow:**

1. The consumer sends a user message describing a task.
2. The Agent enters the agent loop (S2.2). The LLM requests one or more
   tool calls.
3. The Agent dispatches all tool calls in parallel via the Tool Registry (S2.5).
4. Tool results are appended to conversation state and sent to the LLM in the
   next turn.
5. The loop repeats until the LLM produces a final response with no tool-use
   requests.

**Alternate flows:**

- **Unknown tool name:** The LLM requests a tool that is not in the registry.
  The Agent sends an error tool result back to the LLM describing the unknown
  tool. The agent loop continues — the LLM can adjust.
- **Maximum iterations reached:** The agent loop hits the configured
  maximum iteration count. The Agent stops the loop and returns an error to
  the consumer. Conversation state is preserved up to the last completed turn.
  The consumer can call `continue` to let the model go on from the pending tool
  results (S2.22).
- **Resuming with a new message:** After a failed run, the consumer calls `run`
  with a new message instead (e.g., "stop there and summarize"). The model
  receives the pending tool results followed by that message (S2.6).
- **Refusal after a tool turn:** The model refuses after tools have run. `run`
  succeeds and its result reports the refusal. The completed tool turns stay in
  conversation state and the refused response does not (S2.2). The consumer can
  call `run` with a new message. If the model keeps refusing, the consumer can
  create an Agent from the history it had before the run (S2.15).

**Error cases:**

- **Run fails after a tool turn:** An API error or cancellation ends the run after
  one or more completed turns. Those turns are kept (S2.2). The consumer calls
  `continue`, or persists the history and does so in a later process (S2.15). The
  completed tools are not run again.
- **Tool returns an error:** The tool implementation returns a Go error. The
  Agent converts it to an error tool result and sends it back to the LLM. The
  agent loop continues.
- **Arguments don't fit a tool with typed input:** The LLM sends text for a number, for
  example. The tool's function is not called. The Agent sends an error tool result
  that names the problem (S2.5), so the LLM can correct the call.
- **Tool returns content the API would reject:** The tool mixes search results with
  other blocks, for example. The Agent sends an error tool result with the reason
  instead (S2.5). The agent loop continues.
- **Tool panics:** The Agent recovers the panic via `recover()`, converts it
  to an error tool result, and sends it back to the LLM. The agent loop
  continues. The panic does not propagate to the consumer or affect other
  concurrent tool calls.
- **Multiple tool failures in one turn:** Each tool call is independent. Failures
  (errors or panics) in individual tools produce individual error results. The
  LLM receives a mix of successful and error results and decides how to proceed.

## S4.3: Sub-Agent Failure Isolation

**Elaborates:** G5.4
**Preconditions:** Parent agent created with a tool that spawns a sub-agent
(S2.11).
**Actor:** Library consumer (G7.2)

**Main flow:**

1. The parent agent's agent loop calls a tool that creates and runs a
   sub-agent.
2. The sub-agent runs its own agent loop to completion.
3. The sub-agent's result is returned as a tool result to the parent.
4. The parent continues its workflow.

**Alternate flows:**

- **Parallel sub-agents:** The LLM requests multiple tool calls in one turn,
  some of which spawn sub-agents. All run in parallel. Each sub-agent has its
  own conversation state and response stream (S2.11).
- **Multi-turn sub-agent:** The sub-agent is configured for multi-turn
  operation. The first invocation returns a session handle with its result; the
  parent steers the sub-agent by calling the tool again with that handle, which
  resumes the same live instance with its history intact (S2.11).
- **Sub-agent response cut off:** The sub-agent reaches a token limit. The
  parent receives the partial text with a note that it was cut off, and, for a
  multi-turn sub-agent, the session handle it needs to ask for the rest (S2.11).
- **Forwarded sub-agent stream:** A sub-agent is configured to forward its
  events to the parent's stream; the application renders them tagged with the
  sub-agent's name and depth, distinct from top-level output (S2.11, S2.3).

**Error cases:**

- **Sub-agent returns an error:** The sub-agent's run fails (API error, max
  iterations, etc.). The error is converted to an error tool result for the
  parent agent. The parent's agent loop continues — the parent can
  react to the failure.
- **Multi-turn sub-agent fails after completing work:** The sub-agent's run
  fails after a completed tool turn, possibly in its first invocation. The error
  tool result ends with the session handle. The parent calls the tool again with
  that handle and a new prompt, and the sub-agent goes on from its completed
  turns instead of repeating them (S2.11).
- **Sub-agent refuses:** The sub-agent's run succeeds, but its response is a
  refusal. The parent receives an error tool result that says so. For a multi-turn
  sub-agent with completed turns, it ends with the session handle (S2.11).
- **Sub-agent tool panics:** The parent agent recovers the panic (same as
  S4.2), converts it to an error tool result, and continues.
- **Sub-agent attempts to nest:** A sub-agent's tool attempts to spawn another
  sub-agent. This is rejected per the one-level nesting limit (S2.11, G6.3).
  The tool receives an error result.

## S4.4: Extended Thinking — Transparent Reasoning

**Elaborates:** G5.3
**Preconditions:** Agent created with extended thinking enabled (S2.9).
**Actor:** Library consumer (G7.2)

**Main flow:**

1. The consumer sends a message requiring complex reasoning.
2. The Agent includes the extended thinking configuration in the API request.
3. The LLM produces thinking blocks followed by its visible response.
4. The Agent streams the visible response to the consumer. Thinking blocks are
   handled transparently by the library.

**Alternate flows:**

- **Thinking with tool use:** The LLM reasons in a thinking block, then
  requests tool calls. The agent loop proceeds normally (S4.2). Thinking
  blocks may appear before any turn's tool-call requests.

## S4.5: Tool Approval — Approval, Denial, and Mixed Turns

**Elaborates:** G5.6
**Preconditions:** Agent created with one or more HITL-flagged tools registered
(S2.4) and an approval callback registered on the Tool Registry (S2.8).
**Actor:** Library consumer (G7.2)

**Main flow:**

1. The consumer sends a user message describing a task.
2. The Agent enters the agent loop (S2.2). The LLM responds with a tool-use
   request for a HITL-flagged tool.
3. The Tool Registry invokes the approval callback with the tool name and
   arguments. The callback returns approve.
4. The tool executes normally (S2.5). Its result is appended to conversation
   state and sent to the LLM in the next turn.
5. The loop continues until the LLM produces a final response.

**Alternate flows:**

- **Denial:** The approval callback returns deny. The Tool Registry produces
  an error tool result indicating user denial; the tool does not execute. The
  LLM receives the denial and can adapt (try another approach, ask for
  clarification, or produce a final response). The agent loop continues.
- **Mixed HITL and non-HITL tools in one turn:** The LLM requests multiple
  tool calls in a single response, some flagged for approval and some not.
  The Tool Registry invokes each HITL callback serially, in the order the
  tool calls appear in the LLM response. After all approval decisions are
  made, approved tools and non-HITL tools execute in parallel. Denied tools
  receive error results without executing.
- **All HITL tools in a turn denied:** The LLM receives only denial results
  and either adapts in the next turn or produces a final response without
  further tool calls.

**Error cases:**

- **Approval callback panics:** The Agent does not recover the panic. The
  panic propagates as a fatal error from `run`. Conversation state is
  preserved up to the last completed turn — the partial turn that invoked
  the callback is not retained. Rationale: a broken approval gate is a
  safety issue, not a recoverable tool-execution issue.
- **Missing approval callback:** A setup-time error, not a runtime case.
  Registering a HITL-flagged tool without an approval callback on the Tool
  Registry fails at registration (S2.4, S6.21).

## S4.6: Deterministic Hooks — Modification, Substitution, and Abort

**Elaborates:** G5.8
**Preconditions:** Agent created with one or more hook handlers registered
(S2.10). An approval callback (S2.8) may also be registered.
**Actor:** Library consumer (G7.2)

**Main flow:**

1. The consumer sends a user message describing a task.
2. The Agent enters the agent loop (S2.2). Before each LLM call, the
   registered `PreLLMCall` hook fires synchronously and returns `Continue`;
   the LLM call proceeds with the original payload.
3. The LLM requests a tool call. The registered `PreToolUse` hook fires
   synchronously and returns `Continue`. If the tool is HITL-flagged, the
   approval callback runs next, the human approves, and the tool executes
   (S2.5).
4. After the tool executes, the registered `PostToolUse` hook fires
   synchronously and returns `Continue`. The tool result is appended to
   conversation state and sent to the LLM in the next turn.
5. The loop continues until the LLM produces a final response.

**Alternate flows:**

- **Argument rewriting:** A `PreToolUse` hook returns `Modify` with rewritten
  arguments (e.g., normalizing a path, injecting a tenant ID). The tool
  executes with the modified arguments. If the tool is HITL-flagged, the
  approval callback runs after the hook and sees the modified arguments.
- **Cached result substitution:** A `PreToolUse` hook returns `Substitute`
  with a cached tool result. The tool implementation is not invoked. The
  synthetic result propagates through `PostToolUse` with `Synthesized: true`,
  is appended to conversation state, and is sent to the LLM. The HITL
  approval callback is not invoked for substituted calls.
- **Result redaction:** A `PostToolUse` hook returns `Modify` with a redacted
  result (e.g., scrubbing secrets before the LLM sees them). The hook sees all
  content blocks, including images and documents. The redacted
  result is sent to the LLM. If `PreToolUse` had returned `Substitute`, the
  `Synthesized: true` flag survives the redaction.
- **Message rewriting:** A `PreLLMCall` hook returns `Modify` with a
  rewritten message list (e.g., summarizing prior turns, redacting earlier
  inputs). The Completer receives the rewritten payload.
- **Synthetic assistant response:** A `PreLLMCall` hook returns `Substitute`
  with a synthetic assistant message (e.g., a canned response for a known-bad
  input). The Completer is not invoked. The synthetic message is processed by
  the loop as if it were the LLM's response, including any tool-use blocks it
  contains.

**Error cases:**

- **Hook-requested abort:** A hook returns `Abort` carrying a reason (e.g.,
  policy violation). `run` returns the reason wrapped to identify it as a
  hook-requested abort. Conversation state is preserved up to the last
  completed turn.
- **Hook handler failure:** A hook returns a non-nil error alongside its
  decision (e.g., dependency unreachable). `run` discards the decision and
  returns the error wrapped to identify it as a hook handler failure.
  Conversation state is preserved up to the last completed turn.
- **Hook handler panic:** A hook panics. The Agent does not recover. `run`
  returns the panic wrapped to identify it as a hook handler panic.
  Conversation state is preserved up to the last completed turn. Rationale
  matches S2.8: a broken loop-level handler is a safety issue, not a
  recoverable one.
- **HITL ordering at PreToolUse:** When both a `PreToolUseHook` and an
  approval callback are registered, the hook fires first. A `Substitute` or
  `Abort` decision short-circuits before the approval callback runs (S2.8 is
  not consulted).
