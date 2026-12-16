package hivemind

import (
	"context"
	"fmt"

	"github.com/kiosk404/echoryn/internal/hivemind/config"
	"github.com/kiosk404/echoryn/internal/hivemind/kernel"
	"github.com/kiosk404/echoryn/pkg/logger"
)

// initPlugin adapts an InitFunc into a kernel.Plugin. Each initializer resolves
// its inputs from and publishes its outputs to the kernel context; there is no
// shared Dependencies bag.
type initPlugin struct {
	name string
	fn   InitFunc
}

func (p *initPlugin) Name() string { return p.name }

func (p *initPlugin) Init(ctx kernel.Context) error { return p.fn(ctx) }

// kernelFactories builds the name → factory map consumed by kernel.Boot. Each
// factory wraps one initializer; ordering and enable/disable are driven by the
// manifest, not by registration order.
func kernelFactories(cfg *config.Config) map[string]kernel.Factory {
	specs := []struct {
		name string
		fn   InitFunc
	}{
		{"infrastructure", InitInfrastructure(cfg)},
		{"golem", InitGolem()},
		{"llm", InitLLM()},
		{"mcp", InitMCP()},
		{"plugin-framework", InitPluginFramework()},
		{"loop", InitLoop()},
		{"agents", InitAgents()},
		{"plugin-lifecycle", InitPluginLifecycle()},
	}

	out := make(map[string]kernel.Factory, len(specs))
	for _, s := range specs {
		s := s
		out[s.name] = func(kernel.Context, kernel.Config) (kernel.Plugin, error) {
			return &initPlugin{name: s.name, fn: s.fn}, nil
		}
	}
	return out
}

// createAPIServerKernel boots the server through the kernel plugin tree.
func createAPIServerKernel(cfg *config.Config) (*apiServer, error) {
	manifest, err := config.LoadManifest(cfg.Profile, cfg.ConfigDir)
	if err != nil {
		return nil, fmt.Errorf("hivemind: load manifest: %w", err)
	}

	app, err := kernel.Boot(context.Background(), manifest, kernelFactories(cfg))
	if err != nil {
		return nil, fmt.Errorf("hivemind: kernel boot: %w", err)
	}

	logger.Info("[Hivemind] kernel boot complete: %d plugins (profile=%s)", len(app.Order()), cfg.Profile)
	return apiServerFromContext(app.Context(), app)
}

// dumpConfig prints the resolved plugin tree for the configured profile.
func dumpConfig(cfg *config.Config) error {
	configDir, err := config.ResolveConfigDir(cfg.ConfigDir)
	if err != nil {
		return err
	}
	manifest, err := config.LoadManifest(cfg.Profile, configDir)
	if err != nil {
		return err
	}
	resolved, err := manifest.Resolve()
	if err != nil {
		return err
	}

	fmt.Printf("profile: %s (config-dir: %s)\n", cfg.Profile, configDir)
	fmt.Printf("plugins: %d\n", len(resolved))
	for i, e := range resolved {
		fmt.Printf("  %2d. %-20s name=%-20s provides=%v requires=%v\n",
			i+1, e.ID, e.Name, e.Provides, e.Requires)
	}
	return nil
}
