# FX and Δf

Four views follow FX and its native Windows port. Open the downloaded HTML file in a browser to pan and zoom offline.

The Windows diagrams trace the Go agent loop, including the legacy Claude adapter. New Claude chats use the native Claude Code loop by default. [Native Claude runtime](../guide.md#native-first-claude-chats)

| | System | One approved edit |
| --- | --- | --- |
| Upstream FX | [Diagram](viewer.html#/view/fxSystem/) · [PNG](previews/fxSystem.png) | [Sequence](viewer.html#/view/fxEdit/) · [PNG](previews/fxEdit.png) |
| Windows Δf | [Diagram](viewer.html#/view/deltaSystem/) · [PNG](previews/deltaSystem.png) | [Sequence](viewer.html#/view/deltaEdit/) · [PNG](previews/deltaEdit.png) |

## Upstream FX

The reference is [vercel-labs/fx at ee0b345](https://github.com/vercel-labs/fx/tree/ee0b345d67e18ebba17b1a611ab9abf2189c88bd). The two FX views trace the interactive terminal. A box represents a responsibility and can span several Zig modules.

| Follow the path | Where to read |
| --- | --- |
| The terminal accepts a prompt, attachments and selected skills, then submits work. | [Input submission](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/core/app/input_submit_runtime.zig) |
| The agent runs model steps, processes proposed tool calls, records outcomes and continues. | [Turn orchestrator](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/core/agent/runtime/orchestrator.zig), [gateway step](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/core/agent/runtime/gateway_step.zig) |
| Admission and permission policy run before a tool mutates files. The app supplies interactive decisions. | [Tool admission](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/core/agent/runtime/tool_admission.zig), [permission bridge](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/core/app/app_permission_runtime.zig), [file edit](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/tools/filesystem/edit_file.zig) |
| The runtime passes lifecycle events to trusted hooks. FX tracks folder trust and hashes of reviewed hook definitions. Hooks can also amend a prompt, replace tool output or influence compaction. | [Hook events](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/core/agent/runtime/user_hooks.zig), [trust store](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/core/hooks_host/trust.zig) |
| The MCP host bridges a selected tool call to its configured server. | [MCP call bridge](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/core/mcp_host/mcp_call_bridge.zig) |
| The session adapter turns model and execution progress into v2 journal items, blobs and commit or interruption records. | [Session adapter](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/core/session/session_adapter.zig) |

## Native Windows Δf

| Follow the path | Where to read |
| --- | --- |
| The UI chooses a workspace and chat, attaches images and sends user actions to the controller. Each chat can progress while another is visible. | [UI model](../../internal/ui/model.go), [app controller](../../app.go) |
| The Go client discovers skills and MCP tools, builds the conversation, asks for a model step, records typed proposals and sends each through tool admission. | [Agent loop](../../internal/engine/client.go), [system prompt](../../internal/engine/system_prompt.md) |
| New Claude chats bind a dfx journal to a Claude Code session by default. Claude owns the prompt, compaction and tool loop. A local MCP server runs dfx tools. Chats created with `--legacy-claude` use the structured adapter. Each saved chat retains its runtime. The Codex adapter uses CLI subscription authentication and Codex Responses. | [Native Claude transport](../../internal/providers/native.go), [MCP execution](../../internal/engine/native_tools.go), [legacy Claude adapter](../../internal/providers/claude.go), [Codex transport](../../internal/providers/codex.go) |
| Tool admission resolves toolbox aliases before checking the effective operation. Auto mode clears ordinary undoable project edits locally. For calls that need model review, a separate request to the selected provider returns a structured decision for that action. File mutations persist an undo record before changing the workspace. | [Toolbox](../../internal/engine/toolbox.go), [admission](../../internal/engine/review.go), [review protocol](../../internal/riskreview/review.go), [undo records](../../internal/engine/undo.go) |
| An explicit rule can remember an exact command, edit, write or public fetch in a workspace or globally. Hook consent binds the workspace to the hash of its reviewed configuration. Changed definitions require a new grant. | [Scoped rules](../../internal/engine/allowlist.go), [hook consent](../../internal/hooks/config.go), [command hooks](../../internal/hooks/run.go) |
| Image files read through tools become typed image attachments in the model conversation. For focused extraction, the vision tool sends only the selected images and maps each returned record back to its requested ID. | [File images](../../internal/engine/attachment.go), [vision extraction](../../internal/engine/vision.go), [conversation messages](../../internal/conversation/types.go) |
| Shell jobs retain a live PowerShell process. Monitors publish changes to the chat. Each worker owns a journal and undo history. A worker inherits the permission mode of the owning chat. Remaining human requests appear there. Workers can send interim messages and final reports back into the parent conversation. | [Shell sessions](../../internal/terminal/session.go), [monitors](../../internal/engine/monitor.go), [worker lifecycle](../../internal/engine/subagent.go) |
| An enabled mod contributes providers, MCP servers, skills, agent profiles and themes from a reviewed local snapshot. | [Mod packages](../mods.md), [worker profiles](../../internal/engine/worker_profile.go) |
| MCP calls use a configured stdio, Streamable HTTP or legacy SSE server. Web fetch reads a public URL. Web search sends a query through a signed-in provider and returns source URLs from its search tool. | [MCP runtime](../../internal/mcp/runtime.go), [web fetch](../../internal/engine/webfetch.go), [provider search](../../internal/providers/websearch.go) |
| The session journal holds the transcript, sent images, configuration and checkpoints. Workspace and chat tab order live in a separate catalog. | [Journal](../../internal/engine/journal.go), [compaction](../../internal/engine/compact.go), [catalog](../../internal/catalog/catalog.go) |

The systems share a turn pattern. Their provider protocols, process boundaries, permission policies and storage formats differ. The FX view groups its configured providers into one external system. The Δf view shows both subscription paths. Enabled provider mods can supply additional endpoints. The FX edit sequence illustrates an interactive approval. The Δf sequence follows a worker edit that requires a risk decision and receives a one-call clearance from a separate model request. A read-only chat can deny a write before execution.

## What the boundary changes

| Area | Upstream FX at the pinned revision | Windows Δf |
| --- | --- | --- |
| Model transport | Selects Vercel Gateway, Codex, Grok, experimental Google or a configured provider. [Provider selection](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/core/gateway/provider_set.zig) | Claude Code runs a persistent native session by default. The legacy adapter requests structured completions. Codex CLI supplies its catalog and account, and the Go process calls Codex Responses. Provider mods can also declare a supported HTTP protocol and endpoint. |
| Tool decisions | Tool admission includes an automated risk reviewer and tracks unavailable or denied reviews across a turn. [Admission](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/core/agent/runtime/tool_admission.zig) | New chats start in auto. Exact saved rules and ordinary reversible workspace changes can clear locally. Other eligible operations go to a reviewer. Each turn remembers up to 64 exact holds and allows new attempts after unavailable reviews, up to 64 failures. A caution holds the action. An unavailable reviewer can hand the decision to a person in the TUI. The reviewer sees bounded answers from the current turn. FX also supports reading archived answers and has its own transport retry schedule. Read-only and manual modes remain selectable. |
| Extension behavior | Hooks can return replacement prompts, tool output and additional context. [User hooks](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/core/agent/runtime/user_hooks.zig) | Reviewed Windows hooks can rewrite the prompt, tool input and output, influence permission decisions, supply model context and request continuation. A grant covers the hook definitions. External scripts and executables invoked by those definitions can change independently. [Native hooks](../hooks.md) |
| Workers | Named workers can communicate and ask for action review. [Worker contract](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/core/subagent/model_contract.zig) | Four active workers can share a chat tree. A worker inherits its parent’s permission mode and its profile can restrict tools and servers further. Auto review covers eligible worker actions. Manual requests go to the owning chat, and a worker owns the undo for its changes. Model-issued approve/deny commands and FX reporting-policy overrides differ. |
| Persistence | The session adapter uses the FX v2 journal, commit and blob formats. [Session adapter](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/core/session/session_adapter.zig) | Go appends versioned transactions to a per-chat JSONL log, replays a snapshot and its tail, and stores binary attachments and undo data by SHA-256. The workspace catalog is separate. [Event store](../../internal/engine/event_store.go). [Legacy history](../../internal/engine/legacy.go) |

## Rebuild

The source is split into [upstream FX](01-upstream.c4) and [Δf](02-deltafx.c4). Run these commands from this directory with a Node version supported by LikeC4 1.61.1.

```powershell
npx.cmd --yes likec4@1.61.1 validate .
npx.cmd --yes likec4@1.61.1 build . --output .\site --base ./ --use-hash-history --no-build-webcomponent --output-single-file --title "FX and Δf" --theme dark
$site = Get-Item -LiteralPath .\site
$html = [IO.File]::ReadAllText((Join-Path $site.FullName 'index.html'))
$icon = Get-ChildItem -LiteralPath $site.FullName -Filter 'favicon-*.svg' | Select-Object -First 1
$data = [Convert]::ToBase64String([IO.File]::ReadAllBytes($icon.FullName))
$html = $html.Replace("./$($icon.Name)", "data:image/svg+xml;base64,$data").Replace('<title>LikeC4</title>', '<title>FX and Δf</title>')
[IO.File]::WriteAllText((Join-Path $PWD 'viewer.html'), $html)
npx.cmd --yes likec4@1.61.1 export png . -o previews -f fxSystem -f fxEdit -f deltaSystem -f deltaEdit --dark --seq --flat
```
