package engine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"deltafx/internal/conversation"
	"deltafx/internal/providers"
)

// TestLiveNativeClaudeBenchmark compares the same fixture in two independent
// Claude sessions. Usage comes from Claude's own result, never a tokenizer.
func TestLiveNativeClaudeBenchmark(t *testing.T) {
	if os.Getenv("DFX_LIVE_NATIVE_BENCH") != "1" {
		t.Skip("set DFX_LIVE_NATIVE_BENCH=1 for the signed-in Claude comparison")
	}
	turns := benchInt(t, "DFX_BENCH_TURNS", 50, 4)
	repeats := benchInt(t, "DFX_BENCH_REPEATS", 1, 1)
	first := os.Getenv("DFX_BENCH_FIRST")
	if first == "" {
		first = "claude"
	}
	if first != "claude" && first != "dfx" {
		t.Fatal("DFX_BENCH_FIRST must be claude or dfx")
	}
	var maxRatio float64
	if raw := os.Getenv("DFX_BENCH_MAX_TOKEN_RATIO"); raw != "" {
		var err error
		maxRatio, err = strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(maxRatio) || math.IsInf(maxRatio, 0) || maxRatio <= 0 {
			t.Fatalf("invalid DFX_BENCH_MAX_TOKEN_RATIO %q", raw)
		}
	}
	model, effort := os.Getenv("DFX_BENCH_MODEL"), os.Getenv("DFX_BENCH_EFFORT")
	if model == "" {
		model = "sonnet"
	}
	if effort == "" {
		effort = "low"
	}
	var pause time.Duration
	if v := os.Getenv("DFX_BENCH_COLD_PAUSE"); v != "" {
		var err error
		pause, err = time.ParseDuration(v)
		if err != nil || pause < 0 {
			t.Fatalf("invalid DFX_BENCH_COLD_PAUSE %q", v)
		}
	}
	var report *os.File
	if name := os.Getenv("DFX_BENCH_REPORT"); name != "" {
		var err error
		report, err = os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer report.Close()
	}
	write := func(v any) {
		line, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		t.Log(string(line))
		if report != nil {
			if _, err := report.Write(append(line, '\n')); err != nil {
				t.Fatal(err)
			}
			if err := report.Sync(); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Setenv("DFX_HOME", t.TempDir())
	t.Setenv("DFX_CLAUDE_NATIVE", "1")
	version, err := exec.CommandContext(t.Context(), "claude", "--version").Output()
	if err != nil {
		t.Fatal(err)
	}
	write(map[string]any{
		"kind": "configuration", "turns": turns, "repeats": repeats, "first": first, "model": model, "effort": effort, "pause": pause.String(),
		"claude_version": strings.TrimSpace(string(version)), "max_token_ratio": maxRatio, "dfx_file_tools": []string{"Read", "Write", "Edit"}, "dfx_shell_tool": "mcp__dfx__shell",
	})
	for repeat := 0; repeat < repeats; repeat++ {
		key := fmt.Sprintf("quartz-%02d", repeat)
		names := []string{"claude", "dfx"}
		if (first == "dfx") != (repeat%2 == 1) {
			slices.Reverse(names)
		}
		var arms []*benchArm
		for _, name := range names {
			a := &benchArm{name: name, dir: t.TempDir(), model: model, effort: effort, sid: nativeUUID(), observed: make(chan benchObservation, 1)}
			for i := 0; i < turns; i++ {
				err := os.WriteFile(filepath.Join(a.dir, benchCard(i)), []byte(benchValue(repeat, i)+"\n"), 0600)
				if err != nil {
					t.Fatal(err)
				}
			}
			arms = append(arms, a)
			t.Cleanup(a.close)
		}
		for i := 0; i < turns; i++ {
			// Measure an idle cache independently of compact/restart. The
			// two sessions stay open with their histories intact.
			cold := pause > 0 && i == max(1, turns/3)
			if cold {
				select {
				case <-time.After(pause):
				case <-t.Context().Done():
					t.Fatal(t.Context().Err())
				}
			}
			if i == turns/2 {
				for _, a := range arms {
					r := a.step(t, repeat, i, "compact", "Remember the original session key for later replies.", nil)
					write(r)
					if !r.Valid {
						t.Fatal(r.Error)
					}
					a.close()
				}
			}
			pairedModel := ""
			for _, a := range arms {
				phase := "warm"
				if i == 0 {
					phase = "new_session"
				} else if i == turns/2 {
					phase = "after_compact_resume"
				} else if cold {
					phase = "after_idle"
				}
				prompt, check := benchTask(a.name, a.dir, repeat, i, key)
				r := a.step(t, repeat, i, phase, prompt, check)
				if r.Valid && (r.Model == "" || (pairedModel != "" && r.Model != pairedModel)) {
					r.Valid, r.Error = false, fmt.Sprintf("model mismatch in paired turn: %q, %q", pairedModel, r.Model)
				}
				pairedModel = r.Model
				write(r)
				if !r.Valid {
					t.Fatal(r.Error)
				}
			}
		}
		pairedTokens := map[string]int64{}
		for _, a := range arms {
			total := map[string]any{"kind": "total", "arm": a.name, "repeat": repeat, "root": a.root, "auxiliary": a.aux, "combined": a.root.plus(a.aux), "wall_ms": a.wall, "model_steps": a.steps, "unmeasured_root_rows": a.unmeasured}
			if a.unmeasured > 0 {
				total["root"], total["combined"] = nil, nil
				total["measured_root_subtotal"], total["measured_combined_subtotal"] = a.root, a.root.plus(a.aux)
			}
			if a.lastCumulative != nil && !a.cumulativeMissing && !a.cumulativeDecreased {
				withAux := a.lastCumulative.plus(a.aux)
				total["claude_all_models"], total["claude_all_models_plus_dfx_auxiliary"] = a.lastCumulative, withAux
				pairedTokens[a.name] = withAux.Fresh + withAux.CacheRead + withAux.CacheWrite + withAux.Output
			}
			write(total)
			a.close()
		}
		comparison := map[string]any{"kind": "comparison", "repeat": repeat, "all_reported_tokens": pairedTokens}
		direct, directOK := pairedTokens["claude"]
		hosted, hostedOK := pairedTokens["dfx"]
		if directOK && hostedOK && direct > 0 {
			ratio := float64(hosted) / float64(direct)
			comparison["dfx_to_claude_token_ratio"] = ratio
			write(comparison)
			if maxRatio > 0 && ratio > maxRatio {
				t.Fatalf("observed all-token ratio %.4f exceeds configured %.4f", ratio, maxRatio)
			}
		} else {
			comparison["usage_note"] = "Could not verify continuous cumulative Claude accounting across this pair."
			write(comparison)
			if maxRatio > 0 {
				t.Fatal(comparison["usage_note"])
			}
		}
	}
}

func benchInt(t *testing.T, name string, fallback, min int) int {
	t.Helper()
	if s := os.Getenv(name); s != "" {
		n, e := strconv.Atoi(s)
		if e != nil || n < min {
			t.Fatalf("%s must be at least %d", name, min)
		}
		return n
	}
	return fallback
}

func benchCard(i int) string { return fmt.Sprintf("card-%03d.txt", i) }
func benchValue(repeat, i int) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("dfx-comparison/%d/%d", repeat, i)))
	return fmt.Sprintf("%x", h[:8])
}

type benchObservation struct {
	answer      string
	model       string
	calls       []string
	compact     bool
	steps       int
	usage       conversation.TokenUsage
	sessionCost *float64
	modelUsage  json.RawMessage
	err         error
}

func benchTask(arm, dir string, repeat, i int, key string) (string, func(benchObservation) error) {
	prompt := fmt.Sprintf("Read %s using the file-reading tool. Its only line is today's value. ", benchCard(i))
	if i == 0 {
		prompt += "Remember this session key for every subsequent reply, including after compaction: " + key + ". "
	}
	required := []string{"Read"}
	target := ""
	switch i % 4 {
	case 0:
		target = fmt.Sprintf("output-%03d.txt", i)
		prompt += "Use the file-writing tool to create " + target + " containing just today's value. "
		required = append(required, "Write")
	case 1:
		target = fmt.Sprintf("output-%03d.txt", i-1)
		prompt += "Use the file-editing tool to replace the previous value in " + target + " with today's value. "
		required = append(required, "Edit")
	case 2:
		prompt += "Use the shell tool to run exactly `git --version` once in this workspace. "
		required = append(required, "Bash")
	}
	prompt += "Do only the specified work. Reply with exactly the original session key, one space and today's value."
	check := func(o benchObservation) error {
		expected := benchValue(repeat, i)
		if strings.TrimSpace(o.answer) != key+" "+expected {
			return fmt.Errorf("wrong final answer on turn %d: %q", i, o.answer)
		}
		for _, name := range required {
			if !slices.ContainsFunc(o.calls, func(actual string) bool { return benchToolMatches(arm, name, actual) }) {
				return fmt.Errorf("turn %d did not successfully use %s (used %v)", i, name, o.calls)
			}
		}
		if target != "" {
			b, e := os.ReadFile(filepath.Join(dir, target))
			if e != nil || strings.TrimSpace(string(b)) != expected {
				return fmt.Errorf("incorrect contents of %s: %q (%v)", target, b, e)
			}
		}
		return nil
	}
	return prompt, check
}

type benchTokens struct {
	Fresh      int64 `json:"fresh"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
	Output     int64 `json:"output"`
}

func (u benchTokens) plus(v benchTokens) benchTokens {
	return benchTokens{u.Fresh + v.Fresh, u.CacheRead + v.CacheRead, u.CacheWrite + v.CacheWrite, u.Output + v.Output}
}
func benchUsage(u conversation.TokenUsage) (benchTokens, error) {
	if u.Input == nil || u.CacheRead == nil || u.CacheWrite == nil || u.Output == nil {
		return benchTokens{}, errors.New("provider omitted token counts")
	}
	fresh := *u.Input - *u.CacheRead - *u.CacheWrite
	if fresh < 0 {
		return benchTokens{}, errors.New("inconsistent token counts")
	}
	return benchTokens{fresh, *u.CacheRead, *u.CacheWrite, *u.Output}, nil
}

// modelUsage includes work Claude performs outside the main result.usage
// loop (for example during compaction). Its per-model values are cumulative.
func benchCumulative(raw json.RawMessage) *benchTokens {
	var models map[string]struct {
		InputTokens, OutputTokens, CacheReadInputTokens, CacheCreationInputTokens *int64
	}
	if json.Unmarshal(raw, &models) != nil || len(models) == 0 {
		return nil
	}
	var sum benchTokens
	for _, m := range models {
		if m.InputTokens == nil || m.OutputTokens == nil || m.CacheReadInputTokens == nil || m.CacheCreationInputTokens == nil ||
			*m.InputTokens < 0 || *m.OutputTokens < 0 || *m.CacheReadInputTokens < 0 || *m.CacheCreationInputTokens < 0 {
			return nil
		}
		sum = sum.plus(benchTokens{*m.InputTokens, *m.CacheReadInputTokens, *m.CacheCreationInputTokens, *m.OutputTokens})
	}
	return &sum
}

type benchArm struct {
	name, dir, model, effort, sid string
	client                        *Client
	events                        <-chan error
	input                         chan providers.NativeInput
	stop                          context.CancelFunc
	resume                        bool
	observed                      chan benchObservation
	root, aux                     benchTokens
	unmeasured                    int
	lastCumulative                *benchTokens
	cumulativeMissing             bool
	cumulativeDecreased           bool
	steps                         int
	wall                          int64
}

func benchToolMatches(arm, required, actual string) bool {
	if required == "Bash" {
		if arm == "dfx" {
			return actual == "mcp__dfx__shell"
		}
		return actual == "Bash" || actual == "PowerShell"
	}
	return required == actual
}

func benchToolInventory(arm string, tools []string) error {
	for _, name := range []string{"Read", "Edit", "Write"} {
		if !slices.Contains(tools, name) {
			return fmt.Errorf("%s is missing native tool %s", arm, name)
		}
	}
	for _, name := range tools {
		if err := benchToolOwnership(arm, name); err != nil {
			return err
		}
	}
	return nil
}

func benchToolOwnership(arm, name string) error {
	switch name {
	case "mcp__dfx__edit_file", "mcp__dfx__write_file":
		return fmt.Errorf("%s exposed duplicate file tool %s", arm, name)
	case "Bash", "PowerShell":
		if arm == "dfx" {
			return fmt.Errorf("dfx exposed native shell %s", name)
		}
	case "mcp__dfx__shell":
		if arm == "claude" {
			return fmt.Errorf("standalone Claude exposed the dfx shell")
		}
	}
	return nil
}

func TestNativeBenchmarkChecksToolOwnershipAndUnknownUsage(t *testing.T) {
	native := []string{"Read", "Edit", "Write"}
	for _, arm := range []string{"claude", "dfx"} {
		if err := benchToolInventory(arm, native); err != nil {
			t.Fatal(err)
		}
		for _, name := range native {
			if !benchToolMatches(arm, name, name) {
				t.Fatalf("%s rejected native %s", arm, name)
			}
		}
		for _, alias := range []string{"mcp__dfx__write_file", "mcp__dfx__edit_file"} {
			if benchToolInventory(arm, append(slices.Clone(native), alias)) == nil || benchToolMatches(arm, "Write", alias) || benchToolMatches(arm, "Edit", alias) {
				t.Fatalf("%s accepted duplicate %s", arm, alias)
			}
		}
	}
	if !benchToolMatches("dfx", "Bash", "mcp__dfx__shell") || benchToolMatches("claude", "Bash", "mcp__dfx__shell") ||
		benchToolMatches("dfx", "Bash", "Bash") || benchToolInventory("dfx", append(native, "Bash")) == nil ||
		benchToolInventory("claude", append(native, "mcp__dfx__shell")) == nil {
		t.Fatal("shell ownership mismatch")
	}
	if benchToolInventory("dfx", []string{"Read", "Write"}) == nil || !benchToolMatches("claude", "Bash", "PowerShell") {
		t.Fatal("incorrect validation of missing native Edit or a standalone shell")
	}
	if _, err := benchUsage(conversation.TokenUsage{}); err == nil {
		t.Fatal("missing usage was counted as a measured zero")
	}
	all := benchCumulative(json.RawMessage(`{"one":{"inputTokens":2,"outputTokens":3,"cacheReadInputTokens":5,"cacheCreationInputTokens":7},"two":{"inputTokens":11,"outputTokens":13,"cacheReadInputTokens":17,"cacheCreationInputTokens":19}}`))
	if all == nil || *all != (benchTokens{13, 22, 26, 16}) || benchCumulative(json.RawMessage(`{"one":{"inputTokens":0}}`)) != nil {
		t.Fatal("incomplete or nested cumulative counters were miscounted", all)
	}
}

// Wrap the decoder callback without changing the model-facing request.
func (a *benchArm) observe(next func(providers.NativeEvent) error) func(providers.NativeEvent) error {
	var o benchObservation
	return func(e providers.NativeEvent) error {
		switch e.Kind {
		case "init":
			var wire struct{ Tools []string }
			if err := json.Unmarshal(e.Raw, &wire); err != nil {
				return err
			}
			if err := benchToolInventory(a.name, wire.Tools); err != nil {
				return err
			}
		case "tool_result":
			// A deferred tool can become visible after init.
			if err := benchToolOwnership(a.name, e.Call.Name); err != nil {
				return err
			}
			if !e.IsError {
				o.calls = append(o.calls, e.Call.Name)
			}
		case "compact":
			o.compact = true
		case "result":
			var wire struct {
				Steps      int             `json:"num_turns"`
				Cost       *float64        `json:"total_cost_usd"`
				ModelUsage json.RawMessage `json:"modelUsage"`
			}
			if err := json.Unmarshal(e.Raw, &wire); err != nil {
				return err
			}
			o.steps, o.answer, o.usage, o.model = wire.Steps, e.Text, e.Reply.Usage, e.Reply.Model
			o.sessionCost, o.modelUsage = wire.Cost, wire.ModelUsage
			if e.IsError {
				o.err = errors.New(e.Text)
			}
			a.observed <- o
			o = benchObservation{}
		}
		return next(e)
	}
}

func (a *benchArm) open(ctx context.Context) error {
	if a.name == "dfx" {
		if a.client != nil {
			return nil
		}
		id := ""
		if a.resume {
			id = a.sid
		}
		c, err := Open(ctx, "claude", a.dir, id, nil)
		if err != nil {
			return err
		}
		a.client = c
		if c.j.Native == nil {
			return errors.New("benchmark requires the native dfx provider; the selected journal is using the legacy loop")
		}
		if !a.resume {
			c.j.Model, c.j.Effort = a.model, a.effort
			if err := saveJournal(&c.j); err != nil {
				return err
			}
			a.sid = c.ID
		}
		c.nativeRun = func(ctx context.Context, o providers.NativeOptions, in <-chan providers.NativeInput, next func(providers.NativeEvent) error) error {
			return providers.NativeRun(ctx, o, in, a.observe(next))
		}
		return nil
	}
	if a.input != nil {
		return nil
	}
	life, stop := context.WithCancel(context.Background())
	a.stop = stop
	in := make(chan providers.NativeInput)
	done := make(chan error, 1)
	a.input, a.events = in, done
	o := providers.NativeOptions{Workspace: a.dir, SessionID: a.sid, Resume: a.resume, Model: a.model, Effort: a.effort}
	o.Allow = func(_ context.Context, call conversation.Call) (bool, string) {
		var args struct {
			Path    string `json:"file_path"`
			Command string
		}
		if json.Unmarshal(call.Arguments, &args) != nil {
			return false, "Invalid fixture arguments."
		}
		if call.Name == "Bash" || call.Name == "PowerShell" {
			return strings.TrimSpace(args.Command) == "git --version", "Only git --version is part of this fixture."
		}
		if call.Name == "Read" || call.Name == "Write" || call.Name == "Edit" {
			p := args.Path
			if !filepath.IsAbs(p) {
				p = filepath.Join(a.dir, p)
			}
			rel, err := filepath.Rel(a.dir, p)
			return err == nil && filepath.IsLocal(rel) && filepath.Dir(rel) == "." && (strings.HasPrefix(rel, "card-") || strings.HasPrefix(rel, "output-")), "Only fixture files may be accessed."
		}
		return false, "The fixture uses Read, Edit, Write and a version check."
	}
	go func() {
		done <- providers.NativeRun(life, o, in, a.observe(func(providers.NativeEvent) error { return nil }))
	}()
	return nil
}

func (a *benchArm) close() {
	if a.client != nil {
		a.client.Close()
		a.client = nil
		a.resume = true
	}
	if a.input != nil {
		close(a.input)
		select {
		case <-a.events:
		case <-time.After(5 * time.Second):
			a.stop()
		}
		a.stop()
		a.input = nil
		a.resume = true
	}
}

type benchRow struct {
	Arm         string                 `json:"arm"`
	Repeat      int                    `json:"repeat"`
	Turn        int                    `json:"turn"`
	Phase       string                 `json:"phase"`
	Model       string                 `json:"model"`
	Root        *benchTokens           `json:"root"`
	NativeDelta *benchTokens           `json:"claude_all_models_turn,omitempty"`
	Auxiliary   map[string]benchTokens `json:"auxiliary,omitempty"`
	AuxModels   map[string][]string    `json:"auxiliary_models,omitempty"`
	Combined    *benchTokens           `json:"combined"`
	UsageNote   string                 `json:"usage_note,omitempty"`
	Steps       int                    `json:"model_steps"`
	Tools       []string               `json:"completed_tools,omitempty"`
	WallMS      int64                  `json:"wall_ms"`
	SessionCost *float64               `json:"claude_cumulative_estimated_usd,omitempty"`
	ModelUsage  json.RawMessage        `json:"claude_cumulative_model_usage,omitempty"`
	Valid       bool                   `json:"valid"`
	Error       string                 `json:"error,omitempty"`
}

func (a *benchArm) step(t *testing.T, repeat, i int, phase, prompt string, check func(benchObservation) error) benchRow {
	t.Helper()
	row := benchRow{Arm: a.name, Repeat: repeat, Turn: i + 1, Phase: phase, Auxiliary: map[string]benchTokens{}, AuxModels: map[string][]string{}}
	start := time.Now()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	err := a.open(ctx)
	var before int
	if err == nil && a.client != nil {
		before = len(a.client.j.Usage)
		if phase == "compact" {
			_, err = a.client.Compact(ctx, prompt)
		} else {
			err = a.client.Prompt(ctx, prompt, nil)
		}
	} else if err == nil {
		kind := "user"
		if phase == "compact" {
			kind = "compact"
		}
		select {
		case a.input <- providers.NativeInput{Kind: kind, ID: nativeUUID(), Text: prompt}:
		case err = <-a.events:
			a.stop()
			a.input = nil
		case <-ctx.Done():
			err = ctx.Err()
		}
	}
	var o benchObservation
	if err == nil {
		select {
		case o = <-a.observed:
			err = o.err
		case err = <-a.events:
			a.stop()
			a.input = nil
		case <-ctx.Done():
			err = ctx.Err()
		}
	}
	if err == nil {
		row.Model, row.Tools, row.Steps = o.model, o.calls, o.steps
		row.SessionCost, row.ModelUsage = o.sessionCost, o.modelUsage
		at := benchCumulative(o.modelUsage)
		if prev := a.lastCumulative; prev != nil && at != nil && (at.Fresh < prev.Fresh || at.CacheRead < prev.CacheRead || at.CacheWrite < prev.CacheWrite || at.Output < prev.Output) {
			a.cumulativeDecreased = true
		}
		if at != nil && !a.cumulativeMissing && !a.cumulativeDecreased {
			delta := *at
			if prev := a.lastCumulative; prev != nil {
				delta = benchTokens{at.Fresh - prev.Fresh, at.CacheRead - prev.CacheRead, at.CacheWrite - prev.CacheWrite, at.Output - prev.Output}
			}
			row.NativeDelta = &delta
		}
		a.cumulativeMissing = at == nil
		if at != nil {
			a.lastCumulative = at
		}
		u, usageErr := benchUsage(o.usage)
		if usageErr == nil {
			combined := u
			row.Root, row.Combined = &u, &combined
			a.root = a.root.plus(u)
		} else {
			a.unmeasured++
			row.UsageNote = usageErr.Error()
			// A local slash command can succeed without a result.usage
			// measurement. Keep that uncertainty in the session total.
			if phase != "compact" {
				err = usageErr
			}
		}
		if err == nil && check != nil {
			err = check(o)
		}
		if err == nil && phase == "compact" && !o.compact {
			err = errors.New("native compaction boundary was not observed")
		}
	}
	if a.client != nil {
		for _, r := range a.client.j.Usage[before:] {
			if r.Purpose == "turn" || r.Purpose == "native compact" {
				continue
			}
			if !slices.Contains(row.AuxModels[r.Purpose], r.Model) {
				row.AuxModels[r.Purpose] = append(row.AuxModels[r.Purpose], r.Model)
			}
			u, e := benchUsage(r.TokenUsage)
			if e != nil {
				err = errors.Join(err, fmt.Errorf("%s: %w", r.Purpose, e))
				continue
			}
			row.Auxiliary[r.Purpose] = row.Auxiliary[r.Purpose].plus(u)
			if row.Combined != nil {
				*row.Combined = row.Combined.plus(u)
			}
			a.aux = a.aux.plus(u)
		}
	}
	row.WallMS = time.Since(start).Milliseconds()
	a.steps += row.Steps
	a.wall += row.WallMS
	row.Valid = err == nil
	if err != nil {
		row.Error = err.Error()
	}
	return row
}
