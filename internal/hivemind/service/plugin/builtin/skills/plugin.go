// Package skills provides the skills built-in plugin for Hivemind.
//
// The plugin owns skill discovery (three-source loader + fsnotify hot reload)
// and exposes the resulting catalog to the agent runtime through Eino's ADK
// skills middleware (github.com/cloudwego/eino/adk/middlewares/skill):
//   - registryBackend adapts pkg/skills.Registry to skill.Backend
//   - skill.New injects skill guidance into the system prompt and registers
//     the view_skill tool for on-demand loading
//
// Three-source loading (priority: Project > Hivemind > Golem) is unchanged and
// still powers the /v1/skills API used by clients.
//
// Semantic design:
//   - Hivemind Skills provide decision knowledge and workflow guidance.
//     The Agent loads them via view_skill, then follows the instructions
//     within — which may involve tool calls, Golem orchestration, LLM
//     reasoning, or any combination thereof.
//   - Golem Skills describe WHAT a specific node can execute.
//     They are reported by Golem nodes and used by the Scheduler for node
//     selection. Agent interacts with them via cluster_dispatch_task /
//     cluster_execute_skill.
package skills

import (
	"context"
	"fmt"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/adk/middlewares/skill"
	"github.com/kiosk404/echoryn/internal/hivemind/service/plugin"
	"github.com/kiosk404/echoryn/pkg/logger"
	pkgskills "github.com/kiosk404/echoryn/pkg/skills"
)

const (
	// PluginName is the unique identifier for this plugin.
	PluginName = "skills"

	// Kind marks this as a "general" plugin (no slot exclusion).
	Kind = "general"

	// SkillToolName is the ADK skill tool name. Kept as "view_skill" so that
	// existing tool policy configs and client renderers keep working.
	SkillToolName = "view_skill"
)

// PluginDefinition returns the static metadata for this plugin.
func PluginDefinition() plugin.Definition {
	return plugin.Definition{
		ID:          PluginName,
		Name:        "Skills",
		Kind:        Kind,
		Description: "Bridges file-system skills (SKILL.md) to the Agent runtime via Eino ADK skills middleware with three-source loading (Hivemind + Golem + Project) and hot reload",
	}
}

// Config holds the configuration for the skills plugin.
type Config struct {
	Enabled bool `json:"enabled"`

	// GlobalSkillsDir overrides the Golem-level global skills directory.
	// Default: paths.ResolveGolemSkillsDir() (~/.echoryn/golem/skills)
	GlobalSkillsDir string `json:"global_skills_dir,omitempty"`

	// HivemindSkillsDir overrides the Hivemind-level decision skills directory.
	// Default: paths.ResolveHivemindSkillsDir() (~/.echoryn/skills)
	// Set to empty string to disable Hivemind skills loading.
	HivemindSkillsDir string `json:"hivemind_skills_dir,omitempty"`

	// ProjectSkillsDir overrides the project-level skills directory.
	// Default: .echoryn/skills
	ProjectSkillsDir string `json:"project_skills_dir,omitempty"`

	// HotReload enables automatic file watching (fsnotify).
	// Default: true
	HotReload bool `json:"hot_reload"`
}

// DefaultConfig returns the default configuration.
func DefaultConfig() *Config {
	return &Config{
		Enabled:   true,
		HotReload: true,
	}
}

// skillsPlugin is the runtime instance of the skills plugin.
type skillsPlugin struct {
	cfg        *Config
	registry   *pkgskills.Registry
	runtimeAPI plugin.RuntimeAPI
}

// Factory is the PluginFactory for skills.
func Factory(args plugin.PluginArgs, handle plugin.Handle) (plugin.Plugin, error) {
	cfg := DefaultConfig()
	if c, ok := args["config"].(*Config); ok && c != nil {
		cfg = c
	}

	var runtimeAPI plugin.RuntimeAPI
	if handle != nil {
		runtimeAPI = handle.RuntimeAPI()
	}

	if !cfg.Enabled {
		logger.Info("[skills] plugin disabled via config")
		return &skillsPlugin{cfg: cfg, runtimeAPI: runtimeAPI}, nil
	}

	// Build Loader options from config.
	loaderOpts := buildLoaderOptions(cfg)
	loader := pkgskills.NewLoader(loaderOpts...)

	// Create Registry with optional hot-reload.
	var regOpts []pkgskills.RegistryOption
	if cfg.HotReload {
		regOpts = append(regOpts, pkgskills.WithAutoWatch(true))
	}
	registry := pkgskills.NewRegistry(loader, regOpts...)

	// Initialize: scan directories, load metadata.
	if err := registry.Initialize(context.Background()); err != nil {
		return nil, fmt.Errorf("failed to initialize skills registry: %w", err)
	}

	logger.Info("[skills] initialized with %d skill(s) (golem=%s, hivemind=%s, project=%s)",
		registry.Count(), loader.GlobalDir(), loader.HivemindDir(), loader.ProjectDir())

	return &skillsPlugin{
		cfg:        cfg,
		registry:   registry,
		runtimeAPI: runtimeAPI,
	}, nil
}

// buildLoaderOptions constructs LoaderOptions from the plugin Config.
func buildLoaderOptions(cfg *Config) []pkgskills.LoaderOption {
	var opts []pkgskills.LoaderOption

	if cfg.GlobalSkillsDir != "" {
		opts = append(opts, pkgskills.WithGlobalSkillsDir(cfg.GlobalSkillsDir))
	}
	if cfg.HivemindSkillsDir != "" {
		opts = append(opts, pkgskills.WithHivemindSkillsDir(cfg.HivemindSkillsDir))
	}
	if cfg.ProjectSkillsDir != "" {
		opts = append(opts, pkgskills.WithProjectSkillsDir(cfg.ProjectSkillsDir))
	} else {
		// Default project skills dir for Hivemind: .echoryn/golem/skills (relative to CWD).
		opts = append(opts, pkgskills.WithProjectSkillsDir(".echoryn/golem/skills"))
	}

	return opts
}

func (p *skillsPlugin) Name() string { return PluginName }

// SkillsRegistry returns the underlying skills registry (if initialized).
// This is used by InfoHandler to query skills metadata without importing
// internal plugin types. The router discovers this via interface assertion.
func (p *skillsPlugin) SkillsRegistry() *pkgskills.Registry {
	return p.registry
}

// --- ADKMiddlewareProvider interface ---

// AgentMiddlewares contributes the Eino ADK skills middleware, which injects
// skill guidance into the agent instruction and exposes the view_skill tool.
//
// When the AgentHub / ModelHub services are available, they are wired into the
// skill config so that frontmatter `context: fork` / `agent` / `model` actually
// route execution (fork to a named sub-agent, optionally with a model override).
func (p *skillsPlugin) AgentMiddlewares(ctx context.Context) ([]adk.ChatModelAgentMiddleware, error) {
	if !p.cfg.Enabled || p.registry == nil || p.registry.Count() == 0 {
		return nil, nil
	}

	skillCfg := &skill.Config{
		Backend:       &registryBackend{registry: p.registry},
		SkillToolName: strPtr(SkillToolName),
	}

	if p.runtimeAPI != nil {
		ctx := p.runtimeAPI.Context()
		if v, ok := ctx.Service("agent-hub"); ok {
			if hub, ok := v.(skill.AgentHub); ok {
				skillCfg.AgentHub = hub
			}
		}
		if v, ok := ctx.Service("model-hub"); ok {
			if hub, ok := v.(skill.ModelHub); ok {
				skillCfg.ModelHub = hub
			}
		}
	}

	mw, err := skill.NewMiddleware(ctx, skillCfg)
	if err != nil {
		return nil, fmt.Errorf("failed to build skills middleware: %w", err)
	}

	return []adk.ChatModelAgentMiddleware{mw}, nil
}

// --- LifecyclePlugin interface ---

// Start is a no-op (the watcher is started during Factory).
func (p *skillsPlugin) Start(_ context.Context) error {
	return nil
}

// Stop shuts down the file watcher if active.
func (p *skillsPlugin) Stop(_ context.Context) error {
	if p.registry != nil {
		return p.registry.StopWatching()
	}
	return nil
}

// --- skill.Backend adapter ---

// registryBackend adapts pkg/skills.Registry to the eino skill middleware's
// Backend interface.
type registryBackend struct {
	registry *pkgskills.Registry
}

var _ skill.Backend = (*registryBackend)(nil)

// List returns the lightweight catalog (name + description) of all skills.
func (b *registryBackend) List(_ context.Context) ([]skill.FrontMatter, error) {
	metadata := b.registry.GetMetadata()
	out := make([]skill.FrontMatter, 0, len(metadata))
	for _, m := range metadata {
		out = append(out, skill.FrontMatter{
			Name:        m.Name,
			Description: m.Description,
			Context:     skill.ContextMode(m.Context),
			Agent:       m.Agent,
			Model:       m.Model,
		})
	}
	return out, nil
}

// Get loads a skill's full content by name.
func (b *registryBackend) Get(ctx context.Context, name string) (skill.Skill, error) {
	sk, err := b.registry.Get(ctx, name)
	if err != nil {
		return skill.Skill{}, err
	}

	content, err := b.registry.GetContent(ctx, name)
	if err != nil {
		return skill.Skill{}, fmt.Errorf("failed to load skill content: %w", err)
	}

	return skill.Skill{
		FrontMatter: skill.FrontMatter{
			Name:        sk.Name,
			Description: sk.Description,
			Context:     skill.ContextMode(sk.Context),
			Agent:       sk.Agent,
			Model:       sk.Model,
		},
		Content:       content,
		BaseDirectory: sk.Path,
	}, nil
}

func strPtr(s string) *string { return &s }

// Compile-time interface checks.
var (
	_ plugin.Plugin                = (*skillsPlugin)(nil)
	_ plugin.LifecyclePlugin       = (*skillsPlugin)(nil)
	_ plugin.ADKMiddlewareProvider = (*skillsPlugin)(nil)
)
