package kernel

import "context"

// Plugin is the minimal contract every plugin satisfies. Name must be unique
// within a manifest.
type Plugin interface {
	Name() string
}

// Initializer is invoked before Start. Init may only register capabilities
// (services, listeners); it must not spawn goroutines or perform I/O.
type Initializer interface {
	Plugin
	Init(ctx Context) error
}

// Lifecycle is invoked after Init. Start may spawn goroutines and perform I/O;
// Stop must drain them before returning.
type Lifecycle interface {
	Plugin
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
}

// Definition is the static metadata a plugin declares. ID is globally unique
// and is what patches target; Name is the registered plugin name. Provides and
// Requires drive Boot's topological sort and missing-dependency checks.
type Definition struct {
	ID       string
	Name     string
	Kind     string
	Version  string
	Provides []string
	Requires []string
	Optional []string
}

// Config is the opaque, per-plugin configuration map decoded by a factory.
type Config map[string]any

// Factory builds a plugin instance from config. It runs before Init.
type Factory func(ctx Context, cfg Config) (Plugin, error)
