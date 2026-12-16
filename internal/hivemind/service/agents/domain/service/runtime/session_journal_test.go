package runtime

import (
	"errors"
	"strings"
	"testing"

	"github.com/kiosk404/echoryn/internal/hivemind/runtime/sessionlog"
	"github.com/kiosk404/echoryn/internal/hivemind/service/agents/domain/entity"
)

func TestSessionJournalReconcilesAndReloads(t *testing.T) {
	dir := t.TempDir()
	seed := []*entity.Message{
		entity.NewUserMessage("old question"),
		entity.NewAssistantMessage("old answer"),
	}

	j := openSessionJournal(dir, "session/1", seed)
	if j == nil {
		t.Fatal("journal is nil")
	}

	j.beginTurn("new question", false)
	assistant := &entity.Message{
		Role:      entity.RoleAssistant,
		ToolCalls: []*entity.ToolCall{{ID: "c1", Name: "echo", Arguments: `{"x":1}`}},
	}
	tool := entity.NewToolMessage("c1", "echo", "ok")
	j.recordMessages([]*entity.Message{assistant, tool})
	j.recordAssistant("done", "model-1", &entity.TokenUsage{PromptTokens: 1, CompletionTokens: 2, TotalTokens: 3})
	j.endTurn(sessionlog.ReasonCompleted)

	want := make([]*entity.Message, 0, len(seed)+4)
	want = append(want, seed...)
	want = append(want, entity.NewUserMessage("new question"), assistant, tool, entity.NewAssistantMessage("done"))

	if err := j.reconcile(want); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	// The assistant tool call must be logged as a tool/call event and paired
	// with the tool result, so the log can enforce call/result invariants.
	var sawCall bool
	for _, ev := range j.log.Events() {
		if ev.Type == sessionlog.ToolCall {
			sawCall = true
		}
	}
	if !sawCall {
		t.Error("assistant tool call was not logged as tool/call")
	}
	if missing := sessionlog.MissingToolResults(j.log.Events()); len(missing) != 0 {
		t.Errorf("unpaired tool calls: %+v", missing)
	}

	j.persist()

	reloaded := openSessionJournal(dir, "session/1", nil)
	if reloaded == nil {
		t.Fatal("reloaded journal is nil")
	}
	if err := reloaded.reconcile(want); err != nil {
		t.Fatalf("reloaded reconcile: %v", err)
	}
	if got := reloaded.turn; got != 1 {
		t.Errorf("turn after reload = %d, want 1", got)
	}
}

func TestSessionJournalTriggerSkipsInput(t *testing.T) {
	j := openSessionJournal(t.TempDir(), "trigger-session", nil)
	j.beginTurn("[subagent-announce-trigger]", true)
	j.recordAssistant("ok", "", nil)
	j.endTurn(sessionlog.ReasonCompleted)

	if err := j.reconcile([]*entity.Message{entity.NewAssistantMessage("ok")}); err != nil {
		t.Fatalf("trigger reconcile: %v", err)
	}
}

func TestSessionJournalDetectsDivergence(t *testing.T) {
	j := openSessionJournal(t.TempDir(), "mismatch", nil)
	j.beginTurn("hi", false)
	j.recordAssistant("ok", "", nil)
	j.endTurn(sessionlog.ReasonCompleted)

	if err := j.reconcile([]*entity.Message{entity.NewUserMessage("hi")}); err == nil {
		t.Error("missing assistant message was not detected")
	}

	if err := j.reconcile([]*entity.Message{
		entity.NewUserMessage("hi"),
		entity.NewAssistantMessage("different"),
	}); err == nil {
		t.Error("text divergence was not detected")
	}

	if err := j.reconcile([]*entity.Message{
		entity.NewUserMessage("hi"),
		entity.NewAssistantMessage("ok"),
	}); err != nil {
		t.Errorf("matching history rejected: %v", err)
	}
}

func TestSessionJournalDetectsToolCallDivergence(t *testing.T) {
	j := openSessionJournal(t.TempDir(), "tools", nil)
	j.beginTurn("hi", false)
	j.recordMessages([]*entity.Message{{
		Role:      entity.RoleAssistant,
		ToolCalls: []*entity.ToolCall{{ID: "c1", Name: "echo"}},
	}})
	j.endTurn(sessionlog.ReasonCompleted)

	err := j.reconcile([]*entity.Message{
		entity.NewUserMessage("hi"),
		{Role: entity.RoleAssistant, ToolCalls: []*entity.ToolCall{{ID: "c2", Name: "echo"}}},
	})
	if err == nil {
		t.Error("tool call divergence was not detected")
	}
}

func TestSessionJournalRecordsFailureAsAttempt(t *testing.T) {
	j := openSessionJournal(t.TempDir(), "fail", nil)
	j.beginTurn("hi", false)
	j.recordAttempt(errors.New("provider down"))
	j.endTurn(sessionlog.ReasonError)

	// The attempt is logged but must not enter derived history.
	if err := j.reconcile([]*entity.Message{entity.NewUserMessage("hi")}); err != nil {
		t.Fatalf("failure reconcile: %v", err)
	}
}

func TestSessionJournalNilIsNoop(t *testing.T) {
	var j *sessionJournal
	j.beginTurn("hi", false)
	j.recordMessages([]*entity.Message{entity.NewUserMessage("hi")})
	j.recordAssistant("ok", "", nil)
	j.recordAttempt(errors.New("x"))
	j.endTurn(sessionlog.ReasonCompleted)
	j.persist()
	if err := j.reconcile(nil); err != nil {
		t.Errorf("nil journal reconcile: %v", err)
	}
}

func TestSafeSessionFileName(t *testing.T) {
	got := safeSessionFileName("../../etc/passwd:1")
	if strings.ContainsAny(got, "/\\:") {
		t.Errorf("unsafe file name %q", got)
	}
	if got == "" {
		t.Error("empty file name")
	}
}
