# Δf field guide

A Windows coding terminal for the directory you have open. The sidebar lists its chats and their branches. The header shows the current chat and its review mode. Your prompt stays at the bottom, alongside the model, reasoning effort and turn status.

Δf is a staged Go port of [FX](https://github.com/vercel-labs/fx). The Windows starting point was [the Claude Code fork](https://github.com/Nick-Chernyak/fx/tree/fdd249a1d). The comparison checkout for this port is [upstream ee0b345](https://github.com/vercel-labs/fx/tree/ee0b345d67e18ebba17b1a611ab9abf2189c88bd).

## Run it

Open PowerShell in a project and run `dfx`, or supply a directory as in `dfx D:\projects\notes`. Starting dfx again in the same folder restores its chat tabs. Each terminal window keeps the folder it launched in. Run `dfx --workspaces` to restore the multi-folder sidebar and last workspace, or set `DFX_WORKSPACES=1` for repeated launches. Type `/` to see commands, or `/help` to search them.

Run `dfx help` in PowerShell or `/help topics` in a chat to read the manual embedded in the installed executable. For example, `dfx help permissions` explains each review mode. `dfx help mods` creates a local theme bundle step by step, and `/help profiles` shows how to create a project worker profile and delegate a task to it. Native Claude and the Go agent loop can read the same topics on demand through the read-only `dfx_help` tool. Reading a topic from the CLI or slash command works offline.

Ask “What can you do in this chat?” to get an answer based on its provider, runtime, permissions, worker profile and available tools. The model can request this information with `dfx_help` without arguments. `dfx help capabilities` and `/help capabilities` show the general reference, including commands you can run yourself.

Install the native Windows CLI for each subscription you plan to use. Press **Ctrl+L** to sign in through Claude Code or Codex. **Ctrl+T** opens a fresh chat with either one. Existing native CLI sign-ins carry over. The first chat in a new workspace uses Claude.

To build from source, use Windows x64 and Go 1.26 or newer. From this checkout:

```powershell
go test ./...
go build -trimpath -o .\bin\dfx.exe .
.\bin\dfx.exe .
```

On another PC, put that single `dfx.exe` in a folder on your PATH and sign in to a provider. FX, Zig and WSL are unnecessary. The ordinary tests use a local loopback connection for the MCP fixtures.

## Make yourself comfortable

Set `$env:DFX_ASCII='1'` before launching to use ASCII interface markers. A `TERM=dumb` terminal selects them automatically, and `DFX_ASCII=0` selects Unicode.

In the sidebar, ▎ marks the open chat. The highlighted row follows the keyboard. A folded workspace shows its highest-priority chat status on the right. Press **I** on a row for its full name, path and status. If the detected colors are hard to read, set `$env:DFX_BACKGROUND='light'` or `'dark'` to match your terminal.

Choose `/theme editorial` for a centered reading column, a tinted multiline composer and quieter workspace navigation. The theme adapts to light and dark terminals. Your independent prompt color still applies. For the reference typography, choose IBM Plex Mono Regular at 12 pt in your Windows Terminal profile’s Appearance settings. Cascadia Mono also works.

Open `/theme` and choose **User text color** to tint your draft, its caret, and your messages in chat history. Choose Frost, Sage, Bone, Lilac, Rose, or Mono. You can also use `/theme user frost` directly. The setting is saved with your base theme. Choose **Theme default** or run `/theme user default` to restore its original prompt colors.

The rotating triangle marks a running turn. A pending permission request shows a steady or gently pulsing Δ. After a successful turn, a brief highlight settles on its tool summary or the ready status. A tool group shows elapsed time when Δf observed each call start and finish.

Δf follows the Windows animation setting. Set `$env:DFX_REDUCED_MOTION='1'` for steady indicators, or `'0'` to enable motion when the terminal supports color. `NO_COLOR=1` and `/theme off` also keep the indicators steady.

Ctrl+click a web link in Windows Terminal to open it. Terminals without hyperlink support show the address next to the label. For a screenshot, use Win+Shift+S, then Ctrl+V in the chat. Each pasted image appears below the cursor before you send.

| I want to… | Do this |
| --- | --- |
| Open a workspace / cycle workspaces (with `--workspaces`) | Ctrl+O / Ctrl+B or F6 |
| Hide or show the sidebar / focus the chat list | F3 / Ctrl+N |
| Open a chat from the list | Click anywhere on its row, or move to it with the arrow keys and press Enter. Focus stays on that row. Press Esc to return to the message box. |
| Read a full title, workspace path or status | Highlight the row and press I. |
| Rename a chat | Select its row and press F2, or use `/rename`. With `--workspaces`, F2 on a folder row or `/workspace rename` changes the folder’s display name. |
| Move through the sidebar / fold a branch | ↑↓ or J/K / ←→ or H/L |
| Open a chat / cycle chats | Ctrl+T / Tab or Shift+Tab |
| Paste screenshots, copied image files or clipboard text | Ctrl+V in Windows Terminal. Alt+V, F4 or a click on **F4 paste** also reads the Windows clipboard. Paste again to add another picture. |
| Attach files by path / remove the last attachment | Ctrl+F / Ctrl+X |
| Send a message or an update while Δf is working / add a line | Enter sends. Ctrl+Enter or Ctrl+J inserts a line break at the cursor. |
| Scroll back / jump to the latest message | Wheel or PgUp / Ctrl+End |
| Expand completed tool calls in the transcript | Click a group to toggle it, or press F9 to expand or collapse all groups in this chat. |
| Inspect tool arguments and results | F7, Ctrl+D, `/details` or click **F7 tools**. ←→ selects a call, ↑↓ and PgUp/PgDn scroll, Esc returns to chat. |
| Stop a turn | Press Esc twice within one second in the message box. |
| Find and reopen a saved chat | Ctrl+Y or `/history` |
| Read a long title or description in a history or settings list | F2 shows the full entry. Esc returns to the filtered list. |
| Close a tab / quit | Ctrl+K / Ctrl+Q |
| Copy selected text / choose a message or the whole chat | Drag and release / F8 or `/copy` |
| Delete the selected chat | Del in the sidebar, then Y. From the chat, use `/delete` |
| Pick a model or effort before your first message | Click the model or effort, or enter `/model` or `/effort` |
| See all bindings | F1, Ctrl+G or click **?** |

While Δf is working, type a correction in the same chat and hit **Enter**. A text update interrupts a pending model response. A long-running PowerShell command returns control to the chat and keeps its output available through its session ID. Other tools can finish their current call. Updates arrive in order. With an empty composer, press **↑** to withdraw the newest queued update for editing. Use **↑** and **↓** to browse sent prompts. Reopening the chat restores accepted inputs that had not reached its journal. An update with an image or an explicitly selected skill starts a new turn. If you stop a turn with **Esc** twice, an update that is still queued starts the next turn automatically.

To send two screenshots, use Win+Shift+S, press Ctrl+P in Δf, and repeat before hitting Enter. The composer lists the attachment count and names. You can also copy several pictures in Explorer and press Ctrl+P once. Unsent drafts and images stay with their tabs for the life of the app.

### Show a local document

Click a local `.md` path or a Markdown link to one in an assistant response. Absolute paths and paths such as `../notes/setup.md` also work when you choose the file. A `#heading` fragment opens the document at that heading. To open a link without a mouse, enter `/links`, filter by path, choose with the arrow keys, and press Enter. Dragging over a link still selects text to copy.

Ask the agent, for example, “Show me `docs/guide.md` at ‘What runs where’.” The main chat can show a workspace Markdown file in the document viewer, optionally at a heading. When a new document is the main deliverable or the agent recommends a specific section, it can offer or open a preview. Its reply still includes a clickable workspace-relative link, such as `[What runs where](docs/guide.md#what-runs-where)`. Incidental references get just a link, and background workers cannot open the viewer.

The preview stays with its chat. Scroll with the wheel over the document or use **Alt+Up/Down** from the composer. Click the document to read with **Up/Down**, **Page Up/Page Down**, **Home** and **End**. On a long document, drag the scrollbar at the right edge to move to a distant section, or click the track to move by a page.

Drag the divider to resize. Double-click the divider, click **Expand**, or press **Alt+E** to read at the full terminal width above the composer. Click **Shrink** or press **Alt+E** again to restore the previous split width. **Pin** (**Alt+P**) keeps agent requests from replacing what you are reading. **X** (**Alt+X**) closes the pane.

While the terminal is focused, the visible document is checked for changes about every two seconds. Refresh and resize keep your place where possible. If the panes cannot fit side by side, the body stays visible above the composer. Widen the terminal to return to the split automatically, or close the preview to see the transcript.

## What runs where

### Native-first Claude chats

Run `dfx .` and open a new Claude chat with `Ctrl+T`. New Claude chats use Claude Code by default. The older `--native-first` flag still selects this runtime explicitly. To use the previous Go agent loop for new Claude chats, run `dfx --legacy-claude .` or set `DFX_CLAUDE_NATIVE=0` before launch. Saved chats resume with the runtime they started with, regardless of the launch flag.

Claude Code runs in the workspace with its original system prompt. It owns inference, streaming, thinking, tool selection, the prompt cache and the conversation on disk. A configured dfx persona and worker instructions are appended at session startup. A resumed native tab opens the same Claude session by ID.

Claude supplies Read, Edit, Write, Glob, Grep, Skill, ToolSearch, web tools, plan mode and LSP when configured. Ordinary local files edited with native Edit and Write go through dfx's permission checks and undo journal, including files in another project. The chat's authenticated MCP bridge supplies PowerShell, monitors, workers and approved external tools. PowerShell and external tools retain their own side effects and permission checks. Worker profiles filter tools and can select a provider. Native skill loading also supports packaged dfx skills. Inline shell expansion in skills is disabled in this mode.

Use `/compact [focus]` to run Claude's own command. Trusted dfx PreCompact hooks can supply extra instructions or veto it. Automatic compaction records the same archive boundary in dfx when Claude emits it. Earlier journal entries remain available in F7 and through `read_tool_result`. A fork creates a separate Claude session at the saved native message cursor. A missing provider transcript produces a visible error. Text corrections travel over Claude's live input stream. Use `/stats` and the [paired benchmark](claude-benchmark.md) to inspect native usage and dfx reviewer overhead.

Open `/usage` to see the active Claude Code account's subscription limits. Each window shows the percentage used and the next reset in local time when available. Press `R` to refresh or `Esc` to return to the chat. Dfx asks the signed-in CLI in the workspace without sending a prompt. Anthropic introduced this usage interface as experimental. [Claude Agent SDK release notes](https://github.com/anthropics/claude-agent-sdk-typescript/releases/tag/v0.3.169)

The chat section reads token counts from the selected tab’s journal, including recorded risk reviews. During a turn it shows the latest committed usage. A fork counts its own work from the fork point. The chat section also works when the account limits are unavailable.

Claude controls its private plan files. When Claude requests to leave plan mode, dfx shows the saved plan from Claude's permission request. If the session has no plan file, it shows the latest assistant text in the current turn. [Claude Code plan mode](https://code.claude.com/docs/en/permission-modes#analyze-before-you-edit-with-plan-mode)

In a writable native-first chat, Claude can create topic files and update its `MEMORY.md` index with its own tools. Claude chooses the memory directory and loads the index for new chats. Its private directory normally lives outside the workspace; updates there follow Claude's permissions and stay outside the workspace undo history. [Auto Memory test](../internal/engine/native_cli_memory_test.go) · [Claude Code memory](https://code.claude.com/docs/en/memory#storage-location)

Claude runs hooks from its settings. Commands in those hooks run with the user's permissions and can change files outside dfx undo. Dfx runs approved dfx hooks once for its native chats, including when a profile also enables importing Claude hooks for other providers. The transport checks that Claude supports blocking a tool if its dfx admission hook fails. Use Claude Code 2.1.317 or later.

### Chats using the Go agent loop

`internal/engine` owns the model → tool → result loop, permissions, workspace instructions, tool execution, compaction, session journals, forks and replay. The base instructions come from FX. The [prompt comparison](prompts.md) tracks what changed and which supporting prompts are shared. The TUI uses Bubble Tea and Lip Gloss. Assistant messages render headings, emphasis, lists and fenced code in place. All of this runs in the same Go executable.

In a legacy Claude chat, Claude Code runs in a temporary directory with its project tools disabled. The chat previews the visible text from its structured output as it arrives. Δf validates the final tool proposals before executing them. The Codex adapter uses the native CLI for ChatGPT subscription authentication and sends turns to the Codex Responses endpoint. This adapter follows the subscription backend used by Codex and may need updates when OpenAI changes it. Go receives both providers’ proposals and chooses whether to ask, execute or deny. A local harness still sends conversation content and attached images to the provider you chose.

The model can propose a batch of tools in one step. Consecutive independent reads, searches and web fetches can run concurrently. Their results reach the next model step in the order proposed. Writes form boundaries between groups. Model steps continue until the turn ends. Set `FX_MAX_AGENT_STEPS` to a positive integer to cap them.

In a Git worktree, file search uses Git to list tracked files and untracked files allowed by the ignore rules. Grep streams text files of any size. Relative file paths stay inside the selected workspace. Reading an absolute path in another local project asks you to approve that exact operation. Workers stay inside their project. PowerShell runs as your Windows user. The transcript shows running calls and failures as they happen. Consecutive successful calls fold into a summary such as `▸ 3 tool calls`. Calls made through the toolbox show the underlying tool. Press F7 for the arguments and output. Model and effort apply per chat and survive a restart. Automatic effort follows the active subscription and model.

## Skills and MCP

### Who approves a tool call?

New chats start in **Auto review**. A normal project edit goes through the file tool and can be undone with `/undo`. Calls such as running a PowerShell command, changing protected configuration or invoking an MCP tool go through a separate risk review on the chat’s provider. These side requests use the same subscription or configured endpoint and can count toward its usage. Press **F7** on a tool call to see its decision. If Δf detects credential material in a protected file change or cannot prepare the review preview, auto mode holds it locally.

A caution holds the action and gives the agent a chance to change its plan. Repeating the same held proposal during that turn reuses the decision. An unavailable reviewer can be tried again. In an interactive chat you can approve or deny the exact action when the review service is unavailable. External file reads and a trusted hook that explicitly asks for a person still open the permission prompt.

Choose **Always allow** in `/permissions` or enter `/permissions always` to run routine tools, including PowerShell commands, without a model review or a permission prompt. Edits made through a tracked file tool still appear in `/undo`, including edits in a neighboring project. Explicit hook decisions and worker tool restrictions still apply. In native-first chats, Claude Code honors its configured ask and deny rules and asks you to approve the plan when leaving Plan Mode.

Switch back with `/permissions auto`, choose `/permissions ask` for manual approvals, or use `/permissions read-only` to limit available tools. Each chat saves its mode across restarts. Workers inherit their parent’s mode.

Open `/skills`, select an entry and press Enter to add it to your prompt. Ctrl+N creates a skill, Ctrl+A installs from a folder or Git repo, and Ctrl+D removes one you installed. Δf discovers workspace skills under `.dfx/skills`, `.fx/skills`, `.agents/skills` and other FX-compatible locations. It keeps its managed copies in its own profile. The model can search available skills and read their supporting files on demand.

Open `/mcp`, press **A**, choose stdio or HTTP, enter the command or URL, then press **Ctrl+S**. To enable a project server, press **P**, review the executable or endpoint and confirm with **Y**. Editing the configuration requires approval again. Project configuration lives in `.dfx/mcp.json`; global configuration lives in the Δf profile. HTTP OAuth login is available for servers supporting dynamic client registration. Windows DPAPI protects saved OAuth credentials.

The toolbox lists configured MCP servers by name. Opening a server or searching its tools loads its catalog through the last page returned by the server. The model can page through the results, open an individual tool for its arguments and run it through the usual permission check. Tool schemas up to 256 KiB are available. Larger schemas produce a diagnostic. When an MCP result contains text, structured JSON and an image, the model receives the text and JSON together with the image, subject to its image limits. A mod that marks its server as required still checks availability before the turn starts.

The same management commands work in PowerShell, for example:

```powershell
dfx mcp list
dfx mcp add --project notes -- node C:\tools\notes-server.js
```

## History and compatibility

Tabs, chat journals, sent attachments and managed skills live under `%APPDATA%\deltafx`. Set `DFX_HOME` to use a different profile. Each chat keeps an append-only event log at `sessions/<id>/events.jsonl`. A message, title change, model request or worker update appends a record. Screenshots, saved tool output and undo before-images live in that chat’s `blobs/` directory, keyed by SHA-256. A fork owns its own files. Periodic snapshots make reopening a long chat cheaper. Δf ignores an incomplete trailing record after a crash and preserves any saved visible reply text. It never reruns an interrupted tool automatically.

Type `/stats` to see disk usage and the recorded model calls, including input, output, cache reads and writes, and reasoning tokens. A missing provider counter appears as unknown. Older chats retain their history and migrate on their next write; the original single-file journal is kept as a `.json.v1-backup` next to the chat directory. Closing a tab preserves its history. `/fork` lets you choose a previous prompt, restore it in the composer and choose whether to copy child sessions into the fork. `/compact` summarizes older context for later requests and keeps the full transcript. The engine checks the request budget before each model step. Long turns can resume from a checkpoint after completed tool calls. You can look up the saved tool output with `read_tool_result`. `/delete` shows the selected chat title and asks for Y/N. Deleting a parent chat removes its owned workers and keeps independent forks. A chat with a turn in progress must finish or be stopped first.

With the default profile, the first launch copies the previous fx/nook tab list when available. Opening an imported tab reads completed user and assistant messages from its FX v2 journal. Supported inline or verified blob images carry over. An unavailable image gets a placeholder. Imported transcripts omit old tool executions. FX’s original journals remain available in the original app.

A chat already open in another window shows a saved snapshot. Press **F5** to try opening it again, or use `/fork` to continue from the snapshot in a new chat. The model picker uses its local cache immediately and refreshes the catalog in the background.

## More things you can do

In native Claude worker chats, `Glob` and `Grep` take a workspace-relative filter such as `src/**/*.{go,md}`. Use `path` for the search base. An absolute Windows base is accepted when it resolves inside the worker workspace. Parent-directory steps in filters are rejected. `Grep.pattern` is the content regular expression and `Grep.glob` is the filename filter.

- Use `/undo` after a Go file edit. It shows the path and checks that the current file still matches what Δf wrote. Each chat can keep up to 100 changes within a 32 MiB budget. Shell and MCP side effects have their own histories.
- Use `/shell start`, then `/shell send ID command` and `/shell read ID` to keep a real PowerShell session alive. Commands, terminals and monitors belong to the chat. Closing it ends the processes. A monitor can post new output while you're reading another chat. A new report can wake an idle chat and start its next model step.
- In the default noninteractive shell, a final literal `git grep` that finds nothing reports “No matches” with Git’s exit code 1. A listing such as `git tag --list | Select-Object -First 25` lets Git finish and displays the requested rows. Interactive sessions, user profiles and more complex PowerShell scripts use normal PowerShell exit semantics.
- Ask Δf to delegate a fix or review. Each parent can keep up to 256 named workers open. Workers can run alongside each other and the parent, and a first-level worker can delegate one level further. Reports continue the parent chat automatically. A worker inherits its parent's permission mode and keeps its own undo history. Use `/agents` for progress, `/agents open <name>` for the transcript and `/agents profiles` for available profiles.
- Use `/allowlist` to inspect or revoke saved approvals. The permission dialog can remember an exact operation in the workspace. A broader global rule requires an explicit command. Auto mode sends MCP calls and hosted search to the reviewer. Ask mode requests a human decision for each one.
- Use `/hooks` to review local hook commands, `/hooks trust <shown-token>` to enable that configuration for this workspace, and `/hooks revoke` to disable it. Review files referenced by those commands too. Hooks can rewrite a prompt, edit tool arguments or output, block an action and add context. A changed definition needs a fresh grant. Hooks and approved shell commands run with your Windows account. [Command hooks](hooks.md)
- Use `/mods` to review installed mods. Enabled mods can add agent profiles, skills, themes, MCP servers and providers. Chat Completions providers can stream text and tool proposals or return a complete JSON response. Mods also support Responses and Anthropic Messages. [Mods and examples](mods.md)
- The agent can ask a multiple-choice question and you can type your own answer. It can fetch a public URL, request a cited web search through your current subscription, and inspect workspace images. Help uses local sources.

## Where the port stands

The twelve names advertised by the reference FX terminal all have execution paths here. Tools share names across the two projects, but some contracts differ. A few examples:

| Area | In this checkout | Remaining differences |
| --- | --- | --- |
| Agent and subscriptions | Native-first Claude chats use Claude Code's agent loop. The other chat runtimes use the Go loop. | Provider-specific transports, retry rules, token accounting and context packing differ. |
| Files, shell and workers | Five workspace file tools, scoped `AGENTS.md`, paged grep with match totals, tracked file undo, persistent native PowerShell, monitors and named workers. | The main chat can use file tools and set its shell working directory in another local project. Paths inside the launch directory are relative in the undo journal. Paths outside it are absolute. Workers follow the parent’s review policy and route any human prompt to the owning chat. OS sandbox profiles remain open. |
| Skills, MCP and hooks | Skills, toolbox discovery and install, stdio, Streamable HTTP and legacy SSE MCP, 23 reviewed hook events and local mods. | Legacy SSE supports bearer authentication. MCP elicitation remains open. See the [hooks](hooks.md) and [mods](mods.md) guides for the native contracts. |
| Sessions, images and tools | History, fork, compact, saved outputs, multiple images and an optional vision request on the current subscription. | The Go session format differs from FX v2. Import covers completed dialogue and supported attachments. |
| Interface | Native Windows sidebar, per-chat drafts, action details, clipboard selection, model picker and effort picker. | ACP/SDK entry points, gateway credits, trace export, and configurable status-line segments remain open. |

[Explore the original and the Go port in LikeC4](architecture/README.md). Four offline views cover the two systems and the path an edit takes in each.

The opt-in subscription smoke test creates a temporary project and profile. It reads a random marker and an image through the Go harness, applies instructions from the image’s directory, checks two attached images, then reopens the chat and verifies the saved reply. Set `DFX_LIVE_PROVIDER` to `claude` or `codex` and run `go test -v -count=1 -run '^TestLiveWorkspace$' .`. For a two-turn check of encrypted Codex replay, set `DFX_LIVE_CODEX_REPLAY=1` and run `go test -v -count=1 -run '^TestLiveCodexReplay$' ./internal/providers`.

The FX-derived portions use the [Apache 2.0 license](../LICENSE).
