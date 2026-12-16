package hivemind

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/kiosk404/echoryn/internal/hivemind/config"
	grpchandler "github.com/kiosk404/echoryn/internal/hivemind/handler/grpc"
	"github.com/kiosk404/echoryn/internal/hivemind/kernel"
	"github.com/kiosk404/echoryn/internal/hivemind/kernel/contracts"
	"github.com/kiosk404/echoryn/internal/hivemind/service/agents"
	agentService "github.com/kiosk404/echoryn/internal/hivemind/service/agents/domain/service"
	"github.com/kiosk404/echoryn/internal/hivemind/service/agents/domain/service/runtime"
	"github.com/kiosk404/echoryn/internal/hivemind/service/agents/domain/service/runtime/prompt"
	"github.com/kiosk404/echoryn/internal/hivemind/service/gateway"
	"github.com/kiosk404/echoryn/internal/hivemind/service/golem"
	"github.com/kiosk404/echoryn/internal/hivemind/service/golem/registry"
	"github.com/kiosk404/echoryn/internal/hivemind/service/golem/scheduler"
	"github.com/kiosk404/echoryn/internal/hivemind/service/golem/tokenmanager"
	"github.com/kiosk404/echoryn/internal/hivemind/service/integration"
	"github.com/kiosk404/echoryn/internal/hivemind/service/llm"
	llmEntity "github.com/kiosk404/echoryn/internal/hivemind/service/llm/domain/entity"
	llmService "github.com/kiosk404/echoryn/internal/hivemind/service/llm/domain/service"
	"github.com/kiosk404/echoryn/internal/hivemind/service/mcp"
	"github.com/kiosk404/echoryn/internal/hivemind/service/messagebus"
	"github.com/kiosk404/echoryn/internal/hivemind/service/plugin"
	"github.com/kiosk404/echoryn/internal/hivemind/service/plugin/builtin"
	"github.com/kiosk404/echoryn/internal/hivemind/service/team"
	"github.com/kiosk404/echoryn/internal/hivemind/service/teamagent"
	"github.com/kiosk404/echoryn/pkg/http/shutdown"
	"github.com/kiosk404/echoryn/pkg/http/shutdown/posixsignal"
	"github.com/kiosk404/echoryn/pkg/logger"
	"github.com/kiosk404/echoryn/pkg/paths"
	pb "github.com/kiosk404/echoryn/pkg/proto/golem"
	"google.golang.org/grpc"
)

// InitFunc initializes a subsystem, resolving inputs from and publishing outputs
// to the kernel context. The former shared Dependencies struct has been removed:
// every dependency is now a named service.
type InitFunc func(ctx kernel.Context) error

// ============================================================
// Section 3: Infrastructure Initializer
// ============================================================

// InitInfrastructure creates state dir, shutdown manager, and servers, publishing
// them as kernel services.
func InitInfrastructure(cfg *config.Config) InitFunc {
	return func(ctx kernel.Context) error {
		// 0. Seed the two services every other initializer depends on.
		if _, err := ctx.Provide(contracts.Config, cfg); err != nil {
			return fmt.Errorf("failed to provide %s service: %w", contracts.Config, err)
		}
		if _, err := ctx.Provide(contracts.Logger, kernelLogger{}); err != nil {
			return fmt.Errorf("failed to provide %s service: %w", contracts.Logger, err)
		}

		// 1. State directory
		stateDir, err := paths.EnsureStateDir()
		if err != nil {
			return fmt.Errorf("failed to ensure state directory: %w", err)
		}
		logger.Info("[Hivemind] state directory: %s", stateDir)

		// 2. Shutdown manager
		gs := shutdown.New()
		gs.AddShutdownManager(posixsignal.NewPosixSignalManager())
		if _, err := ctx.Provide(contracts.Shutdown, gs); err != nil {
			return fmt.Errorf("failed to provide %s service: %w", contracts.Shutdown, err)
		}

		// 3. Generic HTTP server
		genericConfig, err := buildGenericConfig(cfg)
		if err != nil {
			return err
		}
		genericServer, err := genericConfig.Complete().New()
		if err != nil {
			return err
		}
		if _, err := ctx.Provide(contracts.GenericServer, genericServer); err != nil {
			return fmt.Errorf("failed to provide %s service: %w", contracts.GenericServer, err)
		}

		// 4. Extra (gRPC) config
		extraConfig, err := buildExtraConfig(cfg)
		if err != nil {
			return err
		}
		if _, err := ctx.Provide(contracts.ExtraConfig, extraConfig); err != nil {
			return fmt.Errorf("failed to provide %s service: %w", contracts.ExtraConfig, err)
		}

		return nil
	}
}

// ============================================================
// Section 4: Core Modules Initializers
// ============================================================

// InitGolem creates the Golem subsystem and the gRPC server.
func InitGolem() InitFunc {
	return func(ctx kernel.Context) error {
		cfg, err := resolveConfig(ctx)
		if err != nil {
			return err
		}
		extraConfig, err := resolveExtraConfig(ctx)
		if err != nil {
			return err
		}

		golemCfg := &golem.Config{
			Registry:  registry.Config{},
			Scheduler: scheduler.DefaultSchedulerConfig(),
			TokenManager: tokenmanager.Config{
				DefaultTTL:    24 * time.Hour,
				MaxTTL:        168 * time.Hour,
				CleanupPeriod: time.Hour,
			},
		}

		golemModule, err := golemCfg.Complete().New()
		if err != nil {
			return fmt.Errorf("failed to initialize Golem subsystem: %w", err)
		}
		if err := golemModule.Start(context.Background()); err != nil {
			return fmt.Errorf("failed to start Golem subsystem: %w", err)
		}
		if _, err := ctx.Provide(contracts.Golem, golemModule); err != nil {
			return fmt.Errorf("failed to provide %s service: %w", contracts.Golem, err)
		}
		logger.Info("[Hivemind] Golem subsystem initialized successfully (admin_token available)")

		// Persist admin token
		adminTokenPath := paths.ResolveAdminTokenPath()
		if err := os.WriteFile(adminTokenPath, []byte(golemModule.TokenManager.AdminToken()), 0o600); err != nil {
			logger.Warn("[Hivemind] failed to write admin token to %s:%v", adminTokenPath, err)
		} else {
			logger.Info("[Hivemind] Admin token saved to: %s", adminTokenPath)
		}

		// Create gRPC server with auth interceptors
		extraServer, err := extraConfig.complete().New(
			grpc.ChainUnaryInterceptor(grpchandler.AdminAuthUnaryInterceptor(golemModule.TokenManager)),
			grpc.ChainStreamInterceptor(grpchandler.AdminAuthStreamInterceptor(golemModule.TokenManager)),
		)
		if err != nil {
			return err
		}
		if _, err := ctx.Provide(contracts.GRPCServer, extraServer); err != nil {
			return fmt.Errorf("failed to provide %s service: %w", contracts.GRPCServer, err)
		}

		// Register Golem gRPC services
		devMode := cfg.GolemOptions != nil && cfg.GolemOptions.DevMode
		nodeServiceHandler := grpchandler.NewNodeServiceHandler(golemModule.Registry, golemModule.TokenManager, devMode)
		adminServiceHandler := grpchandler.NewAdminServiceHandler(golemModule.Registry, golemModule.TokenManager)
		pb.RegisterGolemNodeServiceServer(extraServer.Server, nodeServiceHandler)
		pb.RegisterHivemindAdminServiceServer(extraServer.Server, adminServiceHandler)
		golemModule.BindStreamManager(nodeServiceHandler)
		logger.Info("[Hivemind] Golem gRPC services registered (GolemNodeService + HivemindAdminService + stream-based dispatch)")
		if devMode {
			logger.Warn("[Hivemind] Golem dev-mode ENABLED: loopback nodes can register without join token")
		}

		return nil
	}
}

// InitLLM creates the LLM module and exposes it as "llm" / "llm.models".
func InitLLM() InitFunc {
	return func(ctx kernel.Context) error {
		cfg, err := resolveConfig(ctx)
		if err != nil {
			return err
		}

		llmCfg := &llm.Config{ModelOptions: cfg.ModelOptions}
		llmModule, err := llmCfg.Complete().New(context.Background())
		if err != nil {
			return fmt.Errorf("failed to initialize LLM module: %w", err)
		}
		if _, err := ctx.Provide(contracts.LLM, llmModule); err != nil {
			return fmt.Errorf("failed to provide %s service: %w", contracts.LLM, err)
		}
		if _, err := ctx.Provide(contracts.LLMModels, &modelManagerAdapter{llmModule.Manager}); err != nil {
			return fmt.Errorf("failed to provide %s service: %w", contracts.LLMModels, err)
		}
		logger.Info("LLM module initialized successfully")

		// Bind LLM manager to Golem scheduler when Golem is present.
		if gm, ok := optionalGolem(ctx); ok {
			if err := gm.BindLLMManager(llmModule.Manager); err != nil {
				logger.Warn("[Hivemind] failed to bind LLM manager to Golem scheduler: %v", err)
			} else {
				logger.Info("[Hivemind] LLM-enhanced scheduling enabled for Golem subsystem")
			}
		}

		return nil
	}
}

// InitMCP creates the MCP module and exposes it as "mcp".
func InitMCP() InitFunc {
	return func(ctx kernel.Context) error {
		cfg, err := resolveConfig(ctx)
		if err != nil {
			return err
		}

		mcpFileCfg, err := mcp.LoadMCPConfig(cfg.MCPOptions.ConfigFile)
		if err != nil {
			return fmt.Errorf("failed to load MCP config from %q: %w", cfg.MCPOptions.ConfigFile, err)
		}
		mcpCfg := &mcp.Config{MCPConfig: mcpFileCfg}
		mcpModule, err := mcpCfg.Complete().New(context.Background())
		if err != nil {
			return fmt.Errorf("failed to create MCP module: %w", err)
		}
		if _, err := ctx.Provide(contracts.MCP, mcpModule); err != nil {
			return fmt.Errorf("failed to provide %s service: %w", contracts.MCP, err)
		}
		logger.Info("[Hivemind] MCP module initialized successfully")
		return nil
	}
}

// InitPluginFramework creates the plugin framework, exposing it (and its tool
// registry) as kernel services.
func InitPluginFramework() InitFunc {
	return func(ctx kernel.Context) error {
		cfg, err := resolveConfig(ctx)
		if err != nil {
			return err
		}
		llmModule, err := resolveLLM(ctx)
		if err != nil {
			return err
		}

		pluginCfg := &plugin.Config{
			SlotConfig: plugin.SlotConfig{
				"memory":     cfg.PluginOptions.Slots.Memory,
				"channel":    cfg.PluginOptions.Slots.Channel,
				"tracing":    cfg.PluginOptions.Slots.Tracing,
				"web-search": cfg.PluginOptions.Slots.WebSearch,
			},
			RuntimeAPI: plugin.NewRuntimeAPI(ctx, &modelManagerAdapter{llmModule.Manager}),
			KernelCtx:  ctx,
		}
		pluginFramework := pluginCfg.Complete().New()
		pluginFramework.SetPromptPipeline(prompt.NewDefaultPipeline())

		if _, err := ctx.Provide(contracts.PluginFramework, pluginFramework); err != nil {
			return fmt.Errorf("failed to provide %s service: %w", contracts.PluginFramework, err)
		}
		if _, err := ctx.Provide(contracts.Tools, pluginFramework.Registry()); err != nil {
			return fmt.Errorf("failed to provide %s service: %w", contracts.Tools, err)
		}
		logger.Info("[Hivemind] Plugin framework initialized")
		return nil
	}
}

// InitLoop builds the storage layer and loop runner, exposing them as services.
func InitLoop() InitFunc {
	return func(ctx kernel.Context) error {
		llmMod, err := resolveLLM(ctx)
		if err != nil {
			return fmt.Errorf("loop: %w", err)
		}
		pf, err := resolvePluginFramework(ctx)
		if err != nil {
			return fmt.Errorf("loop: %w", err)
		}
		mcpMgr, _ := resolveMCP(ctx) // MCP is optional
		cfg, err := resolveConfig(ctx)
		if err != nil {
			return fmt.Errorf("loop: %w", err)
		}

		rt, err := agents.NewRuntime(context.Background(), (&agents.Config{}).Complete(), llmMod, pf, mcpMgr, cfg.PluginOptions.Tools)
		if err != nil {
			return fmt.Errorf("failed to build loop runtime: %w", err)
		}

		exposures := []struct {
			name string
			impl any
		}{
			{contracts.LoopRuntime, rt},
			{contracts.Loop, rt.Runner},
			{contracts.Sessions, rt.SessionStore},
			{contracts.AgentsStore, rt.AgentStore},
			{contracts.Runs, rt.RunStore},
			{contracts.SubAgents, rt.SubAgentStore},
		}
		for _, e := range exposures {
			if _, err := ctx.Provide(e.name, e.impl); err != nil {
				return fmt.Errorf("failed to provide %s service: %w", e.name, err)
			}
		}

		// Per-session scope registry: consumers Acquire(sessionID) to get a
		// child scope and Release it when the session ends, disposing every
		// listener registered through it at once.
		if _, err := ctx.Provide(contracts.SessionScopes, kernel.NewScopeRegistry(ctx)); err != nil {
			return fmt.Errorf("failed to provide %s service: %w", contracts.SessionScopes, err)
		}

		// Domain-free loop contract: consumers depend on loopcontract.Service
		// instead of the concrete *runtime.AgentRunner (L4 DTO abstraction).
		if _, err := ctx.Provide(contracts.LoopService, runtime.NewLoopAdapter(rt.Runner)); err != nil {
			return fmt.Errorf("failed to provide %s service: %w", contracts.LoopService, err)
		}

		// Domain-free session read surface (L4 DTO abstraction).
		if _, err := ctx.Provide(contracts.SessionReader, agents.NewSessionReader(rt.SessionStore)); err != nil {
			return fmt.Errorf("failed to provide %s service: %w", contracts.SessionReader, err)
		}

		// Skill execution routing: resolve frontmatter agent:/model: to a real
		// sub-agent / chat model (consumed by the skills ADK middleware).
		if _, err := ctx.Provide(contracts.AgentHub, runtime.NewSubAgentHub(rt.Runner)); err != nil {
			return fmt.Errorf("failed to provide %s service: %w", contracts.AgentHub, err)
		}
		if _, err := ctx.Provide(contracts.ModelHub, runtime.NewModelHub(llmMod.Manager)); err != nil {
			return fmt.Errorf("failed to provide %s service: %w", contracts.ModelHub, err)
		}
		logger.Info("[Hivemind] Loop runtime initialized")
		return nil
	}
}

// InitAgents creates the agents module, consuming the loop runtime service.
func InitAgents() InitFunc {
	return func(ctx kernel.Context) error {
		llmMod, err := resolveLLM(ctx)
		if err != nil {
			return fmt.Errorf("agents: %w", err)
		}
		pf, err := resolvePluginFramework(ctx)
		if err != nil {
			return fmt.Errorf("agents: %w", err)
		}
		mcpMgr, _ := resolveMCP(ctx) // MCP is optional
		cfg, err := resolveConfig(ctx)
		if err != nil {
			return fmt.Errorf("agents: %w", err)
		}
		var rt *agents.Runtime
		if v, ok := ctx.Service(contracts.LoopRuntime); ok {
			rt, _ = v.(*agents.Runtime)
		}

		agentsModule, err := (&agents.Config{}).Complete().New(context.Background(), llmMod, pf, mcpMgr, cfg.PluginOptions.Tools, rt)
		if err != nil {
			return fmt.Errorf("failed to create Agents module: %w", err)
		}
		if _, err := ctx.Provide(contracts.Agents, agentsModule); err != nil {
			return fmt.Errorf("failed to provide %s service: %w", contracts.Agents, err)
		}
		logger.Info("[Hivemind] Agents module initialized successfully")

		return nil
	}
}

// ============================================================
// Section 5: Plugin Lifecycle & Interface Probes
// ============================================================

// InitPluginLifecycle runs plugin init/start, performs injections, and exposes
// the team/channel services.
func InitPluginLifecycle() InitFunc {
	return func(ctx kernel.Context) error {
		cfg, err := resolveConfig(ctx)
		if err != nil {
			return err
		}
		pf, err := resolvePluginFramework(ctx)
		if err != nil {
			return err
		}
		agentsModule, err := resolveAgents(ctx)
		if err != nil {
			return err
		}
		gm, _ := optionalGolem(ctx)

		// Early channel gateway setup.
		earlyMgr, err := initChannelGateway(pf, agentsModule)
		if err != nil {
			return err
		}

		if !cfg.PluginOptions.Enabled {
			logger.Info("[Hivemind] Plugin framework disabled (plugins.enabled=false), skipping plugin loading")
			if earlyMgr != nil {
				if _, err := ctx.Provide(contracts.Channel, earlyMgr); err != nil {
					return fmt.Errorf("failed to provide %s service: %w", contracts.Channel, err)
				}
			}
			return nil
		}

		// Register in-tree plugins.
		inTreeRegistry := builtin.NewInTreeRegistry(cfg.PluginOptions, gm)
		if err := inTreeRegistry.ApplyTo(pf); err != nil {
			return fmt.Errorf("failed to register in-tree plugins: %w", err)
		}

		// Initialize plugins.
		if err := pf.Init(); err != nil {
			return fmt.Errorf("failed to initialize plugin framework: %w", err)
		}

		// Inject SubAgentManager.
		injectInterface(pf, func(p plugin.Plugin) bool {
			if setter, ok := p.(interface {
				SetManager(mgr agentService.SubAgentManager)
			}); ok {
				setter.SetManager(agentsModule.SubAgentManager)
				return true
			}
			return false
		}, "SubAgentManager")

		// Inject Registry into tool-search plugin (RegistrySetter pattern).
		injectInterface(pf, func(p plugin.Plugin) bool {
			if setter, ok := p.(interface {
				SetRegistry(registry *plugin.Registry)
			}); ok {
				setter.SetRegistry(pf.Registry())
				return true
			}
			return false
		}, "Registry")

		// Inject Team dependencies.
		if err := injectTeamDependencies(ctx, pf, agentsModule); err != nil {
			return err
		}

		// Register the team provider so `agent: team:<templateID>` routes to a
		// composite TeamAgent (a team exposed as an agent).
		if hubVal, ok := ctx.Service(contracts.AgentHub); ok {
			if hub, ok := hubVal.(*runtime.SubAgentHub); ok {
				if orchVal, ok := ctx.Service(contracts.Team); ok {
					if orch, ok := orchVal.(team.TeamOrchestrator); ok {
						hub.Register("team", teamagent.NewProvider(orch))
						logger.Info("[Hivemind] registered team agent provider (agent: team:<templateID>)")
					}
				}
			}
		}

		// Re-init channel gateway (ensures injection before Start).
		channelMgr, err := initChannelGateway(pf, agentsModule)
		if err != nil {
			return err
		}
		if channelMgr != nil {
			if _, err := ctx.Provide(contracts.Channel, channelMgr); err != nil {
				return fmt.Errorf("failed to provide %s service: %w", contracts.Channel, err)
			}
		}

		// Start plugins.
		if err := pf.Start(context.Background()); err != nil {
			return fmt.Errorf("failed to start plugin framework: %w", err)
		}
		logger.Info("[Hivemind] Plugin framework initialized successfully (%d plugins loaded)",
			pf.Registry().Len())
		return nil
	}
}

// injectInterface is a generic helper for interface probe injection.
func injectInterface(pf *plugin.Framework, injector func(p plugin.Plugin) bool, name string) {
	reg := pf.Registry()
	for _, n := range reg.PluginNames() {
		if p, ok := reg.GetPlugin(n); ok && injector(p) {
			logger.Info("[Hivemind] injected %s into plugin %q", name, n)
			return
		}
	}
	logger.Debug("[Hivemind] no %s found among initialized plugins", name)
}

// injectTeamDependencies creates the Team subsystem and exposes its services.
func injectTeamDependencies(ctx kernel.Context, pf *plugin.Framework, agentsModule *agents.Module) error {
	gatewayCfg := DefaultGatewayConfig()

	teamDeps, err := integration.AssembleTeamSubsystem(
		context.Background(),
		agentsModule.SubAgentManager,
		agentsModule.SessionRepo,
		gatewayCfg.Defaults.AgentID,
	)
	if err != nil {
		return fmt.Errorf("failed to assemble team subsystem: %w", err)
	}

	setupTeamTranscriptViaPlugin(pf, teamDeps.MessageBus)

	reg := pf.Registry()
	for _, name := range reg.PluginNames() {
		if p, ok := reg.GetPlugin(name); ok {
			if setter, ok := p.(interface {
				SetTeamAppService(svc team.TeamApplicationService)
			}); ok {
				setter.SetTeamAppService(teamDeps.AppService)
				logger.Info("[Hivemind] injected TeamApplicationService into plugin %q", name)
			}
			if setter, ok := p.(interface {
				SetOrchestrator(orch team.TeamOrchestrator)
				SetTemplateService(svc team.TeamTemplateService)
				SetMessageBus(bus messagebus.MessageBus)
			}); ok {
				setter.SetOrchestrator(teamDeps.Orchestrator)
				setter.SetTemplateService(teamDeps.TemplateService)
				setter.SetMessageBus(teamDeps.MessageBus)
				logger.Info("[Hivemind] injected Team dependencies into plugin %q (legacy path)", name)
			}
			if setter, ok := p.(interface {
				SetEventBridge(bridge *team.EventBridge)
			}); ok {
				setter.SetEventBridge(teamDeps.EventBridge)
				logger.Info("[Hivemind] injected EventBridge into plugin %q", name)
			}
		}
	}

	teamPublisher := team.NewChannelTeamPublisher()
	teamDeps.Orchestrator.SetTeamPublisher(teamPublisher)

	exposures := []struct {
		name string
		impl any
	}{
		{contracts.Team, teamDeps.Orchestrator},
		{contracts.TeamTemplate, teamDeps.TemplateService},
		{contracts.TeamBus, teamDeps.MessageBus},
		{contracts.TeamPublisher, teamPublisher},
	}
	for _, e := range exposures {
		if _, err := ctx.Provide(e.name, e.impl); err != nil {
			return fmt.Errorf("failed to provide %s service: %w", e.name, err)
		}
	}

	logger.Info("[Hivemind] Team subsystem ready (via integration layer)")
	return nil
}

// setupTeamTranscriptViaPlugin probes plugins for transcript configuration
// and delegates to the integration layer's SetupTeamTranscript.
func setupTeamTranscriptViaPlugin(pf *plugin.Framework, bus messagebus.MessageBus) {
	reg := pf.Registry()
	for _, name := range reg.PluginNames() {
		if p, ok := reg.GetPlugin(name); ok {
			if provider, ok := p.(interface {
				TranscriptConfig() (enabled bool, outputDir string)
			}); ok {
				enabled, outputDir := provider.TranscriptConfig()
				integration.SetupTeamTranscript(bus, enabled, outputDir)
				return
			}
		}
	}
}

// ============================================================
// Section 6: Channel Gateway
// ============================================================

// initChannelGateway creates and injects the ChannelManager, returning it so the
// caller can publish it as the "channel" service.
func initChannelGateway(pf *plugin.Framework, agentsModule *agents.Module) (*gateway.ChannelManager, error) {
	if pf == nil || agentsModule == nil {
		return nil, nil
	}

	gatewayCfg := DefaultGatewayConfig()
	dispatcher := gateway.NewDispatcher(agentsModule.Service, nil, gatewayCfg.Defaults.AgentID)
	manager := gateway.NewChannelManager(dispatcher)
	dispatcher.SetChannelManager(manager)

	deliverer := gateway.NewDeliverer(manager)
	agentsModule.Runner.SetTriggerDeliverer(deliverer)
	logger.Info("[Hivemind] TriggerDeliverer injected into AgentRunner")

	reg := pf.Registry()
	for _, name := range reg.PluginNames() {
		if p, ok := reg.GetPlugin(name); ok {
			if setter, ok := p.(interface {
				SetChannelManager(m *gateway.ChannelManager)
			}); ok {
				setter.SetChannelManager(manager)
				logger.Info("[Hivemind] injected ChannelManager into plugin %q", name)
			}
		}
	}

	return manager, nil
}

// ============================================================
// Section 7: Service resolvers
// ============================================================

func resolveConfig(ctx kernel.Context) (*config.Config, error) {
	v, ok := ctx.Service(contracts.Config)
	if !ok {
		return nil, fmt.Errorf("service %q is not registered", contracts.Config)
	}
	cfg, ok := v.(*config.Config)
	if !ok {
		return nil, fmt.Errorf("service %q has type %T, want *config.Config", contracts.Config, v)
	}
	return cfg, nil
}

func resolveExtraConfig(ctx kernel.Context) (*ExtraConfig, error) {
	v, ok := ctx.Service(contracts.ExtraConfig)
	if !ok {
		return nil, fmt.Errorf("service %q is not registered", contracts.ExtraConfig)
	}
	ec, ok := v.(*ExtraConfig)
	if !ok {
		return nil, fmt.Errorf("service %q has type %T, want *ExtraConfig", contracts.ExtraConfig, v)
	}
	return ec, nil
}

func resolveLLM(ctx kernel.Context) (*llm.Module, error) {
	v, ok := ctx.Service(contracts.LLM)
	if !ok {
		return nil, fmt.Errorf("service %q is not registered", contracts.LLM)
	}
	mod, ok := v.(*llm.Module)
	if !ok {
		return nil, fmt.Errorf("service %q has type %T, want *llm.Module", contracts.LLM, v)
	}
	return mod, nil
}

func resolvePluginFramework(ctx kernel.Context) (*plugin.Framework, error) {
	v, ok := ctx.Service(contracts.PluginFramework)
	if !ok {
		return nil, fmt.Errorf("service %q is not registered", contracts.PluginFramework)
	}
	pf, ok := v.(*plugin.Framework)
	if !ok {
		return nil, fmt.Errorf("service %q has type %T, want *plugin.Framework", contracts.PluginFramework, v)
	}
	return pf, nil
}

func resolveMCP(ctx kernel.Context) (mcp.Manager, error) {
	v, ok := ctx.Service(contracts.MCP)
	if !ok {
		return nil, fmt.Errorf("service %q is not registered", contracts.MCP)
	}
	mod, ok := v.(*mcp.Module)
	if !ok {
		return nil, fmt.Errorf("service %q has type %T, want *mcp.Module", contracts.MCP, v)
	}
	return mod.Manager, nil
}

func resolveAgents(ctx kernel.Context) (*agents.Module, error) {
	v, ok := ctx.Service(contracts.Agents)
	if !ok {
		return nil, fmt.Errorf("service %q is not registered", contracts.Agents)
	}
	mod, ok := v.(*agents.Module)
	if !ok {
		return nil, fmt.Errorf("service %q has type %T, want *agents.Module", contracts.Agents, v)
	}
	return mod, nil
}

// optionalGolem returns the golem module when present (Golem is optional).
func optionalGolem(ctx kernel.Context) (*golem.Module, bool) {
	v, ok := ctx.Service(contracts.Golem)
	if !ok {
		return nil, false
	}
	gm, ok := v.(*golem.Module)
	return gm, ok
}

// ============================================================
// Section 8: ModelManager Adapter
// ============================================================

// modelManagerAdapter bridges plugin.ModelManager to llm.ModelManager.
type modelManagerAdapter struct {
	llmManager llmService.ModelManager
}

var _ plugin.ModelManager = (*modelManagerAdapter)(nil)

func (m modelManagerAdapter) GetChatModel(ctx context.Context, providerID, modelID string) (model.BaseChatModel, error) {
	ref := llmEntity.ModelRef{ProviderID: providerID, ModelID: modelID}
	return m.llmManager.GetChatModel(ctx, ref)
}

func (m modelManagerAdapter) GetDefaultChatModel(ctx context.Context) (model.BaseChatModel, error) {
	return m.llmManager.GetDefaultChatModel(ctx)
}
