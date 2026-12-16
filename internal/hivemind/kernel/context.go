package kernel

import "context"

// Logger is the minimal logging surface the kernel needs. It is injected so the
// kernel package stays free of any third-party logging dependency.
type Logger interface {
	Debugf(format string, args ...any)
	Infof(format string, args ...any)
	Warnf(format string, args ...any)
	Errorf(format string, args ...any)
}

// nopLogger discards everything. It is the default when no logger is injected.
type nopLogger struct{}

func (nopLogger) Debugf(string, ...any) {}
func (nopLogger) Infof(string, ...any)  {}
func (nopLogger) Warnf(string, ...any)  {}
func (nopLogger) Errorf(string, ...any) {}

// Context is the unified kernel context. It is the single dependency a plugin
// receives during Init: services are looked up by name, events flow through the
// bus, and every registration is tracked by a Scope so it can be rolled back.
type Context interface {
	// Services
	Service(name string) (any, bool)
	Provide(name string, impl any) (Disposer, error)

	// Events
	On(name string, h Handler) Disposer
	OnWaterfall(name string, h WaterfallHandler) Disposer
	Emit(ctx context.Context, name string, data any)
	Serial(ctx context.Context, name string, data any) error
	Waterfall(ctx context.Context, name string, data any, next func() (any, error)) (any, error)

	// Scopes
	Scope() *Scope
	Child(key string) Context

	// Lifecycle
	Close() error
}

// contextImpl is the concrete Context. A child context shares the service
// registry and event bus with its parent but owns a nested Scope, so closing the
// child tears down only the registrations made through it.
type contextImpl struct {
	services *ServiceRegistry
	bus      *eventBus
	scope    *Scope
}

var _ Context = (*contextImpl)(nil)

// NewContext creates the root kernel context. An optional logger may be supplied;
// when omitted, logging is discarded.
func NewContext(loggers ...Logger) Context {
	var logger Logger = nopLogger{}
	if len(loggers) > 0 && loggers[0] != nil {
		logger = loggers[0]
	}

	return &contextImpl{
		services: newServiceRegistry(),
		bus:      newEventBus(logger),
		scope:    newScope("root", nil),
	}
}

func (c *contextImpl) Service(name string) (any, bool) {
	return c.services.Service(name)
}

func (c *contextImpl) Provide(name string, impl any) (Disposer, error) {
	d, err := c.services.Provide(name, impl)
	if err != nil {
		return nil, err
	}
	c.scope.Add(d)
	return d, nil
}

func (c *contextImpl) On(name string, h Handler) Disposer {
	d := c.bus.On(name, h)
	c.scope.Add(d)
	return d
}

func (c *contextImpl) OnWaterfall(name string, h WaterfallHandler) Disposer {
	d := c.bus.OnWaterfall(name, h)
	c.scope.Add(d)
	return d
}

func (c *contextImpl) Emit(ctx context.Context, name string, data any) {
	c.bus.Emit(ctx, name, data)
}

func (c *contextImpl) Serial(ctx context.Context, name string, data any) error {
	return c.bus.Serial(ctx, name, data)
}

func (c *contextImpl) Waterfall(ctx context.Context, name string, data any, next func() (any, error)) (any, error) {
	return c.bus.Waterfall(ctx, name, data, next)
}

func (c *contextImpl) Scope() *Scope {
	return c.scope
}

func (c *contextImpl) Child(key string) Context {
	return &contextImpl{
		services: c.services,
		bus:      c.bus,
		scope:    c.scope.Child(key),
	}
}

func (c *contextImpl) Close() error {
	return c.scope.Close()
}
