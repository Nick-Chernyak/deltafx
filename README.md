# Δf (`dfx`)

I liked FX. I wanted a sidebar and clipboard paste on Windows. Somehow I ended up porting the agent loop to Go. The original is [Vercel's FX](https://github.com/vercel-labs/fx).

Bring your Claude Code or Codex login. Each project gets a workspace with its own chats. You can paste a couple of screenshots, watch the tool calls, and send “wait, the other file” while the agent is still working. That last one gets some use around here.

## Run it

On Windows x64, install Go 1.26+ and the Claude Code or Codex CLI you want to use. Then open PowerShell:

```powershell
git clone https://github.com/Nick-Chernyak/deltafx.git
cd deltafx
go build -trimpath -o dfx.exe .
.\dfx.exe .
```

Put `dfx.exe` on your `PATH` to run `dfx .` from any project.
New Claude chats use a persistent Claude Code session by default. Run `dfx .` and press `Ctrl+T` to open one. Claude owns the prompt, tool loop, thinking, cache, compaction and Auto Memory. Its native Edit and Write handle file changes. dfx tracks workspace edits for undo and supplies PowerShell and workers through MCP.

Run `dfx --legacy-claude .` to use the previous Go agent loop for new Claude chats. Saved chats resume with their original runtime. See the [paired token benchmark](docs/claude-benchmark.md) for comparisons with standalone Claude Code.

Type `/dx` and press Enter to open a linked chat immediately. It appears under its parent in the sidebar. Click the arrow beside a parent to collapse or expand its children. Use `/dx up` to return, `/dx report` to publish a summary, or `/dx list` to browse branch statuses and reports. [Linked chats](docs/subsessions.md)

Run `dfx update` from any folder to build the latest `main` with Git and Go
and replace the executable on your PATH. Restart open DFX sessions to use it.
`Ctrl+L` signs you in. `Ctrl+T` starts a chat. `F7` shows what the agent actually ran. Type `/usage` in a Claude chat to see your account limits, reset times and the tokens recorded for that chat.

Want it to sound more like a person you’d work with? Edit `%APPDATA%\deltafx\PERSONA.md`. The next message picks it up.

[Field guide](docs/guide.md) · [Inside the harness](docs/architecture/README.md) · [License](LICENSE)
