package profile

import (
	"os"
	"path/filepath"
)

// Dir is the Windows profile shared by chats, skills and MCP.
func Dir() (string, error) {
	if d := os.Getenv("DFX_HOME"); d != "" {
		return filepath.Abs(d)
	}
	d, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "deltafx"), nil
}
