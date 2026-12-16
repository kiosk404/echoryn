package kernel

import "sync"

// ScopeRegistry hands out named child scopes and tears them down on release.
//
// It is the primitive behind per-session / per-agent lifecycle isolation: a
// consumer acquires a scope for a session, registers listeners on it, and when
// the session ends it releases the scope, disposing every registration made
// through it at once. Scopes are reference-counted so concurrent runs of the
// same session share one scope; the last Release closes it.
type ScopeRegistry struct {
	mu     sync.Mutex
	root   Context
	scopes map[string]*scopeRef
}

type scopeRef struct {
	ctx Context
	ref int
}

// NewScopeRegistry creates a registry whose scopes are children of root.
func NewScopeRegistry(root Context) *ScopeRegistry {
	return &ScopeRegistry{
		root:   root,
		scopes: make(map[string]*scopeRef),
	}
}

// Acquire returns the child scope for key, creating it on first use. Every
// Acquire must be paired with a Release; the scope is closed when its last
// reference is released.
func (r *ScopeRegistry) Acquire(key string) Context {
	r.mu.Lock()
	defer r.mu.Unlock()

	ref, ok := r.scopes[key]
	if !ok {
		ref = &scopeRef{ctx: r.root.Child(key)}
		r.scopes[key] = ref
	}
	ref.ref++
	return ref.ctx
}

// Release drops one reference to key. It returns true when this call closed the
// scope (refcount reached zero). Releasing an unknown key is a no-op.
func (r *ScopeRegistry) Release(key string) bool {
	r.mu.Lock()
	ref, ok := r.scopes[key]
	if !ok {
		r.mu.Unlock()
		return false
	}
	ref.ref--
	if ref.ref > 0 {
		r.mu.Unlock()
		return false
	}
	delete(r.scopes, key)
	r.mu.Unlock()

	_ = ref.ctx.Close()
	return true
}

// Active returns the number of live keys (diagnostics/tests).
func (r *ScopeRegistry) Active() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.scopes)
}

// Close disposes every live scope. Used at shutdown.
func (r *ScopeRegistry) Close() error {
	r.mu.Lock()
	scopes := r.scopes
	r.scopes = make(map[string]*scopeRef)
	r.mu.Unlock()

	var firstErr error
	for _, ref := range scopes {
		if err := ref.ctx.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
