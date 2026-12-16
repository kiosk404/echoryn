package kernel

import "sync"

// serviceEntry stores a provided implementation together with the generation at
// which it was registered. The generation lets a disposer remove only its own
// registration, so a stale disposer can never delete a newer implementation.
type serviceEntry struct {
	impl any
	gen  uint64
}

// ServiceRegistry is a name → implementation map with copy-on-write friendly
// read semantics. It is safe for concurrent use.
type ServiceRegistry struct {
	mu       sync.RWMutex
	services map[string]serviceEntry
	gen      uint64
}

func newServiceRegistry() *ServiceRegistry {
	return &ServiceRegistry{services: make(map[string]serviceEntry)}
}

// Provide registers impl under name and returns a Disposer that removes it.
//
// It fails when name is empty, impl is nil, or name is already taken. The
// returned Disposer is idempotent and only removes the registration it created.
func (r *ServiceRegistry) Provide(name string, impl any) (Disposer, error) {
	if name == "" || impl == nil {
		return nil, ErrInvalidService
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.services[name]; exists {
		return nil, ErrDuplicateService(name)
	}

	r.gen++
	gen := r.gen
	r.services[name] = serviceEntry{impl: impl, gen: gen}

	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if e, ok := r.services[name]; ok && e.gen == gen {
			delete(r.services, name)
		}
	}, nil
}

// Service resolves the implementation registered under name.
func (r *ServiceRegistry) Service(name string) (any, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.services[name]
	if !ok {
		return nil, false
	}
	return e.impl, true
}
