package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"

	"deltafx/internal/mcp"
	"deltafx/internal/mods"
)

func modCLI(args []string) error {
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	var ask func(string) bool
	if info, e := os.Stdin.Stat(); e == nil && info.Mode()&os.ModeCharDevice != 0 {
		ask = func(preview string) bool {
			fmt.Fprintf(os.Stderr, "%s\n\nInstall these reviewed contents? [y/N] ", preview)
			line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
			return strings.EqualFold(strings.TrimSpace(line), "y")
		}
	}
	msg, err := mods.Run(context.Background(), wd, args, ask)
	if msg != "" {
		fmt.Println(msg)
	}
	return err
}
func (a *app) modCommand(workspace, arg string) (string, error) {
	args, err := mcp.Split(arg)
	if err != nil {
		return "", err
	}
	result, err := mods.Run(a.ctx, workspace, args, nil)
	if err == nil && len(args) > 0 && (args[0] == "enable" || args[0] == "disable" || args[0] == "remove" || strings.HasPrefix(result, "Installed ") || strings.HasPrefix(result, "Updated ")) {
		mcp.Invalidate("")
	}
	return result, err
}
