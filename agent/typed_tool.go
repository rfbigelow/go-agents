package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/invopop/jsonschema"
)

// ErrInvalidToolInput is returned by NewTool, wrapped with the reason, when
// no valid input schema can be derived from the input type.
var ErrInvalidToolInput = errors.New("invalid tool input type")

// ToolOutput is what the function passed to NewTool can return: a string for
// a plain text result, or content blocks (see ToolContent).
type ToolOutput interface {
	string | []ToolContent
}

// NewTool creates a Tool whose input schema is derived from the struct type
// In (S2.4). The arguments of each call are decoded into an In before fn is
// called:
//
//	type WeatherInput struct {
//		City string `json:"city" jsonschema:"required,description=The city name"`
//		Unit string `json:"unit" jsonschema:"enum=celsius,enum=fahrenheit"`
//	}
//
//	tool, err := agent.NewTool("get_weather", "Get the current weather for a city",
//		func(ctx context.Context, in WeatherInput) (string, error) { ... })
//
// Use struct{} for a tool without input. To require human approval, set HITL
// on the returned Tool.
//
// The tags are those of github.com/invopop/jsonschema, as in the Anthropic
// SDK's own tool helper. A field is optional unless its tag says "required".
// Commas separate the parts of a jsonschema tag, so put a description that
// contains commas in a jsonschema_description tag instead. A type that
// implements json.Unmarshaler needs a JSONSchema method to describe its JSON
// form.
//
// Arguments that can't be decoded are reported to the model as an error
// result, and fn is not called. They are not validated against the schema:
// an omitted field has its zero value even if it is required or has a
// default, so fn must check the values it depends on.
//
// NewTool returns ErrNilToolFunc if fn is nil, and an error that wraps
// ErrInvalidToolInput if In is not a struct, is recursive, contains a type
// that JSON can't represent, or has tags that put oneOf, anyOf or allOf at the
// top level of the schema, which the API rejects. Set Tool.InputSchema by hand
// for such inputs.
func NewTool[In any, Out ToolOutput](name, description string, fn func(ctx context.Context, in In) (Out, error)) (Tool, error) {
	if fn == nil {
		return Tool{}, fmt.Errorf("tool %q: %w", name, ErrNilToolFunc)
	}
	schema, err := inputSchema(reflect.TypeFor[In]())
	if err != nil {
		return Tool{}, fmt.Errorf("tool %q: %w", name, err)
	}
	return Tool{
		Name:        name,
		Description: description,
		InputSchema: schema,
		Execute: func(ctx context.Context, args json.RawMessage) ([]ToolContent, error) {
			var in In
			if err := json.Unmarshal(args, &in); err != nil {
				return nil, fmt.Errorf("invalid arguments: %w", err)
			}
			out, err := fn(ctx, in)
			if err != nil {
				return nil, err
			}
			if text, ok := any(out).(string); ok {
				return TextContent(text), nil
			}
			return any(out).([]ToolContent), nil
		},
	}, nil
}

// maxSchemaTypes limits how many types an input schema can contain. Nested
// types are inlined, so a recursive type would never end, and the resulting
// stack overflow can't be recovered.
const maxSchemaTypes = 10_000

// inputSchema derives a tool input schema from a struct type.
func inputSchema(t reflect.Type) (schema anthropic.ToolInputSchemaParam, err error) {
	invalid := func(reason string) error {
		return fmt.Errorf("%w %s: %s", ErrInvalidToolInput, t, reason)
	}
	if t.Kind() != reflect.Struct {
		return schema, invalid("not a struct")
	}

	// The reflector reports unsupported types by panicking.
	defer func() {
		if p := recover(); p != nil {
			err = invalid(fmt.Sprint(p))
		}
	}()
	types := 0
	reflector := jsonschema.Reflector{
		Anonymous:                  true,
		DoNotReference:             true,
		RequiredFromJSONSchemaTags: true,
		// Called for every type. Returning nil keeps the default schema.
		Mapper: func(reflect.Type) *jsonschema.Schema {
			if types++; types > maxSchemaTypes {
				panic("recursive, or too many nested types")
			}
			return nil
		},
	}
	s := reflector.ReflectFromType(t)
	s.Version = ""
	if s.Type != "object" {
		return schema, invalid("its schema is not an object schema")
	}
	if s.OneOf != nil || s.AnyOf != nil || s.AllOf != nil {
		return schema, invalid("oneOf, anyOf and allOf are not supported at the top level")
	}

	raw, err := json.Marshal(s)
	if err != nil {
		return schema, invalid(err.Error())
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		return schema, invalid(err.Error())
	}
	if s.Properties != nil {
		// Unlike the decoded map, this keeps the order of the fields, which
		// the model tends to follow.
		schema.Properties = s.Properties
	}
	return schema, nil
}
