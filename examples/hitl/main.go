package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/rfbigelow/go-agents/agent"
)

// In-memory store of "sent" messages. Mutex-guarded because dispatch.go
// runs approved tools in parallel; this example only flags one tool as
// HITL but list_sent and a future approved send_email could race.
type sentMessage struct {
	ID       int    `json:"id"`
	To       string `json:"to"`
	Subject  string `json:"subject"`
	Body     string `json:"-"`
	Priority string `json:"priority"`
}

var (
	sentMu sync.Mutex
	sent   []sentMessage
	nextID int
)

const systemPrompt = `You are an email assistant with two tools: send_email (sends a message; requires human approval) and list_sent (lists messages already sent in this session). When the user asks you to send mail, call send_email with to/subject/body, and a priority if they mention one. If approval is denied, acknowledge it and ask whether they want to revise the message — do not retry a denied send without new instructions from the user.`

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelDebug,
	}))

	scanner := bufio.NewScanner(os.Stdin)

	registry := agent.NewToolRegistry()
	registry.SetApprovalCallback(approvalCallback(scanner))
	registerTools(registry)

	client := anthropic.NewClient()
	completer := agent.NewAnthropicCompleter(client)

	a := agent.NewAgent(completer, registry, agent.Config{
		System:    systemPrompt,
		Model:     anthropic.ModelClaudeSonnet5_6,
		MaxTokens: 1024,
		Logger:    logger,
	})

	fmt.Println("HITL chat (type 'quit' to exit). Suggested script:")
	fmt.Println(`  > send a friendly hello email to alice@example.com with subject "Hi"`)
	fmt.Println("    (when prompted: y)")
	fmt.Println("  > now send a similar one to bob@example.com, high priority")
	fmt.Println("    (when prompted: n)")
	fmt.Println("  > what got sent?")
	fmt.Println()
	fmt.Println("Note: slog output goes to stderr; assistant text goes to stdout.")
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

// approvalCallback returns a callback that prompts on stderr and reads
// the human's decision from the shared stdin scanner. The scanner is
// shared with the input loop; this is safe because Agent.Run is
// synchronous and blocks the input loop until it returns, so the two
// readers never overlap.
func approvalCallback(scanner *bufio.Scanner) agent.ApprovalCallback {
	return func(_ context.Context, c agent.ToolCall) (bool, error) {
		var pretty bytes.Buffer
		if err := json.Indent(&pretty, c.Input, "  ", "  "); err != nil {
			pretty.Write(c.Input)
		}
		fmt.Fprintf(os.Stderr, "\n[approval] tool=%s\n  %s\nApprove? [y/N]: ",
			c.Name, pretty.String())
		if !scanner.Scan() {
			return false, nil
		}
		ans := strings.ToLower(strings.TrimSpace(scanner.Text()))
		return ans == "y" || ans == "yes", nil
	}
}

// sendEmailInput is the input of the send_email tool. NewTool derives the
// tool's input schema from it: fields are optional unless tagged "required".
type sendEmailInput struct {
	To       string `json:"to" jsonschema:"required,description=Recipient email address."`
	Subject  string `json:"subject" jsonschema:"required,description=Subject line."`
	Body     string `json:"body" jsonschema:"required,description=Message body."`
	Priority string `json:"priority" jsonschema:"enum=low,enum=normal,enum=high,description=Defaults to normal."`
}

func registerTools(r *agent.ToolRegistry) {
	listSent, err := agent.NewTool("list_sent",
		"Returns the messages already sent in this session as a JSON array of {id, to, subject, priority}.",
		func(context.Context, struct{}) (string, error) {
			sentMu.Lock()
			snapshot := make([]sentMessage, len(sent))
			copy(snapshot, sent)
			sentMu.Unlock()
			out, err := json.Marshal(snapshot)
			if err != nil {
				return "", fmt.Errorf("marshal: %w", err)
			}
			return string(out), nil
		})
	if err != nil {
		panic(err)
	}
	if err := r.Register(listSent); err != nil {
		panic(err)
	}

	sendEmail, err := agent.NewTool("send_email",
		"Sends an email message. Requires human approval before execution.",
		send)
	if err != nil {
		panic(err)
	}
	// Ask for human approval before each call.
	sendEmail.HITL = true
	if err := r.Register(sendEmail); err != nil {
		panic(err)
	}
}

// send runs the send_email tool. The library decodes the arguments but does
// not validate them against the schema, so send checks what it relies on. The
// model sees a returned error and can correct the call.
func send(_ context.Context, in sendEmailInput) (string, error) {
	if in.To == "" {
		return "", errors.New("to is required")
	}
	switch in.Priority {
	case "":
		in.Priority = "normal"
	case "low", "normal", "high":
	default:
		return "", fmt.Errorf("unknown priority %q", in.Priority)
	}

	sentMu.Lock()
	defer sentMu.Unlock()
	nextID++
	sent = append(sent, sentMessage{
		ID:       nextID,
		To:       in.To,
		Subject:  in.Subject,
		Body:     in.Body,
		Priority: in.Priority,
	})
	return fmt.Sprintf("sent: id=%d to=%s priority=%s", nextID, in.To, in.Priority), nil
}
