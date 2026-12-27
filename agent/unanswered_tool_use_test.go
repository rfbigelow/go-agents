package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

// S6.40: a response that ends the run with tool calls that were not run is
// committed without them, so the conversation can continue and resume.
func TestAgent_ToolCallNotRun(t *testing.T) {
	call := scriptedToolCall{ID: "t1", Name: "echo", Input: json.RawMessage(`{}`)}
	tests := []struct {
		name     string
		response scriptedResponse
		want     []string // committed blocks as "type:text"
	}{
		{
			name:     "only a tool call",
			response: scriptedResponse{ToolCalls: []scriptedToolCall{call}, StopReason: anthropic.StopReasonMaxTokens},
			want:     []string{"text:" + emptyMessagePlaceholder},
		},
		{
			name: "text and several calls",
			response: scriptedResponse{
				Text:       "Working on it.",
				ToolCalls:  []scriptedToolCall{call, {ID: "t2", Name: "echo", Input: json.RawMessage(`{}`)}},
				StopReason: anthropic.StopReasonPauseTurn,
			},
			want: []string{"text:Working on it."},
		},
		{
			name: "thinking and a tool call",
			response: scriptedResponse{
				Thinking: "hmm", Signature: "sig",
				ToolCalls:  []scriptedToolCall{call},
				StopReason: anthropic.StopReasonMaxTokens,
			},
			want: []string{"thinking:hmm"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			registry := NewToolRegistry()
			ran := false
			if err := registry.Register(Tool{
				Name: "echo",
				Execute: func(context.Context, json.RawMessage) ([]ToolContent, error) {
					ran = true
					return TextContent(""), nil
				},
			}); err != nil {
				t.Fatal(err)
			}
			var logs bytes.Buffer
			mock := &mockCompleter{responses: []scriptedResponse{tt.response, {Text: "hello"}}}
			a := NewAgent(mock, registry, Config{
				Model:  "claude-opus-5-6",
				Logger: slog.New(slog.NewTextHandler(&logs, nil)),
			})

			if _, err := a.Run(context.Background(), "go", nil); err != nil {
				t.Fatalf("first Run: %v", err)
			}
			if ran {
				t.Error("tool ran")
			}
			if !strings.Contains(logs.String(), "level=WARN") {
				t.Error("no warning logged")
			}
			var got []string
			for _, b := range messageContent(a.Conversation()[1]) {
				switch {
				case b.OfText != nil:
					got = append(got, "text:"+b.OfText.Text)
				case b.OfThinking != nil:
					got = append(got, "thinking:"+b.OfThinking.Thinking)
				default:
					got = append(got, "other")
				}
			}
			if fmt.Sprint(got) != fmt.Sprint(tt.want) {
				t.Errorf("committed blocks = %q, want %q", got, tt.want)
			}

			if _, err := a.Run(context.Background(), "again", nil); err != nil {
				t.Fatalf("second Run: %v", err)
			}
			for i, m := range mock.capturedRequests[1].Messages {
				if ids := toolUseIDs(m); len(ids) > 0 {
					t.Errorf("second request: message %d has unanswered tool_use %v", i, ids)
				}
			}
			if _, err := NewAgentWithHistory(mock, registry, Config{}, a.Conversation()); err != nil {
				t.Errorf("resuming: %v", err)
			}
		})
	}
}

// A stream whose events can't be assembled into a message must fail the
// call rather than yield a partial message.
func TestAnthropicCompleter_AccumulateError(t *testing.T) {
	server, client := newTestServer(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		// Skip content block 0.
		fmt.Fprint(w, strings.ReplaceAll(sseResponse("Hello"), `"index":0`, `"index":1`))
	})
	defer server.Close()

	stream, err := NewAnthropicCompleter(client).Complete(context.Background(), CompletionRequest{
		Model: "claude-opus-5-6", MaxTokens: 100,
		Messages: []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock("hi"))},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	for stream.Next() {
	}
	if stream.Err() == nil {
		t.Error("Err() = nil, want an accumulation error")
	}
	if stream.Next() {
		t.Error("Next() = true after an error")
	}
}
