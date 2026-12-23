package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/saltbo/midwatch/internal/store"
)

func TestSyncMovesWrongLegacyCloneAndKeepsItsWork(t *testing.T) {
	w := newWorld(t)
	c, err := store.One[store.Connection](w.Store, "WHERE project_id = ?", w.project.ID)
	if err != nil {
		t.Fatal(err)
	}

	oldOrigin := filepath.Join(t.TempDir(), "old.git")
	seed := t.TempDir()
	git(t, filepath.Dir(oldOrigin), "init", "-q", "--bare", "-b", "main", oldOrigin)
	git(t, seed, "init", "-qb", "main")
	git(t, seed, "commit", "-q", "--allow-empty", "-m", "old")
	git(t, seed, "push", "-q", oldOrigin, "main")
	legacy := w.Home.Repo(c.ID, "r")
	if err := os.MkdirAll(filepath.Dir(legacy), 0o700); err != nil {
		t.Fatal(err)
	}
	git(t, filepath.Dir(legacy), "clone", "-q", oldOrigin, legacy)
	if err := os.WriteFile(filepath.Join(legacy, "unpublished.txt"), []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, legacy, "add", "unpublished.txt")
	git(t, legacy, "commit", "-q", "-m", "unpublished")
	oldHead := git(t, legacy, "rev-parse", "HEAD")

	w.Git.Helpers = map[string]string{"https://github.com": "!test-helper"}
	got, err := w.sync(t.Context(), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	expected := w.Home.Repo(c.ID, "r")
	if got.Path != expected {
		t.Fatalf("sync path = %q, want %q", got.Path, expected)
	}
	if got := git(t, expected, "remote", "get-url", "origin"); got != w.origin {
		t.Fatalf("new clone origin = %s, want %s", got, w.origin)
	}
	if got := git(t, expected, "config", "--local", "--get-all", "credential.https://github.com.helper"); got != "!test-helper" {
		t.Fatalf("credential helper = %q", got)
	}
	entries, err := os.ReadDir(filepath.Dir(legacy))
	if err != nil {
		t.Fatal(err)
	}
	var backup string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "r.legacy") {
			backup = filepath.Join(filepath.Dir(legacy), entry.Name())
		}
	}
	if backup == "" {
		t.Fatal("the wrong clone was not preserved")
	}
	if _, err := os.Stat(filepath.Join(backup, "unpublished.txt")); err != nil {
		t.Fatalf("legacy clone lost unpublished work: %v", err)
	}
	if got := git(t, backup, "rev-parse", "HEAD"); got != oldHead {
		t.Fatalf("legacy clone head = %s, want %s", got, oldHead)
	}

	// The second sync uses the recorded path and does not move or clone again.
	if _, err := w.sync(t.Context(), c.ID); err != nil {
		t.Fatal(err)
	}
	entries, err = os.ReadDir(filepath.Dir(legacy))
	if err != nil {
		t.Fatal(err)
	}
	var backups int
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "r.legacy") {
			backups++
		}
	}
	if backups != 1 {
		t.Fatalf("legacy backup count = %d, want 1", backups)
	}
}

func TestQuartersMovesLegacyCaptainFiles(t *testing.T) {
	w := newWorld(t)
	root := w.Home.Fleet(w.fleet.ID)
	for _, name := range []string{"AGENTS.md", "CLAUDE.md", "mw"} {
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte("old "+name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := store.Session{FleetID: w.fleet.ID, Kind: store.Office, Token: "token"}
	dir, err := w.quarters(w.fleet, s)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"AGENTS.md", "CLAUDE.md", "mw"} {
		if _, err := os.Stat(filepath.Join(root, name)); !os.IsNotExist(err) {
			t.Fatalf("legacy %s remains in fleet root", name)
		}
		if _, err := os.Stat(filepath.Join(root, "legacy-0.1", name)); err != nil {
			t.Fatalf("legacy %s was not preserved: %v", name, err)
		}
	}
	for _, name := range []string{"AGENTS.md", "CLAUDE.md", "mw"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("new captain file %s missing: %v", name, err)
		}
	}
	if _, err := os.Stat(w.Home.Fleet(w.fleet.ID, "toolbox")); err != nil {
		t.Fatalf("toolbox missing: %v", err)
	}
	if _, err := w.quarters(w.fleet, s); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(root, "legacy-0.1"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("legacy files after second quarters = %d, want 3", len(entries))
	}
}

func TestSyncKeepsRecordedCloneLocalChanges(t *testing.T) {
	w := newWorld(t)
	c, err := store.One[store.Connection](w.Store, "WHERE project_id = ?", w.project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.sync(t.Context(), c.ID); err != nil {
		t.Fatal(err)
	}
	c, err = store.Get[store.Connection](w.Store, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	git(t, c.Path, "switch", "-c", "local-work")
	if err := os.WriteFile(filepath.Join(c.Path, "keep.txt"), []byte("local"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := w.sync(t.Context(), c.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(c.Path, "keep.txt")); err != nil || string(got) != "local" {
		t.Fatalf("local change after sync = %q, %v", got, err)
	}
	if got := git(t, c.Path, "branch", "--list", "local-work"); !strings.Contains(got, "local-work") {
		t.Fatalf("local branch was lost: %q", got)
	}
}

func TestSyncRestartsIncompleteClone(t *testing.T) {
	w := newWorld(t)
	c, err := store.One[store.Connection](w.Store, "WHERE project_id = ?", w.project.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := w.Home.Repo(c.ID, "r")
	if err := os.MkdirAll(filepath.Join(path, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := w.sync(t.Context(), c.ID); err != nil {
		t.Fatal(err)
	}
	if got := git(t, path, "remote", "get-url", "origin"); got != w.origin {
		t.Fatalf("restarted clone origin = %s, want %s", got, w.origin)
	}
}
