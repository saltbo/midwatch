package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/saltbo/midwatch/internal/engine"
	"github.com/saltbo/midwatch/internal/runtime"
	"github.com/saltbo/midwatch/internal/store"
)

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
