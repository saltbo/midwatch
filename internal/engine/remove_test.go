package engine

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/saltbo/midwatch/internal/store"
)

// oldClone puts a clone of another repository at path, as Midwatch 0.1 left
// them, with a commit that was never pushed. It returns that commit and the
// repository.
func oldClone(t *testing.T, path string) (head, origin string) {
	t.Helper()
	origin = filepath.Join(t.TempDir(), filepath.Base(path)+".git")
	seed := t.TempDir()
	git(t, seed, "init", "-q", "--bare", "-b", "main", origin)
	git(t, seed, "init", "-qb", "main")
	git(t, seed, "commit", "-q", "--allow-empty", "-m", "old")
	git(t, seed, "push", "-q", origin, "main")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	git(t, "", "clone", "-q", origin, path)
	write(t, path, "unpushed.txt")
	git(t, path, "add", ".")
	git(t, path, "commit", "-q", "-m", "unpushed")
	return git(t, path, "rev-parse", "HEAD"), origin
}

func (w *world) connected(project int64) store.Connection {
	w.t.Helper()
	c, err := store.One[store.Connection](w.Store, "WHERE project_id = ?", project)
	if err != nil {
		w.t.Fatal(err)
	}
	return c
}

func (w *world) remove(project int64) {
	w.t.Helper()
	if err := w.RemoveProject(w.t.Context(), project); err != nil {
		w.t.Fatal(err)
	}
}

func gone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("%s is still there: %v", path, err)
	}
}

// A project takes its own clone with it, and no other that is in the folder.
func TestRemoveProjectKeepsOldClones(t *testing.T) {
	w := newWorld(t)
	c := w.connected(w.project.ID)
	own := w.Home.Repo(c.ID, "r")
	dir := filepath.Dir(own)
	// The second one that is in the way becomes .legacy-1.
	heads := map[string]string{}
	heads["r.legacy"], _ = oldClone(t, own)
	if err := os.Rename(own, own+".legacy"); err != nil {
		t.Fatal(err)
	}
	heads["r.legacy-1"], _ = oldClone(t, own)
	heads["other"], _ = oldClone(t, filepath.Join(dir, "other"))
	if _, err := w.sync(t.Context(), c.ID); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "~partial/.git/HEAD")
	before := map[string]map[string]string{}
	for name := range heads {
		before[name] = files(t, filepath.Join(dir, name))
	}

	w.remove(w.project.ID)
	gone(t, own)
	gone(t, filepath.Join(dir, "~partial"))
	for name, head := range heads {
		path := filepath.Join(dir, name)
		same(t, before[name], files(t, path))
		if got := git(t, path, "log", "-1", "--format=%H %s"); got != head+" unpushed" {
			t.Errorf("%s is at %q, want %s", name, got, head)
		}
	}
}

func TestRemoveProjectLeavesNothingOfItsOwn(t *testing.T) {
	for name, prepare := range map[string]func(t *testing.T, w *world, c store.Connection){
		"a clone": func(t *testing.T, w *world, c store.Connection) {
			if _, err := w.sync(t.Context(), c.ID); err != nil {
				t.Fatal(err)
			}
		},
		"a clone and the rest of another": func(t *testing.T, w *world, c store.Connection) {
			if _, err := w.sync(t.Context(), c.ID); err != nil {
				t.Fatal(err)
			}
			write(t, w.Home.Repo(c.ID, "~partial"), ".git/HEAD")
		},
		"only the rest of a clone": func(t *testing.T, w *world, c store.Connection) {
			write(t, w.Home.Repo(c.ID, "~partial"), ".git/HEAD")
		},
		// The clone was made, and what comes after it failed.
		"a clone that was never brought up to date": func(t *testing.T, w *world, c store.Connection) {
			c.Trunk = "no-such-branch"
			if err := store.Update(w.Store, &c, "trunk"); err != nil {
				t.Fatal(err)
			}
			if _, err := w.sync(t.Context(), c.ID); err == nil {
				t.Fatal("sync did not fail")
			}
			if _, err := os.Stat(w.Home.Repo(c.ID, "r")); err != nil {
				t.Fatal(err)
			}
		},
		"nothing": func(*testing.T, *world, store.Connection) {},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			c := w.connected(w.project.ID)
			prepare(t, w, c)
			w.remove(w.project.ID)
			gone(t, w.Home.Repo(c.ID, ""))
		})
	}
}

// Before the first job nobody looked at what is in the folder, so that even a
// clone of the same repository may be one that 0.1 left, with work in it.
func TestRemoveProjectKeepsWhatItNeverUsed(t *testing.T) {
	w := newWorld(t)
	k := unpushed(t, w)
	k.forget(t)
	before := files(t, k.clone)
	w.remove(w.project.ID)
	same(t, before, files(t, k.clone))
	k.usable(t)
}

// The clone of a renamed repository is where the record says, and another one
// may have the name that the repository has now.
func TestRemoveProjectGoesByTheRecord(t *testing.T) {
	w := newWorld(t)
	k := unpushed(t, w)
	other := w.Home.Repo(k.c.ID, "renamed")
	head, _ := oldClone(t, other)
	k.c.Clone = filepath.Join(filepath.Dir(w.origin), "renamed.git")
	if err := store.Update(w.Store, &k.c, "clone"); err != nil {
		t.Fatal(err)
	}
	w.remove(w.project.ID)
	gone(t, k.clone)
	if got := git(t, other, "rev-parse", "HEAD"); got != head {
		t.Errorf("the other clone is at %s, want %s", got, head)
	}
}

// Data that was copied to another folder still names the clone in the first.
// Neither that one goes, nor one that has the same name here.
func TestRemoveProjectStaysInItsOwnFolder(t *testing.T) {
	for name, record := range map[string]func(w *world, id int64, elsewhere string) string{
		"another data directory": func(_ *world, _ int64, elsewhere string) string { return elsewhere },
		"the folder itself":      func(w *world, id int64, _ string) string { return w.Home.Repo(id, "") },
		"the folder of all":      func(w *world, id int64, _ string) string { return filepath.Dir(w.Home.Repo(id, "")) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			c := w.connected(w.project.ID)
			here, elsewhere := w.Home.Repo(c.ID, "r"), filepath.Join(t.TempDir(), "repos", "1", "r")
			oldClone(t, here)
			oldClone(t, elsewhere)
			c.Path = record(w, c.ID, elsewhere)
			if err := store.Update(w.Store, &c, "path"); err != nil {
				t.Fatal(err)
			}
			before, beforeElsewhere := files(t, here), files(t, elsewhere)
			w.remove(w.project.ID)
			same(t, before, files(t, here))
			same(t, beforeElsewhere, files(t, elsewhere))
		})
	}
}

// What a removed project left is in the folder of its number, so that number
// is never given to a connection again.
func TestWhatARemovedProjectLeftIsNobodys(t *testing.T) {
	w := newWorld(t)
	first := w.connected(w.project.ID)
	left := w.Home.Repo(first.ID, "other")
	head, origin := oldClone(t, left)
	if _, err := w.sync(t.Context(), first.ID); err != nil {
		t.Fatal(err)
	}
	w.remove(w.project.ID)
	before := files(t, left)

	used := map[int64]bool{first.ID: true}
	check := func(c store.Connection) {
		t.Helper()
		if used[c.ID] {
			t.Fatalf("the number %d was given twice", c.ID)
		}
		used[c.ID] = true
		got, err := w.sync(t.Context(), c.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Path == left {
			t.Fatal("the clone that was left was taken")
		}
	}
	for range 2 {
		q, err := w.NewProject(t.Context(), w.fleet.ID, "Q", "", []Target{{"forge", origin}, {"forge", w.origin + "2"}})
		if err != nil {
			t.Fatal(err)
		}
		conns, err := store.Find[store.Connection](w.Store, "WHERE project_id = ?", q.ID)
		if err != nil || len(conns) != 2 {
			t.Fatalf("connections = %v, %v", conns, err)
		}
		for _, c := range conns {
			check(c)
		}
		w.remove(q.ID)
	}
	// The same for a repository that is connected to a project there is.
	q, err := w.NewProject(t.Context(), w.fleet.ID, "Q", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Connect(t.Context(), q.ID, Target{"forge", origin}); err != nil {
		t.Fatal(err)
	}
	check(w.connected(q.ID))
	w.remove(q.ID)

	same(t, before, files(t, left))
	if got := git(t, left, "rev-parse", "HEAD"); got != head {
		t.Errorf("the clone that was left is at %s, want %s", got, head)
	}
}
