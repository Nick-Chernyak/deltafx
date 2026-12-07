# What the agent actually sees

The starting point is the FX system prompt at `ee0b345`. Both files have 37 bullet instructions in the same order. A line-by-line comparison gives 33 exact matches. Two more differ only in the product name. Four lines differ in total. [Pinned FX prompt](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/builtins/system_prompt.md) · [Embedded Δf prompt](../internal/engine/system_prompt.md)

| Where | What changed |
| --- | --- |
| Identity and Markdown | The assistant calls itself Δf. The Markdown guidance keeps FX's wording, including bold table headers. |
| Runtime context | The Go loop supplies Windows, PowerShell, the workspace, date, permission mode and Git HEAD when available on each model step. FX can append escaped context updates to individual messages. |
| Help | FX points the agent at its hosted help file. Δf points it at local help, the README and source. Looking up help requires no network request. |

The local-inspection rule, dirty-worktree guidance, language matching, progress updates, permission rules, verification and instructions to persist are present verbatim. External absolute paths named for inspection can be approved in the parent chat. Every worker scopes file access to its workspace. Its parent controls whether changes can be reviewed.

## Supporting prompts and execution

| Path | Shared with FX | Δf implementation |
| --- | --- | --- |
| Compaction | The compactor system message and the heading for user-supplied instructions match. | Go batches journal records and images and asks for handoff notes. Its summary request, thresholds and storage format differ. [Go compactor](../internal/engine/compact.go) · [FX compactor](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/core/compactor/summarize.zig) |
| Empty completions | The empty-reply continuation and the request to summarize silent tool steps use the original English text. | The Go loop stores the recovery record, hides it from user-turn counts and replay, and stops after a second consecutive empty reply. Output-limit recovery and provider-specific retry policies still differ. [Go loop](../internal/engine/client.go) · [FX orchestrator](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/core/agent/runtime/orchestrator.zig) |
| Images | The vision system instructions and the focus and image-list headings come from FX. | The current subscription reads the selected images. Go verifies the records and maps the results back to their attachment IDs. A normal multimodal turn can also view pictures directly. [Go vision](../internal/engine/vision.go) · [FX vision](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/core/agent/runtime/vision_executor.zig) |
| Tool descriptions | The five file tools, toolbox, saved-result lookup, question wording and several other descriptions follow the pinned source. | Shell, monitor, named workers and search describe their actual Windows or provider behavior. [Go tools](../internal/engine/tools.go) · [FX registry](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/builtins/tools.zig) |
| Project instructions and skills | Both load project guidance and expose skills on demand. | Go reads the workspace's root `AGENTS.md`, discovers its skill catalog, and supplies explicitly selected skills. Tool results stay in the conversation as observations. [Go skill context](../internal/skills/context.go) |
| Worker profiles and lifecycle hooks | FX supports named profiles, prompt modes and hook responses. | A worker captures its chosen profile, appends or replaces its base prompt, and receives its assignment instructions. Reviewed hook context and prompt overrides are recorded for the model. The transcript retains the original user message. [Worker prompts](../internal/engine/worker_profile.go) · [Hooks](hooks.md) · [Mods](mods.md) |
| Automated tool review | The Go reviewer embeds the upstream [FX review policy](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/core/permissions/review_policy_template.txt). | The harness supplies evidence about the pending Windows action. The side request can return a structured decision and has no access to the project tools. [Local policy](../internal/riskreview/permission_review.txt) · [Reviewer](../internal/riskreview/review.go) |
| Provider protocol | Both send model proposals through their harness before executing tools. | Claude Code receives an extra structured-output instruction. Codex receives typed Responses tools. The models, transport, permission policy and available actions can all affect the answer. [Claude](../internal/providers/claude.go) · [Codex](../internal/providers/codex.go) |

The counts above describe the base prompt. The [architecture comparison](architecture/README.md) covers the separate question of runtime parity, including the remaining differences in hooks, workers and permissions.
