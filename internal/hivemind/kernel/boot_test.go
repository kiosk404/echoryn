package kernel

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type fakePlugin struct {
	name     string
	initErr  error
	startErr error
	stopErr  error
	log      *[]string
	initFn   func(Context) error
}

func (p *fakePlugin) Name() string { return p.name }

func (p *fakePlugin) Init(ctx Context) error {
	p.record("init")
	if p.initFn != nil {
		if err := p.initFn(ctx); err != nil {
			return err
		}
	}
	return p.initErr
}

func (p *fakePlugin) Start(context.Context) error {
	p.record("start")
	return p.startErr
}

func (p *fakePlugin) Stop(context.Context) error {
	p.record("stop")
	return p.stopErr
}

func (p *fakePlugin) record(phase string) {
	if p.log != nil {
		*p.log = append(*p.log, phase+":"+p.name)
	}
}

func factories(ps ...*fakePlugin) map[string]Factory {
	out := make(map[string]Factory, len(ps))
	for _, p := range ps {
		p := p
		out[p.name] = func(Context, Config) (Plugin, error) { return p, nil }
	}
	return out
}

func TestBootLifecycle(t *testing.T) {
	var log []string
	a := &fakePlugin{name: "llm", log: &log}
	b := &fakePlugin{name: "agents", log: &log}

	m := Manifest{Entries: []Entry{
		{ID: "llm", Name: "llm", Provides: []string{"llm"}},
		{ID: "agents", Name: "agents", Requires: []string{"llm"}},
	}}

	app, err := Boot(context.Background(), m, factories(a, b))
	if err != nil {
		t.Fatalf("Boot: %v", err)
	}
	want := "init:llm,init:agents,start:llm,start:agents"
	if got := strings.Join(log, ","); got != want {
		t.Fatalf("log = %q, want %q", got, want)
	}

	log = nil
	if err := app.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if got := strings.Join(log, ","); got != "stop:agents,stop:llm" {
		t.Fatalf("shutdown log = %q, want reverse order", got)
	}
}

func TestBootUnknownPlugin(t *testing.T) {
	m := Manifest{Entries: []Entry{{ID: "ghost", Name: "ghost"}}}
	_, err := Boot(context.Background(), m, map[string]Factory{})
	if err == nil || !strings.Contains(err.Error(), "unknown plugin") || !strings.Contains(err.Error(), "ghost") {
		t.Fatalf("err = %v, want unknown plugin error", err)
	}
}

func TestBootFactoryError(t *testing.T) {
	boom := errors.New("factory boom")
	facs := map[string]Factory{
		"bad": func(Context, Config) (Plugin, error) { return nil, boom },
	}
	m := Manifest{Entries: []Entry{{ID: "bad", Name: "bad"}}}
	_, err := Boot(context.Background(), m, facs)
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want factory error", err)
	}
}

func TestBootInitErrorRollsBack(t *testing.T) {
	var log []string
	boom := errors.New("init boom")
	ok := &fakePlugin{name: "ok", log: &log}
	bad := &fakePlugin{name: "bad", log: &log, initErr: boom}

	m := Manifest{Entries: []Entry{
		{ID: "ok", Name: "ok", Provides: []string{"ok"}},
		{ID: "bad", Name: "bad", Requires: []string{"ok"}},
	}}
	_, err := Boot(context.Background(), m, factories(ok, bad))
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want init error", err)
	}
	// Init failure happens before any Start, so nothing should be stopped.
	for _, e := range log {
		if strings.HasPrefix(e, "start:") || strings.HasPrefix(e, "stop:") {
			t.Fatalf("unexpected lifecycle event %q during init rollback", e)
		}
	}
}

func TestBootStartErrorRollsBack(t *testing.T) {
	var log []string
	boom := errors.New("start boom")
	a := &fakePlugin{name: "a", log: &log}
	b := &fakePlugin{name: "b", log: &log, startErr: boom}

	m := Manifest{Entries: []Entry{
		{ID: "a", Name: "a"},
		{ID: "b", Name: "b"},
	}}
	_, err := Boot(context.Background(), m, factories(a, b))
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want start error", err)
	}
	// a started successfully, so it must be stopped during rollback.
	found := false
	for _, e := range log {
		if e == "stop:a" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected stop:a during rollback, log = %v", log)
	}
}

func TestBootScopeDisposedOnShutdown(t *testing.T) {
	svc := &fakePlugin{name: "svc"}
	svc.initFn = func(ctx Context) error {
		_, err := ctx.Provide("svc", "impl")
		return err
	}
	m := Manifest{Entries: []Entry{{ID: "svc", Name: "svc", Provides: []string{"svc"}}}}

	app, err := Boot(context.Background(), m, factories(svc))
	if err != nil {
		t.Fatalf("Boot: %v", err)
	}
	if _, ok := app.Context().Service("svc"); !ok {
		t.Fatal("service not registered")
	}
	if err := app.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if _, ok := app.Context().Service("svc"); ok {
		t.Fatal("service still registered after shutdown")
	}
}
