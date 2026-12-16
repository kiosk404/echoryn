// Package sessions is the DTO-abstracted read contract for agent sessions.
//
// It exposes a stable SessionSummary view (no entity.Session, no nested
// Message/ToolCall types) so read-only consumers — session listings, dashboards,
// team tooling — depend on a small, domain-free shape. A full read/write DTO
// mirror of entity.Session is intentionally out of scope: the HTTP layer
// serializes entity.Session directly and would cascade.
package sessions

import (
	"context"
	"time"

	"github.com/kiosk404/echoryn/internal/hivemind/kernel"
)

// ServiceName is the kernel service under which a Reader is registered.
const ServiceName = "session.reader"

// SessionSummary is a compact, domain-free view of a session.
type SessionSummary struct {
	ID              string
	AgentID         string
	ParentSessionID string
	MessageCount    int
	CompactionCount int
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// Reader is the read-only session surface consumers depend on.
type Reader interface {
	Get(ctx context.Context, id string) (SessionSummary, error)
	ListByAgent(ctx context.Context, agentID string) ([]SessionSummary, error)
}

// From resolves the session Reader from the kernel context.
func From(ctx kernel.Context) (Reader, bool) {
	v, ok := ctx.Service(ServiceName)
	if !ok {
		return nil, false
	}
	r, ok := v.(Reader)
	return r, ok
}
