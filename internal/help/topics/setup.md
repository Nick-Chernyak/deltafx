# Install and start dfx

Copy the Windows x64 dfx.exe to a folder on your PATH. Open a new PowerShell window to check the installation and start dfx.

    Get-Command dfx
    dfx --version
    dfx help
    dfx

To update an existing installation on another PC, run dfx update there with Git and Go on PATH. It builds and installs the current main revision. Restart dfx to use the new version.

Plain dfx opens the current PowerShell directory and shows its chats. Use dfx C:\code\my-project to open another directory directly. To show several folders in the sidebar, launch dfx --workspaces. Set $env:DFX_WORKSPACES='1' to enable the same switcher for subsequent launches from this PowerShell session.

For a subscription chat, install the Claude Code or Codex CLI on that PC and sign in. Ctrl+L in dfx opens provider login. Ctrl+T creates a chat and lets you choose its provider. An enabled mod can also supply a model endpoint. Local help works before the first sign-in and without a source checkout.

The default dfx profile directory is %APPDATA%\deltafx. This PowerShell example uses a separate profile for the current terminal.

    $env:DFX_HOME = Join-Path $env:LOCALAPPDATA 'dfx-lab'
    dfx .

To share settings, copy a project’s .fx/agents folder for project worker profiles, or copy your mod source folder and run dfx mod add on the destination. Each user reviews the mod locally. The installed mod registry is protected by Windows DPAPI for that user. Configure credentials on the destination.

Use dfx help mods for a working bundle and dfx help profiles for a worker profile.
