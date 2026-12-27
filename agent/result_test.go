package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

// S6.41: every final response is a success, and the result says how it ended.
func TestAgent_RunResult_StopReasons(t *testing.T) {
	tests := []struct {
		reason   anthropic.StopReason
		complete bool
	}{
		{anthropic.StopReasonEndTurn, true},
		{anthropic.StopReasonStopSequence, true},
		{anthropic.StopReasonMaxTokens, false},
		{anthropic.StopReasonModelContextWindowExceeded, false},
		{anthropic.StopReasonPauseTurn, false},
		{anthropic.StopReasonRefusal, false},
		{anthropic.StopReasonSchemaEnforcementFailed, false},
		{anthropic.StopReasonToolUse, false}, // without any tool calls
		{"some_future_reason", false},
	}
	for _, tt := range tests {
		t.Run(string(tt.reason), func(t *testing.T) {
			mock := &mockCompleter{responses: []scriptedResponse{
				{Text: "partial", StopReason: tt.reason},
				{Text: "next"},
			}}
			a := NewAgent(mock, NewToolRegistry(), Config{Model: subTestModel, MaxTokens: 100})

			res, err := a.Run(context.Background(), "go", nil)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if res.StopReason != tt.reason {
				t.Errorf("StopReason = %q, want %q", res.StopReason, tt.reason)
			}
			if res.Text != "partial" {
				t.Errorf("Text = %q, want %q", res.Text, "partial")
			}
			if res.Complete() != tt.complete {
				t.Errorf("Complete() = %v, want %v", res.Complete(), tt.complete)
			}

			res, err = a.Run(context.Background(), "again", nil)
			if err != nil {
				t.Fatalf("following Run: %v", err)
			}
			if res.Text != "next" || !res.Complete() {
				t.Errorf("following result = %+v, want complete %q", res, "next")
			}
		})
	}
}

// S6.41: the stop details of a refusal survive the real streaming path, and
// other responses have none.
func TestAgent_RunResult_StopDetailsFromAPI(t *testing.T) {
	const endTurn = `"stop_reason":"end_turn","stop_sequence":null`
	const refusal = `"stop_reason":"refusal","stop_sequence":null,` +
		`"stop_details":{"type":"refusal","category":"cyber","explanation":"Not allowed."}`

	for _, refuse := range []bool{true, false} {
		t.Run(fmt.Sprintf("refusal=%v", refuse), func(t *testing.T) {
			body := sseResponse("Hello")
			if refuse {
				body = strings.Replace(body, endTurn, refusal, 1)
			}
			server, client := newTestServer(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, body)
			})
			defer server.Close()

			a := NewAgent(NewAnthropicCompleter(client), NewToolRegistry(), Config{
				Model: subTestModel, MaxTokens: 100,
			})
			res, err := a.Run(context.Background(), "go", nil)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if res.Text != "Hello" {
				t.Errorf("Text = %q, want %q", res.Text, "Hello")
			}
			if res.Complete() == refuse {
				t.Errorf("Complete() = %v, want %v", res.Complete(), !refuse)
			}
			var wantCategory anthropic.RefusalStopDetailsCategory
			var wantExplanation string
			if refuse {
				wantCategory, wantExplanation = anthropic.RefusalStopDetailsCategoryCyber, "Not allowed."
			}
			if d := res.StopDetails; d.Category != wantCategory || d.Explanation != wantExplanation {
				t.Errorf("StopDetails = %q, %q, want %q, %q",
					d.Category, d.Explanation, wantCategory, wantExplanation)
			}
		})
	}
}

// S6.41: text from a tool-call turn is not part of the result.
func TestAgent_RunResult_FinalResponseTextOnly(t *testing.T) {
	registry := NewToolRegistry()
	mustRegister(t, registry, Tool{
		Name:    "echo",
		Execute: func(context.Context, json.RawMessage) ([]ToolContent, error) { return TextContent("ok"), nil },
	})
	mock := &mockCompleter{responses: []scriptedResponse{
		{Text: "Let me check.", ToolCalls: []scriptedToolCall{{ID: "t1", Name: "echo", Input: json.RawMessage(`{}`)}}},
		{Text: "Done."},
	}}
	a := NewAgent(mock, registry, Config{Model: subTestModel, MaxTokens: 100})

	res, err := a.Run(context.Background(), "go", nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Text != "Done." {
		t.Errorf("Text = %q, want %q", res.Text, "Done.")
	}
	if res.StopReason != anthropic.StopReasonEndTurn {
		t.Errorf("StopReason = %q, want end_turn", res.StopReason)
	}
}

// S6.41: a hook-substituted message with no stop reason is complete.
func TestAgent_RunResult_SubstitutedMessage(t *testing.T) {
	a := NewAgent(&mockCompleter{}, NewToolRegistry(), Config{Model: subTestModel, MaxTokens: 100})
	a.SetHooks(HookBundle{
		PreLLMCall: PreLLMCallHookFunc(func(context.Context, PreLLMCallEvent) (PreLLMCallDecision, error) {
			return PreLLMCallSubstitute{Message: anthropic.Message{
				Role:    "assistant",
				Content: []anthropic.ContentBlockUnion{{Type: "text", Text: "canned"}},
			}}, nil
		}),
	})
	res, err := a.Run(context.Background(), "go", nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Text != "canned" || res.StopReason != "" || !res.Complete() {
		t.Errorf("result = %+v, want complete %q with no stop reason", res, "canned")
	}
}

// S6.41: a run that fails returns an empty result, even after a turn that
// produced text.
func TestAgent_RunResult_EmptyOnError(t *testing.T) {
	toolTurn := scriptedResponse{
		Text:      "Let me check.",
		ToolCalls: []scriptedToolCall{{ID: "t1", Name: "echo", Input: json.RawMessage(`{}`)}},
	}
	abortOnTurn1 := PreLLMCallHookFunc(func(_ context.Context, ev PreLLMCallEvent) (PreLLMCallDecision, error) {
		if ev.Turn == 1 {
			return PreLLMCallAbort{Reason: errors.New("stop")}, nil
		}
		return PreLLMCallContinue{}, nil
	})
	tests := []struct {
		name  string
		mock  *mockCompleter
		hooks HookBundle
		iters int
	}{
		{name: "API error", mock: &mockCompleter{err: errors.New("api error")}},
		{name: "maximum iterations", mock: &mockCompleter{responses: []scriptedResponse{toolTurn}}, iters: 1},
		{
			name:  "hook abort",
			mock:  &mockCompleter{responses: []scriptedResponse{toolTurn}},
			hooks: HookBundle{PreLLMCall: abortOnTurn1},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			registry := NewToolRegistry()
			mustRegister(t, registry, Tool{
				Name:    "echo",
				Execute: func(context.Context, json.RawMessage) ([]ToolContent, error) { return TextContent("ok"), nil },
			})
			a := NewAgent(tt.mock, registry, Config{Model: subTestModel, MaxTokens: 100, MaxIterations: tt.iters})
			a.SetHooks(tt.hooks)

			res, err := a.Run(context.Background(), "go", nil)
			if err == nil {
				t.Fatal("Run succeeded, want an error")
			}
			if !reflect.DeepEqual(res, RunResult{}) {
				t.Errorf("result = %+v, want empty", res)
			}
		})
	}
}

// S6.42: what the parent model receives for an incomplete sub-agent response,
// through the parent's own loop.
func TestSubAgent_IncompleteResponse(t *testing.T) {
	tests := []struct {
		name     string
		response scriptedResponse
		want     string // whole one-shot tool result
		wantErr  bool
	}{
		{
			name:     "max_tokens",
			response: scriptedResponse{Text: "half an ans", StopReason: anthropic.StopReasonMaxTokens},
			want:     "half an ans\n\n[The sub-agent's response was cut off: max_tokens]",
		},
		{
			name:     "context window",
			response: scriptedResponse{Text: "half an ans", StopReason: anthropic.StopReasonModelContextWindowExceeded},
			want:     "half an ans\n\n[The sub-agent's response was cut off: model_context_window_exceeded]",
		},
		{
			name:     "cut off before any text",
			response: scriptedResponse{Thinking: "hmm", Signature: "sig", StopReason: anthropic.StopReasonMaxTokens},
			want:     "[The sub-agent's response was cut off: max_tokens]",
		},
		{
			name: "refusal with details",
			response: scriptedResponse{
				Text: "I", StopReason: anthropic.StopReasonRefusal,
				StopDetails: anthropic.RefusalStopDetails{Category: "cyber", Explanation: "Not allowed."},
			},
			want:    `sub-agent "helper" did not complete its response: stop reason refusal (category: cyber): Not allowed.`,
			wantErr: true,
		},
		{
			name:     "refusal without details",
			response: scriptedResponse{StopReason: anthropic.StopReasonRefusal, Text: "I"},
			want:     `sub-agent "helper" did not complete its response: stop reason refusal`,
			wantErr:  true,
		},
		{
			name:     "unrecognized",
			response: scriptedResponse{Text: "half", StopReason: "some_future_reason"},
			want:     `sub-agent "helper" did not complete its response: stop reason some_future_reason`,
			wantErr:  true,
		},
	}
	for _, tt := range tests {
		for _, multiTurn := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/multiTurn=%v", tt.name, multiTurn), func(t *testing.T) {
				child := &mockCompleter{responses: []scriptedResponse{tt.response}}
				tool, err := NewSubAgentTool(child, SubAgentDefinition{
					Name: "helper", Description: "d", Model: subTestModel, MultiTurn: multiTurn,
				})
				if err != nil {
					t.Fatalf("NewSubAgentTool: %v", err)
				}
				registry := NewToolRegistry()
				mustRegister(t, registry, tool)
				parent := &mockCompleter{responses: []scriptedResponse{
					{ToolCalls: []scriptedToolCall{{ID: "p1", Name: "helper", Input: json.RawMessage(`{"prompt":"go"}`)}}},
					{Text: "parent done"},
				}}
				a := NewAgent(parent, registry, Config{Model: subTestModel, MaxTokens: 100})

				res, err := a.Run(context.Background(), "delegate", nil)
				if err != nil {
					t.Fatalf("parent Run: %v", err)
				}
				if res.Text != "parent done" {
					t.Errorf("parent Text = %q, want %q", res.Text, "parent done")
				}

				want := tt.want
				// A refused first turn leaves nothing to resume.
				if multiTurn && tt.response.StopReason != anthropic.StopReasonRefusal {
					want += "\n\nsessionId: s1"
				}
				block := messageContent(a.Conversation()[2])[0].OfToolResult
				if got := block.Content[0].OfText.Text; got != want {
					t.Errorf("tool result = %q, want %q", got, want)
				}
				if got := block.IsError.Value; got != tt.wantErr {
					t.Errorf("IsError = %v, want %v", got, tt.wantErr)
				}
			})
		}
	}
}

// S6.42: the handle returned with a cut-off response resumes the same
// sub-agent, so the parent can ask for the rest.
func TestSubAgent_CutOffResponse_Resumes(t *testing.T) {
	child := &mockCompleter{responses: []scriptedResponse{
		{Text: "half", StopReason: anthropic.StopReasonMaxTokens},
		{Text: "the rest"},
	}}
	tool, err := NewSubAgentTool(child, SubAgentDefinition{
		Name: "helper", Description: "d", Model: subTestModel, MultiTurn: true,
	})
	if err != nil {
		t.Fatalf("NewSubAgentTool: %v", err)
	}
	first, err := callSubAgent(t, tool, `{"prompt":"go"}`, nil, nil)
	if err != nil {
		t.Fatalf("Execute 1: %v", err)
	}
	id := parseSessionID(t, first)
	second, err := callSubAgent(t, tool, `{"prompt":"continue","session_id":"`+id+`"}`, nil, nil)
	if err != nil {
		t.Fatalf("Execute 2: %v", err)
	}
	if want := "the rest\n\nsessionId: " + id; second != want {
		t.Errorf("second result = %q, want %q", second, want)
	}
	if n := len(child.capturedRequests[1].Messages); n != 3 {
		t.Errorf("resumed request has %d messages, want 3", n)
	}
}
