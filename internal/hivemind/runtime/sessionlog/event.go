// Package sessionlog implements the append-only session event log that is the
// single source of truth for a conversation.
//
// The model-visible history is never stored directly: it is derived from the
// log by DeriveMessages, so every request can be reconstructed from the events
// that produced it. Compaction and rewrites do not delete history; they append
// a surface event with a replace operation, which keeps the log auditable.
//
// Invariants:
//   - Seq is dense and starts at 0.
//   - Events are immutable once appended; Events returns a copy.
//   - DeriveMessages is a pure function of the event slice.
package sessionlog

import (
	"encoding/json"

	"github.com/kiosk404/echoryn/internal/hivemind/runtime/llmstream"
)

// EventType identifies a persisted event.
type EventType string

const (
	TurnStart         EventType = "turn/start"
	TurnEnd           EventType = "turn/end"
	StepStart         EventType = "step/start"
	StepEnd           EventType = "step/end"
	UserMessage       EventType = "user/message"
	DeveloperMessage  EventType = "developer/message"
	SystemMessage     EventType = "system/message"
	AssistantMessage  EventType = "assistant/message"
	AssistantAttempt  EventType = "assistant/attempt"
	ToolCall          EventType = "tool/call"
	ToolResult        EventType = "tool/result"
	RequestHeader     EventType = "request/header"
	RequestContext    EventType = "request/context"
	SessionEndSeed    EventType = "session/end-seed"
	CompactionStart   EventType = "compaction/start"
	CompactionSummary EventType = "compaction/summary"
	CompactionEnd     EventType = "compaction/end"
)

// IsSurface reports whether the event can contribute a model-visible message.
func (t EventType) IsSurface() bool {
	switch t {
	case SystemMessage, DeveloperMessage, UserMessage, AssistantMessage, ToolResult:
		return true
	default:
		return false
	}
}

// Surface operation kinds.
const (
	SurfaceAppend  = "append"
	SurfaceReplace = "replace"
)

// SurfaceOp describes how a surface event affects the derived history.
type SurfaceOp struct {
	// Op is SurfaceAppend or SurfaceReplace.
	Op string `json:"op"`

	// StartSeq and EndSeq bound the replaced inclusive range (replace only).
	StartSeq int64 `json:"start_seq,omitempty"`
	EndSeq   int64 `json:"end_seq,omitempty"`
}

// Event is one immutable log entry.
type Event struct {
	Seq  int64           `json:"seq"`
	Time int64           `json:"time"` // UnixMilli
	Type EventType       `json:"type"`
	Data json.RawMessage `json:"data,omitempty"`

	// SurfaceOp is set on surface events.
	SurfaceOp *SurfaceOp `json:"surface_op,omitempty"`

	// SourceEventSeqs records the events a replace op supersedes.
	SourceEventSeqs []int64 `json:"source_seqs,omitempty"`
}

// --- Payloads ---

// TurnRef identifies a turn and, when non-zero, a step.
type TurnRef struct {
	Turn int `json:"turn"`
	Step int `json:"step,omitempty"`
}

// Turn end reasons.
const (
	ReasonCompleted = "completed"
	ReasonAborted   = "aborted"
	ReasonRejected  = "rejected"
	ReasonMaxSteps  = "max-steps"
	ReasonError     = "error"
)

// TurnEndData closes a turn.
type TurnEndData struct {
	Turn   int    `json:"turn"`
	Reason string `json:"reason"`
}

// MessageData carries a plain message (system/developer/user).
type MessageData struct {
	Message llmstream.Message `json:"message"`
}

// AssistantData carries a completed assistant message plus accounting.
type AssistantData struct {
	Message llmstream.Message `json:"message"`
	Model   string            `json:"model,omitempty"`
	Usage   *llmstream.Usage  `json:"usage,omitempty"`
}

// AttemptData records a failed attempt. It is logged but never derived into
// the model-visible history.
type AttemptData struct {
	Message llmstream.Message `json:"message,omitempty"`
	Failure string            `json:"failure"`
}

// ToolCallData records a model-initiated call.
type ToolCallData struct {
	CallID string          `json:"call_id"`
	Name   string          `json:"name"`
	Args   json.RawMessage `json:"args,omitempty"`
}

// ToolResultData records the model-visible outcome of a call.
type ToolResultData struct {
	CallID  string `json:"call_id"`
	Name    string `json:"name,omitempty"`
	Content string `json:"content"`
	IsError bool   `json:"is_error,omitempty"`
}

// RequestHeaderData records the resolved provider/model/parameters for a
// request, making "why did the model see this" answerable offline.
type RequestHeaderData struct {
	Provider    string   `json:"provider,omitempty"`
	Model       string   `json:"model,omitempty"`
	Tools       []string `json:"tools,omitempty"`
	Temperature *float64 `json:"temperature,omitempty"`
	MaxTokens   int      `json:"max_tokens,omitempty"`
}

// RequestContextData records routing/capacity decisions.
type RequestContextData struct {
	Window     int    `json:"window,omitempty"`
	PromptMode string `json:"prompt_mode,omitempty"`
}

// SessionEndSeedData marks the boundary between inherited prefix and this
// session's own work.
type SessionEndSeedData struct {
	SeedSeq int64 `json:"seed_seq"`
}

// CompactionData summarizes a compaction window.
type CompactionData struct {
	StartSeq int64  `json:"start_seq,omitempty"`
	EndSeq   int64  `json:"end_seq,omitempty"`
	Summary  string `json:"summary,omitempty"`
}
