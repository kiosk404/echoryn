package kernel

import (
	"strings"
	"testing"
)

func disabled() *bool { f := false; return &f }

func ids(entries []Entry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.ID
	}
	return out
}

func TestResolveOrdersByDependency(t *testing.T) {
	m := Manifest{Entries: []Entry{
		{ID: "agents", Name: "agents", Requires: []string{"llm", "tools"}},
		{ID: "llm", Name: "llm", Provides: []string{"llm"}},
		{ID: "tools", Name: "tools", Provides: []string{"tools"}},
	}}

	order, err := m.Resolve()
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	got := ids(order)
	// llm/tools must precede agents; llm and tools keep original relative order.
	want := []string{"llm", "tools", "agents"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

func TestResolveMissingRequire(t *testing.T) {
	m := Manifest{Entries: []Entry{
		{ID: "agents", Name: "agents", Requires: []string{"llm"}},
	}}
	_, err := m.Resolve()
	if err == nil || !strings.Contains(err.Error(), "llm") {
		t.Fatalf("expected missing-require error, got %v", err)
	}
}

func TestResolveCycle(t *testing.T) {
	m := Manifest{Entries: []Entry{
		{ID: "a", Name: "a", Provides: []string{"a"}, Requires: []string{"b"}},
		{ID: "b", Name: "b", Provides: []string{"b"}, Requires: []string{"a"}},
	}}
	_, err := m.Resolve()
	if err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("expected cycle error, got %v", err)
	}
}

func TestResolveDuplicateID(t *testing.T) {
	m := Manifest{Entries: []Entry{
		{ID: "llm", Name: "llm"},
		{ID: "llm", Name: "llm"},
	}}
	_, err := m.Resolve()
	if err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("expected duplicate id error, got %v", err)
	}
}

func TestResolveDuplicateService(t *testing.T) {
	m := Manifest{Entries: []Entry{
		{ID: "a", Name: "a", Provides: []string{"llm"}},
		{ID: "b", Name: "b", Provides: []string{"llm"}},
	}}
	_, err := m.Resolve()
	if err == nil || !strings.Contains(err.Error(), "provided by both") {
		t.Fatalf("expected duplicate service error, got %v", err)
	}
}

func TestResolveFiltersDisabled(t *testing.T) {
	m := Manifest{Entries: []Entry{
		{ID: "llm", Name: "llm", Provides: []string{"llm"}},
		{ID: "golem", Name: "golem", Enabled: disabled()},
	}}
	order, err := m.Resolve()
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got := ids(order); len(got) != 1 || got[0] != "llm" {
		t.Fatalf("order = %v, want [llm]", got)
	}
}

func TestResolveSelfRequireIsNoop(t *testing.T) {
	m := Manifest{Entries: []Entry{
		{ID: "llm", Name: "llm", Provides: []string{"llm"}, Requires: []string{"llm"}},
	}}
	order, err := m.Resolve()
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got := ids(order); len(got) != 1 || got[0] != "llm" {
		t.Fatalf("order = %v, want [llm]", got)
	}
}

func TestResolveStableOrder(t *testing.T) {
	// Two independent plugins must keep manifest order.
	m := Manifest{Entries: []Entry{
		{ID: "zeta", Name: "zeta"},
		{ID: "alpha", Name: "alpha"},
	}}
	order, err := m.Resolve()
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got := ids(order); strings.Join(got, ",") != "zeta,alpha" {
		t.Fatalf("order = %v, want [zeta alpha]", got)
	}
}
