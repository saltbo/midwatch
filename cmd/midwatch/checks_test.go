package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saltbo/midwatch/internal/engine"
	"github.com/saltbo/midwatch/internal/runtime"
	"github.com/saltbo/midwatch/internal/store"
)

func TestMergePath(t *testing.T) {
	sep := string(filepath.ListSeparator)
	got := mergePath(strings.Join([]string{"/new", "/shared"}, sep), strings.Join([]string{"/old", "/shared", "/new"}, sep))
	want := strings.Join([]string{"/new", "/shared", "/old"}, sep)
	if got != want {
		t.Fatalf("mergePath = %q, want %q", got, want)
	}
}

func TestUsePathRefreshesAndDoesNotDuplicate(t *testing.T) {
	bin := t.TempDir()
	shell := filepath.Join(bin, "shell")
	if err := os.WriteFile(shell, []byte("#!/bin/sh\nprintf '\\nmidwatch-path:/new/bin:/shared/bin\\n'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	t.Setenv("PATH", "/old/bin:/shared/bin")
	usePath(context.Background())
	usePath(context.Background())
	if got, want := os.Getenv("PATH"), "/new/bin:/shared/bin:/old/bin"; got != want {
		t.Fatalf("PATH = %q, want %q", got, want)
	}
}

// Whatever the shell does, usePath ends in time, takes the PATH if it was
// told, and otherwise leaves the one there is.
func TestUsePathWithTroubledShells(t *testing.T) {
	const tell = "printf '\\nmidwatch-path:/new/bin\\n'\n"
	const kept, found = "/old/bin:/usr/bin:/bin", "/new/bin:/old/bin:/usr/bin:/bin"
	for _, c := range []struct {
		name, script string
		limit        time.Duration // of the caller; 0 leaves usePath its own
		within       time.Duration
		want         string
	}{
		{"slow", "sleep 5\n" + tell, 0, 9 * time.Second, found},
		{"fails", "exit 1\n", 0, 3 * time.Second, kept},
		{"fails after telling", tell + "exit 1\n", 0, 3 * time.Second, found},
		{"leaves a process that holds the output", "sleep 20 &\n" + tell, 0, 4 * time.Second, found},
		{"never ends", "sleep 20\n" + tell, 500 * time.Millisecond, 4 * time.Second, kept},
		{"never ends after telling", tell + "sleep 20\n", 500 * time.Millisecond, 4 * time.Second, found},
		{"is cut off while telling", "printf '\\nmidwatch-path:/new/b'\nsleep 20\n", 500 * time.Millisecond, 4 * time.Second, kept},
	} {
		t.Run(c.name, func(t *testing.T) {
			shell := filepath.Join(t.TempDir(), "shell")
			if err := os.WriteFile(shell, []byte("#!/bin/sh\n"+c.script), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("SHELL", shell)
			t.Setenv("PATH", kept)
			ctx := t.Context()
			if c.limit > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, c.limit)
				defer cancel()
			}
			start := time.Now()
			usePath(ctx)
			if took := time.Since(start); took > c.within {
				t.Errorf("took %s, want at most %s", took, c.within)
			}
			if got := os.Getenv("PATH"); got != c.want {
				t.Errorf("PATH = %q, want %q", got, c.want)
			}
		})
	}
}

func TestUsePathWithoutShell(t *testing.T) {
	for _, sh := range []string{"", "/no/such/shell"} {
		t.Setenv("SHELL", sh)
		t.Setenv("PATH", "/old/bin")
		usePath(t.Context())
		if got := os.Getenv("PATH"); got != "/old/bin" {
			t.Errorf("SHELL %q: PATH = %q", sh, got)
		}
	}
}

// What the user can mend is told apart, with programs made up for it.
func TestChecks(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	program := func(name, script string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	e := &engine.Engine{Store: db, Runtimes: map[string]runtime.Runtime{"t3": &runtime.T3{Bin: "t3", Home: t.TempDir()}, "claude": &runtime.Claude{Bin: "claude"}}}
	want := func(github, githubSays, name, lack, says string) {
		t.Helper()
		got := checks(t.Context(), e, &githubToken{})
		if got[0].Lack != github || got[0].Error != githubSays || got[1].Name != name || got[1].Lack != lack || got[1].Error != says {
			t.Errorf("checks = %+v", got)
		}
	}
	want(runtime.NotInstalled, "the GitHub command line (gh) is not installed", "t3", runtime.NotInstalled, "t3 is not installed")
	program("gh", "exit 1")
	program("t3", "echo 1")
	want(runtime.NotSignedIn, "GitHub is not signed in: run `gh auth login`", "t3", runtime.NotRunning, "T3 Code is not running")
	program("gh", "echo token")
	program("claude", `echo '{"loggedIn": false}'; exit 1`)
	if err := db.SetSetting("runtime", "claude"); err != nil {
		t.Fatal(err)
	}
	want("", "", "claude", runtime.NotSignedIn, "Claude Code is not signed in: run `claude auth login`")
	program("claude", `echo '{"loggedIn": true}'`)
	want("", "", "claude", "", "")
}
