package runtime

import (
	"context"

	"github.com/cloudwego/eino/schema"
	loopcontract "github.com/kiosk404/echoryn/internal/hivemind/kernel/contracts/loop"
	"github.com/kiosk404/echoryn/internal/hivemind/service/agents/domain/entity"
)

// LoopAdapter adapts *AgentRunner to the domain-free loop contract. Consumers
// that depend on loopcontract.Service can swap the loop implementation without
// touching the runner's entity types.
type LoopAdapter struct {
	runner *AgentRunner
}

var _ loopcontract.Service = (*LoopAdapter)(nil)

// NewLoopAdapter wraps an AgentRunner as a loopcontract.Service.
func NewLoopAdapter(runner *AgentRunner) *LoopAdapter {
	return &LoopAdapter{runner: runner}
}

// NewContractStream exposes the domain event stream as a loop DTO stream.
// It lets in-module consumers (e.g. the IM gateway trigger path) keep using the
// runner's entity stream while the delivery layer works on loopcontract types.
func NewContractStream(sr *schema.StreamReader[*entity.AgentEvent]) loopcontract.Stream {
	return &streamAdapter{sr: sr}
}

func (a *LoopAdapter) Run(ctx context.Context, req loopcontract.RunRequest) (loopcontract.Stream, error) {
	sr, err := a.runner.Run(ctx, &RunRequest{
		AgentID:   req.AgentID,
		SessionID: req.SessionID,
		Input:     req.Input,
		IsTrigger: req.IsTrigger,
	})
	if err != nil {
		return nil, err
	}
	return &streamAdapter{sr: sr}, nil
}

func (a *LoopAdapter) Abort(ctx context.Context, runID string) error {
	return a.runner.Abort(ctx, runID)
}

func (a *LoopAdapter) LastRunID(sessionID string) string {
	return a.runner.LastRunID(sessionID)
}

// streamAdapter converts the domain event stream into loop DTO events.
type streamAdapter struct {
	sr *schema.StreamReader[*entity.AgentEvent]
}

func (s *streamAdapter) Recv() (loopcontract.Event, error) {
	ev, err := s.sr.Recv()
	if err != nil {
		return loopcontract.Event{}, err
	}
	return toContractEvent(ev), nil
}

// toContractEvent converts a domain AgentEvent into the loop DTO.
func toContractEvent(ev *entity.AgentEvent) loopcontract.Event {
	e := loopcontract.Event{
		Type:           loopcontract.EventType(ev.Type),
		Delta:          ev.Delta,
		ReasoningDelta: ev.ReasoningDelta,
		RunStatus:      string(ev.RunStatus),
		Error:          ev.Error,
		SubAgentID:     ev.SubAgentID,
		SubAgentResult: ev.SubAgentResult,
	}
	if ev.ToolCall != nil {
		e.ToolCall = &loopcontract.ToolCall{
			ID:        ev.ToolCall.ID,
			Name:      ev.ToolCall.Name,
			Arguments: ev.ToolCall.Arguments,
		}
	}
	if ev.ToolResult != nil {
		e.ToolResult = &loopcontract.ToolResult{
			ToolCallID: ev.ToolResult.ToolCallID,
			Name:       ev.ToolResult.Name,
			Content:    ev.ToolResult.Content,
			Error:      ev.ToolResult.Error,
		}
	}
	if ev.Usage != nil {
		e.Usage = &loopcontract.TokenUsage{
			PromptTokens:     ev.Usage.PromptTokens,
			CompletionTokens: ev.Usage.CompletionTokens,
			TotalTokens:      ev.Usage.TotalTokens,
		}
	}
	return e
}
