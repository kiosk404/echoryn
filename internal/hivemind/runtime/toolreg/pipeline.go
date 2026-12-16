package toolreg

import (
	"context"
	"fmt"
	"sync"

	"github.com/kiosk404/echoryn/internal/hivemind/kernel"
)

// Action is a pre-execution decision.
type Action string

const (
	ActionAllow Action = "allow"
	ActionDeny  Action = "deny"
	ActionAsk   Action = "ask"
)

// Decision is the result of a pre-execution hook. A non-nil Result short-circuits
// execution and is returned to the caller (useful for cached or synthesized
// results).
type Decision struct {
	Action Action
	Reason string
	Result *Result
}

// Hook and middleware signatures.
type (
	PreHook    func(ctx context.Context, call Call) (Decision, error)
	Middleware func(ctx context.Context, call Call, next Executor) (Result, error)
	PostHook   func(ctx context.Context, call Call, res Result) (Result, error)
	Executor   func(ctx context.Context, call Call) (Result, error)
	Approver   func(ctx context.Context, call Call) (bool, error)
)

type preEntry struct {
	id uint64
	h  PreHook
}

type wrapEntry struct {
	id uint64
	m  Middleware
}

type postEntry struct {
	id uint64
	h  PostHook
}

// Pipeline executes tools. All policy lives in hooks and middleware, so the
// loop and the tool bodies stay free of approval, timeout and rewrite logic.
type Pipeline struct {
	reg *Registry

	mu       sync.RWMutex
	nextID   uint64
	pre      []preEntry
	wrap     []wrapEntry
	post     []postEntry
	approver Approver
}

// NewPipeline returns a pipeline backed by reg. reg may be nil, in which case
// every call resolves to an unknown-tool error result.
func NewPipeline(reg *Registry) *Pipeline {
	return &Pipeline{reg: reg}
}

// Definitions exposes the registry contents to the loop for request building.
func (p *Pipeline) Definitions() []Definition {
	if p == nil || p.reg == nil {
		return nil
	}
	return p.reg.All()
}

// OnPreExecute registers a pre-execution hook.
func (p *Pipeline) OnPreExecute(h PreHook) kernel.Disposer {
	if h == nil {
		return func() {}
	}
	p.mu.Lock()
	p.nextID++
	id := p.nextID
	p.pre = append(p.pre, preEntry{id: id, h: h})
	p.mu.Unlock()

	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		for i, e := range p.pre {
			if e.id == id {
				p.pre = append(p.pre[:i], p.pre[i+1:]...)
				return
			}
		}
	}
}

// OnExecute registers execution middleware. The first registered middleware is
// the outermost wrapper.
func (p *Pipeline) OnExecute(m Middleware) kernel.Disposer {
	if m == nil {
		return func() {}
	}
	p.mu.Lock()
	p.nextID++
	id := p.nextID
	p.wrap = append(p.wrap, wrapEntry{id: id, m: m})
	p.mu.Unlock()

	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		for i, e := range p.wrap {
			if e.id == id {
				p.wrap = append(p.wrap[:i], p.wrap[i+1:]...)
				return
			}
		}
	}
}

// OnPostExecute registers a post-execution hook.
func (p *Pipeline) OnPostExecute(h PostHook) kernel.Disposer {
	if h == nil {
		return func() {}
	}
	p.mu.Lock()
	p.nextID++
	id := p.nextID
	p.post = append(p.post, postEntry{id: id, h: h})
	p.mu.Unlock()

	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		for i, e := range p.post {
			if e.id == id {
				p.post = append(p.post[:i], p.post[i+1:]...)
				return
			}
		}
	}
}

// SetApprover installs the interactive approval callback. Without one, ActionAsk
// fails closed (denied), matching deepseek-harness's "missing approval denies".
func (p *Pipeline) SetApprover(a Approver) {
	p.mu.Lock()
	p.approver = a
	p.mu.Unlock()
}

// IsConcurrencySafe classifies a call. Unknown tools, nil classifiers and
// classifiers that return false are all exclusive.
func (p *Pipeline) IsConcurrencySafe(call Call) bool {
	if p == nil || p.reg == nil {
		return false
	}
	def, ok := p.reg.Get(call.Name)
	if !ok || def.IsConcurrencySafe == nil {
		return false
	}
	return def.IsConcurrencySafe(call.Args)
}

// Execute runs one call and always returns a model-visible result. Tool
// failures, denials, timeouts and panics become IsError results rather than Go
// errors, so the loop can log a paired tool/result for every tool/call.
func (p *Pipeline) Execute(ctx context.Context, call Call, cc CallContext) Result {
	if p == nil || p.reg == nil {
		return errorResult("tool %q is not available", call.Name)
	}
	def, ok := p.reg.Get(call.Name)
	if !ok {
		return errorResult("unknown tool %q", call.Name)
	}

	pre, wrap, post, approver := p.snapshot()

	for _, h := range pre {
		d, err := h(ctx, call)
		if err != nil {
			return errorResult("tool %q pre-execute failed: %v", call.Name, err)
		}
		switch d.Action {
		case ActionDeny:
			return deniedResult(call.Name, d.Reason)
		case ActionAsk:
			if approver == nil {
				return deniedResult(call.Name, "approval required but no approver is configured")
			}
			approved, err := approver(ctx, call)
			if err != nil {
				return errorResult("tool %q approval failed: %v", call.Name, err)
			}
			if !approved {
				return deniedResult(call.Name, "approval denied")
			}
		}
		if d.Result != nil {
			return *d.Result
		}
	}

	exec := p.executorFor(def, cc)
	for i := len(wrap) - 1; i >= 0; i-- {
		m := wrap[i]
		next := exec
		exec = func(ctx context.Context, call Call) (Result, error) {
			return m(ctx, call, next)
		}
	}

	res, err := exec(ctx, call)
	if err != nil {
		return errorResult("tool %q failed: %v", call.Name, err)
	}

	for _, h := range post {
		res, err = h(ctx, call, res)
		if err != nil {
			return errorResult("tool %q post-execute failed: %v", call.Name, err)
		}
	}
	return res
}

func (p *Pipeline) executorFor(def Definition, cc CallContext) Executor {
	return func(callCtx context.Context, call Call) (res Result, err error) {
		defer func() {
			if r := recover(); r != nil {
				res = errorResult("tool %q panicked: %v", def.Name, r)
				err = nil
			}
		}()

		runCtx := callCtx
		if def.Timeout > 0 {
			var cancel context.CancelFunc
			runCtx, cancel = context.WithTimeout(callCtx, def.Timeout)
			defer cancel()
		}

		res, err = def.Execute(runCtx, call.Args, cc)
		if def.Timeout > 0 && runCtx.Err() == context.DeadlineExceeded {
			return errorResult("tool %q timed out after %s", def.Name, def.Timeout), nil
		}
		if err != nil {
			return errorResult("tool %q failed: %v", def.Name, err), nil
		}
		return res, nil
	}
}

func (p *Pipeline) snapshot() ([]PreHook, []Middleware, []PostHook, Approver) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	pre := make([]PreHook, len(p.pre))
	for i, e := range p.pre {
		pre[i] = e.h
	}
	wrap := make([]Middleware, len(p.wrap))
	for i, e := range p.wrap {
		wrap[i] = e.m
	}
	post := make([]PostHook, len(p.post))
	for i, e := range p.post {
		post[i] = e.h
	}
	return pre, wrap, post, p.approver
}

func errorResult(format string, args ...any) Result {
	return Result{Content: fmt.Sprintf(format, args...), IsError: true}
}

func deniedResult(name, reason string) Result {
	if reason == "" {
		reason = "no reason given"
	}
	return Result{Content: fmt.Sprintf("tool %q denied: %s", name, reason), IsError: true}
}
