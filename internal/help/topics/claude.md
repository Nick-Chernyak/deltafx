# Claude Code in dfx

New Claude chats use the native Claude Code runtime by default. Launch dfx in your project and choose Claude for the chat. Claude owns the agent loop, prompt cache, thinking, context management, session persistence and automatic compaction. dfx adds its terminal, permissions, tracked file edits, PowerShell sessions and named workers.

  /compact [focus]  Request Claude’s own compaction with an optional focus.
  /dx               Create a linked child chat from the current conversation.
  /dx list          See linked chats. Select a child in the sidebar to switch.
  /fork             Select an earlier prompt to fork from.
  /usage            Show the linked Claude account’s limits and recorded chat usage.
  /stats            Inspect this chat’s model calls, risk reviews and token counters.
  /undo             Inspect a tracked file edit and undo it after confirmation.

Claude controls its own memory. In writable chats it can update its private memory directory with its native tools. Edits to ordinary local files go through dfx permissions and file undo, including files in a neighboring project. The dfx shell and external MCP tools have their own side effects.

For new chats using the older dfx agent loop, start dfx --legacy-claude . instead. Saved chats resume with the runtime they were created with.
