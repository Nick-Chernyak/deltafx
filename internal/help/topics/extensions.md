# Skills, MCP, hooks and persona

Skills provide instructions and supporting files on demand. Put a project skill under .dfx/skills/<name>/SKILL.md or package skills/<name>/SKILL.md in a mod. Open /skills to browse, select or install a skill.

MCP connects tools from local programs or remote servers. Inspect configured servers with dfx mcp list or /mcp. This example registers a Node server for the project. Substitute the path to your installed script.

    dfx mcp add --project notes -- node C:\tools\notes-server.js
    dfx mcp list

Review and trust the project server when prompted. Configure its dependencies and credentials on each PC.

Hooks run commands at lifecycle events. Put project hook definitions in .dfx/hooks.json. Open /hooks to review the commands and source, then use /hooks trust with the displayed token. /hooks revoke removes that workspace grant.

For preferences across chats, put a UTF-8 PERSONA.md in %APPDATA%\deltafx or your DFX_HOME directory. The selected provider receives those instructions. Put shared project instructions in AGENTS.md at the project root. For a worker-specific prompt, use the profile layout in dfx help profiles.
