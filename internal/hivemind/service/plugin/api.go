package plugin

import (
	"context"

	"github.com/cloudwego/eino/components/model"
	"github.com/kiosk404/echoryn/internal/hivemind/kernel"
	"github.com/kiosk404/echoryn/internal/hivemind/service/agents/domain/service/runtime/prompt"
)

// RuntimeAPI is the bridge between plugins and core runtime modules.
// Plugins access core capabilities (LLM, Memory, etc.) through this interface.
//
// kernel.Context is exposed through Context() rather than embedded: embedding
// promoted the owner-side methods (Provide/Close/Scope) into every consumer,
// blurring the line between resolving a dependency and owning a registration.
type RuntimeAPI interface {
	// Context returns the kernel context used to resolve services and subscribe
	// to events, e.g. Context().Service("llm.models"). The service registry and
	// event bus are shared with every plugin; registrations made through this
	// context belong to the runtime-bridge scope.
	Context() kernel.Context

	// ModelManager returns the LLM model manager for building/retrieving chat models.
	// Return nil if the LLM module is not available.
	//
	// Deprecated: use Context().Service("llm.models") instead.
	ModelManager() ModelManager
}

// ModelManager is a plugin-facing subset of the LLM ModelManager interface.
// It exposes only the capabilities that plugins need, decoupling the plugin
// package from the full llm/domain/service.ModelManager.
type ModelManager interface {
	// GetChatModel returns a chat model by provider ID and model ID.
	// Return nil if the model is not found.
	GetChatModel(ctx context.Context, provideID, modelID string) (model.BaseChatModel, error)

	// GetDefaultChatModel returns the default chat model for the current runtime.
	// Return nil if the default model is not set.
	GetDefaultChatModel(ctx context.Context) (model.BaseChatModel, error)
}

// runtimeAPIImpl creates a RuntimeAPI with the given dependencies.
// It implements the RuntimeAPI interface, exposing the model manager and the
// kernel service/event surface via Context().
type runtimeAPIImpl struct {
	ctx          kernel.Context
	modelManager ModelManager
}

var _ RuntimeAPI = (*runtimeAPIImpl)(nil)

// NewRuntimeAPI creates a RuntimeAPI with the given kernel context and ModelManager.
// ctx may be nil, in which case a fresh kernel context is created.
// modelManager may be nil if the LLM module is not available.
func NewRuntimeAPI(ctx kernel.Context, modelManager ModelManager) RuntimeAPI {
	if ctx == nil {
		ctx = kernel.NewContext()
	}
	// Scope the bridge like the Init-time PluginAPI: a stray Close() from a
	// plugin can only tear down this scope, never the shared root.
	ctx = ctx.Child("runtime-api")
	return &runtimeAPIImpl{ctx: ctx, modelManager: modelManager}
}

func (r runtimeAPIImpl) Context() kernel.Context {
	return r.ctx
}

func (r runtimeAPIImpl) ModelManager() ModelManager {
	return r.modelManager
}

// PluginAPI is the registration interface given to plugins during Init().
// Through this API, plugins register their capabilities: Tool, CLI, Hook,
// background Service and PromptSection.
//
// The kernel surface is exposed through Context() instead of an embedded
// kernel.Context. Embedding handed every plugin the owner-side methods
// (Provide/Close/Scope) and made "register into the plugin registry" and
// "resolve a kernel service" look like one and the same operation; the
// explicit accessor keeps that boundary visible at the call site. The context
// is scoped to the plugin, so registrations made through it are rolled back
// with the plugin.
//
// Transitional: the target shape (spec/01 §3.2) is Init(ctx kernel.Context)
// with tool registration moved onto the tools service. Until that lands, this
// interface remains the single registration surface.
//
// This corresponds to OpenClaw's OpenClawPluginApi with
// registerTool(), registerCli(), registerHook/on(), registerService().
type PluginAPI interface {
	// Context returns the kernel context, scoped to this plugin. Use it to
	// resolve services (Service) and subscribe to events (On/OnWaterfall).
	Context() kernel.Context

	// RegisterTool registers an Agent-callable tool.
	RegisterTool(tool ToolDefinition)

	// RegisterCLI registers a CLI subcommand registrar.
	RegisterCLI(registrar CLIRegistrar)

	// RegisterHook registers a lifecycle event hook.
	RegisterHook(event HookEvent, handler HookHandler)

	// RegisterBackgroundService registers a background service with Start/Stop
	// lifecycle.
	//
	// Named "background" to distinguish it from kernel service registration
	// (Context().Provide): this one manages a goroutine lifecycle in the plugin
	// registry, the other contributes to the kernel service registry.
	RegisterBackgroundService(svc ServiceDefinition)

	// RegisterPromptSection registers a PromptSection into the shared Pipeline.
	// Sections contribute to the system prompt WITHOUT occupying a tool slot.
	//
	// Aligned with OpenClaw's registerMemoryCapability({ promptBuilder }) and
	// Claude Code's systemPromptSection('memory', ...).
	RegisterPromptSection(section prompt.PromptSection)

	// RegisterAfterTurnHook registers a hook that runs after each successful
	// agent turn. This is the post-turn processing point for automatic memory
	// flush, session summary, and other turn-level housekeeping.
	//
	// Aligned with OpenClaw's ContextEngine.afterTurn() and Claude Code's
	// PostSamplingHook.
	RegisterAfterTurnHook(hook AfterTurnHook)
}

// pluginAPIImpl implements PluginAPI, collecting registrations into the Registry.
// This follows the K8s pattern where framework internals implement the
// public interfaces, keeping the implementation private.
type pluginAPIImpl struct {
	ctx            kernel.Context
	registry       *Registry
	pluginName     string
	promptPipeline *prompt.Pipeline
}

var _ PluginAPI = (*pluginAPIImpl)(nil)

func newPluginAPI(ctx kernel.Context, registry *Registry, pluginName string, pipeline *prompt.Pipeline) *pluginAPIImpl {
	if ctx == nil {
		ctx = kernel.NewContext()
	}
	return &pluginAPIImpl{
		ctx:            ctx,
		registry:       registry,
		pluginName:     pluginName,
		promptPipeline: pipeline,
	}
}

func (a *pluginAPIImpl) Context() kernel.Context {
	return a.ctx
}

func (a *pluginAPIImpl) RegisterTool(tool ToolDefinition) {
	a.registry.addTool(a.pluginName, tool)
}

func (a *pluginAPIImpl) RegisterCLI(registrar CLIRegistrar) {
	a.registry.addCLI(a.pluginName, registrar)
}

func (a *pluginAPIImpl) RegisterHook(event HookEvent, handler HookHandler) {
	a.registry.addHook(a.pluginName, event, handler)
}

func (a *pluginAPIImpl) RegisterBackgroundService(svc ServiceDefinition) {
	a.registry.addService(a.pluginName, svc)
}

func (a *pluginAPIImpl) RegisterPromptSection(section prompt.PromptSection) {
	if a.promptPipeline != nil {
		a.promptPipeline.RegisterSection(section)
	}
}

func (a *pluginAPIImpl) RegisterAfterTurnHook(hook AfterTurnHook) {
	a.registry.addAfterTurnHook(a.pluginName, hook)
}

// handleImpl implements Handle, providing plugins access to runtime resources.
type handleImpl struct {
	runtimeAPI RuntimeAPI
}

var _ Handle = (*handleImpl)(nil)

func newHandle(runtimeAPI RuntimeAPI) *handleImpl {
	return &handleImpl{runtimeAPI: runtimeAPI}
}

func (h *handleImpl) RuntimeAPI() RuntimeAPI {
	return h.runtimeAPI
}

// FireHooks fires all registered hooks for the given event.
// Hooks are called in registration order. If any hook returns an error,
// subsequent hooks are still called but the first error is returned.
func FireHooks(ctx context.Context, registry *Registry, event HookEvent, data interface{}) error {
	handlers := registry.GetHooks(event)
	var firstErr error
	for _, h := range handlers {
		if err := h(ctx, data); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
