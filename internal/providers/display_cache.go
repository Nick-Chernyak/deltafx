package providers

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"deltafx/internal/profile"
)

type displayRecord struct {
	When      time.Time
	Selection Selection
}

// Only public model metadata is cached. Transport and permission decisions
// always use a live lookup; CLI access tokens never enter this file.
func displayPath(provider, model string) string {
	if provider != "claude" && provider != "codex" {
		return ""
	}
	root, err := profile.Dir()
	if err != nil {
		return ""
	}
	key := sha256.Sum256([]byte(model))
	return filepath.Join(root, "catalogs", provider+"-"+hex.EncodeToString(key[:8])+".json")
}
func saveDisplayCatalog(provider, model string, s Selection) {
	path := displayPath(provider, model)
	if path == "" {
		return
	}
	dir := filepath.Dir(path)
	if os.MkdirAll(dir, 0700) != nil {
		return
	}
	f, err := os.CreateTemp(dir, ".display-*")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(displayRecord{time.Now(), s})
	closeErr := f.Close()
	if err == nil && closeErr == nil {
		_ = profile.Replace(f.Name(), path)
	}
}
func DisplayCatalog(provider, model string) (Selection, bool) {
	path := displayPath(provider, model)
	if path == "" {
		return Selection{}, false
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() > 2<<20 {
		return Selection{}, false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return Selection{}, false
	}
	var rec displayRecord
	if json.Unmarshal(b, &rec) != nil || len(rec.Selection.Models) == 0 || time.Since(rec.When) > 7*24*time.Hour {
		return Selection{}, false
	}
	return rec.Selection, true
}
