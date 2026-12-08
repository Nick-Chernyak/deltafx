# Tool permissions

Open /permissions in a chat to choose one of the four built-in permission modes. The choice is saved with the chat. New main chats start in auto. You can also enter the exact command below.

  /permissions auto       Auto review. dfx evaluates the requested action. An action can run, be held or require a user decision. Some actions use a separate model risk review.
  /permissions ask        Ask me. Changes and external calls request permission, subject to saved approvals and trusted hooks.
  /permissions read-only  Read only. The Go harness restricts the available tools. Native Claude disables Edit and Write, and dfx withholds the shell and external MCP tools.
  /permissions always     Always allow. dfx skips routine permission prompts and model risk reviews for available actions in this chat.

The main chat can use ordinary local files in a neighboring folder by relative path (such as ..\shared\notes.md) or absolute path. Its current mode governs access, including approval for an outside operation when required. Read only blocks edits, and tracked file edits can be undone through /undo. Shell commands and external MCP servers can have side effects outside file undo.

For a custom specialization such as a reviewer, create a worker profile with its own tools and instructions. Run dfx help profiles for a working example. Workers follow the parent chat’s current permissions and their own file scope. Tool availability, blocking hooks and Claude’s explicit permission rules also apply.

To remember an exact operation in the project, choose the workspace approval when it is offered. Use /allowlist to inspect and revoke saved rules.

    /allowlist view workspace
    /allowlist workspace remove <rule ID>
    /allowlist help

/stats shows recorded model usage, including risk reviews. /usage shows the linked Claude account’s limits when available.
