package providers

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"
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
	t.Setenv("DFX_HOME", t.TempDir())
	start := time.Now()
	s, err := Discover(context.Background(), p, "")
	cold := time.Since(start)
	if err != nil || len(s.Models) < 2 || s.Model == "" {
		t.Fatal(s, err)
	}
	t.Logf("%s default %s, effort %s; %d choices, levels %v", p, s.Model, s.Effort, len(s.Models), s.Efforts)
	start = time.Now()
	var warm Selection
	for range 5000 {
		warm, err = Discover(context.Background(), p, "")
		if err != nil {
			t.Fatal(err)
		}
	}
	memory := time.Since(start) / 5000
	if err != nil || len(warm.Models) != len(s.Models) {
		t.Fatal("memory lookup", err)
	}
	start = time.Now()
	saved, ok := DisplayCatalog(p, "")
	disk := time.Since(start)
	if !ok || len(saved.Models) != len(s.Models) {
		t.Fatal("display catalog missing")
	}
	t.Logf("%s cold live %s, warm memory %s, persisted display %s", p, cold, memory, disk)
}
