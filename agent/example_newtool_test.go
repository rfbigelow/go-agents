package agent_test

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/rfbigelow/go-agents/agent"
)

// WeatherInput is the input of the get_weather tool. Fields are optional
// unless tagged "required".
type WeatherInput struct {
	City string `json:"city" jsonschema:"required" jsonschema_description:"City name, without the country"`
	Unit string `json:"unit" jsonschema:"enum=celsius,enum=fahrenheit"`
}

// The input schema is derived from the WeatherInput struct, and the function
// receives the decoded arguments.
func ExampleNewTool() {
	tool, err := agent.NewTool("get_weather", "Get the current weather for a city",
		func(_ context.Context, in WeatherInput) (string, error) {
			if in.Unit == "fahrenheit" {
				return "64°F in " + in.City, nil
			}
			return "18°C in " + in.City, nil
		})
	if err != nil {
		panic(err)
	}
	// To require human approval, set tool.HITL = true before registering it.
	if err := agent.NewToolRegistry().Register(tool); err != nil {
		panic(err)
	}

	schema, err := json.MarshalIndent(tool.InputSchema, "", "  ")
	if err != nil {
		panic(err)
	}
	fmt.Println(string(schema))

	// The agent does this when the model calls the tool.
	result, err := tool.Execute(context.Background(), json.RawMessage(`{"city":"Oslo"}`))
	if err != nil {
		panic(err)
	}
	fmt.Println(result[0].OfText.Text)

	// Output:
	// {
	//   "properties": {
	//     "city": {
	//       "type": "string",
	//       "description": "City name, without the country"
	//     },
	//     "unit": {
	//       "type": "string",
	//       "enum": [
	//         "celsius",
	//         "fahrenheit"
	//       ]
	//     }
	//   },
	//   "required": [
	//     "city"
	//   ],
	//   "type": "object",
	//   "additionalProperties": false
	// }
	// 18°C in Oslo
}
