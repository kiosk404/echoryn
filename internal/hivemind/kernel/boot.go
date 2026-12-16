package kernel

import (
	"context"
	"errors"
	"fmt"
)

// App owns the running plugin tree produced by Boot. It records init/start order
// so Shutdown (and rollback on failure) can stop plugins in reverse.
type App struct {
	ctx     Context
	order   []string
	started []string
	plugins map[string]Plugin
}

// Context returns the root kernel context shared by all plugins.
func (a *App) Context() Context { return a.ctx }

// Plugins returns a copy of the id → plugin map.
func (a *App) Plugins() map[string]Plugin {
	out := make(map[string]Plugin, len(a.plugins))
	for id, p := range a.plugins {
		out[id] = p
	}
	return out
}

// Order returns the resolved init order of plugin IDs.
func (a *App) Order() []string {
	out := make([]string, len(a.order))
	copy(out, a.order)
	return out
}

// Boot resolves the manifest and brings up every plugin.
//
// Phase 1 runs factory + Init for each entry in dependency order. Phase 2 runs
// Start for each plugin that implements Lifecycle. Any failure rolls back the
// plugins that already started (reverse order) and closes the root scope, so a
// half-initialized tree never survives.
func Boot(ctx context.Context, m Manifest, factories map[string]Factory) (*App, error) {
	entries, err := m.Resolve()
	if err != nil {
		return nil, err
	}

	root := NewContext()
	app := &App{
		ctx:     root,
		order:   make([]string, 0, len(entries)),
		plugins: make(map[string]Plugin, len(entries)),
	}

	// Phase 1: construct and Init.
	for _, e := range entries {
		factory, ok := factories[e.Name]
		if !ok {
			return nil, errors.Join(ErrUnknownPlugin(e.Name), app.rollback(ctx))
		}
		p, err := factory(root, e.Config)
		if err != nil {
			return nil, errors.Join(fmt.Errorf("plugin %q factory: %w", e.ID, err), app.rollback(ctx))
		}
		if init, ok := p.(Initializer); ok {
			if err := init.Init(root); err != nil {
				return nil, errors.Join(fmt.Errorf("plugin %q init: %w", e.ID, err), app.rollback(ctx))
			}
		}
		app.plugins[e.ID] = p
		app.order = append(app.order, e.ID)
	}

	// Phase 2: Start.
	for _, id := range app.order {
		lc, ok := app.plugins[id].(Lifecycle)
		if !ok {
			continue
		}
		if err := lc.Start(ctx); err != nil {
			return nil, errors.Join(fmt.Errorf("plugin %q start: %w", id, err), app.rollback(ctx))
		}
		app.started = append(app.started, id)
	}

	return app, nil
}

// Shutdown stops started plugins in reverse order, then closes the root scope.
// It continues past individual Stop errors, returning the first.
func (a *App) Shutdown(ctx context.Context) error {
	var firstErr error
	for i := len(a.started) - 1; i >= 0; i-- {
		lc, ok := a.plugins[a.started[i]].(Lifecycle)
		if !ok {
			continue
		}
		if err := lc.Stop(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if err := a.ctx.Close(); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

// rollback stops the plugins that already started (reverse order) and closes the
// root scope. It is used on the failure paths of Boot.
func (a *App) rollback(ctx context.Context) error {
	var firstErr error
	for i := len(a.started) - 1; i >= 0; i-- {
		lc, ok := a.plugins[a.started[i]].(Lifecycle)
		if !ok {
			continue
		}
		if err := lc.Stop(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if err := a.ctx.Close(); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}
