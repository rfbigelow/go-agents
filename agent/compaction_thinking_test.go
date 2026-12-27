package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

// prefixCheckCompleter models the Messages API's prefix check on models
// with preserved thinking: every response opens with a thinking block
// whose signature fingerprints the request that produced it, and a
// request replaying a block whose prefix has since changed, or whose
// previous thinking block is missing, is rejected.
type prefixCheckCompleter struct {
	inner mockCompleter
	// prev maps an issued signature to the thinking signature before it.
	prev map[string]string
}

func (c *prefixCheckCompleter) Complete(ctx context.Context, req CompletionRequest) (*EventStream, error) {
	last := ""
	for i, m := range req.Messages {
		for _, b := range messageContent(m) {
			if b.OfThinking == nil {
				continue
			}
			sig := b.OfThinking.Signature
			if !strings.HasPrefix(sig, prefixFingerprint(req, i)+"/") {
				return nil, fmt.Errorf("messages.%d: the block is bound to a different conversation", i)
			}
			if last != "" && c.prev[sig] != last {
				return nil, fmt.Errorf("messages.%d: an earlier thinking block is missing", i)
			}
			last = sig
		}
	}
	if c.inner.call < len(c.inner.responses) {
		sig := fmt.Sprintf("%s/%d", prefixFingerprint(req, len(req.Messages)), c.inner.call)
		if c.prev == nil {
			c.prev = make(map[string]string)
		}
		c.prev[sig] = last
		c.inner.responses[c.inner.call].Signature = sig
	}
	return c.inner.Complete(ctx, req)
}

// prefixFingerprint hashes what the prefix check compares: the system
// prompt, tools, and the first n messages, ignoring thinking blocks and
// cache_control markers.
func prefixFingerprint(req CompletionRequest, n int) string {
	var scrub func(v any) any
	scrub = func(v any) any {
		switch v := v.(type) {
		case map[string]any:
			delete(v, "cache_control")
			for k := range v {
				v[k] = scrub(v[k])
			}
		case []any:
			kept := []any{}
			for _, e := range v {
				if m, ok := e.(map[string]any); ok && (m["type"] == "thinking" || m["type"] == "redacted_thinking") {
					continue
				}
				kept = append(kept, scrub(e))
			}
			return kept
		}
		return v
	}
	data, err := json.Marshal([]any{req.System, req.Tools, req.Messages[:n]})
	if err != nil {
		panic(err)
	}
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		panic(err)
	}
	if data, err = json.Marshal(scrub(v)); err != nil {
		panic(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func countThinking(msgs []anthropic.MessageParam) int {
	n := 0
	for _, m := range msgs {
		for _, b := range messageContent(m) {
			if b.OfThinking != nil || b.OfRedactedThinking != nil {
				n++
			}
		}
	}
	return n
}

func noopRegistry(t *testing.T) *ToolRegistry {
	t.Helper()
	r := NewToolRegistry()
	if err := r.Register(Tool{
		Name:    "noop",
		Execute: func(context.Context, json.RawMessage) ([]ToolContent, error) { return TextContent("ok"), nil },
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	return r
}

func toolTurn(id string, inputTokens int64) scriptedResponse {
	return scriptedResponse{
		InputTokens: inputTokens,
		ToolCalls:   []scriptedToolCall{{ID: id, Name: "noop", Input: json.RawMessage(`{}`)}},
	}
}

// S6.36: with every provided strategy, requests sent after a compaction
// — in the same run, in later runs, and after resuming from the
// persisted history — replay no thinking block whose prefix changed.
// The scripted usage crosses the threshold mid-run, so the in-flight
// turn's own blocks are covered too, and drops below it afterwards, so
// a transient strategy alternates between compacted and full views.
func TestCompaction_ThinkingPassesPrefixCheck(t *testing.T) {
	strategies := map[string]CompactionStrategy{
		"hybrid":            &HybridSummarizationStrategy{KeepTurns: 1},
		"sliding committed": &SlidingWindowStrategy{KeepTurns: 1, Commit: true},
		"sliding transient": &SlidingWindowStrategy{KeepTurns: 1},
	}
	for name, strategy := range strategies {
		t.Run(name, func(t *testing.T) {
			c := &prefixCheckCompleter{}
			cfg := Config{Model: "claude-opus-5-6", MaxTokens: 100, System: "sys"}
			reg := noopRegistry(t)
			a := NewAgent(c, reg, cfg)
			run := func(a *Agent, msg string, script ...scriptedResponse) {
				t.Helper()
				c.inner.responses = append(c.inner.responses[:c.inner.call], script...)
				if _, err := a.Run(context.Background(), msg, nil); err != nil {
					t.Fatalf("Run(%q): %v", msg, err)
				}
			}
			run(a, "u1", scriptedResponse{Text: "a1"})
			run(a, "u2", toolTurn("t1", 10), scriptedResponse{Text: "a2"})
			if got := countThinking(a.Conversation()); got != 3 {
				t.Fatalf("setup: %d thinking blocks, want 3", got)
			}

			a.SetCompaction(CompactionConfig{Strategy: strategy, TokenThreshold: 100})
			script := []scriptedResponse{toolTurn("t2", 150)} // crosses the threshold mid-run
			if name == "hybrid" {
				script = append(script, scriptedResponse{Text: "summary"})
			}
			script = append(script, toolTurn("t3", 10), toolTurn("t4", 10), scriptedResponse{Text: "a3"})
			run(a, "u3", script...)
			run(a, "u4", scriptedResponse{Text: "a4"})

			resumed, err := NewAgentWithHistory(c, reg, cfg, a.Conversation())
			if err != nil {
				t.Fatalf("NewAgentWithHistory: %v", err)
			}
			run(resumed, "u5", scriptedResponse{Text: "a5"})
			if c.inner.call != len(c.inner.responses) {
				t.Fatalf("consumed %d of %d scripted responses", c.inner.call, len(c.inner.responses))
			}
			// Thinking produced since the compaction is still kept.
			if countThinking(resumed.Conversation()) == 0 {
				t.Fatal("thinking produced after the compaction was dropped")
			}
		})
	}
}

// S6.36: a run that ends right after a transiently-compacted request
// leaves committed history that a resumed Agent can send in full.
func TestCompaction_TransientHistoryResumable(t *testing.T) {
	c := &prefixCheckCompleter{inner: mockCompleter{responses: []scriptedResponse{
		{Text: "a1"}, {Text: "a2", InputTokens: 150}, {Text: "a3"}, {Text: "a4"},
	}}}
	cfg := Config{Model: "claude-opus-5-6", MaxTokens: 100}
	a := NewAgent(c, NewToolRegistry(), cfg)
	a.SetCompaction(CompactionConfig{Strategy: &SlidingWindowStrategy{KeepTurns: 1}, TokenThreshold: 100})
	for _, msg := range []string{"u1", "u2", "u3"} {
		if _, err := a.Run(context.Background(), msg, nil); err != nil {
			t.Fatalf("Run(%q): %v", msg, err)
		}
	}
	if got := len(c.inner.capturedRequests[2].Messages); got != 3 {
		t.Fatalf("third request carried %d messages, want 3 (compacted view)", got)
	}
	resumed, err := NewAgentWithHistory(c, NewToolRegistry(), cfg, a.Conversation())
	if err != nil {
		t.Fatalf("NewAgentWithHistory: %v", err)
	}
	if _, err := resumed.Run(context.Background(), "u4", nil); err != nil {
		t.Fatalf("resumed Run: %v", err)
	}
}

// S6.36: manual Compact leaves a history the next run can send, and
// archives the replaced prefix with its thinking blocks intact.
func TestCompaction_ManualThinking(t *testing.T) {
	c := &prefixCheckCompleter{inner: mockCompleter{responses: []scriptedResponse{
		{Text: "a1"}, {Text: "a2"}, {Text: "a3"},
	}}}
	a := NewAgent(c, NewToolRegistry(), Config{Model: "claude-opus-5-6", MaxTokens: 100})
	var archived []anthropic.MessageParam
	a.SetCompaction(CompactionConfig{
		Strategy: &SlidingWindowStrategy{KeepTurns: 1},
		Archive:  func(p []anthropic.MessageParam) { archived = p },
	})
	for _, msg := range []string{"u1", "u2"} {
		if _, err := a.Run(context.Background(), msg, nil); err != nil {
			t.Fatalf("Run(%q): %v", msg, err)
		}
	}
	before := a.Conversation()
	if err := a.Compact(context.Background()); err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if got := countThinking(archived); got != 1 {
		t.Fatalf("archived prefix has %d thinking blocks, want 1", got)
	}
	if got := countThinking(before); got != 2 {
		t.Fatalf("compaction mutated an earlier Conversation result: %d thinking blocks, want 2", got)
	}
	if _, err := a.Run(context.Background(), "u3", nil); err != nil {
		t.Fatalf("Run after Compact: %v", err)
	}
}

// S6.36: under thinking type "enabled" a retained tool-use turn keeps
// its thinking blocks verbatim, because models accepting that mode
// require them and don't check their prefix (S2.9).
func TestCompaction_EnabledThinkingKept(t *testing.T) {
	mock := &mockCompleter{responses: []scriptedResponse{
		{Text: "a1", Signature: "s1"},
		{ToolCalls: toolTurn("t1", 0).ToolCalls, Signature: "s2", InputTokens: 150},
		{Text: "a2", Signature: "s3"},
	}}
	a := NewAgent(mock, noopRegistry(t), Config{
		Model: "claude-opus-4-5", MaxTokens: 100, Thinking: &ThinkingConfig{Type: "enabled"},
	})
	a.SetCompaction(CompactionConfig{
		Strategy:       &testStrategy{committed: true, cut: 2},
		TokenThreshold: 100,
	})
	for _, msg := range []string{"u1", "u2"} {
		if _, err := a.Run(context.Background(), msg, nil); err != nil {
			t.Fatalf("Run(%q): %v", msg, err)
		}
	}
	req := mock.capturedRequests[2]
	if len(req.Messages) != 3 {
		t.Fatalf("compacted request carried %d messages, want 3", len(req.Messages))
	}
	b := messageContent(req.Messages[1])[0]
	if b.OfThinking == nil || b.OfThinking.Signature != "s2" {
		t.Fatal("tool-use turn in progress lost its thinking block")
	}
}

func TestWithoutThinking(t *testing.T) {
	in := []anthropic.MessageParam{
		userText("u"),
		anthropic.NewAssistantMessage(
			anthropic.NewThinkingBlock("sig", "hmm"),
			anthropic.NewRedactedThinkingBlock("data"),
			anthropic.NewToolUseBlock("t1", map[string]any{}, "noop"),
		),
		anthropic.NewUserMessage(anthropic.NewToolResultBlock("t1", "ok", false)),
		anthropic.NewAssistantMessage(anthropic.NewThinkingBlock("sig", "cut off")),
	}
	out := withoutThinking(in)
	if got := countThinking(out); got != 0 {
		t.Fatalf("%d thinking blocks left", got)
	}
	if got := countThinking(in); got != 3 {
		t.Fatalf("input modified: %d thinking blocks, want 3", got)
	}
	if c := messageContent(out[1]); len(c) != 1 || c[0].OfToolUse == nil {
		t.Fatalf("tool_use not preserved: %+v", c)
	}
	if c := messageContent(out[3]); len(c) != 1 || c[0].OfText == nil || c[0].OfText.Text == "" {
		t.Fatalf("thinking-only message must keep non-empty content: %+v", c)
	}
	if err := validateHistory(out); err != nil {
		t.Fatalf("result violates resumption invariants: %v", err)
	}
}
