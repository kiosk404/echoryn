package plugin

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/kiosk404/echoryn/internal/hivemind/runtime/toolreg"
)

// ToolRegSchema converts a plugin tool's parameter list into JSON Schema.
func ToolRegSchema(params []ParameterDef) json.RawMessage {
	props := make(map[string]any, len(params))
	required := make([]string, 0, len(params))
	for _, p := range params {
		typ := p.Type
		if typ == "" {
			typ = "string"
		}
		prop := map[string]any{"type": typ}
		if p.Description != "" {
			prop["description"] = p.Description
		}
		props[p.Name] = prop
		if p.Required {
			required = append(required, p.Name)
		}
	}

	schema := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		schema["required"] = required
	}
	raw, err := json.Marshal(schema)
	if err != nil {
		// The map only contains strings and maps, so marshaling cannot fail.
		return nil
	}
	return raw
}

// ToToolRegDefinition adapts a plugin tool to the toolreg execution contract.
//
// The adapter keeps the existing handler untouched; policy (approval, timeout,
// rewriting) is applied by toolreg.Pipeline around it. Structured results are
// serialized to JSON, plain strings are passed through so the model does not see
// escaping noise.
func ToToolRegDefinition(def ToolDefinition) toolreg.Definition {
	return toolreg.Definition{
		Name:        def.Name,
		Description: def.Description,
		Schema:      ToolRegSchema(def.Parameters),
		Execute: func(ctx context.Context, args json.RawMessage, _ toolreg.CallContext) (toolreg.Result, error) {
			params, err := decodeToolArgs(args)
			if err != nil {
				return toolreg.Result{}, fmt.Errorf("tool %q: %w", def.Name, err)
			}
			out, err := def.Handler(ctx, params)
			if err != nil {
				return toolreg.Result{}, err
			}
			content, err := toolContent(out)
			if err != nil {
				return toolreg.Result{}, fmt.Errorf("tool %q: %w", def.Name, err)
			}
			return toolreg.Result{Content: content}, nil
		},
		IsConcurrencySafe: func(json.RawMessage) bool { return def.IsConcurrencySafe },
	}
}

// RegisterPluginTools registers every definition into reg. On the first error
// the already-registered tools are removed and the error is returned.
func RegisterPluginTools(reg *toolreg.Registry, defs []ToolDefinition) error {
	disposers := make([]func(), 0, len(defs))
	for _, def := range defs {
		d, err := reg.Register(ToToolRegDefinition(def))
		if err != nil {
			for i := len(disposers) - 1; i >= 0; i-- {
				disposers[i]()
			}
			return err
		}
		disposers = append(disposers, d)
	}
	return nil
}

func decodeToolArgs(args json.RawMessage) (map[string]interface{}, error) {
	if len(args) == 0 || string(args) == "null" {
		return map[string]interface{}{}, nil
	}
	var params map[string]interface{}
	if err := json.Unmarshal(args, &params); err != nil {
		return nil, fmt.Errorf("decode arguments: %w", err)
	}
	if params == nil {
		params = map[string]interface{}{}
	}
	return params, nil
}

func toolContent(out interface{}) (string, error) {
	if out == nil {
		return "", nil
	}
	if s, ok := out.(string); ok {
		return s, nil
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return "", fmt.Errorf("encode result: %w", err)
	}
	return string(raw), nil
}
