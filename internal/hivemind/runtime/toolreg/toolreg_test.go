package toolreg

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func def(name string, fn func(context.Context, json.RawMessage, CallContext) (Result, error)) Definition {
	return Definition{
		Name:    name,
		Schema:  json.RawMessage(`{"type":"object"}`),
		Execute: fn,
	}
}

func echo(name string) Definition {
	return def(name, func(_ context.Context, args json.RawMessage, _ CallContext) (Result, error) {
		return Result{Content: name + ":" + string(args)}, nil
	})
}

func TestRegistryRegisterAndDispose(t *testing.T) {
	reg := NewRegistry()
	dispose, err := reg.Register(echo("read"))
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if _, ok := reg.Get("read"); !ok {
		t.Fatal("read not found")
	}
	if _, err := reg.Register(echo("read")); err == nil {
		t.Error("duplicate registration accepted")
	}

	dispose()
	if _, ok := reg.Get("read"); ok {
		t.Error("read still visible after dispose")
	}

	// A stale disposer must not remove a newer registration.
	d1, _ := reg.Register(echo("read"))
	d2, _ := reg.Register(echo("other"))
	_ = d2
	d1()
	if _, ok := reg.Get("read"); ok {
		t.Error("disposer removed its own registration")
	}
	if _, err := reg.Register(echo("read")); err != nil {
		t.Fatalf("re-register: %v", err)
	}
	d1() // stale
	if _, ok := reg.Get("read"); !ok {
		t.Error("stale disposer removed newer registration")
	}
}

func TestRegistryValidation(t *testing.T) {
	reg := NewRegistry()
	if _, err := reg.Register(Definition{}); err == nil {
		t.Error("empty name accepted")
	}
	if _, err := reg.Register(Definition{Name: "x"}); err == nil {
		t.Error("nil Execute accepted")
	}
	if _, err := reg.Register(Definition{Name: "x", Execute: func(context.Context, json.RawMessage, CallContext) (Result, error) { return Result{}, nil }, Schema: json.RawMessage(`{`)}); err == nil {
		t.Error("invalid schema accepted")
	}
}

func TestRegistryInclude(t *testing.T) {
	base := NewRegistry()
	_, _ = base.Register(echo("read"))
	_, _ = base.Register(echo("write"))

	local := NewRegistry()
	_, _ = local.Register(echo("read"))

	dispose := local.Include(base)
	if got := local.Names(); len(got) != 2 || got[0] != "read" || got[1] != "write" {
		t.Errorf("names = %v", got)
	}
	if d, _ := local.Get("read"); d.Name != "read" {
		t.Errorf("local read shadowed: %+v", d)
	}

	dispose()
	if got := local.Names(); len(got) != 1 || got[0] != "read" {
		t.Errorf("names after dispose = %v", got)
	}
	if local.Include(nil) == nil {
		t.Error("Include(nil) returned nil disposer")
	}
}

func TestPipelineDenyAndAsk(t *testing.T) {
	reg := NewRegistry()
	called := false
	_, _ = reg.Register(def("bash", func(context.Context, json.RawMessage, CallContext) (Result, error) {
		called = true
		return Result{Content: "ok"}, nil
	}))
	p := NewPipeline(reg)
	_ = p.OnPreExecute(func(context.Context, Call) (Decision, error) {
		return Decision{Action: ActionDeny, Reason: "read-only workspace"}, nil
	})

	res := p.Execute(context.Background(), Call{Name: "bash"}, CallContext{})
	if !res.IsError || !strings.Contains(res.Content, "denied") {
		t.Errorf("deny result = %+v", res)
	}
	if called {
		t.Error("tool executed despite deny")
	}

	p2 := NewPipeline(reg)
	_ = p2.OnPreExecute(func(context.Context, Call) (Decision, error) {
		return Decision{Action: ActionAsk}, nil
	})
	if res := p2.Execute(context.Background(), Call{Name: "bash"}, CallContext{}); !res.IsError {
		t.Errorf("ask without approver = %+v", res)
	}
	p2.SetApprover(func(context.Context, Call) (bool, error) { return true, nil })
	if res := p2.Execute(context.Background(), Call{Name: "bash"}, CallContext{}); res.IsError {
		t.Errorf("approved call failed: %+v", res)
	}
	p2.SetApprover(func(context.Context, Call) (bool, error) { return false, nil })
	if res := p2.Execute(context.Background(), Call{Name: "bash"}, CallContext{}); !res.IsError {
		t.Errorf("denied approval = %+v", res)
	}
}

func TestPipelinePreReplacement(t *testing.T) {
	reg := NewRegistry()
	_, _ = reg.Register(echo("read"))
	p := NewPipeline(reg)
	_ = p.OnPreExecute(func(context.Context, Call) (Decision, error) {
		return Decision{Result: &Result{Content: "cached"}}, nil
	})
	if res := p.Execute(context.Background(), Call{Name: "read"}, CallContext{}); res.Content != "cached" {
		t.Errorf("result = %+v", res)
	}
}

func TestPipelineMiddlewareOrderAndPost(t *testing.T) {
	reg := NewRegistry()
	_, _ = reg.Register(echo("read"))
	p := NewPipeline(reg)

	var order []string
	_ = p.OnExecute(func(_ context.Context, call Call, next Executor) (Result, error) {
		order = append(order, "a-in")
		res, err := next(context.Background(), call)
		order = append(order, "a-out")
		return res, err
	})
	_ = p.OnExecute(func(_ context.Context, call Call, next Executor) (Result, error) {
		order = append(order, "b-in")
		res, err := next(context.Background(), call)
		order = append(order, "b-out")
		return res, err
	})
	_ = p.OnPostExecute(func(_ context.Context, _ Call, res Result) (Result, error) {
		order = append(order, "post")
		res.Content += "!"
		return res, nil
	})

	res := p.Execute(context.Background(), Call{Name: "read", Args: json.RawMessage(`{}`)}, CallContext{})
	if res.Content != "read:{}!" {
		t.Errorf("content = %q", res.Content)
	}
	want := []string{"a-in", "b-in", "b-out", "a-out", "post"}
	if strings.Join(order, ",") != strings.Join(want, ",") {
		t.Errorf("order = %v, want %v", order, want)
	}
}

func TestPipelineNormalizesPanicTimeoutAndError(t *testing.T) {
	reg := NewRegistry()
	_, _ = reg.Register(def("panic", func(context.Context, json.RawMessage, CallContext) (Result, error) {
		panic("boom")
	}))
	slow := def("slow", func(ctx context.Context, _ json.RawMessage, _ CallContext) (Result, error) {
		time.Sleep(50 * time.Millisecond)
		return Result{Content: "late"}, nil
	})
	slow.Timeout = 5 * time.Millisecond
	_, _ = reg.Register(slow)
	_, _ = reg.Register(def("fail", func(context.Context, json.RawMessage, CallContext) (Result, error) {
		return Result{}, context.DeadlineExceeded
	}))

	p := NewPipeline(reg)
	if res := p.Execute(context.Background(), Call{Name: "panic"}, CallContext{}); !res.IsError || !strings.Contains(res.Content, "panicked") {
		t.Errorf("panic result = %+v", res)
	}
	if res := p.Execute(context.Background(), Call{Name: "slow"}, CallContext{}); !res.IsError || !strings.Contains(res.Content, "timed out") {
		t.Errorf("timeout result = %+v", res)
	}
	if res := p.Execute(context.Background(), Call{Name: "fail"}, CallContext{}); !res.IsError {
		t.Errorf("error result = %+v", res)
	}
	if res := p.Execute(context.Background(), Call{Name: "missing"}, CallContext{}); !res.IsError {
		t.Errorf("unknown tool = %+v", res)
	}
}

func TestPipelineDisposer(t *testing.T) {
	reg := NewRegistry()
	_, _ = reg.Register(echo("read"))
	p := NewPipeline(reg)

	dispose := p.OnPreExecute(func(context.Context, Call) (Decision, error) {
		return Decision{Action: ActionDeny}, nil
	})
	if res := p.Execute(context.Background(), Call{Name: "read"}, CallContext{}); !res.IsError {
		t.Fatalf("hook not applied: %+v", res)
	}
	dispose()
	if res := p.Execute(context.Background(), Call{Name: "read"}, CallContext{}); res.IsError {
		t.Errorf("hook still applied after dispose: %+v", res)
	}
}

func TestIsConcurrencySafe(t *testing.T) {
	reg := NewRegistry()
	d := echo("safe")
	d.IsConcurrencySafe = func(json.RawMessage) bool { return true }
	_, _ = reg.Register(d)
	_, _ = reg.Register(echo("unknown"))

	p := NewPipeline(reg)
	if !p.IsConcurrencySafe(Call{Name: "safe"}) {
		t.Error("safe tool classified exclusive")
	}
	if p.IsConcurrencySafe(Call{Name: "unknown"}) {
		t.Error("nil classifier classified safe")
	}
	if p.IsConcurrencySafe(Call{Name: "missing"}) {
		t.Error("unknown tool classified safe")
	}
}
