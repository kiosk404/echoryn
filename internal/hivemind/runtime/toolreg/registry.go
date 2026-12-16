package toolreg

import (
	"encoding/json"
	"fmt"
	"sync"

	"github.com/kiosk404/echoryn/internal/hivemind/kernel"
)

type entry struct {
	def Definition
	gen uint64
}

// Registry maps tool names to definitions. Registration returns a disposer and
// duplicate names are a composition error, never a silent override: two
// plugins claiming the same tool must be resolved at assembly time.
type Registry struct {
	mu       sync.RWMutex
	entries  map[string]entry
	order    []string
	included []*Registry
	gen      uint64
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{entries: make(map[string]entry)}
}

// Register adds a definition and returns a disposer that removes it.
func (r *Registry) Register(def Definition) (kernel.Disposer, error) {
	if def.Name == "" {
		return nil, fmt.Errorf("toolreg: tool name is empty")
	}
	if def.Execute == nil {
		return nil, fmt.Errorf("toolreg: tool %q has no Execute", def.Name)
	}
	if len(def.Schema) > 0 && !json.Valid(def.Schema) {
		return nil, fmt.Errorf("toolreg: tool %q has invalid JSON schema", def.Name)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.entries[def.Name]; exists {
		return nil, fmt.Errorf("toolreg: tool %q is already registered", def.Name)
	}

	r.gen++
	gen := r.gen
	r.entries[def.Name] = entry{def: def, gen: gen}
	r.order = append(r.order, def.Name)

	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if e, ok := r.entries[def.Name]; ok && e.gen == gen {
			delete(r.entries, def.Name)
			r.removeOrderLocked(def.Name)
		}
	}, nil
}

// Include composes another registry. Local definitions win on name conflicts;
// included definitions are consulted only when no local one matches.
func (r *Registry) Include(other *Registry) kernel.Disposer {
	if other == nil {
		return func() {}
	}
	r.mu.Lock()
	r.included = append(r.included, other)
	idx := len(r.included) - 1
	r.mu.Unlock()

	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if idx < len(r.included) {
			r.included[idx] = nil
		}
	}
}

// Get resolves a tool by name, local first, then included registries.
func (r *Registry) Get(name string) (Definition, bool) {
	return r.get(name, map[*Registry]bool{})
}

func (r *Registry) get(name string, seen map[*Registry]bool) (Definition, bool) {
	if r == nil || seen[r] {
		return Definition{}, false
	}
	seen[r] = true

	r.mu.RLock()
	e, ok := r.entries[name]
	included := snapshotIncluded(r.included)
	r.mu.RUnlock()

	if ok {
		return e.def, true
	}
	for _, other := range included {
		if def, found := other.get(name, seen); found {
			return def, true
		}
	}
	return Definition{}, false
}

// All returns every visible definition: local ones in registration order, then
// included ones whose names are not already present.
func (r *Registry) All() []Definition {
	return r.all(map[*Registry]bool{})
}

func (r *Registry) all(seenRegistry map[*Registry]bool) []Definition {
	if r == nil || seenRegistry[r] {
		return nil
	}
	seenRegistry[r] = true

	r.mu.RLock()
	out := make([]Definition, 0, len(r.order))
	names := map[string]bool{}
	for _, name := range r.order {
		if e, ok := r.entries[name]; ok {
			out = append(out, e.def)
			names[name] = true
		}
	}
	included := snapshotIncluded(r.included)
	r.mu.RUnlock()

	for _, other := range included {
		for _, def := range other.all(seenRegistry) {
			if names[def.Name] {
				continue
			}
			names[def.Name] = true
			out = append(out, def)
		}
	}
	return out
}

// Names returns the names visible from this registry.
func (r *Registry) Names() []string {
	defs := r.All()
	names := make([]string, len(defs))
	for i, d := range defs {
		names[i] = d.Name
	}
	return names
}

// Len returns the number of locally registered tools.
func (r *Registry) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.entries)
}

func (r *Registry) removeOrderLocked(name string) {
	for i, n := range r.order {
		if n == name {
			r.order = append(r.order[:i], r.order[i+1:]...)
			return
		}
	}
}

func snapshotIncluded(in []*Registry) []*Registry {
	out := make([]*Registry, 0, len(in))
	for _, reg := range in {
		if reg != nil {
			out = append(out, reg)
		}
	}
	return out
}
