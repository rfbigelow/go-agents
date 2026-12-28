package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

type place struct {
	City string `json:"city" jsonschema:"required"`
}

type forecastInput struct {
	Where place     `json:"where" jsonschema:"required" jsonschema_description:"The place, by name"`
	Days  int       `json:"days" jsonschema:"required,minimum=1,maximum=9007199254740993"`
	Alt   *place    `json:"alt"`
	Unit  string    `json:"unit" jsonschema:"enum=c,enum=f"`
	After time.Time `json:"after"`
}

// typedTool builds a tool with NewTool or fails the test.
func typedTool[In any, Out ToolOutput](t *testing.T, fn func(context.Context, In) (Out, error)) Tool {
	t.Helper()
	tool, err := NewTool("typed", "A typed tool", fn)
	if err != nil {
		t.Fatalf("NewTool: %v", err)
	}
	return tool
}

// runTyped has the model call tool once with input, and returns the first
// request and the tool result in the second.
func runTyped(t *testing.T, tool Tool, input string) (CompletionRequest, *anthropic.ToolResultBlockParam) {
	t.Helper()
	reg := NewToolRegistry()
	mustRegister(t, reg, tool)
	mock := &mockCompleter{responses: []scriptedResponse{
		{ToolCalls: []scriptedToolCall{{ID: "id", Name: tool.Name, Input: json.RawMessage(input)}}},
		{Text: "done"},
	}}
	a := NewAgent(mock, reg, Config{Model: "m", MaxTokens: 100, Logger: discardLogger(), DisablePromptCaching: true})
	res, err := a.Run(context.Background(), "go", nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Text != "done" || len(mock.capturedRequests) != 2 {
		t.Fatalf("loop did not continue: text %q, %d requests", res.Text, len(mock.capturedRequests))
	}
	msgs := mock.capturedRequests[1].Messages
	return mock.capturedRequests[0], messageContent(msgs[len(msgs)-1])[0].OfToolResult
}

func TestNewTool_SchemaAndArguments(t *testing.T) {
	var got forecastInput
	tool := typedTool(t, func(_ context.Context, in forecastInput) (string, error) {
		got = in
		return "sunny", nil
	})
	req, result := runTyped(t, tool, `{"where":{"city":"Oslo"},"days":3,"unit":"c"}`)

	want := `{"name":"typed","description":"A typed tool","input_schema":{"type":"object",` +
		`"additionalProperties":false,"required":["where","days"],"properties":{` +
		`"where":{"type":"object","description":"The place, by name","additionalProperties":false,` +
		`"required":["city"],"properties":{"city":{"type":"string"}}},` +
		`"days":{"type":"integer","minimum":1,"maximum":9007199254740993},` +
		`"alt":{"type":"object","additionalProperties":false,"required":["city"],"properties":{"city":{"type":"string"}}},` +
		`"unit":{"type":"string","enum":["c","f"]},` +
		`"after":{"type":"string","format":"date-time"}}}}`
	sent := toJSON(t, req.Tools[0])
	if canonicalJSON(t, sent) != canonicalJSON(t, want) {
		t.Errorf("tool definition:\n got %s\nwant %s", sent, want)
	}
	last := -1
	for _, name := range []string{"where", "days", "alt", "unit", "after"} {
		i := strings.Index(sent, `"`+name+`":{`)
		if i <= last {
			t.Errorf("field %q is out of order in %s", name, sent)
		}
		last = i
	}

	if got.Where.City != "Oslo" || got.Days != 3 || got.Alt != nil || got.Unit != "c" {
		t.Errorf("decoded input = %+v", got)
	}
	if result.IsError.Value || toJSON(t, result.Content) != toJSON(t, TextContent("sunny")) {
		t.Errorf("result = %s", toJSON(t, result))
	}
}

// canonicalJSON sorts object keys and keeps numbers exact.
func canonicalJSON(t *testing.T, s string) string {
	t.Helper()
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return toJSON(t, v)
}

func TestNewTool_NoFields(t *testing.T) {
	tool := typedTool(t, func(context.Context, struct{}) (string, error) { return "ok", nil })
	want := `{"type":"object","properties":{},"additionalProperties":false}`
	if got := toJSON(t, tool.InputSchema); canonicalJSON(t, got) != canonicalJSON(t, want) {
		t.Errorf("schema = %s, want %s", got, want)
	}
}

func TestNewTool_ContentBlocks(t *testing.T) {
	blocks := append(TextContent("a chart"), imageContent())
	tool := typedTool(t, func(context.Context, struct{}) ([]ToolContent, error) { return blocks, nil })
	_, result := runTyped(t, tool, `{}`)
	if result.IsError.Value || toJSON(t, result.Content) != toJSON(t, blocks) {
		t.Errorf("result = %s", toJSON(t, result))
	}
}

func TestNewTool_ErrorResults(t *testing.T) {
	for name, tc := range map[string]struct {
		input  string
		want   string
		called bool
	}{
		"function error": {`{"city":"Atlantis"}`, "no such city", true},
		"wrong type":     {`{"city":7}`, "city", false},
		"not an object":  {`["Oslo"]`, "invalid arguments", false},
	} {
		t.Run(name, func(t *testing.T) {
			called := false
			tool := typedTool(t, func(context.Context, place) (string, error) {
				called = true
				return "ignored", errors.New("no such city")
			})
			_, result := runTyped(t, tool, tc.input)
			if !result.IsError.Value || !strings.Contains(toJSON(t, result.Content), tc.want) {
				t.Errorf("result = %s, want an error with %q", toJSON(t, result), tc.want)
			}
			if called != tc.called {
				t.Errorf("function called = %v, want %v", called, tc.called)
			}
		})
	}
}

type treeInput struct {
	Children []treeInput `json:"children"`
}

type leftInput struct {
	Right map[string]*rightInput `json:"right"`
}

type rightInput struct {
	Left *leftInput `json:"left"`
}

func newToolError[In any]() error {
	_, err := NewTool("bad", "", func(context.Context, In) (string, error) { return "", nil })
	return err
}

func TestNewTool_InvalidInputType(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"string":             {newToolError[string](), "not a struct"},
		"pointer":            {newToolError[*place](), "not a struct"},
		"map":                {newToolError[map[string]any](), "not a struct"},
		"interface":          {newToolError[any](), "not a struct"},
		"not an object":      {newToolError[time.Time](), "not an object schema"},
		"recursive":          {newToolError[treeInput](), "recursive"},
		"mutually recursive": {newToolError[leftInput](), "recursive"},
		"unsupported type": {newToolError[struct {
			C chan int `json:"c"`
		}](), "unsupported type chan int"},
		"top-level oneOf": {newToolError[struct {
			A string `json:"a" jsonschema:"oneof_required=a"`
			B string `json:"b" jsonschema:"oneof_required=b"`
		}](), "top level"},
	} {
		t.Run(name, func(t *testing.T) {
			if !errors.Is(tc.err, ErrInvalidToolInput) || !strings.Contains(tc.err.Error(), tc.want) {
				t.Errorf("err = %v, want ErrInvalidToolInput with %q", tc.err, tc.want)
			}
		})
	}
}

func TestNewTool_NilFunc(t *testing.T) {
	_, err := NewTool[struct{}, string]("nil", "", nil)
	if !errors.Is(err, ErrNilToolFunc) {
		t.Errorf("err = %v, want ErrNilToolFunc", err)
	}
}

func TestNewTool_HITL(t *testing.T) {
	called := false
	tool := typedTool(t, func(context.Context, struct{}) (string, error) {
		called = true
		return "", nil
	})
	tool.HITL = true
	reg := NewToolRegistry()
	if err := reg.Register(tool); !errors.Is(err, ErrNoApprovalCallback) {
		t.Fatalf("Register without callback: %v", err)
	}
	reg.SetApprovalCallback(func(context.Context, ToolCall) (bool, error) { return false, nil })
	mustRegister(t, reg, tool)
	results := mustDispatch(t, reg, context.Background(), []ToolCall{{ID: "1", Name: "typed", Input: json.RawMessage(`{}`)}})
	if !results[0].IsError || called {
		t.Errorf("denied call: result %+v, called %v", results[0], called)
	}
}
