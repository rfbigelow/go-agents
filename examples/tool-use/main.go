package main

import (
	"bufio"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/rfbigelow/go-agents/agent"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelDebug,
	}))

	registry := agent.NewToolRegistry()
	registerTools(registry)

	client := anthropic.NewClient()
	completer := agent.NewAnthropicCompleter(client)

	a := agent.NewAgent(completer, registry, agent.Config{
		System:    "You are a helpful assistant. Use the available tools when they help answer the question.",
		Model:     anthropic.ModelClaudeSonnet5_6,
		MaxTokens: 1024,
		Logger:    logger,
	})

	scanner := bufio.NewScanner(os.Stdin)
	fmt.Println("Tool-use chat (type 'quit' to exit). Try: what time is it, and what's 17 * 23?")
	fmt.Println()

	for {
		fmt.Print("> ")
		if !scanner.Scan() {
			break
		}
		input := strings.TrimSpace(scanner.Text())
		if input == "" {
			continue
		}
		if input == "quit" {
			break
		}

		result, err := a.Run(context.Background(), input, func(e agent.Event) {
			if e.Type == agent.EventTextDelta {
				fmt.Print(e.Text)
			}
			if e.Type == agent.EventDone {
				fmt.Println()
				fmt.Println()
			}
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		} else if !result.Complete() {
			fmt.Fprintf(os.Stderr, "Incomplete response: %s\n", result.StopReason)
		}
	}
}

// calculateInput is the input of the calculate tool. NewTool derives the
// tool's input schema from it.
type calculateInput struct {
	Expression string `json:"expression" jsonschema:"required,description=The arithmetic expression to evaluate."`
}

func registerTools(r *agent.ToolRegistry) {
	register := func(t agent.Tool, err error) {
		if err == nil {
			err = r.Register(t)
		}
		if err != nil {
			panic(err)
		}
	}

	register(agent.NewTool("get_current_time",
		"Returns the current local time as an RFC3339 string.",
		func(context.Context, struct{}) (string, error) {
			return time.Now().Format(time.RFC3339), nil
		}))

	register(agent.NewTool("calculate",
		"Evaluates a Go-syntax arithmetic expression (supports +, -, *, / and parentheses). Example: \"17 * 23\".",
		func(_ context.Context, in calculateInput) (string, error) {
			v, err := evalExpr(in.Expression)
			if err != nil {
				return "", err
			}
			return strconv.FormatFloat(v, 'f', -1, 64), nil
		}))
}

// evalExpr parses a Go-syntax arithmetic expression and evaluates it.
// Supports literals, the binary operators + - * /, unary -, and parens.
func evalExpr(s string) (float64, error) {
	expr, err := parser.ParseExpr(s)
	if err != nil {
		return 0, fmt.Errorf("parse %q: %w", s, err)
	}
	return evalNode(expr)
}

func evalNode(n ast.Expr) (float64, error) {
	switch v := n.(type) {
	case *ast.BasicLit:
		switch v.Kind {
		case token.INT, token.FLOAT:
			return strconv.ParseFloat(v.Value, 64)
		}
		return 0, fmt.Errorf("unsupported literal kind %v", v.Kind)
	case *ast.ParenExpr:
		return evalNode(v.X)
	case *ast.UnaryExpr:
		x, err := evalNode(v.X)
		if err != nil {
			return 0, err
		}
		switch v.Op {
		case token.SUB:
			return -x, nil
		case token.ADD:
			return x, nil
		}
		return 0, fmt.Errorf("unsupported unary op %v", v.Op)
	case *ast.BinaryExpr:
		l, err := evalNode(v.X)
		if err != nil {
			return 0, err
		}
		r, err := evalNode(v.Y)
		if err != nil {
			return 0, err
		}
		switch v.Op {
		case token.ADD:
			return l + r, nil
		case token.SUB:
			return l - r, nil
		case token.MUL:
			return l * r, nil
		case token.QUO:
			if r == 0 {
				return 0, fmt.Errorf("division by zero")
			}
			return l / r, nil
		}
		return 0, fmt.Errorf("unsupported binary op %v", v.Op)
	}
	return 0, fmt.Errorf("unsupported expression node %T", n)
}
