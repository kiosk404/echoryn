package einostep

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/kiosk404/echoryn/internal/hivemind/runtime/agentloop"
	"github.com/kiosk404/echoryn/internal/hivemind/runtime/llmstream"
	"github.com/kiosk404/echoryn/internal/hivemind/runtime/sessionlog"
	"github.com/kiosk404/echoryn/internal/hivemind/runtime/toolreg"
)

func intPtr(i int) *int { return &i }

type fakeModel struct {
	scripts [][]*schema.Message
	calls   int
	inputs  [][]*schema.Message
	opts    [][]model.Option
	err     error
}

func (f *fakeModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	return nil, errors.New("not implemented")
}

func (f *fakeModel) Stream(_ context.Context, input []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	f.inputs = append(f.inputs, input)
	f.opts = append(f.opts, opts)
	if f.err != nil {
		return nil, f.err
	}
	if f.calls >= len(f.scripts) {
		return nil, errors.New("script exhausted")
	}
	chunks := f.scripts[f.calls]
	f.calls++
	return schema.StreamReaderFromArray(chunks), nil
}

func TestStepAssemblesTextReasoningAndToolCall(t *testing.T) {
	fake := &fakeModel{scripts: [][]*schema.Message{{
		{Role: schema.Assistant, Content: "I'll ", ReasoningContent: "plan"},
		{Role: schema.Assistant, Content: "read."},
		{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{
			Index: intPtr(0), ID: "c1", Type: "function",
			Function: schema.FunctionCall{Name: "read", Arguments: `{"path"`},
		}}},
		{
			Role: schema.Assistant,
			ToolCalls: []schema.ToolCall{{
				Index:    intPtr(0),
				Function: schema.FunctionCall{Arguments: `:"a.txt"}`},
			}},
			ResponseMeta: &schema.ResponseMeta{Usage: &schema.TokenUsage{PromptTokens: 5, CompletionTokens: 6, TotalTokens: 11}},
		},
	}}}

	temp := 0.2
	step := &Step{Model: fake, ModelName: "fake", Temperature: &temp, MaxTokens: 100}
	res, err := step.Step(context.Background(), agentloop.StepRequest{
		Messages: []llmstream.Message{llmstream.Text(llmstream.RoleUser, "hi")},
		Tools:    []toolreg.Definition{{Name: "read", Description: "read a file", Schema: json.RawMessage(`{"type":"object"}`)}},
	})
	if err != nil {
		t.Fatalf("Step: %v", err)
	}

	if got := res.Message.Text(); got != "I'll read." {
		t.Errorf("text = %q", got)
	}
	if len(res.ToolCalls) != 1 {
		t.Fatalf("calls = %+v", res.ToolCalls)
	}
	if res.ToolCalls[0].ID != "c1" || res.ToolCalls[0].Name != "read" || string(res.ToolCalls[0].Args) != `{"path":"a.txt"}` {
		t.Errorf("call = %+v", res.ToolCalls[0])
	}
	if res.Usage == nil || res.Usage.TotalTokens != 11 {
		t.Errorf("usage = %+v", res.Usage)
	}
	if res.Model != "fake" {
		t.Errorf("model = %q", res.Model)
	}

	var hasReasoning bool
	for _, b := range res.Message.Blocks {
		if b.Type == llmstream.BlockReasoning && b.Text == "plan" {
			hasReasoning = true
		}
	}
	if !hasReasoning {
		t.Errorf("reasoning block missing: %+v", res.Message.Blocks)
	}

	if len(fake.inputs) != 1 || len(fake.inputs[0]) != 1 || fake.inputs[0][0].Role != schema.User {
		t.Errorf("model input = %+v", fake.inputs)
	}
	if got := len(fake.opts[0]); got != 3 {
		t.Errorf("options = %d, want temperature+maxTokens+tools", got)
	}
}

func TestAdapterChunkSequence(t *testing.T) {
	fake := &fakeModel{scripts: [][]*schema.Message{{
		{Role: schema.Assistant, Content: "a", ReasoningContent: "r"},
		{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{ID: "c9", Type: "function", Function: schema.FunctionCall{Name: "echo", Arguments: `{}`}}}},
	}}}

	st, err := (&Adapter{Model: fake}).Stream(context.Background(), llmstream.Request{
		Messages: []llmstream.Message{llmstream.Text(llmstream.RoleUser, "hi")},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	defer st.Close()

	var types []llmstream.ChunkType
	for {
		chunk, err := st.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("Recv: %v", err)
		}
		types = append(types, chunk.Type)
	}

	want := []llmstream.ChunkType{
		llmstream.ChunkTextDelta, llmstream.ChunkReasoningDelta,
		llmstream.ChunkToolCallStart, llmstream.ChunkToolCallDelta, llmstream.ChunkToolCallEnd,
	}
	if !reflect.DeepEqual(types, want) {
		t.Errorf("chunks = %v, want %v", types, want)
	}
}

func TestToEinoMessages(t *testing.T) {
	msgs, err := ToEinoMessages([]llmstream.Message{
		llmstream.Text(llmstream.RoleSystem, "sys"),
		llmstream.Text(llmstream.RoleDeveloper, "dev"),
		llmstream.Text(llmstream.RoleUser, "hi"),
		{
			Role: llmstream.RoleAssistant,
			Blocks: []llmstream.Block{
				{Type: llmstream.BlockText, Text: "calling"},
				{Type: llmstream.BlockReasoning, Text: "why"},
				{Type: llmstream.BlockToolCall, ToolCall: &llmstream.ToolCall{ID: "c1", Name: "read", Args: json.RawMessage(`{"path":"a"}`)}},
			},
		},
		llmstream.ToolResult("c1", "read", "data", true),
	})
	if err != nil {
		t.Fatalf("ToEinoMessages: %v", err)
	}

	wantRoles := []schema.RoleType{schema.System, schema.System, schema.User, schema.Assistant, schema.Tool}
	for i, want := range wantRoles {
		if msgs[i].Role != want {
			t.Errorf("msg %d role = %q, want %q", i, msgs[i].Role, want)
		}
	}
	if msgs[3].Content != "calling" || msgs[3].ReasoningContent != "why" {
		t.Errorf("assistant = %+v", msgs[3])
	}
	if len(msgs[3].ToolCalls) != 1 || msgs[3].ToolCalls[0].Function.Name != "read" || msgs[3].ToolCalls[0].Function.Arguments != `{"path":"a"}` {
		t.Errorf("tool calls = %+v", msgs[3].ToolCalls)
	}
	if msgs[4].ToolCallID != "c1" || msgs[4].ToolName != "read" || msgs[4].Content != "data" {
		t.Errorf("tool message = %+v", msgs[4])
	}

	if _, err := ToEinoMessages([]llmstream.Message{{Role: "nope"}}); err == nil {
		t.Error("unknown role accepted")
	}
	if _, err := ToEinoMessages([]llmstream.Message{{
		Role:   llmstream.RoleUser,
		Blocks: []llmstream.Block{{Type: llmstream.BlockImage, URL: "x"}},
	}}); err == nil {
		t.Error("image block accepted")
	}
}

func TestToToolInfos(t *testing.T) {
	infos, err := ToToolInfos([]llmstream.ToolSpec{
		{Name: "read", Description: "read a file", Schema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`)},
		{Name: "noargs"},
	})
	if err != nil {
		t.Fatalf("ToToolInfos: %v", err)
	}
	if len(infos) != 2 || infos[0].Name != "read" || infos[0].Desc != "read a file" {
		t.Errorf("infos = %+v", infos)
	}
	if infos[0].ParamsOneOf == nil {
		t.Error("schema not converted")
	}
	if infos[1].ParamsOneOf != nil {
		t.Error("schema-less tool got params")
	}

	if _, err := ToToolInfos([]llmstream.ToolSpec{{Name: "bad", Schema: json.RawMessage(`{`)}}); err == nil {
		t.Error("invalid schema accepted")
	}
	if _, err := ToToolInfos([]llmstream.ToolSpec{{}}); err == nil {
		t.Error("unnamed tool accepted")
	}
}

func TestStepPropagatesModelError(t *testing.T) {
	fake := &fakeModel{err: errors.New("boom")}
	step := &Step{Model: fake}
	if _, err := step.Step(context.Background(), agentloop.StepRequest{}); err == nil {
		t.Error("model error swallowed")
	}
	if _, err := (&Step{}).Step(context.Background(), agentloop.StepRequest{}); err == nil {
		t.Error("nil model accepted")
	}
	if _, err := (&Adapter{}).Stream(context.Background(), llmstream.Request{}); err == nil {
		t.Error("nil adapter model accepted")
	}
}

func echoPipeline(t *testing.T) *toolreg.Pipeline {
	t.Helper()
	reg := toolreg.NewRegistry()
	if _, err := reg.Register(toolreg.Definition{
		Name:   "echo",
		Schema: json.RawMessage(`{"type":"object"}`),
		Execute: func(_ context.Context, args json.RawMessage, _ toolreg.CallContext) (toolreg.Result, error) {
			return toolreg.Result{Content: "echo:" + string(args)}, nil
		},
	}); err != nil {
		t.Fatalf("register echo: %v", err)
	}
	return toolreg.NewPipeline(reg)
}

func TestEndToEndWithAgentloop(t *testing.T) {
	fake := &fakeModel{scripts: [][]*schema.Message{
		{
			{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{
				Index: intPtr(0), ID: "c1", Type: "function",
				Function: schema.FunctionCall{Name: "echo", Arguments: `{"x":1}`},
			}}},
		},
		{{Role: schema.Assistant, Content: "done"}},
	}}

	loop := &agentloop.Loop{
		Log:   sessionlog.NewLog(),
		Tools: echoPipeline(t),
		Steps: &Step{Model: fake, ModelName: "fake"},
	}

	res, err := loop.Turn(context.Background(), []llmstream.Message{llmstream.Text(llmstream.RoleUser, "hi")})
	if err != nil {
		t.Fatalf("Turn: %v", err)
	}
	if res.Reason != sessionlog.ReasonCompleted || res.Steps != 2 {
		t.Fatalf("result = %+v", res)
	}

	msgs, err := sessionlog.DeriveMessages(loop.Log.Events())
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 4 {
		t.Fatalf("derived = %+v", msgs)
	}
	if msgs[2].Role != llmstream.RoleTool || msgs[2].Text() != `echo:{"x":1}` {
		t.Errorf("tool result = %+v", msgs[2])
	}
	if msgs[3].Text() != "done" {
		t.Errorf("final = %+v", msgs[3])
	}
}
