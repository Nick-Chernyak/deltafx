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
Run `dfx --native-first .` and press `Ctrl+T` for a new Claude chat backed by a persistent Claude Code session. Claude owns the prompt, tool loop, thinking, cache and compaction. dfx supplies editing with undo, PowerShell, permissions and workers through MCP. Each saved chat keeps the runtime it started with. See the [paired token benchmark](docs/claude-benchmark.md) for the comparison with standalone Claude Code.

Run `dfx update` from any folder to build the latest `main` with Git and Go
and replace the executable on your PATH. Restart open DFX sessions to use it.
`Ctrl+L` signs you in. `Ctrl+T` starts a chat. `F7` shows what the agent actually ran.

Want it to sound more like a person you’d work with? Edit `%APPDATA%\deltafx\PERSONA.md`. The next message picks it up.

[Field guide](docs/guide.md) · [Inside the harness](docs/architecture/README.md) · [License](LICENSE)
