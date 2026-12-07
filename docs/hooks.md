# Local hooks

Hooks run local commands at points in a Δf session. A hook gets a JSON object on stdin and replies with JSON on stdout. You can use one to check an edit, adjust tool arguments or redact a tool result before the next model request.

Put this in `.dfx/hooks.json` in a scratch workspace. It asks for review before a write, even if a saved approval matches.

```json
{
  "hooks": {
    "PreToolUse": [{
      "matcher": "write_file|edit_file",
      "hooks": [{
        "id": "review-edits",
        "type": "command",
        "command": "Write-Output '{\"hookSpecificOutput\":{\"hookEventName\":\"PreToolUse\",\"permissionDecision\":\"ask\"}}'",
        "timeout": 5,
        "on_failure": "block"
      }]
    }]
  }
}
```

In the TUI, open `/hooks`, review the commands and the scripts they call, then enter the displayed `/hooks trust TOKEN`. A changed configuration needs a fresh review. Trust is scoped to the Windows user and workspace. If you used observer-only hooks in an earlier build, review them once after upgrading.

| TUI command | What it does |
|---|---|
| `/hook list` | Shows IDs, sources, matchers, commands and trust status. `/hooks` opens the same view. |
| `/hook show review-edits` | Shows one command. Entries without an explicit ID get one in the list. |
| `/hook disable review-edits`, `/hook enable review-edits` | Changes one reviewed command for this workspace. The setting survives a restart. |
| `/hook test PreToolUse --match write_file --input {"tool_input":{"path":"demo.txt"}}` | Runs matching enabled commands against a sample event after trust. Put the optional JSON argument last. |
| `/hook log --limit 10` | Shows recent local timestamps, event names, counts and decisions. |
| `/hook untrust` | Removes the workspace grant. `/hooks revoke` also works. |

### Where hooks come from

Δf reads the profile's `hooks.json`, then `.fx/hooks.json` and `.dfx/hooks.json` in the workspace. Profile `workspaces` entries may define additional hooks under an absolute workspace path. Setting `"claude_settings": true` in the profile's `hooks.json` also imports command hooks from the user's `.claude/settings.json` and the workspace's `.claude/settings.json` and `.claude/settings.local.json`. All of those commands appear in the same review.

String commands use Windows PowerShell. Use an argv array such as `["pwsh", "-NoProfile", "-File", "./review.ps1"]` to select a different interpreter. Each process starts in the workspace and receives `FX_PROJECT_DIR`, `CLAUDE_PROJECT_DIR`, `FX_HOOK_EVENT` and, during a session, `FX_SESSION_ID`. A hook can read and write as your Windows user. Review scripts again when their contents change. The trust fingerprint covers configuration files. Hook timeouts also stop their subprocesses.

### What hooks can change

Session hooks receive a `transcript_path`. For a new or migrated chat it points to `sessions/<id>/events.jsonl` in the profile. Read complete lines in sequence. Each line contains the operations committed together in its `events` array. A legacy chat exposes its original JSON transcript until its first write.

| Event | Model or runtime effect |
|---|---|
| `SessionStart`, `SubagentStart` | Add stable session instructions at the start of the first turn. |
| `PostModelSwitch` | Add context to the next turn. |
| `UserPromptSubmit` | Rewrite the model-facing prompt with `updatedPrompt`, add context, block submission or stop. The chat preserves what you typed. |
| `InstructionsLoaded` | Skip loading the instruction file. |
| `PreToolUse` | Return `updatedInput`, `additionalContext` and a permission decision. Rewritten arguments still pass normal path and tool checks. |
| `PermissionRequest`, `PermissionDenied` | Set `decision.behavior` to `allow` or `deny`. A denial from an automated check can invite a fresh proposal with `retry: true`, up to three times per turn. |
| `PostToolUse`, `PostToolUseFailure`, `PostToolBatch` | Add context or stop the turn. A successful tool result can be replaced with `updatedToolOutput` or `updatedMCPToolOutput`. |
| `Stop`, `SubagentStop` | Return a top-level `decision` of `block` and a `reason` to continue for up to three more model responses. |
| `PreCompact`, `PostCompact` | Block compaction or add summary instructions before it. The post event observes the saved summary. |
| `ConfigChange`, `PreModelSwitch` | Block supported model and effort changes. |
| `PreModelRequest`, `PostModelRequest`, `SessionEnd`, `StopFailure`, `Interrupt`, `Notification` | Observe lifecycle events. Return `systemMessage` for a visible notice. |

Put event-specific fields inside `hookSpecificOutput`. Hooks run in configuration order. Deny takes precedence over ask, then allow. The first accepted replacement wins and additional context accumulates. An explicit hook request for a human opens the permission prompt. External file reads require human approval. For MCP calls and hosted web search the normal admission path still runs, including automatic review when that mode is selected. Read-only chats and independently reopened workers skip command hooks. Attached workers with write access inherit the parent's trust and permission limits.

Each command may emit up to 1 MiB on stdout and 64 KiB on stderr. Returned context and reasons are capped at 10,000 characters per hook. The `async` setting executes synchronously as in the pinned FX implementation. For a minimal machine-readable reply, write only the JSON to stdout and send diagnostics to stderr.
