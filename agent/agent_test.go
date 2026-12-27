package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// scriptedResponse describes one Completer.Complete result. For the
// default case (plain text end_turn), set Text. For a tool_use turn,
// leave Text empty and populate ToolCalls. Set Thinking and/or Signature
// to prepend an Extended Thinking block to the assistant message and
// surface thinking_delta / signature_delta events through the stream.
type scriptedResponse struct {
	Text                     string
	ToolCalls                []scriptedToolCall
	Thinking                 string
	Signature                string
	InputTokens              int64 // 0 means the default of 10
	OutputTokens             int64 // 0 means the default of 5
	CacheCreationInputTokens int64
	CacheReadInputTokens     int64
	StopReason               anthropic.StopReason // "" derives it from ToolCalls
	StopDetails              anthropic.RefusalStopDetails
}

type scriptedToolCall struct {
	ID    string
	Name  string
	Input json.RawMessage
}

// mockCompleter implements Completer for testing. In its simplest form
// (Response set) it returns a single end_turn response on every call — the
// shape M1 tests depend on. Set Responses for a multi-turn script; each
// Complete call consumes one entry in order. capturedRequests records
// every CompletionRequest passed to Complete in call order, supporting
// S6.25 / S6.26 passthrough assertions.
type mockCompleter struct {
	response         string
	err              error
	responses        []scriptedResponse
	call             int
	capturedRequests []CompletionRequest
}

func (m *mockCompleter) Complete(_ context.Context, req CompletionRequest) (*EventStream, error) {
	m.capturedRequests = append(m.capturedRequests, req)

	if m.err != nil {
		return nil, m.err
	}

	var r scriptedResponse
	if len(m.responses) > 0 {
		if m.call >= len(m.responses) {
			// Script exhausted — emit a generic end_turn so tests that
			// hit this accidentally fail loudly on assertion, not on
			// index-out-of-range.
			r = scriptedResponse{Text: "(script exhausted)"}
		} else {
			r = m.responses[m.call]
		}
		m.call++
	} else {
		r = scriptedResponse{Text: m.response}
	}

	return m.buildStream(r), nil
}

func (m *mockCompleter) buildStream(r scriptedResponse) *EventStream {
	inputTokens := r.InputTokens
	if inputTokens == 0 {
		inputTokens = 10
	}
	outputTokens := r.OutputTokens
	if outputTokens == 0 {
		outputTokens = 5
	}
	msg := anthropic.Message{
		ID:    "msg_test",
		Role:  "assistant",
		Model: "claude-sonnet-4-5",
		Usage: anthropic.Usage{
			InputTokens:              inputTokens,
			OutputTokens:             outputTokens,
			CacheCreationInputTokens: r.CacheCreationInputTokens,
			CacheReadInputTokens:     r.CacheReadInputTokens,
		},
	}

	events := []testEvent{}
	if r.Thinking != "" || r.Signature != "" {
		msg.Content = append(msg.Content, anthropic.ContentBlockUnion{
			Type:      "thinking",
			Thinking:  r.Thinking,
			Signature: r.Signature,
		})
		if r.Thinking != "" {
			events = append(events, testEvent{Kind: "thinking", Value: r.Thinking})
		}
		if r.Signature != "" {
			events = append(events, testEvent{Kind: "signature", Value: r.Signature})
		}
	}
	if r.Text != "" {
		msg.Content = append(msg.Content, anthropic.ContentBlockUnion{
			Type: "text",
			Text: r.Text,
		})
		events = append(events, testEvent{Kind: "text", Value: r.Text})
	}
	for _, tc := range r.ToolCalls {
		msg.Content = append(msg.Content, anthropic.ContentBlockUnion{
			Type:  "tool_use",
			ID:    tc.ID,
			Name:  tc.Name,
			Input: tc.Input,
		})
	}
	if len(r.ToolCalls) > 0 {
		msg.StopReason = anthropic.StopReasonToolUse
	} else {
		msg.StopReason = anthropic.StopReasonEndTurn
	}
	if r.StopReason != "" {
		msg.StopReason = r.StopReason
	}
	msg.StopDetails = r.StopDetails

	// Round-trip through JSON so ContentBlockUnion.JSON.raw is populated.
	// Without this, Message.ToParam() projects each block via its AsXxx()
	// helper, which reads from JSON.raw — fields set directly on the
	// union (Thinking, Signature, ID, Name, Input) would otherwise be
	// silently dropped when the agent appends response.ToParam() to the
	// conversation.
	data, err := json.Marshal(msg)
	if err != nil {
		panic(fmt.Sprintf("buildStream marshal: %v", err))
	}
	var roundTripped anthropic.Message
	if err := json.Unmarshal(data, &roundTripped); err != nil {
		panic(fmt.Sprintf("buildStream unmarshal: %v", err))
	}

	return NewTestEventStreamFromEvents(events, roundTripped)
}

func TestAgent_SimpleConversation(t *testing.T) {
	mock := &mockCompleter{response: "Hello! How can I help?"}
	a := NewAgent(mock, NewToolRegistry(), Config{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 100,
		System:    "You are helpful.",
	})

	var received []string
	_, err := a.Run(context.Background(), "Hi there", func(e Event) {
		if e.Type == EventTextDelta {
			received = append(received, e.Text)
		}
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	if len(received) != 1 || received[0] != "Hello! How can I help?" {
		t.Fatalf("expected [\"Hello! How can I help?\"], got %v", received)
	}

	conv := a.Conversation()
	if len(conv) != 2 {
		t.Fatalf("expected 2 messages in conversation, got %d", len(conv))
	}
}

func TestAgent_MultiTurnConversation(t *testing.T) {
	mock := &mockCompleter{response: "response"}
	a := NewAgent(mock, NewToolRegistry(), Config{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 100,
	})

	if _, err := a.Run(context.Background(), "first", nil); err != nil {
		t.Fatalf("Run 1 failed: %v", err)
	}
	if _, err := a.Run(context.Background(), "second", nil); err != nil {
		t.Fatalf("Run 2 failed: %v", err)
	}

	conv := a.Conversation()
	if len(conv) != 4 {
		t.Fatalf("expected 4 messages after 2 turns, got %d", len(conv))
	}
}

func TestAgent_ErrorRollsBackUserMessage(t *testing.T) {
	mock := &mockCompleter{err: errors.New("api error")}
	a := NewAgent(mock, NewToolRegistry(), Config{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 100,
	})

	_, err := a.Run(context.Background(), "hello", nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}

	if len(a.Conversation()) != 0 {
		t.Fatalf("expected 0 messages after error, got %d", len(a.Conversation()))
	}
}

func TestAgent_NilHandler(t *testing.T) {
	mock := &mockCompleter{response: "test"}
	a := NewAgent(mock, NewToolRegistry(), Config{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 100,
	})

	if _, err := a.Run(context.Background(), "hello", nil); err != nil {
		t.Fatalf("Run with nil handler failed: %v", err)
	}
}

func TestAgent_ToolLoop_Happy(t *testing.T) {
	registry := NewToolRegistry()
	var toolCalled bool
	mustRegister(t, registry, Tool{
		Name: "get_time",
		Execute: func(_ context.Context, _ json.RawMessage) ([]ToolContent, error) {
			toolCalled = true
			return TextContent("13:37"), nil
		},
	})

	mock := &mockCompleter{
		responses: []scriptedResponse{
			{ToolCalls: []scriptedToolCall{{ID: "toolu_1", Name: "get_time", Input: json.RawMessage(`{}`)}}},
			{Text: "It is 13:37."},
		},
	}
	a := NewAgent(mock, registry, Config{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 100,
	})

	var received []string
	_, err := a.Run(context.Background(), "what time?", func(e Event) {
		if e.Type == EventTextDelta {
			received = append(received, e.Text)
		}
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if !toolCalled {
		t.Fatal("expected tool to be called")
	}
	if mock.call != 2 {
		t.Fatalf("expected 2 completer calls, got %d", mock.call)
	}

	// Conversation: user, assistant(tool_use), user(tool_result), assistant(text).
	conv := a.Conversation()
	if len(conv) != 4 {
		t.Fatalf("expected 4 messages, got %d", len(conv))
	}

	if len(received) != 1 || received[0] != "It is 13:37." {
		t.Fatalf("expected final text ['It is 13:37.'], got %v", received)
	}
}

func TestAgent_ToolLoop_ParallelBatch(t *testing.T) {
	registry := NewToolRegistry()
	mustRegister(t, registry, Tool{
		Name: "a",
		Execute: func(_ context.Context, _ json.RawMessage) ([]ToolContent, error) {
			return TextContent("A"), nil
		},
	})
	mustRegister(t, registry, Tool{
		Name: "b",
		Execute: func(_ context.Context, _ json.RawMessage) ([]ToolContent, error) {
			return TextContent("B"), nil
		},
	})

	mock := &mockCompleter{
		responses: []scriptedResponse{
			{ToolCalls: []scriptedToolCall{
				{ID: "t1", Name: "a", Input: json.RawMessage(`{}`)},
				{ID: "t2", Name: "b", Input: json.RawMessage(`{}`)},
			}},
			{Text: "done"},
		},
	}
	a := NewAgent(mock, registry, Config{Model: "claude-sonnet-4-5", MaxTokens: 100})

	if _, err := a.Run(context.Background(), "do both", nil); err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	// Conversation: user, assistant(2 tool_use), user(2 tool_result), assistant(text).
	conv := a.Conversation()
	if len(conv) != 4 {
		t.Fatalf("expected 4 messages, got %d", len(conv))
	}
}

func TestAgent_ToolLoop_MaxIterations(t *testing.T) {
	registry := NewToolRegistry()
	mustRegister(t, registry, Tool{
		Name: "loop",
		Execute: func(_ context.Context, _ json.RawMessage) ([]ToolContent, error) {
			return TextContent("again"), nil
		},
	})

	// Every turn returns a tool_use — loop can only end via MaxIterations.
	responses := make([]scriptedResponse, 5)
	for i := range responses {
		responses[i] = scriptedResponse{
			ToolCalls: []scriptedToolCall{{ID: "t", Name: "loop", Input: json.RawMessage(`{}`)}},
		}
	}
	mock := &mockCompleter{responses: responses}
	a := NewAgent(mock, registry, Config{
		Model:         "claude-sonnet-4-5",
		MaxTokens:     100,
		MaxIterations: 3,
	})

	_, err := a.Run(context.Background(), "go", nil)
	if err == nil {
		t.Fatal("expected error from MaxIterations breach")
	}
	if !errors.Is(err, ErrMaxIterations) {
		t.Fatalf("expected errors.Is ErrMaxIterations, got %v", err)
	}
	if mock.call != 3 {
		t.Fatalf("expected 3 completer calls (MaxIterations=3), got %d", mock.call)
	}
}

func TestAgent_ToolLoop_UnknownToolContinues(t *testing.T) {
	registry := NewToolRegistry()
	// No tools registered — the LLM's tool call will produce an error
	// tool_result, and the next turn should still run normally.
	mock := &mockCompleter{
		responses: []scriptedResponse{
			{ToolCalls: []scriptedToolCall{{ID: "toolu_1", Name: "missing", Input: json.RawMessage(`{}`)}}},
			{Text: "sorry, I cannot do that"},
		},
	}
	a := NewAgent(mock, registry, Config{Model: "claude-sonnet-4-5", MaxTokens: 100})

	if _, err := a.Run(context.Background(), "use missing", nil); err != nil {
		t.Fatalf("Run should not error on unknown tool: %v", err)
	}
	if mock.call != 2 {
		t.Fatalf("expected 2 completer calls, got %d", mock.call)
	}
}

func TestAgent_ToolLoop_MidLoopErrorNoRollback(t *testing.T) {
	registry := NewToolRegistry()
	mustRegister(t, registry, Tool{
		Name: "ok",
		Execute: func(_ context.Context, _ json.RawMessage) ([]ToolContent, error) {
			return TextContent("fine"), nil
		},
	})

	mock := &failAfterNCompleter{
		script: []scriptedResponse{
			{ToolCalls: []scriptedToolCall{{ID: "toolu_1", Name: "ok", Input: json.RawMessage(`{}`)}}},
		},
		failAfter: 1,
		err:       errors.New("mid-loop api error"),
	}
	a := NewAgent(mock, registry, Config{Model: "claude-sonnet-4-5", MaxTokens: 100})

	_, err := a.Run(context.Background(), "start", nil)
	if err == nil {
		t.Fatal("expected error")
	}

	// After turn 0 succeeded and turn 1 failed, the conversation retains:
	// user, assistant(tool_use), user(tool_result). The user message is
	// NOT rolled back because the failure was mid-loop.
	conv := a.Conversation()
	if len(conv) != 3 {
		t.Fatalf("expected 3 messages (no rollback on mid-loop error), got %d", len(conv))
	}
}

func TestAgent_HITLApprovalPanic_RollsBackPartialTurn(t *testing.T) {
	// S6.22: the approval callback panics on the first turn. Run returns
	// an error representing the panic, the partial turn (user message and
	// assistant tool_use response) is not retained, and the panic details
	// are logged (S2.13).
	logHandler := newCapturingHandler()
	registry := NewToolRegistry()
	registry.SetApprovalCallback(func(_ context.Context, _ ToolCall) (bool, error) {
		panic("approval gone wild")
	})
	var executed bool
	mustRegister(t, registry, Tool{
		Name: "sensitive",
		HITL: true,
		Execute: func(_ context.Context, _ json.RawMessage) ([]ToolContent, error) {
			executed = true
			return TextContent(""), nil
		},
	})

	mock := &mockCompleter{
		responses: []scriptedResponse{
			{ToolCalls: []scriptedToolCall{{ID: "toolu_1", Name: "sensitive", Input: json.RawMessage(`{}`)}}},
		},
	}
	a := NewAgent(mock, registry, Config{
		Model: "claude-sonnet-4-5", MaxTokens: 100,
		Logger: slog.New(logHandler),
	})

	_, err := a.Run(context.Background(), "do the thing", nil)
	if err == nil {
		t.Fatal("expected error from Run")
	}
	var panicErr *ApprovalPanicError
	if !errors.As(err, &panicErr) {
		t.Fatalf("expected *ApprovalPanicError, got %T: %v", err, err)
	}
	if panicErr.ToolName != "sensitive" {
		t.Errorf("ToolName = %q, want %q", panicErr.ToolName, "sensitive")
	}
	if got := fmt.Sprint(panicErr.Recovered); got != "approval gone wild" {
		t.Errorf("recovered value = %q, want the panic value", got)
	}
	if executed {
		t.Error("HITL tool must not execute when the approval callback panics")
	}

	if got := len(a.Conversation()); got != 0 {
		t.Errorf("expected empty conversation after approval panic, got %d messages", got)
	}

	var logged bool
	for _, r := range logHandler.records {
		if r.Message != "approval callback panic" {
			continue
		}
		logged = true
		if v, ok := getAttr(r, "panic"); !ok {
			t.Error("missing panic attr on approval callback panic record")
		} else if v.String() != "approval gone wild" {
			t.Errorf("panic attr = %q, want the panic value", v.String())
		}
	}
	if !logged {
		t.Error("did not find 'approval callback panic' log record")
	}
}

func TestAgent_HITLApprovalPanic_PreservesCompletedRuns(t *testing.T) {
	// S2.8: conversation state is preserved up to the last completed
	// turn. A prior successful Run's history survives; only the
	// panicking Run's partial turn is rolled back.
	registry := NewToolRegistry()
	shouldPanic := false
	registry.SetApprovalCallback(func(_ context.Context, _ ToolCall) (bool, error) {
		if shouldPanic {
			panic("gate broke between runs")
		}
		return true, nil
	})
	mustRegister(t, registry, Tool{
		Name: "sensitive",
		HITL: true,
		Execute: func(_ context.Context, _ json.RawMessage) ([]ToolContent, error) {
			return TextContent("done"), nil
		},
	})

	mock := &mockCompleter{
		responses: []scriptedResponse{
			{Text: "hello"},
			{ToolCalls: []scriptedToolCall{{ID: "toolu_1", Name: "sensitive", Input: json.RawMessage(`{}`)}}},
		},
	}
	a := NewAgent(mock, registry, Config{Model: "claude-sonnet-4-5", MaxTokens: 100})

	if _, err := a.Run(context.Background(), "first", nil); err != nil {
		t.Fatalf("first Run failed: %v", err)
	}
	base := a.Conversation()

	shouldPanic = true
	_, err := a.Run(context.Background(), "second", nil)
	var panicErr *ApprovalPanicError
	if !errors.As(err, &panicErr) {
		t.Fatalf("expected *ApprovalPanicError, got %T: %v", err, err)
	}

	conv := a.Conversation()
	if len(conv) != len(base) {
		t.Fatalf("expected conversation preserved at %d messages from the completed run, got %d", len(base), len(conv))
	}
}

func ptrInt64Agent(v int64) *int64    { return &v }
func ptrStringAgent(v string) *string { return &v }

func TestAgent_Thinking_EnabledPassthrough(t *testing.T) {
	mock := &mockCompleter{response: "ok"}
	cfg := Config{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 100,
		Thinking:  &ThinkingConfig{Type: "enabled", BudgetTokens: ptrInt64Agent(2048)},
	}
	a := NewAgent(mock, NewToolRegistry(), cfg)

	if _, err := a.Run(context.Background(), "hi", nil); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if len(mock.capturedRequests) != 1 {
		t.Fatalf("expected 1 captured request, got %d", len(mock.capturedRequests))
	}
	got := mock.capturedRequests[0].Thinking
	if got == nil || got.Type != "enabled" {
		t.Fatalf("captured Thinking = %+v, want Type=enabled", got)
	}
	if got.BudgetTokens == nil || *got.BudgetTokens != 2048 {
		t.Errorf("captured BudgetTokens = %v, want 2048", got.BudgetTokens)
	}
}

func TestAgent_Thinking_AdaptivePassthrough(t *testing.T) {
	mock := &mockCompleter{response: "ok"}
	a := NewAgent(mock, NewToolRegistry(), Config{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 100,
		Thinking:  &ThinkingConfig{Type: "adaptive"},
	})

	if _, err := a.Run(context.Background(), "hi", nil); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	got := mock.capturedRequests[0].Thinking
	if got == nil || got.Type != "adaptive" {
		t.Fatalf("captured Thinking = %+v, want Type=adaptive", got)
	}
}

func TestAgent_Thinking_DisabledPassthrough(t *testing.T) {
	mock := &mockCompleter{response: "ok"}
	a := NewAgent(mock, NewToolRegistry(), Config{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 100,
		Thinking:  &ThinkingConfig{Type: "disabled"},
	})

	if _, err := a.Run(context.Background(), "hi", nil); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	got := mock.capturedRequests[0].Thinking
	if got == nil || got.Type != "disabled" {
		t.Fatalf("captured Thinking = %+v, want Type=disabled", got)
	}
}

func TestAgent_Thinking_UnrecognizedTypePassthrough(t *testing.T) {
	mock := &mockCompleter{response: "ok"}
	a := NewAgent(mock, NewToolRegistry(), Config{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 100,
		Thinking:  &ThinkingConfig{Type: "experimental_x"},
	})

	if _, err := a.Run(context.Background(), "hi", nil); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	got := mock.capturedRequests[0].Thinking
	if got == nil || got.Type != "experimental_x" {
		t.Fatalf("captured Thinking = %+v, want Type=experimental_x preserved verbatim", got)
	}
}

func TestAgent_Thinking_DisplaySummarizedPreserved(t *testing.T) {
	mock := &mockCompleter{response: "ok"}
	display := "summarized"
	a := NewAgent(mock, NewToolRegistry(), Config{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 100,
		Thinking:  &ThinkingConfig{Type: "enabled", BudgetTokens: ptrInt64Agent(1024), Display: &display},
	})

	if _, err := a.Run(context.Background(), "hi", nil); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	got := mock.capturedRequests[0].Thinking
	if got == nil || got.Display == nil || *got.Display != "summarized" {
		t.Fatalf("captured Display = %+v, want pointer to \"summarized\"", got.Display)
	}
}

func TestAgent_Thinking_OmittedWhenUnconfigured(t *testing.T) {
	mock := &mockCompleter{response: "ok"}
	a := NewAgent(mock, NewToolRegistry(), Config{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 100,
	})

	if _, err := a.Run(context.Background(), "hi", nil); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if mock.capturedRequests[0].Thinking != nil {
		t.Fatalf("captured Thinking = %+v, want nil", mock.capturedRequests[0].Thinking)
	}
}

func TestAgent_Thinking_MultiTurnPreservation(t *testing.T) {
	registry := NewToolRegistry()
	mustRegister(t, registry, Tool{
		Name: "ping",
		Execute: func(_ context.Context, _ json.RawMessage) ([]ToolContent, error) {
			return TextContent("pong"), nil
		},
	})

	mock := &mockCompleter{
		responses: []scriptedResponse{
			{
				Thinking:  "I should ping",
				Signature: "sig_turn1",
				ToolCalls: []scriptedToolCall{{ID: "toolu_1", Name: "ping", Input: json.RawMessage(`{}`)}},
			},
			{Text: "got pong"},
		},
	}
	a := NewAgent(mock, registry, Config{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 100,
		Thinking:  &ThinkingConfig{Type: "enabled", BudgetTokens: ptrInt64Agent(2048)},
	})

	if _, err := a.Run(context.Background(), "go", nil); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if len(mock.capturedRequests) != 2 {
		t.Fatalf("expected 2 captured requests, got %d", len(mock.capturedRequests))
	}

	// Turn 2's request must contain the prior assistant message with both
	// the thinking block (signature preserved) AND the tool_use block. The
	// thinking block must precede the tool_use block.
	turn2 := mock.capturedRequests[1].Messages
	// Messages: [user, assistant(thinking + tool_use), user(tool_result)]
	if len(turn2) != 3 {
		t.Fatalf("expected 3 messages on turn 2, got %d", len(turn2))
	}
	if messageRole(turn2[1]) != roleAssistant {
		t.Fatalf("expected turn2[1] to be assistant, got role=%q", messageRole(turn2[1]))
	}
	assistantBlocks := messageContent(turn2[1])
	if len(assistantBlocks) < 2 {
		t.Fatalf("expected at least 2 blocks in assistant message, got %d: %+v", len(assistantBlocks), assistantBlocks)
	}
	// First block must be the thinking block with signature preserved.
	thinkingBlock := assistantBlocks[0].OfThinking
	if thinkingBlock == nil {
		t.Fatalf("expected first block to be thinking, got %+v", assistantBlocks[0])
	}
	if thinkingBlock.Signature != "sig_turn1" {
		t.Errorf("preserved signature = %q, want %q", thinkingBlock.Signature, "sig_turn1")
	}
	if thinkingBlock.Thinking != "I should ping" {
		t.Errorf("preserved thinking text = %q, want %q", thinkingBlock.Thinking, "I should ping")
	}
	// A tool_use block must follow the thinking block.
	if assistantBlocks[1].OfToolUse == nil {
		t.Errorf("expected second block to be tool_use, got %+v", assistantBlocks[1])
	}
}

func TestAgent_Thinking_TextOnlyTurnPreservesBlock(t *testing.T) {
	mock := &mockCompleter{
		responses: []scriptedResponse{
			{Thinking: "musing", Signature: "sig_only", Text: "the answer is 42"},
		},
	}
	a := NewAgent(mock, NewToolRegistry(), Config{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 100,
		Thinking:  &ThinkingConfig{Type: "enabled", BudgetTokens: ptrInt64Agent(2048)},
	})

	if _, err := a.Run(context.Background(), "go", nil); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	conv := a.Conversation()
	if len(conv) != 2 {
		t.Fatalf("expected 2 messages (user + assistant), got %d", len(conv))
	}
	if messageRole(conv[1]) != roleAssistant {
		t.Fatalf("expected conv[1] to be assistant, got role=%q", messageRole(conv[1]))
	}
	assistantBlocks := messageContent(conv[1])
	if len(assistantBlocks) != 2 {
		t.Fatalf("expected 2 blocks (thinking + text), got %d: %+v", len(assistantBlocks), assistantBlocks)
	}
	thinkingBlock := assistantBlocks[0].OfThinking
	if thinkingBlock == nil {
		t.Fatalf("expected first block to be thinking, got %+v", assistantBlocks[0])
	}
	if thinkingBlock.Signature != "sig_only" {
		t.Errorf("preserved signature = %q, want %q", thinkingBlock.Signature, "sig_only")
	}
}

func TestAgent_Thinking_StreamingDeltasSurfaceThroughHandler(t *testing.T) {
	mock := &mockCompleter{
		responses: []scriptedResponse{
			{Thinking: "hmm", Signature: "sig_stream", Text: "done"},
		},
	}
	a := NewAgent(mock, NewToolRegistry(), Config{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 100,
		Thinking:  &ThinkingConfig{Type: "enabled", BudgetTokens: ptrInt64Agent(1024), Display: ptrStringAgent("summarized")},
	})

	var observed []Event
	_, err := a.Run(context.Background(), "go", func(e Event) {
		if e.Type != EventDone {
			observed = append(observed, e)
		}
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if len(observed) != 3 {
		t.Fatalf("expected 3 events (thinking, signature, text), got %d: %+v", len(observed), observed)
	}
	if observed[0].Type != EventThinkingDelta || observed[0].Thinking != "hmm" {
		t.Errorf("event[0] = %+v, want EventThinkingDelta with thinking=\"hmm\"", observed[0])
	}
	if observed[1].Type != EventSignatureDelta || observed[1].Signature != "sig_stream" {
		t.Errorf("event[1] = %+v, want EventSignatureDelta with signature=\"sig_stream\"", observed[1])
	}
	if observed[2].Type != EventTextDelta || observed[2].Text != "done" {
		t.Errorf("event[2] = %+v, want EventTextDelta with text=\"done\"", observed[2])
	}
}

func TestAgent_Effort_Passthrough(t *testing.T) {
	mock := &mockCompleter{response: "ok"}
	a := NewAgent(mock, NewToolRegistry(), Config{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 100,
		Effort:    ptrStringAgent("low"),
	})

	if _, err := a.Run(context.Background(), "hi", nil); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	got := mock.capturedRequests[0].Effort
	if got == nil || *got != "low" {
		t.Fatalf("captured Effort = %v, want pointer to \"low\"", got)
	}
}

func TestAgent_Effort_ArbitraryString(t *testing.T) {
	mock := &mockCompleter{response: "ok"}
	a := NewAgent(mock, NewToolRegistry(), Config{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 100,
		Effort:    ptrStringAgent("custom"),
	})

	if _, err := a.Run(context.Background(), "hi", nil); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	got := mock.capturedRequests[0].Effort
	if got == nil || *got != "custom" {
		t.Fatalf("captured Effort = %v, want pointer to \"custom\" (no validation)", got)
	}
}

func TestAgent_Effort_OmittedWhenUnset(t *testing.T) {
	mock := &mockCompleter{response: "ok"}
	a := NewAgent(mock, NewToolRegistry(), Config{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 100,
	})

	if _, err := a.Run(context.Background(), "hi", nil); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if mock.capturedRequests[0].Effort != nil {
		t.Fatalf("captured Effort = %+v, want nil", mock.capturedRequests[0].Effort)
	}
}

func TestAgent_Effort_IndependentOfThinking_Enabled(t *testing.T) {
	mock := &mockCompleter{response: "ok"}
	a := NewAgent(mock, NewToolRegistry(), Config{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 100,
		Thinking:  &ThinkingConfig{Type: "enabled", BudgetTokens: ptrInt64Agent(2048)},
		Effort:    ptrStringAgent("high"),
	})

	if _, err := a.Run(context.Background(), "hi", nil); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	req := mock.capturedRequests[0]
	if req.Thinking == nil || req.Thinking.Type != "enabled" {
		t.Errorf("Thinking = %+v, want Type=enabled", req.Thinking)
	}
	if req.Effort == nil || *req.Effort != "high" {
		t.Errorf("Effort = %v, want pointer to \"high\"", req.Effort)
	}
}

func TestAgent_Effort_IndependentOfThinking_Disabled(t *testing.T) {
	mock := &mockCompleter{response: "ok"}
	a := NewAgent(mock, NewToolRegistry(), Config{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 100,
		Thinking:  &ThinkingConfig{Type: "disabled"},
		Effort:    ptrStringAgent("medium"),
	})

	if _, err := a.Run(context.Background(), "hi", nil); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	req := mock.capturedRequests[0]
	if req.Thinking == nil || req.Thinking.Type != "disabled" {
		t.Errorf("Thinking = %+v, want Type=disabled", req.Thinking)
	}
	if req.Effort == nil || *req.Effort != "medium" {
		t.Errorf("Effort = %v, want pointer to \"medium\"", req.Effort)
	}
}

func TestAgent_Effort_IndependentOfThinking_Unset(t *testing.T) {
	mock := &mockCompleter{response: "ok"}
	a := NewAgent(mock, NewToolRegistry(), Config{
		Model:     "claude-sonnet-4-5",
		MaxTokens: 100,
		Effort:    ptrStringAgent("max"),
	})

	if _, err := a.Run(context.Background(), "hi", nil); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	req := mock.capturedRequests[0]
	if req.Thinking != nil {
		t.Errorf("Thinking = %+v, want nil", req.Thinking)
	}
	if req.Effort == nil || *req.Effort != "max" {
		t.Errorf("Effort = %v, want pointer to \"max\"", req.Effort)
	}
}

func TestAgent_PromptCaching_BreakpointPlacement(t *testing.T) {
	t.Run("SystemAndTools", func(t *testing.T) {
		mock := &mockCompleter{response: "ok"}
		registry := NewToolRegistry()
		mustRegister(t, registry, Tool{
			Name:    "tool_a",
			Execute: func(_ context.Context, _ json.RawMessage) ([]ToolContent, error) { return TextContent(""), nil },
		})
		mustRegister(t, registry, Tool{
			Name:    "tool_b",
			Execute: func(_ context.Context, _ json.RawMessage) ([]ToolContent, error) { return TextContent(""), nil },
		})
		a := NewAgent(mock, registry, Config{
			Model: "claude-sonnet-4-5", MaxTokens: 100, System: "You are helpful.",
		})

		if _, err := a.Run(context.Background(), "hi", nil); err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		req := mock.capturedRequests[0]
		if len(req.System) == 0 {
			t.Fatal("expected system blocks")
		}
		if req.System[len(req.System)-1].CacheControl.Type != "ephemeral" {
			t.Error("expected cache control on last system block")
		}
		if len(req.Tools) < 2 {
			t.Fatal("expected at least 2 tools")
		}
		lastTool := req.Tools[len(req.Tools)-1].GetCacheControl()
		if lastTool == nil || lastTool.Type != "ephemeral" {
			t.Error("expected cache control on last tool")
		}
		firstTool := req.Tools[0].GetCacheControl()
		if firstTool != nil && firstTool.Type == "ephemeral" {
			t.Error("cache control should only be on the last tool, not the first")
		}
	})

	t.Run("SystemOnly", func(t *testing.T) {
		mock := &mockCompleter{response: "ok"}
		a := NewAgent(mock, NewToolRegistry(), Config{
			Model: "claude-sonnet-4-5", MaxTokens: 100, System: "You are helpful.",
		})

		if _, err := a.Run(context.Background(), "hi", nil); err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		req := mock.capturedRequests[0]
		if req.System[len(req.System)-1].CacheControl.Type != "ephemeral" {
			t.Error("expected cache control on last system block")
		}
		if len(req.Tools) != 0 {
			t.Error("expected no tools")
		}
	})

	t.Run("ToolsOnly", func(t *testing.T) {
		mock := &mockCompleter{response: "ok"}
		registry := NewToolRegistry()
		mustRegister(t, registry, Tool{
			Name:    "tool_a",
			Execute: func(_ context.Context, _ json.RawMessage) ([]ToolContent, error) { return TextContent(""), nil },
		})
		a := NewAgent(mock, registry, Config{
			Model: "claude-sonnet-4-5", MaxTokens: 100,
		})

		if _, err := a.Run(context.Background(), "hi", nil); err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		req := mock.capturedRequests[0]
		if len(req.System) != 0 {
			t.Error("expected no system blocks")
		}
		lastTool := req.Tools[len(req.Tools)-1].GetCacheControl()
		if lastTool == nil || lastTool.Type != "ephemeral" {
			t.Error("expected cache control on last tool")
		}
	})

	t.Run("Neither", func(t *testing.T) {
		mock := &mockCompleter{response: "ok"}
		a := NewAgent(mock, NewToolRegistry(), Config{
			Model: "claude-sonnet-4-5", MaxTokens: 100,
		})

		if _, err := a.Run(context.Background(), "hi", nil); err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		req := mock.capturedRequests[0]
		if len(req.System) != 0 {
			t.Error("expected no system blocks")
		}
		if len(req.Tools) != 0 {
			t.Error("expected no tools")
		}
	})
}

func TestAgent_PromptCaching_Disabled(t *testing.T) {
	mock := &mockCompleter{response: "ok"}
	registry := NewToolRegistry()
	mustRegister(t, registry, Tool{
		Name:    "tool_a",
		Execute: func(_ context.Context, _ json.RawMessage) ([]ToolContent, error) { return TextContent(""), nil },
	})
	a := NewAgent(mock, registry, Config{
		Model: "claude-sonnet-4-5", MaxTokens: 100, System: "You are helpful.",
		DisablePromptCaching: true,
	})

	if _, err := a.Run(context.Background(), "hi", nil); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	req := mock.capturedRequests[0]
	if req.System[len(req.System)-1].CacheControl.Type == "ephemeral" {
		t.Error("expected no cache control on system block when disabled")
	}
	lastTool := req.Tools[len(req.Tools)-1].GetCacheControl()
	if lastTool != nil && lastTool.Type == "ephemeral" {
		t.Error("expected no cache control on tool when disabled")
	}
}

func TestAgent_PromptCaching_ConversationBreakpoint(t *testing.T) {
	t.Run("SecondRunPlacesBreakpoint", func(t *testing.T) {
		mock := &mockCompleter{response: "ok"}
		a := NewAgent(mock, NewToolRegistry(), Config{
			Model: "claude-sonnet-4-5", MaxTokens: 100, System: "You are helpful.",
		})

		// First run: only 1 message (user), no conversation breakpoint.
		if _, err := a.Run(context.Background(), "first", nil); err != nil {
			t.Fatalf("Run 1 failed: %v", err)
		}
		req1 := mock.capturedRequests[0]
		for i, msg := range req1.Messages {
			for j, block := range messageContent(msg) {
				if cc := block.GetCacheControl(); cc != nil && cc.Type == "ephemeral" {
					t.Errorf("Run 1: unexpected conversation breakpoint on msg[%d].Content[%d]", i, j)
				}
			}
		}

		// Second run: 3 messages (user, assistant, user). Second-to-last
		// (assistant) should carry the breakpoint.
		if _, err := a.Run(context.Background(), "second", nil); err != nil {
			t.Fatalf("Run 2 failed: %v", err)
		}
		req2 := mock.capturedRequests[1]
		if len(req2.Messages) != 3 {
			t.Fatalf("expected 3 messages on Run 2, got %d", len(req2.Messages))
		}
		secondToLast := req2.Messages[1] // assistant message
		lastBlock := messageContent(secondToLast)[len(messageContent(secondToLast))-1]
		if cc := lastBlock.GetCacheControl(); cc == nil || cc.Type != "ephemeral" {
			t.Error("expected conversation breakpoint on second-to-last message")
		}
	})

	t.Run("SingleMessageNoBreakpoint", func(t *testing.T) {
		mock := &mockCompleter{response: "ok"}
		a := NewAgent(mock, NewToolRegistry(), Config{
			Model: "claude-sonnet-4-5", MaxTokens: 100,
		})

		if _, err := a.Run(context.Background(), "hi", nil); err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		req := mock.capturedRequests[0]
		if len(req.Messages) != 1 {
			t.Fatalf("expected 1 message, got %d", len(req.Messages))
		}
	})

	t.Run("AdvancesAcrossToolUseTurns", func(t *testing.T) {
		registry := NewToolRegistry()
		mustRegister(t, registry, Tool{
			Name:    "ping",
			Execute: func(_ context.Context, _ json.RawMessage) ([]ToolContent, error) { return TextContent("pong"), nil },
		})

		mock := &mockCompleter{
			responses: []scriptedResponse{
				{ToolCalls: []scriptedToolCall{{ID: "t1", Name: "ping", Input: json.RawMessage(`{}`)}}},
				{Text: "done"},
			},
		}
		a := NewAgent(mock, registry, Config{
			Model: "claude-sonnet-4-5", MaxTokens: 100, System: "You are helpful.",
		})

		if _, err := a.Run(context.Background(), "go", nil); err != nil {
			t.Fatalf("Run failed: %v", err)
		}

		// Turn 0: 1 message (user) → no conversation breakpoint.
		req0 := mock.capturedRequests[0]
		if len(req0.Messages) != 1 {
			t.Fatalf("turn 0: expected 1 message, got %d", len(req0.Messages))
		}

		// Turn 1: 3 messages (user, assistant[tool_use], user[tool_result]).
		// Breakpoint should be on msg[1] (assistant with tool_use).
		req1 := mock.capturedRequests[1]
		if len(req1.Messages) != 3 {
			t.Fatalf("turn 1: expected 3 messages, got %d", len(req1.Messages))
		}
		bp := req1.Messages[1] // assistant message
		lastBlock := messageContent(bp)[len(messageContent(bp))-1]
		if cc := lastBlock.GetCacheControl(); cc == nil || cc.Type != "ephemeral" {
			t.Error("turn 1: expected conversation breakpoint on second-to-last message")
		}
	})

	t.Run("NoConversationStateMutation", func(t *testing.T) {
		mock := &mockCompleter{response: "ok"}
		a := NewAgent(mock, NewToolRegistry(), Config{
			Model: "claude-sonnet-4-5", MaxTokens: 100, System: "You are helpful.",
		})

		if _, err := a.Run(context.Background(), "first", nil); err != nil {
			t.Fatalf("Run 1 failed: %v", err)
		}
		if _, err := a.Run(context.Background(), "second", nil); err != nil {
			t.Fatalf("Run 2 failed: %v", err)
		}

		// After two runs, conversation state should have no cache control
		// markers on any content block.
		for i, msg := range a.Conversation() {
			for j, block := range messageContent(msg) {
				if cc := block.GetCacheControl(); cc != nil && cc.Type == "ephemeral" {
					t.Errorf("conversation state mutated: cache control on msg[%d].Content[%d]", i, j)
				}
			}
		}
	})
}

func TestAgent_PromptCaching_LogAttributes(t *testing.T) {
	h := newCapturingHandler()
	mock := &mockCompleter{
		responses: []scriptedResponse{
			{Text: "ok", CacheCreationInputTokens: 150, CacheReadInputTokens: 0},
		},
	}
	a := NewAgent(mock, NewToolRegistry(), Config{
		Model: "claude-sonnet-4-5", MaxTokens: 100, System: "You are helpful.",
		Logger: slog.New(h),
	})

	if _, err := a.Run(context.Background(), "hi", nil); err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	// Find the "llm call completed" debug record.
	var found bool
	for _, r := range h.records {
		if r.Message != "llm call completed" {
			continue
		}
		found = true
		if v, ok := getAttr(r, "cache_creation_input_tokens"); !ok {
			t.Error("missing cache_creation_input_tokens attr on llm call completed")
		} else if v.Int64() != 150 {
			t.Errorf("cache_creation_input_tokens = %d, want 150", v.Int64())
		}
		if v, ok := getAttr(r, "cache_read_input_tokens"); !ok {
			t.Error("missing cache_read_input_tokens attr on llm call completed")
		} else if v.Int64() != 0 {
			t.Errorf("cache_read_input_tokens = %d, want 0", v.Int64())
		}
	}
	if !found {
		t.Fatal("did not find 'llm call completed' log record")
	}

	// Find the "run completed" info record.
	found = false
	for _, r := range h.records {
		if r.Message != "run completed" {
			continue
		}
		found = true
		if v, ok := getAttr(r, "cache_creation_input_tokens"); !ok {
			t.Error("missing cache_creation_input_tokens attr on run completed")
		} else if v.Int64() != 150 {
			t.Errorf("cache_creation_input_tokens = %d, want 150", v.Int64())
		}
		if v, ok := getAttr(r, "cache_read_input_tokens"); !ok {
			t.Error("missing cache_read_input_tokens attr on run completed")
		} else if v.Int64() != 0 {
			t.Errorf("cache_read_input_tokens = %d, want 0", v.Int64())
		}
	}
	if !found {
		t.Fatal("did not find 'run completed' log record")
	}
}

func TestAgent_PromptCaching_SpanAttributes(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	defer otel.SetTracerProvider(prev)

	mock := &mockCompleter{
		responses: []scriptedResponse{
			{Text: "ok", CacheCreationInputTokens: 200, CacheReadInputTokens: 50},
		},
	}
	a := NewAgent(mock, NewToolRegistry(), Config{
		Model: "claude-sonnet-4-5", MaxTokens: 100, System: "You are helpful.",
	})

	if _, err := a.Run(context.Background(), "hi", nil); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	tp.ForceFlush(context.Background())

	spans := exporter.GetSpans()
	var llmCallSpan *tracetest.SpanStub
	for i := range spans {
		if spans[i].Name == "agent.llm_call" {
			llmCallSpan = &spans[i]
			break
		}
	}
	if llmCallSpan == nil {
		t.Fatal("did not find agent.llm_call span")
	}

	attrMap := make(map[string]int64)
	for _, a := range llmCallSpan.Attributes {
		attrMap[string(a.Key)] = a.Value.AsInt64()
	}
	if v, ok := attrMap["agent.cache_creation_input_tokens"]; !ok {
		t.Error("missing agent.cache_creation_input_tokens span attribute")
	} else if v != 200 {
		t.Errorf("agent.cache_creation_input_tokens = %d, want 200", v)
	}
	if v, ok := attrMap["agent.cache_read_input_tokens"]; !ok {
		t.Error("missing agent.cache_read_input_tokens span attribute")
	} else if v != 50 {
		t.Errorf("agent.cache_read_input_tokens = %d, want 50", v)
	}
}

// failAfterNCompleter returns scripted responses for the first N calls,
// then returns err.
type failAfterNCompleter struct {
	script    []scriptedResponse
	failAfter int
	err       error
	call      int
}

func (m *failAfterNCompleter) Complete(_ context.Context, _ CompletionRequest) (*EventStream, error) {
	if m.call >= m.failAfter {
		return nil, m.err
	}
	r := m.script[m.call]
	m.call++

	msg := anthropic.Message{
		ID:    "msg_test",
		Role:  "assistant",
		Model: "claude-sonnet-4-5",
		Usage: anthropic.Usage{InputTokens: 10, OutputTokens: 5},
	}
	texts := []string{}
	if r.Text != "" {
		msg.Content = append(msg.Content, anthropic.ContentBlockUnion{Type: "text", Text: r.Text})
		texts = append(texts, r.Text)
	}
	for _, tc := range r.ToolCalls {
		msg.Content = append(msg.Content, anthropic.ContentBlockUnion{
			Type: "tool_use", ID: tc.ID, Name: tc.Name, Input: tc.Input,
		})
	}
	if len(r.ToolCalls) > 0 {
		msg.StopReason = anthropic.StopReasonToolUse
	} else {
		msg.StopReason = anthropic.StopReasonEndTurn
	}
	return NewTestEventStream(texts, msg), nil
}
