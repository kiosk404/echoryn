package contracts

import "testing"

func TestNoDuplicateServiceNames(t *testing.T) {
	seen := make(map[string]bool, len(All()))
	for _, name := range All() {
		if name == "" {
			t.Fatal("empty service name in catalog")
		}
		if seen[name] {
			t.Fatalf("duplicate service name %q", name)
		}
		seen[name] = true
	}
}

func TestCatalogCoversCoreServices(t *testing.T) {
	seen := make(map[string]bool, len(All()))
	for _, n := range All() {
		seen[n] = true
	}
	required := []string{
		Config, Logger, Shutdown,
		Golem, LLM, LLMModels, MCP, PluginFramework, Tools,
		LoopRuntime, Loop, Sessions, AgentsStore, Runs, SubAgents,
		Agents, Team, Channel,
	}
	for _, r := range required {
		if !seen[r] {
			t.Fatalf("catalog missing core service %q", r)
		}
	}
}
