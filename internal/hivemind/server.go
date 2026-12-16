package hivemind

import (
	"context"
	"fmt"
	"log"

	"github.com/kiosk404/echoryn/internal/hivemind/config"
	"github.com/kiosk404/echoryn/internal/hivemind/kernel"
	"github.com/kiosk404/echoryn/internal/hivemind/kernel/contracts"
	"github.com/kiosk404/echoryn/internal/hivemind/service/agents"
	"github.com/kiosk404/echoryn/internal/hivemind/service/gateway"
	"github.com/kiosk404/echoryn/internal/hivemind/service/golem"
	"github.com/kiosk404/echoryn/internal/hivemind/service/golem/registry"
	"github.com/kiosk404/echoryn/internal/hivemind/service/llm"
	"github.com/kiosk404/echoryn/internal/hivemind/service/mcp"
	"github.com/kiosk404/echoryn/internal/hivemind/service/messagebus"
	"github.com/kiosk404/echoryn/internal/hivemind/service/plugin"
	"github.com/kiosk404/echoryn/internal/hivemind/service/team"
	genericapiserver "github.com/kiosk404/echoryn/internal/pkg/server"
	"github.com/kiosk404/echoryn/pkg/http/shutdown"
	"github.com/kiosk404/echoryn/pkg/logger"
	"google.golang.org/grpc"
	"google.golang.org/grpc/reflection"
)

type apiServer struct {
	gs               *shutdown.GracefulShutdown
	gRPCAPIServer    *genericapiserver.GRPCAPIServer
	genericAPIServer *genericapiserver.GenericAPIServer

	// kernelApp is non-nil when booted through kernel.Boot; used to close the
	// root scope on shutdown.
	kernelApp *kernel.App

	pluginFramework *plugin.Framework
	llmModule       *llm.Module
	mcpModule       *mcp.Module
	agentsModule    *agents.Module
	channelManager  *gateway.ChannelManager
	golemModule     *golem.Module

	// Team subsystem (populated by injectTeamDependencies).
	teamOrchestrator    team.TeamOrchestrator
	teamTemplateService team.TeamTemplateService
	teamMessageBus      messagebus.MessageBus
	teamPublisher       *team.ChannelTeamPublisher
}

type preparedAPIServer struct {
	*apiServer
}

// ExtraConfig defines extra configuration for the API server.
type ExtraConfig struct {
	Addr       string
	MaxMsgSize int
}

type completedExtraConfig struct {
	*ExtraConfig
}

// Complete fills in any fields not set that are required to have valid data and can be derived from other fields.
func (c *ExtraConfig) complete() *completedExtraConfig {
	if c.Addr == "" {
		c.Addr = "127.0.0.1:11788"
	}

	return &completedExtraConfig{c}
}

// New create a grpcAPIServer instance.
func (c *completedExtraConfig) New(extraOpts ...grpc.ServerOption) (*genericapiserver.GRPCAPIServer, error) {
	opts := []grpc.ServerOption{grpc.MaxRecvMsgSize(c.MaxMsgSize)}
	opts = append(opts, extraOpts...)
	grpcServer := grpc.NewServer(opts...)

	reflection.Register(grpcServer)

	return genericapiserver.NewGRPCAPIServer(grpcServer, c.Addr), nil
}

// createAPIServer boots the server through the kernel plugin tree.
func createAPIServer(cfg *config.Config) (*apiServer, error) {
	return createAPIServerKernel(cfg)
}

// apiServerFromContext assembles the apiServer by resolving each module from the
// kernel service registry. There is no Dependencies struct.
func apiServerFromContext(ctx kernel.Context, app *kernel.App) (*apiServer, error) {
	gs, err := resolveShutdown(ctx)
	if err != nil {
		return nil, err
	}
	genericServer, err := resolveGenericServer(ctx)
	if err != nil {
		return nil, err
	}
	grpcServer, err := resolveGRPCServer(ctx)
	if err != nil {
		return nil, err
	}
	pf, err := resolvePluginFramework(ctx)
	if err != nil {
		return nil, err
	}
	llmModule, err := resolveLLM(ctx)
	if err != nil {
		return nil, err
	}
	agentsModule, err := resolveAgents(ctx)
	if err != nil {
		return nil, err
	}

	s := &apiServer{
		gs:               gs,
		genericAPIServer: genericServer,
		gRPCAPIServer:    grpcServer,
		kernelApp:        app,
		llmModule:        llmModule,
		pluginFramework:  pf,
		agentsModule:     agentsModule,
	}

	// Optional services (may be absent when a subsystem is disabled).
	if v, ok := ctx.Service(contracts.MCP); ok {
		s.mcpModule, _ = v.(*mcp.Module)
	}
	if v, ok := ctx.Service(contracts.Golem); ok {
		s.golemModule, _ = v.(*golem.Module)
	}
	if v, ok := ctx.Service(contracts.Channel); ok {
		s.channelManager, _ = v.(*gateway.ChannelManager)
	}
	if v, ok := ctx.Service(contracts.Team); ok {
		s.teamOrchestrator, _ = v.(team.TeamOrchestrator)
	}
	if v, ok := ctx.Service(contracts.TeamTemplate); ok {
		s.teamTemplateService, _ = v.(team.TeamTemplateService)
	}
	if v, ok := ctx.Service(contracts.TeamBus); ok {
		s.teamMessageBus, _ = v.(messagebus.MessageBus)
	}
	if v, ok := ctx.Service(contracts.TeamPublisher); ok {
		s.teamPublisher, _ = v.(*team.ChannelTeamPublisher)
	}

	return s, nil
}

func resolveShutdown(ctx kernel.Context) (*shutdown.GracefulShutdown, error) {
	v, ok := ctx.Service(contracts.Shutdown)
	if !ok {
		return nil, fmt.Errorf("service %q is not registered", contracts.Shutdown)
	}
	gs, ok := v.(*shutdown.GracefulShutdown)
	if !ok {
		return nil, fmt.Errorf("service %q has type %T, want *shutdown.GracefulShutdown", contracts.Shutdown, v)
	}
	return gs, nil
}

func resolveGenericServer(ctx kernel.Context) (*genericapiserver.GenericAPIServer, error) {
	v, ok := ctx.Service(contracts.GenericServer)
	if !ok {
		return nil, fmt.Errorf("service %q is not registered", contracts.GenericServer)
	}
	gs, ok := v.(*genericapiserver.GenericAPIServer)
	if !ok {
		return nil, fmt.Errorf("service %q has type %T, want *genericapiserver.GenericAPIServer", contracts.GenericServer, v)
	}
	return gs, nil
}

func resolveGRPCServer(ctx kernel.Context) (*genericapiserver.GRPCAPIServer, error) {
	v, ok := ctx.Service(contracts.GRPCServer)
	if !ok {
		return nil, fmt.Errorf("service %q is not registered", contracts.GRPCServer)
	}
	gs, ok := v.(*genericapiserver.GRPCAPIServer)
	if !ok {
		return nil, fmt.Errorf("service %q has type %T, want *genericapiserver.GRPCAPIServer", contracts.GRPCServer, v)
	}
	return gs, nil
}

func (s *apiServer) PrepareRun() preparedAPIServer {
	gatewayCfg := DefaultGatewayConfig()

	initRouter(s.genericAPIServer.Engine, &routerDeps{
		agentService:        s.agentsModule.Service,
		llmManager:          s.llmModule.Manager,
		authConfig:          &gatewayCfg.Auth,
		gatewayConfig:       gatewayCfg,
		pluginFramework:     s.pluginFramework,
		golemRegistry:       golemRegistryOrNil(s.golemModule),
		teamOrchestrator:    s.teamOrchestrator,
		teamTemplateService: s.teamTemplateService,
		teamMessageBus:      s.teamMessageBus,
		teamPublisher:       s.teamPublisher,
	})

	// Start IM channel gateway if ChannelManager is initialized.
	if s.channelManager != nil {
		if err := s.channelManager.StartAll(context.Background()); err != nil {
			logger.Warn("[Hivemind] channel gateway start errors: %v", err)
		} else {
			logger.Info("[Hivemind] IM channel gateway started")
		}
	}

	s.gs.AddShutdownCallback(shutdown.Func(func(string) error {
		// Stop IM channel gateway first.
		if s.channelManager != nil {
			s.channelManager.StopAll(context.Background())
		}
		// Stop Plugin framework (reverse lifecycle: hooks -> services -> plugins).
		if s.pluginFramework != nil {
			s.pluginFramework.Stop(context.Background())
		}
		// Close MCP module (disconnect all MCP servers)
		if s.mcpModule != nil {
			s.mcpModule.Close()
		}
		// Close agent module(BoltDB handle if any)
		if s.agentsModule != nil {
			s.agentsModule.Close()
		}
		// Stop Golem subsystem (registry + dispatcher + scheduler)
		if s.golemModule != nil {
			s.golemModule.Stop(context.Background())
		}
		// Close the kernel root scope (undoes service/event registrations).
		if s.kernelApp != nil {
			if err := s.kernelApp.Shutdown(context.Background()); err != nil {
				logger.Warn("[Hivemind] kernel app shutdown error: %v", err)
			}
		}
		s.gRPCAPIServer.Stop()
		s.genericAPIServer.Close()
		return nil
	}))
	return preparedAPIServer{s}
}

func (s preparedAPIServer) Run() error {
	go s.gRPCAPIServer.Run()

	// start shutdown managers
	if err := s.gs.Start(); err != nil {
		log.Fatalf("start shutdown manager failed: %s", err.Error())
	}

	return s.genericAPIServer.Run()
}

func buildGenericConfig(cfg *config.Config) (genericConfig *genericapiserver.Config, lastErr error) {
	genericConfig = genericapiserver.NewConfig()
	if lastErr = cfg.GenericServerRunOptions.ApplyTo(genericConfig); lastErr != nil {
		return
	}

	return
}

func buildExtraConfig(cfg *config.Config) (*ExtraConfig, error) {
	return &ExtraConfig{
		Addr:       fmt.Sprintf("%s:%d", cfg.GRPCOptions.BindAddress, cfg.GRPCOptions.BindPort),
		MaxMsgSize: cfg.GRPCOptions.MaxMsgSize,
	}, nil
}

// golemRegistryOrNil safely extracts the Registry from a golem Module,
// returning nil if the module is nil.
func golemRegistryOrNil(m *golem.Module) registry.Registry {
	if m == nil {
		return nil
	}
	return m.Registry
}

// kernelLogger adapts the package-level logger to kernel.Logger, keeping the
// kernel package free of third-party logging dependencies.
type kernelLogger struct{}

func (kernelLogger) Debugf(format string, args ...any) { logger.Debug(format, args...) }
func (kernelLogger) Infof(format string, args ...any)  { logger.Info(format, args...) }
func (kernelLogger) Warnf(format string, args ...any)  { logger.Warn(format, args...) }
func (kernelLogger) Errorf(format string, args ...any) { logger.Error(format, args...) }
