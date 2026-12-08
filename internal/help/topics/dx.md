# Linked chats with /dx

Enter /dx in the chat to open a child at the current conversation point. It appears under its parent in the sidebar. For example, from a chat about API errors, use /dx new Timeouts to open a named investigation. Native Claude Code forks the linked session. Creating a branch, switching chats and publishing a report do not call the model.

  /dx            Open a child immediately with an automatic name.
  /dx new <name> Open a named child.
  /dx up         Return to the immediate parent.
  /dx list       Browse this chat's children, their status and latest report. Press H for report history.
  /dx report     From a child, send a written update to its parent. Tab selects Open, Waiting or Completed. Enter previews the report and Y publishes it.

Click the arrow beside a parent to fold or unfold its children. The parent receives the published update. The rest of the child's conversation stays in the child.
