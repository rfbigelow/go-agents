package agent

import "github.com/anthropics/anthropic-sdk-go/v2"

// Role names as reported by messageRole.
const (
	roleUser      = "user"
	roleAssistant = "assistant"
)

// emptyMessagePlaceholder stands in for the content of an assistant
// message whose every block was removed: thinking by compaction (S2.18),
// or tool calls that were never run (S2.6). Dropping the message instead
// would break alternation.
const emptyMessagePlaceholder = "[no visible response]"

// messageRole returns the role of m, or "" when no role variant is set.
func messageRole(m anthropic.MessageParam) string {
	if r := m.GetRole(); r != nil {
		return *r
	}
	return ""
}

// messageContent returns the content blocks of a user or assistant
// message. System messages carry text blocks only and are not part of a
// conversation history, so they and unset messages yield nil.
func messageContent(m anthropic.MessageParam) []anthropic.ContentBlockParamUnion {
	switch {
	case m.OfUser != nil:
		return m.OfUser.Content
	case m.OfAssistant != nil:
		return m.OfAssistant.Content
	}
	return nil
}

// withContent returns a copy of m carrying blocks in place of its content.
// The role variant is reallocated rather than mutated, because copies of
// a MessageParam share the variant they point to.
func withContent(m anthropic.MessageParam, blocks []anthropic.ContentBlockParamUnion) anthropic.MessageParam {
	switch {
	case m.OfUser != nil:
		return anthropic.NewUserMessage(blocks...)
	case m.OfAssistant != nil:
		return anthropic.NewAssistantMessage(blocks...)
	}
	return m
}

// withoutToolUse returns m without its tool_use blocks, and the number
// removed. It is for a response that ended before its calls could be run
// (S2.6): the API rejects a tool_use with no tool_result, and a call cut
// off partway may have incomplete arguments. The other blocks, thinking
// included, are kept. m is not modified.
func withoutToolUse(m anthropic.MessageParam) (anthropic.MessageParam, int) {
	content := messageContent(m)
	kept := make([]anthropic.ContentBlockParamUnion, 0, len(content))
	for _, b := range content {
		if b.OfToolUse == nil {
			kept = append(kept, b)
		}
	}
	removed := len(content) - len(kept)
	if removed == 0 {
		return m, 0
	}
	if len(kept) == 0 {
		kept = append(kept, anthropic.NewTextBlock(emptyMessagePlaceholder))
	}
	return withContent(m, kept), removed
}

// endsWithPendingToolResults reports whether the last of msgs is a user
// message holding only tool_result blocks: the tools have run, but the
// model has not responded to them (S2.6).
func endsWithPendingToolResults(msgs []anthropic.MessageParam) bool {
	if len(msgs) == 0 {
		return false
	}
	last := msgs[len(msgs)-1]
	content := messageContent(last)
	if messageRole(last) != roleUser || len(content) == 0 {
		return false
	}
	for _, b := range content {
		if b.OfToolResult == nil {
			return false
		}
	}
	return true
}

// withUserText returns msgs with text added as the user's next message. If
// msgs ends with pending tool results, the text joins them in the same
// message: roles must alternate, and the API requires the results to come
// first (S2.6). msgs is not modified.
func withUserText(msgs []anthropic.MessageParam, text string) []anthropic.MessageParam {
	out := make([]anthropic.MessageParam, len(msgs), len(msgs)+1)
	copy(out, msgs)
	block := anthropic.NewTextBlock(text)
	if !endsWithPendingToolResults(msgs) {
		return append(out, anthropic.NewUserMessage(block))
	}
	last := out[len(out)-1]
	results := messageContent(last)
	blocks := make([]anthropic.ContentBlockParamUnion, 0, len(results)+1)
	blocks = append(append(blocks, results...), block)
	out[len(out)-1] = withContent(last, blocks)
	return out
}
