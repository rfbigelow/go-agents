package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

// stepCompleter runs one step per call and records each request. A step
// may fail the call.
type stepCompleter struct {
	inner mockCompleter
	steps []func() (scriptedResponse, error)
}

func (c *stepCompleter) Complete(_ context.Context, req CompletionRequest) (*EventStream, error) {
	n := len(c.inner.capturedRequests)
	c.inner.capturedRequests = append(c.inner.capturedRequests, req)
	if n >= len(c.steps) {
		return nil, errors.New("script exhausted")
	}
	r, err := c.steps[n]()
	if err != nil {
		return nil, err
	}
	return c.inner.buildStream(r), nil
}

func (c *stepCompleter) requests() []CompletionRequest { return c.inner.capturedRequests }

func respond(r scriptedResponse) func() (scriptedResponse, error) {
	return func() (scriptedResponse, error) { return r, nil }
}

func failWith(err error) func() (scriptedResponse, error) {
	return func() (scriptedResponse, error) { return scriptedResponse{}, err }
}

func callTool(id string) func() (scriptedResponse, error) {
	return respond(scriptedResponse{
		InputTokens: 100,
		ToolCalls:   []scriptedToolCall{{ID: id, Name: "echo", Input: json.RawMessage(`{}`)}},
	})
}

// echoRegistry returns a registry with an approval-gated "echo" tool that
// counts its runs.
func echoRegistry(t *testing.T, runs *int) *ToolRegistry {
	t.Helper()
	reg := NewToolRegistry()
	reg.SetApprovalCallback(func(context.Context, ToolCall) (bool, error) { return true, nil })
	mustRegister(t, reg, Tool{
		Name: "echo",
		HITL: true,
		Execute: func(context.Context, json.RawMessage) ([]ToolContent, error) {
			*runs++
			return TextContent("ok"), nil
		},
	})
	return reg
}

// pendingHistory is a completed exchange, then an unfinished one that ends
// with tool results.
func pendingHistory() []anthropic.MessageParam {
	return []anthropic.MessageParam{
		userText("q1"), assistantText("a1"),
		userText("q2"),
		anthropic.NewAssistantMessage(anthropic.NewToolUseBlock("p1", map[string]any{}, "echo")),
		anthropic.NewUserMessage(anthropic.NewToolResultBlock("p1", "pending", false)),
	}
}

// messagesJSON encodes msgs for comparison. It drops the empty toolset_name
// that the SDK's Message.ToParam adds to tool_use blocks.
func messagesJSON(t *testing.T, msgs []anthropic.MessageParam) string {
	t.Helper()
	b, err := json.Marshal(msgs)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), `"toolset_name":"",`, "")
}

func assertAlternates(t *testing.T, msgs []anthropic.MessageParam) {
	t.Helper()
	for i, m := range msgs {
		want := roleUser
		if i%2 == 1 {
			want = roleAssistant
		}
		if got := messageRole(m); got != want {
			t.Errorf("message %d has role %q, want %q", i, got, want)
		}
	}
}

// S6.43: whatever ends a run, its completed turns are kept, the turn in
// progress is not, and the conversation can go on.
func TestAgent_FailedRunKeepsCompletedTurns(t *testing.T) {
	errBoom := errors.New("boom")
	hook := func(failTurn int, fail func() (PreLLMCallDecision, error)) func(*Agent, *ToolRegistry, context.CancelFunc) {
		return func(a *Agent, _ *ToolRegistry, _ context.CancelFunc) {
			a.SetHooks(HookBundle{PreLLMCall: PreLLMCallHookFunc(func(_ context.Context, e PreLLMCallEvent) (PreLLMCallDecision, error) {
				if e.Turn == failTurn {
					return fail()
				}
				return PreLLMCallContinue{}, nil
			})})
		}
	}
	type failure struct {
		name string
		// step replaces the model's response in the failing turn; the
		// default requests a tool.
		step  func() (scriptedResponse, error)
		setup func(failTurn int) func(*Agent, *ToolRegistry, context.CancelFunc)
		// laterOnly marks a failure that can't happen in the first turn.
		laterOnly bool
	}
	failures := []failure{
		{name: "API error", step: failWith(errBoom)},
		{name: "cancellation", setup: func(failTurn int) func(*Agent, *ToolRegistry, context.CancelFunc) {
			return func(a *Agent, _ *ToolRegistry, cancel context.CancelFunc) {
				if failTurn == 0 {
					cancel()
					return
				}
				a.SetHooks(HookBundle{PostToolUse: PostToolUseHookFunc(func(context.Context, PostToolUseEvent) (PostToolUseDecision, error) {
					cancel()
					return PostToolUseContinue{}, nil
				})})
			}
		}},
		{name: "proactive compaction", setup: func(failTurn int) func(*Agent, *ToolRegistry, context.CancelFunc) {
			return func(a *Agent, _ *ToolRegistry, _ context.CancelFunc) {
				if failTurn == 0 {
					a.lastCallInputTokens = 100
				}
				a.SetCompaction(CompactionConfig{TokenThreshold: 50, Strategy: &testStrategy{committed: true, err: errBoom}})
			}
		}},
		{name: "hook abort", setup: func(n int) func(*Agent, *ToolRegistry, context.CancelFunc) {
			return hook(n, func() (PreLLMCallDecision, error) { return PreLLMCallAbort{Reason: errBoom}, nil })
		}},
		{name: "hook error", setup: func(n int) func(*Agent, *ToolRegistry, context.CancelFunc) {
			return hook(n, func() (PreLLMCallDecision, error) { return nil, errBoom })
		}},
		{name: "hook panic", setup: func(n int) func(*Agent, *ToolRegistry, context.CancelFunc) {
			return hook(n, func() (PreLLMCallDecision, error) { panic("boom") })
		}},
		{name: "tool hook abort", setup: func(n int) func(*Agent, *ToolRegistry, context.CancelFunc) {
			return func(a *Agent, _ *ToolRegistry, _ context.CancelFunc) {
				calls := 0
				a.SetHooks(HookBundle{PostToolUse: PostToolUseHookFunc(func(context.Context, PostToolUseEvent) (PostToolUseDecision, error) {
					calls++
					if calls > n {
						return PostToolUseAbort{Reason: errBoom}, nil
					}
					return PostToolUseContinue{}, nil
				})})
			}
		}},
		{name: "approval panic", setup: func(n int) func(*Agent, *ToolRegistry, context.CancelFunc) {
			return func(_ *Agent, reg *ToolRegistry, _ context.CancelFunc) {
				calls := 0
				reg.SetApprovalCallback(func(context.Context, ToolCall) (bool, error) {
					calls++
					if calls > n {
						panic("boom")
					}
					return true, nil
				})
			}
		}},
		{name: "max iterations", laterOnly: true},
	}
	starts := map[string][]anthropic.MessageParam{
		"answered": {userText("q1"), assistantText("a1")},
		"pending":  pendingHistory(),
	}
	for _, f := range failures {
		for startName, start := range starts {
			for failTurn := 0; failTurn <= 1; failTurn++ {
				if failTurn == 0 && f.laterOnly {
					continue
				}
				name := f.name + "/" + startName + "/first turn"
				if failTurn == 1 {
					name = f.name + "/" + startName + "/second turn"
				}
				t.Run(name, func(t *testing.T) {
					ctx, cancel := context.WithCancel(context.Background())
					defer cancel()
					runs := 0
					reg := echoRegistry(t, &runs)
					step := f.step
					if step == nil {
						step = callTool("t2")
					}
					steps := []func() (scriptedResponse, error){callTool("t1"), step}
					c := &stepCompleter{steps: steps[1-failTurn:]}
					cfg := Config{Model: "claude-opus-5-6", DisablePromptCaching: true}
					if f.laterOnly {
						cfg.MaxIterations = 1
					}
					a, err := NewAgentWithHistory(c, reg, cfg, start)
					if err != nil {
						t.Fatal(err)
					}
					if f.setup != nil {
						f.setup(failTurn)(a, reg, cancel)
					}

					res, err := a.Run(ctx, "go", nil)
					if err == nil {
						t.Fatal("Run succeeded")
					}
					if res.Text != "" || res.StopReason != "" {
						t.Errorf("result = %+v, want empty", res)
					}

					want := start
					if failTurn == 1 {
						want = append(withUserText(start, "go"),
							anthropic.NewAssistantMessage(anthropic.NewToolUseBlock("t1", json.RawMessage(`{}`), "echo")),
							anthropic.NewUserMessage(anthropic.NewToolResultBlock("t1", "ok", false)))
					}
					got := a.Conversation()
					if g, w := messagesJSON(t, got), messagesJSON(t, want); g != w {
						t.Fatalf("conversation = %s\nwant %s", g, w)
					}

					// The conversation can be persisted, resumed and run.
					c2 := &mockCompleter{response: "done"}
					b, err := NewAgentWithHistory(c2, reg, cfg, got)
					if err != nil {
						t.Fatalf("resuming: %v", err)
					}
					if _, err := b.Run(context.Background(), "next", nil); err != nil {
						t.Fatalf("following Run: %v", err)
					}
					req := c2.capturedRequests[0].Messages
					assertAlternates(t, req)
					last := messageContent(req[len(req)-1])
					if endsWithPendingToolResults(got) {
						if len(last) != 2 || last[0].OfToolResult == nil {
							t.Errorf("last message = %s, want tool result then text", messagesJSON(t, req[len(req)-1:]))
						}
					}
					if txt := last[len(last)-1].OfText; txt == nil || txt.Text != "next" {
						t.Errorf("last block is not the new text")
					}
					if g, w := messagesJSON(t, a.Conversation()), messagesJSON(t, want); g != w {
						t.Errorf("running the resumed agent changed the original's history")
					}
				})
			}
		}
	}
}

// S6.44: Continue picks up from pending tool results without adding a
// message, on the same Agent or a resumed one.
func TestAgent_Continue(t *testing.T) {
	for _, resumed := range []bool{false, true} {
		name := "same agent"
		if resumed {
			name = "resumed agent"
		}
		t.Run(name, func(t *testing.T) {
			runs := 0
			reg := echoRegistry(t, &runs)
			c := &stepCompleter{steps: []func() (scriptedResponse, error){
				callTool("t1"),
				callTool("t2"), // reaches the limit of 2
				failWith(errors.New("overloaded")),
				callTool("t3"),
				respond(scriptedResponse{Text: "done", InputTokens: 7}),
			}}
			cfg := Config{Model: "claude-opus-5-6", MaxIterations: 2, DisablePromptCaching: true}
			a := NewAgent(c, reg, cfg)
			if _, err := a.Run(context.Background(), "go", nil); !errors.Is(err, ErrMaxIterations) {
				t.Fatalf("Run error = %v, want ErrMaxIterations", err)
			}
			before := a.Conversation()
			if resumed {
				var loaded []anthropic.MessageParam
				if err := json.Unmarshal([]byte(messagesJSON(t, before)), &loaded); err != nil {
					t.Fatal(err)
				}
				var err error
				if a, err = NewAgentWithHistory(c, reg, cfg, loaded); err != nil {
					t.Fatal(err)
				}
			}
			if !a.CanContinue() {
				t.Fatal("CanContinue = false")
			}

			if _, err := a.Continue(context.Background(), nil); err == nil {
				t.Fatal("first Continue succeeded")
			}
			if g, w := messagesJSON(t, a.Conversation()), messagesJSON(t, before); g != w {
				t.Fatalf("failed Continue changed history to %s", g)
			}

			text, hookCalls := "", 0
			a.SetHooks(HookBundle{PreLLMCall: PreLLMCallHookFunc(func(context.Context, PreLLMCallEvent) (PreLLMCallDecision, error) {
				hookCalls++
				return PreLLMCallContinue{}, nil
			})})
			res, err := a.Continue(context.Background(), func(e Event) {
				if e.Type == EventTextDelta {
					text += e.Text
				}
			})
			if err != nil {
				t.Fatalf("second Continue: %v", err)
			}
			if res.Text != "done" || !res.Complete() || text != "done" {
				t.Errorf("result = %+v, streamed %q", res, text)
			}
			if hookCalls != 2 {
				t.Errorf("hook calls = %d, want 2", hookCalls)
			}
			if got := a.Usage().LastRun.InputTokens; got != 107 {
				t.Errorf("last run input tokens = %d, want 107", got)
			}
			for i := 2; i <= 3; i++ {
				if g, w := messagesJSON(t, c.requests()[i].Messages), messagesJSON(t, before); g != w {
					t.Errorf("request %d = %s\nwant history unchanged", i, g)
				}
			}
			if runs != 3 {
				t.Errorf("tool ran %d times, want 3", runs)
			}
			assertAlternates(t, a.Conversation())
			if a.CanContinue() {
				t.Error("CanContinue = true after a final response")
			}
		})
	}
}

func TestAgent_Continue_NothingPending(t *testing.T) {
	for name, history := range map[string][]anthropic.MessageParam{
		"empty":    nil,
		"answered": {userText("q"), assistantText("a")},
	} {
		t.Run(name, func(t *testing.T) {
			c := &mockCompleter{response: "x"}
			a, err := NewAgentWithHistory(c, NewToolRegistry(), Config{}, history)
			if err != nil {
				t.Fatal(err)
			}
			if a.CanContinue() {
				t.Error("CanContinue = true")
			}
			if _, err := a.Continue(context.Background(), nil); !errors.Is(err, ErrNothingToContinue) {
				t.Errorf("error = %v, want ErrNothingToContinue", err)
			}
			if len(c.capturedRequests) != 0 || len(a.Conversation()) != len(history) {
				t.Error("Continue called the model or changed the conversation")
			}
		})
	}
}

// S6.36: compaction keeps pending tool results and the message that
// requested them.
func TestCompaction_PendingToolResults(t *testing.T) {
	strategies := map[string]func() CompactionStrategy{
		"transient window": func() CompactionStrategy { return &SlidingWindowStrategy{KeepTurns: 1} },
		"committed window": func() CompactionStrategy { return &SlidingWindowStrategy{KeepTurns: 1, Commit: true} },
		"hybrid":           func() CompactionStrategy { return &HybridSummarizationStrategy{KeepTurns: 1} },
	}
	entries := map[string]func(*Agent) error{
		"Run":      func(a *Agent) error { _, err := a.Run(context.Background(), "go", nil); return err },
		"Continue": func(a *Agent) error { _, err := a.Continue(context.Background(), nil); return err },
	}
	pair := func(t *testing.T) string { return messagesJSON(t, pendingHistory()[3:]) }
	for sName, strategy := range strategies {
		for eName, enter := range entries {
			for _, trigger := range []string{"proactive", "proactive mid-run", "reactive", "manual"} {
				t.Run(sName+"/"+eName+"/"+trigger, func(t *testing.T) {
					runs := 0
					reg := echoRegistry(t, &runs)
					inner := mockCompleter{responses: []scriptedResponse{{Text: "one"}, {Text: "two"}, {Text: "three"}}}
					var steps []scriptedResponse
					if trigger == "proactive mid-run" {
						steps = []scriptedResponse{{InputTokens: 100, ToolCalls: []scriptedToolCall{{ID: "t1", Name: "echo", Input: json.RawMessage(`{}`)}}}}
					}
					inner.responses = append(steps, inner.responses...)
					c := &overflowNCompleter{inner: inner}
					a, err := NewAgentWithHistory(c, reg, Config{Model: "claude-opus-5-6", DisablePromptCaching: true}, pendingHistory())
					if err != nil {
						t.Fatal(err)
					}
					cc := CompactionConfig{Strategy: strategy()}
					switch trigger {
					case "proactive":
						cc.TokenThreshold = 50
						a.lastCallInputTokens = 100
					case "proactive mid-run":
						cc.TokenThreshold = 50
					case "reactive":
						c.failCalls = 1
					}
					a.SetCompaction(cc)
					if trigger == "manual" {
						if err := a.Compact(context.Background()); err != nil {
							t.Fatal(err)
						}
						msgs := a.Conversation()
						if got := messagesJSON(t, msgs[len(msgs)-2:]); got != pair(t) {
							t.Fatalf("pending pair = %s", got)
						}
						if !a.CanContinue() {
							t.Fatal("CanContinue = false after Compact")
						}
					}
					if err := enter(a); err != nil {
						t.Fatal(err)
					}
					reqs := c.inner.capturedRequests
					req := reqs[len(reqs)-1].Messages
					assertAlternates(t, req)
					all := messagesJSON(t, req)
					if strings.Contains(all, `"q1"`) {
						t.Errorf("oldest turn not compacted: %s", all)
					}
					if !strings.Contains(all, `"q2"`) || !strings.Contains(all, `"pending"`) {
						t.Errorf("unfinished turn not kept: %s", all)
					}
					if got := strings.Contains(all, `"go"`); got != (eName == "Run") {
						t.Errorf("new text present = %v: %s", got, all)
					}
					if err := validateHistory(a.Conversation()); err != nil {
						t.Error(err)
					}
				})
			}
		}
	}

	t.Run("custom strategy replaces the pair", func(t *testing.T) {
		for _, committed := range []bool{true, false} {
			for _, cut := range []int{4, 5} {
				a, err := NewAgentWithHistory(&mockCompleter{response: "x"}, NewToolRegistry(), Config{}, pendingHistory())
				if err != nil {
					t.Fatal(err)
				}
				a.SetCompaction(CompactionConfig{TokenThreshold: 50, Strategy: &testStrategy{committed: committed, cut: cut}})
				for name, enter := range entries {
					a.lastCallInputTokens = 100
					if err := enter(a); err == nil {
						t.Errorf("cut %d: %s succeeded", cut, name)
					}
				}
				if err := a.Compact(context.Background()); err == nil {
					t.Errorf("cut %d: Compact succeeded", cut)
				}
				if g, w := messagesJSON(t, a.Conversation()), messagesJSON(t, pendingHistory()); g != w {
					t.Errorf("cut %d: history changed to %s", cut, g)
				}
			}
		}
	})
}
