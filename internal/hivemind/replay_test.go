package hivemind

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kiosk404/echoryn/internal/hivemind/runtime/llmstream"
	"github.com/kiosk404/echoryn/internal/hivemind/runtime/sessionlog"
)

func TestWriteReplayDerivesMessages(t *testing.T) {
	log := sessionlog.NewLog()
	if _, err := log.Append(sessionlog.UserMessage, sessionlog.MessageData{
		Message: llmstream.Text(llmstream.RoleUser, "read a file"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(sessionlog.AssistantMessage, sessionlog.AssistantData{
		Message: llmstream.Message{
			Role: llmstream.RoleAssistant,
			Blocks: []llmstream.Block{{
				Type:     llmstream.BlockToolCall,
				ToolCall: &llmstream.ToolCall{ID: "c1", Name: "read", Args: json.RawMessage(`{"path":"a"}`)},
			}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(sessionlog.ToolResult, sessionlog.ToolResultData{
		CallID: "c1", Name: "read", Content: "data",
	}); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := sessionlog.NewStore(path).Save(log.Events()); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if err := writeReplay(&buf, path); err != nil {
		t.Fatalf("writeReplay: %v", err)
	}

	out := buf.String()
	for _, want := range []string{"3 events, 3 messages", "user", "assistant", "tool", "tool: read"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}

	if err := writeReplay(&bytes.Buffer{}, filepath.Join(t.TempDir(), "missing.jsonl")); err == nil {
		t.Error("missing file replay succeeded")
	}
}
