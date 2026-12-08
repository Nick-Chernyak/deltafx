# FX mods on Windows

A mod is a folder with a `mod.json`. It can supply skills, worker profiles, colors, model endpoints and MCP servers. The bundle format comes from [FX at ee0b345](https://github.com/vercel-labs/fx/tree/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/core/mods). The Go harness reads installed bundles directly.

## Try a local mod

Create two files in a folder named `tiny-mod`.

`tiny-mod/mod.json`

```json
{"name":"tiny-mod","version":"1.0.0","description":"A little teal for the terminal."}
```

`tiny-mod/themes/mint-chip.json`

```json
{
  "type": "dark",
  "colors": {
    "accent": "#8FDBB3",
    "inline_code": "#BDEACD",
    "heading": {"fg": "#D4C1FF", "bold": true},
    "dim": "#91A59E"
  }
}
```

From that folder's parent in PowerShell, run `dfx mod add .\tiny-mod`. Review the contents and enter **y**. In Δf, type `/theme mint-chip`. The selection carries over to the next launch. Run `/theme` to browse colors and `/theme fx` to return to Δf's palette.

The TUI also understands `/mods add ".\tiny-mod"`. It shows the review and a command with an approval code. That code covers the exact revision in the preview. Editing any file changes the code.

## Manage a bundle

```powershell
dfx mod list
dfx mod show tiny-mod --json
dfx mod update tiny-mod
dfx mod disable tiny-mod
dfx mod enable tiny-mod
dfx mod remove tiny-mod
```

Use the same verbs with `/mods`. A bare `update` checks all unpinned sources. To install from Git, pass an HTTPS, SSH or `file://` repository URL. Append `@tag`, `@branch` or `@commit` to pin the fetched commit. Git runs during an explicit add or update. Local folders work offline. For unattended installs, `--accept CODE` checks the previewed revision. Use `--yes` when you have reviewed the source independently.

## Inside a bundle

| File or field | Where it shows up |
| --- | --- |
| `skills/<name>/SKILL.md` and sibling files | Open `/skills` or let the model load the skill by name. |
| `agents/<name>/profile.json` and `prompt.md` | Worker profiles for the subagent tool. |
| `themes/<name>.json` | Select the theme with `/theme`. Δf maps the FX and VS Code interface colors used by its renderer, including inline code, headings, selections, dividers and warnings. |
| `providers` in `mod.json` | Reviewed endpoints for model chats. |
| `mcp` in `mod.json` | Inspect with `/mcp`. A stdio server starts inside its installed snapshot. HTTP and SSE servers use the declared URL. |

The FX manifest accepts `name`, `version`, `description`, `providers` and `mcp` at its top level. Hook definitions use the separate `/hooks` workflow. Δf's Markdown renderer displays fenced code as plain text and uses interface colors for inline code and headings.

For a theme you own, place the JSON in `%APPDATA%\deltafx\themes`. Your copy wins over the same name in a bundle. Two enabled bundles claiming the same name cancel each other out. The shipped palettes are `geist`, `breadbin`, `dotmatrix` and `beige`, each with the original FX light and dark colors. Choose `off` for terminal colors.

Set `"user.foreground": "#A5BCCF"` in the theme’s `colors` object to tint draft text and sent prompts. Users can override that color independently in `/theme` under **User text color**.

## What gets trusted

Add and update preview the source, Git commit where applicable, SHA-256, assets and declared endpoints. Check scripts, binaries, supplied prompts and remote hosts before approving a package. A stdio MCP server runs with your Windows account. The selected model provider receives the conversation. Permissions for the agent to invoke MCP tools still apply.

Δf copies the reviewed tree into its profile and records the digest in a Windows DPAPI-protected registry. Changing the source folder takes effect after `update`. A modified installed snapshot fails verification. Existing readers can finish using a pinned snapshot while another Δf window updates the bundle. Override `DFX_HOME` to keep a separate profile.

For MCP names, your profile configuration wins, followed by a single enabled mod, then the approved workspace declaration. When two mods supply the same name, neither mod receives those calls. Within one Δf process, chats in different workspaces can share a bundle’s stdio server. Set `shared: false` on a stdio declaration to give each chat a separate process. Streamable HTTP supports dynamic OAuth registration, pre-registered clients, client metadata URLs and a configured callback port. The native client reports an error for explicit OAuth scopes, a distinct resource override or a standalone issuer. Legacy SSE accepts a configured bearer token. A server using native executables or PATH dependencies still depends on the versions installed on this machine.

The harness starts without fetching a mod catalog, release notes or external help. Once enabled, a remote MCP server can receive tool discovery requests during a turn. A Git source is contacted when you explicitly add or update it.

The shipped palettes come directly from the [FX theme files](https://github.com/vercel-labs/fx/tree/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/src/core/shared/themes). The Windows MCP integration test runs the [FX stdio fixture](https://github.com/vercel-labs/fx/blob/ee0b345d67e18ebba17b1a611ab9abf2189c88bd/tests/tla/drivers/mods/fixtures/mod-stdio-server.ts) with Bun. Both are distributed under [Apache-2.0](../LICENSE).
