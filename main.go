// Δf is a native Windows coding harness and terminal workspace.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"deltafx/internal/catalog"
	"deltafx/internal/engine"
	"deltafx/internal/mcp"
	"deltafx/internal/mods"
	"deltafx/internal/ui"
)

const versionBanner = "Δf 0.7.6 · Go harness · Windows"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "dfx:", err)
		os.Exit(1)
	}
}
func run() error {
	defer mods.Close()
	defer mcp.Close()
	if len(os.Args) > 1 && os.Args[1] == "update" {
		return updateCLI(os.Args[2:])
	}
	if len(os.Args) > 1 && (os.Args[1] == "mod" || os.Args[1] == "mods") {
		return modCLI(os.Args[2:])
	}
	if len(os.Args) > 1 && (os.Args[1] == "--mcp" || os.Args[1] == "mcp") {
		wd, err := os.Getwd()
		if err != nil {
			return err
		}
		if code := mcp.Main(os.Args[2:], wd, os.Stdout, os.Stderr); code != 0 {
			return errors.New("MCP command failed")
		}
		return nil
	}
	flags := flag.NewFlagSet("dfx", flag.ContinueOnError)
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "Usage: dfx [--legacy-claude] [project-directory]\n       dfx update\n       dfx mcp <command>\n       dfx mod <command>\n\nNew Claude chats use the native Claude Code runtime by default.\n--legacy-claude selects the legacy dfx agent loop for new Claude chats.\n--native-first explicitly selects the native runtime. Saved chats resume with their original runtime.\nType /help in a chat.")
	}
	version := flags.Bool("version", false, "Show version")
	nativeFirst := flags.Bool("native-first", false, "Use Claude Code's native agent loop for new Claude chats")
	legacyClaude := flags.Bool("legacy-claude", false, "Use the legacy dfx agent loop for new Claude chats")
	if err := flags.Parse(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *legacyClaude && *nativeFirst {
		return errors.New("choose only one Claude runtime flag")
	}
	if *version {
		fmt.Println(versionBanner)
		return nil
	}
	if flags.NArg() > 1 {
		return errors.New("pass a single project directory")
	}
	if *nativeFirst || *legacyClaude {
		mode := "1"
		if *legacyClaude {
			mode = "0"
		}
		if err := os.Setenv("DFX_CLAUDE_NATIVE", mode); err != nil {
			return err
		}
	}
	dir, err := engine.ProfileDir()
	if err != nil {
		return err
	}
	store, err := catalog.Open(dir)
	if err != nil {
		return err
	}
	if os.Getenv("DFX_HOME") == "" {
		cfg, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		if err := store.ImportTabs(filepath.Join(cfg, "fx-nook", "tabs.json")); err != nil {
			return err
		}
	}
	state, err := store.Read()
	if err != nil {
		return err
	}
	if flags.NArg() == 1 || len(state.Workspaces) == 0 {
		p := flags.Arg(0)
		if p == "" {
			p = "."
		}
		state, err = store.Workspace(p, "claude")
		if err != nil {
			return err
		}
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	app := newApp(store, self)
	defer app.close()
	return ui.Run(ui.New(screenState(state), app.actions()))
}
