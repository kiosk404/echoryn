package kernel

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
)

func TestScopeRegistryAcquireRelease(t *testing.T) {
	root := NewContext()
	reg := NewScopeRegistry(root)

	sctx := reg.Acquire("session:1")
	var fired int32
	sctx.On("turn/end", func(context.Context, Event) error {
		atomic.AddInt32(&fired, 1)
		return nil
	})

	// Listener lives on the child scope; emitting through root reaches it.
	root.Emit(context.Background(), "turn/end", nil)
	if atomic.LoadInt32(&fired) != 1 {
		t.Fatalf("listener fired %d times, want 1", fired)
	}

	// Release closes the scope and disposes the listener.
	if !reg.Release("session:1") {
		t.Fatal("Release should report scope closed")
	}
	root.Emit(context.Background(), "turn/end", nil)
	if atomic.LoadInt32(&fired) != 1 {
		t.Fatalf("listener fired after release: %d, want 1", fired)
	}
}

func TestScopeRegistryRefCount(t *testing.T) {
	root := NewContext()
	reg := NewScopeRegistry(root)

	a := reg.Acquire("s")
	b := reg.Acquire("s")
	if a != b {
		t.Fatal("Acquire returned different contexts for the same key")
	}
	if reg.Active() != 1 {
		t.Fatalf("Active() = %d, want 1", reg.Active())
	}

	if reg.Release("s") {
		t.Fatal("first Release must not close (refcount > 0)")
	}
	if !reg.Release("s") {
		t.Fatal("second Release must close the scope")
	}
	if reg.Active() != 0 {
		t.Fatalf("Active() = %d, want 0", reg.Active())
	}
}

func TestScopeRegistryReleaseUnknown(t *testing.T) {
	reg := NewScopeRegistry(NewContext())
	if reg.Release("ghost") {
		t.Fatal("releasing unknown key must be a no-op")
	}
}

func TestScopeRegistryCloseAll(t *testing.T) {
	root := NewContext()
	reg := NewScopeRegistry(root)

	var n int32
	for _, k := range []string{"a", "b", "c"} {
		reg.Acquire(k).On("e", func(context.Context, Event) error {
			atomic.AddInt32(&n, 1)
			return nil
		})
	}
	if err := reg.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if reg.Active() != 0 {
		t.Fatalf("Active() after Close = %d, want 0", reg.Active())
	}
	root.Emit(context.Background(), "e", nil)
	if atomic.LoadInt32(&n) != 0 {
		t.Fatalf("listeners still fired after Close: %d", n)
	}
}

func TestScopeRegistryConcurrent(t *testing.T) {
	reg := NewScopeRegistry(NewContext())

	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			reg.Acquire("shared")
			reg.Release("shared")
		}()
	}
	wg.Wait()
	if reg.Active() != 0 {
		t.Fatalf("Active() = %d after concurrent acquire/release, want 0", reg.Active())
	}
}
