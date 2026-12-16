package runtime

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/kiosk404/echoryn/internal/hivemind/runtime/llmstream"
	"github.com/kiosk404/echoryn/internal/hivemind/service/agents/domain/entity"
	llmEntity "github.com/kiosk404/echoryn/internal/hivemind/service/llm/domain/entity"
	"github.com/kiosk404/echoryn/internal/hivemind/service/plugin"
)

func engineIntPtr(i int) *int { return &i }

type fakeEngineModel struct {
	scripts [][]*schema.Message
	calls   int
}

func (f *fakeEngineModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	return nil, errors.New("not implemented")
}

func (f *fakeEngineModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	if f.calls >= len(f.scripts) {
		return nil, errors.New("script exhausted")
	}
	chunks := f.scripts[f.calls]
	f.calls++
	return schema.StreamReaderFromArray(chunks), nil
}

func TestAgentloopEngineRunOnce(t *testing.T) {
	fm := &fakeEngineModel{scripts: [][]*schema.Message{
		{
			{
				Role: schema.Assistant,
				ToolCalls: []schema.ToolCall{{
					Index: engineIntPtr(0), ID: "c1", Type: "function",
					Function: schema.FunctionCall{Name: "echo", Arguments: `{"x":1}`},
				}},
				ResponseMeta: &schema.ResponseMeta{Usage: &schema.TokenUsage{PromptTokens: 2, CompletionTokens: 3, TotalTokens: 5}},
			},
		},
		{
			{
				Role:         schema.Assistant,
				Content:      "done",
				ResponseMeta: &schema.ResponseMeta{Usage: &schema.TokenUsage{PromptTokens: 4, CompletionTokens: 6, TotalTokens: 10}},
			},
		},
	}}

	req := &TurnRequest{
		Agent: &entity.Agent{ModelRef: llmEntity.ModelRef{ProviderID: "p", ModelID: "m"}},
		Messages: []*schema.Message{
			{Role: schema.System, Content: "sys"},
			{Role: schema.User, Content: "hi"},
		},
		ToolDefs: []plugin.ToolDefinition{{
			Name: "echo",
			Handler: func(context.Context, map[string]interface{}) (interface{}, error) {
				return "ok", nil
			},
		}},
		Session: &entity.Session{ID: "s1"},
	}

	engine := &agentloopEngine{maxSteps: 5}
	res, err := engine.runOnce(context.Background(), req, fm)
	if err != nil {
		t.Fatalf("runOnce: %v", err)
	}

	if res.FinalMessage == nil || res.FinalMessage.Content != "done" {
		t.Fatalf("final = %+v", res.FinalMessage)
	}
	if len(res.IntermediateMessages) != 2 {
		t.Fatalf("intermediates = %d: %+v", len(res.IntermediateMessages), res.IntermediateMessages)
	}
	if res.IntermediateMessages[0].Role != schema.Assistant || len(res.IntermediateMessages[0].ToolCalls) != 1 {
		t.Errorf("assistant intermediate = %+v", res.IntermediateMessages[0])
	}
	if res.IntermediateMessages[1].Role != schema.Tool || res.IntermediateMessages[1].Content != "ok" {
		t.Errorf("tool intermediate = %+v", res.IntermediateMessages[1])
	}
	if res.Usage == nil || res.Usage.TotalTokens != 15 {
		t.Errorf("usage = %+v", res.Usage)
	}
	if res.ModelRef.ModelID != "m" {
		t.Errorf("model ref = %+v", res.ModelRef)
	}
}

func TestSplitLastUser(t *testing.T) {
	history, input := splitLastUser([]llmstream.Message{
		llmstream.Text(llmstream.RoleSystem, "sys"),
		llmstream.Text(llmstream.RoleUser, "hi"),
	})
	if len(history) != 1 || history[0].Role != llmstream.RoleSystem {
		t.Errorf("history = %+v", history)
	}
	if input == nil || input.Text() != "hi" {
		t.Errorf("input = %+v", input)
	}

	history, input = splitLastUser([]llmstream.Message{llmstream.Text(llmstream.RoleSystem, "sys")})
	if len(history) != 1 || input != nil {
		t.Errorf("no-input split = %+v, %+v", history, input)
	}
}

func TestAgentloopEngineRejectsInvalidRequests(t *testing.T) {
	if _, err := (&agentloopEngine{}).Execute(context.Background(), &TurnRequest{}, nil); err == nil {
		t.Error("engine without fallback executor accepted")
	}
	if _, err := (&agentloopEngine{}).runOnce(context.Background(), &TurnRequest{}, &fakeEngineModel{}); err == nil {
		t.Error("runOnce without agent accepted")
	}
	if _, err := (&agentloopEngine{}).runOnce(context.Background(), &TurnRequest{Agent: &entity.Agent{}}, &fakeEngineModel{}); err == nil {
		t.Error("runOnce without messages accepted")
	}
}
