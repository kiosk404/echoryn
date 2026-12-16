package agents

import (
	"testing"
	"time"

	"github.com/kiosk404/echoryn/internal/hivemind/service/agents/domain/entity"
)

func TestToSessionSummary(t *testing.T) {
	now := time.Now()
	sess := &entity.Session{
		ID:              "s1",
		AgentID:         "main",
		ParentSessionID: "p0",
		Messages:        []*entity.Message{{Role: entity.RoleUser}, {Role: entity.RoleAssistant}},
		CompactionCount: 3,
		CreatedAt:       now,
		UpdatedAt:       now.Add(time.Minute),
	}

	got := toSessionSummary(sess)
	if got.ID != "s1" || got.AgentID != "main" || got.ParentSessionID != "p0" {
		t.Fatalf("identity fields wrong: %+v", got)
	}
	if got.MessageCount != 2 {
		t.Fatalf("MessageCount = %d, want 2", got.MessageCount)
	}
	if got.CompactionCount != 3 {
		t.Fatalf("CompactionCount = %d, want 3", got.CompactionCount)
	}
	if !got.CreatedAt.Equal(now) || !got.UpdatedAt.After(now) {
		t.Fatalf("timestamps wrong: %+v", got)
	}
}

func TestToSessionSummaryEmpty(t *testing.T) {
	got := toSessionSummary(&entity.Session{ID: "s2"})
	if got.MessageCount != 0 || got.ID != "s2" {
		t.Fatalf("unexpected summary for empty session: %+v", got)
	}
}
