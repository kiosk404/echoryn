package agentflow

import (
	"context"
	"fmt"

	"github.com/cloudwego/eino/adk"
	einoModel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"github.com/kiosk404/echoryn/internal/hivemind/service/agents/domain/entity"
	"github.com/kiosk404/echoryn/internal/hivemind/service/agents/domain/service/runtime/toolloop"
	"github.com/kiosk404/echoryn/internal/hivemind/service/agents/pkg/errno"
	"github.com/kiosk404/echoryn/pkg/logger"
)

// maxIterations is the ADK ReAct iteration ceiling (ChatModel → tools rounds).
//
// The real execution boundary is enforced by:
//   - toolloop.Detector (circuit-breaker after N no-progress calls)
//   - context timeout (RunTimeout in AgentRunner, ExecutionTimeout in subagent)
const maxIterations = 50

// AgentFlowBuilder constructs the Eino ADK execution stack for an agent turn.
//
// The agent runs as an adk.ChatModelAgent driven by an adk.Runner, which gives
// us the native ADK middleware pipeline (skills, future memory/guardrail
// middlewares) instead of a hand-wired compose graph.
type AgentFlowBuilder struct{}

// NewAgentFlowBuilder creates a new AgentFlowBuilder.
func NewAgentFlowBuilder() *AgentFlowBuilder {
	return &AgentFlowBuilder{}
}

// ADKFlow is the compiled per-turn execution stack.
type ADKFlow struct {
	// Runner drives the ChatModelAgent and yields AgentEvents.
	Runner *adk.Runner

	// SteerModel is the SteerAwareChatModel wrapper (nil when steerCh was nil).
	// After execution, call SteerModel.ConsumedMessages() to retrieve all
	// steer-injected sub-agent results that must be persisted to session history.
	SteerModel *SteerAwareChatModel
}

// BuildADK compiles an ADK ChatModelAgent for this turn.
//
// Tools are wrapped with toolloop.GuardedTool to detect and block infinite
// loops. Plugin-contributed middlewares (e.g. the skills middleware backed by
// adk/middlewares/skill) are applied to every ChatModel/tool round.
//
// When steerCh is non-nil, the ChatModel is wrapped with SteerAwareChatModel,
// which drains pending sub-agent announcements before each LLM call.
func (b *AgentFlowBuilder) BuildADK(
	ctx context.Context,
	agent *entity.Agent,
	chatModel einoModel.BaseChatModel,
	tools []tool.BaseTool,
	loopDetector *toolloop.Detector,
	steerCh <-chan string,
	middlewares []adk.ChatModelAgentMiddleware,
) (*ADKFlow, error) {
	wrapped := NewSteerAwareChatModel(chatModel, steerCh)

	tcm, ok := wrapped.(einoModel.ToolCallingChatModel)
	if !ok {
		return nil, errno.ErrModelNotToolCapable
	}

	var steerModel *SteerAwareChatModel
	if sm, ok := wrapped.(*SteerAwareChatModel); ok {
		steerModel = sm
	}

	// Wrap tools with loop detection guard (OpenClaw's wrapToolWithBeforeToolCallHook).
	guardedTools := toolloop.WrapTools(tools, loopDetector)

	name := agent.ID
	if name == "" {
		name = "echoryn_agent"
	}
	description := agent.Description
	if description == "" {
		description = agent.Name
	}
	if description == "" {
		description = "Echoryn agent"
	}

	chatAgent, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
		Name:        name,
		Description: description,
		// The system prompt is already assembled as the first message by the
		// ContextBuilder (PromptPipeline), so the ADK instruction stays empty
		// to avoid duplicating it.
		Model: tcm,
		ToolsConfig: adk.ToolsConfig{
			ToolsNodeConfig: compose.ToolsNodeConfig{
				Tools: guardedTools,
			},
		},
		MaxIterations: maxIterations,
		Handlers:      middlewares,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create ADK agent: %w", err)
	}

	runner := adk.NewRunner(ctx, adk.RunnerConfig{
		Agent:           chatAgent,
		EnableStreaming: true,
	})

	logger.Info("[AgentFlow] built ADK agent for %q with %d tools, %d middleware(s), (loop detection=%v, max_iterations=%d)",
		agent.ID, len(tools), len(middlewares), loopDetector != nil, maxIterations)

	return &ADKFlow{
		Runner:     runner,
		SteerModel: steerModel,
	}, nil
}

// BuildADKAgent compiles a bare adk.Agent (no Runner, no steer wrapper) intended
// to be used as a sub-agent driven by the eino skill middleware's fork mode.
//
// Unlike BuildADK (which leaves Instruction empty because the main agent's
// system prompt is injected as the first message by ContextBuilder), a sub-agent
// has no ContextBuilder, so the agent's SystemPrompt is used as the Instruction.
//
// The caller passes middlewares explicitly; skill sub-agents intentionally pass
// nil so they cannot recursively fork.
func BuildADKAgent(
	ctx context.Context,
	agent *entity.Agent,
	chatModel einoModel.BaseChatModel,
	tools []tool.BaseTool,
	middlewares []adk.ChatModelAgentMiddleware,
) (adk.Agent, error) {
	tcm, ok := chatModel.(einoModel.ToolCallingChatModel)
	if !ok {
		return nil, errno.ErrModelNotToolCapable
	}

	guardedTools := toolloop.WrapTools(tools, nil)

	name := agent.ID
	if name == "" {
		name = "echoryn_subagent"
	}
	description := agent.Description
	if description == "" {
		description = agent.Name
	}
	if description == "" {
		description = "Echoryn sub-agent"
	}

	chatAgent, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
		Name:        name,
		Description: description,
		Instruction: agent.SystemPrompt,
		Model:       tcm,
		ToolsConfig: adk.ToolsConfig{
			ToolsNodeConfig: compose.ToolsNodeConfig{
				Tools: guardedTools,
			},
		},
		MaxIterations: maxIterations,
		Handlers:      middlewares,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create ADK sub-agent: %w", err)
	}
	return chatAgent, nil
}
