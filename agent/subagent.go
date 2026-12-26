package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

// sessionIDPrefix is the trailer a multi-turn sub-agent appends to its result
// to carry the session handle (S2.11), on results and errors alike. It is
// referenced both when emitting the trailer and when documenting the convention
// in the tool description, so the two cannot drift. The exact "sessionId: <id>"
// form is what the model is told to parse and resupply via the session_id
// argument.
const sessionIDPrefix = "sessionId: "

// defaultSubAgentMaxTokens is used when SubAgentDefinition.MaxTokens is zero,
// so the common case needs no token configuration.
const defaultSubAgentMaxTokens = 1024

// SubAgentDefinition declares a sub-agent and is compiled into a Tool by
// NewSubAgentTool (S2.11, S3.5). The produced Tool runs a separate agent loop
// with its own conversation state and returns the sub-agent's final message as
// the tool result, or a report that it is incomplete.
type SubAgentDefinition struct {
	// Name is the tool name surfaced to the parent LLM. Required.
	Name string

	// Description tells the parent LLM when to invoke the sub-agent.
	Description string

	// System is the sub-agent's system prompt.
	System string

	// Model is the sub-agent's model. Required.
	Model anthropic.Model

	// MaxTokens caps each sub-agent LLM response. Defaults to 1024 when zero.
	MaxTokens int64

	// MaxIterations caps the sub-agent's agent loop. Zero uses the Agent
	// default (defaultMaxIterations).
	MaxIterations int

	// Tools is the sub-agent's tool registry (its tool subset). nil means the
	// sub-agent has no tools. The registry's approval callback is replaced at
	// compile time by the propagation bridge (see Approval).
	Tools *ToolRegistry

	// MultiTurn opts the sub-agent into multi-turn operation. When true, the
	// live sub-agent instance is retained across invocations and addressed by
	// a session handle returned in the result; when false (default), every
	// invocation runs a fresh sub-agent (S2.11).
	MultiTurn bool

	// Forward, when true, forwards the sub-agent's streaming events to the
	// parent's event handler, tagged with the sub-agent's name and nesting
	// depth (S2.3). Default (false) keeps the sub-agent's stream isolated.
	Forward bool

	// Observer, when non-nil, receives the sub-agent's streaming events on a
	// dedicated sink regardless of Forward, so the application can render the
	// sub-agent's stream independently (S2.11).
	Observer EventHandler

	// Approval, when non-nil, gates the sub-agent's HITL-flagged tools instead
	// of the propagated parent approval callback (S2.8). When nil, the parent's
	// approval callback governs the sub-agent's HITL tools.
	Approval ApprovalCallback

	// Thinking and Effort mirror the corresponding Config fields for the
	// sub-agent. nil omits them.
	Thinking *ThinkingConfig
	Effort   *string
}

// ForwardEvents returns an EventHandler that tags each event with the given
// sub-agent name and nesting depth (S2.3) before delivering it to parent. It
// returns nil when parent is nil (a fully isolated stream). The parent handler
// supplied to a sub-agent tool via SubAgentContext is already serialized, so
// parallel sub-agents forwarding to a shared handler never invoke it
// concurrently (S2.11).
func ForwardEvents(parent EventHandler, name string, depth int) EventHandler {
	if parent == nil {
		return nil
	}
	return func(e Event) {
		e.AgentName = name
		e.Depth = depth
		parent(e)
	}
}

// combineHandlers returns a single EventHandler that fans an event out to each
// non-nil handler in order, or nil when none are supplied.
func combineHandlers(handlers ...EventHandler) EventHandler {
	active := handlers[:0]
	for _, h := range handlers {
		if h != nil {
			active = append(active, h)
		}
	}
	if len(active) == 0 {
		return nil
	}
	if len(active) == 1 {
		return active[0]
	}
	hs := append([]EventHandler(nil), active...)
	return func(e Event) {
		for _, h := range hs {
			h(e)
		}
	}
}

// subAgentInput is the decoded tool input for a sub-agent tool.
type subAgentInput struct {
	Prompt    string `json:"prompt"`
	SessionID string `json:"session_id"`
}

// sessionEntry holds a retained multi-turn sub-agent instance and serializes
// concurrent invocations that target the same session.
type sessionEntry struct {
	mu    sync.Mutex
	agent *Agent
}

// run runs the retained sub-agent, one call at a time. kept reports whether
// its conversation holds any completed turn afterwards, whatever the outcome,
// so that there is something for a later call to resume (S2.11).
func (e *sessionEntry) run(ctx context.Context, prompt string, handler EventHandler) (res RunResult, kept bool, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	res, err = e.agent.Run(ctx, prompt, handler)
	return res, e.agent.conversation.Len() > 0, err
}

// sessionStore retains multi-turn sub-agent instances keyed by session handle.
type sessionStore struct {
	mu      sync.Mutex
	entries map[string]*sessionEntry
	counter atomic.Int64
}

func (s *sessionStore) getOrCreate(id string, mk func() *Agent) (string, *sessionEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id != "" {
		if e, ok := s.entries[id]; ok {
			return id, e
		}
	}
	if id == "" {
		id = "s" + strconv.FormatInt(s.counter.Add(1), 10)
	}
	e := &sessionEntry{agent: mk()}
	s.entries[id] = e
	return id, e
}

// remove drops a session that the parent was not told about.
func (s *sessionStore) remove(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.entries, id)
}

// withSessionID appends the session handle trailer to what the parent model
// is told about a call (S2.11).
func withSessionID(text, id string) string {
	return text + "\n\n" + sessionIDPrefix + id
}

// subAgentRunError converts a child run failure into the error the parent's
// dispatch should see (S2.8 panic rule). An approval-callback panic keeps
// its *ApprovalPanicError type only when the gate is shared (no callback on
// the definition, so the parent's was inherited) — the parent's dispatch
// treats that as fatal to its own run. A panic of the sub-agent's own
// callback is flattened to a plain error so it stays an ordinary error tool
// result and the parent loop continues (failure isolation, S6.11). Every
// other failure passes through unchanged.
func subAgentRunError(def SubAgentDefinition, runErr error) error {
	var panicErr *ApprovalPanicError
	if !errors.As(runErr, &panicErr) {
		return runErr
	}
	if def.Approval == nil {
		return runErr
	}
	return errors.New(runErr.Error())
}

// subAgentResultText returns what the parent model is told about a child run
// that ended with res (S2.11): the text of a complete response, or the
// partial text and a note for one cut off by a token limit. Any other
// incomplete response is an error naming the stop reason.
func subAgentResultText(name string, res RunResult) (string, error) {
	if res.Complete() {
		return res.Text, nil
	}
	switch res.StopReason {
	case anthropic.StopReasonMaxTokens, anthropic.StopReasonModelContextWindowExceeded:
		note := fmt.Sprintf("[The sub-agent's response was cut off: %s]", res.StopReason)
		if res.Text == "" {
			return note, nil
		}
		return res.Text + "\n\n" + note, nil
	}
	msg := fmt.Sprintf("sub-agent %q did not complete its response: stop reason %s", name, res.StopReason)
	if c := res.StopDetails.Category; c != "" {
		msg += fmt.Sprintf(" (category: %s)", c)
	}
	if e := res.StopDetails.Explanation; e != "" {
		msg += ": " + e
	}
	return "", errors.New(msg)
}

// NewSubAgentTool compiles a SubAgentDefinition into a Tool (S2.11, S3.5). The
// completer is shared by every sub-agent instance the tool runs. The returned
// Tool's input schema accepts the sub-agent prompt (plus an optional
// session_id for multi-turn sub-agents); its result is the sub-agent's final
// message, with the session handle appended for multi-turn sub-agents. A
// message cut off by a token limit is returned with a note saying so; one
// that is incomplete for any other reason, such as a refusal, is an error
// result. An error result of a multi-turn sub-agent also ends with the session
// handle if the session holds any completed turn, so the parent can go on from
// that work with a new prompt. A refusal carries no handle, because the session
// would probably be refused again.
//
// The parent's event stream and approval callback reach the sub-agent through
// the context propagated by Agent.Run, so the tool inherits the parent's HITL
// gate and (when Forward is set) streaming without extra wiring. A sub-agent
// tool invoked from within a sub-agent returns an error result, enforcing the
// maximum nesting depth of one.
func NewSubAgentTool(completer Completer, def SubAgentDefinition) (Tool, error) {
	if completer == nil {
		return Tool{}, fmt.Errorf("sub-agent tool %q: completer is nil", def.Name)
	}
	if def.Name == "" {
		return Tool{}, ErrEmptyToolName
	}
	if def.Model == "" {
		return Tool{}, fmt.Errorf("sub-agent tool %q: model is empty", def.Name)
	}

	registry := def.Tools
	if registry == nil {
		registry = NewToolRegistry()
	}
	// Replace the sub-agent registry's approval with a stable bridge: it uses
	// the definition's own callback when set, otherwise the parent approval
	// propagated on the context. Set once here (single-goroutine setup) so no
	// per-call mutation races on the shared registry (S2.8).
	registry.SetApprovalCallback(func(ctx context.Context, call ToolCall) (bool, error) {
		if def.Approval != nil {
			return def.Approval(ctx, call)
		}
		if cb, ok := inheritedApprovalFrom(ctx); ok && cb != nil {
			return cb(ctx, call)
		}
		// A HITL tool must not run ungated.
		return false, nil
	})

	maxTokens := def.MaxTokens
	if maxTokens == 0 {
		maxTokens = defaultSubAgentMaxTokens
	}
	childConfig := Config{
		System:        def.System,
		Model:         def.Model,
		MaxTokens:     maxTokens,
		MaxIterations: def.MaxIterations,
		Thinking:      def.Thinking,
		Effort:        def.Effort,
	}

	store := &sessionStore{entries: make(map[string]*sessionEntry)}

	props := map[string]any{
		"prompt": map[string]any{
			"type":        "string",
			"description": "The task or message for the sub-agent.",
		},
	}
	description := def.Description
	if def.MultiTurn {
		props["session_id"] = map[string]any{
			"type": "string",
			"description": "Continue an existing session by passing the id from " +
				"the \"" + sessionIDPrefix + "<id>\" line at the end of a " +
				"previous result or error. Omit to start a new session.",
		}
		// The library owns the result trailer, so it documents the output
		// convention in the description (tool-use output-format guidance);
		// callers need not write it into def.Description.
		description += "\n\nMulti-turn: the result ends with a line \"" +
			sessionIDPrefix + "<id>\". To continue this sub-agent on a later " +
			"call, pass that id as the session_id argument; omit session_id to " +
			"start a new session. An error that ends with this line means the " +
			"session kept its completed work: to go on from it instead of " +
			"starting over, call again with that id."
	}

	tool := Tool{
		Name:        def.Name,
		Description: description,
		InputSchema: anthropic.ToolInputSchemaParam{
			Properties: props,
			Required:   []string{"prompt"},
		},
		Execute: func(ctx context.Context, args json.RawMessage) (string, error) {
			var in subAgentInput
			if err := json.Unmarshal(args, &in); err != nil {
				return "", fmt.Errorf("invalid sub-agent arguments: %w", err)
			}
			if in.Prompt == "" {
				return "", fmt.Errorf("sub-agent %q: prompt is required", def.Name)
			}

			parentHandler, parentApproval, parentDepth := SubAgentContext(ctx)
			if parentDepth >= 1 {
				// Enforce maximum nesting depth of one (S2.11).
				return "", fmt.Errorf("sub-agent %q cannot spawn a sub-agent: maximum nesting depth of one (S2.11)", def.Name)
			}

			// Build the sub-agent's stream: the optional dedicated
			// observer, and optional attributed forwarding to the parent's
			// (serialized) handler.
			var forward EventHandler
			if def.Forward {
				forward = ForwardEvents(parentHandler, def.Name, parentDepth+1)
			}
			childHandler := combineHandlers(def.Observer, forward)

			// childCtx carries the propagated parent approval (read by the
			// bridge) and the incremented depth for the child run. Agent.Run
			// overwrites the runtime's handler/approval with the child's own;
			// the inherited approval rides a separate key that survives.
			childCtx := ctx
			if parentApproval != nil {
				childCtx = withInheritedApproval(childCtx, parentApproval)
			}
			childCtx = withSubAgentRuntime(childCtx, subAgentRuntime{depth: parentDepth + 1})

			childCtx, span := startSpan(childCtx, "agent.sub_agent."+def.Name)

			if def.MultiTurn {
				id, entry := store.getOrCreate(in.SessionID, func() *Agent {
					return NewAgent(completer, registry, childConfig)
				})
				// A new session is dropped unless its handle is returned,
				// even if the run panics: the parent can't reach it.
				reachable := in.SessionID != ""
				defer func() {
					if !reachable {
						store.remove(id)
					}
				}()
				res, kept, runErr := entry.run(childCtx, in.Prompt, childHandler)
				endSpan(span, runErr)
				var text string
				err := subAgentRunError(def, runErr)
				if runErr == nil {
					text, err = subAgentResultText(def.Name, res)
				}
				if err == nil {
					reachable = true
					return withSessionID(text, id), nil
				}
				// A shared-gate panic ends the parent's run too, so its
				// model never sees this error or a handle in it (S2.8).
				// A session that holds a refused turn is likely to be
				// refused again, so don't invite the parent to resume it.
				var panicErr *ApprovalPanicError
				refused := res.StopReason == anthropic.StopReasonRefusal
				if kept && !refused && !errors.As(err, &panicErr) {
					reachable = true
					return "", fmt.Errorf("%w%s", err, withSessionID("", id))
				}
				return "", err
			}

			child := NewAgent(completer, registry, childConfig)
			res, runErr := child.Run(childCtx, in.Prompt, childHandler)
			endSpan(span, runErr)
			if runErr != nil {
				return "", subAgentRunError(def, runErr)
			}
			return subAgentResultText(def.Name, res)
		},
	}
	return tool, nil
}
