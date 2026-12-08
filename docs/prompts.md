# What the agent actually sees

## Your profile and voice

Edit `%APPDATA%\deltafx\PERSONA.md` in Notepad to give Δf a short description of you and your preferred tone across workspaces. If you set `DFX_HOME`, put the file in that directory instead. Save it as UTF-8 (up to 32 KiB). Native Claude chats append the persona to Claude Code's system prompt at session startup. In chats using the Go loop, Δf reads the file whenever you send a message to a main chat, including a follow-up during a reply. An empty or missing file turns the preference off on the next read.

The selected chat provider receives this text as part of the system instructions. Project-specific rules still come from the workspace's `AGENTS.md`.

## Base prompt in the Go agent loop

New Claude chats use Claude Code's own system prompt and agent loop by default. The comparison below covers the Go agent loop used by Codex, provider mods and legacy Claude chats (`dfx --legacy-claude .`).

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
| Compaction | The compactor system message and the heading for user-supplied instructions match. | Go checks the budget before model steps, summarizes completed tool exchanges and keeps the active user request available during a long turn. The journal keeps the original records. [Go compactor](../internal/engine/compact.go) · [FX compactor](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/core/compactor/summarize.zig) |
| Live user updates | A follow-up during a turn uses FX’s instruction to apply the update and continue working. | The journal stores the original message and its images. The Go harness restores its steering instructions when preparing a model request. [Go projection](../internal/engine/compact.go) · [FX execution memory](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/core/agent/runtime/execution_memory.zig) |
| Empty completions | The empty-reply continuation and the request to summarize silent tool steps use the original English text. | The Go loop stores the recovery record, hides it from user-turn counts and replay, and stops after a second consecutive empty reply. A Codex output-limit event can trigger one continuation. The harness discards incomplete tool proposals. [Go loop](../internal/engine/client.go) · [FX orchestrator](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/core/agent/runtime/orchestrator.zig) |
| Images | The vision system instructions and the focus and image-list headings come from FX. | The current subscription reads the selected images. Go verifies the records and maps the results back to their attachment IDs. A normal multimodal turn can also view pictures directly. [Go vision](../internal/engine/vision.go) · [FX vision](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/core/agent/runtime/vision_executor.zig) |
| Tool descriptions | The five file tools, toolbox, saved-result lookup, question wording and several other descriptions follow the pinned source. | Shell, monitor, named workers and search describe their actual Windows or provider behavior. [Go tools](../internal/engine/tools.go) · [FX registry](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/builtins/tools.zig) |
| Project instructions and skills | Both load project guidance and expose skills on demand. | Go loads the root `AGENTS.md` and discovers nested instructions when tools first touch a directory. It also discovers the skill catalog and supplies explicitly selected skills. Tool results stay in the conversation as observations. [Directory rules](../internal/engine/scoped.go) · [Go skill context](../internal/skills/context.go) |
| Worker profiles and lifecycle hooks | When the subagent tool is available, both show the model named profiles and its existing workers at the start of the turn. | The model sees each profile's description before choosing a worker. Related work can go to an idle worker with the context. A new worker captures its chosen profile and assignment instructions. [Worker guidance](../internal/engine/worker_guidance.go) · [Worker prompts](../internal/engine/worker_profile.go) · [Hooks](hooks.md) · [Mods](mods.md) |
| Automated tool review | The Go reviewer embeds the upstream [FX review policy](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/core/permissions/review_policy_template.txt). | The harness supplies evidence about the pending Windows action. The side request can return a structured decision and has no access to the project tools. [Local policy](../internal/riskreview/permission_review.txt) · [Reviewer](../internal/riskreview/review.go) |
| Provider protocol | Both send model proposals through their harness before executing tools. | The legacy Claude adapter sends a structured-output instruction. Codex receives typed Responses tools. Its adapter preserves output order, assistant message phases and compatible encrypted reasoning when the service supplies them. The models, transport, permission policy and available actions can all affect the answer. [Legacy Claude](../internal/providers/claude.go) · [Codex](../internal/providers/codex.go) |

The counts above describe the base prompt. The [architecture comparison](architecture/README.md) covers the separate question of runtime parity, including the remaining differences in hooks, workers and permissions.
