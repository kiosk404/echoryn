// Package agentloop drives the turn/step loop.
//
// A turn starts before the first input is consumed and ends when no work is
// owed. A step is one model request plus the tool calls it produced. The loop
// owns turn/step boundaries, event logging, tool execution and failure
// recovery; StepExecutor owns provider-specific request building and streaming.
//
// Every model-visible input is logged before it is sent, so the derived history
// always reproduces the request. A failing step is logged as an
// assistant/attempt and never enters the model-visible history.
package agentloop

import (
	"context"
	"errors"
	"fmt"

	"github.com/kiosk404/echoryn/internal/hivemind/kernel"
	"github.com/kiosk404/echoryn/internal/hivemind/runtime/llmstream"
	"github.com/kiosk404/echoryn/internal/hivemind/runtime/sessionlog"
	"github.com/kiosk404/echoryn/internal/hivemind/runtime/toolreg"
)

// DefaultMaxSteps bounds a turn when Loop.MaxSteps is unset.
const DefaultMaxSteps = 50

// PreStepEvent is the waterfall event dispatched before each step. A handler
// can rewrite the request or reject the step by returning an error.
const PreStepEvent = "agent/pre-step"

// StepExecutor performs exactly one model request and returns the assistant
// message plus any tool calls it produced.
type StepExecutor interface {
	Step(ctx context.Context, req StepRequest) (StepResult, error)
}

// StepRequest is the fully derived input for one model call.
type StepRequest struct {
	Turn     int
	Step     int
	Messages []llmstream.Message
	Tools    []toolreg.Definition
}

// StepResult is the outcome of one model call.
type StepResult struct {
	// Message is the assistant message to log and append to history.
	Message llmstream.Message

	// ToolCalls are the calls to execute. When empty, message blocks are
	// inspected for tool-call blocks, so an executor can populate either.
	ToolCalls []toolreg.Call

	Model string
	Usage *llmstream.Usage
}

// TurnResult reports why a turn ended.
type TurnResult struct {
	Turn   int
	Steps  int
	Reason string
}

// Loop is the turn/step driver.
type Loop struct {
	// Log is the session event log. Required.
	Log *sessionlog.Log

	// Tools executes tool calls. Optional; without it every call resolves to an
	// error result (still paired in the log).
	Tools *toolreg.Pipeline

	// Steps performs model requests. Required.
	Steps StepExecutor

	// Bus, when set, receives turn/step/tool events and the agent/pre-step
	// waterfall.
	Bus kernel.Context

	// MaxSteps bounds tool rounds within one turn. Zero means DefaultMaxSteps.
	MaxSteps int

	// SessionID is passed to tools through CallContext.
	SessionID string
}

// Turn runs one turn: turn/start, input messages, steps until the model stops
// calling tools, then turn/end with a reason.
func (l *Loop) Turn(ctx context.Context, input []llmstream.Message) (TurnResult, error) {
	if l == nil || l.Log == nil {
		return TurnResult{}, errors.New("agentloop: missing session log")
	}
	if l.Steps == nil {
		return TurnResult{}, errors.New("agentloop: missing step executor")
	}

	turn := l.Log.TurnCount() + 1
	maxSteps := l.MaxSteps
	if maxSteps <= 0 {
		maxSteps = DefaultMaxSteps
	}

	if err := l.log(ctx, sessionlog.TurnStart, sessionlog.TurnRef{Turn: turn}); err != nil {
		return TurnResult{}, err
	}
	for _, msg := range input {
		if err := l.log(ctx, sessionlog.UserMessage, sessionlog.MessageData{Message: msg}); err != nil {
			return TurnResult{}, err
		}
	}

	for step := 1; step <= maxSteps; step++ {
		if err := ctx.Err(); err != nil {
			return l.finish(ctx, turn, step-1, sessionlog.ReasonAborted)
		}

		req, ok, err := l.prepareStep(ctx, turn, step)
		if err != nil {
			_ = l.log(ctx, sessionlog.TurnEnd, sessionlog.TurnEndData{Turn: turn, Reason: sessionlog.ReasonError})
			return TurnResult{Turn: turn, Steps: step - 1, Reason: sessionlog.ReasonError}, err
		}
		if !ok {
			return l.finish(ctx, turn, step-1, sessionlog.ReasonRejected)
		}

		if err := l.log(ctx, sessionlog.StepStart, sessionlog.TurnRef{Turn: turn, Step: step}); err != nil {
			return TurnResult{}, err
		}

		res, stepErr := l.Steps.Step(ctx, req)
		if stepErr != nil {
			if err := l.log(ctx, sessionlog.AssistantAttempt, sessionlog.AttemptData{Failure: stepErr.Error()}); err != nil {
				return TurnResult{}, err
			}
			if err := l.log(ctx, sessionlog.StepEnd, sessionlog.TurnRef{Turn: turn, Step: step}); err != nil {
				return TurnResult{}, err
			}
			return l.finish(ctx, turn, step, sessionlog.ReasonAborted)
		}

		if err := l.log(ctx, sessionlog.AssistantMessage, sessionlog.AssistantData{
			Message: res.Message,
			Model:   res.Model,
			Usage:   res.Usage,
		}); err != nil {
			return TurnResult{}, err
		}

		calls := normalizeCalls(res)
		if len(calls) == 0 {
			if err := l.log(ctx, sessionlog.StepEnd, sessionlog.TurnRef{Turn: turn, Step: step}); err != nil {
				return TurnResult{}, err
			}
			return l.finish(ctx, turn, step, sessionlog.ReasonCompleted)
		}

		for _, call := range calls {
			if err := l.log(ctx, sessionlog.ToolCall, sessionlog.ToolCallData{
				CallID: call.ID,
				Name:   call.Name,
				Args:   call.Args,
			}); err != nil {
				return TurnResult{}, err
			}

			result := l.runTool(ctx, call, turn, step)

			if err := l.log(ctx, sessionlog.ToolResult, sessionlog.ToolResultData{
				CallID:  call.ID,
				Name:    call.Name,
				Content: result.Content,
				IsError: result.IsError,
			}); err != nil {
				return TurnResult{}, err
			}
		}

		if err := l.log(ctx, sessionlog.StepEnd, sessionlog.TurnRef{Turn: turn, Step: step}); err != nil {
			return TurnResult{}, err
		}
	}

	return l.finish(ctx, turn, maxSteps, sessionlog.ReasonMaxSteps)
}

// prepareStep derives messages from the log, snapshots the tool list and runs
// the pre-step waterfall. ok=false means a handler rejected the step.
func (l *Loop) prepareStep(ctx context.Context, turn, step int) (StepRequest, bool, error) {
	msgs, err := sessionlog.DeriveMessages(l.Log.Events())
	if err != nil {
		return StepRequest{}, false, fmt.Errorf("agentloop: derive messages: %w", err)
	}

	req := StepRequest{Turn: turn, Step: step, Messages: msgs}
	if l.Tools != nil {
		req.Tools = l.Tools.Definitions()
	}
	if l.Bus == nil {
		return req, true, nil
	}

	out, err := l.Bus.Waterfall(ctx, PreStepEvent, req, func() (any, error) { return req, nil })
	if err != nil {
		return StepRequest{}, false, nil
	}
	if next, ok := out.(StepRequest); ok {
		req = next
	}
	return req, true, nil
}

func (l *Loop) runTool(ctx context.Context, call toolreg.Call, turn, step int) toolreg.Result {
	if l.Tools == nil {
		return toolreg.Result{Content: fmt.Sprintf("tool %q is not available", call.Name), IsError: true}
	}
	return l.Tools.Execute(ctx, call, toolreg.CallContext{
		SessionID:  l.SessionID,
		Turn:       turn,
		Step:       step,
		ToolCallID: call.ID,
	})
}

func (l *Loop) finish(ctx context.Context, turn, steps int, reason string) (TurnResult, error) {
	if err := l.log(ctx, sessionlog.TurnEnd, sessionlog.TurnEndData{Turn: turn, Reason: reason}); err != nil {
		return TurnResult{Turn: turn, Steps: steps, Reason: reason}, err
	}
	return TurnResult{Turn: turn, Steps: steps, Reason: reason}, nil
}

// log appends to the session log and mirrors the payload onto the event bus, so
// plugins subscribed with ctx.On observe the same sequence the log records.
func (l *Loop) log(ctx context.Context, t sessionlog.EventType, data any) error {
	if _, err := l.Log.Append(t, data); err != nil {
		return err
	}
	if l.Bus != nil {
		l.Bus.Emit(ctx, string(t), data)
	}
	return nil
}

func normalizeCalls(res StepResult) []toolreg.Call {
	if len(res.ToolCalls) > 0 {
		return res.ToolCalls
	}
	blocks := res.Message.ToolCalls()
	if len(blocks) == 0 {
		return nil
	}
	calls := make([]toolreg.Call, len(blocks))
	for i, tc := range blocks {
		calls[i] = toolreg.Call{ID: tc.ID, Name: tc.Name, Args: tc.Args}
	}
	return calls
}
