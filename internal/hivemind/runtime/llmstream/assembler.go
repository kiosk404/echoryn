package llmstream

import "fmt"

// Assembler folds raw stream deltas into ordered content blocks.
//
// Adapters only emit deltas; the loop needs complete blocks (text, reasoning,
// tool calls with full JSON arguments). Text deltas merge into the trailing
// block of the same type; tool calls are keyed by id and accumulate argument
// fragments in arrival order.
type Assembler struct {
	blocks []Block
	index  map[string]int
	usage  *Usage
}

// NewAssembler returns an empty assembler.
func NewAssembler() *Assembler {
	return &Assembler{index: make(map[string]int)}
}

// Add consumes one chunk. Unknown chunk types, duplicate tool-call ids and
// deltas for unknown calls are errors: silently dropping them would corrupt the
// derived transcript.
func (a *Assembler) Add(c StreamChunk) error {
	switch c.Type {
	case ChunkTextDelta:
		a.appendText(BlockText, c.Text)
	case ChunkReasoningDelta:
		a.appendText(BlockReasoning, c.Text)
	case ChunkToolCallStart:
		if c.ToolCallID == "" {
			return fmt.Errorf("llmstream: tool-call-start without id")
		}
		if _, exists := a.index[c.ToolCallID]; exists {
			return fmt.Errorf("llmstream: duplicate tool-call id %q", c.ToolCallID)
		}
		a.index[c.ToolCallID] = len(a.blocks)
		a.blocks = append(a.blocks, Block{
			Type:     BlockToolCall,
			ToolCall: &ToolCall{ID: c.ToolCallID, Name: c.ToolName},
		})
	case ChunkToolCallDelta:
		idx, ok := a.index[c.ToolCallID]
		if !ok {
			return fmt.Errorf("llmstream: tool-call-delta for unknown id %q", c.ToolCallID)
		}
		tc := a.blocks[idx].ToolCall
		tc.Args = append(tc.Args, c.ArgsDelta...)
	case ChunkToolCallEnd:
		if _, ok := a.index[c.ToolCallID]; !ok {
			return fmt.Errorf("llmstream: tool-call-end for unknown id %q", c.ToolCallID)
		}
	case ChunkUsage:
		if c.Usage != nil {
			u := *c.Usage
			a.usage = &u
		}
	case ChunkDone:
		// Terminal marker; Recv returns io.EOF after it.
	default:
		return fmt.Errorf("llmstream: unknown chunk type %q", c.Type)
	}
	return nil
}

func (a *Assembler) appendText(t BlockType, text string) {
	if text == "" {
		return
	}
	if n := len(a.blocks); n > 0 && a.blocks[n-1].Type == t {
		a.blocks[n-1].Text += text
		return
	}
	a.blocks = append(a.blocks, Block{Type: t, Text: text})
}

// Blocks returns a deep copy of the assembled blocks.
func (a *Assembler) Blocks() []Block {
	out := make([]Block, len(a.blocks))
	for i, b := range a.blocks {
		out[i] = b
		if b.ToolCall != nil {
			tc := *b.ToolCall
			if b.ToolCall.Args != nil {
				tc.Args = append([]byte(nil), b.ToolCall.Args...)
			}
			out[i].ToolCall = &tc
		}
	}
	return out
}

// Usage returns the usage reported by the stream, if any.
func (a *Assembler) Usage() *Usage {
	if a.usage == nil {
		return nil
	}
	u := *a.usage
	return &u
}

// Message wraps the assembled blocks in an assistant message.
func (a *Assembler) Message() Message {
	return Message{Role: RoleAssistant, Blocks: a.Blocks()}
}
