# Δf

A Windows coding terminal for the project you actually have open. Two rows of tabs, one for workspaces and one for chats. Your prompt starts at the top and follows the conversation down. The little cat stays put. `=^.^=`

Δf is a staged Go port of [FX](https://github.com/vercel-labs/fx). The Windows starting point was [the Claude Code fork](https://github.com/Nick-Chernyak/fx/tree/fdd249a1d). The comparison checkout for this port is [upstream ee0b345](https://github.com/vercel-labs/fx/tree/ee0b345d67e18ebba17b1a611ab9abf2189c88bd).

## Run it

Open PowerShell in a project and run `dfx .`. Run `dfx` on its own to return to the last workspace. Type `/` to see commands, or `/help` to search them.

Install the native Windows CLI for each subscription you plan to use. Press **Ctrl+L** to sign in through Claude Code or Codex. **Ctrl+T** opens a fresh chat with either one. Existing native CLI sign-ins carry over. The first chat in a new workspace uses Claude.

To build from source, use Windows x64 and Go 1.25 or newer. From this checkout:

```powershell
go test ./...
go build -trimpath -o .\bin\dfx.exe .
.\bin\dfx.exe .
```

On another PC, put that single `dfx.exe` in a folder on your PATH and sign in to a provider. FX, Zig and WSL are unnecessary. The ordinary tests use a local loopback connection for the MCP fixtures.

## Make yourself comfortable

| I want to… | Do this |
| --- | --- |
| Open a workspace / cycle workspaces | Ctrl+O / Ctrl+B or F6 |
| Open a chat / cycle chats | Ctrl+T / Tab or Shift+Tab |
| Attach screenshots, copied image files or clipboard text | Ctrl+P |
| Attach files by path / remove the last attachment | Ctrl+F / Ctrl+X |
| Send / add a line | Enter / Ctrl+J |
| Scroll back / jump to the latest message | Wheel or PgUp / Ctrl+End |
| Expand tool results / stop a turn | Ctrl+D / Esc |
| Find and reopen a saved chat | Ctrl+Y or `/history` |
| Close a tab / quit | Ctrl+K / Ctrl+Q |
| See all bindings | Ctrl+G |

To send two screenshots, use Win+Shift+S, press Ctrl+P in Δf, and repeat before hitting Enter. You can also copy several pictures in Explorer and press Ctrl+P once. Unsent drafts and images stay with their tabs for the life of the app.

## What runs where

`internal/engine` owns the model → tool → result loop, permissions, workspace instructions, tool execution, compaction, session journals, forks and replay. The embedded system prompt adapts FX’s workspace and verification guidance. The TUI uses Bubble Tea and Lip Gloss. Assistant messages render headings, emphasis, lists and fenced code in place. All of this runs in the same Go executable.

Claude Code runs in a temporary directory with its project tools disabled and returns structured tool proposals. The Codex adapter uses the native CLI for ChatGPT subscription authentication and sends turns to the Codex Responses endpoint. This adapter follows the subscription backend used by Codex and may need updates when OpenAI changes it. Go receives both providers’ proposals and chooses whether to ask, execute or deny. A local harness still sends conversation content and attached images to the provider you chose.

File inspection stays within the selected workspace. Writing, editing, PowerShell and MCP tool calls require approval in the default mode. PowerShell runs as your Windows user and can access whatever that user can access. `/permissions` can switch a chat to read-only. Actions appear as one line each. Ctrl+D reveals their output.

## Skills and MCP

Open `/skills`, select an entry and press Enter to add it to your prompt. Ctrl+N creates a skill, Ctrl+A installs from a folder or Git repo, and Ctrl+D removes one you installed. Δf discovers workspace skills under `.dfx/skills`, `.fx/skills`, `.agents/skills` and other FX-compatible locations. It keeps its managed copies in its own profile. The model can search available skills and read their supporting files on demand.

Open `/mcp`, press **A**, choose stdio or HTTP, enter the command or URL, then press **Ctrl+S**. To enable a project server, press **P**, review the executable or endpoint and confirm with **Y**. Editing the configuration requires approval again. Project configuration lives in `.dfx/mcp.json`; global configuration lives in the Δf profile. HTTP OAuth login is available for servers supporting dynamic client registration. Windows DPAPI protects saved OAuth credentials.

The same management commands work in PowerShell, for example:

```powershell
dfx mcp list
dfx mcp add --project notes -- node C:\tools\notes-server.js
```

## History and compatibility

Tabs, chat journals, sent attachments and managed skills live under `%APPDATA%\deltafx`. Set `DFX_HOME` to use a different profile. Journals contain the messages and attachments in recoverable form. Closing a tab preserves its history. `/fork` opens an independent copy. `/compact` summarizes older context for later requests and keeps the full transcript. Between turns, the engine also compacts long histories when older turns can be summarized and retained text or image data crosses its size budget. `/delete` asks for the precise session ID before deleting the saved chat.

With the default profile, the first launch copies the previous fx/nook tab list when available. Opening an imported tab reads completed user and assistant messages from its FX v2 journal. Supported inline or verified blob images carry over. An unavailable image gets a placeholder. Imported transcripts omit old tool executions. FX’s original journals remain available in the original app.

## Port coverage

| Available in this build | Still upstream-only or incomplete |
| --- | --- |
| Claude Code and Codex subscriptions, chat-local model and effort settings | Other provider integrations, gateway credits and usage reports |
| Workspace file tools, one-shot PowerShell, approval prompts and read-only mode | Persistent shell, persistent allowlists, OS sandbox profiles and file undo |
| Project instructions, skills, stdio and Streamable HTTP MCP | Hooks, mods, legacy MCP SSE, MCP elicitation |
| Multi-image turns, session replay, fork, manual and automatic compaction | Autonomous subagents, browser and built-in web tools |
| Workspace and chat tabs, local command palette and expandable activity | Full upstream command, tool-schema and session-format parity |

To run the opt-in end-to-end subscription test, set `DFX_LIVE_PROVIDER` to `claude` or `codex` and run `go test -v -count=1 -run '^TestLiveWorkspace$' .`. It creates a temporary project and profile, asks the model to read a unique marker through the Go harness, then reopens the chat and checks the saved reply.

The FX-derived portions use the [Apache 2.0 license](LICENSE).
