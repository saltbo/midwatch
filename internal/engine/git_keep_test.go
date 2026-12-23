package engine

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saltbo/midwatch/internal/store"
)

// work is a clone with what a crew leaves in one: a commit that was never
// pushed, on a branch that is checked out in a worktree, and a file in it that
// is not even committed.
type work struct {
	w           *world
	c           store.Connection
	clone, tree string
	head        string
}

// unpushed has sync make a clone and puts work in it.
func unpushed(t *testing.T, w *world) *work {
	t.Helper()
	c, err := store.One[store.Connection](w.Store, "WHERE project_id = ?", w.project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if c, err = w.sync(t.Context(), c.ID); err != nil {
		t.Fatal(err)
	}
	k := &work{w: w, c: c, clone: c.Path, tree: filepath.Join(t.TempDir(), "wt")}
	git(t, k.clone, "worktree", "add", "-q", "-b", "job", k.tree, "origin/main")
	k.goOn(t)
	return k
}

// goOn commits something that is not pushed, and leaves a draft.
func (k *work) goOn(t *testing.T) {
	t.Helper()
	git(t, k.tree, "rm", "-q", "--ignore-unmatch", "draft.txt")
	git(t, k.tree, "commit", "-q", "--allow-empty", "-m", "unpushed")
	k.head = git(t, k.tree, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(k.tree, "draft.txt"), []byte(k.head), 0o600); err != nil {
		t.Fatal(err)
	}
}

// forget has the core not know the clone, as after an upgrade from 0.1.
func (k *work) forget(t *testing.T) {
	t.Helper()
	k.record(t, "")
}

func (k *work) record(t *testing.T, path string) {
	t.Helper()
	k.c.Path = path
	if err := store.Update(k.w.Store, &k.c, "path"); err != nil {
		t.Fatal(err)
	}
}

// usable fails the test unless the work can be gone on with, and goes on.
func (k *work) usable(t *testing.T) {
	t.Helper()
	if got := git(t, k.clone, "rev-parse", "job"); got != k.head {
		t.Fatalf("the branch is at %s, want %s", got, k.head)
	}
	if got := git(t, k.tree, "status", "--porcelain"); got != "?? draft.txt" {
		t.Fatalf("status of the worktree = %q", got)
	}
	git(t, k.tree, "add", "draft.txt")
	git(t, k.tree, "commit", "-q", "-m", "more")
	git(t, k.tree, "push", "-q", "origin", "job")
	if got := git(t, k.w.origin, "rev-parse", "job~1"); got != k.head {
		t.Fatalf("pushed %s, want %s", got, k.head)
	}
	k.goOn(t)
}

// files is every file under dir with what is in it.
func files(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			out[p] = "folder"
			return err
		}
		b, err := os.ReadFile(p)
		out[p] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func same(t *testing.T, before, after map[string]string) {
	t.Helper()
	for p, text := range before {
		if now, ok := after[p]; !ok {
			t.Errorf("%s is gone", p)
		} else if now != text {
			t.Errorf("%s changed", p)
		}
	}
	for p := range after {
		if _, ok := before[p]; !ok {
			t.Errorf("%s is new", p)
		}
	}
	if t.Failed() {
		t.FailNow()
	}
}

// brokenGit puts a git first in PATH that fails as on a Mac without its
// command line tools, and returns what takes it away again.
func brokenGit(t *testing.T) (repair func()) {
	t.Helper()
	bin, path := t.TempDir(), os.Getenv("PATH")
	script := "#!/bin/sh\necho 'xcrun: error: invalid active developer path (/Library/Developer/CommandLineTools)' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+path)
	return func() { t.Setenv("PATH", path) }
}

// Whatever keeps git from working for a while, a clone and the work in it are
// as they were, whether the core has the clone on record or finds it there.
func TestSyncChangesNothingWhenGitFails(t *testing.T) {
	put := func(name string) func(*testing.T, *work) func() {
		return func(t *testing.T, k *work) func() {
			file := filepath.Join(k.clone, ".git", name)
			old, err := os.ReadFile(file)
			if err := os.WriteFile(file, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			return func() {
				if err != nil {
					_ = os.Remove(file)
				} else if err := os.WriteFile(file, old, 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	w := newWorld(t)
	k := unpushed(t, w)
	for name, breaks := range map[string]func(*testing.T, *work) (repair func()){
		"git does not run": func(t *testing.T, _ *work) func() { return brokenGit(t) },
		"git is not there": func(t *testing.T, _ *work) func() {
			path := os.Getenv("PATH")
			t.Setenv("PATH", t.TempDir())
			return func() { t.Setenv("PATH", path) }
		},
		"HEAD is locked":   put("HEAD.lock"),
		"HEAD is empty":    put("HEAD"),
		"config is locked": put("config.lock"),
		"config is broken": func(t *testing.T, k *work) func() {
			file := filepath.Join(k.clone, ".git", "config")
			old, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte("[core\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			return func() { _ = os.WriteFile(file, old, 0o600) }
		},
		"the origin is away": func(t *testing.T, k *work) func() {
			if err := os.Rename(k.w.origin, k.w.origin+".away"); err != nil {
				t.Fatal(err)
			}
			return func() { _ = os.Rename(k.w.origin+".away", k.w.origin) }
		},
		"the folder cannot be read": func(t *testing.T, k *work) func() {
			if os.Getuid() == 0 {
				t.Skip("root reads everything")
			}
			dir := filepath.Join(k.clone, ".git")
			if err := os.Chmod(dir, 0); err != nil {
				t.Fatal(err)
			}
			return func() { _ = os.Chmod(dir, 0o700) }
		},
	} {
		for _, recorded := range []bool{true, false} {
			title := name + ", on record"
			if !recorded {
				title = name + ", not on record"
			}
			t.Run(title, func(t *testing.T) {
				k.record(t, k.clone)
				if !recorded {
					k.forget(t)
				}
				// A helper that is still to be set needs the config's lock.
				w.Git.Helpers = map[string]string{"https://github.com": "!test-helper"}
				if err := w.configureHelpers(t.Context(), k.clone); err != nil {
					t.Fatal(err)
				}
				if strings.HasPrefix(name, "config") {
					git(t, k.clone, "config", "--local", "--unset-all", "credential.https://github.com.helper")
				}
				// Whatever fetch notes for itself is no change.
				seen := func() map[string]string {
					all := files(t, w.Home.Repo(k.c.ID, ""))
					delete(all, filepath.Join(k.clone, ".git", "FETCH_HEAD"))
					delete(all, filepath.Join(k.clone, ".git", "HEAD.lock"))
					return all
				}
				before := seen()
				repair := breaks(t, k)
				defer func() { repair() }()
				if _, err := w.sync(t.Context(), k.c.ID); err == nil {
					t.Fatal("sync did not fail")
				}
				repair()
				repair = func() {}
				same(t, before, seen())

				got, err := w.sync(t.Context(), k.c.ID)
				if err != nil {
					t.Fatal(err)
				}
				if got.Path != k.clone {
					t.Fatalf("path = %s, want %s", got.Path, k.clone)
				}
				k.usable(t)
			})
		}
	}
}

// The same through a job that is begun, as the core does it.
func TestJobWaitsWhileGitDoesNotRun(t *testing.T) {
	w := newWorld(t)
	w.quiet()
	k := unpushed(t, w)
	before := files(t, w.Home.Repo(k.c.ID, ""))
	w.agents.scripts[store.Crew] = func(c *conv, _ string) string { w.must(c, "", "done", "it works"); return "" }
	repair := brokenGit(t)
	j := w.add("something")
	w.tick()
	if got := w.job(j.ID).Status; got != store.JobQueued {
		t.Fatalf("the job is %s", got)
	}
	same(t, before, files(t, w.Home.Repo(k.c.ID, "")))
	repair()
	w.until("the job is done", w.is(j.ID, store.JobDone))
	k.usable(t)
}

func TestSyncChangesNothingWhenTheCoreStops(t *testing.T) {
	w := newWorld(t)
	k := unpushed(t, w)
	for name, recorded := range map[string]bool{"on record": true, "not on record": false} {
		t.Run(name, func(t *testing.T) {
			k.record(t, k.clone)
			if !recorded {
				k.forget(t)
			}
			before := files(t, w.Home.Repo(k.c.ID, ""))
			ctx, stop := context.WithCancel(t.Context())
			stop()
			if _, err := w.sync(ctx, k.c.ID); err == nil {
				t.Fatal("sync did not fail")
			}
			same(t, before, files(t, w.Home.Repo(k.c.ID, "")))
			if _, err := w.sync(t.Context(), k.c.ID); err != nil {
				t.Fatal(err)
			}
			k.usable(t)
		})
	}
}

// What stands in the way of a new clone stays until that clone is there.
func TestSyncReplacesOnlyWithACloneInHand(t *testing.T) {
	for name, make := range map[string]func(t *testing.T, path string){
		"broken off": func(t *testing.T, path string) { git(t, filepath.Dir(path), "init", "-q", path) },
		"another repository": func(t *testing.T, path string) {
			git(t, filepath.Dir(path), "init", "-q", path)
			git(t, path, "remote", "add", "origin", "https://example.com/other/r.git")
			git(t, path, "commit", "-q", "--allow-empty", "-m", "unpushed")
		},
		"no repository": func(t *testing.T, path string) {
			if err := os.MkdirAll(path, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(path, "note.txt"), []byte("mine"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			c, err := store.One[store.Connection](w.Store, "WHERE project_id = ?", w.project.ID)
			if err != nil {
				t.Fatal(err)
			}
			path := w.Home.Repo(c.ID, "r")
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			make(t, path)
			before := files(t, filepath.Dir(path))

			repair := brokenGit(t)
			if _, err := w.sync(t.Context(), c.ID); err == nil {
				t.Fatal("sync did not fail")
			}
			repair()
			same(t, before, files(t, filepath.Dir(path)))

			if err := os.Rename(w.origin, w.origin+".away"); err != nil {
				t.Fatal(err)
			}
			if _, err := w.sync(t.Context(), c.ID); err == nil {
				t.Fatal("sync did not fail")
			}
			same(t, before, files(t, filepath.Dir(path)))
			if err := os.Rename(w.origin+".away", w.origin); err != nil {
				t.Fatal(err)
			}

			if _, err := w.sync(t.Context(), c.ID); err != nil {
				t.Fatal(err)
			}
			if got := git(t, path, "remote", "get-url", "origin"); got != w.origin {
				t.Fatalf("origin = %s, want %s", got, w.origin)
			}
			aside := path + ".legacy"
			if name == "broken off" {
				if _, err := os.Lstat(aside); !os.IsNotExist(err) {
					t.Fatalf("a broken off clone was kept: %v", err)
				}
				return
			}
			after := files(t, aside)
			for p, text := range before {
				if rel, err := filepath.Rel(path, p); err != nil {
					t.Fatal(err)
				} else if !strings.HasPrefix(rel, "..") && after[filepath.Join(aside, rel)] != text {
					t.Errorf("%s was not kept", rel)
				}
			}
		})
	}
}

func TestBrokenOff(t *testing.T) {
	for name, test := range map[string]struct {
		make func(t *testing.T, dir string)
		want bool
	}{
		"nothing but .git": {func(t *testing.T, dir string) {}, true},
		"a pack on its way": {func(t *testing.T, dir string) {
			write(t, dir, ".git/objects/pack/tmp_pack_x1")
			write(t, dir, ".git/objects/pack/tmp_idx_x1")
			write(t, dir, ".git/config.lock")
		}, true},
		"a whole pack":            {func(t *testing.T, dir string) { write(t, dir, ".git/objects/pack/pack-1.pack") }, false},
		"an object":               {func(t *testing.T, dir string) { write(t, dir, ".git/objects/ab/cdef") }, false},
		"a branch":                {func(t *testing.T, dir string) { write(t, dir, ".git/refs/heads/main") }, false},
		"packed branches":         {func(t *testing.T, dir string) { write(t, dir, ".git/packed-refs") }, false},
		"a worktree":              {func(t *testing.T, dir string) { write(t, dir, ".git/worktrees/wt/HEAD") }, false},
		"an index":                {func(t *testing.T, dir string) { write(t, dir, ".git/index") }, false},
		"a file beside":           {func(t *testing.T, dir string) { write(t, dir, "note.txt") }, false},
		"a file named like one":   {func(t *testing.T, dir string) { write(t, dir, "HEAD") }, false},
		"a repository beside":     {func(t *testing.T, dir string) { write(t, dir, "sub/.git/HEAD") }, false},
		"a link to somewhere":     {func(t *testing.T, dir string) { _ = os.Symlink(t.TempDir(), filepath.Join(dir, "x")) }, false},
		"objects that are a link": {func(t *testing.T, dir string) { _ = os.Symlink(t.TempDir(), filepath.Join(dir, ".git/objects/pack")) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for _, f := range []string{"HEAD", "config", "description", "hooks/pre-commit.sample", "info/exclude"} {
				write(t, dir, ".git/"+f)
			}
			for _, d := range []string{"objects/info", "refs/heads"} {
				if err := os.MkdirAll(filepath.Join(dir, ".git", d), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			test.make(t, dir)
			if got, err := brokenOff(dir); err != nil || got != test.want {
				t.Fatalf("brokenOff = %v, %v, want %v", got, err, test.want)
			}
		})
	}
}

// A clone that broke off once its objects were there is completed in place.
func TestSyncCompletesACloneThatBrokeOffLate(t *testing.T) {
	w := newWorld(t)
	c, err := store.One[store.Connection](w.Store, "WHERE project_id = ?", w.project.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := w.Home.Repo(c.ID, "r")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	git(t, "", "clone", "-q", "--no-checkout", w.origin, path)
	for _, name := range []string{"packed-refs", "refs/remotes", "refs/heads/main", "logs"} {
		if err := os.RemoveAll(filepath.Join(path, ".git", name)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.sync(t.Context(), c.ID); err != nil {
		t.Fatal(err)
	}
	if got, want := git(t, path, "rev-parse", "HEAD"), git(t, w.origin, "rev-parse", "main"); got != want {
		t.Fatalf("HEAD = %s, want %s", got, want)
	}
}

// A core that stops while git works leaves no lock behind, which would keep
// every later job from beginning.
func TestSyncLeavesNoLockWhenCutOff(t *testing.T) {
	w := newWorld(t)
	k := unpushed(t, w)
	git(t, k.tree, "rm", "-q", "--ignore-unmatch", "draft.txt")
	write(t, k.tree, "a.txt")
	if err := os.WriteFile(filepath.Join(k.tree, ".gitattributes"), []byte("*.txt filter=slow\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, k.tree, "add", ".")
	git(t, k.tree, "commit", "-q", "-m", "files")
	git(t, k.tree, "push", "-q", "origin", "job:main")
	k.goOn(t)
	busy := filepath.Join(t.TempDir(), "busy")
	git(t, k.clone, "config", "filter.slow.smudge", "touch '"+busy+"'; sleep 2; cat")

	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(busy); err == nil {
				stop()
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	if _, err := w.sync(ctx, k.c.ID); err == nil {
		t.Fatal("sync did not fail")
	}
	if _, err := os.Stat(filepath.Join(k.clone, ".git", "index.lock")); !os.IsNotExist(err) {
		t.Fatalf("a lock was left: %v", err)
	}
	git(t, k.clone, "config", "--unset", "filter.slow.smudge")
	if _, err := w.sync(t.Context(), k.c.ID); err != nil {
		t.Fatal(err)
	}
	k.usable(t)
}

func TestSyncKeepsNewFilesThatGitIsToldToHide(t *testing.T) {
	w := newWorld(t)
	k := unpushed(t, w)
	git(t, k.clone, "config", "status.showUntrackedFiles", "no")
	if err := os.WriteFile(filepath.Join(k.clone, "note.txt"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	write(t, k.tree, "note.txt")
	git(t, k.tree, "add", "note.txt")
	git(t, k.tree, "commit", "-q", "-m", "note")
	git(t, k.tree, "push", "-q", "origin", "job:main")
	if _, err := w.sync(t.Context(), k.c.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(k.clone, "note.txt")); err != nil || string(got) != "mine" {
		t.Fatalf("note.txt = %q, %v", got, err)
	}
}

func write(t *testing.T, dir, name string) {
	t.Helper()
	file := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(name), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A clone of 0.1 asks the same helpers as a new one: first none, which
// switches off those configured elsewhere, and then Midwatch's.
func TestSyncGivesOldClonesTheHelpersOfNewOnes(t *testing.T) {
	const key = "credential.https://github.com.helper"
	w := newWorld(t)
	k := unpushed(t, w)
	w.Git.Helpers = map[string]string{"https://github.com": "!test-helper"}
	if err := w.configureHelpers(t.Context(), k.clone); err != nil {
		t.Fatal(err)
	}
	for name, before := range map[string][]string{
		"none":              nil,
		"only ours":         {"!test-helper"},
		"another":           {"!old"},
		"several":           {"", "!old", "!test-helper"},
		"the wrong way":     {"!test-helper", ""},
		"already as wanted": {"", "!test-helper"},
	} {
		t.Run(name, func(t *testing.T) {
			k.forget(t)
			git(t, k.clone, "config", "--local", "--unset-all", key)
			for _, v := range before {
				git(t, k.clone, "config", "--local", "--add", key, v)
			}
			for range 2 {
				if _, err := w.sync(t.Context(), k.c.ID); err != nil {
					t.Fatal(err)
				}
				if got := git(t, k.clone, "config", "--local", "-z", "--get-all", key); got != "\x00!test-helper\x00" {
					t.Fatalf("helpers = %q", got)
				}
			}
			k.usable(t)
		})
	}
}

// A repository that was renamed keeps the clone on record.
func TestSyncKeepsTheCloneOfARenamedRepository(t *testing.T) {
	w := newWorld(t)
	k := unpushed(t, w)
	renamed := filepath.Join(filepath.Dir(w.origin), "renamed.git")
	if err := os.Symlink(w.origin, renamed); err != nil {
		t.Fatal(err)
	}
	k.c.Clone = renamed
	if err := store.Update(w.Store, &k.c, "clone"); err != nil {
		t.Fatal(err)
	}
	got, err := w.sync(t.Context(), k.c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Path != k.clone {
		t.Fatalf("path = %s, want %s", got.Path, k.clone)
	}
	k.usable(t)
}
