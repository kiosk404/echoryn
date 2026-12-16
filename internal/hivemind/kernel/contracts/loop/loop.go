// Package loop is the DTO-abstracted contract for the agent execution loop.
//
// Unlike the other contracts packages (which are service-name catalogs), this
// one defines its own value types — RunRequest, Event, ToolCall, ToolResult,
// TokenUsage — so consumers depend on a stable, domain-free shape instead of
// the concrete *runtime.AgentRunner and its entity types. The runtime package
// provides a LoopAdapter that converts between these DTOs and the domain types.
package loop

import (
	"context"

	"github.com/kiosk404/echoryn/internal/hivemind/kernel"
)

// ServiceName is the kernel service under which a Loop Service is registered.
const ServiceName = "loop.service"

// EventType identifies the kind of a streaming event.
type EventType string

const (
	EventTextDelta        EventType = "text_delta"
	EventReasoningDelta   EventType = "reasoning_delta"
	EventToolCallStart    EventType = "tool_call_start"
	EventToolCallEnd      EventType = "tool_call_end"
	EventRunStatus        EventType = "run_status"
	EventError            EventType = "error"
	EventDone             EventType = "done"
	EventSubAgentSpawned  EventType = "subagent_spawned"
	EventSubAgentComplete EventType = "subagent_completed"
)

// ToolCall describes an in-flight tool invocation.
type ToolCall struct {
	ID        string
	Name      string
	Arguments string
}

// ToolResult describes the outcome of a tool invocation.
type ToolResult struct {
	ToolCallID string
	Name       string
	Content    string
	Error      string
}

// TokenUsage reports token accounting for a run.
type TokenUsage struct {
	PromptTokens     int64
	CompletionTokens int64
	TotalTokens      int64
}

// Event is one streamed event. It mirrors entity.AgentEvent but carries only
// DTO types, so the loop contract never leaks the domain package.
type Event struct {
	Type           EventType
	Delta          string
	ReasoningDelta string
	ToolCall       *ToolCall
	ToolResult     *ToolResult
	RunStatus      string
	Error          string
	Usage          *TokenUsage
	SubAgentID     string
	SubAgentResult string
}

// RunRequest is the DTO input to Service.Run. It uses only primitives.
type RunRequest struct {
	AgentID   string
	SessionID string
	Input     string
	IsTrigger bool
}

// Stream yields events until Recv returns io.EOF.
type Stream interface {
	Recv() (Event, error)
}

// Service is the loop execution surface consumers depend on.
type Service interface {
	Run(ctx context.Context, req RunRequest) (Stream, error)
	Abort(ctx context.Context, runID string) error
	LastRunID(sessionID string) string
}

// From resolves the loop Service from the kernel context.
func From(ctx kernel.Context) (Service, bool) {
	v, ok := ctx.Service(ServiceName)
	if !ok {
		return nil, false
	}
	s, ok := v.(Service)
	return s, ok
}
