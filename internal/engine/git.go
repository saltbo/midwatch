package engine

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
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

// sync clones a connection's files, or brings a clean clone up to date. A
// clone with local changes is left alone so the owner's work cannot be lost.
func (e *Engine) sync(ctx context.Context, id int64) (c store.Connection, err error) {
	err = e.hold(ctx, fmt.Sprintf("clone/%d", id), func() error {
		if c, err = store.Get[store.Connection](e.Store, id); err != nil || c.Clone == "" {
			return err
		}
		expected := e.Home.Repo(c.ID, strings.TrimSuffix(filepath.Base(c.Clone), ".git"))
		path := expected
		// A recorded path is authoritative when it still contains a clone. This
		// keeps a clone usable after its repository was renamed on the forge.
		recorded := c.Path != "" && e.isGitClone(ctx, c.Path)
		if recorded {
			path = c.Path
		}
		if e.isGitClone(ctx, path) && !recorded {
			origin, originErr := e.Git.run(ctx, path, "remote", "get-url", "origin")
			if originErr != nil || !sameRemote(origin, c.Clone) {
				moved, moveErr := moveLegacyClone(path)
				if moveErr != nil {
					return fmt.Errorf("the old clone at %s is the wrong repository and could not be moved: %w", path, moveErr)
				}
				if e.Log != nil {
					e.Log.Warn("moved legacy clone", "connection", c.ID, "from", path, "to", moved, "clone", c.Clone)
				}
				path = expected
			}
		}
		if !e.isGitClone(ctx, path) {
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
			partial := path + ".partial"
			if err := os.RemoveAll(partial); err != nil {
				return err
			}
			if _, err := e.Git.run(ctx, "", append(args, c.Clone, partial)...); err != nil {
				_ = os.RemoveAll(partial)
				return err
			}
			if err := os.Rename(partial, path); err != nil {
				_ = os.RemoveAll(partial)
				return err
			}
		}
		if err := e.configureHelpers(ctx, path); err != nil {
			return err
		}
		if _, err := e.Git.run(ctx, path, "fetch", "-q", "--prune", "origin"); err != nil {
			return err
		}
		if status, statusErr := e.Git.run(ctx, path, "status", "--porcelain"); statusErr != nil {
			return statusErr
		} else if status == "" {
			if _, err := e.Git.run(ctx, path, "checkout", "-q", "--force", "--detach", "origin/"+c.Trunk); err != nil {
				return err
			}
		} else if e.Log != nil {
			e.Log.Warn("left clone with local changes", "connection", c.ID, "path", path)
		}
		c.Path = path
		return store.Update(e.Store, &c, "path")
	})
	return c, err
}

func (e *Engine) isGitClone(ctx context.Context, path string) bool {
	if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
		return false
	}
	_, err := e.Git.run(ctx, path, "rev-parse", "--verify", "HEAD")
	return err == nil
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

func (e *Engine) configureHelpers(ctx context.Context, path string) error {
	for prefix, helper := range e.Git.Helpers {
		key := "credential." + prefix + ".helper"
		if current, err := e.Git.run(ctx, path, "config", "--local", "--get-all", key); err == nil && current == helper {
			continue
		}
		// The key may not exist in a clone made by 0.1. An unset failure is
		// therefore expected, while adding the current helper must succeed.
		_, _ = e.Git.run(ctx, path, "config", "--local", "--unset-all", key)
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
