package engine

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %.600s", args[0], err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// sync clones a connection's files, or brings the clone up to date. Its
// working tree is the trunk's latest commit, for the captain to read.
func (e *Engine) sync(ctx context.Context, id int64) (c store.Connection, err error) {
	err = e.hold(ctx, fmt.Sprintf("clone/%d", id), func() error {
		if c, err = store.Get[store.Connection](e.Store, id); err != nil || c.Clone == "" {
			return err
		}
		path := e.Home.Repo(c.ID, strings.TrimSuffix(filepath.Base(c.Clone), ".git"))
		if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
			// A clone that broke off is started over: nothing in it is anyone's.
			if err := os.RemoveAll(path); err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return err
			}
			args := []string{"clone", "-q"}
			for url, h := range e.Git.Helpers {
				args = append(args, "-c", "credential."+url+".helper=", "-c", "credential."+url+".helper="+h)
			}
			if _, err := e.Git.run(ctx, "", append(args, c.Clone, path)...); err != nil {
				return err
			}
		}
		if _, err := e.Git.run(ctx, path, "fetch", "-q", "--prune", "origin"); err != nil {
			return err
		}
		if _, err := e.Git.run(ctx, path, "checkout", "-q", "--force", "--detach", "origin/"+c.Trunk); err != nil {
			return err
		}
		c.Path = path
		return store.Update(e.Store, &c, "path")
	})
	return c, err
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}
