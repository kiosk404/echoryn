package agents

import (
	"context"

	sesscontract "github.com/kiosk404/echoryn/internal/hivemind/kernel/contracts/sessions"
	"github.com/kiosk404/echoryn/internal/hivemind/service/agents/domain/entity"
	"github.com/kiosk404/echoryn/internal/hivemind/service/agents/domain/repo"
)

// SessionReader adapts repo.SessionRepository to the domain-free sessions.Reader
// contract, exposing a compact SessionSummary view.
type SessionReader struct {
	repo repo.SessionRepository
}

var _ sesscontract.Reader = (*SessionReader)(nil)

// NewSessionReader wraps a session repository as a sessions.Reader.
func NewSessionReader(r repo.SessionRepository) *SessionReader {
	return &SessionReader{repo: r}
}

func (s *SessionReader) Get(ctx context.Context, id string) (sesscontract.SessionSummary, error) {
	sess, err := s.repo.Get(ctx, id)
	if err != nil {
		return sesscontract.SessionSummary{}, err
	}
	return toSessionSummary(sess), nil
}

func (s *SessionReader) ListByAgent(ctx context.Context, agentID string) ([]sesscontract.SessionSummary, error) {
	list, err := s.repo.ListByAgent(ctx, agentID)
	if err != nil {
		return nil, err
	}
	out := make([]sesscontract.SessionSummary, len(list))
	for i, sess := range list {
		out[i] = toSessionSummary(sess)
	}
	return out, nil
}

func toSessionSummary(sess *entity.Session) sesscontract.SessionSummary {
	return sesscontract.SessionSummary{
		ID:              sess.ID,
		AgentID:         sess.AgentID,
		ParentSessionID: sess.ParentSessionID,
		MessageCount:    len(sess.Messages),
		CompactionCount: sess.CompactionCount,
		CreatedAt:       sess.CreatedAt,
		UpdatedAt:       sess.UpdatedAt,
	}
}
