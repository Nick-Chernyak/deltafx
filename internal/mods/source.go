package mods

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"deltafx/internal/winproc"
)

var refPattern = regexp.MustCompile(`^[a-zA-Z0-9._+/][a-zA-Z0-9._+/-]{0,199}$`)

func gitSource(src string) (uri, ref string, remote bool, err error) {
	if src == "" || len(src) > 2048 || unsafeText(src) {
		err = errors.New("invalid mod source")
		return
	}
	scp := strings.HasPrefix(src, "git@") && strings.Contains(src, ":")
	if !(scp || strings.HasPrefix(src, "https://") || strings.HasPrefix(src, "ssh://") || strings.HasPrefix(src, "file://")) {
		return src, "", false, nil
	}
	uri = src
	start := strings.Index(src, ":") + 1
	if !scp {
		parsed, e := url.Parse(src)
		if e != nil {
			return "", "", false, e
		}
		if parsed.User != nil {
			_, hasPassword := parsed.User.Password()
			if hasPassword || parsed.Scheme != "ssh" {
				return "", "", false, errors.New("keep credentials out of the mod source URL")
			}
		}
		if parsed.RawQuery != "" || parsed.Fragment != "" {
			return "", "", false, errors.New("use a Git URL without query or fragment")
		}
		base := strings.Index(src, "://") + 3
		slash := strings.IndexByte(src[base:], '/')
		if slash < 0 {
			return "", "", false, errors.New("Git URL needs a repository path")
		}
		start = base + slash
	}
	if p := strings.LastIndexByte(src[start:], '@'); p >= 0 {
		uri, ref = src[:start+p], src[start+p+1:]
		if !refPattern.MatchString(ref) || strings.Contains(ref, "..") || strings.HasPrefix(ref, "/") {
			return "", "", false, errors.New("invalid Git ref")
		}
	}
	return uri, ref, true, nil
}

type logBuffer struct{ bytes.Buffer }

func (b *logBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if left := (8 << 10) - b.Len(); left > 0 {
		b.Buffer.Write(p[:min(left, n)])
	}
	return n, nil
}

// Fetch objects without checking out repository hooks or running checkout
// filters from machine configuration. Git is only invoked by add/update.
func git(ctx context.Context, dir string, args ...string) (string, error) {
	flags := []string{"-c", "core.hooksPath=NUL", "-c", "submodule.recurse=false", "-c", "protocol.allow=never", "-c", "protocol.https.allow=always", "-c", "protocol.ssh.allow=always", "-c", "protocol.file.allow=always", "-C", dir}
	cmd := exec.Command("git", append(flags, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_LFS_SKIP_SMUDGE=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=NUL")
	var output logBuffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	kill, err := winproc.StartTree(cmd)
	if err != nil {
		return "", err
	}
	defer kill()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-ctx.Done():
		kill()
		<-done
		return "", ctx.Err()
	case err = <-done:
	}
	s := strings.TrimSpace(output.String())
	if err != nil {
		return "", fmt.Errorf("git %s: %w (%q)", args[0], err, s)
	}
	return s, nil
}

func stageSource(ctx context.Context, workspace, storeDir, temp, source string) (string, record, error) {
	uri, ref, remote, err := gitSource(source)
	if err != nil {
		return "", record{}, err
	}
	r := record{Source: uri, Ref: ref, On: true}
	if !remote {
		dir := uri
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(workspace, dir)
		}
		dir, err = filepath.EvalSymlinks(dir)
		if err != nil {
			return "", r, err
		}
		dir, err = filepath.Abs(dir)
		if err != nil {
			return "", r, err
		}
		if rel, e := filepath.Rel(dir, storeDir); e == nil && filepath.IsLocal(rel) {
			return "", r, errors.New("choose a mod folder that does not contain the mod store")
		}
		r.Source = dir
		return dir, r, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	dir := filepath.Join(temp, "repository")
	if err = os.Mkdir(dir, 0700); err != nil {
		return "", r, err
	}
	if _, err = git(ctx, dir, "init", "--quiet"); err != nil {
		return "", r, err
	}
	want := ref
	if want == "" {
		want = "HEAD"
	}
	if _, err = git(ctx, dir, "fetch", "--quiet", "--depth=1", "--no-tags", "--", uri, want); err != nil {
		return "", r, err
	}
	if _, err = git(ctx, dir, "checkout", "--quiet", "--detach", "FETCH_HEAD"); err != nil {
		return "", r, err
	}
	r.Commit, err = git(ctx, dir, "rev-parse", "HEAD")
	return dir, r, err
}
