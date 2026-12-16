package sessionlog

import (
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

// Log is an in-memory, append-only event log. It is safe for concurrent use;
// sequence assignment and append happen under one lock so Seq stays dense.
type Log struct {
	mu     sync.Mutex
	events []Event
}

// NewLog returns an empty log.
func NewLog() *Log {
	return &Log{}
}

// NewLogFrom rebuilds a log from existing events, validating the invariants.
func NewLogFrom(events []Event) (*Log, error) {
	if err := validate(events); err != nil {
		return nil, err
	}
	l := &Log{events: make([]Event, len(events))}
	copy(l.events, events)
	return l, nil
}

// Append encodes data and appends a new event. Surface event types get an
// append operation; everything else gets none.
func (l *Log) Append(t EventType, data any) (Event, error) {
	if t.IsSurface() {
		return l.AppendWithSurface(t, data, &SurfaceOp{Op: SurfaceAppend}, nil)
	}
	return l.AppendWithSurface(t, data, nil, nil)
}

// AppendWithSurface appends an event with an explicit surface operation.
// It returns the stored event, including its assigned Seq and Time.
func (l *Log) AppendWithSurface(t EventType, data any, op *SurfaceOp, sources []int64) (Event, error) {
	if t == "" {
		return Event{}, fmt.Errorf("sessionlog: empty event type")
	}
	if op != nil {
		if op.Op != SurfaceAppend && op.Op != SurfaceReplace {
			return Event{}, fmt.Errorf("sessionlog: invalid surface op %q", op.Op)
		}
		if op.Op == SurfaceReplace && op.StartSeq > op.EndSeq {
			return Event{}, fmt.Errorf("sessionlog: replace range %d..%d is inverted", op.StartSeq, op.EndSeq)
		}
	}

	raw, err := encode(data)
	if err != nil {
		return Event{}, err
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	ev := Event{
		Seq:             int64(len(l.events)),
		Time:            time.Now().UnixMilli(),
		Type:            t,
		Data:            raw,
		SurfaceOp:       op,
		SourceEventSeqs: append([]int64(nil), sources...),
	}
	l.events = append(l.events, ev)
	return ev, nil
}

// Events returns a copy of the log. The Data and SurfaceOp pointers are
// deep-copied so callers cannot mutate stored events.
func (l *Log) Events() []Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	return cloneEvents(l.events)
}

// Len returns the number of events.
func (l *Log) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.events)
}

// LastSeq returns the seq of the last event, or -1 when empty.
func (l *Log) LastSeq() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return int64(len(l.events)) - 1
}

// TurnCount returns how many turns have started, which is the number of the
// next turn.
func (l *Log) TurnCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, ev := range l.events {
		if ev.Type == TurnStart {
			n++
		}
	}
	return n
}

func encode(data any) (json.RawMessage, error) {
	if data == nil {
		return nil, nil
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("sessionlog: encode payload: %w", err)
	}
	return raw, nil
}

func cloneEvents(in []Event) []Event {
	out := make([]Event, len(in))
	for i, ev := range in {
		out[i] = ev
		if ev.Data != nil {
			out[i].Data = append([]byte(nil), ev.Data...)
		}
		if ev.SurfaceOp != nil {
			op := *ev.SurfaceOp
			out[i].SurfaceOp = &op
		}
		out[i].SourceEventSeqs = append([]int64(nil), ev.SourceEventSeqs...)
	}
	return out
}

func validate(events []Event) error {
	for i, ev := range events {
		if ev.Seq != int64(i) {
			return fmt.Errorf("sessionlog: event %d has seq %d, want %d", i, ev.Seq, i)
		}
		if ev.Time <= 0 {
			return fmt.Errorf("sessionlog: event %d has invalid time %d", i, ev.Time)
		}
		if ev.Type == "" {
			return fmt.Errorf("sessionlog: event %d has empty type", i)
		}
	}
	return nil
}
