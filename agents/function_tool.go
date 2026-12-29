package agents

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
)

// NewTool builds a Tool from a typed Go function: A (a struct or pointer to
// one) is reflected into a strict JSON Schema the arguments are validated
// against (spec §2.7h), and R goes back to the model as JSON unless already a
// string. It panics when A cannot be made strict — see decisions §5.11.
func NewTool[A any, R any](
	name, description string,
	fn func(ctx context.Context, tc *ToolContext, args A) (R, error),
) *Tool {
	return newTypedTool(name, description, true, fn)
}

// NewToolNonStrict is NewTool without the strict-mode rewrite: ",omitempty"
// fields stay optional and no shape panics; arguments are still validated.
func NewToolNonStrict[A any, R any](
	name, description string,
	fn func(ctx context.Context, tc *ToolContext, args A) (R, error),
) *Tool {
	return newTypedTool(name, description, false, fn)
}

// newTypedTool is the shared body of NewTool and NewToolNonStrict; the two
// differ only in the strictness of the schema they generate.
func newTypedTool[A any, R any](
	name, description string,
	strict bool,
	fn func(ctx context.Context, tc *ToolContext, args A) (R, error),
) *Tool {
	// Name the constructor in panics so they blame the call the programmer wrote.
	ctor := "NewTool"
	if !strict {
		ctor = "NewToolNonStrict"
	}
	// Tool parameters must serialize to a JSON object, so A must be a struct
	// (or pointer to one).
	if argType := reflect.TypeFor[A](); !isStructKind(argType) {
		panic(fmt.Sprintf("agents: %s(%q): args type %s is not a struct (or pointer to struct); tool parameters must be a JSON object", ctor, name, argType))
	}
	schema, err := SchemaFor[A](strict)
	if err != nil {
		panic(fmt.Sprintf("agents: %s(%q): schema generation failed: %v", ctor, name, err))
	}
	// Compiled once per tool, not per call: a schema does not change between turns.
	validator := newSchemaValidator(schema)
	return &Tool{
		Name:                 name,
		Description:          description,
		ParamsJSONSchema:     schema,
		Strict:               strict,
		FailureErrorFunction: DefaultToolErrorFunction,
		OnInvoke: func(ctx context.Context, tc *ToolContext, argsJSON string) (ToolResult, error) {
			var args A
			if err := decodeToolArgs(name, validator, argsJSON, &args); err != nil {
				return ToolResult{}, err
			}
			out, err := fn(ctx, tc, args)
			if err != nil {
				// Keep reported usage without rendering a failed callback's output.
				switch any(out).(type) {
				case ToolResult, *ToolResult:
					return ToolResult{Usage: resultFromValue(out).Usage}, err
				}
				return ToolResult{}, err
			}
			// A tool that returns a ToolResult means it; anything else is wrapped,
			// so the ordinary `return "sunny", nil` keeps working.
			return resultFromValue(out), nil
		},
	}
}

// isStructKind reports whether t is a struct or a pointer to one — the only
// argument shapes a tool accepts, since parameters must be a JSON object.
func isStructKind(t reflect.Type) bool {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t.Kind() == reflect.Struct
}

// toolArgumentsJSONError marks arguments that were not decodable JSON at all,
// for DefaultToolErrorFunction's wording; unwraps to a *ModelBehaviorError.
type toolArgumentsJSONError struct {
	mbe   *ModelBehaviorError
	cause error // the underlying JSON syntax error
}

func (e *toolArgumentsJSONError) Error() string { return e.mbe.Error() }
func (e *toolArgumentsJSONError) Unwrap() error { return e.mbe }

// decodeToolArgs validates and decodes the model's JSON arguments into dst;
// every failure is a *ModelBehaviorError (spec §2.7h). Empty reads as "{}".
func decodeToolArgs(toolName string, v *schemaValidator, argsJSON string, dst any) error {
	trimmed := strings.TrimSpace(argsJSON)
	trimmed = cmp.Or(trimmed, "{}")
	var parsed any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return &toolArgumentsJSONError{
			mbe:   NewModelBehaviorError("Invalid JSON input for tool %s: %v", toolName, err),
			cause: err,
		}
	}
	if _, ok := parsed.(map[string]any); !ok {
		return NewModelBehaviorError("Invalid JSON input for tool %s: expected a JSON object", toolName)
	}
	// Fill in schema defaults before validating, so a documented default reaches
	// the tool rather than a zero value.
	filled := v.ApplyDefaults([]byte(trimmed))
	// Validate the whole schema, nested included: a nested missing required field
	// or type mismatch must not reach the tool as an unnoticed zero value.
	if err := v.Validate(filled); err != nil {
		return NewModelBehaviorError("Invalid JSON input for tool %s: %v", toolName, err)
	}
	if err := json.Unmarshal(filled, dst); err != nil {
		return NewModelBehaviorError("Invalid JSON input for tool %s: %v", toolName, err)
	}
	return nil
}

// NewRawTool builds a Tool from a runtime JSON Schema map and a function
// taking raw JSON arguments; it errors where NewTool panics (decisions §5.11).
// The schema is normalized to strict on a deep copy; clear Strict and set
// ParamsJSONSchema on the result to advertise one verbatim.
func NewRawTool(
	name, description string,
	paramsSchema map[string]any,
	fn func(ctx context.Context, tc *ToolContext, argsJSON string) (ToolResult, error),
) (*Tool, error) {
	normalized, err := ensureStrictSchemaCopy(paramsSchema)
	if err != nil {
		return nil, fmt.Errorf("raw function tool %q: strict schema normalization failed: %w", name, err)
	}
	return &Tool{
		Name:                 name,
		Description:          description,
		ParamsJSONSchema:     normalized,
		Strict:               true,
		FailureErrorFunction: DefaultToolErrorFunction,
		OnInvoke:             fn,
	}, nil
}
