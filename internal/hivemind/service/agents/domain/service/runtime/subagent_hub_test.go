package runtime

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudwego/eino/adk"
	einoModel "github.com/cloudwego/eino/components/model"
	agentEntity "github.com/kiosk404/echoryn/internal/hivemind/service/agents/domain/entity"
	"github.com/kiosk404/echoryn/internal/hivemind/service/agents/domain/repo"
)

// fakeProvider records the bare name it was asked to build.
type fakeProvider struct{ called string }

func (f *fakeProvider) Build(_ context.Context, name string, _ einoModel.BaseChatModel) (adk.Agent, error) {
	f.called = name
	return nil, nil
}

func TestSubAgentHubRouting(t *testing.T) {
	def := &fakeProvider{}
	team := &fakeProvider{}
	h := &SubAgentHub{providers: map[string]AgentProvider{"": def, "team": team}}
	ctx := context.Background()

	// Bare name → default provider.
	if _, err := h.Get(ctx, "main", nil); err != nil {
		t.Fatalf("Get(main): %v", err)
	}
	if def.called != "main" || team.called != "" {
		t.Fatalf("bare name routed wrong: def=%q team=%q", def.called, team.called)
	}

	// "agent:" alias → default provider with stripped name.
	def.called, team.called = "", ""
	if _, err := h.Get(ctx, "agent:worker", nil); err != nil {
		t.Fatalf("Get(agent:worker): %v", err)
	}
	if def.called != "worker" || team.called != "" {
		t.Fatalf("agent: alias routed wrong: def=%q team=%q", def.called, team.called)
	}

	// "team:" namespace → team provider with stripped name.
	def.called, team.called = "", ""
	if _, err := h.Get(ctx, "team:research", nil); err != nil {
		t.Fatalf("Get(team:research): %v", err)
	}
	if team.called != "research" || def.called != "" {
		t.Fatalf("team: namespace routed wrong: def=%q team=%q", def.called, team.called)
	}

	// Unregistered namespace falls through to default with the full name.
	def.called, team.called = "", ""
	if _, err := h.Get(ctx, "unknown:x", nil); err != nil {
		t.Fatalf("Get(unknown:x): %v", err)
	}
	if def.called != "unknown:x" {
		t.Fatalf("unregistered ns should fall through to default: def=%q", def.called)
	}
}

func TestParseModelRef(t *testing.T) {
	cases := []struct {
		in       string
		provider string
		model    string
	}{
		{"deepseek/deepseek-chat", "deepseek", "deepseek-chat"},
		{"deepseek-chat", "", "deepseek-chat"},
		{"a/b/c", "a", "b/c"},
		{"", "", ""},
	}
	for _, c := range cases {
		got := parseModelRef(c.in)
		if got.ProviderID != c.provider || got.ModelID != c.model {
			t.Fatalf("parseModelRef(%q) = {%q,%q}, want {%q,%q}", c.in, got.ProviderID, got.ModelID, c.provider, c.model)
		}
	}
}

// fakeAgentRepo embeds the interface (nil) and overrides Get/List only.
type fakeAgentRepo struct {
	repo.AgentRepository
	byID   map[string]*agentEntity.Agent
	agents []*agentEntity.Agent
}

func (f *fakeAgentRepo) Get(_ context.Context, id string) (*agentEntity.Agent, error) {
	if a, ok := f.byID[id]; ok {
		return a, nil
	}
	return nil, errors.New("not found")
}

func (f *fakeAgentRepo) List(context.Context) ([]*agentEntity.Agent, error) {
	return f.agents, nil
}

func TestResolveAgentByName(t *testing.T) {
	expert := &agentEntity.Agent{ID: "agent-123", Name: "eino-expert"}
	r := &AgentRunner{agentRepo: &fakeAgentRepo{
		byID:   map[string]*agentEntity.Agent{"main": {ID: "main", Name: "main"}},
		agents: []*agentEntity.Agent{{ID: "main", Name: "main"}, expert},
	}}

	// Resolve by ID.
	if a, err := r.resolveAgentByName(context.Background(), "main"); err != nil || a.ID != "main" {
		t.Fatalf("by id: a=%+v err=%v", a, err)
	}
	// Resolve by display Name.
	if a, err := r.resolveAgentByName(context.Background(), "eino-expert"); err != nil || a.ID != "agent-123" {
		t.Fatalf("by name: a=%+v err=%v", a, err)
	}
	// Empty defaults to "main".
	if a, err := r.resolveAgentByName(context.Background(), ""); err != nil || a.ID != "main" {
		t.Fatalf("empty: a=%+v err=%v", a, err)
	}
	// Unknown errors.
	if _, err := r.resolveAgentByName(context.Background(), "ghost"); err == nil {
		t.Fatal("expected error for unknown agent")
	}
}
