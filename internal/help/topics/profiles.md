# Worker profiles and delegation

A profile names a worker specialization. Give it a required description in profile.json and optional instructions in a sibling prompt.md. Its directory name is the profile name. Use a lowercase letter first, followed by up to 63 lowercase letters, digits, hyphens or underscores.

This PowerShell example creates a reviewer profile in the current project.

    New-Item -ItemType Directory -Path .fx/agents/reviewer -Force | Out-Null
    '{"description":"Review code and cite file paths.","tools":["read_file","glob_files","grep_files","dfx_help"],"mcp_servers":[],"prompt":"append"}' | Set-Content -Encoding ascii .fx/agents/reviewer/profile.json
    'Inspect the requested changes and report concrete findings.' | Set-Content -Encoding ascii .fx/agents/reviewer/prompt.md

Enter /agents profiles to see reviewer. Ask the parent agent to use a new worker named audit with the reviewer profile to review the last changes. The corresponding subagent tool call uses these arguments.

    {"action":"message","agent":"audit","profile":"reviewer","message":"Review the last changes."}

/agents status shows progress. /agents open audit opens its saved transcript once the worker stops running. Its report goes back to the parent. Profile and assignment options apply when creating a worker. An existing worker keeps its captured profile and context.

## Fields in profile.json

  description  Required text explaining when to select this profile.
  provider     Optional claude, codex or the full ID of an enabled mod provider.
  model        Optional model supported by that provider.
  effort       Optional reasoning effort supported by that model.
  tools        Optional list of dfx tool names. Omit to inherit. An empty list grants no dfx tools. "*" allows all eligible tools. ["*", "!shell"] excludes the shell.
  mcp_servers  Optional list of MCP server names. An empty list excludes all external servers.
  prompt       "append" (default) or "replace" for the dfx worker instructions. Native Claude keeps its own system prompt.

Worker permissions also follow the parent chat. Nested profiles can narrow inherited tool access. dfx maps native Claude Read, Glob and Grep to the read_file, glob_files and grep_files profile permissions.

To install a personal profile, put the same directory under %APPDATA%\deltafx\agents, or under agents in DFX_HOME. For a portable mod, put it in team-kit/agents/reviewer alongside team-kit/mod.json and run dfx mod add (or update for an already-installed bundle). For a portable project, commit .fx/agents/reviewer with the project. Resolution checks the personal directory, enabled mods, then the project. Two enabled mods supplying the same profile name cause a conflict if a personal profile has not already resolved it.
