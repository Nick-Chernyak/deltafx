package providers

import (
	"context"
	"os"
	"slices"
	"testing"
)

func TestCodexCatalogUsesVisibleModelSpecificAPIEfforts(t *testing.T) {
	m := modelInfo{Model: "visible", IsDefault: true, DefaultReasoningEffort: "high"}
	for _, s := range []string{"high", "max", "ultra"} {
		m.SupportedReasoningEfforts = append(m.SupportedReasoningEfforts, struct{ ReasoningEffort string }{s})
	}
	s, err := codexSelection([]modelInfo{{Model: "hidden", Hidden: true}, m}, "")
	if err != nil || len(s.Models) != 2 || s.Model != "visible" || s.Effort != "high" || !slices.Equal(s.Efforts, []string{"high", "max"}) {
		t.Fatal(s, err)
	}
	if s.Validate("visible", "ultra") == nil {
		t.Fatal("accepted orchestration mode as API effort")
	}
}

func TestClaudeCatalogUsesAppliedModelBeforeFirstPrompt(t *testing.T) {
	rows := []claudeModel{{Value: "default", ResolvedModel: "opus-id", SupportedEffortLevels: []string{"high", "max"}}, {Value: "sonnet", ResolvedModel: "sonnet-id", SupportedEffortLevels: []string{"low", "high"}}}
	s, err := selectClaude(rows, "", appliedSettings{"sonnet-id", "low"})
	if err != nil || s.Model != "sonnet-id" || s.Effort != "low" || !slices.Equal(s.Efforts, []string{"low", "high"}) || s.Models[0].ID != "sonnet-id" {
		t.Fatal(s, err)
	}
}

func TestLiveModelDiscovery(t *testing.T) {
	p := os.Getenv("DFX_LIVE_CATALOG")
	if p == "" {
		t.Skip("set DFX_LIVE_CATALOG to query the installed provider CLI")
	}
	s, err := Discover(context.Background(), p, "")
	if err != nil || len(s.Models) < 2 || s.Model == "" {
		t.Fatal(s, err)
	}
	t.Logf("%s default %s, effort %s; %d choices, levels %v", p, s.Model, s.Effort, len(s.Models), s.Efforts)
}
