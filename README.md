# go-agents

[![CI](https://github.com/rfbigelow/go-agents/actions/workflows/ci.yml/badge.svg)](https://github.com/rfbigelow/go-agents/actions/workflows/ci.yml)

A lightweight Go library for building LLM-based agents with the Anthropic API.

## Overview

go-agents provides reusable infrastructure for agentic workflows so you can
focus on domain-specific behavior rather than plumbing. The library manages the
agent loop (LLM calls, tool dispatch, streaming) and conversation state,
instrumented with OpenTelemetry tracing and structured logging.

Core components:

- **Agent** -- drives the agent loop, coordinates tool execution and
  conversation history
- **Completer** -- stateless adapter bridging to the Anthropic Go SDK
- **Tool Registry** -- manages tool definitions and dispatch
- **Conversation State** -- maintains message history across turns

## Why This Exists

go-agents is both a working library and a deliberate exercise in applying
requirements engineering rigor to agent development. The code is intended
to be useful on its own terms, but the project is also an experiment in
whether a disciplined, PEGS-structured requirements process produces
better design decisions than jumping straight to implementation — a
question that feels especially sharp for LLM-based systems, where the
problem space is fluid and conventions are still forming.

Readers interested in the methodology rather than the API should start
with [requirements/README.md](requirements/README.md), which documents
the PEGS structure used here and links to the four requirements books.

## Quick Start

```go
package main

import (
	"context"
	"fmt"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/rfbigelow/go-agents/agent"
)

func main() {
	client := anthropic.NewClient() // reads ANTHROPIC_API_KEY from env
	completer := agent.NewAnthropicCompleter(client)
	registry := agent.NewToolRegistry()

	a := agent.NewAgent(completer, registry, agent.Config{
		System:    "You are a helpful assistant.",
		Model:     anthropic.ModelClaudeSonnet5_6,
		MaxTokens: 1024,
	})

	result, err := a.Run(context.Background(), "Hello!", func(e agent.Event) {
		if e.Type == agent.EventTextDelta {
			fmt.Print(e.Text)
		}
	})
	if err != nil {
		panic(err)
	}
	fmt.Println()
	if !result.Complete() {
		fmt.Printf("Incomplete response: %s\n", result.StopReason)
	}
}
```

`Run` returns an error only when it doesn't reach a final response, such as
after an API error. A response that was cut off (`max_tokens`) or refused
(`refusal`) is not an error, so check `Complete()` before treating the text as
a finished answer. The result also has the final response's `Text`, its
`StopReason`, and, for a refusal, `StopDetails`.

A refused response is not added to the conversation, because the model would
probably refuse later messages too. If no tools ran first, your message is not
kept either, and you can call `Run` with a rephrased one.

If `Run` fails after tools have run, their results stay in the conversation. Call
`Continue` to let the model go on from them, or `Run` to add a new message:

```go
if err != nil && a.CanContinue() {
	result, err = a.Continue(ctx, handler)
}
```

This also works for a conversation that you saved and reloaded with
`NewAgentWithHistory`.

If the model refuses after tools have run, `Continue` sends the refused request
again, which usually ends the same way. Call `Run` with a new message instead.

## Installation

```
go get github.com/rfbigelow/go-agents
```

Requires Go 1.26+ and an Anthropic API key.

## Running the Examples

```
export ANTHROPIC_API_KEY=sk-ant-...
go run ./examples/chat/       # basic streaming chat (+ extended thinking)
go run ./examples/tool-use/   # tool use: current time + calculator
go run ./examples/hitl/       # tool use with human approval gate
go run ./examples/sub-agent/  # parent agent delegating to sub-agents
```

## Project Status

Pre-1.0. All planned library capabilities are implemented; a larger example
application is still to come.

| Capability | What you get | Example |
|---|---|---|
| Streaming conversation | Streamed completions with managed message history | [`chat`](examples/chat/) |
| Tool use | Tool registration and parallel dispatch; input schemas derived from Go structs with `NewTool`, or written by hand; results can hold text, images, documents and search results | [`tool-use`](examples/tool-use/) |
| Human approval | Approve or deny individual tool calls | [`hitl`](examples/hitl/) |
| Extended thinking | Adaptive and enabled modes, plus effort control | [`chat`](examples/chat/) |
| Loop hooks | Custom logic at `PreLLMCall`, `PreToolUse`, and `PostToolUse` | – |
| Sub-agents | One-shot or multi-turn agents run as tools, with stream forwarding and approval propagation | [`sub-agent`](examples/sub-agent/) |
| Prompt caching | Automatic cache breakpoints; on by default | – |
| Resumption | Rebuild an agent from saved history with `NewAgentWithHistory` | – |
| Context compaction | Opt-in summarization or sliding window; manual, token-threshold, or overflow triggers | – |
| Observability | OpenTelemetry traces and `slog` logs throughout | – |

See the [milestone schedule](requirements/project/p3-schedule.md) for
development history and the [requirements](requirements/README.md) for the full
spec.

## Dependencies

- [Anthropic Go SDK](https://github.com/anthropics/anthropic-sdk-go/v2)
- [OpenTelemetry Trace API](https://pkg.go.dev/go.opentelemetry.io/otel/trace)
- [invopop/jsonschema](https://github.com/invopop/jsonschema) (already required by the Anthropic SDK)
- Go standard library (slog, context)

## Contributing

This is a personal project and isn't open to outside contributions at this
time. The development workflow — protected `main`, PR-based, gated by CI
(`make setup lint test build`) — is documented in
[CONTRIBUTING.md](CONTRIBUTING.md) for reference.

## License

MIT
