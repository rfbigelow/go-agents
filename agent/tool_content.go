package agent

import (
	"fmt"
	"slices"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/packages/param"
)

// ToolContent is one content block of a tool result: text, an image, a
// document or a search result (S2.5). It is the SDK's native type, so
// construct it by setting one of its variants:
//
//	agent.ToolContent{OfImage: &anthropic.ImageBlockParam{Source: ...}}
//
// Limits that the library does not check are the application's
// responsibility, such as image size, supported media types, the same
// citation setting on all search results, and the API's maximum number of
// cache control breakpoints. A tool turn is kept when the next LLM call
// fails, so content the API rejects makes every later call fail too.
type ToolContent = anthropic.ToolResultBlockParamContentUnion

// TextContent returns the content of a plain text tool result (S3.2).
func TextContent(text string) []ToolContent {
	return []ToolContent{{OfText: &anthropic.TextBlockParam{Text: text}}}
}

// Text returns the result's text blocks, joined by newlines. It leaves out
// every other block, including the text inside search results and documents,
// so a hook that enforces a policy should look at Content instead.
func (r ToolResult) Text() string {
	var texts []string
	for _, c := range r.Content {
		if c.OfText != nil {
			texts = append(texts, c.OfText.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// block converts the result to the block sent to the API.
func (r ToolResult) block() anthropic.ContentBlockParamUnion {
	b := anthropic.ToolResultBlockParam{ToolUseID: r.ID, Content: r.Content}
	if r.IsError {
		b.IsError = anthropic.Bool(true)
	}
	return anthropic.ContentBlockParamUnion{OfToolResult: &b}
}

// sendable returns r with content that satisfies the rules of S2.5, and a
// description of the correction, or "" if none was needed. The API would
// reject the original, and with it every later request of the conversation.
// r and its content are not modified.
func (r ToolResult) sendable() (ToolResult, string) {
	if r.IsError {
		return r.withTextOnly()
	}
	searchResults := 0
	for i, c := range r.Content {
		if param.IsOmitted(c) {
			return r.invalid(fmt.Sprintf("content block %d has no type set", i))
		}
		if c.OfSearchResult != nil {
			searchResults++
		}
	}
	if searchResults > 0 && searchResults < len(r.Content) {
		return r.invalid("search results can't be mixed with other types of content")
	}
	// The conversation keeps the result, so don't share the tool's slice.
	r.Content = slices.Clone(r.Content)
	return r, ""
}

// withTextOnly removes the blocks that an error result can't contain and
// tells the model about it.
func (r ToolResult) withTextOnly() (ToolResult, string) {
	kept := make([]ToolContent, 0, len(r.Content)+1)
	var removed []string
	for _, c := range r.Content {
		if c.OfText != nil {
			kept = append(kept, c)
		} else {
			removed = append(removed, contentType(c))
		}
	}
	r.Content = kept
	if len(removed) == 0 {
		return r, ""
	}
	correction := "removed from this error result, which can only contain text: " + strings.Join(removed, ", ")
	r.Content = append(r.Content, TextContent("["+correction+"]")...)
	return r, correction
}

// invalid replaces a result whose content can't be sent with an error result.
func (r ToolResult) invalid(reason string) (ToolResult, string) {
	r.IsError = true
	r.Content = TextContent("invalid tool result: " + reason)
	return r, reason
}

// contentType names the type of a content block for the model.
func contentType(c ToolContent) string {
	switch {
	case c.OfText != nil:
		return "text"
	case c.OfImage != nil:
		return "image"
	case c.OfDocument != nil:
		return "document"
	case c.OfSearchResult != nil:
		return "search result"
	case c.OfToolReference != nil:
		return "tool reference"
	case c.OfBrowserState != nil:
		return "browser state"
	}
	return "unknown content"
}

// transcript renders a content block as text for a summary request (S2.21):
// the text it has, or a placeholder that names its type.
func transcript(c ToolContent) string {
	switch {
	case c.OfText != nil:
		return c.OfText.Text
	case c.OfSearchResult != nil:
		texts := make([]string, len(c.OfSearchResult.Content))
		for i, t := range c.OfSearchResult.Content {
			texts[i] = t.Text
		}
		return fmt.Sprintf("[search result %q from %s: %s]",
			c.OfSearchResult.Title, c.OfSearchResult.Source, strings.Join(texts, "\n"))
	case c.OfDocument != nil:
		label := "document"
		if title := c.OfDocument.Title.Or(""); title != "" {
			label = fmt.Sprintf("document %q", title)
		}
		if src := c.OfDocument.Source.OfText; src != nil {
			return fmt.Sprintf("[%s: %s]", label, src.Data)
		}
		return "[" + label + "]"
	}
	return "[" + contentType(c) + "]"
}
