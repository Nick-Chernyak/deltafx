package mods

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func put(t *testing.T, dir, path, body string) {
	t.Helper()
	p := filepath.Join(dir, path)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}
func runMod(t *testing.T, workspace string, args ...string) string {
	t.Helper()
	s, e := Run(context.Background(), workspace, args, nil)
	if e != nil {
		t.Fatal(args, e)
	}
	return s
}
func fixture(t *testing.T) (string, string) {
	t.Helper()
	p := t.TempDir()
	t.Setenv("DFX_HOME", p)
	w := t.TempDir()
	s := filepath.Join(w, "my mod")
	t.Cleanup(Close)
	put(t, s, "mod.json", `{"name":"glm","version":"1.0.0","description":"Coding plan","providers":{"glm":{"protocol":"openai-chat-completions","base_url":"http://127.0.0.1:1/v1","auth":{"type":"none"}}}}`)
	put(t, s, "skills/check/SKILL.md", "---\nname: check\ndescription: Check things\n---\nRead README.")
	return w, s
}
func TestFXModLifecycle(t *testing.T) {
	w, s := fixture(t)
	preview := runMod(t, w, "add", s)
	fields := strings.Fields(preview)
	var token string
	for i, f := range fields {
		if f == "--accept" {
			token = fields[i+1]
		}
	}
	if token == "" {
		t.Fatal(preview)
	}
	bs, e := Enabled()
	if e != nil || len(bs) != 0 {
		t.Fatal(bs, e)
	}
	put(t, s, "extra.md", "new after preview")
	if _, e = Run(context.Background(), w, []string{"add", s, "--accept", token}, nil); e == nil {
		t.Fatal("stale review approved")
	}
	runMod(t, w, "add", "--yes", s)
	bs, e = Enabled()
	if len(bs) != 1 || e != nil {
		t.Fatal(bs, e)
	}
	old := bs[0].Root
	put(t, s, "extra.md", "updated bytes")
	runMod(t, w, "update", "glm", "--yes")
	bs, e = Enabled()
	if e != nil || len(bs) != 1 || bs[0].Root == old {
		t.Fatal(bs, e)
	}
	first, _ := os.ReadFile(filepath.Join(old, "extra.md"))
	second, _ := os.ReadFile(filepath.Join(bs[0].Root, "extra.md"))
	if string(first) == string(second) || len(first) == 0 {
		t.Fatal("live old version lost")
	}
	runMod(t, w, "disable", "glm")
	bs, e = Enabled()
	if len(bs) != 0 || e != nil {
		t.Fatal(bs, e)
	}
	runMod(t, w, "enable", "glm")
	var v map[string]any
	if err := json.Unmarshal([]byte(runMod(t, w, "show", "glm", "--json")), &v); err != nil || v["status"] != "on" || v["kind"] != "mod_show" || v["source"] != s {
		t.Fatal(v, err)
	}
	bs, _ = Enabled()
	put(t, bs[0].Root, "extra.md", "tampered")
	if bs, e = Enabled(); len(bs) > 0 || e == nil {
		t.Fatal("accepted changed package")
	}
	runMod(t, w, "remove", "glm")
	if bs, e = Enabled(); len(bs) > 0 || e != nil {
		t.Fatal(bs, e)
	}
}
func TestFXModGitPin(t *testing.T) {
	w, s := fixture(t)
	if _, e := exec.LookPath("git"); e != nil {
		t.Skip("requires git")
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=FX Test", "-c", "user.email=fx@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "v1"}, {"-c", "tag.gpgsign=false", "tag", "v1"}} {
		cmd := exec.Command("git", append([]string{"-C", s}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	uri := (&url.URL{Scheme: "file", Path: "/" + filepath.ToSlash(s)}).String() + "@v1"
	runMod(t, w, "add", "--yes", uri)
	info := runMod(t, w, "show", "glm", "--json")
	if !strings.Contains(info, `"pinned": true`) || !strings.Contains(info, `"commit":`) {
		t.Fatal(info)
	}
	if got := runMod(t, w, "update", "glm", "--yes"); !strings.Contains(got, "pinned at v1") {
		t.Fatal(got)
	}
}
func TestInvalidFXModManifests(t *testing.T) {
	for _, s := range []string{`{"name":"bad","name":"good","version":"1"}`, `{"name":"name","version":"1","hooks":{}}`, `{"name":"n","version":"1","description":null}`, `{"name":"n","version":"1","mcp":{"x":{"command":[]}}}`} {
		if _, e := decode([]byte(s)); e == nil {
			t.Fatal(s)
		}
	}
	w, s := fixture(t)
	put(t, s, "mod.json", fmt.Sprintf(`{"name":"n","version":"1","description":%q}`, "x\x1b[2J"))
	if _, e := Run(context.Background(), w, []string{"add", "--yes", s}, nil); e == nil {
		t.Fatal("accepted unsafe display text")
	}
}
