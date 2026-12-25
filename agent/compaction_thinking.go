package agent

import (
	"encoding/json"
	"fmt"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

// removedThinkingPlaceholder stands in for the content of an assistant
// message that held nothing but thinking, since the API rejects empty
// content and dropping the message would break alternation.
const removedThinkingPlaceholder = "[no visible response]"

// withoutThinking returns msgs with the thinking and redacted_thinking
// blocks of every assistant message removed. The input, whose messages
// may be shared with the application, is not modified.
func withoutThinking(msgs []anthropic.MessageParam) []anthropic.MessageParam {
	out := make([]anthropic.MessageParam, len(msgs))
	for i, m := range msgs {
		out[i] = m
		if messageRole(m) != roleAssistant {
			continue
		}
		content := messageContent(m)
		kept := make([]anthropic.ContentBlockParamUnion, 0, len(content))
		for _, b := range content {
			if b.OfThinking == nil && b.OfRedactedThinking == nil {
				kept = append(kept, b)
			}
		}
		if len(kept) == len(content) {
			continue
		}
		if len(kept) == 0 {
			kept = append(kept, anthropic.NewTextBlock(removedThinkingPlaceholder))
		}
		out[i] = withContent(m, kept)
	}
	return out
}

// dropStaleThinking returns msgs without thinking blocks, for use once
// compaction has changed what precedes them (S2.18): models with
// preserved thinking reject a block whose prefix differs from the one
// that produced it. Histories under thinking type "enabled" are returned
// unchanged. Models accepting that mode don't check the prefix, and they
// require the thinking of a tool-use turn in progress (S2.9).
func (a *Agent) dropStaleThinking(msgs []anthropic.MessageParam) []anthropic.MessageParam {
	if t := a.config.Thinking; t != nil && t.Type == "enabled" {
		return msgs
	}
	return withoutThinking(msgs)
}

// setRequestView records which view of the conversation the next request
// carries: "" for the full committed history, or a transientViewKey.
// Thinking produced under one view is invalid under any other, so
// changing views removes the thinking blocks accumulated so far from the
// committed history. Its messages and their other content are untouched.
func (a *Agent) setRequestView(key string) {
	if key == a.requestView {
		return
	}
	a.requestView = key
	a.conversation.Replace(a.dropStaleThinking(a.conversation.Messages()))
}

// transientViewKey identifies the view produced by a transient
// compaction. Views with equal keys share a prefix.
func transientViewKey(res CompactionResult) (string, error) {
	replacement, err := json.Marshal(res.Replacement)
	if err != nil {
		return "", fmt.Errorf("compaction: encoding replacement: %w", err)
	}
	return fmt.Sprintf("%d:%s", res.Cut, replacement), nil
}
