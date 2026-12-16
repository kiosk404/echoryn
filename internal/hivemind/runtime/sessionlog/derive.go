package sessionlog

import (
	"encoding/json"
	"fmt"

	"github.com/kiosk404/echoryn/internal/hivemind/runtime/llmstream"
)

type derivedEntry struct {
	seq int64
	msg llmstream.Message
}

// DeriveMessages projects the log into the model-visible history.
//
// Only surface events contribute. Events that are logged for audit but are not
// model-visible (assistant/attempt, request/header, turn/step markers) are
// skipped. A replace surface op removes the entries whose source seq falls in
// the replaced range before appending the new message, which is how compaction
// rewrites history without deleting it.
func DeriveMessages(events []Event) ([]llmstream.Message, error) {
	entries := make([]derivedEntry, 0, len(events))

	for _, ev := range events {
		msg, ok, err := messageOf(ev)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}

		if op := ev.SurfaceOp; op != nil && op.Op == SurfaceReplace {
			entries = removeRange(entries, op.StartSeq, op.EndSeq)
		}
		entries = append(entries, derivedEntry{seq: ev.Seq, msg: msg})
	}

	out := make([]llmstream.Message, len(entries))
	for i, e := range entries {
		out[i] = e.msg
	}
	return out, nil
}

func messageOf(ev Event) (llmstream.Message, bool, error) {
	switch ev.Type {
	case SystemMessage, DeveloperMessage, UserMessage:
		var d MessageData
		if err := decodeData(ev, &d); err != nil {
			return llmstream.Message{}, false, err
		}
		return d.Message, true, nil

	case AssistantMessage:
		var d AssistantData
		if err := decodeData(ev, &d); err != nil {
			return llmstream.Message{}, false, err
		}
		return d.Message, true, nil

	case ToolResult:
		var d ToolResultData
		if err := decodeData(ev, &d); err != nil {
			return llmstream.Message{}, false, err
		}
		return llmstream.ToolResult(d.CallID, d.Name, d.Content, d.IsError), true, nil

	case AssistantAttempt:
		// Failures are recorded but must never enter the model history.
		return llmstream.Message{}, false, nil
	}

	if ev.Type.IsSurface() {
		return llmstream.Message{}, false, fmt.Errorf("sessionlog: surface event %q has no message mapping", ev.Type)
	}
	return llmstream.Message{}, false, nil
}

func removeRange(entries []derivedEntry, start, end int64) []derivedEntry {
	out := entries[:0]
	for _, e := range entries {
		if e.seq < start || e.seq > end {
			out = append(out, e)
		}
	}
	return out
}

func decodeData(ev Event, dst any) error {
	if len(ev.Data) == 0 {
		return fmt.Errorf("sessionlog: event %d (%s) has no payload", ev.Seq, ev.Type)
	}
	if err := json.Unmarshal(ev.Data, dst); err != nil {
		return fmt.Errorf("sessionlog: decode event %d (%s): %w", ev.Seq, ev.Type, err)
	}
	return nil
}
