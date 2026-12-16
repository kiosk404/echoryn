package sessionlog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/kiosk404/echoryn/internal/hivemind/runtime/llmstream"
)

func writeFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o644)
}

func mustAppend(t *testing.T, l *Log, typ EventType, data any) Event {
	t.Helper()
	ev, err := l.Append(typ, data)
	if err != nil {
		t.Fatalf("Append(%s): %v", typ, err)
	}
	return ev
}

func TestLogAssignsDenseSeqAndTime(t *testing.T) {
	l := NewLog()
	turn := mustAppend(t, l, TurnStart, TurnRef{Turn: 1})
	user := mustAppend(t, l, UserMessage, MessageData{Message: llmstream.Text(llmstream.RoleUser, "hi")})

	if turn.Seq != 0 || user.Seq != 1 {
		t.Fatalf("seq = %d,%d", turn.Seq, user.Seq)
	}
	if turn.Time <= 0 || user.Time <= 0 {
		t.Fatalf("time not set: %d,%d", turn.Time, user.Time)
	}
	if turn.SurfaceOp != nil {
		t.Errorf("turn/start got surface op %+v", turn.SurfaceOp)
	}
	if user.SurfaceOp == nil || user.SurfaceOp.Op != SurfaceAppend {
		t.Errorf("user/message surface op = %+v", user.SurfaceOp)
	}
	if got := l.Len(); got != 2 {
		t.Errorf("Len = %d", got)
	}
	if got := l.LastSeq(); got != 1 {
		t.Errorf("LastSeq = %d", got)
	}
	if got := l.TurnCount(); got != 1 {
		t.Errorf("TurnCount = %d", got)
	}
}

func TestEventsReturnsDeepCopy(t *testing.T) {
	l := NewLog()
	mustAppend(t, l, UserMessage, MessageData{Message: llmstream.Text(llmstream.RoleUser, "hi")})

	events := l.Events()
	events[0].Data[0] = '['
	if events[0].SurfaceOp != nil {
		events[0].SurfaceOp.Op = "tampered"
	}

	again := l.Events()
	if string(again[0].Data) == "" || again[0].Data[0] == '[' {
		t.Errorf("stored data mutated: %s", again[0].Data)
	}
	if again[0].SurfaceOp == nil || again[0].SurfaceOp.Op != SurfaceAppend {
		t.Errorf("stored surface op mutated: %+v", again[0].SurfaceOp)
	}
}

func TestDeriveMessages(t *testing.T) {
	l := NewLog()
	mustAppend(t, l, SystemMessage, MessageData{Message: llmstream.Text(llmstream.RoleSystem, "sys")})
	mustAppend(t, l, UserMessage, MessageData{Message: llmstream.Text(llmstream.RoleUser, "hello")})
	mustAppend(t, l, TurnStart, TurnRef{Turn: 1})
	mustAppend(t, l, AssistantMessage, AssistantData{Message: llmstream.Message{
		Role:   llmstream.RoleAssistant,
		Blocks: []llmstream.Block{{Type: llmstream.BlockToolCall, ToolCall: &llmstream.ToolCall{ID: "c1", Name: "read", Args: json.RawMessage(`{}`)}}},
	}})
	mustAppend(t, l, ToolCall, ToolCallData{CallID: "c1", Name: "read"})
	mustAppend(t, l, ToolResult, ToolResultData{CallID: "c1", Name: "read", Content: "data"})
	mustAppend(t, l, TurnEnd, TurnEndData{Turn: 1, Reason: ReasonCompleted})

	msgs, err := DeriveMessages(l.Events())
	if err != nil {
		t.Fatalf("DeriveMessages: %v", err)
	}
	if len(msgs) != 4 {
		t.Fatalf("messages = %d: %+v", len(msgs), msgs)
	}
	wantRoles := []llmstream.Role{llmstream.RoleSystem, llmstream.RoleUser, llmstream.RoleAssistant, llmstream.RoleTool}
	for i, want := range wantRoles {
		if msgs[i].Role != want {
			t.Errorf("msg[%d].Role = %q, want %q", i, msgs[i].Role, want)
		}
	}
	if !reflect.DeepEqual(msgs[2].ToolCalls(), []llmstream.ToolCall{{ID: "c1", Name: "read", Args: json.RawMessage(`{}`)}}) {
		t.Errorf("tool calls = %+v", msgs[2].ToolCalls())
	}
}

func TestDeriveReplace(t *testing.T) {
	l := NewLog()
	mustAppend(t, l, UserMessage, MessageData{Message: llmstream.Text(llmstream.RoleUser, "one")})
	mustAppend(t, l, AssistantMessage, AssistantData{Message: llmstream.Text(llmstream.RoleAssistant, "two")})
	mustAppend(t, l, AssistantMessage, AssistantData{Message: llmstream.Text(llmstream.RoleAssistant, "three")})

	if _, err := l.AppendWithSurface(
		UserMessage,
		MessageData{Message: llmstream.Text(llmstream.RoleUser, "summary")},
		&SurfaceOp{Op: SurfaceReplace, StartSeq: 1, EndSeq: 2},
		[]int64{1, 2},
	); err != nil {
		t.Fatalf("AppendWithSurface: %v", err)
	}

	msgs, err := DeriveMessages(l.Events())
	if err != nil {
		t.Fatalf("DeriveMessages: %v", err)
	}
	if len(msgs) != 2 {
		t.Fatalf("messages = %d: %+v", len(msgs), msgs)
	}
	if msgs[0].Text() != "one" || msgs[1].Text() != "summary" {
		t.Errorf("derived = %q, %q", msgs[0].Text(), msgs[1].Text())
	}
}

func TestDeriveSkipsAttempt(t *testing.T) {
	l := NewLog()
	mustAppend(t, l, UserMessage, MessageData{Message: llmstream.Text(llmstream.RoleUser, "hi")})
	mustAppend(t, l, AssistantAttempt, AttemptData{Failure: "rate limited"})

	msgs, err := DeriveMessages(l.Events())
	if err != nil {
		t.Fatalf("DeriveMessages: %v", err)
	}
	if len(msgs) != 1 {
		t.Fatalf("messages = %d", len(msgs))
	}
}

func TestDeriveIsDeterministic(t *testing.T) {
	l := NewLog()
	mustAppend(t, l, UserMessage, MessageData{Message: llmstream.Text(llmstream.RoleUser, "hi")})
	mustAppend(t, l, AssistantMessage, AssistantData{Message: llmstream.Text(llmstream.RoleAssistant, "yo")})

	events := l.Events()
	a, err := DeriveMessages(events)
	if err != nil {
		t.Fatal(err)
	}
	b, err := DeriveMessages(events)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Errorf("derivation is not deterministic")
	}
}

func TestStoreRoundTrip(t *testing.T) {
	l := NewLog()
	mustAppend(t, l, TurnStart, TurnRef{Turn: 1})
	mustAppend(t, l, UserMessage, MessageData{Message: llmstream.Text(llmstream.RoleUser, "hi")})
	mustAppend(t, l, TurnEnd, TurnEndData{Turn: 1, Reason: ReasonCompleted})

	path := filepath.Join(t.TempDir(), "session.jsonl")
	store := NewStore(path)
	if err := store.Save(l.Events()); err != nil {
		t.Fatalf("Save: %v", err)
	}

	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(loaded) != 3 {
		t.Fatalf("loaded %d events", len(loaded))
	}
	if loaded[1].Type != UserMessage || string(loaded[1].Data) != string(l.Events()[1].Data) {
		t.Errorf("round trip mismatch: %+v", loaded[1])
	}

	// Append goes to the same file and keeps the log loadable.
	ev := Event{Seq: 3, Time: loaded[2].Time, Type: StepStart, Data: json.RawMessage(`{"turn":1,"step":1}`)}
	if err := store.Append(ev); err != nil {
		t.Fatalf("Append: %v", err)
	}
	loaded, err = store.Load()
	if err != nil {
		t.Fatalf("Load after append: %v", err)
	}
	if len(loaded) != 4 || loaded[3].Seq != 3 {
		t.Errorf("after append: %+v", loaded)
	}
}

func TestStoreRejectsBadVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.jsonl")
	if err := writeFile(path, "{\"version\":99}\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := NewStore(path).Load(); err == nil {
		t.Error("Load accepted future format version")
	}
}

func TestFork(t *testing.T) {
	l := NewLog()
	mustAppend(t, l, UserMessage, MessageData{Message: llmstream.Text(llmstream.RoleUser, "a")})
	mustAppend(t, l, UserMessage, MessageData{Message: llmstream.Text(llmstream.RoleUser, "b")})

	forked, err := Fork(l.Events(), 0)
	if err != nil {
		t.Fatalf("Fork: %v", err)
	}
	if len(forked) != 1 || forked[0].Seq != 0 {
		t.Fatalf("forked = %+v", forked)
	}
	if _, err := Fork(l.Events(), 5); err == nil {
		t.Error("Fork out of range accepted")
	}
	if _, err := Fork(l.Events(), -1); err == nil {
		t.Error("Fork negative accepted")
	}
}

func TestRepairBackfillsMissingResult(t *testing.T) {
	l := NewLog()
	mustAppend(t, l, UserMessage, MessageData{Message: llmstream.Text(llmstream.RoleUser, "hi")})
	mustAppend(t, l, ToolCall, ToolCallData{CallID: "c1", Name: "bash"})
	mustAppend(t, l, TurnEnd, TurnEndData{Turn: 1, Reason: ReasonAborted})

	events := l.Events()
	missing := MissingToolResults(events)
	if len(missing) != 1 || missing[0].Call.CallID != "c1" {
		t.Fatalf("missing = %+v", missing)
	}

	repaired := Repair(events)
	if len(repaired) != len(events)+1 {
		t.Fatalf("repaired len = %d", len(repaired))
	}
	last := repaired[len(repaired)-1]
	if last.Type != ToolResult || last.Seq != int64(len(events)) {
		t.Errorf("repair event = %+v", last)
	}
	var d ToolResultData
	if err := json.Unmarshal(last.Data, &d); err != nil {
		t.Fatal(err)
	}
	if !d.IsError || d.CallID != "c1" {
		t.Errorf("repair payload = %+v", d)
	}
	if got := MissingToolResults(repaired); len(got) != 0 {
		t.Errorf("still missing after repair: %+v", got)
	}

	msgs, err := DeriveMessages(repaired)
	if err != nil {
		t.Fatalf("DeriveMessages: %v", err)
	}
	if len(msgs) != 2 || !msgs[1].IsError {
		t.Errorf("derived = %+v", msgs)
	}
}

func TestNewLogFromRejectsGap(t *testing.T) {
	_, err := NewLogFrom([]Event{
		{Seq: 0, Time: 1, Type: TurnStart},
		{Seq: 2, Time: 1, Type: TurnEnd},
	})
	if err == nil {
		t.Error("NewLogFrom accepted a seq gap")
	}
}

func TestAppendRejectsInvalidSurfaceOp(t *testing.T) {
	l := NewLog()
	if _, err := l.AppendWithSurface(UserMessage, MessageData{}, &SurfaceOp{Op: "merge"}, nil); err == nil {
		t.Error("invalid op accepted")
	}
	if _, err := l.AppendWithSurface(UserMessage, MessageData{}, &SurfaceOp{Op: SurfaceReplace, StartSeq: 5, EndSeq: 1}, nil); err == nil {
		t.Error("inverted replace range accepted")
	}
}

func TestCloneIsDeepCopy(t *testing.T) {
	l := NewLog()
	mustAppend(t, l, UserMessage, MessageData{Message: llmstream.Text(llmstream.RoleUser, "hi")})

	c := Clone(l.Events())
	c[0].Data[0] = '['
	if l.Events()[0].Data[0] == '[' {
		t.Error("Clone shares Data with the source")
	}

	store := NewStore(filepath.Join(t.TempDir(), "x.jsonl"))
	if store.Path() == "" {
		t.Error("Path is empty")
	}
}

func TestNewLogFromValid(t *testing.T) {
	l := NewLog()
	mustAppend(t, l, TurnStart, TurnRef{Turn: 1})

	rebuilt, err := NewLogFrom(l.Events())
	if err != nil {
		t.Fatalf("NewLogFrom: %v", err)
	}
	ev, err := rebuilt.Append(TurnEnd, TurnEndData{Turn: 1, Reason: ReasonCompleted})
	if err != nil {
		t.Fatalf("Append: %v", err)
	}
	if ev.Seq != 1 {
		t.Errorf("seq = %d", ev.Seq)
	}
}

func TestValidateRejectsEmptyType(t *testing.T) {
	if _, err := NewLogFrom([]Event{{Seq: 0, Time: 1}}); err == nil {
		t.Error("empty type accepted")
	}
}

func TestDeriveRejectsBadPayload(t *testing.T) {
	now := time.Now().UnixMilli()
	if _, err := DeriveMessages([]Event{{Seq: 0, Time: now, Type: UserMessage, Data: []byte(`not-json`)}}); err == nil {
		t.Error("invalid payload decoded")
	}
	if _, err := DeriveMessages([]Event{{Seq: 0, Time: now, Type: AssistantMessage}}); err == nil {
		t.Error("missing payload decoded")
	}
}

func TestAppendRejectsUnencodablePayload(t *testing.T) {
	if _, err := NewLog().Append(UserMessage, make(chan int)); err == nil {
		t.Error("unencodable payload accepted")
	}
}

func TestStoreAppendCreatesNestedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "dir", "s.jsonl")
	store := NewStore(path)
	if err := store.Append(Event{Seq: 0, Time: 1, Type: TurnStart}); err != nil {
		t.Fatalf("Append: %v", err)
	}
	events, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(events) != 1 || events[0].Type != TurnStart {
		t.Errorf("events = %+v", events)
	}
}

func TestStoreSaveRejectsGap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	err := NewStore(path).Save([]Event{
		{Seq: 0, Time: 1, Type: TurnStart},
		{Seq: 2, Time: 1, Type: TurnEnd},
	})
	if err == nil {
		t.Error("Save accepted a seq gap")
	}
}

func TestStoreLoadMissingFile(t *testing.T) {
	if _, err := NewStore(filepath.Join(t.TempDir(), "absent.jsonl")).Load(); err == nil {
		t.Error("Load of a missing file succeeded")
	}
}
