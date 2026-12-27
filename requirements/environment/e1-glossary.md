# E1: Glossary

## Terms

### Agent

A software system in which an LLM autonomously drives a multi-step workflow,
making decisions about which actions to take based on context and intermediate
results. Distinguished from a simple LLM chat interaction by its ability to
use tools and pursue goals across multiple turns.

### Harness

The reusable runtime infrastructure that manages an agent's execution: the
agent loop, tool dispatch, error handling, and interaction with the
LLM API. The harness is what this library provides; agent-specific behavior
is layered on top of it.

### Tool

A function or capability made available to the agent (via the LLM's tool-use
protocol) that allows it to take actions beyond generating text — e.g.,
reading files, making API calls, or executing commands.

### Tool Definition

The library's description of a tool as registered in the Tool Registry:
the name used by the LLM to invoke it, a description, an input schema
conforming to the Anthropic tool-use protocol (using the SDK's native
schema type per E2.2), an optional HITL flag, and the execution function.
Distinguished from a Tool Call (the LLM's invocation) and a Tool Result
(the dispatched response).

### Tool Call

A request from the LLM to invoke a tool, as delivered by the Anthropic
tool-use protocol (E2.1). Carries the tool name and the arguments as
produced by the model. The Tool Registry dispatches tool calls to the
registered implementation.

### Tool Result

The response to a Tool Call, fed back to the LLM in the subsequent
conversation turn. A successful result carries the tool's output as content
blocks: text, images, documents or search results. An error result carries an
error indication in text (from an execution failure, a recovered panic, an
unknown tool name, a HITL denial, or invalid result content) so the LLM can
adapt.

### Agentic Spectrum

The range of agent sophistication, from simple single-turn LLM completions
(no tools, no loops) through tool-using agents to fully autonomous multi-step
workflows with human-in-the-loop control. The library is designed to support
applications at any point on this spectrum.

### Completer

The Agent's abstraction for LLM communication. The Completer is created from
an Anthropic client provided by the consuming application and acts as a
stateless Adapter: it receives a complete request (messages, tools, model
configuration), bridges to the SDK, and returns a streaming completion.

### Compaction

The process of summarizing or truncating conversation history to keep the
context within the LLM's token limits while preserving essential information.
An opt-in capability of the Conversation State component: when the consuming
application configures a compaction strategy, the library compacts the history
while preserving message-ordering and tool-use protocol conventions, and emits
the replaced portion for the application to archive. Disabled by default; with
no strategy configured the full history is retained.

### Compaction Strategy

A rule for how conversation history is compacted — for example, summarizing an
older prefix into a single message, or dropping the oldest turns (a sliding
window). A strategy may be library-provided or supplied by the consuming
application. A strategy that relies on the LLM (summarization) is
non-deterministic and is applied once and committed to the history; a cheap,
deterministic strategy may instead be applied only to the outgoing request,
leaving the stored history intact.

### Compaction Configuration

The settings that control conversation compaction for an Agent: an optional
compaction strategy, optional trigger settings (such as a token threshold), and
an optional archival callback that receives the replaced portion of history
before it is dropped. When empty — the default — compaction does not run and the
full history is retained.

### Context Window

The maximum number of tokens an LLM can process in a single request, including
both the conversation history and the new response. When the conversation
history exceeds the context window, the API returns an error and the consuming
application must apply a strategy such as compaction or truncation to continue.

### Token Usage

The count of tokens consumed by a request to the LLM, as reported by the vendor
API: input tokens, output tokens, and cache-related tokens (those written to and
read from the prompt cache). Used to reason about cost and to decide when
conversation history should be compacted.

### Agent Loop

The inner runtime cycle within a single Agent run: send the conversation to
the LLM, receive a response, check if the response contains tool-use
requests, dispatch tools, append results, and repeat until the LLM produces
a final (non-tool-use) response. The agent loop is driven by the Agent
and executes within a single call to `run` or `continue`. Distinguished from the
conversation loop, which is the outer cycle driven by the user.

### Conversation Loop

The outer cycle of a multi-turn conversation: the user sends a message, the
Agent runs (executing the agent loop) and produces a response, the user
sends the next message, and so on. The conversation loop is driven by the
consuming application, not by the library. Each iteration of the
conversation loop corresponds to one call to `run`, unless that run fails and
the application continues it.

### Conversation State

The library component that owns the message history for an agent
session. Stores user messages, assistant responses, and tool results, and
enforces correct message ordering and protocol conventions. The consuming
application can control resource-significant aspects such as history bounds
and compaction strategy, and may persist conversation history externally
to resume a session in a later process. Persistence itself is the
application's responsibility.

### Pending Tool Results

Tool results at the end of the conversation history that the model has not yet
responded to, left when a run fails or is refused after its tools ran. The Messages API gives
them the user role, although they come from the application rather than the person
using it.

### Extended Thinking

An Anthropic Messages API feature that allows the model to perform
chain-of-thought reasoning in dedicated thinking content blocks before
producing its visible response. Configured per request via the `thinking`
parameter, which selects a mode (`enabled` with an explicit `budget_tokens`,
`adaptive` letting the model decide, or `disabled`) and optionally a
`display` setting (`summarized` or `omitted`) controlling whether the
thinking text is returned. The encrypted full thinking is always returned
in a `signature` field regardless of `display`. See Adaptive Thinking,
Thinking Signature, and Effort for related concepts.

### Adaptive Thinking

The `thinking.type: "adaptive"` mode of Extended Thinking, in which Claude
dynamically determines whether and how much to think for each request rather
than the application setting a fixed token budget. Adaptive thinking
automatically enables Interleaved Thinking on supported models without a
beta header. The depth of thinking under adaptive mode is influenced by the
Effort parameter. Available on Claude Opus 4.6 and later and Claude
Sonnet 4.6; on Claude Opus 4.7 it is the only supported thinking mode.

### Interleaved Thinking

The ability for the model to emit thinking blocks between tool calls within
a single assistant turn, rather than only before the first text or tool_use
block. Automatic when Adaptive Thinking is in use on supported models;
otherwise gated by an Anthropic beta header (e.g.,
`interleaved-thinking-2025-05-14`) configured on the Anthropic client by the
consuming application.

### Preserved Thinking

A property of Claude models from Claude Fable 5.1 onward: each thinking block's
signature also records the system prompt, tools and messages that preceded it.
The API checks that record when the block is sent back, and can reject the
request if the preceding content has changed. Conversation Compaction is such a
change (S2.18).

### Thinking Signature

An opaque, encrypted representation of the model's full thinking content,
returned on each thinking block in the `signature` field. The library treats
signatures as opaque and preserves them verbatim when round-tripping
thinking blocks across turns. Sending thinking blocks back to the API with
their signatures intact is required during tool-use loops (the assistant
turn that produced a `tool_use` block must include any preceding thinking
blocks when its `tool_result` is delivered) and recommended in other
multi-turn scenarios.

### SDK-Native Message Representation

The form in which a message is represented by the Anthropic Go SDK (E2.2):
a typed value whose structure mirrors the Anthropic Messages API's
request/response shape, including content blocks for text, tool use, tool
result, and thinking (with their `signature` fields). The library uses this
representation as the type returned by the Agent's conversation read
operation and as the input format accepted by the resumption constructor,
so applications can persist conversations and round-trip them through the
library without any library-defined wrapper format.

### Effort

The Anthropic Messages API `output_config.effort` parameter, which guides
the model's overall token allocation for a response — affecting text
length, the number and verbosity of tool calls, and (when Extended Thinking
is on) the depth of reasoning. Accepts values such as `low`, `medium`,
`high` (the API default), `xhigh`, and `max`, with availability varying by
model. Effort is independent of Extended Thinking; it can be set with
thinking enabled, adaptive, or disabled.

### Human-in-the-Loop (HITL)

A capability where individual tools are flagged as requiring human approval
before execution. When the LLM requests a call to a HITL-flagged tool, the
Tool Registry invokes an approval callback provided by the consuming
application. The callback receives the tool call details and returns a
binary approve/deny decision. On denial, an error result is sent back to
the LLM so it can adapt. The approval callback blocks the agent loop
inline — `run` does not return mid-loop for HITL decisions.

### Approval Callback

The function registered with the Tool Registry that decides whether a
HITL-flagged Tool Call may proceed. Receives the tool name and arguments
and returns a binary approve/deny decision. Blocks the agent loop
inline until the decision is made. See Human-in-the-Loop (HITL).

### Hook

A typed handler registered with an Agent that interposes on a specific
point in the agent loop, allowing deterministic (non-LLM) logic to
influence loop behavior. Each hook point has its own typed handler
interface and its own typed decision return. At most one handler may be
registered per hook point. Hooks fire synchronously and block the loop
until they return; observation surfaces (streaming, tracing, structured
logging) are separate and do not mutate the loop. Distinguished from an
Approval Callback (which addresses a human) — a Hook addresses
in-process deterministic logic.

### Hook Decision

The typed value a Hook handler returns to tell the Agent how to proceed
at that hook point. The legal moves are `Continue` (proceed with the
original payload), `Modify` (proceed with a rewritten payload),
`Substitute` (skip the underlying operation and use the supplied
synthetic result), and `Abort` (terminate the run, carrying a
reason value the loop returns wrapped as a hook-requested abort). Each hook point's decision type is a sealed interface
enumerating only the moves legal at that point — for example, the
PostToolUse decision type does not offer `Substitute`, since the tool
has already executed.

### Memory Tool

A tool that gives an agent access to persistent knowledge across conversations —
e.g., facts learned in prior sessions, user preferences, or accumulated context.
Not currently in scope; identified as a future capability that would enable
agent reuse across conversations.

### Prompt Caching

The Anthropic API's ability to cache and reuse the processed prefix of a
request across API calls, reducing input token costs and latency for
subsequent calls that share the same prefix (system prompt, tool
definitions, and earlier conversation turns). The API reports cache usage
through token metrics in the response: cache_creation_input_tokens (tokens
used to populate the cache) and cache_read_input_tokens (tokens served
from cache instead of reprocessed).

### Cache Control Breakpoint

A marker placed on a content block (system text block, tool definition) in
an Anthropic API request that tells the API to cache all content up to and
including that block.

### Progressive Capability

A design approach where an Agent starts with minimal functionality (simple
completion) and capabilities are layered on incrementally (tool use, HITL,
extended thinking, deterministic logic) rather than requiring all-or-nothing
configuration.

### Sub-Agent

An agent that is started by another agent as part of its workflow. A sub-agent
is a full agent loop in its own right — with its own conversation state and
potentially its own tools — but is initiated and managed by a parent agent.
Sub-agent composition is a form of tool use from the parent's perspective, but
represents an independent agentic workflow.

### Tool Registry

The library component that manages the set of tools available to an
agent. The consuming application registers tool definitions and implementations
with the registry; the Agent uses it to provide tool definitions to the LLM and
to dispatch tool-use requests to the correct implementation.

### Tool Dispatch

The mechanism by which the harness routes a tool-use request from the LLM
to the appropriate tool implementation, executes it, and returns the result
to the conversation.

### Transient Error

An API error that is temporary and may succeed on retry — specifically rate
limit responses, network timeouts, and server errors. Distinguished from
non-transient errors (authentication failures, invalid requests) which
indicate a problem that retrying will not resolve.

### Vendor API

The HTTP API provided by an LLM provider (e.g., Anthropic, OpenAI) through
which the agent sends prompts and receives completions. Each vendor has its
own protocol, authentication, and tool-use conventions.

### OpenTelemetry (OTEL)

An open standard for distributed tracing, metrics, and logging. The library
uses the OTEL Trace API to create spans that represent units of work. The
OTEL API is a lightweight dependency that is a no-op when no SDK is
configured, allowing the consuming application to control whether and how
traces are collected.

### Span

A named, timed unit of work within a trace. Spans form parent-child trees
that represent the causal structure of an operation. In this library, spans
represent operations such as an agent run, an LLM call, or a tool execution.

### Structured Logging

Logging where each log entry consists of a message plus typed key-value
attributes, rather than a formatted string. The Go standard library provides
this via the `log/slog` package. Structured logs are machine-parseable and
integrate naturally with observability platforms.

### Trace

A tree of spans representing the complete path of an operation through the
system. A single agent run produces a trace with spans for the overall run,
each LLM call, and each tool execution.

<!-- ELICITATION GUIDANCE: During requirements gathering, watch for:
     - Terms that different stakeholders use differently
     - Terms that seem obvious but have subtle domain-specific meaning
     - Abbreviations and acronyms
     - Terms borrowed from other domains that might confuse
     Add new terms as they arise in any requirements discussion. -->
