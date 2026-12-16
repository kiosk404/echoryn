package plugin

import (
	"context"

	"github.com/cloudwego/eino/adk"
	"github.com/kiosk404/echoryn/pkg/logger"
)

// ADKMiddlewareProvider is an optional interface for plugins that contribute
// Eino ADK agent middlewares (e.g. the skills plugin, backed by
// adk/middlewares/skill).
//
// Middlewares are applied by the ADK agent on every ChatModel/tool round of a
// turn, so plugins no longer need to hand-wire prompt sections or tools for
// capabilities that ADK can express natively.
type ADKMiddlewareProvider interface {
	Plugin

	// AgentMiddlewares returns the ADK middlewares this plugin contributes.
	// Returning nil is valid (plugin disabled or no skills available).
	AgentMiddlewares(ctx context.Context) ([]adk.ChatModelAgentMiddleware, error)
}

// ADKMiddlewares collects middlewares from all registered plugins that
// implement ADKMiddlewareProvider. Failures are logged and skipped so that one
// broken plugin cannot prevent an agent turn from running.
func (f *Framework) ADKMiddlewares(ctx context.Context) []adk.ChatModelAgentMiddleware {
	if f == nil || f.registry == nil {
		return nil
	}

	var out []adk.ChatModelAgentMiddleware
	for _, name := range f.registry.PluginNames() {
		p, ok := f.registry.GetPlugin(name)
		if !ok || p == nil {
			continue
		}
		mp, ok := p.(ADKMiddlewareProvider)
		if !ok {
			continue
		}
		mws, err := mp.AgentMiddlewares(ctx)
		if err != nil {
			logger.Warn("[Plugin] plugin %q failed to contribute ADK middlewares: %v", name, err)
			continue
		}
		out = append(out, mws...)
	}
	return out
}
