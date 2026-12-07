package engine

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLiveChatModelChangeAndResume(t *testing.T) {
	p := os.Getenv("DFX_LIVE_SELECTION")
	if p == "" {
		t.Skip("set DFX_LIVE_SELECTION to verify chat model and effort through a signed-in provider")
	}
	t.Setenv("DFX_HOME", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	opts, err := InspectSettings(ctx, p, "")
	if err != nil || len(opts) != 2 || len(opts[0].Options) <= 1 {
		t.Fatal(opts, err)
	}
	path, model, served := t.TempDir(), "", ""
	c, err := Open(ctx, p, path, "", func(e Event) {
		if e.Kind == "model" {
			served = e.Text
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if p == "claude" {
		model = "haiku"
	} else {
		for _, v := range opts[0].Options {
			if v.Value != "default" && v.Value != opts[0].EffectiveValue {
				model = v.Value
				break
			}
		}
	}
	opts, err = c.Configure(ctx, "model", model)
	if err != nil {
		t.Fatal(err)
	}
	expected := opts[0].EffectiveValue
	if expected == "" {
		t.Fatal("selected model has no resolved ID")
	}
	if !slices.ContainsFunc(opts[1].Options, func(v ConfigValue) bool { return v.Value == "low" }) {
		t.Fatal("expected low effort for test model", model)
	}
	opts, err = c.Configure(ctx, "effort", "low")
	if err != nil || opts[1].EffectiveValue != "low" {
		t.Fatal(opts, err)
	}
	if err = c.Prompt(ctx, "Reply with the single word violet. Do not call tools.", nil); err != nil {
		t.Fatal(err)
	}
	if served == "" || !strings.EqualFold(served, expected) {
		t.Fatalf("expected %q, model reported %q", expected, served)
	}
	id := c.ID
	c.Close()
	opts, err = InspectSettings(ctx, p, id)
	if err != nil || opts[0].CurrentValue != model || opts[0].EffectiveValue != expected || opts[1].CurrentValue != "low" {
		t.Fatal(opts, err)
	}
	t.Logf("Selected %s with low effort, served by %s, settings survived reopening", model, served)
}
