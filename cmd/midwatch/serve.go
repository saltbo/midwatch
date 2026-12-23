package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/saltbo/midwatch/internal/api"
	"github.com/saltbo/midwatch/internal/engine"
	"github.com/saltbo/midwatch/internal/home"
	"github.com/saltbo/midwatch/internal/launch"
	"github.com/saltbo/midwatch/internal/plugin"
	"github.com/saltbo/midwatch/internal/quota"
	"github.com/saltbo/midwatch/internal/runtime"
	"github.com/saltbo/midwatch/internal/store"
	"github.com/saltbo/midwatch/plugins"
)

func serve(ctx context.Context, dir home.Dir) (err error) {
	programVersion := currentVersion()
	if err := dir.Make(); err != nil {
		return err
	}
	record, asked := launch.Begin(dir.Launch()), ctx
	defer func() {
		if p := recover(); p != nil {
			record.Fail(launch.Failure{Error: fmt.Sprint("panic: ", p)})
			panic(p)
		}
		if err == nil || asked.Err() != nil {
			record.Stop()
		} else {
			record.Fail(launch.Explain(string(dir), err))
		}
	}()
	bounded := newBoundedLog(os.Stderr, dir.Log(), maxLogSize)
	_ = bounded.Trim()
	logCtx, stopLog := context.WithCancel(ctx)
	doneLog := make(chan struct{})
	go func() {
		defer close(doneLog)
		bounded.Run(logCtx)
	}()
	defer func() {
		stopLog()
		<-doneLog
	}()
	// The database comes before the user's shell, which can take seconds: a core
	// that cannot start for its sake says so at once, each time it is tried.
	db, err := store.Open(dir.DB())
	if err != nil {
		return err
	}
	defer db.Close()
	usePath(ctx)
	self, err := os.Executable()
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(bounded, nil))

	gh := &githubToken{}
	kinds, err := loadPlugins(func(ctx context.Context, name string) (string, error) {
		if name != "github" {
			return "", fmt.Errorf("there is no credential %q", name)
		}
		t, err := gh.get(ctx)
		return "Bearer " + t, err
	})
	if err != nil {
		return err
	}
	e := &engine.Engine{
		Store: db, Home: dir, Plugins: kinds, Self: self, Log: log,
		Runtimes: map[string]runtime.Runtime{
			"t3":     &runtime.T3{Bin: "t3", Home: os.Getenv("MIDWATCH_T3_HOME")},
			"claude": &runtime.Claude{Bin: "claude", Dir: dir.Claude()},
		},
		Git: engine.Git{Helpers: map[string]string{"https://github.com": "!gh auth git-credential"}},
		Ask: runtime.Ask,
		ReadQuota: func(ctx context.Context, p string) (store.Account, error) {
			if _, err := exec.LookPath(p); err != nil {
				return store.Account{}, fmt.Errorf("%s is not installed", p)
			}
			return quota.Read(ctx, p, p)
		},
		UseCard: func(ctx context.Context, p, key string) error { return quota.UseCard(ctx, p, p, key) },
	}
	if err := e.Declare(); err != nil {
		return err
	}
	srv := &api.Server{Engine: e, Home: dir, Version: programVersion,
		Checks:  func(ctx context.Context) []api.Check { return checks(ctx, e, gh) },
		Refresh: usePath,
		Providers: func() (have []string) {
			for _, p := range engine.Providers {
				if _, err := exec.LookPath(p); err == nil {
					have = append(have, p)
				}
			}
			return have
		},
	}

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go func() { cancel(srv.Listen(ctx)) }()
	// The socket says whether another core runs, so nothing starts before it.
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-time.After(200 * time.Millisecond):
	}
	if err := e.Recover(); err != nil {
		return err
	}
	record.Up()
	log.Info("on watch", "version", programVersion, "home", string(dir))
	if err := e.Run(ctx); err != nil {
		return err
	}
	if err := context.Cause(ctx); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

// loadPlugins loads the plugins Midwatch comes with.
func loadPlugins(creds plugin.Credentials) (map[string]*plugin.Plugin, error) {
	dirs, err := fs.ReadDir(plugins.FS, ".")
	if err != nil {
		return nil, err
	}
	out := map[string]*plugin.Plugin{}
	for _, d := range dirs {
		files, err := fs.Sub(plugins.FS, d.Name())
		if err != nil {
			return nil, err
		}
		p, err := plugin.Load(files, creds)
		if err != nil {
			return nil, err
		}
		out[p.Name] = p
	}
	return out, nil
}

func checks(ctx context.Context, e *engine.Engine, gh *githubToken) []api.Check {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	say := func(name string, err error) api.Check {
		c := api.Check{Name: name}
		if err != nil {
			c.Error = err.Error()
			var l *runtime.Lack
			if errors.As(err, &l) {
				c.Lack = l.What
			}
		}
		return c
	}
	_, ghErr := gh.get(ctx)
	r, err := e.Runtime()
	if err != nil {
		return []api.Check{say("github", ghErr), say("runtime", err)}
	}
	return []api.Check{say("github", ghErr), say(r.Name(), r.Check(ctx))}
}

// githubToken is the token of the user's gh, read again now and then because
// it can be replaced.
type githubToken struct {
	mu   sync.Mutex
	val  string
	read time.Time
}

func (g *githubToken) get(ctx context.Context) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.val != "" && time.Since(g.read) < 10*time.Minute {
		return g.val, nil
	}
	if _, err := exec.LookPath("gh"); err != nil {
		return "", &runtime.Lack{What: runtime.NotInstalled, Text: "the GitHub command line (gh) is not installed"}
	}
	out, err := exec.CommandContext(ctx, "gh", "auth", "token", "--hostname", "github.com").Output()
	if err != nil {
		return "", &runtime.Lack{What: runtime.NotSignedIn, Text: "GitHub is not signed in: run `gh auth login`"}
	}
	g.val, g.read = strings.TrimSpace(string(out)), time.Now()
	return g.val, nil
}

// A shell with a heavy configuration takes seconds to start, and a core that
// does not wait for it finds none of the user's programs.
const (
	shellLimit = 10 * time.Second
	// shellOutputLimit is for what a shell that has ended left behind, which
	// may hold its output open for good.
	shellOutputLimit = time.Second
)

// usePath takes the PATH of the user's shell: a service, or an app opened
// from the Dock, starts with one that has none of the user's programs. A shell
// that does not tell its PATH in time leaves the one there is.
func usePath(ctx context.Context) {
	sh := os.Getenv("SHELL")
	if sh == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, shellLimit)
	defer cancel()
	const mark = "midwatch-path:"
	cmd := exec.CommandContext(ctx, sh, "-lic", "printf '\\n"+mark+"%s\\n' \"$PATH\"")
	cmd.WaitDelay = shellOutputLimit
	// What the shell said counts, also when it did not end well after it.
	out, _ := cmd.Output()
	for _, l := range strings.SplitAfter(string(out), "\n") {
		l, whole := strings.CutSuffix(l, "\n")
		if p, ok := strings.CutPrefix(l, mark); ok && whole && p != "" {
			_ = os.Setenv("PATH", mergePath(p, os.Getenv("PATH")))
			return
		}
	}
}

func mergePath(fromShell, current string) string {
	seen := make(map[string]struct{})
	paths := make([]string, 0)
	for _, list := range []string{fromShell, current} {
		for _, p := range strings.Split(list, string(filepath.ListSeparator)) {
			if p == "" {
				continue
			}
			if _, ok := seen[p]; ok {
				continue
			}
			seen[p] = struct{}{}
			paths = append(paths, p)
		}
	}
	return strings.Join(paths, string(filepath.ListSeparator))
}
