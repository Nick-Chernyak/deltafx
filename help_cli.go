package main

import (
	"fmt"
	"os"
	"strings"

	"deltafx/internal/help"
)

func helpCLI(args []string) error {
	page, err := help.Read(strings.Join(args, " "))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(os.Stdout, page)
	return err
}
