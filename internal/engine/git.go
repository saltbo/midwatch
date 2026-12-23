package engine

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/saltbo/midwatch/internal/store"
)

// Git runs git for Midwatch's own clones.
type Git struct {
	// Helpers are git's credential helpers by URL prefix. They are set in each
	// clone, so an agent pushes from its worktree as its owner would.
	Helpers map[string]string
}

func (g Git) run(ctx context.Context, dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	// Asked to end, git takes its lock files away. Killed, it leaves them, and
	// every later command in that clone fails.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %.600s", args[0], err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// sync clones a connection's files, or brings a clean clone up to date. A
// clone with local changes is left alone so the owner's work cannot be lost.
//
// The crews' worktrees keep their commits in the clone, so one is never taken
// for useless because git failed: git may be missing for a while, and the core
// may be stopping. Then the error is returned, and the disk stays as it is.
func (e *Engine) sync(ctx context.Context, id int64) (c store.Connection, err error) {
	err = e.hold(ctx, fmt.Sprintf("clone/%d", id), func() error {
		if c, err = store.Get[store.Connection](e.Store, id); err != nil || c.Clone == "" {
			return err
		}
		path, found, err := e.findClone(ctx, c)
		if err != nil {
			return err
		}
		if !found {
			if err := e.clone(ctx, c, path); err != nil {
				return err
			}
			// From here on it is known to be this connection's, also when it
			// cannot be brought up to date.
			c.Path = path
			if err := store.Update(e.Store, &c, "path"); err != nil {
				return err
			}
		}
		if err := e.update(ctx, c, path); err != nil {
			return fmt.Errorf("the clone at %s: %w", path, err)
		}
		c.Path = path
		return store.Update(e.Store, &c, "path")
	})
	return c, err
}

// findClone returns where the clone of a connection is, or where it is to be
// made when there is none.
func (e *Engine) findClone(ctx context.Context, c store.Connection) (path string, found bool, err error) {
	// The path on record comes first and is not questioned. This keeps a clone
	// usable after its repository was renamed on the forge.
	if c.Path != "" {
		if found, err := holdsClone(c.Path); err != nil || found {
			return c.Path, found, err
		}
	}
	path = e.Home.Repo(c.ID, strings.TrimSuffix(filepath.Base(c.Clone), ".git"))
	if found, err := holdsClone(path); err != nil || !found {
		return path, false, err
	}
	// Midwatch 0.1 used the same folders, with numbers of its own.
	origin, err := e.origin(ctx, path)
	if err != nil {
		return path, false, fmt.Errorf("the clone at %s: %w", path, err)
	}
	return path, sameRemote(origin, c.Clone), nil
}

// origin is where a clone comes from, or empty when it does not say.
func (e *Engine) origin(ctx context.Context, path string) (string, error) {
	// Listing succeeds in every repository, so that a failure is never mistaken
	// for a repository without an origin.
	list, err := e.Git.run(ctx, path, "config", "--local", "--list", "-z")
	if err != nil {
		return "", err
	}
	for _, kv := range strings.Split(list, "\x00") {
		if v, ok := strings.CutPrefix(kv, "remote.origin.url\n"); ok {
			return v, nil
		}
	}
	return "", nil
}

// partialClone is the folder a clone is made in. No repository has a name with
// a tilde, so it is never a clone of anyone.
const partialClone = "~partial"

// clone makes a new clone at path. What is there goes only once the new one is
// complete, and is moved aside unless it is certain that nothing is in it.
func (e *Engine) clone(ctx context.Context, c store.Connection, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	partial := filepath.Join(filepath.Dir(path), partialClone)
	if err := os.RemoveAll(partial); err != nil {
		return err
	}
	args := []string{"clone", "-q"}
	for url, h := range e.Git.Helpers {
		args = append(args, "-c", "credential."+url+".helper=", "-c", "credential."+url+".helper="+h)
	}
	_, err := e.Git.run(ctx, "", append(args, c.Clone, partial)...)
	if err == nil {
		err = e.makeWay(c, path)
	}
	if err == nil {
		err = os.Rename(partial, path)
	}
	if err != nil {
		_ = os.RemoveAll(partial)
	}
	return err
}

// makeWay frees path for a new clone.
func (e *Engine) makeWay(c store.Connection, path string) error {
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	if off, err := brokenOff(path); err != nil {
		return err
	} else if off {
		return os.RemoveAll(path)
	}
	moved, err := moveLegacyClone(path)
	if err != nil {
		return fmt.Errorf("%s is not a clone of %s and could not be moved: %w", path, c.Clone, err)
	}
	if e.Log != nil {
		e.Log.Warn("moved legacy clone", "connection", c.ID, "from", path, "to", moved, "clone", c.Clone)
	}
	return nil
}

// dropClone removes the clone of a connection that is gone. Beside it there may
// be clones of other repositories: those that Midwatch 0.1 left, and those that
// were moved aside. They may hold work that is nowhere else, so only the clone
// on record goes, and whatever else is there stays, even if it looks like one
// of the same repository.
func (e *Engine) dropClone(c store.Connection) error {
	dir := e.Home.Repo(c.ID, "")
	folder, err := os.Stat(dir)
	if os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	drop := []string{partialClone}
	if c.Path != "" {
		// Data that was copied from another folder names the clone there.
		path := filepath.Clean(c.Path)
		if in, err := os.Stat(filepath.Dir(path)); err == nil && os.SameFile(in, folder) {
			drop = append(drop, filepath.Base(path))
		}
	}
	for _, name := range drop {
		if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	left, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(left) == 0 {
		return os.Remove(dir)
	}
	if e.Log != nil {
		e.Log.Warn("kept what is not the clone of a removed project", "connection", c.ID, "path", dir, "entries", len(left))
	}
	return nil
}

// update fetches into a clone, and checks the trunk out unless something in
// the clone was changed.
func (e *Engine) update(ctx context.Context, c store.Connection, path string) error {
	if err := e.configureHelpers(ctx, path); err != nil {
		return err
	}
	if _, err := e.Git.run(ctx, path, "fetch", "-q", "--prune", "origin"); err != nil {
		return err
	}
	// Git can be configured not to tell of new files, which are work as well.
	status, err := e.Git.run(ctx, path, "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return err
	}
	if status != "" {
		if e.Log != nil {
			e.Log.Warn("left clone with local changes", "connection", c.ID, "path", path)
		}
		return nil
	}
	_, err = e.Git.run(ctx, path, "checkout", "-q", "--force", "--detach", "origin/"+c.Trunk)
	return err
}

// holdsClone tells whether a folder is a clone that something may be in. It
// looks at the files alone and does not ask git, whose failure says nothing
// about the folder. A clone that git cannot read is one, too.
func holdsClone(path string) (bool, error) {
	for _, p := range []string{path, filepath.Join(path, ".git")} {
		if _, err := os.Lstat(p); os.IsNotExist(err) {
			return false, nil
		} else if err != nil {
			return false, err
		}
	}
	off, err := brokenOff(path)
	return !off, err
}

// brokenOff tells whether a folder is certain to be the rest of a clone that
// broke off, or empty: whether it holds only what git lays down before the
// first object has arrived. Whoever commits anything leaves more than that. A
// clone that broke off later is no such rest, and the next fetch completes it.
func brokenOff(path string) (bool, error) {
	off := true
	err := filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(path, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		switch {
		case !d.Type().IsRegular():
		case rel == ".git/HEAD", rel == ".git/config", rel == ".git/config.lock", rel == ".git/description":
			return nil
		case strings.HasPrefix(rel, ".git/hooks/"), strings.HasPrefix(rel, ".git/info/"), strings.HasPrefix(rel, ".git/objects/pack/tmp_"):
			return nil
		}
		off = false
		return filepath.SkipAll
	})
	return off && err == nil, err
}

func moveLegacyClone(path string) (string, error) {
	for n := 0; ; n++ {
		suffix := ".legacy"
		if n > 0 {
			suffix += fmt.Sprintf("-%d", n)
		}
		to := path + suffix
		if _, err := os.Lstat(to); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return "", err
		}
		if err := os.Rename(path, to); err != nil {
			return "", err
		}
		return to, nil
	}
}

// configureHelpers has a clone ask Midwatch's credential helpers alone: the
// empty one before each switches off those configured elsewhere, such as the
// keychain. A new clone is made with the same two lines.
func (e *Engine) configureHelpers(ctx context.Context, path string) error {
	for prefix, helper := range e.Git.Helpers {
		key := "credential." + prefix + ".helper"
		// This fails when there is none yet, as in a clone made by 0.1.
		if now, err := e.Git.run(ctx, path, "config", "--local", "-z", "--get-all", key); err == nil && now == "\x00"+helper+"\x00" {
			continue
		}
		if _, err := e.Git.run(ctx, path, "config", "--local", "--replace-all", key, ""); err != nil {
			return err
		}
		if _, err := e.Git.run(ctx, path, "config", "--local", "--add", key, helper); err != nil {
			return err
		}
	}
	return nil
}

func sameRemote(a, b string) bool {
	return normalizeRemote(a) == normalizeRemote(b)
}

func normalizeRemote(s string) string {
	s = strings.TrimSpace(s)
	if u, err := url.Parse(s); err == nil && u.Host != "" {
		return strings.ToLower(u.Host + strings.TrimSuffix(strings.TrimRight(u.Path, "/"), ".git"))
	}
	if u, err := url.Parse(s); err == nil && u.Scheme == "file" {
		return filepath.Clean(strings.TrimSuffix(strings.TrimRight(u.Path, "/"), ".git"))
	}
	if at := strings.IndexByte(s, ':'); at > 0 && !strings.Contains(s[:at], "/") {
		host := s[:at]
		if user := strings.LastIndexByte(host, '@'); user >= 0 {
			host = host[user+1:]
		}
		return strings.ToLower(host + "/" + strings.TrimSuffix(strings.TrimRight(s[at+1:], "/"), ".git"))
	}
	return filepath.Clean(strings.TrimSuffix(strings.TrimRight(s, "/"), ".git"))
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}
