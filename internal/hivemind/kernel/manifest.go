package kernel

import (
	"fmt"
	"sort"
)

// Entry is a single plugin declaration in a manifest. ID is the stable,
// patch-targeting identity; Name selects the registered factory. Enabled
// defaults to true when nil.
type Entry struct {
	ID       string
	Name     string
	Kind     string
	Version  string
	Enabled  *bool
	Provides []string
	Requires []string
	Optional []string
	Config   Config
}

// IsEnabled reports whether the entry is active. A nil Enabled means "true".
func (e Entry) IsEnabled() bool {
	return e.Enabled == nil || *e.Enabled
}

// Manifest is the resolved set of plugins to boot, after base/profile/patch
// merging. Resolve turns it into an ordered, validated slice.
type Manifest struct {
	Version int
	Entries []Entry
}

// Resolve validates the manifest and returns entries in dependency order.
//
// Validation rules (P5: fail loudly at boot):
//   - IDs must be non-empty and unique.
//   - A service may be provided by at most one active plugin.
//   - Every Requires service must be provided by some active plugin.
//   - The Requires graph must be acyclic.
//
// The sort is stable: among plugins that are ready at the same time, original
// manifest order is preserved so boot order is reproducible.
func (m Manifest) Resolve() ([]Entry, error) {
	active := make([]Entry, 0, len(m.Entries))
	byID := make(map[string]Entry, len(m.Entries))
	for _, e := range m.Entries {
		if !e.IsEnabled() {
			continue
		}
		if e.ID == "" {
			return nil, fmt.Errorf("kernel: manifest entry %q has empty id", e.Name)
		}
		if _, dup := byID[e.ID]; dup {
			return nil, fmt.Errorf("kernel: duplicate manifest id %q", e.ID)
		}
		byID[e.ID] = e
		active = append(active, e)
	}

	// service → provider id
	provider := make(map[string]string)
	for _, e := range active {
		for _, svc := range e.Provides {
			if prev, ok := provider[svc]; ok && prev != e.ID {
				return nil, fmt.Errorf("kernel: service %q provided by both %q and %q", svc, prev, e.ID)
			}
			provider[svc] = e.ID
		}
	}

	// Build edges: provider must come before consumer.
	idx := make(map[string]int, len(active))
	indeg := make(map[string]int, len(active))
	consumers := make(map[string][]string)
	for i, e := range active {
		idx[e.ID] = i
		indeg[e.ID] = 0
	}
	for _, e := range active {
		for _, svc := range e.Requires {
			pid, ok := provider[svc]
			if !ok {
				return nil, fmt.Errorf("kernel: plugin %q requires service %q which is not provided", e.ID, svc)
			}
			if pid == e.ID {
				// A plugin listing its own provided service as a requirement is a
				// no-op, not a cycle.
				continue
			}
			consumers[pid] = append(consumers[pid], e.ID)
			indeg[e.ID]++
		}
	}

	// Stable Kahn topological sort: always pick the ready node with the smallest
	// original index.
	ready := make([]string, 0, len(active))
	for _, e := range active {
		if indeg[e.ID] == 0 {
			ready = append(ready, e.ID)
		}
	}
	byIndex := func(s []string) {
		sort.Slice(s, func(i, j int) bool { return idx[s[i]] < idx[s[j]] })
	}
	byIndex(ready)

	order := make([]Entry, 0, len(active))
	for len(ready) > 0 {
		id := ready[0]
		ready = ready[1:]
		order = append(order, byID[id])

		for _, c := range consumers[id] {
			indeg[c]--
			if indeg[c] == 0 {
				ready = append(ready, c)
			}
		}
		byIndex(ready)
	}

	if len(order) != len(active) {
		return nil, fmt.Errorf("kernel: dependency cycle detected (%d of %d plugins resolved)", len(order), len(active))
	}
	return order, nil
}
