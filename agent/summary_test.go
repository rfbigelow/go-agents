package agent

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

// incompleteSummaries are summary responses that must not replace history.
func incompleteSummaries() map[string]scriptedResponse {
	responses := map[string]scriptedResponse{
		"refused partway": {
			Text: "The user wan", StopReason: anthropic.StopReasonRefusal,
			StopDetails: anthropic.RefusalStopDetails{Category: "cyber", Explanation: "Not allowed."},
		},
		"refused before output": {StopReason: anthropic.StopReasonRefusal},
		"cut off":               {Text: "The user wan", StopReason: anthropic.StopReasonMaxTokens},
		"unrecognized":          {Text: "The user wan", StopReason: "some_future_reason"},
		"no text":               {},
	}
	for name, r := range responses {
		r.InputTokens, r.OutputTokens = 200, 40
		responses[name] = r
	}
	return responses
}

func newSummaryAgent(t *testing.T, c Completer, reg *ToolRegistry, logs *bytes.Buffer, cc CompactionConfig) *Agent {
	t.Helper()
	a, err := NewAgentWithHistory(c, reg, Config{
		Model: subTestModel, DisablePromptCaching: true,
		Logger: slog.New(slog.NewTextHandler(logs, nil)),
	}, toolTurnHistory())
	if err != nil {
		t.Fatal(err)
	}
	cc.Strategy = &HybridSummarizationStrategy{KeepTurns: 1}
	cc.Archive = func([]anthropic.MessageParam) { t.Error("history was archived") }
	a.SetCompaction(cc)
	return a
}

// S6.46: a manual compaction without a complete summary is an error that
// leaves the history alone and still counts the call's usage.
func TestIncompleteSummary_Manual(t *testing.T) {
	for name, response := range incompleteSummaries() {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			c := &mockCompleter{responses: []scriptedResponse{response}}
			a := newSummaryAgent(t, c, NewToolRegistry(), &logs, CompactionConfig{})

			err := a.Compact(context.Background())
			if !errors.Is(err, ErrNoSummary) {
				t.Fatalf("Compact error = %v, want ErrNoSummary", err)
			}
			if !strings.Contains(err.Error(), string(response.StopReason)) ||
				!strings.Contains(err.Error(), response.StopDetails.Explanation) {
				t.Errorf("error %q does not say why", err)
			}
			if g, w := messagesJSON(t, a.Conversation()), messagesJSON(t, toolTurnHistory()); g != w {
				t.Errorf("history changed to %s", g)
			}
			if u := a.Usage().Cumulative; u.InputTokens != 200 || u.OutputTokens != 40 {
				t.Errorf("usage = %+v, want the summary call's", u)
			}
		})
	}
}

// S6.46: a run whose proactive compaction gets no complete summary goes on
// with the full history, and asks for a summary only once.
func TestIncompleteSummary_Proactive(t *testing.T) {
	for name, response := range incompleteSummaries() {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			var toolRuns int
			c := &stepCompleter{steps: []func() (scriptedResponse, error){
				respond(response), // summary
				callTool("t1"),    // leaves usage above the threshold
				respond(scriptedResponse{Text: "done", InputTokens: 100}),
				respond(response), // summary for the next run
				respond(scriptedResponse{Text: "next"}),
			}}
			a := newSummaryAgent(t, c, echoRegistry(t, &toolRuns), &logs, CompactionConfig{TokenThreshold: 50})
			a.lastCallInputTokens = 100

			res, err := a.Run(context.Background(), "go", nil)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if res.Text != "done" || toolRuns != 1 {
				t.Errorf("result = %+v after %d tool runs", res, toolRuns)
			}
			if n := len(c.requests()); n != 3 {
				t.Fatalf("%d requests, want a summary and two turns", n)
			}
			if g, w := messagesJSON(t, c.requests()[1].Messages), messagesJSON(t, withUserText(toolTurnHistory(), "go")); g != w {
				t.Errorf("request = %s\nwant the full history", g)
			}
			if n := strings.Count(logs.String(), "proactive compaction skipped"); n != 1 {
				t.Errorf("logged %d warnings, want 1", n)
			}
			if got := a.Usage().LastRun.InputTokens; got != 400 {
				t.Errorf("last run input tokens = %d, want 400", got)
			}

			// The next run tries again.
			if res, err := a.Run(context.Background(), "more", nil); err != nil || res.Text != "next" {
				t.Errorf("following Run = %+v, %v", res, err)
			}
			if n := len(c.requests()); n != 5 {
				t.Errorf("%d requests after the second run, want 5", n)
			}
		})
	}
}

// S6.46: when the request overflows and no summary can be had, the overflow
// error reaches the caller and the history is unchanged.
func TestIncompleteSummary_Reactive(t *testing.T) {
	for name, response := range incompleteSummaries() {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			c := &overflowNCompleter{failCalls: 1, inner: mockCompleter{responses: []scriptedResponse{response}}}
			a := newSummaryAgent(t, c, NewToolRegistry(), &logs, CompactionConfig{})

			_, err := a.Run(context.Background(), "go", nil)
			if !isContextOverflow(err) {
				t.Fatalf("Run error = %v, want the overflow error", err)
			}
			if c.calls != 2 {
				t.Errorf("%d calls, want the request and the summary", c.calls)
			}
			if g, w := messagesJSON(t, a.Conversation()), messagesJSON(t, toolTurnHistory()); g != w {
				t.Errorf("history changed to %s", g)
			}
		})
	}
}
