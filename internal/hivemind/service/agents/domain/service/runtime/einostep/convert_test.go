package einostep

import (
	"encoding/json"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/kiosk404/echoryn/internal/hivemind/runtime/llmstream"
)

func TestFromEinoMessages(t *testing.T) {
	msgs := FromEinoMessages([]*schema.Message{
		{Role: schema.System, Content: "sys"},
		{Role: schema.User, Content: "hi"},
		{
			Role:             schema.Assistant,
			Content:          "call",
			ReasoningContent: "why",
			ToolCalls: []schema.ToolCall{{
				ID: "c1", Type: "function",
				Function: schema.FunctionCall{Name: "read", Arguments: `{"path":"a"}`},
			}},
		},
		{Role: schema.Tool, Content: "data", ToolCallID: "c1", ToolName: "read"},
	})
	if len(msgs) != 4 {
		t.Fatalf("messages = %d", len(msgs))
	}
	wantRoles := []llmstream.Role{
		llmstream.RoleSystem, llmstream.RoleUser, llmstream.RoleAssistant, llmstream.RoleTool,
	}
	for i, want := range wantRoles {
		if msgs[i].Role != want {
			t.Errorf("msg %d role = %q, want %q", i, msgs[i].Role, want)
		}
	}
	if msgs[2].Text() != "call" {
		t.Errorf("assistant text = %q", msgs[2].Text())
	}
	var reasoning string
	for _, b := range msgs[2].Blocks {
		if b.Type == llmstream.BlockReasoning {
			reasoning = b.Text
		}
	}
	if reasoning != "why" {
		t.Errorf("reasoning = %q", reasoning)
	}
	calls := msgs[2].ToolCalls()
	if len(calls) != 1 || calls[0].ID != "c1" || calls[0].Name != "read" || string(calls[0].Args) != `{"path":"a"}` {
		t.Errorf("tool calls = %+v", calls)
	}
	if msgs[3].ToolCallID != "c1" || msgs[3].ToolName != "read" || msgs[3].Text() != "data" {
		t.Errorf("tool message = %+v", msgs[3])
	}
}

func TestNeutralToEinoRoundTrip(t *testing.T) {
	orig := []*schema.Message{
		{Role: schema.System, Content: "sys"},
		{Role: schema.User, Content: "hi"},
		{
			Role:             schema.Assistant,
			Content:          "call",
			ReasoningContent: "why",
			ToolCalls: []schema.ToolCall{{
				ID: "c1", Type: "function",
				Function: schema.FunctionCall{Name: "echo", Arguments: `{"x":1}`},
			}},
		},
		{Role: schema.Tool, Content: "ok", ToolCallID: "c1", ToolName: "echo"},
	}

	back, err := ToEinoMessages(FromEinoMessages(orig))
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	if len(back) != len(orig) {
		t.Fatalf("messages = %d", len(back))
	}
	for i := range orig {
		if back[i].Role != orig[i].Role {
			t.Errorf("msg %d role = %q, want %q", i, back[i].Role, orig[i].Role)
		}
		if back[i].Content != orig[i].Content {
			t.Errorf("msg %d content = %q, want %q", i, back[i].Content, orig[i].Content)
		}
		if back[i].ReasoningContent != orig[i].ReasoningContent {
			t.Errorf("msg %d reasoning = %q, want %q", i, back[i].ReasoningContent, orig[i].ReasoningContent)
		}
		if len(back[i].ToolCalls) != len(orig[i].ToolCalls) {
			t.Fatalf("msg %d tool calls = %d", i, len(back[i].ToolCalls))
		}
		for k := range orig[i].ToolCalls {
			if back[i].ToolCalls[k].ID != orig[i].ToolCalls[k].ID ||
				back[i].ToolCalls[k].Function.Name != orig[i].ToolCalls[k].Function.Name ||
				back[i].ToolCalls[k].Function.Arguments != orig[i].ToolCalls[k].Function.Arguments {
				t.Errorf("msg %d call %d = %+v", i, k, back[i].ToolCalls[k])
			}
		}
		if back[i].ToolCallID != orig[i].ToolCallID || back[i].ToolName != orig[i].ToolName {
			t.Errorf("msg %d tool ids = %q/%q", i, back[i].ToolCallID, back[i].ToolName)
		}
	}

	// Sanity: neutral tool calls keep raw JSON.
	neutral := FromEinoMessages(orig)
	if !json.Valid(neutral[2].ToolCalls()[0].Args) {
		t.Errorf("tool args are not JSON: %s", neutral[2].ToolCalls()[0].Args)
	}
}
