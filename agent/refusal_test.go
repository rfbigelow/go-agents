package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

// S6.45: a refused turn is reported in the result but not kept, while the
// turns completed before it are.
func TestAgent_RefusedTurnNotKept(t *testing.T) {
	refusals := map[string]scriptedResponse{
		"before output": {},
		"partway":       {Text: "Sure, fir"},
		"after a tool call": {
			Text:      "Sure, fir",
			ToolCalls: []scriptedToolCall{{ID: "t9", Name: "echo", Input: json.RawMessage(`{}`)}},
		},
	}
	starts := map[string][]anthropic.MessageParam{
		"empty":    nil,
		"answered": {userText("q1"), assistantText("a1")},
		"pending":  pendingHistory(),
	}
	for refusalName, refusal := range refusals {
		refusal.StopReason = anthropic.StopReasonRefusal
		refusal.StopDetails = anthropic.RefusalStopDetails{Category: "cyber", Explanation: "Not allowed."}
		refusal.InputTokens = 1000
		for startName, start := range starts {
			for _, afterTool := range []bool{false, true} {
				name := refusalName + "/" + startName + "/first turn"
				if afterTool {
					name = refusalName + "/" + startName + "/after a tool turn"
				}
				t.Run(name, func(t *testing.T) {
					runs := 0
					reg := echoRegistry(t, &runs)
					var steps []func() (scriptedResponse, error)
					want, wantRuns, wantSize := start, 0, int64(0)
					if afterTool {
						steps = append(steps, callTool("t1"))
						want = append(withUserText(start, "go"),
							anthropic.NewAssistantMessage(anthropic.NewToolUseBlock("t1", json.RawMessage(`{}`), "echo")),
							anthropic.NewUserMessage(anthropic.NewToolResultBlock("t1", "ok", false)))
						wantRuns, wantSize = 1, 100
					}
					steps = append(steps, respond(refusal), respond(scriptedResponse{Text: "hello"}))
					c := &stepCompleter{steps: steps}
					var logs bytes.Buffer
					cfg := Config{
						Model: subTestModel, DisablePromptCaching: true,
						Logger: slog.New(slog.NewTextHandler(&logs, nil)),
					}
					a, err := NewAgentWithHistory(c, reg, cfg, start)
					if err != nil {
						t.Fatal(err)
					}

					res, err := a.Run(context.Background(), "go", nil)
					if err != nil {
						t.Fatalf("Run: %v", err)
					}
					if res.Text != refusal.Text || res.StopReason != anthropic.StopReasonRefusal ||
						res.StopDetails.Category != "cyber" || res.Complete() {
						t.Errorf("result = %+v, want the refusal", res)
					}
					if runs != wantRuns {
						t.Errorf("tool ran %d times, want %d", runs, wantRuns)
					}
					if !strings.Contains(logs.String(), "refused turn not kept") {
						t.Error("no warning logged")
					}
					if got := a.lastCallInputTokens; got != wantSize {
						t.Errorf("conversation size = %d, want %d", got, wantSize)
					}
					if got := a.Usage().LastRun.InputTokens; got != 1000+wantSize {
						t.Errorf("last run input tokens = %d, want %d", got, 1000+wantSize)
					}

					got := a.Conversation()
					if len(got) != len(want) || len(got) > 0 && messagesJSON(t, got) != messagesJSON(t, want) {
						t.Fatalf("conversation = %s\nwant %s", messagesJSON(t, got), messagesJSON(t, want))
					}
					if g, w := a.CanContinue(), endsWithPendingToolResults(want); g != w {
						t.Errorf("CanContinue = %v, want %v", g, w)
					}
					if _, err := NewAgentWithHistory(c, reg, cfg, got); err != nil {
						t.Errorf("resuming: %v", err)
					}

					if _, err := a.Run(context.Background(), "next", nil); err != nil {
						t.Fatalf("following Run: %v", err)
					}
					req := c.requests()[len(steps)-1].Messages
					assertAlternates(t, req)
					if g, w := messagesJSON(t, req), messagesJSON(t, withUserText(want, "next")); g != w {
						t.Errorf("following request = %s\nwant %s", g, w)
					}
				})
			}
		}
	}
}
