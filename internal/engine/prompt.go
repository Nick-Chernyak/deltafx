package engine

import (
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

//go:embed system_prompt.md
var systemPrompt string

func readPersona() (string, error) {
	dir, err := ProfileDir()
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	return readProfileText(root, "PERSONA.md", 32<<10)
}

func (c *Client) personaInstructions() string {
	if c.j.ParentID != "" {
		return ""
	}
	body, err := readPersona()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		c.emit(Event{Kind: "notice", Text: "Skipped PERSONA.md: " + err.Error()})
	}
	body = strings.TrimSpace(strings.TrimPrefix(body, "\uFEFF"))
	if body == "" {
		return ""
	}
	return "User profile and communication preferences (PERSONA.md). Follow the user's current request if it differs.\n" + body + "\n\n"
}

func runtimeContext(workspace, mode string) string {
	info := fmt.Sprintf("\nRuntime context\nWorkspace: %s\nOS: Windows\nShell: PowerShell\nDate: %s\nPermission mode: %s", workspace, time.Now().Format("2006-01-02"), mode)
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return info
	}
	defer root.Close()
	f, err := root.Open(".git/HEAD")
	if err != nil {
		return info
	}
	defer f.Close()
	head, err := io.ReadAll(io.LimitReader(f, 1025))
	if err != nil || len(head) > 1024 {
		return info
	}
	value := strings.TrimSpace(string(head))
	if strings.HasPrefix(value, "ref: refs/heads/") {
		value = strings.TrimPrefix(value, "ref: refs/heads/")
	}
	if value == "" || strings.ContainsAny(value, "\n\r\x00") {
		return info
	}
	return info + fmt.Sprintf("\nGit HEAD: %q", value)
}
