package agent_test

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/rfbigelow/go-agents/agent"
)

// Folder is recursive, so NewTool can't derive a schema from it.
type Folder struct {
	Name    string   `json:"name"`
	Folders []Folder `json:"folders"`
}

func (f Folder) count() int {
	n := 1
	for _, sub := range f.Folders {
		n += sub.count()
	}
	return n
}

// Write the input schema by hand when NewTool can't derive it, such as for a
// recursive input. The tool then decodes its own arguments.
func ExampleTool() {
	tool := agent.Tool{
		Name:        "create_folders",
		Description: "Create a folder and the folders inside it",
		InputSchema: anthropic.ToolInputSchemaParam{
			Properties: map[string]any{
				"root": map[string]any{"$ref": "#/$defs/folder"},
			},
			Required: []string{"root"},
			ExtraFields: map[string]any{
				"$defs": map[string]any{
					"folder": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"name": map[string]any{"type": "string"},
							"folders": map[string]any{
								"type":  "array",
								"items": map[string]any{"$ref": "#/$defs/folder"},
							},
						},
						"required": []string{"name"},
					},
				},
			},
		},
		Execute: func(_ context.Context, args json.RawMessage) ([]agent.ToolContent, error) {
			var in struct {
				Root Folder `json:"root"`
			}
			if err := json.Unmarshal(args, &in); err != nil {
				return nil, fmt.Errorf("invalid arguments: %w", err)
			}
			return agent.TextContent(fmt.Sprintf("created %d folders", in.Root.count())), nil
		},
	}
	if err := agent.NewToolRegistry().Register(tool); err != nil {
		panic(err)
	}

	// The agent does this when the model calls the tool.
	args := json.RawMessage(`{"root":{"name":"src","folders":[{"name":"cmd"},{"name":"lib"}]}}`)
	result, err := tool.Execute(context.Background(), args)
	if err != nil {
		panic(err)
	}
	fmt.Println(result[0].OfText.Text)

	// Output: created 3 folders
}
