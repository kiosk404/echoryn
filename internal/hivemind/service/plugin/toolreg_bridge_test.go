package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/kiosk404/echoryn/internal/hivemind/runtime/toolreg"
)

func TestToolRegSchema(t *testing.T) {
	raw := ToolRegSchema([]ParameterDef{
		{Name: "query", Type: "string", Description: "search text", Required: true},
		{Name: "limit", Type: "number"},
		{Name: "flag"},
	})
	var schema struct {
		Type       string                    `json:"type"`
		Properties map[string]map[string]any `json:"properties"`
		Required   []string                  `json:"required"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("schema is not JSON: %v", err)
	}
	if schema.Type != "object" {
		t.Errorf("type = %q", schema.Type)
	}
	if schema.Properties["query"]["type"] != "string" || schema.Properties["query"]["description"] != "search text" {
		t.Errorf("query property = %+v", schema.Properties["query"])
	}
	if schema.Properties["flag"]["type"] != "string" {
		t.Errorf("empty type not defaulted: %+v", schema.Properties["flag"])
	}
	if len(schema.Required) != 1 || schema.Required[0] != "query" {
		t.Errorf("required = %v", schema.Required)
	}
}

func TestToToolRegDefinitionExecutes(t *testing.T) {
	def := ToolDefinition{
		Name:        "echo",
		Description: "echoes",
		Parameters:  []ParameterDef{{Name: "text", Type: "string", Required: true}},
		Handler: func(_ context.Context, params map[string]interface{}) (interface{}, error) {
			return params["text"].(string), nil
		},
		IsConcurrencySafe: true,
	}
	regDef := ToToolRegDefinition(def)

	if regDef.Name != "echo" || regDef.Description != "echoes" {
		t.Errorf("definition = %+v", regDef)
	}
	if !regDef.IsConcurrencySafe(nil) {
		t.Error("concurrency safety not carried over")
	}

	res, err := regDef.Execute(context.Background(), json.RawMessage(`{"text":"hi"}`), toolreg.CallContext{})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Content != "hi" || res.IsError {
		t.Errorf("result = %+v", res)
	}
}

func TestToToolRegDefinitionMarshalsStructuredResult(t *testing.T) {
	regDef := ToToolRegDefinition(ToolDefinition{
		Name: "structured",
		Handler: func(context.Context, map[string]interface{}) (interface{}, error) {
			return map[string]int{"count": 2}, nil
		},
	})
	res, err := regDef.Execute(context.Background(), nil, toolreg.CallContext{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Content != `{"count":2}` {
		t.Errorf("content = %q", res.Content)
	}
}

func TestToToolRegDefinitionErrors(t *testing.T) {
	regDef := ToToolRegDefinition(ToolDefinition{
		Name: "boom",
		Handler: func(context.Context, map[string]interface{}) (interface{}, error) {
			return nil, errors.New("nope")
		},
	})
	if _, err := regDef.Execute(context.Background(), json.RawMessage(`{}`), toolreg.CallContext{}); err == nil {
		t.Error("handler error swallowed")
	}
	if _, err := regDef.Execute(context.Background(), json.RawMessage(`{`), toolreg.CallContext{}); err == nil {
		t.Error("invalid args accepted")
	}
}

func TestRegisterPluginToolsRollsBackOnConflict(t *testing.T) {
	reg := toolreg.NewRegistry()
	defs := []ToolDefinition{
		{Name: "a", Handler: func(context.Context, map[string]interface{}) (interface{}, error) { return "a", nil }},
		{Name: "a", Handler: func(context.Context, map[string]interface{}) (interface{}, error) { return "a", nil }},
	}
	if err := RegisterPluginTools(reg, defs); err == nil {
		t.Fatal("duplicate registration succeeded")
	}
	if _, ok := reg.Get("a"); ok {
		t.Error("first registration left behind after rollback")
	}
}
