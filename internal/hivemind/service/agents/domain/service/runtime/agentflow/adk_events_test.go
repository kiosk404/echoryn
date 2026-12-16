package agentflow_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/adk/middlewares/skill"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/kiosk404/echoryn/internal/hivemind/service/agents/domain/entity"
	"github.com/kiosk404/echoryn/internal/hivemind/service/agents/domain/service/runtime/agentflow"
)

// scriptedModel is a ToolCallingChatModel that plays a fixed two-round script:
//  1. stream "Checking skill " + a view_skill tool call
//  2. stream "done"
type scriptedModel struct {
	round *int
	rec   *recorder
}

type recorder struct {
	mu           sync.Mutex
	toolNames    []string
	lastMessages []*schema.Message
}

func (m *scriptedModel) Generate(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	return nil, errors.New("Generate not used in streaming mode")
}

func (m *scriptedModel) Stream(_ context.Context, messages []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	m.rec.mu.Lock()
	m.rec.lastMessages = append([]*schema.Message(nil), messages...)
	// eino >= 0.9 binds tools to the model via the model.WithTools option at call
	// time rather than calling ToolCallingChatModel.WithTools, so capture them
	// here to keep the "skill tool registered" assertion meaningful.
	if common := model.GetCommonOptions(&model.Options{}, opts...); len(common.Tools) > 0 {
		m.rec.toolNames = m.rec.toolNames[:0]
		for _, ti := range common.Tools {
			m.rec.toolNames = append(m.rec.toolNames, ti.Name)
		}
	}
	m.rec.mu.Unlock()

	m.rec.mu.Lock()
	r := *m.round
	*m.round++
	m.rec.mu.Unlock()

	var chunk *schema.Message
	if r == 0 {
		chunk = &schema.Message{
			Role:    schema.Assistant,
			Content: "Checking skill ",
			ToolCalls: []schema.ToolCall{{
				ID:   "call_1",
				Type: "function",
				Function: schema.FunctionCall{
					Name:      "view_skill",
					Arguments: `{"skill":"demo"}`,
				},
			}},
		}
	} else {
		chunk = schema.AssistantMessage("done", nil)
	}

	return schema.StreamReaderFromArray([]*schema.Message{chunk}), nil
}

func (m *scriptedModel) WithTools(tools []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	m.rec.mu.Lock()
	defer m.rec.mu.Unlock()
	m.rec.toolNames = make([]string, 0, len(tools))
	for _, ti := range tools {
		m.rec.toolNames = append(m.rec.toolNames, ti.Name)
	}
	return &scriptedModel{round: m.round, rec: m.rec}, nil
}

// memoryBackend is an in-memory skill.Backend with a single skill.
type memoryBackend struct{}

func (b *memoryBackend) List(context.Context) ([]skill.FrontMatter, error) {
	return []skill.FrontMatter{{Name: "demo", Description: "Demo skill"}}, nil
}

func (b *memoryBackend) Get(_ context.Context, name string) (skill.Skill, error) {
	if name != "demo" {
		return skill.Skill{}, errors.New("skill not found: " + name)
	}
	return skill.Skill{
		FrontMatter:   skill.FrontMatter{Name: "demo", Description: "Demo skill"},
		Content:       "# Demo\nDEMO INSTRUCTIONS",
		BaseDirectory: "/skills/demo",
	}, nil
}

func TestADKFlowUsesSkillMiddleware(t *testing.T) {
	ctx := context.Background()

	mw, err := skill.NewMiddleware(ctx, &skill.Config{
		Backend:       &memoryBackend{},
		SkillToolName: strPtr("view_skill"),
	})
	if err != nil {
		t.Fatalf("skill.NewMiddleware: %v", err)
	}

	fake := &scriptedModel{round: new(int), rec: &recorder{}}
	flow, err := agentflow.NewAgentFlowBuilder().BuildADK(
		ctx,
		&entity.Agent{ID: "test-agent", Name: "Test", Description: "test agent"},
		fake,
		nil,
		nil,
		nil,
		[]adk.ChatModelAgentMiddleware{mw},
	)
	if err != nil {
		t.Fatalf("BuildADK: %v", err)
	}

	sr, sw := schema.Pipe[*entity.AgentEvent](32)
	var mu sync.Mutex
	var events []*entity.AgentEvent
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for {
			ev, err := sr.Recv()
			if errors.Is(err, io.EOF) {
				return
			}
			if err != nil {
				return
			}
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
		}
	}()

	out, err := agentflow.ConsumeADKEvents(
		flow.Runner.Run(ctx, []*schema.Message{schema.UserMessage("use the demo skill")}),
		sw,
		nil,
	)
	sw.Close()
	<-drained

	if err != nil {
		t.Fatalf("ConsumeADKEvents: %v", err)
	}
	if out.Final == nil || !strings.Contains(out.Final.Content, "done") {
		t.Fatalf("final message = %+v, want content containing %q", out.Final, "done")
	}

	// The ReAct round with the tool call plus the tool result must be collected
	// so the session can replay them next turn.
	if len(out.Intermediate) != 2 {
		t.Fatalf("intermediate messages = %d, want 2 (assistant tool_call + tool result): %+v",
			len(out.Intermediate), out.Intermediate)
	}
	if len(out.Intermediate[0].ToolCalls) != 1 {
		t.Fatalf("expected assistant tool call message, got %+v", out.Intermediate[0])
	}
	if out.Intermediate[1].Role != schema.Tool || !strings.Contains(out.Intermediate[1].Content, "DEMO INSTRUCTIONS") {
		t.Fatalf("expected tool result with skill content, got %+v", out.Intermediate[1])
	}

	// The skill tool must have been registered by the middleware.
	if !contains(fake.rec.toolNames, "view_skill") {
		t.Fatalf("tools bound to model = %v, want it to include view_skill", fake.rec.toolNames)
	}

	// The middleware instruction must be injected as a system message.
	var sawSkillInstruction bool
	for _, msg := range fake.rec.lastMessages {
		if msg.Role == schema.System && strings.Contains(msg.Content, "view_skill") {
			sawSkillInstruction = true
			break
		}
	}
	if !sawSkillInstruction {
		t.Fatalf("no system message with skill instructions in model input: %+v", fake.rec.lastMessages)
	}

	// Event protocol: text deltas, one tool_call_start and one tool_call_end.
	var textDeltas, toolStarts, toolEnds int
	for _, ev := range events {
		switch ev.Type {
		case entity.EventTextDelta:
			textDeltas++
		case entity.EventToolCallStart:
			toolStarts++
		case entity.EventToolCallEnd:
			toolEnds++
		}
	}
	if textDeltas != 2 {
		t.Errorf("text delta events = %d, want 2", textDeltas)
	}
	if toolStarts != 1 || toolEnds != 1 {
		t.Errorf("tool call events = start:%d end:%d, want 1/1", toolStarts, toolEnds)
	}
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func strPtr(s string) *string { return &s }
