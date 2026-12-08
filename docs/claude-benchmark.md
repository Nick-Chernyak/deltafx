# Claude Code session benchmark

## Historical measurements with dfx MCP file tools

The two recorded comparisons used Claude Code 2.1.337. Standalone Claude used its built-in file and shell tools. The dfx integration at the time used Claude's `Read` and the MCP tools `mcp__dfx__write_file`, `mcp__dfx__edit_file` and `mcp__dfx__shell`. The current integration uses Claude's built-in `Write` and `Edit`. Measuring its token usage requires a new run.

The longer pair completed 50 tasks per arm on `claude-sonnet-5-5` with low effort. Both sessions completed manual compaction after task 25, closed, resumed and returned the original session key. Each task verified its reply and required tool results. The table uses the last cumulative Claude counters plus all dfx reviewer calls. The raw report was generated before the final comparison row was added to the benchmark. [Per-turn JSONL](benchmarks/claude-2.1.337-sonnet-5-5.jsonl)

| Counter | Standalone Claude Code | dfx with MCP file tools, including review |
| --- | ---: | ---: |
| Fresh input | 2,446 | 2,429 |
| Cache reads | 4,243,861 | 2,693,548 |
| Cache writes | 41,490 | 80,994 |
| Output | 11,809 | 13,368 |
| **Total tokens processed** | **4,299,606** | **2,790,339** |
| Main-loop steps reported | 139 | 145 |
| Wall time across tasks and compaction | 173 s | 212 s |

On this workload dfx processed 35.1% fewer tokens. Most of the difference came from fewer cache reads. Its reviewer used 49,479 tokens, including 41,541 cache-write tokens. Category prices differ, so 35.1% describes traffic. The run used two independent headless CLI sessions with the same model, effort, user settings, controlled fixture permissions and no idle interval for cache expiry. Standalone Claude used its built-in tools. File checkpointing was disabled for both arms in this recorded run. Subsequent runs apply that override only to dfx. Measurements for other models, tool sets, cache expiry and repeated pairs require their own runs.

### Reverse-order check

The shorter pair ran dfx first on each of ten tasks, with compaction and resume after task five. The totals including the dfx reviewer were 533,677 tokens for dfx and 818,149 for standalone Claude Code (34.8% fewer for dfx). Dfx used 493,990 cache-read tokens and 33,093 cache-write tokens. Standalone Claude used 785,295 and 27,163 respectively. [Reverse-order JSONL](benchmarks/claude-2.1.337-dfx-first-10.jsonl)

The first five tasks give the closest comparison across runs because both arms still had their initial context. With Claude first, those tasks used 377,235 tokens for Claude and 246,691 for dfx. With dfx first, they used 377,235 and 246,698. The observed gap persisted in both orders. These runs reused the task text and account, and the provider controlled cache residency throughout.

## Run the comparison with native file tools

The paired test runs a signed-in Claude Code session alongside a production dfx session. Both use Claude's built-in `Read`, `Write` and `Edit`. The shell task uses a built-in shell in standalone Claude and `mcp__dfx__shell` in dfx. Dfx uses its normal approval policy and journal. Both arms receive the same prompts, model, effort and fixture contents, with separate workspaces and native session IDs. The test uses a temporary dfx profile and the existing Claude login.

Run from the repository root in PowerShell. Each arm runs 50 user turns plus one manual compaction. These are live model requests.

```powershell
$env:DFX_LIVE_NATIVE_BENCH = '1'
$env:DFX_BENCH_MODEL = 'sonnet'
$env:DFX_BENCH_EFFORT = 'low'
$env:DFX_BENCH_REPORT = Join-Path $PWD ('claude-comparison-' + (Get-Date -Format 'yyyyMMdd-HHmmss') + '.jsonl')
go test ./internal/engine -run '^TestLiveNativeClaudeBenchmark$' -v -count=1 -timeout=3h
```

Set `DFX_BENCH_TURNS=4` for a smoke run that covers all four task types. Set `DFX_BENCH_FIRST=dfx` to run dfx first on every task of the first pair. The default is `claude`. `DFX_BENCH_REPEATS` controls independent paired runs and alternates the order on successive pairs. `DFX_BENCH_COLD_PAUSE` accepts a Go duration such as `65m` to leave both sessions open and idle one third of the way through the workload. The next turn is recorded as `after_idle`. Compaction and restart occur independently at the midpoint. Increase the Go test timeout for longer runs. Use a new report filename on each invocation.

The test checks the tool inventory when each CLI session opens. Duplicate dfx MCP file writers or a native shell exposed in the dfx arm fail the run. Each arm reads unique fixture values, creates and edits files, runs `git --version` and remembers a session key across compaction and restart. A valid row requires the expected answer, file contents and successfully completed tools. The compact row requires Claude's native compaction event. A failed row stops the comparison and preserves the partial report. Ordinary unit tests skip the live run.

Each JSON line records a turn or a total. `root` reports the Claude result's fresh input, cache reads, cache writes and output. `auxiliary` breaks out dfx calls such as its permission reviewer. `combined` includes both. `model_steps` comes from Claude's `num_turns`. Wall time includes dfx tool execution and review. A new process or session can still read a warm provider cache. Interpret the measured read and write counts alongside the phase and pause. Compare rows from valid runs using the same concrete model and effort. Repeated pairs help distinguish transport overhead from variation in Claude's tool choices.

The report also preserves Claude's cumulative per-model usage and client-side USD estimate when present. Read the latest cumulative value for each session. Adding those snapshots together would count earlier turns repeatedly. The benchmark uses an empty dfx profile and leaves the existing Claude login and user-level Claude settings in effect. [Anthropic usage accounting](https://code.claude.com/docs/en/agent-sdk/cost-tracking#track-costs-in-streaming-input-mode)

Claude 2.1.337 reports zero main-loop usage for manual compaction. Its session-level counters include the summarizer. `claude_all_models_turn` shows their increase, including compaction work. If the main-loop counters are missing, the compact row and full-session main-loop total contain `null`. The available subtotal and number of unmeasured rows remain available. A missing main-loop measurement on a regular model turn fails the run.

The final comparison uses Claude's latest cumulative counters across all models and adds dfx's external reviewer calls. It sums fresh input, cache reads, cache writes and output with equal weight. These token totals and their ratio measure traffic. The provider prices those categories differently. To fail a run where the dfx arm processes more tokens, set `DFX_BENCH_MAX_TOKEN_RATIO=1.0`. The gate runs for each complete pair and fails if cumulative totals are unavailable or decrease across resume. Without a threshold the comparison is descriptive.
