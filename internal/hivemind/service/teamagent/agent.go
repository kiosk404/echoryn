// Package teamagent exposes a team as an Eino ADK composite agent.
//
// A TeamAgent is addressable through the skill middleware's "agent:" routing
// (namespace "team:") like any other agent, but internally it drives the team
// orchestrator: it instantiates the named team template, waits for all members
// to finish, and emits the aggregated TeamResult as an assistant message. This
// reuses the existing team runtime (templates, members, ExecutionPort,
// WaitForAll) instead of re-implementing coordination on top of ADK workflow
// primitives.
package teamagent

import (
	"context"
	"fmt"
	"strings"

	"github.com/cloudwego/eino/adk"
	einoModel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/kiosk404/echoryn/internal/hivemind/service/agents/domain/service/runtime"
	"github.com/kiosk404/echoryn/internal/hivemind/service/team"
)

// TeamAgent adapts a team (by template ID) to the adk.Agent interface.
type TeamAgent struct {
	orchestrator team.TeamOrchestrator
	templateID   string
	name         string
	description  string
}

var _ adk.Agent = (*TeamAgent)(nil)

// Name implements adk.Agent.
func (a *TeamAgent) Name(context.Context) string { return a.name }

// Description implements adk.Agent.
func (a *TeamAgent) Description(context.Context) string { return a.description }

// Run implements adk.Agent. It instantiates the team template with the incoming
// task, waits for all members, and emits the aggregated result as a single
// assistant message.
func (a *TeamAgent) Run(ctx context.Context, input *adk.AgentInput, _ ...adk.AgentRunOption) *adk.AsyncIterator[*adk.AgentEvent] {
	iter, gen := adk.NewAsyncIteratorPair[*adk.AgentEvent]()
	go func() {
		defer gen.Close()

		teamObj, err := a.orchestrator.InstantiateTeam(ctx, &team.InstantiateTeamRequest{
			TemplateID:      a.templateID,
			ParentSessionID: runtime.ParentSessionIDFromContext(ctx),
			TaskDescription: extractTask(input),
		})
		if err != nil {
			gen.Send(&adk.AgentEvent{AgentName: a.name, Err: fmt.Errorf("instantiate team %q: %w", a.templateID, err)})
			return
		}

		result, err := a.orchestrator.WaitForAll(ctx, teamObj.ID)
		if err != nil {
			gen.Send(&adk.AgentEvent{AgentName: a.name, Err: fmt.Errorf("wait for team %q: %w", teamObj.ID, err)})
			return
		}

		gen.Send(&adk.AgentEvent{
			AgentName: a.name,
			Output: &adk.AgentOutput{
				MessageOutput: &adk.MessageVariant{
					Message: schema.AssistantMessage(formatResult(result), nil),
					Role:    schema.Assistant,
				},
			},
		})
	}()
	return iter
}

// extractTask concatenates the user messages from the agent input into a task.
func extractTask(input *adk.AgentInput) string {
	if input == nil {
		return ""
	}
	var b strings.Builder
	for _, m := range input.Messages {
		if m == nil || m.Role != schema.User || m.Content == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(m.Content)
	}
	return b.String()
}

// formatResult renders a TeamResult as a human-readable answer.
func formatResult(r *team.TeamResult) string {
	if r == nil {
		return ""
	}
	if r.Summary != "" {
		return r.Summary
	}
	var b strings.Builder
	for id, out := range r.MemberResults {
		fmt.Fprintf(&b, "## %s\n%s\n\n", id, out)
	}
	return strings.TrimSpace(b.String())
}

// Provider implements runtime.AgentProvider for the "team" namespace: the agent
// name is the team template ID.
type Provider struct {
	orchestrator team.TeamOrchestrator
}

var _ runtime.AgentProvider = (*Provider)(nil)

// NewProvider wraps a team orchestrator as a team AgentProvider.
func NewProvider(orchestrator team.TeamOrchestrator) *Provider {
	return &Provider{orchestrator: orchestrator}
}

// Build implements runtime.AgentProvider.
func (p *Provider) Build(_ context.Context, name string, _ einoModel.BaseChatModel) (adk.Agent, error) {
	if p.orchestrator == nil {
		return nil, fmt.Errorf("team provider: orchestrator is nil")
	}
	return &TeamAgent{
		orchestrator: p.orchestrator,
		templateID:   name,
		name:         "team:" + name,
		description:  "Team instantiated from template " + name,
	}, nil
}
