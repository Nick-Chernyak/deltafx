# Δf (`dfx`)

I liked FX. I wanted a sidebar and clipboard paste on Windows. Somehow I ended up porting the agent loop to Go. The original is [Vercel's FX](https://github.com/vercel-labs/fx).

Bring your Claude Code or Codex login. Open a terminal in a project and run `dfx` to see its chats. You can paste a couple of screenshots, watch the tool calls, and send “wait, the other file” while the agent is still working. That last one gets some use around here.

## Run it

On Windows x64, install Go 1.26+ and the Claude Code or Codex CLI you want to use. Then open PowerShell:

```powershell
git clone https://github.com/Nick-Chernyak/deltafx.git
cd deltafx
go build -trimpath -o dfx.exe .
.\dfx.exe .
```

Put `dfx.exe` on your `PATH`. Run `dfx` in the directory you want to work in, or pass a directory explicitly. Each terminal keeps its own folder and the sidebar shows its chats and forks. To enable the multi-folder workspace switcher, run `dfx --workspaces` or set `DFX_WORKSPACES=1`.

Ask “What can you do in this chat?” to see which tools your agent can use with its current permissions. The same executable includes setup recipes for profiles and mods. Run `dfx help` to see the topics, or type `/help profiles` in a chat.

New Claude chats use a persistent Claude Code session by default. Run `dfx .` and press `Ctrl+T` to open one. Claude owns the prompt, tool loop, thinking, cache, compaction and Auto Memory. Its native Edit and Write handle file changes. dfx tracks local file edits for undo and supplies PowerShell and workers through MCP.

Run `dfx --legacy-claude .` to use the previous Go agent loop for new Claude chats. Saved chats resume with their original runtime. See the [paired token benchmark](docs/claude-benchmark.md) for comparisons with standalone Claude Code.

Type `/dx` and press Enter to open a linked chat immediately. It appears under its parent in the sidebar. Click the arrow beside a parent to collapse or expand its children. Use `/dx up` to return, `/dx report` to publish a summary, or `/dx list` to browse branch statuses and reports. [Linked chats](docs/subsessions.md)

Run `dfx update` from any folder to build the latest `main` with Git and Go
and replace the executable on your PATH. Restart open DFX sessions to use it.
`Ctrl+L` signs you in. `Ctrl+T` starts a chat. `F7` shows what the agent actually ran. Type `/usage` in a Claude chat to see your account limits, reset times and the tokens recorded for that chat.

Want it to sound more like a person you’d work with? Edit `%APPDATA%\deltafx\PERSONA.md`. The next message picks it up.

[Field guide](docs/guide.md) · [Inside the harness](docs/architecture/README.md) · [License](LICENSE)
