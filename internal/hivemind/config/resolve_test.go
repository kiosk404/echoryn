package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveConfigDirExplicit(t *testing.T) {
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "base.yaml"), "version: 1\nplugins: []\n")

	got, err := ResolveConfigDir(dir)
	if err != nil {
		t.Fatalf("ResolveConfigDir: %v", err)
	}
	if !filepath.IsAbs(got) {
		t.Fatalf("resolved dir is not absolute: %q", got)
	}
	if got != dir {
		t.Fatalf("resolved dir = %q, want %q", got, dir)
	}
}

func TestResolveConfigDirEnvWinsOverFlag(t *testing.T) {
	envDir := t.TempDir()
	mustWrite(t, filepath.Join(envDir, "base.yaml"), "version: 1\n")

	flagDir := t.TempDir()
	mustWrite(t, filepath.Join(flagDir, "base.yaml"), "version: 1\n")

	t.Setenv(ConfigDirEnv, envDir)

	got, err := ResolveConfigDir(flagDir)
	if err != nil {
		t.Fatalf("ResolveConfigDir: %v", err)
	}
	if got != envDir {
		t.Fatalf("resolved dir = %q, want env dir %q", got, envDir)
	}
}

func TestResolveConfigDirExplicitMissingErrors(t *testing.T) {
	t.Setenv(ConfigDirEnv, "")

	_, err := ResolveConfigDir(t.TempDir())
	if err == nil {
		t.Fatal("expected error when explicit dir has no base.yaml")
	}
	if !strings.Contains(err.Error(), "base.yaml") {
		t.Fatalf("error should mention base.yaml, got: %v", err)
	}
}

func TestResolveConfigDirAutoDiscovery(t *testing.T) {
	root := t.TempDir()
	confDir := filepath.Join(root, "conf")
	mustWrite(t, filepath.Join(confDir, "base.yaml"), "version: 1\n")

	t.Chdir(root)
	t.Setenv(ConfigDirEnv, "")

	got, err := ResolveConfigDir("")
	if err != nil {
		t.Fatalf("ResolveConfigDir: %v", err)
	}
	if got != confDir {
		t.Fatalf("resolved dir = %q, want %q", got, confDir)
	}
}

func TestLoadManifestUsesResolvedDir(t *testing.T) {
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "base.yaml"), `
version: 1
plugins:
  - id: llm
    name: llm
    provides: [llm]
`)
	t.Setenv(ConfigDirEnv, dir)

	m, err := LoadManifest("", "")
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	if len(m.Entries) != 1 || m.Entries[0].ID != "llm" {
		t.Fatalf("entries = %+v, want one llm entry", m.Entries)
	}
}
