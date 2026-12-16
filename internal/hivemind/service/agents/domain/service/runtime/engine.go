package runtime

import "context"

// turnEngine abstracts how a turn is executed. The ADK engine is the default and
// production path; the agentloop engine is the event-sourced preview path.
type turnEngine interface {
	Execute(ctx context.Context, req *TurnRequest, abort *AbortController) (*TurnResult, error)
}

// adkEngine keeps the existing Eino ADK execution path behind the engine seam.
type adkEngine struct {
	exec *TurnExecutor
}

func (e *adkEngine) Execute(ctx context.Context, req *TurnRequest, abort *AbortController) (*TurnResult, error) {
	return e.exec.Execute(ctx, req, abort)
}
