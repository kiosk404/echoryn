package sessionlog

import (
	"encoding/json"
	"time"
)

// MissingToolResult describes a tool call that never got a result.
type MissingToolResult struct {
	Call ToolCallData
	Seq  int64
}

// MissingToolResults returns tool calls without a matching tool/result.
//
// A step can fail (panic, cancellation, crash) between logging the call and
// logging its result. The log must still pair every call with a result, so the
// loop appends one on the failure path and Repair backfills logs written by an
// older build.
func MissingToolResults(events []Event) []MissingToolResult {
	type openCall struct {
		data ToolCallData
		seq  int64
	}

	open := make(map[string]openCall)
	var order []string

	for _, ev := range events {
		switch ev.Type {
		case ToolCall:
			var d ToolCallData
			if err := decodeData(ev, &d); err != nil || d.CallID == "" {
				continue
			}
			if _, exists := open[d.CallID]; !exists {
				order = append(order, d.CallID)
			}
			open[d.CallID] = openCall{data: d, seq: ev.Seq}
		case ToolResult:
			var d ToolResultData
			if err := decodeData(ev, &d); err != nil {
				continue
			}
			delete(open, d.CallID)
		}
	}

	var missing []MissingToolResult
	for _, id := range order {
		if c, ok := open[id]; ok {
			missing = append(missing, MissingToolResult{Call: c.data, Seq: c.seq})
		}
	}
	return missing
}

// Repair returns a copy of events with a synthetic error result appended for
// every unanswered tool call. It is a crash-recovery fallback: the normal path
// writes the result before the step ends, so Repair should only be used when
// resuming a log that was cut short.
func Repair(events []Event) []Event {
	out := cloneEvents(events)
	missing := MissingToolResults(out)
	if len(missing) == 0 {
		return out
	}

	now := time.Now().UnixMilli()
	next := int64(len(out))
	for _, m := range missing {
		raw, _ := json.Marshal(ToolResultData{
			CallID:  m.Call.CallID,
			Name:    m.Call.Name,
			Content: "tool result missing: the call was interrupted before a result was recorded",
			IsError: true,
		})
		out = append(out, Event{
			Seq:       next,
			Time:      now,
			Type:      ToolResult,
			Data:      raw,
			SurfaceOp: &SurfaceOp{Op: SurfaceAppend},
		})
		next++
	}
	return out
}
