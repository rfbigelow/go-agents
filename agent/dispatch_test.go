package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

// discardLogger returns a slog logger that drops all output — suitable for
// tests that do not assert on log content.
func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

func mustRegister(t *testing.T, r *ToolRegistry, tool Tool) {
	t.Helper()
	if err := r.Register(tool); err != nil {
		t.Fatalf("register %q: %v", tool.Name, err)
	}
}

// mustDispatch runs dispatch and fails the test on a non-nil error —
// suitable for tests not exercising the approval-panic abort path.
func mustDispatch(t *testing.T, r *ToolRegistry, ctx context.Context, calls []ToolCall) []ToolResult {
	t.Helper()
	results, err := r.dispatch(ctx, calls, discardLogger())
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	return results
}

func TestDispatch_UnknownTool(t *testing.T) {
	r := NewToolRegistry()
	results := mustDispatch(t, r, context.Background(), []ToolCall{
		{ID: "call_1", Name: "missing"},
	})

	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if !results[0].IsError {
		t.Fatalf("expected IsError=true for unknown tool")
	}
	if !strings.Contains(results[0].Text(), `unknown tool "missing"`) {
		t.Fatalf("unexpected content: %q", results[0].Text())
	}
}

func TestDispatch_Success(t *testing.T) {
	r := NewToolRegistry()
	mustRegister(t, r, Tool{
		Name: "echo",
		Execute: func(_ context.Context, _ json.RawMessage) ([]ToolContent, error) {
			return TextContent("ok"), nil
		},
	})

	results := mustDispatch(t, r, context.Background(), []ToolCall{
		{ID: "call_1", Name: "echo"},
	})

	if results[0].IsError {
		t.Fatalf("unexpected error result: %q", results[0].Text())
	}
	if results[0].Text() != "ok" {
		t.Fatalf("expected content 'ok', got %q", results[0].Text())
	}
	if results[0].ID != "call_1" {
		t.Fatalf("expected ID 'call_1', got %q", results[0].ID)
	}
}

func TestDispatch_ParallelExecution(t *testing.T) {
	r := NewToolRegistry()

	// Both tools block on the same barrier. If execution is serial, the
	// second goroutine never reaches the barrier and we deadlock → test
	// fails via timeout.
	barrier := make(chan struct{})
	var reached sync.WaitGroup
	reached.Add(2)

	blocker := func(_ context.Context, _ json.RawMessage) ([]ToolContent, error) {
		reached.Done()
		<-barrier
		return TextContent("done"), nil
	}
	mustRegister(t, r, Tool{Name: "a", Execute: blocker})
	mustRegister(t, r, Tool{Name: "b", Execute: blocker})

	done := make(chan []ToolResult, 1)
	go func() {
		results, _ := r.dispatch(context.Background(), []ToolCall{
			{ID: "1", Name: "a"},
			{ID: "2", Name: "b"},
		}, discardLogger())
		done <- results
	}()

	// Wait for both goroutines to reach the barrier — proves parallelism.
	waitCh := make(chan struct{})
	go func() { reached.Wait(); close(waitCh) }()
	select {
	case <-waitCh:
	case <-time.After(time.Second):
		t.Fatal("tools did not run in parallel (both goroutines never reached the barrier)")
	}

	close(barrier)
	results := <-done
	if len(results) != 2 || results[0].Text() != "done" || results[1].Text() != "done" {
		t.Fatalf("unexpected results: %+v", results)
	}
}

func TestDispatch_SiblingIsolation(t *testing.T) {
	r := NewToolRegistry()
	mustRegister(t, r, Tool{
		Name: "ok",
		Execute: func(_ context.Context, _ json.RawMessage) ([]ToolContent, error) {
			return TextContent("success"), nil
		},
	})
	mustRegister(t, r, Tool{
		Name: "bad",
		Execute: func(_ context.Context, _ json.RawMessage) ([]ToolContent, error) {
			return nil, errors.New("kaboom")
		},
	})

	results := mustDispatch(t, r, context.Background(), []ToolCall{
		{ID: "a", Name: "ok"},
		{ID: "b", Name: "bad"},
		{ID: "c", Name: "ok"},
	})

	if results[0].IsError || results[0].Text() != "success" {
		t.Fatalf("result 0: %+v", results[0])
	}
	if !results[1].IsError || results[1].Text() != "kaboom" {
		t.Fatalf("result 1: %+v", results[1])
	}
	if results[2].IsError || results[2].Text() != "success" {
		t.Fatalf("result 2: %+v", results[2])
	}
}

func TestDispatch_PanicRecovered(t *testing.T) {
	r := NewToolRegistry()
	mustRegister(t, r, Tool{
		Name: "boom",
		Execute: func(_ context.Context, _ json.RawMessage) ([]ToolContent, error) {
			panic("tool gone wild")
		},
	})
	mustRegister(t, r, Tool{
		Name: "ok",
		Execute: func(_ context.Context, _ json.RawMessage) ([]ToolContent, error) {
			return TextContent("fine"), nil
		},
	})

	results := mustDispatch(t, r, context.Background(), []ToolCall{
		{ID: "1", Name: "boom"},
		{ID: "2", Name: "ok"},
	})

	if !results[0].IsError {
		t.Fatalf("panic result should be IsError: %+v", results[0])
	}
	if !strings.Contains(results[0].Text(), "tool gone wild") {
		t.Fatalf("unexpected panic content: %q", results[0].Text())
	}
	if results[1].IsError || results[1].Text() != "fine" {
		t.Fatalf("sibling should succeed: %+v", results[1])
	}
}

type ctxKey string

func TestDispatch_ContextInherited(t *testing.T) {
	r := NewToolRegistry()
	const key ctxKey = "canary"
	var seen any
	mustRegister(t, r, Tool{
		Name: "peek",
		Execute: func(ctx context.Context, _ json.RawMessage) ([]ToolContent, error) {
			seen = ctx.Value(key)
			return TextContent(""), nil
		},
	})

	ctx := context.WithValue(context.Background(), key, "hello")
	mustDispatch(t, r, ctx, []ToolCall{{ID: "1", Name: "peek"}})
	if seen != "hello" {
		t.Fatalf("expected canary 'hello', got %v", seen)
	}
}

func TestDispatch_HITLApproved(t *testing.T) {
	r := NewToolRegistry()
	var executed bool
	r.SetApprovalCallback(func(_ context.Context, _ ToolCall) (bool, error) {
		return true, nil
	})
	mustRegister(t, r, Tool{
		Name: "sensitive",
		HITL: true,
		Execute: func(_ context.Context, _ json.RawMessage) ([]ToolContent, error) {
			executed = true
			return TextContent("did the thing"), nil
		},
	})

	results := mustDispatch(t, r, context.Background(), []ToolCall{{ID: "1", Name: "sensitive"}})

	if !executed {
		t.Fatal("expected tool to execute after approval")
	}
	if results[0].IsError || results[0].Text() != "did the thing" {
		t.Fatalf("unexpected result: %+v", results[0])
	}
}

func TestDispatch_HITLDenied(t *testing.T) {
	r := NewToolRegistry()
	var executed bool
	r.SetApprovalCallback(func(_ context.Context, _ ToolCall) (bool, error) {
		return false, nil
	})
	mustRegister(t, r, Tool{
		Name: "sensitive",
		HITL: true,
		Execute: func(_ context.Context, _ json.RawMessage) ([]ToolContent, error) {
			executed = true
			return TextContent(""), nil
		},
	})

	results := mustDispatch(t, r, context.Background(), []ToolCall{{ID: "1", Name: "sensitive"}})

	if executed {
		t.Fatal("denied tool must not execute")
	}
	if !results[0].IsError {
		t.Fatalf("expected IsError for denied call, got %+v", results[0])
	}
	if !strings.Contains(results[0].Text(), "denied") {
		t.Fatalf("expected denial message, got %q", results[0].Text())
	}
}

func TestDispatch_ApprovalPanicAbortsBatch(t *testing.T) {
	// S2.8: an approval-callback panic aborts the whole dispatch before
	// any tool in the batch executes — including non-HITL siblings.
	r := NewToolRegistry()
	r.SetApprovalCallback(func(_ context.Context, _ ToolCall) (bool, error) {
		panic("approval gate gone wild")
	})
	var executed bool
	record := func(_ context.Context, _ json.RawMessage) ([]ToolContent, error) {
		executed = true
		return TextContent("ran"), nil
	}
	mustRegister(t, r, Tool{Name: "sensitive", HITL: true, Execute: record})
	mustRegister(t, r, Tool{Name: "plain", Execute: record})

	results, err := r.dispatch(context.Background(), []ToolCall{
		{ID: "1", Name: "sensitive"},
		{ID: "2", Name: "plain"},
	}, discardLogger())

	if results != nil {
		t.Fatalf("expected nil results on approval panic, got %+v", results)
	}
	var panicErr *ApprovalPanicError
	if !errors.As(err, &panicErr) {
		t.Fatalf("expected *ApprovalPanicError, got %T: %v", err, err)
	}
	if panicErr.ToolName != "sensitive" || panicErr.ToolID != "1" {
		t.Errorf("panic error identifies tool %q/%q, want sensitive/1", panicErr.ToolName, panicErr.ToolID)
	}
	if got := fmt.Sprint(panicErr.Recovered); got != "approval gate gone wild" {
		t.Errorf("recovered value = %q, want the panic value", got)
	}
	if executed {
		t.Error("no tool may execute when the approval callback panics")
	}
}

func TestDispatch_MixedBatchOrdering(t *testing.T) {
	r := NewToolRegistry()
	r.SetApprovalCallback(func(_ context.Context, call ToolCall) (bool, error) {
		// Approve only "approved_hitl", deny others.
		return call.Name == "approved_hitl", nil
	})
	mustRegister(t, r, Tool{
		Name: "plain",
		Execute: func(_ context.Context, _ json.RawMessage) ([]ToolContent, error) {
			return TextContent("plain-ok"), nil
		},
	})
	mustRegister(t, r, Tool{
		Name: "approved_hitl",
		HITL: true,
		Execute: func(_ context.Context, _ json.RawMessage) ([]ToolContent, error) {
			return TextContent("hitl-ok"), nil
		},
	})
	mustRegister(t, r, Tool{
		Name: "denied_hitl",
		HITL: true,
		Execute: func(_ context.Context, _ json.RawMessage) ([]ToolContent, error) {
			t.Fatal("denied tool ran")
			return TextContent(""), nil
		},
	})

	results := mustDispatch(t, r, context.Background(), []ToolCall{
		{ID: "a", Name: "unknown"},
		{ID: "b", Name: "plain"},
		{ID: "c", Name: "approved_hitl"},
		{ID: "d", Name: "denied_hitl"},
	})

	if len(results) != 4 {
		t.Fatalf("expected 4 results, got %d", len(results))
	}
	if results[0].ID != "a" || !results[0].IsError || !strings.Contains(results[0].Text(), `unknown tool "unknown"`) {
		t.Fatalf("slot 0 (unknown): %+v", results[0])
	}
	if results[1].ID != "b" || results[1].IsError || results[1].Text() != "plain-ok" {
		t.Fatalf("slot 1 (plain): %+v", results[1])
	}
	if results[2].ID != "c" || results[2].IsError || results[2].Text() != "hitl-ok" {
		t.Fatalf("slot 2 (approved): %+v", results[2])
	}
	if results[3].ID != "d" || !results[3].IsError || !strings.Contains(results[3].Text(), "denied") {
		t.Fatalf("slot 3 (denied): %+v", results[3])
	}
}
