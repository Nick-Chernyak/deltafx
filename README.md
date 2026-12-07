# fx/nook

A little Windows terminal for people who keep one more coding chat open than they meant to. Pick a folder, open a few Claude or Codex tabs, paste screenshots, carry on. `=^.^=`

## Run it

Open PowerShell in a project and run:

```powershell
fx-nook .
```

Pass a folder to open it. Run `fx-nook` with no arguments to return to the last workspace and chat. The first chat in a new workspace uses Claude. Press **Ctrl+T** to pick either provider for a fresh chat. You can move to another tab while an answer streams.

Nook uses the Windows build of FX with Claude Code support. If `fx-win claude` already works on this PC, you have the engine. On a fresh machine, follow the [Windows fork setup guide](https://github.com/Nick-Chernyak/fx/blob/fdd249a1d/scripts/windows/fx-claude/README.md). Nook looks for `fx-win` on your PATH and in `%USERPROFILE%\.local\bin`. To pick another installation, run `fx-nook --fx "C:\tools\fx\fx-win.exe" .`.

**Ctrl+L** opens the sign-in picker. Claude launches `claude auth login --claudeai` for your Claude Code subscription. Codex launches `fx-win login codex` for your ChatGPT subscription. Existing FX sign-ins carry over. When the sign-in finishes, you return to your tabs.

## Keys worth knowing

| Do this | Keys |
| --- | --- |
| Open a project folder / cycle workspaces | Ctrl+O / Ctrl+B |
| Create a chat / cycle chats | Ctrl+T / Tab or Shift+Tab |
| Attach a screenshot or copied files | Ctrl+P |
| Attach pictures by path / remove the last one | Ctrl+F / Ctrl+X |
| Send / insert a newline | Enter / Ctrl+J |
| Scroll / stop the current turn | PgUp, PgDn / Esc |
| Close a chat or workspace tab | Ctrl+K |
| Show all shortcuts / quit | Ctrl+G / Ctrl+Q |

For two screenshots, take the first with Win+Shift+S and press Ctrl+P in Nook. Repeat for the second, type your question, and hit Enter once. You can also select several images in Explorer, copy them, and press Ctrl+P once. The filenames and count appear beside your draft. Plain text on the clipboard goes into the editor. Ctrl+P works even when Windows Terminal takes Ctrl+V for itself.

If a request fails, you get the draft and its attachments back. Already typing something else? Ctrl+R switches between the two drafts.

When FX asks for approval, review the action and its arguments. Use the arrow keys to select an option, then press Enter. PgUp and PgDn scroll long requests. An exclamation mark on a chat tab means it needs your attention.

## What lives where

Nook runs one FX process per opened conversation and talks to it over local stdin/stdout using the Agent Client Protocol. FX handles model calls, tools, permissions and durable history. Nook supplies workspace and chat tabs, the composer and the clipboard. The UI uses [Bubble Tea](https://github.com/charmbracelet/bubbletea) and [Lip Gloss](https://github.com/charmbracelet/lipgloss).

Tab order, short titles and FX session IDs live in `%AppData%\fx-nook\tabs.json`. Set `FX_NOOK_HOME` to choose another folder for that file. FX keeps conversations in its usual profile. Closing a tab leaves its saved session available in `fx-win sessions`. Drafts and unsent images live in memory until you send them, close the tab, or quit.

## Build from this checkout

Use Go 1.24 or newer. From the repository directory:

```powershell
go test ./...
go build -trimpath -o .\bin\fx-nook.exe .
.\bin\fx-nook.exe .
```

The regular tests run locally. See `app_live_test.go` for the opt-in check that sends a real prompt and reopens its saved session.
