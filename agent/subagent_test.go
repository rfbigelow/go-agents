package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

const subTestModel = anthropic.Model("claude-sonnet-4-5")

// callSubAgent invokes a sub-agent tool's Execute directly with a top-level
// runtime (depth 0) on the context, as Agent.Run would establish it. handler
// and approval emulate the propagated parent stream and approval gate.
func callSubAgent(t *testing.T, tool Tool, args string, handler EventHandler, approval ApprovalCallback) (string, error) {
	t.Helper()
	ctx := withSubAgentRuntime(context.Background(), subAgentRuntime{
		parentHandler: handler,
		approval:      approval,
		depth:         0,
	})
	content, err := tool.Execute(ctx, json.RawMessage(args))
	return ToolResult{Content: content}.Text(), err
}

func TestSubAgent_OneShot_ReturnsFinalMessage(t *testing.T) {
	child := &mockCompleter{response: "the sub-agent answer"}
	tool, err := NewSubAgentTool(child, SubAgentDefinition{
		Name:        "researcher",
		Description: "Researches things.",
		System:      "You research.",
		Model:       subTestModel,
	})
	if err != nil {
		t.Fatalf("NewSubAgentTool: %v", err)
	}

	got, err := callSubAgent(t, tool, `{"prompt":"find X"}`, nil, nil)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if got != "the sub-agent answer" {
		t.Fatalf("result = %q, want %q", got, "the sub-agent answer")
	}
	if child.call == 0 && len(child.capturedRequests) == 0 {
		t.Fatal("expected the sub-agent to call its completer")
	}
	// One-shot leaves no session handle in the result.
	if strings.Contains(got, "sessionId:") {
		t.Errorf("one-shot result should not carry a sessionId: %q", got)
	}
}

func TestSubAgent_OneShot_StartsFreshEachCall(t *testing.T) {
	child := &mockCompleter{response: "ok"}
	tool, err := NewSubAgentTool(child, SubAgentDefinition{
		Name: "fresh", Description: "d", Model: subTestModel,
	})
	if err != nil {
		t.Fatalf("NewSubAgentTool: %v", err)
	}

	if _, err := callSubAgent(t, tool, `{"prompt":"first"}`, nil, nil); err != nil {
		t.Fatalf("Execute 1: %v", err)
	}
	if _, err := callSubAgent(t, tool, `{"prompt":"second"}`, nil, nil); err != nil {
		t.Fatalf("Execute 2: %v", err)
	}
	// Each fresh sub-agent sees only its own single user message — no carry-over.
	for i, req := range child.capturedRequests {
		if len(req.Messages) != 1 {
			t.Fatalf("call %d: expected 1 message (fresh start), got %d", i, len(req.Messages))
		}
	}
}

func TestSubAgent_MultiTurn_ResumesWithHistory(t *testing.T) {
	child := &mockCompleter{
		responses: []scriptedResponse{
			{Text: "first reply"},
			{Text: "second reply"},
		},
	}
	tool, err := NewSubAgentTool(child, SubAgentDefinition{
		Name: "chat", Description: "d", Model: subTestModel, MultiTurn: true,
	})
	if err != nil {
		t.Fatalf("NewSubAgentTool: %v", err)
	}

	first, err := callSubAgent(t, tool, `{"prompt":"hello"}`, nil, nil)
	if err != nil {
		t.Fatalf("Execute 1: %v", err)
	}
	id := parseSessionID(t, first)
	if id == "" {
		t.Fatalf("first result missing sessionId: %q", first)
	}

	second, err := callSubAgent(t, tool, `{"prompt":"again","session_id":"`+id+`"}`, nil, nil)
	if err != nil {
		t.Fatalf("Execute 2: %v", err)
	}
	if !strings.HasPrefix(second, "second reply") {
		t.Errorf("second result = %q, want it to start with %q", second, "second reply")
	}
	if got := parseSessionID(t, second); got != id {
		t.Errorf("resumed sessionId = %q, want %q (same instance)", got, id)
	}

	// The resumed run must carry the prior turn's history: user, assistant,
	// user — three messages on the second completer call.
	if len(child.capturedRequests) != 2 {
		t.Fatalf("expected 2 completer calls, got %d", len(child.capturedRequests))
	}
	resumeReq := child.capturedRequests[1]
	if len(resumeReq.Messages) != 3 {
		t.Fatalf("resumed request: expected 3 messages (history intact), got %d", len(resumeReq.Messages))
	}
}

// newFailingSession builds a multi-turn sub-agent with an "echo" tool, whose
// model calls follow steps.
func newFailingSession(t *testing.T, toolRuns *int, steps ...func() (scriptedResponse, error)) (Tool, *stepCompleter) {
	t.Helper()
	child := &stepCompleter{steps: steps}
	tool, err := NewSubAgentTool(child, SubAgentDefinition{
		Name: "helper", Description: "d", Model: subTestModel, MultiTurn: true,
		Tools: echoRegistry(t, toolRuns),
	})
	if err != nil {
		t.Fatalf("NewSubAgentTool: %v", err)
	}
	return tool, child
}

func approveAll(context.Context, ToolCall) (bool, error) { return true, nil }

// S6.33: the parent model can resume a session whose first call failed after
// a completed tool turn, without repeating that turn.
func TestSubAgent_MultiTurn_ResumesAfterFailedFirstCall(t *testing.T) {
	var toolRuns int
	tool, child := newFailingSession(t, &toolRuns,
		callTool("t1"), failWith(errors.New("boom")),
		respond(scriptedResponse{Text: "finished"}),
	)
	registry := NewToolRegistry()
	registry.SetApprovalCallback(approveAll)
	mustRegister(t, registry, tool)
	parent := &mockCompleter{responses: []scriptedResponse{
		{ToolCalls: []scriptedToolCall{{ID: "p1", Name: "helper", Input: json.RawMessage(`{"prompt":"go"}`)}}},
		{ToolCalls: []scriptedToolCall{{ID: "p2", Name: "helper", Input: json.RawMessage(`{"prompt":"go on","session_id":"s1"}`)}}},
		{Text: "parent done"},
	}}
	a := NewAgent(parent, registry, Config{Model: subTestModel, MaxTokens: 100})
	if _, err := a.Run(context.Background(), "delegate", nil); err != nil {
		t.Fatalf("parent Run: %v", err)
	}

	msgs := a.Conversation()
	failed := messageContent(msgs[2])[0].OfToolResult
	if !failed.IsError.Value {
		t.Error("first result is not an error")
	}
	text := failed.Content[0].OfText.Text
	if !strings.Contains(text, "boom") || !strings.HasSuffix(text, "\n\nsessionId: s1") {
		t.Errorf("first result = %q, want the failure, then the handle", text)
	}
	resumed := messageContent(msgs[4])[0].OfToolResult
	if got, want := resumed.Content[0].OfText.Text, "finished\n\nsessionId: s1"; got != want {
		t.Errorf("second result = %q, want %q", got, want)
	}

	if toolRuns != 1 {
		t.Errorf("sub-agent tool ran %d times, want 1", toolRuns)
	}
	req := child.requests()[2].Messages
	if len(req) != 3 {
		t.Fatalf("resumed request has %d messages, want 3", len(req))
	}
	assertAlternates(t, req)
	last := messageContent(req[2])
	if len(last) != 2 || last[0].OfToolResult == nil || last[1].OfText == nil || last[1].OfText.Text != "go on" {
		t.Errorf("last message = %+v, want the pending result, then the new prompt", last)
	}
}

// S6.33: with no completed turn there is nothing to resume.
func TestSubAgent_MultiTurn_NoHandleWithoutCompletedTurn(t *testing.T) {
	errBoom := errors.New("boom")
	var toolRuns int
	tool, _ := newFailingSession(t, &toolRuns, failWith(errBoom))
	_, err := callSubAgent(t, tool, `{"prompt":"go"}`, nil, approveAll)
	if !errors.Is(err, errBoom) {
		t.Fatalf("err = %v, want it to wrap %v", err, errBoom)
	}
	if id := parseSessionID(t, err.Error()); id != "" {
		t.Errorf("error carries handle %q for an empty session", id)
	}
}

// S6.33: a later call that fails at once still has the earlier turns.
func TestSubAgent_MultiTurn_LaterFailureKeepsSession(t *testing.T) {
	errBoom := errors.New("boom")
	var toolRuns int
	tool, child := newFailingSession(t, &toolRuns,
		respond(scriptedResponse{Text: "one"}),
		failWith(errBoom),
		respond(scriptedResponse{Text: "two"}),
	)
	first, err := callSubAgent(t, tool, `{"prompt":"go"}`, nil, approveAll)
	if err != nil {
		t.Fatalf("Execute 1: %v", err)
	}
	id := parseSessionID(t, first)
	next := `{"prompt":"more","session_id":"` + id + `"}`

	_, err = callSubAgent(t, tool, next, nil, approveAll)
	if !errors.Is(err, errBoom) {
		t.Fatalf("Execute 2: err = %v, want it to wrap %v", err, errBoom)
	}
	if got := parseSessionID(t, err.Error()); got != id {
		t.Errorf("error carries handle %q, want %q", got, id)
	}
	if _, err := callSubAgent(t, tool, next, nil, approveAll); err != nil {
		t.Fatalf("Execute 3: %v", err)
	}
	if n := len(child.requests()[2].Messages); n != 3 {
		t.Errorf("third request has %d messages, want 3", n)
	}
}

// S6.42: a refusal after a completed tool turn carries the handle, and the
// resumed session holds that turn but not the refused response.
func TestSubAgent_MultiTurn_ResumesAfterRefusal(t *testing.T) {
	var toolRuns int
	tool, child := newFailingSession(t, &toolRuns,
		callTool("t1"),
		respond(scriptedResponse{Text: "I ca", StopReason: anthropic.StopReasonRefusal}),
		respond(scriptedResponse{Text: "finished"}),
	)
	_, err := callSubAgent(t, tool, `{"prompt":"go"}`, nil, approveAll)
	if err == nil || !strings.Contains(err.Error(), "refusal") {
		t.Fatalf("err = %v, want a refusal", err)
	}
	id := parseSessionID(t, err.Error())
	if id == "" {
		t.Fatalf("error %q carries no handle", err)
	}
	if _, err := callSubAgent(t, tool, `{"prompt":"go on","session_id":"`+id+`"}`, nil, approveAll); err != nil {
		t.Fatalf("Execute 2: %v", err)
	}
	if toolRuns != 1 {
		t.Errorf("sub-agent tool ran %d times, want 1", toolRuns)
	}
	req := child.requests()[2].Messages
	if len(req) != 3 {
		t.Fatalf("resumed request has %d messages, want 3", len(req))
	}
	assertAlternates(t, req)
	if got := messagesJSON(t, req); strings.Contains(got, "I ca") {
		t.Errorf("resumed request holds the refused response: %s", got)
	}
}

// S6.42: a session whose first turn is refused holds nothing to resume, so it
// is discarded.
func TestSubAgent_MultiTurn_RefusedFirstTurnDiscardsSession(t *testing.T) {
	var toolRuns int
	tool, child := newFailingSession(t, &toolRuns,
		respond(scriptedResponse{Text: "I ca", StopReason: anthropic.StopReasonRefusal}),
		respond(scriptedResponse{Text: "fresh"}),
	)
	_, err := callSubAgent(t, tool, `{"prompt":"go"}`, nil, approveAll)
	if err == nil || !strings.Contains(err.Error(), "refusal") {
		t.Fatalf("err = %v, want a refusal", err)
	}
	if id := parseSessionID(t, err.Error()); id != "" {
		t.Errorf("error carries handle %q", id)
	}
	if _, err := callSubAgent(t, tool, `{"prompt":"go","session_id":"s1"}`, nil, approveAll); err != nil {
		t.Fatalf("Execute 2: %v", err)
	}
	if n := len(child.requests()[1].Messages); n != 1 {
		t.Errorf("request has %d messages, want 1", n)
	}
}

// S6.33: a shared-gate panic ends the parent's run, so the session it leaves
// is discarded even though it holds a completed turn.
func TestSubAgent_MultiTurn_SharedGatePanicDiscardsSession(t *testing.T) {
	var toolRuns, approvals int
	tool, child := newFailingSession(t, &toolRuns,
		callTool("t1"), callTool("t2"),
		respond(scriptedResponse{Text: "fresh"}),
	)
	gate := func(context.Context, ToolCall) (bool, error) {
		approvals++
		if approvals == 2 {
			panic("gate broke")
		}
		return true, nil
	}
	_, err := callSubAgent(t, tool, `{"prompt":"go"}`, nil, gate)
	var panicErr *ApprovalPanicError
	if !errors.As(err, &panicErr) {
		t.Fatalf("err = %v, want an *ApprovalPanicError", err)
	}
	if id := parseSessionID(t, err.Error()); id != "" {
		t.Errorf("error carries handle %q", id)
	}
	if _, err := callSubAgent(t, tool, `{"prompt":"go","session_id":"s1"}`, nil, gate); err != nil {
		t.Fatalf("Execute 2: %v", err)
	}
	if n := len(child.requests()[2].Messages); n != 1 {
		t.Errorf("request has %d messages, want 1: the session was not discarded", n)
	}
}

func TestSubAgent_NestingRejected(t *testing.T) {
	child := &mockCompleter{response: "should not run"}
	tool, err := NewSubAgentTool(child, SubAgentDefinition{
		Name: "deep", Description: "d", Model: subTestModel,
	})
	if err != nil {
		t.Fatalf("NewSubAgentTool: %v", err)
	}

	// Simulate invocation from within a sub-agent (depth 1).
	ctx := withSubAgentRuntime(context.Background(), subAgentRuntime{depth: 1})
	_, err = tool.Execute(ctx, json.RawMessage(`{"prompt":"go deeper"}`))
	if err == nil {
		t.Fatal("expected nesting to be rejected at depth 1")
	}
	if !strings.Contains(err.Error(), "nesting") {
		t.Errorf("error = %v, want a nesting-depth error", err)
	}
	if len(child.capturedRequests) != 0 {
		t.Error("rejected sub-agent must not run its completer")
	}
}

func TestSubAgent_HITLPropagation(t *testing.T) {
	// Child registry has a HITL-flagged tool. A placeholder approval is set so
	// registration succeeds; NewSubAgentTool replaces it with the propagation
	// bridge.
	childReg := NewToolRegistry()
	childReg.SetApprovalCallback(func(context.Context, ToolCall) (bool, error) {
		t.Error("placeholder approval should be replaced by the bridge")
		return false, nil
	})
	var hitlExecuted bool
	mustRegister(t, childReg, Tool{
		Name: "danger",
		HITL: true,
		Execute: func(context.Context, json.RawMessage) ([]ToolContent, error) {
			hitlExecuted = true
			return TextContent("did it"), nil
		},
	})

	child := &mockCompleter{
		responses: []scriptedResponse{
			{ToolCalls: []scriptedToolCall{{ID: "t1", Name: "danger", Input: json.RawMessage(`{}`)}}},
			{Text: "all done"},
		},
	}
	tool, err := NewSubAgentTool(child, SubAgentDefinition{
		Name: "agent", Description: "d", Model: subTestModel, Tools: childReg,
	})
	if err != nil {
		t.Fatalf("NewSubAgentTool: %v", err)
	}

	t.Run("ParentApprovalGovernsAndIdentifiesSubAgent", func(t *testing.T) {
		hitlExecuted = false
		var sawSubAgentDepth int
		var approvalCalls int
		parentApproval := func(ctx context.Context, call ToolCall) (bool, error) {
			approvalCalls++
			_, _, depth := SubAgentContext(ctx)
			sawSubAgentDepth = depth
			return true, nil
		}
		got, err := callSubAgent(t, tool, `{"prompt":"do danger"}`, nil, parentApproval)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if approvalCalls != 1 {
			t.Errorf("parent approval calls = %d, want 1", approvalCalls)
		}
		if sawSubAgentDepth != 1 {
			t.Errorf("approval saw depth %d, want 1 (sub-agent call)", sawSubAgentDepth)
		}
		if !hitlExecuted {
			t.Error("approved HITL tool should execute")
		}
		if got != "all done" {
			t.Errorf("result = %q, want %q", got, "all done")
		}
	})

	t.Run("DenialSurfacesAsErrorInsideSubAgent", func(t *testing.T) {
		// Reset the child script for a second independent run.
		child.responses = []scriptedResponse{
			{ToolCalls: []scriptedToolCall{{ID: "t1", Name: "danger", Input: json.RawMessage(`{}`)}}},
			{Text: "could not, was denied"},
		}
		child.call = 0
		child.capturedRequests = nil
		hitlExecuted = false

		deny := func(context.Context, ToolCall) (bool, error) { return false, nil }
		got, err := callSubAgent(t, tool, `{"prompt":"do danger"}`, nil, deny)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if hitlExecuted {
			t.Error("denied HITL tool must not execute")
		}
		// The denial becomes an error tool_result fed back into the sub-agent's
		// own loop, which then produces its final message.
		if got != "could not, was denied" {
			t.Errorf("result = %q, want the sub-agent's post-denial message", got)
		}
	})
}

// newPanicGateSubAgent builds a sub-agent tool whose child registry has one
// HITL-flagged tool, recording whether it ever executes. def.Tools is set;
// callers control gate sharing via def.Approval.
func newPanicGateSubAgent(t *testing.T, def SubAgentDefinition, executed *bool) Tool {
	t.Helper()
	childReg := NewToolRegistry()
	childReg.SetApprovalCallback(func(context.Context, ToolCall) (bool, error) {
		return false, nil // placeholder; replaced by the bridge
	})
	mustRegister(t, childReg, Tool{
		Name: "danger",
		HITL: true,
		Execute: func(context.Context, json.RawMessage) ([]ToolContent, error) {
			*executed = true
			return TextContent("did it"), nil
		},
	})
	child := &mockCompleter{
		responses: []scriptedResponse{
			{ToolCalls: []scriptedToolCall{{ID: "t1", Name: "danger", Input: json.RawMessage(`{}`)}}},
			{Text: "child done"},
		},
	}
	def.Tools = childReg
	tool, err := NewSubAgentTool(child, def)
	if err != nil {
		t.Fatalf("NewSubAgentTool: %v", err)
	}
	return tool
}

func TestSubAgent_SharedGatePanic_KeepsTypedError(t *testing.T) {
	// S6.39(a), tool level: with no callback on the definition the gate is
	// the inherited parent callback; its panic must surface from Execute
	// as a typed *ApprovalPanicError so the parent's dispatch aborts.
	var executed bool
	tool := newPanicGateSubAgent(t, SubAgentDefinition{
		Name: "agent", Description: "d", Model: subTestModel,
	}, &executed)

	panicGate := func(context.Context, ToolCall) (bool, error) {
		panic("shared gate gone wild")
	}
	_, err := callSubAgent(t, tool, `{"prompt":"do danger"}`, nil, panicGate)
	if err == nil {
		t.Fatal("expected error from Execute")
	}
	var panicErr *ApprovalPanicError
	if !errors.As(err, &panicErr) {
		t.Fatalf("expected *ApprovalPanicError to survive the sub-agent boundary, got %T: %v", err, err)
	}
	if executed {
		t.Error("gated tool must not execute when the shared gate panics")
	}
}

func TestSubAgent_LocalGatePanic_FlattensError(t *testing.T) {
	// S6.39(b), tool level: the definition's own callback panics. The
	// failure stays isolated — Execute returns an error that does NOT
	// match *ApprovalPanicError, so the parent treats it as an ordinary
	// failed tool (S6.11).
	var executed bool
	tool := newPanicGateSubAgent(t, SubAgentDefinition{
		Name: "agent", Description: "d", Model: subTestModel,
		Approval: func(context.Context, ToolCall) (bool, error) {
			panic("local gate gone wild")
		},
	}, &executed)

	healthyParent := func(context.Context, ToolCall) (bool, error) {
		t.Error("parent callback must not gate a sub-agent with its own callback")
		return true, nil
	}
	_, err := callSubAgent(t, tool, `{"prompt":"do danger"}`, nil, healthyParent)
	if err == nil {
		t.Fatal("expected error from Execute")
	}
	var panicErr *ApprovalPanicError
	if errors.As(err, &panicErr) {
		t.Fatalf("local-gate panic must not keep the typed error, got %v", err)
	}
	if !strings.Contains(err.Error(), "local gate gone wild") {
		t.Errorf("flattened error should retain the panic description, got %q", err.Error())
	}
	if executed {
		t.Error("gated tool must not execute when the local gate panics")
	}
}

func TestSubAgent_SharedGatePanic_AbortsParentRun(t *testing.T) {
	// S6.39(a), end to end: the parent runs a sub-agent tool whose HITL
	// gate is the parent's own (panicking) callback. The parent's run
	// must return the typed error and roll back its partial turn.
	var executed bool
	tool := newPanicGateSubAgent(t, SubAgentDefinition{
		Name: "delegate", Description: "d", Model: subTestModel,
	}, &executed)

	parentReg := NewToolRegistry()
	parentReg.SetApprovalCallback(func(context.Context, ToolCall) (bool, error) {
		panic("shared gate gone wild")
	})
	mustRegister(t, parentReg, tool)

	parent := &mockCompleter{
		responses: []scriptedResponse{
			{ToolCalls: []scriptedToolCall{{ID: "p1", Name: "delegate", Input: json.RawMessage(`{"prompt":"go"}`)}}},
		},
	}
	a := NewAgent(parent, parentReg, Config{Model: subTestModel, MaxTokens: 100})

	_, err := a.Run(context.Background(), "delegate the danger", nil)
	var panicErr *ApprovalPanicError
	if !errors.As(err, &panicErr) {
		t.Fatalf("expected *ApprovalPanicError from parent Run, got %T: %v", err, err)
	}
	if got := len(a.Conversation()); got != 0 {
		t.Errorf("expected parent partial turn rolled back, got %d messages", got)
	}
	if executed {
		t.Error("gated tool must not execute")
	}
}

func TestSubAgent_LocalGatePanic_ParentContinues(t *testing.T) {
	// S6.39(b), end to end: the sub-agent's own gate panics; the parent
	// receives an error tool result and completes its loop normally.
	var executed bool
	tool := newPanicGateSubAgent(t, SubAgentDefinition{
		Name: "delegate", Description: "d", Model: subTestModel,
		Approval: func(context.Context, ToolCall) (bool, error) {
			panic("local gate gone wild")
		},
	}, &executed)

	parentReg := NewToolRegistry()
	mustRegister(t, parentReg, tool)

	parent := &mockCompleter{
		responses: []scriptedResponse{
			{ToolCalls: []scriptedToolCall{{ID: "p1", Name: "delegate", Input: json.RawMessage(`{"prompt":"go"}`)}}},
			{Text: "recovered and moved on"},
		},
	}
	a := NewAgent(parent, parentReg, Config{Model: subTestModel, MaxTokens: 100})

	if _, err := a.Run(context.Background(), "delegate the danger", nil); err != nil {
		t.Fatalf("parent Run must continue past a sub-agent-local gate panic: %v", err)
	}
	// user, assistant(tool_use), user(tool_result), assistant(final).
	if got := len(a.Conversation()); got != 4 {
		t.Errorf("expected full 4-message turn retained, got %d", got)
	}
	// The error result fed to the parent LLM carries the panic description.
	last := parent.capturedRequests[len(parent.capturedRequests)-1]
	resultMsg := last.Messages[2]
	raw, _ := json.Marshal(resultMsg)
	if !strings.Contains(string(raw), "local gate gone wild") {
		t.Errorf("tool_result should carry the panic description, got %s", raw)
	}
	if executed {
		t.Error("gated tool must not execute")
	}
}

func TestSubAgent_StreamIsolatedByDefault(t *testing.T) {
	child := &mockCompleter{response: "child says hi"}
	tool, err := NewSubAgentTool(child, SubAgentDefinition{
		Name: "quiet", Description: "d", Model: subTestModel, // Forward defaults false
	})
	if err != nil {
		t.Fatalf("NewSubAgentTool: %v", err)
	}

	var parentEvents []Event
	parentHandler := func(e Event) { parentEvents = append(parentEvents, e) }
	if _, err := callSubAgent(t, tool, `{"prompt":"hi"}`, parentHandler, nil); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for _, e := range parentEvents {
		if e.AgentName != "" || e.Depth != 0 {
			t.Errorf("isolated sub-agent leaked event to parent: %+v", e)
		}
	}
}

func TestSubAgent_StreamForwardingAttributed(t *testing.T) {
	child := &mockCompleter{response: "child says hi"}
	tool, err := NewSubAgentTool(child, SubAgentDefinition{
		Name: "loud", Description: "d", Model: subTestModel, Forward: true,
	})
	if err != nil {
		t.Fatalf("NewSubAgentTool: %v", err)
	}

	var got []Event
	parentHandler := func(e Event) { got = append(got, e) }
	if _, err := callSubAgent(t, tool, `{"prompt":"hi"}`, parentHandler, nil); err != nil {
		t.Fatalf("Execute: %v", err)
	}

	var sawTaggedText bool
	for _, e := range got {
		if e.Type == EventTextDelta && e.Text == "child says hi" {
			sawTaggedText = true
			if e.AgentName != "loud" {
				t.Errorf("forwarded event AgentName = %q, want %q", e.AgentName, "loud")
			}
			if e.Depth != 1 {
				t.Errorf("forwarded event Depth = %d, want 1", e.Depth)
			}
		}
	}
	if !sawTaggedText {
		t.Fatalf("expected the forwarded child text event, got %+v", got)
	}
}

// TestSubAgent_ParallelForwardingNoRace runs two sub-agent tools concurrently,
// both forwarding to a shared (serialized) parent handler, under -race.
func TestSubAgent_ParallelForwardingNoRace(t *testing.T) {
	mk := func(name string) Tool {
		tool, err := NewSubAgentTool(&mockCompleter{response: name + " output"}, SubAgentDefinition{
			Name: name, Description: "d", Model: subTestModel, Forward: true,
		})
		if err != nil {
			t.Fatalf("NewSubAgentTool: %v", err)
		}
		return tool
	}
	toolA, toolB := mk("a"), mk("b")

	// Emulate the serialized parent handler Agent.Run installs.
	var mu sync.Mutex
	var count int
	raw := func(Event) { count++ } // unsynchronized; the serializer must protect it
	serialized := func(e Event) {
		mu.Lock()
		defer mu.Unlock()
		raw(e)
	}
	ctx := withSubAgentRuntime(context.Background(), subAgentRuntime{
		parentHandler: serialized, depth: 0,
	})

	var wg sync.WaitGroup
	for _, tl := range []Tool{toolA, toolB} {
		wg.Add(1)
		go func(tool Tool) {
			defer wg.Done()
			if _, err := tool.Execute(ctx, json.RawMessage(`{"prompt":"go"}`)); err != nil {
				t.Errorf("Execute: %v", err)
			}
		}(tl)
	}
	wg.Wait()
	if count == 0 {
		t.Fatal("expected forwarded events from the parallel sub-agents")
	}
}

func TestNewSubAgentTool_Validation(t *testing.T) {
	good := &mockCompleter{response: "x"}
	cases := []struct {
		name      string
		completer Completer
		def       SubAgentDefinition
	}{
		{"nil completer", nil, SubAgentDefinition{Name: "n", Model: subTestModel}},
		{"empty name", good, SubAgentDefinition{Model: subTestModel}},
		{"empty model", good, SubAgentDefinition{Name: "n"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewSubAgentTool(tc.completer, tc.def); err == nil {
				t.Errorf("expected error for %s", tc.name)
			}
		})
	}
}

func TestSubAgent_MultiTurn_DocumentsSessionConvention(t *testing.T) {
	completer := &mockCompleter{response: "x"}

	multi, err := NewSubAgentTool(completer, SubAgentDefinition{
		Name: "chat", Description: "Chats with the user.", Model: subTestModel, MultiTurn: true,
	})
	if err != nil {
		t.Fatalf("NewSubAgentTool (multi-turn): %v", err)
	}
	if !strings.Contains(multi.Description, "Chats with the user.") {
		t.Errorf("multi-turn description dropped the caller's text: %q", multi.Description)
	}
	if !strings.Contains(multi.Description, sessionIDPrefix+"<id>") {
		t.Errorf("multi-turn description does not document the %q<id> output convention: %q",
			sessionIDPrefix, multi.Description)
	}
	// The session_id input param should also point at the trailer.
	sid, ok := multi.InputSchema.Properties.(map[string]any)["session_id"].(map[string]any)
	if !ok {
		t.Fatalf("multi-turn tool missing session_id property: %+v", multi.InputSchema.Properties)
	}
	if desc, _ := sid["description"].(string); !strings.Contains(desc, sessionIDPrefix+"<id>") {
		t.Errorf("session_id param does not reference the %q<id> line: %q", sessionIDPrefix, desc)
	}

	oneShot, err := NewSubAgentTool(completer, SubAgentDefinition{
		Name: "tool", Description: "Does a thing.", Model: subTestModel,
	})
	if err != nil {
		t.Fatalf("NewSubAgentTool (one-shot): %v", err)
	}
	if oneShot.Description != "Does a thing." {
		t.Errorf("one-shot description should be verbatim (no trailer docs), got %q", oneShot.Description)
	}
}

func parseSessionID(t *testing.T, result string) string {
	t.Helper()
	const marker = "sessionId: "
	i := strings.LastIndex(result, marker)
	if i < 0 {
		return ""
	}
	return strings.TrimSpace(result[i+len(marker):])
}
