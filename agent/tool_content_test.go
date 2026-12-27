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

const (
	testImageData = "aW1hZ2UtYnl0ZXM="
	testPDFData   = "cGRmLWJ5dGVz"
)

func imageContent() ToolContent {
	return ToolContent{OfImage: &anthropic.ImageBlockParam{Source: anthropic.ImageBlockParamSourceUnion{
		OfBase64: &anthropic.Base64ImageSourceParam{Data: testImageData, MediaType: "image/png"},
	}}}
}

func pdfContent(title string) ToolContent {
	doc := &anthropic.DocumentBlockParam{Source: anthropic.DocumentBlockParamSourceUnion{
		OfBase64: &anthropic.Base64PDFSourceParam{Data: testPDFData},
	}}
	if title != "" {
		doc.Title = anthropic.String(title)
	}
	return ToolContent{OfDocument: doc}
}

func textDocContent() ToolContent {
	return ToolContent{OfDocument: &anthropic.DocumentBlockParam{
		Title:  anthropic.String("Notes"),
		Source: anthropic.DocumentBlockParamSourceUnion{OfText: &anthropic.PlainTextSourceParam{Data: "doc body"}},
	}}
}

func searchContent() ToolContent {
	return ToolContent{OfSearchResult: &anthropic.SearchResultBlockParam{
		Source: "kb://1", Title: "Timeouts",
		Content: []anthropic.TextBlockParam{{Text: "default is 30s"}},
	}}
}

func toJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b)
}

// runTools runs an agent whose first response calls every tool in outputs
// (named t0, t1, ...) and whose second is final. It returns the agent, the
// completer, and the tool_result blocks of the second request.
func runTools(t *testing.T, hooks HookBundle, logs *bytes.Buffer, outputs ...[]ToolContent) (*Agent, *mockCompleter, []*anthropic.ToolResultBlockParam) {
	t.Helper()
	reg := NewToolRegistry()
	var calls []scriptedToolCall
	for i, out := range outputs {
		name := "t" + string(rune('0'+i))
		mustRegister(t, reg, Tool{Name: name, Execute: func(context.Context, json.RawMessage) ([]ToolContent, error) {
			return out, nil
		}})
		calls = append(calls, scriptedToolCall{ID: "id-" + name, Name: name, Input: json.RawMessage(`{}`)})
	}
	mock := &mockCompleter{responses: []scriptedResponse{{ToolCalls: calls}, {Text: "done"}}}
	cfg := Config{Model: "claude-sonnet-4-5", MaxTokens: 100, Logger: discardLogger()}
	if logs != nil {
		cfg.Logger = slog.New(slog.NewTextHandler(logs, nil))
	}
	a := NewAgent(mock, reg, cfg)
	a.SetHooks(hooks)
	res, err := a.Run(context.Background(), "go", nil)
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if res.Text != "done" || len(mock.capturedRequests) != 2 {
		t.Fatalf("loop did not continue: text %q, %d requests", res.Text, len(mock.capturedRequests))
	}
	msgs := mock.capturedRequests[1].Messages
	var results []*anthropic.ToolResultBlockParam
	for _, b := range messageContent(msgs[len(msgs)-1]) {
		results = append(results, b.OfToolResult)
	}
	if len(results) != len(outputs) {
		t.Fatalf("got %d results, want %d", len(results), len(outputs))
	}
	return a, mock, results
}

func modifyResult(f func(ToolResult) ToolResult) HookBundle {
	return HookBundle{PostToolUse: PostToolUseHookFunc(func(_ context.Context, ev PostToolUseEvent) (PostToolUseDecision, error) {
		return PostToolUseModify{Result: f(ev.Result)}, nil
	})}
}

// S6.47: blocks are sent unchanged and in order, and no content is valid.
func TestRichResult_SentUnchanged(t *testing.T) {
	mixed := append(TextContent("a caption"), imageContent(), pdfContent("Report"), textDocContent())
	searches := []ToolContent{searchContent(), searchContent()}
	_, _, got := runTools(t, HookBundle{}, nil, mixed, searches, nil)
	for i, want := range [][]ToolContent{mixed, searches} {
		if g, w := toJSON(t, got[i].Content), toJSON(t, want); g != w {
			t.Errorf("result %d:\n got %s\nwant %s", i, g, w)
		}
		if got[i].IsError.Value {
			t.Errorf("result %d is an error", i)
		}
	}
	if len(got[2].Content) != 0 || got[2].IsError.Value {
		t.Errorf("empty result = %s", toJSON(t, got[2]))
	}
}

// S6.47: the hook sees every block; Continue sends all, Modify exactly its own.
func TestRichResult_PostToolUse(t *testing.T) {
	content := append(TextContent("secret"), imageContent())
	var seen ToolResult
	_, _, got := runTools(t, HookBundle{PostToolUse: PostToolUseHookFunc(
		func(_ context.Context, ev PostToolUseEvent) (PostToolUseDecision, error) {
			seen = ev.Result
			return PostToolUseContinue{}, nil
		})}, nil, content)
	want := toJSON(t, content)
	if g := toJSON(t, seen.Content); g != want {
		t.Errorf("hook saw %s, want %s", g, want)
	}
	if g := toJSON(t, got[0].Content); g != want {
		t.Errorf("sent %s, want %s", g, want)
	}

	_, _, got = runTools(t, modifyResult(func(r ToolResult) ToolResult {
		r.Content = append(TextContent("redacted"), r.Content[1])
		return r
	}), nil, content)
	if g, w := toJSON(t, got[0].Content), toJSON(t, append(TextContent("redacted"), imageContent())); g != w {
		t.Errorf("sent %s, want %s", g, w)
	}
}

// S6.47: a substituted result can carry any type of block.
func TestRichResult_PreToolUseSubstitute(t *testing.T) {
	_, _, got := runTools(t, HookBundle{PreToolUse: PreToolUseHookFunc(
		func(context.Context, PreToolUseEvent) (PreToolUseDecision, error) {
			return PreToolUseSubstitute{Result: ToolResult{Content: []ToolContent{imageContent()}}}, nil
		})}, nil, TextContent("not run"))
	if g, w := toJSON(t, got[0].Content), toJSON(t, []ToolContent{imageContent()}); g != w {
		t.Errorf("sent %s, want %s", g, w)
	}
}

// S6.47: an error result keeps its text; a note names the removed blocks.
func TestRichResult_ErrorIsTextOnly(t *testing.T) {
	var logs bytes.Buffer
	_, _, got := runTools(t, modifyResult(func(r ToolResult) ToolResult {
		r.IsError = true
		return r
	}), &logs, append(TextContent("it broke"), imageContent(), pdfContent("")), TextContent("plain"))

	c := got[0].Content
	if !got[0].IsError.Value || len(c) != 2 || c[0].OfText == nil || c[1].OfText == nil {
		t.Fatalf("got %s, want an error with two text blocks", toJSON(t, got[0]))
	}
	if c[0].OfText.Text != "it broke" || !strings.Contains(c[1].OfText.Text, "image, document") {
		t.Errorf("got %q and %q", c[0].OfText.Text, c[1].OfText.Text)
	}
	if g, w := toJSON(t, got[1].Content), toJSON(t, TextContent("plain")); g != w {
		t.Errorf("text-only error changed: %s", g)
	}
	if n := strings.Count(logs.String(), "tool result corrected"); n != 1 {
		t.Errorf("logged %d corrections, want 1", n)
	}
}

// S6.47: invalid content from a tool or a hook becomes an error result, and
// siblings are unaffected.
func TestRichResult_InvalidContent(t *testing.T) {
	cases := map[string]struct {
		content []ToolContent
		reason  string
	}{
		"mixed search results": {append(TextContent("found"), searchContent()), "search results can't be mixed"},
		"unset block":          {append(TextContent("x"), ToolContent{}), "content block 1 has no type set"},
	}
	for name, tc := range cases {
		for _, source := range []string{"tool", "hook", "substitute"} {
			t.Run(name+" from "+source, func(t *testing.T) {
				output, hooks := tc.content, HookBundle{}
				switch source {
				case "substitute":
					output = TextContent("not run")
					hooks = HookBundle{PreToolUse: PreToolUseHookFunc(func(_ context.Context, ev PreToolUseEvent) (PreToolUseDecision, error) {
						if ev.Call.Name == "t0" {
							return PreToolUseSubstitute{Result: ToolResult{Content: tc.content}}, nil
						}
						return PreToolUseContinue{}, nil
					})}
				case "hook":
					output = TextContent("fine")
					hooks = HookBundle{PostToolUse: PostToolUseHookFunc(func(_ context.Context, ev PostToolUseEvent) (PostToolUseDecision, error) {
						if ev.Call.Name == "t0" {
							return PostToolUseModify{Result: ToolResult{Content: tc.content}}, nil
						}
						return PostToolUseContinue{}, nil
					})}
				}
				var logs bytes.Buffer
				_, _, got := runTools(t, hooks, &logs, output, []ToolContent{imageContent()})
				if !got[0].IsError.Value || len(got[0].Content) != 1 || !strings.Contains(got[0].Content[0].OfText.Text, tc.reason) {
					t.Errorf("got %s, want an error with %q", toJSON(t, got[0]), tc.reason)
				}
				if g, w := toJSON(t, got[1].Content), toJSON(t, []ToolContent{imageContent()}); g != w || got[1].IsError.Value {
					t.Errorf("sibling changed: %s", toJSON(t, got[1]))
				}
				if !strings.Contains(logs.String(), "tool result corrected") {
					t.Error("correction not logged")
				}
			})
		}
	}
}

// S6.47: a hook can repair a tool's content before it is checked.
func TestRichResult_HookRepairsInvalidContent(t *testing.T) {
	_, _, got := runTools(t, modifyResult(func(r ToolResult) ToolResult {
		r.Content = r.Content[1:]
		return r
	}), nil, append(TextContent("found"), searchContent()))
	if g, w := toJSON(t, got[0].Content), toJSON(t, []ToolContent{searchContent()}); g != w || got[0].IsError.Value {
		t.Errorf("sent %s, want %s", toJSON(t, got[0]), w)
	}
}

// S6.47: the cache breakpoint goes on the tool_result block, and neither the
// stored conversation nor the tool's blocks change. The history survives JSON.
func TestRichResult_CachingAndResumption(t *testing.T) {
	content := append(TextContent("caption"), imageContent())
	before := toJSON(t, content)
	a, mock, _ := runTools(t, HookBundle{}, nil, content)

	// Seed a history in which the tool results are second to last.
	history := append(a.Conversation()[:3:3], assistantText("done"))
	saved := toJSON(t, history)
	var loaded []anthropic.MessageParam
	if err := json.Unmarshal([]byte(saved), &loaded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if g := toJSON(t, loaded); g != saved {
		t.Fatalf("round trip changed history:\n got %s\nwant %s", g, saved)
	}
	if _, err := NewAgentWithHistory(mock, NewToolRegistry(), Config{Model: "claude-sonnet-4-5", MaxTokens: 100}, loaded); err != nil {
		t.Fatalf("NewAgentWithHistory: %v", err)
	}

	req := a.buildRequestFrom(append([]anthropic.MessageParam(nil), loaded...))
	block := messageContent(req.Messages[2])[0].OfToolResult
	if !strings.Contains(toJSON(t, block.CacheControl), "ephemeral") {
		t.Error("no breakpoint on the tool_result block")
	}
	if g := toJSON(t, block.Content); g != before {
		t.Errorf("nested blocks changed: %s", g)
	}
	if strings.Contains(toJSON(t, loaded)+toJSON(t, a.Conversation()), "cache_control") {
		t.Error("breakpoint leaked into the stored conversation")
	}
	if g := toJSON(t, content); g != before {
		t.Errorf("tool's blocks changed: %s", g)
	}

	// The conversation keeps its own slice of blocks.
	content[0] = ToolContent{}
	if g := toJSON(t, messageContent(a.Conversation()[2])[0].OfToolResult.Content); g != before {
		t.Errorf("conversation shares the tool's slice: %s", g)
	}
}

// S6.47: the summary request has the text of rich results and placeholders
// for the rest, without image or PDF data.
func TestRichResult_Summary(t *testing.T) {
	result := func(id string, content ...ToolContent) anthropic.ContentBlockParamUnion {
		return ToolResult{ID: id, Content: content}.block()
	}
	history := []anthropic.MessageParam{
		userText("first"),
		anthropic.NewAssistantMessage(
			anthropic.NewToolUseBlock("a", map[string]any{}, "look"),
			anthropic.NewToolUseBlock("b", map[string]any{}, "search"),
		),
		anthropic.NewUserMessage(
			result("a", append(TextContent("caption"), imageContent(), pdfContent("Report"), pdfContent(""), textDocContent())...),
			result("b", searchContent()),
		),
		assistantText("ok"),
		userText("second"),
		assistantText("ok"),
		userText("third"),
		assistantText("ok"),
	}
	mock := &mockCompleter{response: "summary"}
	s := &HybridSummarizationStrategy{KeepTurns: 1}
	res, err := s.Compact(context.Background(), CompactionRequest{History: history, Completer: mock, Model: "claude-sonnet-4-5"})
	if err != nil || res.Cut == 0 {
		t.Fatalf("Compact: cut %d, err %v", res.Cut, err)
	}
	prompt := messageContent(mock.capturedRequests[0].Messages[0])[0].OfText.Text
	for _, want := range []string{
		"caption", "[image]", `[document "Report"]`, "[document]", `[document "Notes": doc body]`,
		`[search result "Timeouts" from kb://1: default is 30s]`,
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("summary request lacks %q:\n%s", want, prompt)
		}
	}
	for _, data := range []string{testImageData, testPDFData} {
		if strings.Contains(prompt, data) {
			t.Errorf("summary request contains binary data %q", data)
		}
	}
}

func TestToolResult_Text(t *testing.T) {
	r := ToolResult{Content: append(TextContent("one"), imageContent(), TextContent("two")[0], textDocContent())}
	if got := r.Text(); got != "one\ntwo" {
		t.Errorf("Text() = %q", got)
	}
}
