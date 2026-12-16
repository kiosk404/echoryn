// Package toolreg defines the tool registry and execution pipeline.
//
// A tool is a contract object, not a bare function: it declares its schema,
// how to project call/result for a UI, whether it is concurrency safe, and its
// execution-time budget. Execution always goes through Pipeline, which applies
// pre-execution decisions, approval, middleware wrapping, timeout, panic
// normalization and post-execution rewrites in one place.
package toolreg

import (
	"context"
	"encoding/json"
	"time"
)

// Call is one model-initiated invocation.
type Call struct {
	ID   string          `json:"id"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args,omitempty"`
}

// Result is what the model sees. Failures are represented as results with
// IsError set, not as Go errors: the loop must be able to log a tool result for
// every call, including failed ones.
type Result struct {
	Content  string            `json:"content"`
	IsError  bool              `json:"is_error,omitempty"`
	Metadata map[string]string `json:"metadata,omitempty"`
}

// CallContext carries loop state into a tool without exposing loop types.
type CallContext struct {
	SessionID  string
	Turn       int
	Step       int
	ToolCallID string
}

// Definition is the tool contract.
type Definition struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Schema      json.RawMessage `json:"schema,omitempty"`

	// Execute runs the tool. Args is the raw JSON produced by the model.
	Execute func(ctx context.Context, args json.RawMessage, cc CallContext) (Result, error)

	// IsConcurrencySafe classifies the call. Only an explicit true is treated as
	// safe; nil, false or a panic all mean exclusive execution (fail closed).
	IsConcurrencySafe func(args json.RawMessage) bool

	// Timeout is a cooperative execution budget enforced by the pipeline.
	Timeout time.Duration

	// PresentCall/PresentResult are pure projections for UI cards; they must not
	// mutate state so they remain replayable.
	PresentCall   func(args json.RawMessage) any
	PresentResult func(args json.RawMessage, res Result) any

	// Guidance is injected into the system prompt alongside the tool list.
	Guidance string `json:"guidance,omitempty"`
}
