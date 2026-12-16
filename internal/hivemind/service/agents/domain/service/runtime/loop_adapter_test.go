package runtime

import (
	"testing"

	loopcontract "github.com/kiosk404/echoryn/internal/hivemind/kernel/contracts/loop"
	"github.com/kiosk404/echoryn/internal/hivemind/service/agents/domain/entity"
)

func TestToContractEventTextDelta(t *testing.T) {
	ev := &entity.AgentEvent{Type: entity.EventTextDelta, Delta: "hello"}
	got := toContractEvent(ev)
	if got.Type != loopcontract.EventTextDelta || got.Delta != "hello" {
		t.Fatalf("unexpected DTO: %+v", got)
	}
	if got.ToolCall != nil || got.ToolResult != nil || got.Usage != nil {
		t.Fatalf("nil nested fields must stay nil: %+v", got)
	}
}

func TestToContractEventToolCall(t *testing.T) {
	ev := &entity.AgentEvent{
		Type:     entity.EventToolCallStart,
		ToolCall: &entity.ToolCall{ID: "c1", Name: "search", Arguments: `{"q":"x"}`},
	}
	got := toContractEvent(ev)
	if got.ToolCall == nil || got.ToolCall.ID != "c1" || got.ToolCall.Name != "search" || got.ToolCall.Arguments != `{"q":"x"}` {
		t.Fatalf("tool call not converted: %+v", got.ToolCall)
	}
}

func TestToContractEventToolResult(t *testing.T) {
	ev := &entity.AgentEvent{
		Type:       entity.EventToolCallEnd,
		ToolResult: &entity.ToolResult{ToolCallID: "c1", Name: "search", Content: "ok", Error: ""},
	}
	got := toContractEvent(ev)
	if got.ToolResult == nil || got.ToolResult.ToolCallID != "c1" || got.ToolResult.Content != "ok" {
		t.Fatalf("tool result not converted: %+v", got.ToolResult)
	}
}

func TestToContractEventUsageAndStatus(t *testing.T) {
	ev := &entity.AgentEvent{
		Type:      entity.EventDone,
		RunStatus: entity.RunStatusCompleted,
		Usage:     &entity.TokenUsage{PromptTokens: 10, CompletionTokens: 20, TotalTokens: 30},
	}
	got := toContractEvent(ev)
	if got.RunStatus != string(entity.RunStatusCompleted) {
		t.Fatalf("run status = %q", got.RunStatus)
	}
	if got.Usage == nil || got.Usage.PromptTokens != 10 || got.Usage.CompletionTokens != 20 || got.Usage.TotalTokens != 30 {
		t.Fatalf("usage not converted: %+v", got.Usage)
	}
}
