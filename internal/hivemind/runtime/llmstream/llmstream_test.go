package llmstream

import (
	"errors"
	"io"
	"reflect"
	"testing"
)

func TestAssemblerMergesTextAndReasoning(t *testing.T) {
	a := NewAssembler()
	for _, c := range []StreamChunk{
		{Type: ChunkReasoningDelta, Text: "think "},
		{Type: ChunkReasoningDelta, Text: "hard"},
		{Type: ChunkTextDelta, Text: "hello "},
		{Type: ChunkTextDelta, Text: "world"},
		{Type: ChunkUsage, Usage: &Usage{PromptTokens: 3, CompletionTokens: 4, TotalTokens: 7}},
	} {
		if err := a.Add(c); err != nil {
			t.Fatalf("Add(%v): %v", c.Type, err)
		}
	}

	blocks := a.Blocks()
	if len(blocks) != 2 {
		t.Fatalf("blocks = %d, want 2: %+v", len(blocks), blocks)
	}
	if blocks[0].Type != BlockReasoning || blocks[0].Text != "think hard" {
		t.Errorf("reasoning block = %+v", blocks[0])
	}
	if blocks[1].Type != BlockText || blocks[1].Text != "hello world" {
		t.Errorf("text block = %+v", blocks[1])
	}
	if u := a.Usage(); u == nil || u.TotalTokens != 7 {
		t.Errorf("usage = %+v", u)
	}
	if got := a.Message().Role; got != RoleAssistant {
		t.Errorf("message role = %q", got)
	}
}

func TestAssemblerToolCall(t *testing.T) {
	a := NewAssembler()
	for _, c := range []StreamChunk{
		{Type: ChunkToolCallStart, ToolCallID: "call-1", ToolName: "read"},
		{Type: ChunkToolCallDelta, ToolCallID: "call-1", ArgsDelta: `{"path"`},
		{Type: ChunkToolCallDelta, ToolCallID: "call-1", ArgsDelta: `:"a.txt"}`},
		{Type: ChunkToolCallEnd, ToolCallID: "call-1"},
	} {
		if err := a.Add(c); err != nil {
			t.Fatalf("Add: %v", err)
		}
	}

	calls := a.Message().ToolCalls()
	if len(calls) != 1 {
		t.Fatalf("calls = %d", len(calls))
	}
	want := ToolCall{ID: "call-1", Name: "read", Args: []byte(`{"path":"a.txt"}`)}
	if !reflect.DeepEqual(calls[0], want) {
		t.Errorf("call = %+v, want %+v", calls[0], want)
	}
}

func TestAssemblerRejectsBadFrames(t *testing.T) {
	cases := []StreamChunk{
		{Type: "nope"},
		{Type: ChunkToolCallStart},
		{Type: ChunkToolCallDelta, ToolCallID: "missing", ArgsDelta: "{}"},
		{Type: ChunkToolCallEnd, ToolCallID: "missing"},
	}
	for _, c := range cases {
		if err := NewAssembler().Add(c); err == nil {
			t.Errorf("Add(%+v) = nil error, want error", c)
		}
	}

	a := NewAssembler()
	if err := a.Add(StreamChunk{Type: ChunkToolCallStart, ToolCallID: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := a.Add(StreamChunk{Type: ChunkToolCallStart, ToolCallID: "x"}); err == nil {
		t.Error("duplicate tool-call id accepted")
	}
}

type sliceStream struct {
	chunks []StreamChunk
	i      int
}

func (s *sliceStream) Recv() (StreamChunk, error) {
	if s.i >= len(s.chunks) {
		return StreamChunk{}, io.EOF
	}
	c := s.chunks[s.i]
	s.i++
	return c, nil
}

func (s *sliceStream) Close() {}

func TestDrain(t *testing.T) {
	blocks, usage, err := Drain(&sliceStream{chunks: []StreamChunk{
		{Type: ChunkTextDelta, Text: "ok"},
		{Type: ChunkUsage, Usage: &Usage{TotalTokens: 1}},
	}})
	if err != nil {
		t.Fatalf("Drain: %v", err)
	}
	if len(blocks) != 1 || blocks[0].Text != "ok" {
		t.Errorf("blocks = %+v", blocks)
	}
	if usage == nil || usage.TotalTokens != 1 {
		t.Errorf("usage = %+v", usage)
	}

	if _, _, err := Drain(nil); err == nil {
		t.Error("Drain(nil) = nil error")
	}

	_, _, err = Drain(&sliceStream{chunks: []StreamChunk{{Type: "bad"}}})
	if err == nil {
		t.Error("Drain(bad frame) = nil error")
	}
}

func TestFailure(t *testing.T) {
	f := &Failure{Code: "rate_limit", Message: "slow down", Retryable: true}
	if got := f.Error(); got != "rate_limit: slow down" {
		t.Errorf("Error() = %q", got)
	}
	got, ok := AsFailure(f)
	if !ok || got.Code != "rate_limit" {
		t.Errorf("AsFailure = %+v, %v", got, ok)
	}
	if _, ok := AsFailure(errors.New("plain")); ok {
		t.Error("AsFailure(plain) = true")
	}
	if got := NewFailure(nil); got != nil {
		t.Errorf("NewFailure(nil) = %+v", got)
	}
}
