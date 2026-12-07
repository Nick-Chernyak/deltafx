package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"deltafx/internal/mods"
)

type EndpointChoice struct{ ID, Name string }
type modMetadata struct {
	ContextWindow int                                   `json:"context_window"`
	MaxOutput     int                                   `json:"max_output_tokens"`
	Tools         *bool                                 `json:"supports_tool_use"`
	Vision        *bool                                 `json:"supports_vision"`
	LimitField    string                                `json:"output_limit_field"`
	Request       map[string]json.RawMessage            `json:"request"`
	Efforts       map[string]map[string]json.RawMessage `json:"reasoning_efforts"`
}
type modRoute struct {
	Protocol string
	BaseURL  string `json:"base_url"`
	Auth     struct {
		Type, Env string
		Command   []string
	}
	Headers     map[string]struct{ Env string }
	FetchModels bool                   `json:"fetch_models"`
	ChoiceMode  string                 `json:"tool_choice_mode"`
	Metadata    map[string]modMetadata `json:"model_metadata"`
	Defaults    modMetadata            `json:"model_defaults"`
	Reviewer    string                 `json:"reviewer_model"`
	Title       string                 `json:"title_model"`
	VisionModel string                 `json:"vision_model"`
	Timeouts    struct {
		Connect int `json:"connect_ms"`
		First   int `json:"first_response_ms"`
		Stall   int `json:"stall_ms"`
	}
	id, root string
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
var modID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
var modRef = regexp.MustCompile(`^mod/[a-z0-9-]+/[A-Za-z0-9_-]+/[0-9a-f]{64}$`)

func IsProviderRef(s string) bool { return s == "claude" || s == "codex" || modRef.MatchString(s) }

// Persist the reviewed package digest in the chat's provider ID. Replacing
// an endpoint or its auth helper can never reroute an existing transcript.
func modRoutes() (map[string]modRoute, error) {
	bs, err := mods.Enabled()
	if err != nil {
		return nil, err
	}
	out := map[string]modRoute{}
	for _, b := range bs {
		for name, raw := range b.Providers {
			if !modID.MatchString(name) {
				return nil, fmt.Errorf("invalid provider name in mod %s", b.Name)
			}
			r, err := parseRoute(raw)
			if err != nil {
				return nil, fmt.Errorf("mod %s provider %s: %w", b.Name, name, err)
			}
			r.id, r.root = name, b.Root
			out["mod/"+b.Name+"/"+name+"/"+b.Digest] = r
		}
	}
	return out, nil
}
func ModChoices() ([]EndpointChoice, error) {
	routes, err := modRoutes()
	if err != nil {
		return nil, err
	}
	var out []EndpointChoice
	for _, key := range slices.Sorted(maps.Keys(routes)) {
		r := routes[key]
		out = append(out, EndpointChoice{key, r.id + " · " + r.BaseURL})
	}
	return out, nil
}
func lookupMod(ref string) (modRoute, error) {
	routes, err := modRoutes()
	if err != nil {
		return modRoute{}, err
	}
	r, ok := routes[ref]
	if !ok {
		return r, errors.New("the reviewed provider version for this chat is unavailable; enable its mod or choose a provider for a new chat")
	}
	return r, nil
}
func parseRoute(raw []byte) (modRoute, error) {
	var r modRoute
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&r); err != nil {
		return r, err
	}
	switch r.Protocol {
	case "openai-chat-completions", "openai-responses", "anthropic-messages":
	default:
		return r, errors.New("unsupported provider protocol")
	}
	u, err := url.Parse(r.BaseURL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return r, errors.New("invalid provider base_url")
	}
	loopback := strings.EqualFold(u.Hostname(), "localhost") || net.ParseIP(u.Hostname()).IsLoopback()
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback) {
		return r, errors.New("base_url must use HTTPS or loopback HTTP")
	}
	r.BaseURL = strings.TrimRight(r.BaseURL, "/")
	switch r.Auth.Type {
	case "none":
		if r.Auth.Env != "" || len(r.Auth.Command) > 0 {
			return r, errors.New("unexpected auth fields")
		}
	case "bearer":
		if !envName.MatchString(r.Auth.Env) || len(r.Auth.Command) > 0 {
			return r, errors.New("invalid bearer auth slot")
		}
	case "command":
		if r.Auth.Env != "" || len(r.Auth.Command) == 0 || len(r.Auth.Command) > 16 {
			return r, errors.New("invalid credential helper argv")
		}
	default:
		return r, errors.New("invalid auth.type")
	}
	for k, v := range r.Headers {
		switch strings.ToLower(k) {
		case "authorization", "content-length", "host", "accept", "content-type", "accept-encoding", "user-agent", "connection", "transfer-encoding", "proxy-authorization":
			return r, fmt.Errorf("reserved header %s", k)
		}
		if !envName.MatchString(v.Env) {
			return r, errors.New("invalid header env slot")
		}
	}
	if r.ChoiceMode != "" && r.ChoiceMode != "omit" && r.ChoiceMode != "send" {
		return r, errors.New("invalid tool_choice_mode")
	}
	for _, v := range []int{r.Timeouts.Connect, r.Timeouts.First, r.Timeouts.Stall} {
		if v < 0 || v > 86400000 {
			return r, errors.New("invalid provider timeout")
		}
	}
	return r, nil
}
func (r modRoute) meta(id string) modMetadata {
	m := r.Metadata[id]
	d := r.Defaults
	if m.MaxOutput == 0 {
		m.MaxOutput = d.MaxOutput
	}
	if m.ContextWindow == 0 {
		m.ContextWindow = d.ContextWindow
	}
	if m.LimitField == "" {
		m.LimitField = d.LimitField
	}
	if m.Tools == nil {
		m.Tools = d.Tools
	}
	if m.Vision == nil {
		m.Vision = d.Vision
	}
	if m.Request == nil {
		m.Request = d.Request
	}
	if m.Efforts == nil {
		m.Efforts = d.Efforts
	}
	return m
}
func discoverMod(ctx context.Context, ref, model string) (Selection, error) {
	r, err := lookupMod(ref)
	if err != nil {
		return Selection{}, err
	}
	return r.selection(ctx, model)
}
func (r modRoute) selection(ctx context.Context, model string) (Selection, error) {
	ids := slices.Sorted(maps.Keys(r.Metadata))
	if r.FetchModels {
		var resp struct{ Data []struct{ ID string } }
		if err := r.jsonRequest(ctx, "/models", nil, &resp); err != nil && len(ids) == 0 && model == "" {
			return Selection{}, err
		}
		for _, v := range resp.Data {
			if v.ID != "" && len(v.ID) <= 256 {
				ids = append(ids, v.ID)
			}
		}
		slices.Sort(ids)
		ids = slices.Compact(ids)
	}
	var s Selection
	if model != "" && !slices.Contains(ids, model) {
		ids = append(ids, model)
	}
	if len(ids) == 0 {
		return s, errors.New("this provider has no advertised models; set /model <model-id>")
	}
	if model == "" {
		model = ids[0]
	}
	for _, id := range ids {
		levels := slices.Sorted(maps.Keys(r.meta(id).Efforts))
		s.Models = append(s.Models, ModelChoice{Value: id, Name: id, ID: id, Efforts: levels})
		if id == model {
			s.Model, s.Efforts = id, levels
		}
	}
	return s, nil
}
func msOr(ms int, fallback time.Duration) time.Duration {
	if ms > 0 {
		return time.Duration(ms) * time.Millisecond
	}
	return fallback
}
