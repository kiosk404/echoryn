package kernel

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Event is the payload delivered to listeners. Data is convention-immutable:
// listeners that need to transform it return a new value from a Waterfall.
type Event struct {
	Name string
	Time time.Time
	Data any
}

// Handler is a plain event listener. Returned errors are swallowed by Emit and
// propagated by Serial.
type Handler func(ctx context.Context, e Event) error

// WaterfallHandler is a middleware-style listener. It must call next to continue
// the chain; the value returned by next (or an error) becomes its result.
type WaterfallHandler func(ctx context.Context, e Event, next func() (any, error)) (any, error)

type handlerEntry struct {
	id uint64
	fn Handler
}

type waterfallEntry struct {
	id uint64
	fn WaterfallHandler
}

// eventBus is the kernel EventBus. Plain listeners (On) serve both Emit and
// Serial; middleware listeners (OnWaterfall) serve Waterfall.
type eventBus struct {
	mu        sync.RWMutex
	nextID    uint64
	handlers  map[string][]handlerEntry
	waterfall map[string][]waterfallEntry
	logger    Logger
}

func newEventBus(logger Logger) *eventBus {
	if logger == nil {
		logger = nopLogger{}
	}
	return &eventBus{
		handlers:  make(map[string][]handlerEntry),
		waterfall: make(map[string][]waterfallEntry),
		logger:    logger,
	}
}

// On registers a plain listener and returns a Disposer that removes it.
func (b *eventBus) On(name string, h Handler) Disposer {
	if h == nil {
		return func() {}
	}

	b.mu.Lock()
	b.nextID++
	id := b.nextID
	b.handlers[name] = append(b.handlers[name], handlerEntry{id: id, fn: h})
	b.mu.Unlock()

	return func() { b.removeHandler(name, id) }
}

// OnWaterfall registers a middleware listener and returns a Disposer.
func (b *eventBus) OnWaterfall(name string, h WaterfallHandler) Disposer {
	if h == nil {
		return func() {}
	}

	b.mu.Lock()
	b.nextID++
	id := b.nextID
	b.waterfall[name] = append(b.waterfall[name], waterfallEntry{id: id, fn: h})
	b.mu.Unlock()

	return func() { b.removeWaterfall(name, id) }
}

func (b *eventBus) removeHandler(name string, id uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()

	list := b.handlers[name]
	for i := range list {
		if list[i].id == id {
			b.handlers[name] = append(list[:i:i], list[i+1:]...)
			break
		}
	}
	if len(b.handlers[name]) == 0 {
		delete(b.handlers, name)
	}
}

func (b *eventBus) removeWaterfall(name string, id uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()

	list := b.waterfall[name]
	for i := range list {
		if list[i].id == id {
			b.waterfall[name] = append(list[:i:i], list[i+1:]...)
			break
		}
	}
	if len(b.waterfall[name]) == 0 {
		delete(b.waterfall, name)
	}
}

// Emit notifies listeners synchronously. Handler errors are logged, not returned,
// so a misbehaving listener cannot abort the caller.
func (b *eventBus) Emit(ctx context.Context, name string, data any) {
	ev := Event{Name: name, Time: time.Now(), Data: data}
	for _, h := range b.snapshotHandlers(name) {
		if err := safeCallHandler(ctx, h, ev); err != nil {
			b.logger.Errorf("event %q listener failed: %v", name, err)
		}
	}
}

// Serial notifies listeners in registration order and returns the first error,
// stopping the chain at that point.
func (b *eventBus) Serial(ctx context.Context, name string, data any) error {
	ev := Event{Name: name, Time: time.Now(), Data: data}
	for _, h := range b.snapshotHandlers(name) {
		if err := safeCallHandler(ctx, h, ev); err != nil {
			return err
		}
	}
	return nil
}

// Waterfall runs middleware listeners as a chain. Each listener receives next;
// the chain ends with the caller-supplied next (or a nil result when next is nil).
func (b *eventBus) Waterfall(ctx context.Context, name string, data any, next func() (any, error)) (any, error) {
	ev := Event{Name: name, Time: time.Now(), Data: data}
	snapshot := b.snapshotWaterfall(name)

	idx := 0
	var chain func() (any, error)
	chain = func() (any, error) {
		if idx >= len(snapshot) {
			if next != nil {
				return next()
			}
			return nil, nil
		}
		h := snapshot[idx]
		idx++
		return safeCallWaterfall(ctx, h, ev, chain)
	}

	return chain()
}

func (b *eventBus) snapshotHandlers(name string) []Handler {
	b.mu.RLock()
	defer b.mu.RUnlock()

	list := b.handlers[name]
	out := make([]Handler, len(list))
	for i := range list {
		out[i] = list[i].fn
	}
	return out
}

func (b *eventBus) snapshotWaterfall(name string) []WaterfallHandler {
	b.mu.RLock()
	defer b.mu.RUnlock()

	list := b.waterfall[name]
	out := make([]WaterfallHandler, len(list))
	for i := range list {
		out[i] = list[i].fn
	}
	return out
}

func safeCallHandler(ctx context.Context, h Handler, ev Event) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("event %q listener panic: %v", ev.Name, r)
		}
	}()
	return h(ctx, ev)
}

func safeCallWaterfall(ctx context.Context, h WaterfallHandler, ev Event, next func() (any, error)) (res any, err error) {
	defer func() {
		if r := recover(); r != nil {
			res = nil
			err = fmt.Errorf("event %q waterfall panic: %v", ev.Name, r)
		}
	}()
	return h(ctx, ev, next)
}
