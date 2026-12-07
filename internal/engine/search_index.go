package engine

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Git-less installations still have the worktree and its index. Enumerate
// tracked paths independently, so pruning an ignored directory only hides
// its untracked files. Git remains authoritative for more advanced layouts.
func searchWithoutGit(ctx context.Context, root *os.Root, base, repo string, visit fs.WalkDirFunc) error {
	gitDir := filepath.Join(repo, ".git")
	info, err := os.Stat(gitDir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		data, err := os.ReadFile(gitDir)
		if err != nil {
			return err
		}
		target, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: ")
		if !ok || target == "" {
			return errors.New("invalid Git worktree metadata")
		}
		gitDir = resolveSearchPath(repo, target)
	}
	common := gitDir
	if data, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
		common = resolveSearchPath(gitDir, strings.TrimSpace(string(data)))
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir := filepath.Join(root.Name(), base)
	cfg, err := nativeSearchConfig(common)
	if err != nil {
		return err
	}
	var rules []ignoreRule
	for _, file := range []string{cfg.excludesFile, filepath.Join(common, "info", "exclude")} {
		if file == "" {
			continue
		}
		if data, err := os.ReadFile(file); err == nil {
			rules = appendSearchRules(rules, ".", data, cfg.foldCase)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	rules, ignored, err := ancestorSearchRules(repo, dir, rules, cfg.foldCase)
	if err != nil {
		return err
	}
	if ignored {
		return walkSearchTree(ctx, root, base, dir, nil, true, cfg.foldCase, visit)
	}
	data, err := readSearchIndex(filepath.Join(gitDir, "index"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var names []string
	if err == nil {
		tracked, err := trackedInIndex(ctx, data, cfg.sha256)
		if err != nil {
			return fmt.Errorf("read Git index without git executable: %w", err)
		}
		for _, name := range tracked {
			rel, err := filepath.Rel(dir, filepath.Join(repo, filepath.FromSlash(name)))
			if err == nil && filepath.IsLocal(rel) && rel != "." {
				names = append(names, filepath.ToSlash(rel))
			}
		}
	}
	err = walkSearchTree(ctx, root, base, repo, rules, false, cfg.foldCase, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return visit(p, d, err)
		}
		if d.Type().IsRegular() {
			names = append(names, strings.TrimPrefix(p, base+"/"))
		}
		return nil
	})
	if err != nil {
		return err
	}
	return visitSearchFiles(ctx, root, base, names, visit)
}

func readSearchIndex(file string) ([]byte, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// Match FX's git_index reader. A damaged or oversized index must not
	// turn a search into an unbounded allocation or hide tracked paths.
	const maxIndexBytes = 128 << 20
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxIndexBytes {
		return nil, errors.New("Git is required for this non-regular or oversized index")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxIndexBytes+1))
	if err == nil && len(data) > maxIndexBytes {
		return nil, errors.New("Git index grew past 128 MiB")
	}
	return data, err
}

func resolveSearchPath(dir, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(dir, p)
}

type searchGitConfig struct {
	foldCase, sha256 bool
	excludesFile     string
}

func nativeSearchConfig(common string) (searchGitConfig, error) {
	home, _ := os.UserHomeDir()
	globalDir := os.Getenv("XDG_CONFIG_HOME")
	if globalDir == "" {
		globalDir = filepath.Join(home, ".config")
	}
	cfg := searchGitConfig{excludesFile: filepath.Join(globalDir, "git", "ignore")}
	global := []string{filepath.Join(globalDir, "git", "config"), filepath.Join(home, ".gitconfig")}
	if file, ok := os.LookupEnv("GIT_CONFIG_GLOBAL"); ok {
		global = []string{file}
	}
	for _, file := range append(global, filepath.Join(common, "config")) {
		if file == "" {
			continue
		}
		data, err := os.ReadFile(file)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return cfg, err
		}
		section := ""
		for line := range strings.SplitSeq(string(data), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "[") {
				section = strings.ToLower(strings.Trim(line, "[]"))
				continue
			}
			key, value, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			value = strings.Trim(strings.TrimSpace(value), "\"")
			switch section + "." + strings.ToLower(strings.TrimSpace(key)) {
			case "core.ignorecase":
				cfg.foldCase = strings.EqualFold(value, "true") || strings.EqualFold(value, "yes") || value == "1"
			case "extensions.objectformat":
				cfg.sha256 = strings.EqualFold(value, "sha256")
			case "core.excludesfile":
				if strings.HasPrefix(value, "~/") {
					value = filepath.Join(home, value[2:])
				}
				cfg.excludesFile = resolveSearchPath(filepath.Dir(file), value)
			}
		}
	}
	return cfg, nil
}

// Git index versions 2/3 align entries to eight bytes. Version 4 prefixes a
// name with the number of bytes to remove from the preceding name. Required
// extensions (notably split and sparse indexes) must never be silently lost.
func trackedInIndex(ctx context.Context, data []byte, sha256Repo bool) ([]string, error) {
	oid := sha1.Size
	if sha256Repo {
		oid = sha256.Size
	}
	invalid := errors.New("invalid or truncated index")
	if len(data) < 12+oid || string(data[:4]) != "DIRC" {
		return nil, invalid
	}
	version := binary.BigEndian.Uint32(data[4:])
	if version < 2 || version > 4 {
		return nil, fmt.Errorf("unsupported index version %d", version)
	}
	rest := data[12 : len(data)-oid]
	var names []string
	last := ""
	for range binary.BigEndian.Uint32(data[8:]) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		start := len(rest)
		fixed := 42 + oid
		if start < fixed {
			return nil, invalid
		}
		flags := binary.BigEndian.Uint16(rest[fixed-2:])
		mode := binary.BigEndian.Uint32(rest[24:])
		if flags&0x4000 != 0 {
			if version == 2 {
				return nil, invalid
			}
			fixed += 2
		}
		if start < fixed {
			return nil, invalid
		}
		rest = rest[fixed:]
		prefix := ""
		if version == 4 {
			drop := 0
			for {
				if len(rest) == 0 || drop > len(last)>>7 {
					return nil, invalid
				}
				b := rest[0]
				rest = rest[1:]
				drop = drop<<7 | int(b&0x7f)
				if b&0x80 == 0 {
					break
				}
				drop++
			}
			if drop > len(last) {
				return nil, invalid
			}
			prefix = last[:len(last)-drop]
		}
		end := bytes.IndexByte(rest, 0)
		if end < 0 {
			return nil, invalid
		}
		last = prefix + string(rest[:end])
		rest = rest[end+1:]
		if version != 4 {
			padding := (-(start - len(rest))) & 7
			if padding > len(rest) {
				return nil, invalid
			}
			rest = rest[padding:]
		}
		if last != "" && (!fs.ValidPath(last) || !filepath.IsLocal(last) || strings.Contains("/"+strings.ToLower(last)+"/", "/.git/")) {
			return nil, invalid
		}
		if mode&0170000 == 0100000 && last != "" {
			names = append(names, last)
		}
	}
	for len(rest) > 0 {
		if len(rest) < 8 {
			return nil, invalid
		}
		n := binary.BigEndian.Uint32(rest[4:])
		if uint64(n) > uint64(len(rest)-8) {
			return nil, invalid
		}
		if rest[0] < 'A' || rest[0] > 'Z' {
			return nil, fmt.Errorf("Git is required for index extension %q", rest[:4])
		}
		rest = rest[8+int(n):]
	}
	return names, nil
}
