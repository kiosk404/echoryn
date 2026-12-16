package runtime

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/adk/middlewares/skill"
	einoModel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	agentEntity "github.com/kiosk404/echoryn/internal/hivemind/service/agents/domain/entity"
	"github.com/kiosk404/echoryn/internal/hivemind/service/agents/domain/service/runtime/agentflow"
	llmEntity "github.com/kiosk404/echoryn/internal/hivemind/service/llm/domain/entity"
	llmService "github.com/kiosk404/echoryn/internal/hivemind/service/llm/domain/service"
	"github.com/kiosk404/echoryn/internal/hivemind/service/plugin"
)

// AgentProvider builds a named agent under a given namespace. Different kinds of
// "agent" plug in as providers:
//
//   - ""     (default): entity.Agent → adk.ChatModelAgent (leaf)   — entityAgentProvider
//   - "team": team orchestration → composite adk.Agent             — future
//   - "golem": remote node → remote adk.Agent                      — future
//
// Providers satisfy this interface structurally, so a team/golem provider may
// live in its own package (constructed in the composition root) without the
// runtime package importing it.
type AgentProvider interface {
	Build(ctx context.Context, name string, model einoModel.BaseChatModel) (adk.Agent, error)
}

// SubAgentHub implements the eino skill middleware's AgentHub by dispatching the
// frontmatter "agent:" name to a namespace-aware provider chain.
//
// Namespace syntax: "team:research" routes to the "team" provider with name
// "research"; "agent:main" and a bare "main" both route to the default provider.
type SubAgentHub struct {
	mu        sync.RWMutex
	providers map[string]AgentProvider // "" = default
}

var _ skill.AgentHub = (*SubAgentHub)(nil)

// Register adds or replaces the provider for a namespace. It is safe to call
// after NewSubAgentHub (e.g. to add the "team" provider once the team
// orchestrator is wired during plugin lifecycle).
func (h *SubAgentHub) Register(namespace string, p AgentProvider) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.providers[namespace] = p
}

// HubOption customizes a SubAgentHub.
type HubOption func(*SubAgentHub)

// WithProvider registers a provider for a namespace (e.g. "team", "golem").
func WithProvider(namespace string, p AgentProvider) HubOption {
	return func(h *SubAgentHub) {
		if namespace == "" {
			h.providers[""] = p
			return
		}
		h.providers[namespace] = p
	}
}

// NewSubAgentHub builds a hub whose default provider resolves entity agents via
// the runner. Extra namespaces are added with WithProvider.
func NewSubAgentHub(runner *AgentRunner, opts ...HubOption) *SubAgentHub {
	h := &SubAgentHub{
		providers: map[string]AgentProvider{"": &entityAgentProvider{runner: runner}},
	}
	for _, opt := range opts {
		opt(h)
	}
	return h
}

// Get implements skill.AgentHub.
func (h *SubAgentHub) Get(ctx context.Context, name string, opts *skill.AgentHubOptions) (adk.Agent, error) {
	var model einoModel.BaseChatModel
	if opts != nil {
		model = opts.Model
	}

	h.mu.RLock()
	ns, rest := h.routeLocked(name)
	provider := h.providers[ns]
	h.mu.RUnlock()

	if provider == nil {
		return nil, fmt.Errorf("agent %q: no provider registered for namespace %q", name, ns)
	}
	return provider.Build(ctx, rest, model)
}

// routeLocked splits name into (namespace, bareName). The longest registered
// namespace prefix wins; "agent:" is an explicit alias for the default
// namespace; a bare name falls through to the default. Caller must hold at
// least a read lock.
func (h *SubAgentHub) routeLocked(name string) (namespace, rest string) {
	best := ""
	for ns := range h.providers {
		if ns == "" {
			continue
		}
		if strings.HasPrefix(name, ns+":") && len(ns) > len(best) {
			best = ns
		}
	}
	if best != "" {
		return best, name[len(best)+1:]
	}
	if strings.HasPrefix(name, "agent:") {
		return "", name[len("agent:"):]
	}
	return "", name
}

// entityAgentProvider is the default provider: resolve entity.Agent by name and
// compile it into a leaf adk.ChatModelAgent.
type entityAgentProvider struct {
	runner *AgentRunner
}

var _ AgentProvider = (*entityAgentProvider)(nil)

func (p *entityAgentProvider) Build(ctx context.Context, name string, model einoModel.BaseChatModel) (adk.Agent, error) {
	return p.runner.BuildSubAgent(ctx, name, model)
}

// ModelHub implements the eino skill middleware's ModelHub: it resolves a
// frontmatter "model" ("provider/model" or "model") to a chat model.
type ModelHub struct {
	manager llmService.ModelManager
}

var _ skill.ModelHub = (*ModelHub)(nil)

// NewModelHub wraps the LLM model manager as a skill.ModelHub.
func NewModelHub(m llmService.ModelManager) *ModelHub {
	return &ModelHub{manager: m}
}

// Get implements skill.ModelHub.
func (h *ModelHub) Get(ctx context.Context, name string) (einoModel.BaseChatModel, error) {
	if name == "" {
		return h.manager.GetDefaultChatModel(ctx)
	}
	return h.manager.GetChatModel(ctx, parseModelRef(name))
}

// parseModelRef splits "provider/model" into a ModelRef. A bare "model" leaves
// ProviderID empty (the manager resolves the default provider).
func parseModelRef(name string) llmEntity.ModelRef {
	ref := llmEntity.ModelRef{}
	if i := strings.IndexByte(name, '/'); i >= 0 {
		ref.ProviderID, ref.ModelID = name[:i], name[i+1:]
	} else {
		ref.ModelID = name
	}
	return ref
}

// resolveAgentByName resolves an agent by ID first, then by display Name.
func (r *AgentRunner) resolveAgentByName(ctx context.Context, name string) (*agentEntity.Agent, error) {
	if name == "" {
		name = "main"
	}
	if a, err := r.agentRepo.Get(ctx, name); err == nil {
		return a, nil
	}
	list, err := r.agentRepo.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, a := range list {
		if a.Name == name || a.ID == name {
			return a, nil
		}
	}
	return nil, fmt.Errorf("sub-agent %q not found", name)
}

// buildSubAgentTools assembles the sub-agent's tools the same way a normal run
// does: policy-filter, adapt to Eino tools, then merge MCP tools.
func (r *AgentRunner) buildSubAgentTools(agent *agentEntity.Agent) []tool.BaseTool {
	filteredDefs := r.applyToolPolicy(plugin.PolicyContext{AgentID: agent.ID, IsSubAgent: true})
	adaptResult := agentflow.AdaptPluginToolsFromDefs(filteredDefs)
	tools := adaptResult.ActiveTools

	if r.mcpManager != nil {
		if len(agent.MCPServers) == 0 {
			tools = append(tools, r.mcpManager.GetAllTools()...)
		} else {
			for _, name := range agent.MCPServers {
				tools = append(tools, r.mcpManager.GetToolsByServer(name)...)
			}
		}
	}
	return tools
}

// BuildSubAgent compiles an adk.Agent for the named entity.Agent. The sub-agent
// carries no skill middleware, so it cannot recursively fork (depth = 1).
// overrideModel, when non-nil (resolved by the ModelHub), takes precedence over
// the agent's own ModelRef.
func (r *AgentRunner) BuildSubAgent(ctx context.Context, name string, overrideModel einoModel.BaseChatModel) (adk.Agent, error) {
	agent, err := r.resolveAgentByName(ctx, name)
	if err != nil {
		return nil, err
	}

	chatModel := overrideModel
	if chatModel == nil {
		chatModel, err = r.llmModule.Manager.GetChatModel(ctx, agent.ModelRef)
		if err != nil {
			return nil, fmt.Errorf("resolve model for sub-agent %q: %w", agent.Name, err)
		}
	}

	tools := r.buildSubAgentTools(agent)
	return agentflow.BuildADKAgent(ctx, agent, chatModel, tools, nil)
}
