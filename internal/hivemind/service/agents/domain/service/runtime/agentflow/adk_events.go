package agentflow

import (
	"errors"
	"fmt"
	"io"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/schema"
	"github.com/kiosk404/echoryn/internal/hivemind/service/agents/domain/entity"
	"github.com/kiosk404/echoryn/pkg/logger"
)

// ADKRunOutput is the result of consuming one ADK run.
type ADKRunOutput struct {
	// Final is the last assistant message without tool calls (the turn's answer).
	Final *schema.Message

	// Intermediate contains the assistant tool_call messages and the tool
	// result messages produced by the ReAct loop. They must be persisted to
	// session history so the agent retains tool context across turns.
	Intermediate []*schema.Message
}

// ConsumeADKEvents drains an ADK event iterator, translating events into the
// runtime's AgentEvent protocol (text/reasoning deltas, tool call start/end)
// and collecting the messages needed for session persistence.
//
// ADK event shape (v0.7.x):
//   - Role=assistant + IsStreaming: one stream per ChatModel round.
//   - Role=tool: one event per tool result (ToolCallID/Name set on the message).
//   - Err != nil: the run failed; later events are not produced.
func ConsumeADKEvents(
	iter *adk.AsyncIterator[*adk.AgentEvent],
	sw *schema.StreamWriter[*entity.AgentEvent],
	chain *StreamMiddlewareChain,
) (*ADKRunOutput, error) {
	if iter == nil {
		return nil, errors.New("nil ADK event iterator")
	}

	out := &ADKRunOutput{}
	var lastAssistant *schema.Message

	for {
		ev, ok := iter.Next()
		if !ok {
			break
		}
		if ev == nil {
			continue
		}
		if ev.Err != nil {
			// Preserve the previous behaviour: signal the failure on the event
			// stream before the run-level error propagates to the runner.
			if sw != nil {
				sw.Send(&entity.AgentEvent{
					Type:  entity.EventError,
					Error: ev.Err.Error(),
				}, nil)
			}
			return nil, ev.Err
		}
		if ev.Output == nil || ev.Output.MessageOutput == nil {
			continue
		}

		mv := ev.Output.MessageOutput

		// Tool results are emitted by the tool node between ChatModel rounds.
		if mv.Role == schema.Tool {
			msg, err := materializeADKMessage(mv)
			if err != nil {
				return nil, fmt.Errorf("failed to read tool result: %w", err)
			}
			if msg == nil {
				continue
			}
			out.Intermediate = append(out.Intermediate, msg)
			if sw != nil {
				sw.Send(&entity.AgentEvent{
					Type: entity.EventToolCallEnd,
					ToolResult: &entity.ToolResult{
						ToolCallID: msg.ToolCallID,
						Name:       msg.Name,
						Content:    msg.Content,
					},
				}, nil)
			}
			continue
		}

		// Assistant output: either a full message or a streaming round.
		var msg *schema.Message
		var err error
		if mv.IsStreaming && mv.MessageStream != nil {
			msg, err = consumeAssistantStream(mv.MessageStream, sw, chain)
		} else {
			msg = mv.Message
		}
		if err != nil {
			return nil, fmt.Errorf("failed to read assistant output: %w", err)
		}
		if msg == nil {
			continue
		}

		// A round that called tools is intermediate; the last round without
		// tool calls is the turn's answer.
		if len(msg.ToolCalls) > 0 {
			out.Intermediate = append(out.Intermediate, msg)
		} else {
			lastAssistant = msg
		}
	}

	if lastAssistant == nil {
		lastAssistant = &schema.Message{Role: schema.Assistant}
	}
	out.Final = lastAssistant

	logger.Debug("[AgentFlow/ADK] run consumed: %d intermediate message(s), final_len=%d",
		len(out.Intermediate), len(lastAssistant.Content))

	return out, nil
}

// consumeAssistantStream drains one streaming ChatModel round, emitting
// text/reasoning deltas and tool call starts, and returns the assembled message.
func consumeAssistantStream(
	sr adk.MessageStream,
	sw *schema.StreamWriter[*entity.AgentEvent],
	chain *StreamMiddlewareChain,
) (*schema.Message, error) {
	defer sr.Close()

	var chunks []*schema.Message
	for {
		chunk, err := sr.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if chunk == nil {
			continue
		}

		// Response-side middleware chain (tool call name trimming, payload logging).
		if chain != nil {
			chunk = chain.Apply(chunk)
			if chunk == nil {
				continue
			}
		}
		chunks = append(chunks, chunk)

		if sw == nil {
			continue
		}
		if chunk.Content != "" {
			sw.Send(&entity.AgentEvent{
				Type:  entity.EventTextDelta,
				Delta: chunk.Content,
			}, nil)
		}
		if chunk.ReasoningContent != "" {
			sw.Send(&entity.AgentEvent{
				Type:           entity.EventReasoningDelta,
				ReasoningDelta: chunk.ReasoningContent,
			}, nil)
		}
		for _, tc := range chunk.ToolCalls {
			sw.Send(&entity.AgentEvent{
				Type: entity.EventToolCallStart,
				ToolCall: &entity.ToolCall{
					ID:        tc.ID,
					Name:      tc.Function.Name,
					Arguments: tc.Function.Arguments,
				},
			}, nil)
		}
	}

	if len(chunks) == 0 {
		return &schema.Message{Role: schema.Assistant}, nil
	}

	msg, err := schema.ConcatMessages(chunks)
	if err != nil {
		return nil, fmt.Errorf("failed to concat stream chunks: %w", err)
	}
	return msg, nil
}

// materializeADKMessage converts a non-streaming or streaming ADK message
// variant into a single message.
func materializeADKMessage(mv *adk.MessageVariant) (*schema.Message, error) {
	if mv == nil {
		return nil, nil
	}
	if mv.IsStreaming && mv.MessageStream != nil {
		defer mv.MessageStream.Close()

		var chunks []*schema.Message
		for {
			chunk, err := mv.MessageStream.Recv()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, err
			}
			if chunk != nil {
				chunks = append(chunks, chunk)
			}
		}
		if len(chunks) == 0 {
			return nil, nil
		}
		return schema.ConcatMessages(chunks)
	}
	return mv.Message, nil
}
