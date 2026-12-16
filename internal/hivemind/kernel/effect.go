package kernel

import "sync"

// Disposer undoes a single registration. It must be idempotent.
type Disposer func()

// Scope owns a set of Disposers and rolls them back in reverse order.
//
// Scopes form a tree: a plugin that opens a per-session scope registers its
// session-scoped listeners there, and closing the session scope tears down all
// of them without touching the root scope. Closing a scope closes its children
// first, then runs its own effects in reverse registration order.
type Scope struct {
	key      string
	parent   *Scope
	mu       sync.Mutex
	children []*Scope
	effects  []Disposer
	closed   bool
}

func newScope(key string, parent *Scope) *Scope {
	return &Scope{key: key, parent: parent}
}

// Key returns the scope's key (e.g. "root", "session:abc").
func (s *Scope) Key() string { return s.key }

// Parent returns the parent scope, or nil for the root scope.
func (s *Scope) Parent() *Scope { return s.parent }

// Add appends a disposer to the scope. If the scope has already been closed the
// disposer runs immediately, so late registrations never leak.
func (s *Scope) Add(d Disposer) {
	if d == nil {
		return
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		d()
		return
	}
	s.effects = append(s.effects, d)
	s.mu.Unlock()
}

// Child creates a scope nested under s.
func (s *Scope) Child(key string) *Scope {
	c := newScope(key, s)

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		// Parent already closed; the child is born closed.
		_ = c.Close()
		return c
	}
	s.children = append(s.children, c)
	s.mu.Unlock()

	return c
}

// Close tears down the scope: it closes children first, then runs its own
// disposers in reverse order. Close is idempotent and safe to call concurrently.
func (s *Scope) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	children := s.children
	s.children = nil
	effects := s.effects
	s.effects = nil
	s.mu.Unlock()

	var firstErr error
	for i := len(children) - 1; i >= 0; i-- {
		if err := children[i].Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for i := len(effects) - 1; i >= 0; i-- {
		effects[i]()
	}

	return firstErr
}
