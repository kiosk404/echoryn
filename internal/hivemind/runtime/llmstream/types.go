// Package llmstream defines the provider-neutral streaming protocol used by the
// agent loop. Adapters translate a provider's wire format into these types, and
// the loop only ever sees them, so swapping a provider never touches the loop.
//
// It mirrors deepseek-harness's ContentBlock / StreamChunk contract: messages
// carry ordered content blocks, tool results are their own message role, and a
// stream is a sequence of deltas assembled by BlockAssembler.
package llmstream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Role is the author of a message.
type Role string

const (
	RoleSystem    Role = "system"
	RoleDeveloper Role = "developer"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// BlockType enumerates the content a message can carry.
type BlockType string

const (
	BlockText         BlockType = "text"
	BlockReasoning    BlockType = "reasoning"
	BlockImage        BlockType = "image"
	BlockFile         BlockType = "file"
	BlockToolCall     BlockType = "tool-call"
	BlockToolAddition BlockType = "tool-addition"
	BlockToolRemoval  BlockType = "tool-removal"
)

// ToolCall is a model-initiated invocation. Args holds the raw JSON produced by
// the model; it is validated by the tool layer, not here.
type ToolCall struct {
	ID   string          `json:"id"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args,omitempty"`
}

// Block is one unit of message content.
type Block struct {
	Type BlockType `json:"type"`

	// Text is set for BlockText and BlockReasoning.
	Text string `json:"text,omitempty"`

	// Attachment fields, set for BlockImage and BlockFile.
	URL      string `json:"url,omitempty"`
	MIME     string `json:"mime,omitempty"`
	Filename string `json:"filename,omitempty"`

	// Tool fields, set for BlockToolCall and the tool-addition/removal blocks.
	ToolCall *ToolCall `json:"tool_call,omitempty"`
	ToolName string    `json:"tool_name,omitempty"`
}

// Message is the provider-neutral chat message.
type Message struct {
	Role   Role    `json:"role"`
	Blocks []Block `json:"blocks,omitempty"`

	// ToolCallID identifies the call this message answers (role=tool).
	ToolCallID string `json:"tool_call_id,omitempty"`

	// ToolName names the tool this message answers (role=tool). Some providers
	// require it alongside ToolCallID.
	ToolName string `json:"tool_name,omitempty"`

	// IsError marks a tool result as a failure the model must see.
	IsError bool `json:"is_error,omitempty"`
}

// Text builds a single-text-block message.
func Text(role Role, text string) Message {
	return Message{Role: role, Blocks: []Block{{Type: BlockText, Text: text}}}
}

// ToolResult builds a tool-role message answering callID.
func ToolResult(callID, name, content string, isError bool) Message {
	return Message{
		Role:       RoleTool,
		Blocks:     []Block{{Type: BlockText, Text: content}},
		ToolCallID: callID,
		ToolName:   name,
		IsError:    isError,
	}
}

// Text concatenates every text block in order.
func (m Message) Text() string {
	var out string
	for _, b := range m.Blocks {
		if b.Type == BlockText {
			out += b.Text
		}
	}
	return out
}

// ToolCalls returns the tool calls carried by the message.
func (m Message) ToolCalls() []ToolCall {
	var calls []ToolCall
	for _, b := range m.Blocks {
		if b.Type == BlockToolCall && b.ToolCall != nil {
			calls = append(calls, *b.ToolCall)
		}
	}
	return calls
}

// Usage reports token accounting for one request.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens,omitempty"`
	CompletionTokens int `json:"completion_tokens,omitempty"`
	TotalTokens      int `json:"total_tokens,omitempty"`
}

// ChunkType enumerates stream frames.
type ChunkType string

const (
	ChunkTextDelta      ChunkType = "text-delta"
	ChunkReasoningDelta ChunkType = "reasoning-delta"
	ChunkToolCallStart  ChunkType = "tool-call-start"
	ChunkToolCallDelta  ChunkType = "tool-call-delta"
	ChunkToolCallEnd    ChunkType = "tool-call-end"
	ChunkUsage          ChunkType = "usage"
	ChunkDone           ChunkType = "done"
)

// StreamChunk is one raw frame from an adapter. Text and tool arguments arrive
// as deltas; BlockAssembler folds them into content blocks.
type StreamChunk struct {
	Type ChunkType `json:"type"`

	// Text carries text/reasoning deltas.
	Text string `json:"text,omitempty"`

	// Tool call fields.
	ToolCallID string `json:"tool_call_id,omitempty"`
	ToolName   string `json:"tool_name,omitempty"`
	ArgsDelta  string `json:"args_delta,omitempty"`

	// Usage is set on ChunkUsage.
	Usage *Usage `json:"usage,omitempty"`
}

// ToolSpec is the model-visible declaration of a tool.
type ToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Schema      json.RawMessage `json:"schema,omitempty"`
}

// Request is the provider-neutral model request.
type Request struct {
	Provider    string            `json:"provider,omitempty"`
	Model       string            `json:"model,omitempty"`
	Messages    []Message         `json:"messages"`
	Tools       []ToolSpec        `json:"tools,omitempty"`
	Temperature *float64          `json:"temperature,omitempty"`
	MaxTokens   int               `json:"max_tokens,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
}

// Stream yields raw chunks. Recv returns io.EOF once the stream is exhausted;
// any other error is a provider failure. Close releases the underlying reader.
type Stream interface {
	Recv() (StreamChunk, error)
	Close()
}

// Adapter opens a stream for a request.
type Adapter interface {
	Stream(ctx context.Context, req Request) (Stream, error)
}

// Failure is a structured provider/step failure. Retryable lets the loop or a
// retry plugin decide whether another attempt is worthwhile.
type Failure struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable,omitempty"`
}

func (f *Failure) Error() string {
	if f == nil {
		return ""
	}
	if f.Code == "" {
		return f.Message
	}
	return f.Code + ": " + f.Message
}

// NewFailure wraps a plain error as a non-retryable failure with code "error".
func NewFailure(err error) *Failure {
	if err == nil {
		return nil
	}
	return &Failure{Code: "error", Message: err.Error()}
}

// AsFailure extracts a *Failure from err, if any.
func AsFailure(err error) (*Failure, bool) {
	var f *Failure
	if errors.As(err, &f) {
		return f, true
	}
	return nil, false
}

// ErrStreamClosed is returned by adapters whose stream was already consumed.
var ErrStreamClosed = errors.New("llmstream: stream closed")

// Drain consumes a stream and returns its assembled blocks and usage.
func Drain(s Stream) ([]Block, *Usage, error) {
	if s == nil {
		return nil, nil, fmt.Errorf("llmstream: nil stream")
	}
	defer s.Close()
	asm := NewAssembler()
	for {
		chunk, err := s.Recv()
		if errors.Is(err, io.EOF) {
			return asm.Blocks(), asm.Usage(), nil
		}
		if err != nil {
			return nil, nil, err
		}
		if err := asm.Add(chunk); err != nil {
			return nil, nil, err
		}
	}
}
