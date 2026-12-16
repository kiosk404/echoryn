package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	einoModel "github.com/cloudwego/eino/components/model"

	"github.com/kiosk404/echoryn/internal/hivemind/runtime/agentloop"
	"github.com/kiosk404/echoryn/internal/hivemind/runtime/llmstream"
	"github.com/kiosk404/echoryn/internal/hivemind/runtime/sessionlog"
	"github.com/kiosk404/echoryn/internal/hivemind/runtime/toolreg"
	"github.com/kiosk404/echoryn/internal/hivemind/service/agents/domain/entity"
	"github.com/kiosk404/echoryn/internal/hivemind/service/agents/domain/service/runtime/einostep"
	llmEntity "github.com/kiosk404/echoryn/internal/hivemind/service/llm/domain/entity"
	llmService "github.com/kiosk404/echoryn/internal/hivemind/service/llm/domain/service"
	"github.com/kiosk404/echoryn/internal/hivemind/service/plugin"
	"github.com/kiosk404/echoryn/pkg/logger"
)

// agentloopEngine executes a turn through the event-sourced loop instead of
// Eino ADK. It is a preview path: it uses the same model fallback chain and
// tool policy, but does not yet support ADK middlewares (skills), MCP tools,
// steer delivery, or thinking-level recovery.
type agentloopEngine struct {
	fallbackExec *llmService.FallbackExecutor
	maxSteps     int
}

var _ turnEngine = (*agentloopEngine)(nil)

func (e *agentloopEngine) Execute(ctx context.Context, req *TurnRequest, abort *AbortController) (*TurnResult, error) {
	if e == nil || e.fallbackExec == nil {
		return nil, errors.New("agentloop engine: no model fallback executor")
	}
	if req == nil || req.Agent == nil {
		return nil, errors.New("agentloop engine: nil request or agent")
	}

	runCtx := ctx
	if abort != nil {
		if err := abort.CheckAborted(); err != nil {
			return nil, err
		}
		if c := abort.Context(); c != nil {
			runCtx = c
		}
	}

	params := req.Agent.LLMParams()
	if req.Session != nil && req.Session.ThinkingLevel != "" {
		params.ThinkingLevel = req.Session.ThinkingLevel
	}

	result := llmService.RunWithFallback(
		runCtx,
		e.fallbackExec,
		req.Agent.Fallback,
		params,
		func(inner context.Context, cm einoModel.BaseChatModel) (*TurnResult, error) {
			return e.runOnce(inner, req, cm)
		},
		func(fa llmEntity.FallbackAttempt, attemptNum, total int) {
			if req.EventWriter != nil {
				req.EventWriter.Send(&entity.AgentEvent{
					Type:  entity.EventError,
					Error: fmt.Sprintf("model %s failed (attempt %d/%d): %s", fa.Ref, attemptNum, total, fa.Error),
				}, nil)
			}
		},
	)

	if !result.OK || result.Value == nil {
		return nil, fmt.Errorf("agentloop engine: all model candidates failed: %w", result.AllFailedError())
	}
	result.Value.ModelRef = result.Ref
	return result.Value, nil
}

func (e *agentloopEngine) runOnce(ctx context.Context, req *TurnRequest, cm einoModel.BaseChatModel) (*TurnResult, error) {
	if req.Agent == nil {
		return nil, errors.New("agentloop engine: nil agent")
	}
	if len(req.Messages) == 0 {
		return nil, errors.New("agentloop engine: empty messages")
	}

	all := einostep.FromEinoMessages(req.Messages)
	history, input := splitLastUser(all)

	log := sessionlog.NewLog()
	if err := seedJournalLog(log, history); err != nil {
		return nil, fmt.Errorf("agentloop engine: seed history: %w", err)
	}
	before, err := sessionlog.DeriveMessages(log.Events())
	if err != nil {
		return nil, fmt.Errorf("agentloop engine: derive history: %w", err)
	}

	if len(req.Tools) > len(req.ToolDefs) {
		logger.Warn("[AgentRunner] agentloop engine: %d MCP tools are not available on this path",
			len(req.Tools)-len(req.ToolDefs))
	}

	reg := toolreg.NewRegistry()
	if err := plugin.RegisterPluginTools(reg, req.ToolDefs); err != nil {
		return nil, fmt.Errorf("agentloop engine: register tools: %w", err)
	}

	maxSteps := e.maxSteps
	if maxSteps <= 0 {
		maxSteps = agentloop.DefaultMaxSteps
	}

	sessionID := ""
	if req.Session != nil {
		sessionID = req.Session.ID
	}

	var inputMessages []llmstream.Message
	if input != nil {
		inputMessages = []llmstream.Message{*input}
	}

	loop := &agentloop.Loop{
		Log:       log,
		Tools:     toolreg.NewPipeline(reg),
		Steps:     &einostep.Step{Model: cm, ModelName: req.Agent.ModelRef.ModelID},
		MaxSteps:  maxSteps,
		SessionID: sessionID,
	}

	turn, err := loop.Turn(ctx, inputMessages)
	if err != nil {
		return nil, fmt.Errorf("agentloop engine: %w", err)
	}
	if turn.Reason != sessionlog.ReasonCompleted {
		return nil, fmt.Errorf("agentloop engine: turn ended with %q", turn.Reason)
	}

	after, err := sessionlog.DeriveMessages(log.Events())
	if err != nil {
		return nil, fmt.Errorf("agentloop engine: derive output: %w", err)
	}
	tail := after[len(before):]
	if input != nil && len(tail) > 0 {
		// The loop echoes the input as user/message; the caller persists it.
		tail = tail[1:]
	}
	if len(tail) == 0 {
		return nil, errors.New("agentloop engine: no output messages")
	}

	final := tail[len(tail)-1]
	if final.Role != llmstream.RoleAssistant {
		return nil, fmt.Errorf("agentloop engine: final message role is %q", final.Role)
	}
	intermediates, err := einostep.ToEinoMessages(tail[:len(tail)-1])
	if err != nil {
		return nil, fmt.Errorf("agentloop engine: convert intermediates: %w", err)
	}
	finalMessages, err := einostep.ToEinoMessages([]llmstream.Message{final})
	if err != nil {
		return nil, fmt.Errorf("agentloop engine: convert final message: %w", err)
	}

	if req.EventWriter != nil && final.Text() != "" {
		req.EventWriter.Send(&entity.AgentEvent{
			Type:  entity.EventTextDelta,
			Delta: final.Text(),
		}, nil)
	}

	return &TurnResult{
		FinalMessage:         finalMessages[0],
		IntermediateMessages: intermediates,
		Usage:                usageFromLog(log),
		ModelRef:             req.Agent.ModelRef,
	}, nil
}

// splitLastUser treats the trailing user message as this turn's input and
// everything before it as history, matching the loop's Turn contract.
func splitLastUser(msgs []llmstream.Message) (history []llmstream.Message, input *llmstream.Message) {
	if n := len(msgs); n > 0 && msgs[n-1].Role == llmstream.RoleUser {
		return msgs[:n-1], &msgs[n-1]
	}
	return msgs, nil
}

func seedJournalLog(log *sessionlog.Log, msgs []llmstream.Message) error {
	for _, m := range msgs {
		switch m.Role {
		case llmstream.RoleSystem, llmstream.RoleDeveloper:
			if _, err := log.Append(sessionlog.SystemMessage, sessionlog.MessageData{Message: m}); err != nil {
				return err
			}
		case llmstream.RoleUser:
			if _, err := log.Append(sessionlog.UserMessage, sessionlog.MessageData{Message: m}); err != nil {
				return err
			}
		case llmstream.RoleAssistant:
			if _, err := log.Append(sessionlog.AssistantMessage, sessionlog.AssistantData{Message: m}); err != nil {
				return err
			}
		case llmstream.RoleTool:
			if _, err := log.Append(sessionlog.ToolResult, sessionlog.ToolResultData{
				CallID:  m.ToolCallID,
				Name:    m.ToolName,
				Content: m.Text(),
				IsError: m.IsError,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

func usageFromLog(log *sessionlog.Log) *entity.TokenUsage {
	var total entity.TokenUsage
	found := false

	for _, ev := range log.Events() {
		if ev.Type != sessionlog.AssistantMessage {
			continue
		}
		var data sessionlog.AssistantData
		if err := json.Unmarshal(ev.Data, &data); err != nil || data.Usage == nil {
			continue
		}
		found = true
		total.PromptTokens += int64(data.Usage.PromptTokens)
		total.CompletionTokens += int64(data.Usage.CompletionTokens)
		total.TotalTokens += int64(data.Usage.TotalTokens)
	}

	if !found {
		return nil
	}
	return &total
}
