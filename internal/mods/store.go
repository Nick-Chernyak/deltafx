package mods

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"

	"deltafx/internal/profile"
	"deltafx/internal/winsecret"
	"golang.org/x/sys/windows"
)

type record struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Source  string `json:"source"`
	Ref     string `json:"ref,omitempty"`
	Commit  string `json:"commit,omitempty"`
	Digest  string `json:"digest"`
	On      bool   `json:"on"`
}
type registry map[string]record

func home() (string, error) { dir, err := profile.Dir(); return filepath.Join(dir, "mods"), err }
func versionDir(dir string, r record) string {
	return filepath.Join(dir, "versions", r.Name+"-"+r.Digest)
}
func readState(dir string) (registry, error) {
	f, err := os.Open(filepath.Join(dir, "registry.dat"))
	if errors.Is(err, os.ErrNotExist) {
		return registry{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return nil, err
	}
	data, err = winsecret.Seal(data, false)
	if err != nil {
		return nil, fmt.Errorf("mod approvals cannot be read by this Windows account: %w", err)
	}
	var rs registry
	if err = json.Unmarshal(data, &rs); err != nil {
		return nil, err
	}
	if rs == nil || len(rs) > 32 {
		return nil, errors.New("invalid mod registry")
	}
	for n, r := range rs {
		b, err := hex.DecodeString(r.Digest)
		if n != r.Name || !validName.MatchString(n) || err != nil || len(b) != 32 {
			return nil, errors.New("invalid mod snapshot name")
		}
	}
	return rs, nil
}
func saveState(dir string, rs registry) error {
	b, err := json.Marshal(rs)
	if err != nil {
		return err
	}
	sealed, err := winsecret.Seal(b, true)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".save-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, werr := f.Write(sealed)
	if werr == nil {
		werr = f.Sync()
	}
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	if cerr != nil {
		return cerr
	}
	return profile.Replace(f.Name(), filepath.Join(dir, "registry.dat"))
}
func locked(dir string, fn func() error) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "registry.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err = windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &windows.Overlapped{}); err != nil {
		return err
	}
	return fn()
}

var pins = struct {
	sync.Mutex
	files map[string]*os.File
}{files: map[string]*os.File{}}

func pin(dir, key string) error {
	p := filepath.Join(dir, "pins", key)
	pins.Lock()
	defer pins.Unlock()
	if pins.files[p] != nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	if err = windows.LockFileEx(windows.Handle(f.Fd()), 0, 0, 1, 0, &windows.Overlapped{}); err != nil {
		f.Close()
		return err
	}
	pins.files[p] = f
	return nil
}

// Close releases this process's snapshot pins at application shutdown.
func Close() {
	pins.Lock()
	defer pins.Unlock()
	for p, f := range pins.files {
		f.Close()
		delete(pins.files, p)
	}
}

func collect(dir string, rs registry) {
	keep := map[string]bool{}
	for _, r := range rs {
		keep[filepath.Base(versionDir(dir, r))] = true
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "versions"))
	root, err := os.OpenRoot(filepath.Join(dir, "versions"))
	if err != nil {
		return
	}
	defer root.Close()
	for _, e := range entries {
		key := e.Name()
		i := strings.LastIndexByte(key, '-')
		if keep[key] || !e.IsDir() || i < 1 || !validName.MatchString(key[:i]) || len(key[i+1:]) != 64 {
			continue
		}
		if _, err := hex.DecodeString(key[i+1:]); err != nil {
			continue
		}
		p := filepath.Join(dir, "pins", key)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			continue
		}
		f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			continue
		}
		err = windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
		if err == nil {
			err = root.RemoveAll(key)
		}
		f.Close()
		if err == nil {
			_ = os.Remove(p)
		}
	}
}

func reparse(in fs.FileInfo) bool {
	attr, ok := in.Sys().(*syscall.Win32FileAttributeData)
	return in.Mode()&os.ModeSymlink != 0 || ok && attr.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

// treeDigest visits a bounded tree in sorted path order. If dest is provided
// the exact bytes that enter the digest are also written into the staging area.
func treeDigest(ctx context.Context, src, dest string, manifest *bytes.Buffer) (string, error) {
	info, err := os.Lstat(src)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || reparse(info) {
		return "", errors.New("mod root must be a regular directory")
	}
	root, err := os.OpenRoot(src)
	if err != nil {
		return "", err
	}
	defer root.Close()
	h := sha256.New()
	var total int64
	count := 0
	err = fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if path == "." {
			return nil
		}
		if strings.EqualFold(d.Name(), ".git") {
			if dest == "" {
				return errors.New("installed mod contains an unreviewed .git entry")
			}
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if count++; count > 4096 || strings.Count(path, "/") > 64 || unsafeText(path) || !filepath.IsLocal(filepath.FromSlash(path)) || strings.Contains(path, ":") {
			return errors.New("mod tree has too many files, excessive nesting or an invalid path")
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if reparse(info) {
			return fmt.Errorf("mod package contains a reparse point: %q", path)
		}
		target := filepath.Join(dest, filepath.FromSlash(path))
		if d.IsDir() {
			fmt.Fprintf(h, "d %s\x00", path)
			if dest != "" {
				return os.Mkdir(target, 0700)
			}
			return nil
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("mod package contains a special file: %q", path)
		}
		f, err := root.Open(filepath.FromSlash(path))
		if err != nil {
			return err
		}
		defer f.Close()
		blob := sha256.New()
		var out io.Writer = blob
		var dst *os.File
		if dest != "" {
			dst, err = os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
			if err != nil {
				return err
			}
			out = io.MultiWriter(blob, dst)
		}
		budget := (64 << 20) - total + 1
		isManifest := strings.EqualFold(path, "mod.json")
		if isManifest {
			budget = min(budget, (64<<10)+1)
			out = io.MultiWriter(out, manifest)
		}
		n, err := io.Copy(out, io.LimitReader(f, budget))
		if dst != nil {
			err = errors.Join(err, dst.Close())
		}
		if err != nil {
			return err
		}
		if isManifest && n > 64<<10 {
			return errors.New("mod.json exceeds 64 KiB")
		}
		total += n
		if total > 64<<20 {
			return errors.New("mod package exceeds 64 MiB")
		}
		fmt.Fprintf(h, "f %s\x00%x", path, blob.Sum(nil))
		return nil
	})
	return hex.EncodeToString(h.Sum(nil)), err
}

func loadBundle(ctx context.Context, dir string, r record) (Bundle, error) {
	path := versionDir(dir, r)
	var manifest bytes.Buffer
	digest, err := treeDigest(ctx, path, "", &manifest)
	if err != nil {
		return Bundle{}, err
	}
	if digest != r.Digest {
		return Bundle{}, fmt.Errorf("installed contents of mod %q changed. Reinstall the reviewed source", r.Name)
	}
	m, err := decode(manifest.Bytes())
	if err != nil {
		return Bundle{}, err
	}
	if m.Name != r.Name || m.Version != r.Version {
		return Bundle{}, errors.New("mod manifest differs from the registry")
	}
	return Bundle{m, path, digest}, nil
}

func Enabled() ([]Bundle, error) {
	dir, err := home()
	if err != nil {
		return nil, err
	}
	if _, err = os.Stat(filepath.Join(dir, "registry.dat")); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var enabled []Bundle
	err = locked(dir, func() error {
		rs, err := readState(dir)
		if err != nil {
			return err
		}
		var errs []error
		for _, r := range ordered(rs) {
			if !r.On {
				continue
			}
			b, err := loadBundle(context.Background(), dir, r)
			if err == nil {
				err = pin(dir, filepath.Base(b.Root))
			}
			if err != nil {
				errs = append(errs, err)
				continue
			}
			enabled = append(enabled, b)
		}
		return errors.Join(errs...)
	})
	return enabled, err
}
func ordered(rs registry) []record {
	var list []record
	for _, r := range rs {
		list = append(list, r)
	}
	slices.SortFunc(list, func(a, b record) int { return strings.Compare(a.Name, b.Name) })
	return list
}
