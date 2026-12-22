package api

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/saltbo/midwatch/internal/engine"
	"github.com/saltbo/midwatch/internal/home"
	"github.com/saltbo/midwatch/internal/runtime"
	"github.com/saltbo/midwatch/internal/store"
)

func start(t *testing.T) (home.Dir, *store.Store) {
	t.Helper()
	d := home.Dir(t.TempDir())
	if _, err := Dial(d, ""); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("before the core ever ran: %v", err)
	}
	db, err := store.Open(d.DB())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	s := &Server{
		Home: d, Version: "test", Checks: func(context.Context) []Check { return []Check{{Name: "github"}} },
		Engine: &engine.Engine{Store: db, Home: d, Runtimes: runtimes()},
	}
	ended := make(chan error, 1)
	go func() { ended <- s.Listen(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-ended; err != nil {
			t.Error(err)
		}
		_ = db.Close()
	})
	for range 200 {
		if _, err := os.Stat(d.Socket()); err == nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	return d, db
}

func client(t *testing.T, d home.Dir, token string) *Client {
	t.Helper()
	c, err := Dial(d, token)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestOwner(t *testing.T) {
	d, db := start(t)
	c := client(t, d, "")
	var f store.Fleet
	if err := c.Call(t.Context(), "fleet.new", map[string]any{"name": "Trial", "language": "zh"}, &f); err != nil {
		t.Fatal(err)
	}
	var st State
	if err := c.Call(t.Context(), "state", nil, &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Fleets) != 1 || st.Fleets[0].Name != "Trial" || st.Version != "test" || len(st.Checks) != 1 {
		t.Fatalf("state %+v", st)
	}

	// The state is sent again as soon as something changes.
	got := make(chan State, 1)
	go func() {
		var next State
		_ = c.Call(context.Background(), "state", map[string]any{"rev": st.Rev}, &next)
		got <- next
	}()
	select {
	case <-got:
		t.Fatal("the state came although nothing changed")
	case <-time.After(100 * time.Millisecond):
	}
	if err := c.Call(t.Context(), "say", map[string]any{"fleet": f.ID, "text": "hello"}, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case next := <-got:
		if next.Rev <= st.Rev {
			t.Errorf("rev %d after %d", next.Rev, st.Rev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a change was not told")
	}

	info, err := os.Stat(d.OwnerToken())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the owner's token is readable by others: %v %v", info.Mode(), err)
	}
	_ = db
}

// A captain works with its own fleet and never decides for the user.
func TestCaptainStaysInItsFleet(t *testing.T) {
	d, db := start(t)
	owner := client(t, d, "")
	var one, two store.Fleet
	for name, f := range map[string]*store.Fleet{"One": &one, "Two": &two} {
		if err := owner.Call(t.Context(), "fleet.new", map[string]any{"name": name}, f); err != nil {
			t.Fatal(err)
		}
	}
	p := store.Project{FleetID: two.ID, Name: "Secret", Policy: store.DefaultPolicy(), Created: store.Now()}
	if err := store.Insert(db, &p); err != nil {
		t.Fatal(err)
	}
	repo := store.Repo{ProjectID: p.ID, Slug: "o/secret", Trunk: "main"}
	if err := store.Insert(db, &repo); err != nil {
		t.Fatal(err)
	}
	task := store.Task{ProjectID: p.ID, RepoID: repo.ID, Title: "Theirs", Status: store.TaskBlocked, Created: store.Now(), Updated: store.Now()}
	if err := store.Insert(db, &task); err != nil {
		t.Fatal(err)
	}
	kept, err := store.Get[store.Fleet](db, one.ID)
	if err != nil {
		t.Fatal(err)
	}
	c := client(t, d, kept.Token)
	for _, op := range []string{"state", "decide", "project.set", "project.new", "share.set", "reserve.set", "fleet.set", "task.done", "runtime.set"} {
		if err := c.Call(t.Context(), op, map[string]any{"id": 1}, nil); err == nil || !strings.Contains(err.Error(), "cannot ask") {
			t.Errorf("a captain may %s: %v", op, err)
		}
	}
	for op, args := range map[string]any{
		"project":     map[string]any{"name": "Secret"},
		"task.show":   map[string]any{"id": task.ID},
		"task.cancel": map[string]any{"id": task.ID, "reason": "x"},
		"task.answer": map[string]any{"id": task.ID, "text": "x"},
		"task.new":    map[string]any{"project": "Secret", "title": "x", "brief": "x"},
		"note":        map[string]any{"project": "Secret", "kind": "decision", "text": "x"},
		"direct":      map[string]any{"project": "Secret", "field": "goal", "text": "x"},
		"release":     map[string]any{"project": "Secret", "tag": "v1"},
	} {
		if err := c.Call(t.Context(), op, args, nil); err == nil {
			t.Errorf("%s reached another fleet", op)
		}
	}
	var st struct{ Fleet Fleet }
	if err := c.Call(t.Context(), "status", nil, &st); err != nil || st.Fleet.ID != one.ID || len(st.Fleet.Projects) != 0 {
		t.Errorf("status %+v %v", st, err)
	}
	if err := client(t, d, "nonsense").Call(t.Context(), "status", nil, nil); err == nil {
		t.Error("a wrong token opened something")
	}
}

func TestOneCoreOnly(t *testing.T) {
	d, db := start(t)
	s := &Server{Home: d, Engine: &engine.Engine{Store: db, Home: d}}
	if err := s.Listen(t.Context()); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Errorf("a second core started: %v", err)
	}
}

func runtimes() map[string]runtime.Runtime {
	return map[string]runtime.Runtime{"t3": &runtime.T3{}}
}
