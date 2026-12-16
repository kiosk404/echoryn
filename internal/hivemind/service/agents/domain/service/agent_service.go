package service

import (
	"context"

	loopcontract "github.com/kiosk404/echoryn/internal/hivemind/kernel/contracts/loop"
	"github.com/kiosk404/echoryn/internal/hivemind/service/agents/domain/entity"
)

// AgentService is the application-level service interface for agent management and execution.
//
// It provides:
// - Agent CRUD and management
// - Agent Session management
// - Run execution (delegates to AgentRunner)
type AgentService interface {
	// --- Agent CRUD ---

	CreateAgent(ctx context.Context, agent *entity.Agent) error
	GetAgent(ctx context.Context, id string) (*entity.Agent, error)
	ListAgents(ctx context.Context) ([]*entity.Agent, error)
	UpdateAgent(ctx context.Context, agent *entity.Agent) error
	DeleteAgent(ctx context.Context, id string) error

	// --- Session Management ---

	GetSession(ctx context.Context, id string) (*entity.Session, error)
	ListSessionsByAgent(ctx context.Context, agentID string) ([]*entity.Session, error)
	DeleteSession(ctx context.Context, id string) error

	// --- Run Execution ---

	// Run starts an agent execution and returns a streaming event reader.
	// The stream carries domain-free loop DTO events, so callers (HTTP/SSE,
	// IM gateway) depend on the loop contract instead of the concrete runner.
	Run(ctx context.Context, req loopcontract.RunRequest) (loopcontract.Stream, error)

	// GetRun retrieves the details of a previously started run.
	GetRun(ctx context.Context, id string) (*entity.Run, error)

	// ListRunsBySession returns all runs for a session.
	ListRunsBySession(ctx context.Context, sessionID string) ([]*entity.Run, error)

	// AbortRun cancels a running execution by run ID.
	// Delegates to AgentRunner.Abort(), which triggers the AbortController
	// and transitions the run state to Cancelled.
	AbortRun(ctx context.Context, runID string) error

	// LastRunID returns the most recent run ID for a session.
	// This is a convenience for HTTP handlers that need to expose run IDs to clients.
	LastRunID(sessionID string) string
}
