package config

import (
	"os"
	"path/filepath"
	"testing"
)

func boolPtr(b bool) *bool { return &b }

func TestMergeEntriesOverrideConfig(t *testing.T) {
	base := []pluginEntry{
		{ID: "llm", Name: "llm", Provides: []string{"llm"}, Config: map[string]any{"model": "a", "temp": 1}},
	}
	over := []pluginEntry{
		{ID: "llm", Config: map[string]any{"model": "b"}},
	}

	out, err := mergeEntries(base, over, false)
	if err != nil {
		t.Fatalf("mergeEntries: %v", err)
	}
	if len(out) != 1 {
		t.Fatalf("len = %d, want 1", len(out))
	}
	// Config replaced wholesale (temp gone), other fields preserved.
	if out[0].Config["model"] != "b" {
		t.Fatalf("config.model = %v, want b", out[0].Config["model"])
	}
	if _, ok := out[0].Config["temp"]; ok {
		t.Fatal("config should be replaced wholesale, not deep-merged")
	}
	if len(out[0].Provides) != 1 || out[0].Provides[0] != "llm" {
		t.Fatalf("provides not preserved: %v", out[0].Provides)
	}
}

func TestMergeEntriesProfileCanAdd(t *testing.T) {
	base := []pluginEntry{{ID: "llm", Name: "llm"}}
	over := []pluginEntry{{ID: "loop", Name: "loop-react"}}

	out, err := mergeEntries(base, over, true)
	if err != nil {
		t.Fatalf("mergeEntries: %v", err)
	}
	if len(out) != 2 || out[1].ID != "loop" {
		t.Fatalf("profile add failed: %+v", out)
	}
}

func TestMergeEntriesPatchUnknownIDErrors(t *testing.T) {
	base := []pluginEntry{{ID: "llm", Name: "llm"}}
	over := []pluginEntry{{ID: "ghost", Name: "ghost"}}

	if _, err := mergeEntries(base, over, false); err == nil {
		t.Fatal("expected unknown-id error for patch")
	}
}

func TestMergeEntriesDisableRemoves(t *testing.T) {
	base := []pluginEntry{
		{ID: "llm", Name: "llm"},
		{ID: "golem", Name: "golem"},
	}
	over := []pluginEntry{{ID: "golem", Enabled: boolPtr(false)}}

	out, err := mergeEntries(base, over, false)
	if err != nil {
		t.Fatalf("mergeEntries: %v", err)
	}
	if len(out) != 1 || out[0].ID != "llm" {
		t.Fatalf("golem not removed: %+v", out)
	}
}

func TestLoadManifestThreeLayers(t *testing.T) {
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "base.yaml"), `
version: 1
plugins:
  - id: llm
    name: llm
    provides: [llm]
    config:
      model: base
  - id: golem
    name: golem
`)
	mustWrite(t, filepath.Join(dir, "profiles", "no-golem.yaml"), `
plugins:
  - id: golem
    enabled: false
  - id: memory
    name: memory-core
    provides: [memory]
`)
	mustWrite(t, filepath.Join(dir, "patches", "local.yaml"), `
plugins:
  - id: llm
    config:
      model: local
`)

	m, err := LoadManifest("no-golem", dir)
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	if m.Version != 1 {
		t.Fatalf("version = %d, want 1", m.Version)
	}
	if len(m.Entries) != 2 {
		t.Fatalf("entries = %d, want 2 (llm + memory)", len(m.Entries))
	}
	byID := map[string]bool{}
	for _, e := range m.Entries {
		byID[e.ID] = true
		if e.ID == "llm" && e.Config["model"] != "local" {
			t.Fatalf("patch not applied: model = %v", e.Config["model"])
		}
	}
	if byID["golem"] {
		t.Fatal("golem should be disabled by profile")
	}
	if !byID["memory"] {
		t.Fatal("memory should be added by profile")
	}
}

func TestLoadManifestMissingBase(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadManifest("default", dir); err == nil {
		t.Fatal("expected error for missing base.yaml")
	}
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
