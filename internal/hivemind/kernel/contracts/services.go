// Package contracts is the canonical catalog of kernel service names.
//
// Services are how modules find each other at runtime: a provider calls
// ctx.Provide(contracts.LLM, mod) and a consumer calls ctx.Service(contracts.LLM).
// Centralizing the names here gives a single source of truth and lets a typo
// surface as a missing-service error instead of a silent nil.
//
// Layering: this package depends only on the standard library. Typed resolvers
// live in the hivemind layer (internal/hivemind/initializers.go) because turning
// a service name into a concrete type means importing the domain packages, which
// would invert the dependency direction (internal/pkg must not import internal/hivemind).
//
// Full interface abstraction — where consumers depend on an interface rather than
// a concrete *Module — is a further step that requires the domain packages to
// expose DTOs (e.g. loop.RunRequest, agents.Event) instead of leaking their own
// types. Until then, services resolve to concrete module types.
package contracts

// Infrastructure services.
const (
	Config        = "config"
	Logger        = "logger"
	Shutdown      = "shutdown"
	GenericServer = "generic-server"
	GRPCServer    = "grpc-server"
	ExtraConfig   = "extra-config"
)

// Core module services.
const (
	Golem           = "golem"
	LLM             = "llm"
	LLMModels       = "llm.models"
	MCP             = "mcp"
	PluginFramework = "plugin-framework"
	Tools           = "tools"
)

// Loop / storage services (provided by the loop plugin).
const (
	LoopRuntime   = "loop.runtime"
	Loop          = "loop"
	LoopService   = "loop.service"
	Sessions      = "sessions"
	AgentsStore   = "agents-store"
	Runs          = "runs"
	SubAgents     = "subagents"
	SessionScopes = "session-scopes"
	SessionReader = "session.reader"
)

// Skill execution routing (provided by the loop plugin; consumed by the skills
// middleware for frontmatter context/agent/model).
const (
	AgentHub = "agent-hub"
	ModelHub = "model-hub"
)

// Application / collaboration services.
const (
	Agents        = "agents"
	Team          = "team"
	TeamTemplate  = "team.template"
	TeamBus       = "team.bus"
	TeamPublisher = "team.publisher"
	Channel       = "channel"
)

// All returns every known service name. Useful for diagnostics and for tests that
// guard against accidental renames.
func All() []string {
	return []string{
		Config, Logger, Shutdown, GenericServer, GRPCServer, ExtraConfig,
		Golem, LLM, LLMModels, MCP, PluginFramework, Tools,
		LoopRuntime, Loop, LoopService, Sessions, AgentsStore, Runs, SubAgents, SessionScopes, SessionReader,
		AgentHub, ModelHub,
		Agents, Team, TeamTemplate, TeamBus, TeamPublisher, Channel,
	}
}
