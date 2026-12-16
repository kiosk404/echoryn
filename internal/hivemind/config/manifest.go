package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/kiosk404/echoryn/internal/hivemind/kernel"
	"gopkg.in/yaml.v3"
)

// manifestFile is the on-disk shape of a single manifest layer (base, profile,
// or patch).
type manifestFile struct {
	Version int           `yaml:"version" json:"version"`
	Extends string        `yaml:"extends" json:"extends"`
	Plugins []pluginEntry `yaml:"plugins" json:"plugins"`
}

// pluginEntry is one plugin declaration in a manifest layer.
type pluginEntry struct {
	ID       string         `yaml:"id" json:"id"`
	Name     string         `yaml:"name" json:"name"`
	Kind     string         `yaml:"kind" json:"kind"`
	Version  string         `yaml:"version" json:"version"`
	Enabled  *bool          `yaml:"enabled" json:"enabled"`
	Provides []string       `yaml:"provides" json:"provides"`
	Requires []string       `yaml:"requires" json:"requires"`
	Optional []string       `yaml:"optional" json:"optional"`
	Config   map[string]any `yaml:"config" json:"config"`
}

// LoadManifest merges base + profile + patch layers from configDir into a
// kernel.Manifest ready for kernel.Boot.
//
// Precedence is base < profile < patches (sorted by filename). Profile layers may
// introduce new plugin IDs; patch layers may only override existing ones.
func LoadManifest(profile, configDir string) (kernel.Manifest, error) {
	resolvedDir, err := ResolveConfigDir(configDir)
	if err != nil {
		return kernel.Manifest{}, err
	}
	configDir = resolvedDir

	basePath := filepath.Join(configDir, "base.yaml")
	base, err := readManifestFile(basePath)
	if err != nil {
		return kernel.Manifest{}, fmt.Errorf("config: load base manifest: %w", err)
	}

	merged := base.Plugins

	if profile != "" {
		profPath := filepath.Join(configDir, "profiles", profile+".yaml")
		prof, err := readManifestFile(profPath)
		switch {
		case err == nil:
			merged, err = mergeEntries(merged, prof.Plugins, true)
			if err != nil {
				return kernel.Manifest{}, fmt.Errorf("config: profile %q: %w", profile, err)
			}
		case os.IsNotExist(err):
			return kernel.Manifest{}, fmt.Errorf("config: profile %q not found at %s", profile, profPath)
		default:
			return kernel.Manifest{}, fmt.Errorf("config: load profile %q: %w", profile, err)
		}
	}

	patches, err := filepath.Glob(filepath.Join(configDir, "patches", "*.yaml"))
	if err != nil {
		return kernel.Manifest{}, fmt.Errorf("config: list patches: %w", err)
	}
	sort.Strings(patches)
	for _, p := range patches {
		pf, err := readManifestFile(p)
		if err != nil {
			return kernel.Manifest{}, fmt.Errorf("config: load patch %s: %w", p, err)
		}
		merged, err = mergeEntries(merged, pf.Plugins, false)
		if err != nil {
			return kernel.Manifest{}, fmt.Errorf("config: patch %s: %w", p, err)
		}
	}

	return kernel.Manifest{Version: base.Version, Entries: toKernelEntries(merged)}, nil
}

func readManifestFile(path string) (manifestFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return manifestFile{}, err
	}
	var mf manifestFile
	if err := yaml.Unmarshal(data, &mf); err != nil {
		return manifestFile{}, fmt.Errorf("parse %s: %w", path, err)
	}
	return mf, nil
}

// mergeEntries overlays patch entries onto base by ID. When allowAdd is false,
// an overlay entry whose ID is not present in base is an error (a patch must
// target an existing plugin).
func mergeEntries(base, overlay []pluginEntry, allowAdd bool) ([]pluginEntry, error) {
	pos := make(map[string]int, len(base))
	for i, e := range base {
		pos[e.ID] = i
	}

	out := make([]pluginEntry, len(base))
	copy(out, base)
	removed := make(map[int]bool)

	for _, o := range overlay {
		i, ok := pos[o.ID]
		if !ok {
			if !allowAdd {
				return nil, fmt.Errorf("references unknown plugin id %q", o.ID)
			}
			pos[o.ID] = len(out)
			out = append(out, o)
			continue
		}
		merged, drop := mergeEntry(out[i], o)
		if drop {
			removed[i] = true
			continue
		}
		out[i] = merged
	}

	result := make([]pluginEntry, 0, len(out))
	for i, e := range out {
		if !removed[i] {
			result = append(result, e)
		}
	}
	return result, nil
}

// mergeEntry applies a single overlay onto a base entry. It returns drop=true
// when the overlay disables the plugin (enabled: false).
func mergeEntry(base, over pluginEntry) (pluginEntry, bool) {
	if over.Enabled != nil && !*over.Enabled {
		return base, true
	}

	out := base
	if over.Name != "" {
		out.Name = over.Name
	}
	if over.Kind != "" {
		out.Kind = over.Kind
	}
	if over.Version != "" {
		out.Version = over.Version
	}
	if over.Enabled != nil {
		out.Enabled = over.Enabled
	}
	if over.Provides != nil {
		out.Provides = over.Provides
	}
	if over.Requires != nil {
		out.Requires = over.Requires
	}
	if over.Optional != nil {
		out.Optional = over.Optional
	}
	// Config is replaced wholesale, never deep-merged.
	if over.Config != nil {
		out.Config = over.Config
	}
	return out, false
}

func toKernelEntries(entries []pluginEntry) []kernel.Entry {
	out := make([]kernel.Entry, len(entries))
	for i, e := range entries {
		out[i] = kernel.Entry{
			ID:       e.ID,
			Name:     e.Name,
			Kind:     e.Kind,
			Version:  e.Version,
			Enabled:  e.Enabled,
			Provides: e.Provides,
			Requires: e.Requires,
			Optional: e.Optional,
			Config:   kernel.Config(e.Config),
		}
	}
	return out
}
