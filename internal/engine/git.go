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

// Git runs git with the user's token, for Midwatch's own clones.
type Git struct {
	// Token returns the token for the host the clones come from.
	Token func(ctx context.Context) (string, error)
	// Base is where clones come from, "https://github.com/".
	Base string
}

func (g Git) run(ctx context.Context, dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	full := []string{"-c", "credential.helper=", "-c", `credential.helper=!f() { echo username=x-access-token; echo "password=$MIDWATCH_GIT_TOKEN"; }; f`}
	cmd := exec.CommandContext(ctx, "git", append(full, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if args[0] == "clone" || args[0] == "fetch" || args[0] == "push" {
		tok, err := g.Token(ctx)
		if err != nil {
			return "", err
		}
		cmd.Env = append(cmd.Env, "MIDWATCH_GIT_TOKEN="+tok)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %.600s", args[0], err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// sync clones the repository, or brings its clone up to date. Its working
// tree is the trunk's latest commit, for sessions that only read.
func (e *Engine) sync(ctx context.Context, r *store.Repo) error {
	return e.hold(ctx, fmt.Sprintf("clone/%d", r.ID), func() error { return e.syncNow(ctx, r) })
}

func (e *Engine) syncNow(ctx context.Context, r *store.Repo) error {
	if r.Path == "" {
		path := e.Home.Repo(r.ID, filepath.Base(r.Slug))
		if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return err
			}
			if _, err := e.Git.run(ctx, "", "clone", "-q", e.Git.Base+r.Slug+".git", path); err != nil {
				return err
			}
		}
		r.Path = path
		return store.Update(e.Store, r, "path")
	}
	if _, err := e.Git.run(ctx, r.Path, "fetch", "-q", "--prune", "origin"); err != nil {
		return err
	}
	_, err := e.Git.run(ctx, r.Path, "checkout", "-q", "--force", "--detach", "origin/"+r.Trunk)
	return err
}

// delivered checks what a work session left behind: its commits, and nothing
// uncommitted. It returns the head, or why the work cannot be taken.
func (e *Engine) delivered(ctx context.Context, dir, trunk string) (head, problem string, err error) {
	dirty, err := e.Git.run(ctx, dir, "status", "--porcelain")
	if err != nil {
		return "", "", err
	}
	if dirty != "" {
		return "", "these files are not committed:\n" + clip(dirty, 1500), nil
	}
	n, err := e.Git.run(ctx, dir, "rev-list", "--count", "origin/"+trunk+"..HEAD")
	if err != nil {
		return "", "", err
	}
	if n == "0" {
		return "", "the branch has no commits of its own", nil
	}
	head, err = e.Git.run(ctx, dir, "rev-parse", "HEAD")
	return head, "", err
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}
