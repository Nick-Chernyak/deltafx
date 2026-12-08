package providers

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"
)

type ClaudeAccountUsage struct {
	Plan      string
	Available bool
	Windows   []ClaudeUsageWindow
	Extra     *ClaudeExtraUsage
}

type ClaudeUsageWindow struct {
	Label    string
	Percent  *float64
	ResetsAt time.Time
}

type ClaudeExtraUsage struct {
	Enabled       bool
	Used, Limit   *int64 // Minor units of Currency.
	Currency      string
	DecimalPlaces *int
	Percent       *float64
}

// ClaudeLimits asks the signed-in CLI for its account-wide usage. Its temporary
// process has no chat turns, so its session counters are deliberately ignored.
func ClaudeLimits(ctx context.Context, workspace string) (ClaudeAccountUsage, error) {
	_, reply, err := claudeControlQuery(ctx, workspace, "", "get_usage")
	if err != nil {
		return ClaudeAccountUsage{}, err
	}
	return parseClaudeLimits(reply)
}

type claudeMeter struct {
	Kind    string
	Group   string
	Percent *float64
	Resets  string `json:"resets_at"`
	Scope   struct {
		Model, Surface struct {
			Name string `json:"display_name"`
		}
	}
}

func (m claudeMeter) label() string {
	var label string
	switch m.Kind {
	case "session":
		label = "5-hour window"
	case "weekly_all":
		label = "Weekly · All models"
	case "weekly_scoped":
		label = "Weekly"
	default:
		label = strings.ReplaceAll(m.Kind, "_", " ")
		if label == "" {
			label = m.Group
		}
		if label == "" {
			label = "Usage window"
		}
	}
	for _, scope := range []string{m.Scope.Model.Name, m.Scope.Surface.Name} {
		if scope != "" {
			label += " · " + scope
		}
	}
	return label
}

type claudeLegacyWindow struct {
	Name    string   `json:"display_name"`
	Percent *float64 `json:"utilization"`
	Resets  string   `json:"resets_at"`
}

type claudeLegacyExtra struct {
	Enabled       *bool    `json:"is_enabled"`
	Used          *float64 `json:"used_credits"`
	Limit         *float64 `json:"monthly_limit"`
	Percent       *float64 `json:"utilization"`
	Currency      string
	DecimalPlaces *int `json:"decimal_places"`
}

func minorUnits(v *float64) *int64 {
	if v == nil || *v < 0 || *v >= math.MaxInt64 {
		return nil
	}
	n := int64(math.Round(*v))
	return &n
}

func parseClaudeLimits(data json.RawMessage) (ClaudeAccountUsage, error) {
	var r struct {
		Plan      string `json:"subscription_type"`
		Available *bool  `json:"rate_limits_available"`
		Limits    *struct {
			Rows     []claudeMeter        `json:"limits"`
			FiveHour *claudeLegacyWindow  `json:"five_hour"`
			SevenDay *claudeLegacyWindow  `json:"seven_day"`
			OAuth    *claudeLegacyWindow  `json:"seven_day_oauth_apps"`
			Opus     *claudeLegacyWindow  `json:"seven_day_opus"`
			Sonnet   *claudeLegacyWindow  `json:"seven_day_sonnet"`
			Models   []claudeLegacyWindow `json:"model_scoped"`
			Extra    *claudeLegacyExtra   `json:"extra_usage"`
		} `json:"rate_limits"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return ClaudeAccountUsage{}, errors.New("Claude Code returned an unreadable usage report")
	}
	report := ClaudeAccountUsage{Plan: r.Plan}
	if r.Available == nil {
		return report, errors.New("Claude Code returned an unrecognized usage report")
	}
	if !*r.Available {
		return report, nil
	}
	limits := r.Limits
	if limits == nil {
		return report, errors.New("Claude Code could not fetch account limits")
	}
	add := func(label string, percent *float64, reset string) {
		t, _ := time.Parse(time.RFC3339, reset)
		report.Windows = append(report.Windows, ClaudeUsageWindow{Label: label, Percent: percent, ResetsAt: t})
	}
	if limits.Rows != nil {
		for _, row := range limits.Rows {
			add(row.label(), row.Percent, row.Resets)
		}
	} else {
		// Earlier CLI responses expose named windows. Newer responses include
		// both representations, with authoritative order and scope in limits[].
		for _, entry := range []struct {
			label string
			w     *claudeLegacyWindow
		}{
			{"5-hour window", limits.FiveHour}, {"Weekly · All models", limits.SevenDay},
			{"Weekly · OAuth apps", limits.OAuth}, {"Weekly · Opus", limits.Opus}, {"Weekly · Sonnet", limits.Sonnet},
		} {
			if entry.w != nil {
				add(entry.label, entry.w.Percent, entry.w.Resets)
			}
		}
		for _, w := range limits.Models {
			add("Weekly · "+w.Name, w.Percent, w.Resets)
		}
	}
	if e := limits.Extra; e != nil && e.Enabled != nil {
		report.Extra = &ClaudeExtraUsage{
			Enabled: *e.Enabled, Used: minorUnits(e.Used), Limit: minorUnits(e.Limit),
			Currency: e.Currency, DecimalPlaces: e.DecimalPlaces, Percent: e.Percent,
		}
	}
	if limits.Rows == nil && len(report.Windows) == 0 && report.Extra == nil {
		return report, errors.New("Claude Code returned no account limit data")
	}
	report.Available = true
	return report, nil
}
