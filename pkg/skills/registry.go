package skills

import (
	"context"
	"fmt"
	"sync"

	"github.com/kiosk404/echoryn/pkg/logger"
)

// Registry manages loaded skills and provides lookup functionality.
type Registry struct {
	mu        sync.RWMutex
	skills    map[string]*Skill
	metadata  []SkillMetadata
	loader    *Loader
	watcher   *Watcher
	autoWatch bool
}

// RegistryOption configures the Registry.
type RegistryOption func(*Registry)

// WithAutoWatch enables automatic file watching after Initialize.
// When enabled, the registry will automatically reload when SKILL.md files change.
func WithAutoWatch(enabled bool) RegistryOption {
	return func(r *Registry) {
		r.autoWatch = enabled
	}
}

// NewRegistry creates a new skills registry.
func NewRegistry(loader *Loader, opts ...RegistryOption) *Registry {
	r := &Registry{
		skills: make(map[string]*Skill),
		loader: loader,
	}

	for _, opt := range opts {
		opt(r)
	}

	return r
}

// Initialize loads all skill metadata from configured directories.
func (r *Registry) Initialize(ctx context.Context) error {
	r.mu.Lock()

	metadata, err := r.loader.LoadMetadataOnly(ctx)
	if err != nil {
		r.mu.Unlock()
		return fmt.Errorf("failed to load skill metadata: %w", err)
	}
	r.metadata = metadata
	r.skills = make(map[string]*Skill) // clear cache

	r.mu.Unlock()

	// Start watching if autoWatch is enabled.
	if r.autoWatch && r.watcher == nil {
		if err := r.StartWatching(ctx); err != nil {
			logger.WarnX(logModule, "failed to start auto-watch: %v", err)
		}
	}

	logger.InfoX(logModule, "initialized %d skill(s)", len(metadata))
	return nil
}

// StartWatching begins monitoring skill directories for changes.
// Watches all configured directories: Golem(golabl), Hivemind (if enabled)
func (r *Registry) StartWatching(ctx context.Context) error {
	if r.watcher != nil {
		return fmt.Errorf("watcher already started")
	}

	dirs := []string{r.loader.GlobalDir(), r.loader.ProjectDir()}
	if hd := r.loader.HivemindDir(); hd != "" {
		dirs = append(dirs, hd)
	}
	watcher, err := NewWatcher(r, dirs)
	if err != nil {
		return err
	}

	r.watcher = watcher
	return watcher.Start(ctx)
}

// StopWatching stops monitoring skill directories.
func (r *Registry) StopWatching() error {
	if r.watcher == nil {
		return nil
	}

	err := r.watcher.Stop()
	r.watcher = nil
	return err
}

// Get retrieves a skill by name, loading it on demand if needed.
func (r *Registry) Get(ctx context.Context, name string) (*Skill, error) {
	r.mu.RLock()
	skill, exists := r.skills[name]
	r.mu.RUnlock()

	if exists {
		return skill, nil
	}

	// Load on demand.
	skill, err := r.loader.LoadSkill(ctx, name)
	if err != nil {
		return nil, err
	}

	r.mu.Lock()
	r.skills[name] = skill
	r.mu.Unlock()

	return skill, nil
}

// GetContent retrieves the full content of a skill.
func (r *Registry) GetContent(ctx context.Context, name string) (string, error) {
	skill, err := r.Get(ctx, name)
	if err != nil {
		return "", err
	}

	return r.loader.LoadSkillContent(ctx, skill)
}

// GetMetadata returns all loaded skill metadata.
func (r *Registry) GetMetadata() []SkillMetadata {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.metadata
}

// Reload refreshes the registry with updated skills from disk.
func (r *Registry) Reload(ctx context.Context) error {
	return r.Initialize(ctx)
}

// Count returns the number of registered skills.
func (r *Registry) Count() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.metadata)
}
