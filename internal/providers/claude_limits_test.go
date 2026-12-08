package providers

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestClaudeLimitRows(t *testing.T) {
	raw := `{
		"subscription_type":"max","rate_limits_available":true,
		"session":{"total_cost_usd":999},
		"rate_limits":{
			"limits":[
				{"kind":"session","percent":0,"resets_at":"2030-07-14T20:00:00+02:00"},
				{"kind":"weekly_scoped","scope":{"model":{"display_name":"Sonnet"}},"percent":62.5},
				{"kind":"future_meter","scope":{"surface":{"display_name":"Desktop"}}}
			],
			"five_hour":{"utilization":71},
			"extra_usage":{"is_enabled":true,"monthly_limit":1250,"used_credits":42,
				"currency":"USD","decimal_places":2,"utilization":3.36}
		}
	}`
	r, err := parseClaudeLimits([]byte(raw))
	if err != nil || r.Plan != "max" || !r.Available || len(r.Windows) != 3 {
		t.Fatalf("report %+v, error %v", r, err)
	}
	first, scoped, future := r.Windows[0], r.Windows[1], r.Windows[2]
	if first.Percent == nil || *first.Percent != 0 || !first.ResetsAt.Equal(time.Date(2030, 7, 14, 18, 0, 0, 0, time.UTC)) {
		t.Fatalf("5-hour window %+v", first)
	}
	if scoped.Label != "Weekly · Sonnet" || *scoped.Percent != 62.5 || !scoped.ResetsAt.IsZero() {
		t.Fatalf("scoped window %+v", scoped)
	}
	if future.Label != "future meter · Desktop" || future.Percent != nil {
		t.Fatalf("unknown meter %+v", future)
	}
	e := r.Extra
	if e == nil || !e.Enabled || *e.Used != 42 || *e.Limit != 1250 || *e.Percent != 3.36 || e.Currency != "USD" || *e.DecimalPlaces != 2 {
		t.Fatalf("extra usage %+v", e)
	}
}

func TestClaudeLimitAvailability(t *testing.T) {
	for _, tt := range []struct {
		name, body string
		available  bool
		wantErr    bool
	}{
		{"no plan limits", `"rate_limits_available":false`, false, false},
		{"network failure", `"rate_limits_available":true,"rate_limits":null`, false, true},
		{"no limit data", `"rate_limits_available":true,"rate_limits":{}`, false, true},
		{"server reports no windows", `"rate_limits_available":true,"rate_limits":{"limits":[],"five_hour":{"utilization":90}}`, true, false},
		{"unrecognized schema", `"session":{}`, false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, err := parseClaudeLimits([]byte(`{"subscription_type":"pro",` + tt.body + `}`))
			if (err != nil) != tt.wantErr || r.Plan != "pro" || r.Available != tt.available || len(r.Windows) != 0 {
				t.Fatalf("report %+v, error %v", r, err)
			}
		})
	}
}

func TestClaudeLegacyLimits(t *testing.T) {
	r, err := parseClaudeLimits([]byte(`{"rate_limits_available":true,"rate_limits":{
		"five_hour":{"utilization":0},"seven_day":{"resets_at":"future format"},
		"model_scoped":[{"display_name":"Future model","utilization":11}],
		"extra_usage":{"is_enabled":false}
	}}`))
	if err != nil || !r.Available || len(r.Windows) != 3 {
		t.Fatalf("report %+v, error %v", r, err)
	}
	if *r.Windows[0].Percent != 0 || r.Windows[1].Percent != nil || !r.Windows[1].ResetsAt.IsZero() || r.Windows[2].Label != "Weekly · Future model" {
		t.Fatalf("windows %+v", r.Windows)
	}
	if r.Extra == nil || r.Extra.Enabled || r.Extra.Used != nil || r.Extra.Limit != nil {
		t.Fatalf("extra usage %+v", r.Extra)
	}
}

func TestClaudeLimitsAlreadyCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ClaudeLimits(ctx, ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want cancellation", err)
	}
}

func TestLiveClaudeAccountLimits(t *testing.T) {
	if os.Getenv("DFX_TEST_CLAUDE_LIMITS") != "1" {
		t.Skip("set DFX_TEST_CLAUDE_LIMITS=1 with a signed-in Claude subscription")
	}
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	r, err := ClaudeLimits(context.Background(), dir)
	if err != nil || !r.Available || len(r.Windows) == 0 {
		t.Fatalf("Claude returned %d account windows, available %v, error %v", len(r.Windows), r.Available, err)
	}
}
