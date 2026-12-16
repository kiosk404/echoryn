package teamagent

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/schema"
	"github.com/kiosk404/echoryn/internal/hivemind/service/team"
)

// fakeOrch embeds the interface (nil); Build never calls its methods.
type fakeOrch struct{ team.TeamOrchestrator }

func TestExtractTask(t *testing.T) {
	in := &adk.AgentInput{Messages: []*schema.Message{
		schema.UserMessage("hello"),
		schema.AssistantMessage("ignored", nil),
		schema.UserMessage("world"),
	}}
	if got := extractTask(in); got != "hello\nworld" {
		t.Fatalf("extractTask = %q, want %q", got, "hello\nworld")
	}
	if got := extractTask(nil); got != "" {
		t.Fatalf("extractTask(nil) = %q", got)
	}
}

func TestFormatResult(t *testing.T) {
	if got := formatResult(&team.TeamResult{Summary: "done"}); got != "done" {
		t.Fatalf("summary form = %q", got)
	}
	got := formatResult(&team.TeamResult{MemberResults: map[string]string{"m1": "out1"}})
	if !strings.Contains(got, "m1") || !strings.Contains(got, "out1") {
		t.Fatalf("member form = %q", got)
	}
	if got := formatResult(nil); got != "" {
		t.Fatalf("nil form = %q", got)
	}
}

func TestProviderBuildName(t *testing.T) {
	p := NewProvider(fakeOrch{})
	agent, err := p.Build(context.Background(), "research", nil)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if agent.Name(context.Background()) != "team:research" {
		t.Fatalf("agent name = %q, want team:research", agent.Name(context.Background()))
	}
}

func TestProviderBuildNilOrchestrator(t *testing.T) {
	p := NewProvider(nil)
	if _, err := p.Build(context.Background(), "x", nil); err == nil {
		t.Fatal("expected error for nil orchestrator")
	}
}
