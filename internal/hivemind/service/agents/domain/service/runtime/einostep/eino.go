// Package einostep adapts Eino chat models to the agentloop step contract and
// converts agentloop types to Eino's message/tool types.
//
// It lives outside the core runtime packages (internal/hivemind/runtime) so
// they stay free of third-party dependencies: the loop depends on llmstream,
// and this adapter is the only place that knows about Eino.
package einostep

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/eino-contrib/jsonschema"

	"github.com/kiosk404/echoryn/internal/hivemind/runtime/agentloop"
	"github.com/kiosk404/echoryn/internal/hivemind/runtime/llmstream"
	"github.com/kiosk404/echoryn/internal/hivemind/runtime/toolreg"
)

// Adapter implements llmstream.Adapter on top of an Eino chat model.
type Adapter struct {
	Model model.BaseChatModel
}

var _ llmstream.Adapter = (*Adapter)(nil)

// Stream opens a provider stream and wraps it in the neutral chunk protocol.
func (a *Adapter) Stream(ctx context.Context, req llmstream.Request) (llmstream.Stream, error) {
	if a == nil || a.Model == nil {
		return nil, errors.New("einostep: nil chat model")
	}

	msgs, err := ToEinoMessages(req.Messages)
	if err != nil {
		return nil, err
	}
	opts, err := toEinoOptions(req)
	if err != nil {
		return nil, err
	}

	sr, err := a.Model.Stream(ctx, msgs, opts...)
	if err != nil {
		return nil, fmt.Errorf("einostep: stream: %w", err)
	}
	return &stream{sr: sr, started: make(map[string]bool), ids: make(map[string]string)}, nil
}

// Step implements agentloop.StepExecutor for a single Eino model.
type Step struct {
	Model     model.BaseChatModel
	Provider  string
	ModelName string

	Temperature *float64
	MaxTokens   int
}

var _ agentloop.StepExecutor = (*Step)(nil)

// Step runs one model request and assembles the stream into a message.
func (s *Step) Step(ctx context.Context, req agentloop.StepRequest) (agentloop.StepResult, error) {
	if s == nil || s.Model == nil {
		return agentloop.StepResult{}, errors.New("einostep: nil chat model")
	}

	llmReq := llmstream.Request{
		Provider:    s.Provider,
		Model:       s.ModelName,
		Messages:    req.Messages,
		Tools:       ToolSpecs(req.Tools),
		Temperature: s.Temperature,
		MaxTokens:   s.MaxTokens,
	}

	st, err := (&Adapter{Model: s.Model}).Stream(ctx, llmReq)
	if err != nil {
		return agentloop.StepResult{}, err
	}
	defer st.Close()

	asm := llmstream.NewAssembler()
	for {
		chunk, err := st.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return agentloop.StepResult{}, err
		}
		if err := asm.Add(chunk); err != nil {
			return agentloop.StepResult{}, err
		}
	}

	msg := asm.Message()
	toolCalls := msg.ToolCalls()
	calls := make([]toolreg.Call, len(toolCalls))
	for i, tc := range toolCalls {
		calls[i] = toolreg.Call{ID: tc.ID, Name: tc.Name, Args: tc.Args}
	}

	return agentloop.StepResult{
		Message:   msg,
		ToolCalls: calls,
		Usage:     asm.Usage(),
		Model:     s.ModelName,
	}, nil
}

// ToEinoMessages converts neutral messages into Eino messages.
//
// Eino has no developer role, so developer messages are sent as system
// messages. Tool results carry both the call id and the tool name because some
// providers require the name to correlate the result.
func ToEinoMessages(msgs []llmstream.Message) ([]*schema.Message, error) {
	out := make([]*schema.Message, 0, len(msgs))
	for i, m := range msgs {
		em, err := toEinoMessage(m)
		if err != nil {
			return nil, fmt.Errorf("einostep: message %d: %w", i, err)
		}
		out = append(out, em)
	}
	return out, nil
}

func toEinoMessage(m llmstream.Message) (*schema.Message, error) {
	role, err := einoRole(m.Role)
	if err != nil {
		return nil, err
	}

	em := &schema.Message{
		Role:       role,
		ToolCallID: m.ToolCallID,
		ToolName:   m.ToolName,
	}

	var text, reasoning strings.Builder
	for _, b := range m.Blocks {
		switch b.Type {
		case llmstream.BlockText:
			text.WriteString(b.Text)
		case llmstream.BlockReasoning:
			reasoning.WriteString(b.Text)
		case llmstream.BlockToolCall:
			if b.ToolCall == nil {
				continue
			}
			args := string(b.ToolCall.Args)
			if args == "" {
				args = "{}"
			}
			em.ToolCalls = append(em.ToolCalls, schema.ToolCall{
				ID:   b.ToolCall.ID,
				Type: "function",
				Function: schema.FunctionCall{
					Name:      b.ToolCall.Name,
					Arguments: args,
				},
			})
		case llmstream.BlockToolAddition, llmstream.BlockToolRemoval:
			// The request already carries the resolved tool list, so these
			// developer hints are not forwarded.
		default:
			return nil, fmt.Errorf("block type %q is not supported", b.Type)
		}
	}
	em.Content = text.String()
	em.ReasoningContent = reasoning.String()
	return em, nil
}

func einoRole(r llmstream.Role) (schema.RoleType, error) {
	switch r {
	case llmstream.RoleSystem, llmstream.RoleDeveloper:
		return schema.System, nil
	case llmstream.RoleUser:
		return schema.User, nil
	case llmstream.RoleAssistant:
		return schema.Assistant, nil
	case llmstream.RoleTool:
		return schema.Tool, nil
	default:
		return "", fmt.Errorf("role %q is not supported", r)
	}
}

// ToolSpecs converts registry definitions into model-visible tool declarations.
func ToolSpecs(defs []toolreg.Definition) []llmstream.ToolSpec {
	out := make([]llmstream.ToolSpec, 0, len(defs))
	for _, d := range defs {
		out = append(out, llmstream.ToolSpec{
			Name:        d.Name,
			Description: d.Description,
			Schema:      d.Schema,
		})
	}
	return out
}

// ToToolInfos converts tool declarations into Eino tool infos. A raw JSON
// schema is passed through unchanged so nested object/array parameters survive.
func ToToolInfos(specs []llmstream.ToolSpec) ([]*schema.ToolInfo, error) {
	out := make([]*schema.ToolInfo, 0, len(specs))
	for _, s := range specs {
		if s.Name == "" {
			return nil, errors.New("einostep: tool spec without a name")
		}
		info := &schema.ToolInfo{Name: s.Name, Desc: s.Description}
		if len(s.Schema) > 0 {
			var js jsonschema.Schema
			if err := json.Unmarshal(s.Schema, &js); err != nil {
				return nil, fmt.Errorf("einostep: tool %q schema: %w", s.Name, err)
			}
			info.ParamsOneOf = schema.NewParamsOneOfByJSONSchema(&js)
		}
		out = append(out, info)
	}
	return out, nil
}

func toEinoOptions(req llmstream.Request) ([]model.Option, error) {
	var opts []model.Option
	if req.Temperature != nil {
		opts = append(opts, model.WithTemperature(float32(*req.Temperature)))
	}
	if req.MaxTokens > 0 {
		opts = append(opts, model.WithMaxTokens(req.MaxTokens))
	}
	if len(req.Tools) > 0 {
		infos, err := ToToolInfos(req.Tools)
		if err != nil {
			return nil, err
		}
		opts = append(opts, model.WithTools(infos))
	}
	return opts, nil
}

// stream converts an Eino message stream into neutral chunks. One Eino message
// can produce several chunks (text plus tool calls), so a pending queue is used
// to keep Recv one-chunk-at-a-time.
type stream struct {
	sr      *schema.StreamReader[*schema.Message]
	pending []llmstream.StreamChunk

	order   []string
	ids     map[string]string
	started map[string]bool
	done    bool
}

func (s *stream) Recv() (llmstream.StreamChunk, error) {
	for {
		if len(s.pending) > 0 {
			c := s.pending[0]
			s.pending = s.pending[1:]
			return c, nil
		}
		if s.done {
			return llmstream.StreamChunk{}, io.EOF
		}

		msg, err := s.sr.Recv()
		if errors.Is(err, io.EOF) {
			s.done = true
			for _, key := range s.order {
				s.pending = append(s.pending, llmstream.StreamChunk{
					Type:       llmstream.ChunkToolCallEnd,
					ToolCallID: s.ids[key],
				})
			}
			continue
		}
		if err != nil {
			return llmstream.StreamChunk{}, err
		}
		if err := s.push(msg); err != nil {
			return llmstream.StreamChunk{}, err
		}
	}
}

func (s *stream) Close() {
	if s.sr != nil {
		s.sr.Close()
	}
}

func (s *stream) push(msg *schema.Message) error {
	if msg == nil {
		return nil
	}
	if msg.Content != "" {
		s.pending = append(s.pending, llmstream.StreamChunk{Type: llmstream.ChunkTextDelta, Text: msg.Content})
	}
	if msg.ReasoningContent != "" {
		s.pending = append(s.pending, llmstream.StreamChunk{Type: llmstream.ChunkReasoningDelta, Text: msg.ReasoningContent})
	}

	for _, tc := range msg.ToolCalls {
		key, err := s.keyFor(tc)
		if err != nil {
			return err
		}
		if !s.started[key] {
			s.started[key] = true
			s.order = append(s.order, key)
			id := tc.ID
			if id == "" {
				id = key
			}
			s.ids[key] = id
			s.pending = append(s.pending, llmstream.StreamChunk{
				Type:       llmstream.ChunkToolCallStart,
				ToolCallID: id,
				ToolName:   tc.Function.Name,
			})
			if tc.Function.Arguments != "" {
				s.pending = append(s.pending, llmstream.StreamChunk{
					Type:       llmstream.ChunkToolCallDelta,
					ToolCallID: id,
					ArgsDelta:  tc.Function.Arguments,
				})
			}
			continue
		}
		if tc.Function.Arguments != "" {
			s.pending = append(s.pending, llmstream.StreamChunk{
				Type:       llmstream.ChunkToolCallDelta,
				ToolCallID: s.ids[key],
				ArgsDelta:  tc.Function.Arguments,
			})
		}
	}

	if msg.ResponseMeta != nil && msg.ResponseMeta.Usage != nil {
		u := msg.ResponseMeta.Usage
		s.pending = append(s.pending, llmstream.StreamChunk{
			Type: llmstream.ChunkUsage,
			Usage: &llmstream.Usage{
				PromptTokens:     u.PromptTokens,
				CompletionTokens: u.CompletionTokens,
				TotalTokens:      u.TotalTokens,
			},
		})
	}
	return nil
}

func (s *stream) keyFor(tc schema.ToolCall) (string, error) {
	if tc.Index != nil {
		return fmt.Sprintf("#%d", *tc.Index), nil
	}
	if tc.ID != "" {
		return tc.ID, nil
	}
	if len(s.order) == 1 {
		return s.order[0], nil
	}
	return "", errors.New("einostep: tool call chunk has neither index nor id")
}

// FromEinoMessage converts an Eino message into the neutral representation.
// Multimodal parts are not converted; callers that need images should extend
// the neutral block types first.
func FromEinoMessage(m *schema.Message) llmstream.Message {
	if m == nil {
		return llmstream.Message{}
	}

	nm := llmstream.Message{
		ToolCallID: m.ToolCallID,
		ToolName:   m.ToolName,
	}
	switch m.Role {
	case schema.System:
		nm.Role = llmstream.RoleSystem
	case schema.Assistant:
		nm.Role = llmstream.RoleAssistant
	case schema.Tool:
		nm.Role = llmstream.RoleTool
	default:
		nm.Role = llmstream.RoleUser
	}

	if m.Content != "" {
		nm.Blocks = append(nm.Blocks, llmstream.Block{Type: llmstream.BlockText, Text: m.Content})
	}
	if m.ReasoningContent != "" {
		nm.Blocks = append(nm.Blocks, llmstream.Block{Type: llmstream.BlockReasoning, Text: m.ReasoningContent})
	}
	for _, tc := range m.ToolCalls {
		args := json.RawMessage(tc.Function.Arguments)
		if len(args) == 0 {
			args = nil
		}
		nm.Blocks = append(nm.Blocks, llmstream.Block{
			Type:     llmstream.BlockToolCall,
			ToolCall: &llmstream.ToolCall{ID: tc.ID, Name: tc.Function.Name, Args: args},
		})
	}
	return nm
}

// FromEinoMessages converts a slice of Eino messages into neutral messages.
func FromEinoMessages(msgs []*schema.Message) []llmstream.Message {
	out := make([]llmstream.Message, 0, len(msgs))
	for _, m := range msgs {
		if m == nil {
			continue
		}
		out = append(out, FromEinoMessage(m))
	}
	return out
}
