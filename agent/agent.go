package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"go.opentelemetry.io/otel/attribute"
)

// defaultMaxIterations caps the agent loop when Config.MaxIterations is
// zero (the Go zero value). A small finite cap keeps misconfigured demos
// from looping forever while remaining generous enough for typical tool
// workflows.
const defaultMaxIterations = 16

// Agent manages the agent loop, coordinating LLM communication via the
// Completer, tool dispatch via the ToolRegistry, and conversation history
// via ConversationState.
type Agent struct {
	completer    Completer
	registry     *ToolRegistry
	config       Config
	conversation ConversationState
	hooks        HookBundle
	compaction   CompactionConfig
	usage        TokenUsage
	// lastCallInputTokens is the input-side token count (input + cache
	// creation + cache read) of the most recent main-loop LLM call. It
	// approximates the current conversation size for the proactive
	// compaction trigger (S2.19) and deliberately excludes a summarizing
	// strategy's own call, whose input is the prefix being summarized,
	// not the conversation.
	lastCallInputTokens int64
	// requestView identifies the view of the conversation carried by the
	// current run's most recent request; see setRequestView. It is empty
	// between runs.
	requestView string
	log         *slog.Logger
}

// NewAgent creates an Agent with the given Completer, ToolRegistry, and Config.
func NewAgent(completer Completer, registry *ToolRegistry, config Config) *Agent {
	return &Agent{
		completer: completer,
		registry:  registry,
		config:    config,
		log:       config.logger(),
	}
}

// Conversation returns the current conversation state. A turn is added
// once it is complete, so between runs the result can always be passed to
// NewAgentWithHistory (S2.6). After a failed or refused run it can end with
// tool results that the model has not responded to; see [Agent.CanContinue].
func (a *Agent) Conversation() []anthropic.MessageParam {
	return a.conversation.Messages()
}

// SetHooks replaces the Agent's hook bundle in full (S2.10). Hooks may
// be set or replaced at any time, including between Run calls; the
// agent loop reads the current bundle at each hook point. An empty
// bundle (HookBundle{}) disables all hooks.
func (a *Agent) SetHooks(b HookBundle) {
	a.hooks = b
}

// Hooks returns the Agent's current hook bundle (S2.10).
func (a *Agent) Hooks() HookBundle {
	return a.hooks
}

// Usage returns the conversation's token usage (S2.20): cumulative
// totals plus the most recent Run's usage. Reporting is read-only and
// imposes no behavior by itself.
func (a *Agent) Usage() TokenUsage {
	return a.usage
}

// addCallUsage accumulates one API response's usage into the Agent's
// cumulative totals and, when lastRun is true, into the last-run
// component (S2.20). Summarizing-compaction calls made outside a Run
// (manual Compact, S2.19) count toward Cumulative only, so LastRun
// keeps its meaning of "usage attributable to the most recent run".
func (a *Agent) addCallUsage(u anthropic.Usage, lastRun bool) {
	a.usage.Cumulative.add(u)
	if lastRun {
		a.usage.LastRun.add(u)
	}
}

// EventHandler is a callback invoked for each streaming event during a Run.
type EventHandler func(Event)

// Run executes the agent loop for a single user message. The handler
// callback is invoked for each streaming event. Run blocks until the
// agent loop completes or an error occurs.
//
// Run succeeds whenever the model gives a final response, even one that
// was cut off or refused; use [RunResult.Complete] to tell. An error means
// that no final response was reached, and the result is then empty (S2.2).
//
// A failed Run keeps the turns it completed and nothing of the turn in
// progress. If it completed any, the conversation ends with tool results
// that the model has not responded to. Call [Agent.Continue] to go on from
// them, or Run to add a new message after them.
//
// A refused Run keeps the same as a failed one, because the model would
// probably refuse again if the declined turn were still in the conversation.
// The refused response is only in the result. If the first turn is refused,
// the message is not kept either. After a completed tool turn, the message
// and the tool results stay, so the next request may be refused too; rephrase
// with Run, or build a new Agent from an earlier Conversation.
func (a *Agent) Run(ctx context.Context, message string, handler EventHandler) (RunResult, error) {
	return a.run(ctx, func(msgs []anthropic.MessageParam) []anthropic.MessageParam {
		return withUserText(msgs, message)
	}, handler)
}

// CanContinue reports whether the conversation ends with tool results that
// the model has not responded to (S2.6), as it can after a failed or
// refused run, or when such a conversation was resumed with NewAgentWithHistory.
func (a *Agent) CanContinue() bool {
	return endsWithPendingToolResults(a.conversation.messages)
}

// Continue lets the model respond to pending tool results without a new
// user message (S2.22), to pick up the work of a failed run. It returns
// ErrNothingToContinue, and does nothing, unless CanContinue reports true.
// If the model refused after a tool turn, Continue sends the refused request
// again, which usually ends the same way.
//
// Continue is otherwise the same as Run, and starts with a full iteration
// limit. The tools whose results are pending are not run again.
func (a *Agent) Continue(ctx context.Context, handler EventHandler) (RunResult, error) {
	if !a.CanContinue() {
		return RunResult{}, ErrNothingToContinue
	}
	return a.run(ctx, func(msgs []anthropic.MessageParam) []anthropic.MessageParam {
		return msgs
	}, handler)
}

// run executes the agent loop for Run and Continue. addInput returns the
// messages it is given with the run's input added.
//
// The conversation changes only when a turn completes: the input and the
// response are committed together with the results of any tool calls. A
// failure or refusal at any point therefore leaves the completed turns and
// needs no cleanup (S2.2).
func (a *Agent) run(ctx context.Context, addInput func([]anthropic.MessageParam) []anthropic.MessageParam, handler EventHandler) (RunResult, error) {
	ctx, span := startSpan(ctx, "agent.run",
		attribute.String("agent.model", string(a.config.Model)),
	)

	// Propagate a sub-agent runtime so tools dispatched during this run can
	// inherit this agent's stream sink and approval gate and learn their
	// nesting depth (S2.11). The incoming depth, if any, was set by the
	// sub-agent tool that launched this agent as a child; the top-level run
	// sees no incoming runtime and starts at depth 0.
	depth := 0
	if prev, ok := subAgentRuntimeFrom(ctx); ok {
		depth = prev.depth
	}
	// Serialize the handler exposed to sub-agent tools so parallel sub-agents
	// forwarding to this shared stream never invoke it concurrently (S2.3).
	// The agent's own streaming during complete() does not overlap tool
	// dispatch, so it continues to call handler directly.
	var streamMu sync.Mutex
	serialized := handler
	if handler != nil {
		serialized = func(e Event) {
			streamMu.Lock()
			defer streamMu.Unlock()
			handler(e)
		}
	}
	ctx = withSubAgentRuntime(ctx, subAgentRuntime{
		parentHandler: serialized,
		approval:      a.registry.approval,
		depth:         depth,
	})

	var runErr error
	var turns int
	defer func() {
		span.SetAttributes(attribute.Int("agent.turn_count", turns))
		endSpan(span, runErr)
	}()

	a.log.InfoContext(ctx, "run started",
		logArgs(ctx, "model", string(a.config.Model))...,
	)

	// fail ends the run with err. Nothing of the turn in progress has been
	// committed, so there is nothing to undo.
	fail := func(turn int, err error) (RunResult, error) {
		runErr = err
		a.log.ErrorContext(ctx, "run failed",
			logArgs(ctx, "turn", turn, "error", err.Error())...,
		)
		return RunResult{}, fmt.Errorf("agent run: %w", err)
	}

	// Only messages from before the run are ever compacted (S2.19).
	startLen := a.conversation.Len()
	// noSummary is set when proactive compaction got no summary of those
	// messages. They don't change during the run, so it isn't tried again.
	noSummary := false

	// commitTurn adds a completed turn to the conversation, along with the
	// run's input if this is its first.
	commitTurn := func(turn int, msgs ...anthropic.MessageParam) {
		if turn == 0 {
			a.conversation.Replace(addInput(a.conversation.Messages()))
		}
		for _, m := range msgs {
			a.conversation.Append(m)
		}
	}

	// Each Run replaces the last-run usage component (S2.20). Cumulative
	// totals persist across runs and are never reset.
	a.usage.LastRun = UsageTotals{}

	// Leave committed history whose thinking blocks are valid when it is
	// sent in full, as a later run or a resumed Agent will do (S2.18).
	defer a.setRequestView("")

	maxIter := a.config.MaxIterations
	if maxIter <= 0 {
		maxIter = defaultMaxIterations
	}

	for turn := 0; turn < maxIter; turn++ {
		turns = turn + 1
		if err := ctx.Err(); err != nil {
			return fail(turn, err)
		}

		// Proactive compaction trigger (S2.19): evaluated before each
		// LLM call, firing once the most recent call's input-side
		// tokens have crossed the configured threshold. Only the
		// pre-run committed prefix (startLen) is ever compacted, so
		// the in-flight run's appends stay intact.
		var reqMessages []anthropic.MessageParam
		th := a.compaction.proactiveThreshold()
		compact := a.compaction.enabled() && !noSummary && startLen > 0 && th > 0 && a.lastCallInputTokens >= th
		if compact {
			var compErr error
			reqMessages, _, compErr = a.applyStrategyForRequest(ctx, &startLen)
			if errors.Is(compErr, ErrNoSummary) {
				// The full history may still fit, so go on with it. If
				// it doesn't, the reactive trigger is the fallback.
				a.log.WarnContext(ctx, "proactive compaction skipped",
					logArgs(ctx, "turn", turn, "error", compErr.Error())...,
				)
				noSummary, compact = true, false
			} else if compErr != nil {
				return fail(turn, compErr)
			}
		}
		if !compact {
			a.setRequestView("")
			reqMessages = a.conversation.Messages()
		}
		if turn == 0 {
			reqMessages = addInput(reqMessages)
		}

		req := a.buildRequestFrom(reqMessages)

		// PreLLMCall gate (S2.10) — fires BEFORE the agent.llm_call span so
		// a Substitute decision doesn't create a misleading span for a call
		// that never went out.
		preDecision, preErr := a.invokePreLLMCall(ctx, PreLLMCallEvent{Request: req, Turn: turn})
		if preErr != nil {
			return fail(turn, preErr)
		}

		var response anthropic.Message
		var err error
		apiCall := true
		switch d := preDecision.(type) {
		case PreLLMCallContinue:
			response, err = a.complete(ctx, req, handler, turn)
		case PreLLMCallModify:
			a.logHookAction(ctx, hookPointPreLLMCall, "modify", "turn", turn)
			response, err = a.complete(ctx, d.Request, handler, turn)
		case PreLLMCallSubstitute:
			a.logHookAction(ctx, hookPointPreLLMCall, "substitute", "turn", turn)
			response = d.Message
			apiCall = false
		case PreLLMCallAbort:
			return fail(turn, &HookAbortError{Hook: hookPointPreLLMCall, Reason: d.Reason})
		default:
			// Defensive — unknown decision type from a future or buggy hook.
			// Treat as Continue and log.
			a.log.WarnContext(ctx, "unknown PreLLMCall decision; treating as Continue",
				logArgs(ctx, "decision_type", fmt.Sprintf("%T", preDecision), "turn", turn)...,
			)
			response, err = a.complete(ctx, req, handler, turn)
		}
		// Reactive compaction trigger (S2.19): when the call failed
		// because the request exceeded the model's context window and
		// a strategy is configured, compact and retry the call once.
		// If the retry still overflows — or compaction itself fails —
		// the original error surfaces below (S4.1).
		if err != nil && isContextOverflow(err) && a.compaction.enabled() && startLen > 0 {
			a.log.InfoContext(ctx, "context overflow; applying reactive compaction",
				logArgs(ctx, "turn", turn)...,
			)
			retryMessages, applied, compErr := a.applyStrategyForRequest(ctx, &startLen)
			switch {
			case compErr != nil:
				a.log.ErrorContext(ctx, "reactive compaction failed",
					logArgs(ctx, "turn", turn, "error", compErr.Error())...,
				)
			case applied:
				if turn == 0 {
					retryMessages = addInput(retryMessages)
				}
				response, err = a.complete(ctx, a.buildRequestFrom(retryMessages), handler, turn)
			}
		}
		if err != nil {
			return fail(turn, err)
		}
		if apiCall {
			// Accumulate this call's reported usage (S2.20). A hook-
			// substituted message never reached the API and reports none.
			a.addCallUsage(response.Usage, true)
			// A refused turn is not kept, so its size says nothing about
			// the conversation.
			if response.StopReason != anthropic.StopReasonRefusal {
				a.lastCallInputTokens = response.Usage.InputTokens +
					response.Usage.CacheCreationInputTokens +
					response.Usage.CacheReadInputTokens
			}
		}

		if response.StopReason != anthropic.StopReasonToolUse {
			if response.StopReason == anthropic.StopReasonRefusal {
				// Later requests would probably be refused too if they
				// carried this turn, so don't commit it (S2.2).
				a.log.WarnContext(ctx, "refused turn not kept",
					logArgs(ctx,
						"category", string(response.StopDetails.Category),
						"turn", turn,
					)...,
				)
			} else {
				// The run ends here, so any tool calls in the response
				// (e.g. one cut off by max_tokens) will never be answered.
				// Commit the response without them (S2.6).
				msg, removed := withoutToolUse(response.ToParam())
				if removed > 0 {
					a.log.WarnContext(ctx, "removed tool calls that were not run",
						logArgs(ctx,
							"stop_reason", string(response.StopReason),
							"tool_count", removed,
							"turn", turn,
						)...,
					)
				}
				commitTurn(turn, msg)
			}
			a.log.InfoContext(ctx, "run completed",
				logArgs(ctx,
					"stop_reason", string(response.StopReason),
					"turn_count", turns,
					"input_tokens", response.Usage.InputTokens,
					"output_tokens", response.Usage.OutputTokens,
					"cache_creation_input_tokens", response.Usage.CacheCreationInputTokens,
					"cache_read_input_tokens", response.Usage.CacheReadInputTokens,
				)...,
			)
			return newRunResult(response), nil
		}

		calls := extractToolCalls(response)
		if len(calls) == 0 {
			// Defensive: stop_reason=tool_use without tool_use blocks.
			// Treat as final.
			commitTurn(turn, response.ToParam())
			return newRunResult(response), nil
		}

		results, _, batchErr := a.executeToolBatch(ctx, calls, turn)
		if batchErr != nil {
			return fail(turn, batchErr)
		}
		blocks := make([]anthropic.ContentBlockParamUnion, len(results))
		for i, r := range results {
			blocks[i] = r.block()
		}
		commitTurn(turn, response.ToParam(), anthropic.NewUserMessage(blocks...))
	}

	runErr = ErrMaxIterations
	a.log.ErrorContext(ctx, "run failed",
		logArgs(ctx, "turn_count", turns, "error", runErr.Error())...,
	)
	return RunResult{}, fmt.Errorf("agent run: %w", ErrMaxIterations)
}

// extractToolCalls scans the accumulated assistant message for tool_use
// content blocks and returns their decoded form. Reads the union fields
// directly so test-constructed messages (which lack JSON.raw) work too.
func extractToolCalls(msg anthropic.Message) []ToolCall {
	var calls []ToolCall
	for _, block := range msg.Content {
		if block.Type != "tool_use" {
			continue
		}
		calls = append(calls, ToolCall{
			ID:    block.ID,
			Name:  block.Name,
			Input: block.Input,
		})
	}
	return calls
}

// buildRequestFrom constructs a CompletionRequest from the Agent's
// config and the given messages — usually the committed conversation,
// or a transiently-compacted view of it (S2.18).
func (a *Agent) buildRequestFrom(messages []anthropic.MessageParam) CompletionRequest {
	req := CompletionRequest{
		Messages:  messages,
		Model:     a.config.Model,
		MaxTokens: a.config.MaxTokens,
	}

	if a.config.System != "" {
		req.System = []anthropic.TextBlockParam{
			{Text: a.config.System},
		}
	}

	if tools := a.registry.Tools(); len(tools) > 0 {
		req.Tools = tools
	}

	if a.config.Thinking != nil {
		req.Thinking = a.config.Thinking
	}

	if a.config.Effort != nil {
		req.Effort = a.config.Effort
	}

	if !a.config.DisablePromptCaching {
		cc := anthropic.NewCacheControlEphemeralParam()
		if len(req.System) > 0 {
			req.System[len(req.System)-1].CacheControl = cc
		}
		if len(req.Tools) > 0 {
			*req.Tools[len(req.Tools)-1].GetCacheControl() = cc
		}
		if len(req.Messages) >= 2 {
			idx := len(req.Messages) - 2
			msg := req.Messages[idx]
			if content := messageContent(msg); len(content) > 0 {
				n := len(content)
				newContent := make([]anthropic.ContentBlockParamUnion, n)
				copy(newContent, content)
				setCacheControlOnContentBlock(&newContent[n-1], cc)
				req.Messages[idx] = withContent(msg, newContent)
			}
		}
	}

	return req
}

// setCacheControlOnContentBlock clones the set variant's struct and sets
// CacheControl on the clone, so the original (shared with conversation
// state) is not mutated.
func setCacheControlOnContentBlock(b *anthropic.ContentBlockParamUnion, cc anthropic.CacheControlEphemeralParam) {
	switch {
	case b.OfText != nil:
		c := *b.OfText
		c.CacheControl = cc
		b.OfText = &c
	case b.OfToolUse != nil:
		c := *b.OfToolUse
		c.CacheControl = cc
		b.OfToolUse = &c
	case b.OfToolResult != nil:
		c := *b.OfToolResult
		c.CacheControl = cc
		b.OfToolResult = &c
	}
}

// complete calls the Completer and streams events to the handler.
// Returns the accumulated Message on success.
func (a *Agent) complete(ctx context.Context, req CompletionRequest, handler EventHandler, turn int) (anthropic.Message, error) {
	ctx, span := startSpan(ctx, "agent.llm_call",
		attribute.String("agent.model", string(req.Model)),
		attribute.Int("agent.message_count", len(req.Messages)),
		attribute.Int("agent.turn", turn),
	)
	var callErr error
	defer func() { endSpan(span, callErr) }()

	a.log.DebugContext(ctx, "llm call started",
		logArgs(ctx, "message_count", len(req.Messages), "turn", turn)...,
	)

	stream, err := a.completer.Complete(ctx, req)
	if err != nil {
		callErr = err
		return anthropic.Message{}, fmt.Errorf("completing: %w", err)
	}
	defer stream.Close()

	for stream.Next() {
		if handler != nil {
			handler(stream.Event())
		}
	}

	if err := stream.Err(); err != nil {
		callErr = err
		return anthropic.Message{}, fmt.Errorf("streaming: %w", err)
	}

	msg := stream.Message()

	if handler != nil {
		handler(Event{Type: EventDone})
	}

	span.SetAttributes(
		attribute.Int64("agent.cache_creation_input_tokens", msg.Usage.CacheCreationInputTokens),
		attribute.Int64("agent.cache_read_input_tokens", msg.Usage.CacheReadInputTokens),
	)

	a.log.DebugContext(ctx, "llm call completed",
		logArgs(ctx,
			"stop_reason", string(msg.StopReason),
			"output_tokens", msg.Usage.OutputTokens,
			"cache_creation_input_tokens", msg.Usage.CacheCreationInputTokens,
			"cache_read_input_tokens", msg.Usage.CacheReadInputTokens,
			"turn", turn,
		)...,
	)

	return msg, nil
}

// ErrMaxIterations is returned when the agent loop exceeds the
// configured maximum iteration count. The completed turns are kept, so
// [Agent.Continue] can go on from them.
var ErrMaxIterations = errors.New("maximum iterations exceeded")

// ErrNothingToContinue is returned by [Agent.Continue] when the
// conversation does not end with pending tool results (S2.22).
var ErrNothingToContinue = errors.New("no pending tool results to continue from")

// logHookAction logs at Info level when a hook returned a non-Continue
// decision and the loop took a corresponding non-default path. Observers
// can subscribe to "hook action" entries to see when deterministic
// logic influenced the run.
func (a *Agent) logHookAction(ctx context.Context, hook, action string, attrs ...any) {
	args := append([]any{"hook", hook, "action", action}, attrs...)
	a.log.InfoContext(ctx, "hook action", logArgs(ctx, args...)...)
}

// invokePreLLMCall wraps a PreLLMCall hook invocation with the nil-hook
// short-circuit, error categorization (HookHandlerError), and panic
// recovery (HookPanicError). Returns either a non-nil decision and nil
// error, or nil decision and a wrapped HookError.
func (a *Agent) invokePreLLMCall(ctx context.Context, ev PreLLMCallEvent) (decision PreLLMCallDecision, hookErr error) {
	if a.hooks.PreLLMCall == nil {
		return PreLLMCallContinue{}, nil
	}
	defer func() {
		if p := recover(); p != nil {
			decision = nil
			hookErr = &HookPanicError{Hook: hookPointPreLLMCall, Recovered: p}
		}
	}()
	d, err := a.hooks.PreLLMCall.PreLLMCall(ctx, ev)
	if err != nil {
		return nil, &HookHandlerError{Hook: hookPointPreLLMCall, Err: err}
	}
	return d, nil
}

// invokePreToolUse wraps a PreToolUse hook invocation with the
// nil-hook short-circuit, error categorization, and panic recovery.
// Returns either a non-nil decision and nil error, or nil decision and
// a wrapped HookError.
func (a *Agent) invokePreToolUse(ctx context.Context, ev PreToolUseEvent) (decision PreToolUseDecision, hookErr error) {
	if a.hooks.PreToolUse == nil {
		return PreToolUseContinue{}, nil
	}
	defer func() {
		if p := recover(); p != nil {
			decision = nil
			hookErr = &HookPanicError{Hook: hookPointPreToolUse, Recovered: p}
		}
	}()
	d, err := a.hooks.PreToolUse.PreToolUse(ctx, ev)
	if err != nil {
		return nil, &HookHandlerError{Hook: hookPointPreToolUse, Err: err}
	}
	return d, nil
}

// invokePostToolUse wraps a PostToolUse hook invocation with the
// nil-hook short-circuit, error categorization, and panic recovery.
// Returns either a non-nil decision and nil error, or nil decision and
// a wrapped HookError.
func (a *Agent) invokePostToolUse(ctx context.Context, ev PostToolUseEvent) (decision PostToolUseDecision, hookErr error) {
	if a.hooks.PostToolUse == nil {
		return PostToolUseContinue{}, nil
	}
	defer func() {
		if p := recover(); p != nil {
			decision = nil
			hookErr = &HookPanicError{Hook: hookPointPostToolUse, Recovered: p}
		}
	}()
	d, err := a.hooks.PostToolUse.PostToolUse(ctx, ev)
	if err != nil {
		return nil, &HookHandlerError{Hook: hookPointPostToolUse, Err: err}
	}
	return d, nil
}

// executeToolBatch runs the per-call PreToolUse hook, dispatches the
// surviving (non-substituted) calls through the Tool Registry (which
// internally runs HITL and parallel execution), and returns results in
// the original call order along with a parallel synthesized-flag array
// indicating which results came from PreToolUse Substitute decisions
// rather than from actual tool execution.
//
// Substitute and Abort decisions at PreToolUse short-circuit before the
// registry is asked to dispatch — the registry-internal HITL gate
// (S2.8) is not invoked for substituted or aborted calls (S2.10
// ordering rule).
//
// The results are ready to send: content that the API would reject has been
// corrected after PostToolUse (S2.5).
func (a *Agent) executeToolBatch(ctx context.Context, calls []ToolCall, turn int) ([]ToolResult, []bool, error) {
	results := make([]ToolResult, len(calls))
	synthesized := make([]bool, len(calls))

	// effectiveCalls tracks the call each tool "saw" — the original
	// ToolCall for Continue/Substitute, the rewritten call for Modify.
	// PostToolUse receives this so observers know what was actually
	// invoked.
	effectiveCalls := make([]ToolCall, len(calls))
	copy(effectiveCalls, calls)

	type survivor struct {
		idx  int
		call ToolCall
	}
	survivors := make([]survivor, 0, len(calls))

	for i, c := range calls {
		decision, hookErr := a.invokePreToolUse(ctx, PreToolUseEvent{Call: c, Turn: turn})
		if hookErr != nil {
			return nil, nil, hookErr
		}
		switch d := decision.(type) {
		case PreToolUseContinue:
			survivors = append(survivors, survivor{idx: i, call: c})
		case PreToolUseModify:
			a.logHookAction(ctx, hookPointPreToolUse, "modify", "turn", turn, "tool_name", c.Name, "tool_id", c.ID)
			modified := c
			modified.Input = d.Input
			survivors = append(survivors, survivor{idx: i, call: modified})
			effectiveCalls[i] = modified
		case PreToolUseSubstitute:
			a.logHookAction(ctx, hookPointPreToolUse, "substitute", "turn", turn, "tool_name", c.Name, "tool_id", c.ID)
			// Force the result's ID to the call's ID so the tool_result
			// block correlates correctly. The hook's supplied ID is
			// informational only (see ToolResult.ID).
			results[i] = ToolResult{
				ID:      c.ID,
				Content: d.Result.Content,
				IsError: d.Result.IsError,
			}
			synthesized[i] = true
		case PreToolUseAbort:
			return nil, nil, &HookAbortError{Hook: hookPointPreToolUse, Reason: d.Reason}
		default:
			a.log.WarnContext(ctx, "unknown PreToolUse decision; treating as Continue",
				logArgs(ctx, "decision_type", fmt.Sprintf("%T", decision), "turn", turn, "tool_name", c.Name)...,
			)
			survivors = append(survivors, survivor{idx: i, call: c})
		}
	}

	if len(survivors) > 0 {
		survivorCalls := make([]ToolCall, len(survivors))
		for i, s := range survivors {
			survivorCalls[i] = s.call
		}
		dispatchResults, err := a.registry.dispatch(ctx, survivorCalls, a.log)
		if err != nil {
			// Approval-callback panic (S2.8): fatal to the run; the
			// caller ends the run without committing the turn.
			return nil, nil, err
		}
		for i, r := range dispatchResults {
			results[survivors[i].idx] = r
		}
	}

	// PostToolUse: per-call, serial. Fires for every call (substituted
	// or executed). The Synthesized flag rides on the event payload; a
	// Modify decision does not clear it (sticky for observers).
	for i, c := range effectiveCalls {
		decision, hookErr := a.invokePostToolUse(ctx, PostToolUseEvent{
			Call:        c,
			Result:      results[i],
			Synthesized: synthesized[i],
			Turn:        turn,
		})
		if hookErr != nil {
			return nil, nil, hookErr
		}
		switch d := decision.(type) {
		case PostToolUseContinue:
			// no-op — leave results[i] in place
		case PostToolUseModify:
			a.logHookAction(ctx, hookPointPostToolUse, "modify",
				"turn", turn, "tool_name", c.Name, "tool_id", c.ID, "synthesized", synthesized[i])
			results[i] = ToolResult{
				ID:      c.ID,
				Content: d.Result.Content,
				IsError: d.Result.IsError,
			}
			// synthesized[i] intentionally NOT cleared — the flag is
			// sticky for downstream observers (tracing, logging).
		case PostToolUseAbort:
			return nil, nil, &HookAbortError{Hook: hookPointPostToolUse, Reason: d.Reason}
		default:
			a.log.WarnContext(ctx, "unknown PostToolUse decision; treating as Continue",
				logArgs(ctx, "decision_type", fmt.Sprintf("%T", decision), "turn", turn, "tool_name", c.Name)...,
			)
		}

		var correction string
		if results[i], correction = results[i].sendable(); correction != "" {
			a.log.WarnContext(ctx, "tool result corrected",
				logArgs(ctx, "tool_name", c.Name, "tool_id", c.ID, "turn", turn, "correction", correction)...,
			)
		}
	}

	return results, synthesized, nil
}
