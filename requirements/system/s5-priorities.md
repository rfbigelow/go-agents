# S5: Priorities

## Priority Levels

| Priority | Meaning |
|----------|---------|
| **Must** | System is not viable without this. Required for first release. |
| **Should** | Important and expected, but system is usable without it. |
| **Could** | Desirable if time and resources permit. |
| **Won't (deferred)** | Explicitly deferred. May be addressed in a future iteration. |

## Requirements by Priority

### Must

These form the core library — an agent that can hold conversations, use tools,
handle errors, and provide observability.

- **S2.1** — Agent creation and configuration
- **S2.2** — Agent loop execution
- **S2.3** — Streaming responses
- **S2.4** — Tool registration
- **S2.5** — Tool dispatch and execution
- **S2.6** — Conversation state management
- **S2.7** — Transient error handling
- **S2.14** — Completer (LLM communication abstraction)
- **S2.12** — Distributed tracing
- **S2.13** — Structured logging

### Should

Progressive capabilities that make the library significantly more useful but
are not required for a viable first release.

- **S2.8** — Human-in-the-loop
- **S2.9** — Extended thinking
- **S2.10** — Deterministic logic
- **S2.11** — Sub-agent composition
- **S2.15** — Conversation resumption
- **S2.16** — Effort
- **S2.17** — Prompt caching
- **S2.18** — Conversation compaction
- **S2.19** — Compaction triggers
- **S2.20** — Token usage reporting
- **S2.21** — Library-provided compaction strategies
- **S2.22** — Continuing a run

### Could

No requirements currently at this level.

### Deferred

- **Memory tool** — Persistent knowledge across conversations (G5.5). Explicitly
  out of initial scope per G6.4. Deferred until core capabilities are stable and
  a real use case drives the design.

## Ordering Constraints

- S2.2 (agent loop) depends on S2.1 (agent creation), S2.6
  (conversation state), and S2.3 (streaming).
- S2.5 (tool dispatch) depends on S2.4 (tool registration).
- S2.2 depends on S2.5 for tool-using agents, but a no-tool agent can run
  without it.
- S2.8 (HITL), S2.9 (extended thinking), and S2.10 (deterministic logic) each
  depend on S2.2 and are independent of each other for implementation order.
  When both S2.8 and S2.10 apply to the same tool call, the deterministic hook
  fires before the HITL approval gate (see S2.10).
- S2.11 (sub-agent composition) depends on S2.2 and S2.5 (a sub-agent is
  invoked as a tool).
- S2.15 (conversation resumption) depends on S2.1 (agent creation) and S2.6
  (conversation state).
- S2.22 (continuing a run) depends on S2.2 (agent loop), S2.6 (conversation
  state) and S2.15 (conversation resumption).
- S2.16 (effort) depends on S2.1 (agent creation) and S2.14 (Completer); it
  is independent of S2.9 (extended thinking) and applies whether or not
  thinking is configured.
- S2.17 (prompt caching) depends on S2.2 (agent loop) and S2.14 (Completer);
  it surfaces cache metrics through S2.12 (tracing) and S2.13 (logging).
- S2.18 (conversation compaction) depends on S2.6 (conversation state) and
  S2.15 (resumption — the archived prefix is re-injected through the resumption
  round-trip); it interacts with S2.17 (a committed compaction invalidates the
  cached prefix for one request). S2.15 should be implemented before S2.18.
- S2.19 (compaction triggers) depends on S2.18 and S2.20 (proactive threshold)
  and on S4.1 / the agent loop (reactive overflow).
- S2.20 (token usage reporting) depends on S2.14 (Completer) and relates to
  S2.12 (tracing) and S2.13 (logging), which already capture usage.
- S2.21 (library-provided compaction strategies) depends on S2.18; the hybrid
  summarization strategy additionally depends on S2.14 (Completer).
- S2.12 (tracing) and S2.13 (logging) are cross-cutting: they apply to
  S2.2 (agent loop), S2.5 (tool dispatch), and S2.11 (sub-agent
  composition). Instrumentation for each component is added when that
  component is implemented.
