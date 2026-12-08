# Install and share a mod

A mod is a directory with a mod.json manifest. It can supply themes, worker profiles, skills, providers and MCP servers. This PowerShell example creates a theme in a new bundle directory. Run it from a folder where a new team-kit directory belongs.

    New-Item -ItemType Directory -Path team-kit/themes -Force | Out-Null
    '{"name":"team-kit","version":"1.0.0","description":"Team theme"}' | Set-Content -Encoding ascii team-kit/mod.json
    '{"type":"dark","colors":{"accent":"#8FDBB3","inline_code":"#BDEACD"}}' | Set-Content -Encoding ascii team-kit/themes/team-mint.json
    dfx mod add .\team-kit
    dfx mod show team-kit --json

Review the source, digest and declared endpoints. Approve at the interactive prompt, or run the displayed command with --accept and its code for the exact revision. In a chat, select /theme team-mint. The TUI also supports /mods list and /mods add with a local path. For a path containing spaces, put it in double quotes.

    dfx mod list
    dfx mod update team-kit
    dfx mod disable team-kit
    dfx mod enable team-kit
    dfx mod remove team-kit

Use update after editing the source. dfx runs from the reviewed snapshot. To use the same bundle on another PC, copy team-kit or clone its source there and run dfx mod add again. Local directories work offline. For a Git installation, pass a supported Git URL and optionally append @tag, @branch or @commit.

## Bundle layout

    mod.json                        name, version, description, providers, mcp
    themes/<name>.json              /theme
    agents/<name>/profile.json      /agents profiles
    agents/<name>/prompt.md         optional worker instructions
    skills/<name>/SKILL.md          /skills

Run dfx help profiles to add a worker to this same bundle. Providers and MCP servers can depend on endpoint credentials or executables installed on the destination.
