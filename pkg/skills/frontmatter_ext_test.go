package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseExtendedFrontmatter(t *testing.T) {
	p := NewParser()
	doc := strings.Join([]string{
		"---",
		"name: eino-guide",
		"description: Guide for building eino agents",
		"context: fork",
		"agent: eino-expert",
		"model: deepseek-chat",
		"---",
		"# Body",
		"some instructions",
	}, "\n")

	fm, body, err := p.Parse([]byte(doc))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if fm.Context != "fork" || fm.Agent != "eino-expert" || fm.Model != "deepseek-chat" {
		t.Fatalf("extended fields not parsed: context=%q agent=%q model=%q", fm.Context, fm.Agent, fm.Model)
	}
	if !strings.Contains(body, "some instructions") {
		t.Fatalf("body = %q", body)
	}
}

func TestParseExtendedFrontmatterMetadataOnly(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "SKILL.md")
	content := strings.Join([]string{
		"---",
		"name: eino-component",
		"description: Guide for eino components",
		"context: fork_with_context",
		"model: qwen3",
		"---",
		"body",
	}, "\n")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	fm, err := NewParser().ParseMetadataOnly(path)
	if err != nil {
		t.Fatalf("ParseMetadataOnly: %v", err)
	}
	if fm.Context != "fork_with_context" || fm.Model != "qwen3" {
		t.Fatalf("metadata extended fields not parsed: %+v", fm)
	}
	if fm.Agent != "" {
		t.Fatalf("agent should be empty, got %q", fm.Agent)
	}
}
