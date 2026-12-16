package kernel

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestProvideAndService(t *testing.T) {
	ctx := NewContext()

	impl := struct{ name string }{name: "llm"}
	d, err := ctx.Provide("llm", impl)
	if err != nil {
		t.Fatalf("Provide: %v", err)
	}
	if d == nil {
		t.Fatal("Provide returned nil disposer")
	}

	got, ok := ctx.Service("llm")
	if !ok {
		t.Fatal("Service: expected llm to be present")
	}
	if got.(struct{ name string }).name != "llm" {
		t.Fatalf("Service returned %v", got)
	}

	// Unregister.
	d()
	if _, ok := ctx.Service("llm"); ok {
		t.Fatal("Service: expected llm to be removed after dispose")
	}
}

func TestProvideDuplicate(t *testing.T) {
	ctx := NewContext()
	if _, err := ctx.Provide("a", 1); err != nil {
		t.Fatalf("first Provide: %v", err)
	}
	if _, err := ctx.Provide("a", 2); err == nil {
		t.Fatal("expected duplicate Provide to fail")
	}
}

func TestProvideInvalid(t *testing.T) {
	ctx := NewContext()
	if _, err := ctx.Provide("", 1); !errors.Is(err, ErrInvalidService) {
		t.Fatalf("empty name: got %v, want ErrInvalidService", err)
	}
	if _, err := ctx.Provide("x", nil); !errors.Is(err, ErrInvalidService) {
		t.Fatalf("nil impl: got %v, want ErrInvalidService", err)
	}
}

func TestDisposerIdempotentAndStaleSafe(t *testing.T) {
	ctx := NewContext()

	d1, err := ctx.Provide("svc", "one")
	if err != nil {
		t.Fatalf("Provide: %v", err)
	}
	d1()
	d1() // idempotent, must not panic

	// Re-register a new impl, then fire the stale disposer: it must not remove
	// the new registration.
	if _, err := ctx.Provide("svc", "two"); err != nil {
		t.Fatalf("re-Provide: %v", err)
	}
	d1()
	got, ok := ctx.Service("svc")
	if !ok || got != "two" {
		t.Fatalf("stale disposer removed new registration: ok=%v got=%v", ok, got)
	}
}

func TestOnAndEmit(t *testing.T) {
	ctx := NewContext()
	bg := context.Background()

	var count int32
	d := ctx.On("turn/start", func(_ context.Context, e Event) error {
		atomic.AddInt32(&count, 1)
		if e.Name != "turn/start" {
			t.Errorf("event name = %q", e.Name)
		}
		if e.Time.IsZero() {
			t.Error("event time not set")
		}
		return nil
	})

	ctx.Emit(bg, "turn/start", "payload")
	ctx.Emit(bg, "turn/start", "payload")
	if got := atomic.LoadInt32(&count); got != 2 {
		t.Fatalf("handler called %d times, want 2", got)
	}

	d()
	ctx.Emit(bg, "turn/start", "payload")
	if got := atomic.LoadInt32(&count); got != 2 {
		t.Fatalf("handler called after dispose: %d, want 2", got)
	}
}

func TestEmitSwallowsErrors(t *testing.T) {
	ctx := NewContext()
	bg := context.Background()

	var second int32
	ctx.On("e", func(context.Context, Event) error { return errors.New("boom") })
	ctx.On("e", func(context.Context, Event) error {
		atomic.AddInt32(&second, 1)
		return nil
	})

	// Emit must not panic and must still call the second handler.
	ctx.Emit(bg, "e", nil)
	if atomic.LoadInt32(&second) != 1 {
		t.Fatal("Emit stopped at first error; expected all handlers to run")
	}
}

func TestSerialOrderAndShortCircuit(t *testing.T) {
	ctx := NewContext()
	bg := context.Background()

	var order []int
	boom := errors.New("boom")

	ctx.On("s", func(context.Context, Event) error {
		order = append(order, 1)
		return nil
	})
	ctx.On("s", func(context.Context, Event) error {
		order = append(order, 2)
		return boom
	})
	ctx.On("s", func(context.Context, Event) error {
		order = append(order, 3)
		return nil
	})

	err := ctx.Serial(bg, "s", nil)
	if !errors.Is(err, boom) {
		t.Fatalf("Serial error = %v, want boom", err)
	}
	if len(order) != 2 || order[0] != 1 || order[1] != 2 {
		t.Fatalf("Serial order = %v, want [1 2]", order)
	}
}

func TestWaterfallChain(t *testing.T) {
	ctx := NewContext()
	bg := context.Background()

	var order []string
	ctx.OnWaterfall("w", func(_ context.Context, _ Event, next func() (any, error)) (any, error) {
		order = append(order, "a")
		v, err := next()
		return v, err
	})
	ctx.OnWaterfall("w", func(_ context.Context, _ Event, next func() (any, error)) (any, error) {
		order = append(order, "b")
		return next()
	})

	got, err := ctx.Waterfall(bg, "w", nil, func() (any, error) {
		order = append(order, "end")
		return "done", nil
	})
	if err != nil {
		t.Fatalf("Waterfall: %v", err)
	}
	if got != "done" {
		t.Fatalf("Waterfall result = %v, want done", got)
	}
	want := []string{"a", "b", "end"}
	if len(order) != len(want) {
		t.Fatalf("order = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order = %v, want %v", order, want)
		}
	}
}

func TestWaterfallShortCircuit(t *testing.T) {
	ctx := NewContext()
	bg := context.Background()

	boom := errors.New("stop")
	ctx.OnWaterfall("w", func(context.Context, Event, func() (any, error)) (any, error) {
		return nil, boom
	})

	reachedEnd := false
	_, err := ctx.Waterfall(bg, "w", nil, func() (any, error) {
		reachedEnd = true
		return nil, nil
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Waterfall error = %v, want boom", err)
	}
	if reachedEnd {
		t.Fatal("Waterfall continued after handler returned error")
	}
}

func TestWaterfallNilNext(t *testing.T) {
	ctx := NewContext()
	got, err := ctx.Waterfall(context.Background(), "empty", nil, nil)
	if err != nil {
		t.Fatalf("Waterfall nil next: %v", err)
	}
	if got != nil {
		t.Fatalf("Waterfall nil next = %v, want nil", got)
	}
}

func TestScopeReverseOrder(t *testing.T) {
	s := newScope("root", nil)
	var order []int
	s.Add(func() { order = append(order, 1) })
	s.Add(func() { order = append(order, 2) })
	s.Add(func() { order = append(order, 3) })

	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	want := []int{3, 2, 1}
	if len(order) != len(want) {
		t.Fatalf("order = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order = %v, want %v", order, want)
		}
	}
}

func TestScopeCloseIdempotent(t *testing.T) {
	s := newScope("root", nil)
	var n int
	s.Add(func() { n++ })
	if err := s.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if n != 1 {
		t.Fatalf("disposer ran %d times, want 1", n)
	}
}

func TestScopeAddAfterClose(t *testing.T) {
	s := newScope("root", nil)
	_ = s.Close()

	var ran bool
	s.Add(func() { ran = true })
	if !ran {
		t.Fatal("Add after Close must run the disposer immediately")
	}
}

func TestScopeChildrenClosedBeforeParent(t *testing.T) {
	root := newScope("root", nil)
	child := root.Child("child")

	var order []string
	child.Add(func() { order = append(order, "child") })
	root.Add(func() { order = append(order, "root") })

	_ = root.Close()
	if len(order) != 2 || order[0] != "child" || order[1] != "root" {
		t.Fatalf("order = %v, want [child root]", order)
	}
}

func TestChildScopeIsolatesRegistrations(t *testing.T) {
	ctx := NewContext()
	bg := context.Background()

	rootFired := 0
	ctx.On("e", func(context.Context, Event) error {
		rootFired++
		return nil
	})

	child := ctx.Child("session:1")
	childFired := 0
	child.On("e", func(context.Context, Event) error {
		childFired++
		return nil
	})

	ctx.Emit(bg, "e", nil)
	if rootFired != 1 || childFired != 1 {
		t.Fatalf("before close: root=%d child=%d, want 1/1", rootFired, childFired)
	}

	// Closing the child must not affect the root listener.
	if err := child.Close(); err != nil {
		t.Fatalf("child Close: %v", err)
	}
	ctx.Emit(bg, "e", nil)
	if rootFired != 2 || childFired != 1 {
		t.Fatalf("after close: root=%d child=%d, want 2/1", rootFired, childFired)
	}
}

func TestHandlerPanicRecovered(t *testing.T) {
	ctx := NewContext()
	bg := context.Background()

	var after int32
	ctx.On("p", func(context.Context, Event) error { panic("boom") })
	ctx.On("p", func(context.Context, Event) error {
		atomic.AddInt32(&after, 1)
		return nil
	})

	ctx.Emit(bg, "p", nil)
	if atomic.LoadInt32(&after) != 1 {
		t.Fatal("panic in handler aborted the chain")
	}

	// Serial must convert the panic into an error rather than crash.
	if err := ctx.Serial(bg, "p", nil); err == nil {
		t.Fatal("Serial: expected panic to surface as error")
	}
}

func TestConcurrentProvideAndEmit(t *testing.T) {
	ctx := NewContext()
	bg := context.Background()

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, err := ctx.Provide("svc", "impl")
			if err == nil {
				_, _ = ctx.Service("svc")
				d()
			}
			dd := ctx.On("e", func(context.Context, Event) error { return nil })
			dd()
			ctx.Emit(bg, "e", nil)
		}()
	}
	wg.Wait()
}

func TestScopeKeyAndParent(t *testing.T) {
	root := newScope("root", nil)
	if root.Key() != "root" {
		t.Fatalf("Key = %q, want root", root.Key())
	}
	if root.Parent() != nil {
		t.Fatal("root parent must be nil")
	}
	child := root.Child("child")
	if child.Key() != "child" {
		t.Fatalf("child Key = %q", child.Key())
	}
	if child.Parent() != root {
		t.Fatal("child parent mismatch")
	}
}

func TestChildOfClosedScope(t *testing.T) {
	root := newScope("root", nil)
	_ = root.Close()
	c := root.Child("late")
	// Child of a closed scope is born closed: adding must run immediately.
	var ran bool
	c.Add(func() { ran = true })
	if !ran {
		t.Fatal("child of closed scope did not run disposer immediately")
	}
}

func TestOnWaterfallDispose(t *testing.T) {
	ctx := NewContext()
	bg := context.Background()

	var n int32
	d := ctx.OnWaterfall("w", func(_ context.Context, _ Event, next func() (any, error)) (any, error) {
		atomic.AddInt32(&n, 1)
		return next()
	})
	_, _ = ctx.Waterfall(bg, "w", nil, func() (any, error) { return "x", nil })
	d()
	_, _ = ctx.Waterfall(bg, "w", nil, func() (any, error) { return "x", nil })
	if got := atomic.LoadInt32(&n); got != 1 {
		t.Fatalf("waterfall handler ran %d times, want 1", got)
	}
}

func TestNilHandlers(t *testing.T) {
	ctx := NewContext()
	if d := ctx.On("e", nil); d == nil {
		t.Fatal("On(nil) must return a non-nil disposer")
	}
	if d := ctx.OnWaterfall("w", nil); d == nil {
		t.Fatal("OnWaterfall(nil) must return a non-nil disposer")
	}
}

func TestLoggerInjection(t *testing.T) {
	var debugf, infof, warnf, errorf int32
	logger := testLogger{
		debugf: func() { atomic.AddInt32(&debugf, 1) },
		infof:  func() { atomic.AddInt32(&infof, 1) },
		warnf:  func() { atomic.AddInt32(&warnf, 1) },
		errorf: func() { atomic.AddInt32(&errorf, 1) },
	}
	ctx := NewContext(logger)

	// A failing handler under Emit is routed to the injected logger.
	ctx.On("e", func(context.Context, Event) error { return errors.New("boom") })
	ctx.Emit(context.Background(), "e", nil)
	if atomic.LoadInt32(&errorf) != 1 {
		t.Fatalf("Errorf called %d times, want 1", errorf)
	}

	// NewContext(nil) must fall back to the nop logger without panicking.
	nop := NewContext(nil)
	nop.On("e", func(context.Context, Event) error { return errors.New("boom") })
	nop.Emit(context.Background(), "e", nil)
}

func TestErrorConstructors(t *testing.T) {
	if err := ErrServiceMissing("llm"); err == nil || !strings.Contains(err.Error(), "llm") {
		t.Fatalf("ErrServiceMissing = %v", err)
	}
	if err := ErrUnknownPlugin("ghost"); err == nil || !strings.Contains(err.Error(), "ghost") {
		t.Fatalf("ErrUnknownPlugin = %v", err)
	}
}

type testLogger struct {
	debugf, infof, warnf, errorf func()
}

func (l testLogger) Debugf(string, ...any) {
	if l.debugf != nil {
		l.debugf()
	}
}
func (l testLogger) Infof(string, ...any) {
	if l.infof != nil {
		l.infof()
	}
}
func (l testLogger) Warnf(string, ...any) {
	if l.warnf != nil {
		l.warnf()
	}
}
func (l testLogger) Errorf(string, ...any) {
	if l.errorf != nil {
		l.errorf()
	}
}
