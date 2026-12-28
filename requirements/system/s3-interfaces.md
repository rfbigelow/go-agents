# S3: Interfaces

Since go-agents is a library (not a standalone application), its interfaces
are Go API surfaces consumed by application code.

## Library API

### S3.1: Agent API

**Type:** Go package API
**Consumers:** Agent application developers (G7.2).
**Key operations:** Create an Agent, configure capabilities, register tools,
run a conversation, receive streamed responses, learn how each run ended
(S2.2), continue after a failed run (S2.22), read the conversation history in
the SDK-native message representation (for persistence and resumption per S2.6,
S2.15), configure conversation compaction (S2.18), and read token usage (S2.20).
**Key characteristics:** Idiomatic Go (context propagation, error returns,
interfaces). Progressive disclosure — simple use cases require minimal
configuration.

### S3.2: Tool Interface

**Type:** Go interface / struct
**Consumers:** Agent application developers (G7.2) implementing custom tools.
**Key operations:** Define a tool (name, description, input schema, optional
HITL flag), implement execution logic.
**Key characteristics:** The tool definition's input schema uses the Anthropic
Go SDK's native schema type (E2.2); the library does not interpose its own
schema representation. A constructor for tools with typed input (S2.4) derives that
schema from a Go struct, with the same field tags as the SDK's own tool helper. Its
function receives the decoded struct and returns either a string or content blocks.
Otherwise, the execution function receives a `context.Context`
(for cancellation and OTEL span propagation per S2.12) and the raw tool-call
arguments as `json.RawMessage` — the tool author decodes into whatever Go
type and validator they prefer, keeping the library schema-agnostic at
dispatch time. The function returns a list of content blocks in the SDK's native
type and an error; a helper builds the list for a plain text result. Another
reads a result's text blocks, but not the text of search results or documents, so
a hook that redacts results (S2.10) must check every block. A non-nil
error surfaces to the LLM as an error tool result (S2.5), with sibling tool
calls in the same turn continuing unaffected. Simple contract — tool authors
should not need to understand library internals.

### S3.3: Completer API

**Type:** Go package API
**Consumers:** Agent component (S1.1).
**Key operations:** Create a Completer from an Anthropic client. Accept a
completion request and return a streaming response.
**Key characteristics:** Stateless Adapter — bridges between the Agent and
the Anthropic Go SDK (E2.2). The consuming application creates and owns the
Anthropic client; the Completer wraps it.

### S3.5: Sub-Agent API

**Type:** Go package API
**Consumers:** Agent application developers (G7.2) composing agents from
sub-agents (S2.11).
**Key operations:** Define a sub-agent declaratively (name, description, system
prompt, tool subset, model, max iterations, one-shot vs. multi-turn, optional
dedicated stream observer) and compile it into a Tool the parent registers like
any other (S3.2). For full control, hand-author a sub-agent Tool using the
exported building blocks instead.
**Key characteristics:** The declarative definition mirrors the Tool contract
(S3.2): the produced Tool's input schema accepts the sub-agent prompt (plus an
optional session handle for multi-turn sub-agents), and its result is the
sub-agent's final message, or a report that it is incomplete (S2.11). For
multi-turn sub-agents the session-handle format, for results and errors, is
documented in the generated tool description, so the parent model can parse and
resupply it (consistent with tool-use output-format guidance). The library
propagates the parent's event stream and approval callback to the sub-agent
through `context.Context` (consistent with OTEL span propagation per S2.12), so
the Tool execution signature is unchanged and the parent's HITL gate and
streaming reach the sub-agent without extra wiring (S2.8, S2.3). The escape
hatch exposes the propagated stream, approval callback, and nesting depth, plus
a stream-forwarding helper, so an application can build a sub-agent Tool by hand
while still inheriting these. Progressive disclosure: the common case is one
declarative call; full control is available without it.

### S3.6: Compaction Strategy Interface

**Type:** Go interface
**Consumers:** Agent application developers (G7.2) configuring or customizing
conversation compaction (S2.18, S2.21).
**Key operations:** Given the current conversation history, produce a compacted
history — a replacement for a prefix — cut at a boundary that preserves the
protocol invariants; report whether the strategy's output is committed to the
history or may be applied transiently to the outgoing request (S2.18).
**Key characteristics:** Operates on the SDK-native message representation (E2.2),
consistent with the conversation read/resume round-trip (S2.6, S2.15). The
library provides ready-made implementations (S2.21 — hybrid summarization and
sliding-window truncation); applications can implement the interface directly for
custom behavior. A summarizing strategy receives the Agent's Completer (S2.14) to
generate the summary. The strategy must preserve the five resumption invariants
(S2.15) and the committed-state invariant (S2.6), and must not replace pending
tool results or the message that requested them (S2.18). It need not handle thinking
blocks: the library removes those the compaction makes stale (S2.18). It can report
that it got no complete summary with an error the library identifies (S2.19,
S2.21).

## External System Interface

### S3.4: Anthropic Messages API (via SDK)

**Type:** HTTP API (accessed through E2.2)
**Direction:** Bidirectional (request/response, streaming).
**Format:** JSON, as defined by the Anthropic API specification.
