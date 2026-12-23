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
		Engine: &engine.Engine{Store: db, Home: d, Runtimes: runtimes()}, Providers: func() []string { return []string{"codex"} },
	}
	if err := s.Engine.Declare(); err != nil {
		t.Fatal(err)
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
	if x := st.Fleets[0]; len(x.Handbook) != 3 || len(x.Messages) != 1 || !strings.HasPrefix(x.Settings.Crew, "codex/") {
		t.Errorf("a new fleet has %d pages, %d messages, and the crew %q", len(x.Handbook), len(x.Messages), x.Settings.Crew)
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

func TestStateReportsLegacyDBWithoutOpeningIt(t *testing.T) {
	d, db := start(t)
	_ = db
	if err := os.WriteFile(d.LegacyDB(), []byte("not a sqlite database"), 0o600); err != nil {
		t.Fatal(err)
	}
	var st State
	if err := client(t, d, "").Call(t.Context(), "state", nil, &st); err != nil {
		t.Fatal(err)
	}
	if st.LegacyDB != d.LegacyDB() {
		t.Fatalf("legacy db path = %q, want %q", st.LegacyDB, d.LegacyDB())
	}
}

// A session reaches its own fleet with its own rights, and only while it lasts.
func TestSessions(t *testing.T) {
	d, db := start(t)
	owner := client(t, d, "")
	var one, two store.Fleet
	for name, f := range map[string]*store.Fleet{"One": &one, "Two": &two} {
		if err := owner.Call(t.Context(), "fleet.new", map[string]any{"name": name}, f); err != nil {
			t.Fatal(err)
		}
	}
	p := store.Project{FleetID: two.ID, Name: "Secret", Created: store.Now()}
	if err := store.Insert(db, &p); err != nil {
		t.Fatal(err)
	}
	s := store.Session{FleetID: one.ID, Kind: store.Office, Token: "tok", Runtime: "t3", Model: "codex/x", Ref: "1", Status: store.SessionRunning, Started: store.Now()}
	if err := store.Insert(db, &s); err != nil {
		t.Fatal(err)
	}
	c := client(t, d, "tok")
	mw := func(c *Client, a Run) (string, error) {
		var r engine.Reply
		return r.Text, c.Call(t.Context(), "mw", a, &r)
	}
	for _, op := range []string{"state", "project.new", "share.set", "reserve.set", "fleet.set", "runtime.set", "revert"} {
		if err := c.Call(t.Context(), op, map[string]any{"id": 1}, nil); err == nil || !strings.Contains(err.Error(), "cannot ask") {
			t.Errorf("a session may %s: %v", op, err)
		}
	}
	// Naming another fleet does not help it.
	if _, err := mw(c, Run{Fleet: "Two", Argv: []string{"queue", "add", "x", "--project", "Secret", "--accept", "y"}, Stdin: "z"}); err == nil || !strings.Contains(err.Error(), `no project "Secret"`) {
		t.Errorf("err = %v", err)
	}
	if _, err := mw(c, Run{Argv: []string{"say", "hello"}}); err != nil {
		t.Error(err)
	}
	if _, err := mw(owner, Run{Argv: []string{"status"}}); err == nil || !strings.Contains(err.Error(), "--fleet") {
		t.Errorf("the owner of two fleets named none: %v", err)
	}
	if _, err := mw(owner, Run{Fleet: "Two", Argv: []string{"status"}}); err != nil {
		t.Error(err)
	}
	s.Status = store.SessionEnded
	if err := store.Update(db, &s, "status"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []*Client{c, client(t, d, "nonsense")} {
		if _, err := mw(c, Run{Argv: []string{"status"}}); err == nil {
			t.Error("a token that ended, or never was, opened something")
		}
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

// A mail tells what it is about as it stood when it came, whatever happened
// since, and so does one from before an update.
func TestMailSaysWhatItIsAbout(t *testing.T) {
	d, db := start(t)
	c := client(t, d, "")
	var f store.Fleet
	if err := c.Call(t.Context(), "fleet.new", map[string]any{"name": "Trial"}, &f); err != nil {
		t.Fatal(err)
	}
	p := store.Project{FleetID: f.ID, Name: "P", Created: store.Now()}
	if err := store.Insert(db, &p); err != nil {
		t.Fatal(err)
	}
	if err := db.Declare("forge/bug", store.Type{Fields: store.Fields{"title": {Type: "string"}}, Events: map[string]store.Fields{"said": {"author": {Type: "string"}}}}); err != nil {
		t.Fatal(err)
	}
	put := func(x store.Put) {
		t.Helper()
		x.Type, x.Key = "forge/bug", "1"
		if _, _, err := db.Commit(store.Scope{Fleet: f.ID, Project: p.ID}, store.Actor{Name: "forge"}, x); err != nil {
			t.Fatal(err)
		}
	}
	put(store.Put{Patch: map[string]any{"title": "old"}})
	put(store.Put{Event: "said", Payload: map[string]any{"author": "ann"}, Mail: "ann said"})
	put(store.Put{Patch: map[string]any{"title": "new"}})

	job := func(title, status string, rev int64, after ...int64) int64 {
		t.Helper()
		j := store.Job{ProjectID: p.ID, Title: title, Status: status, Rev: rev, After: after, Refs: []int64{}, Model: "codex/x", Created: store.Now(), Updated: store.Now()}
		if err := store.Insert(db, &j); err != nil {
			t.Fatal(err)
		}
		return j.ID
	}
	first := job("mended at last", store.JobDone, 2)
	second := job("given up", store.JobCancelled, 1)
	job("later", store.JobQueued, 0, second)
	for _, m := range []store.Mail{{JobID: &first, FromRev: 1, ToRev: 1}, {JobID: &first, FromRev: 2, ToRev: 2}, {JobID: &second, FromRev: 1, ToRev: 1}} {
		m.FleetID, m.ProjectID, m.State, m.Subject, m.Created, m.Updated = f.ID, p.ID, store.MailDone, "as it came", store.Now(), store.Now()
		if err := store.Insert(db, &m); err != nil {
			t.Fatal(err)
		}
	}
	var st State
	if err := c.Call(t.Context(), "state", nil, &st); err != nil {
		t.Fatal(err)
	}
	reports := map[string]int{}
	for _, m := range st.Fleets[0].Mail {
		if m.Report != nil {
			reports[m.Report.Title+" "+m.Report.Status]++
		} else if m.Object.Text("title") != "old" || m.Entry.Event != "said" || m.Entry.Payload["author"] != "ann" {
			t.Errorf("the mail is about %+v, %+v", m.Object, m.Entry)
		}
	}
	if len(st.Fleets[0].Mail) != 4 || reports["mended at last stuck"] != 1 || reports["mended at last done"] != 1 || reports["given up stuck"] != 1 {
		t.Errorf("reports = %v", reports)
	}
	for _, j := range st.Fleets[0].Jobs {
		if j.Title == "later" && (len(j.Waits) != 1 || j.Waits[0].Job != second || j.Waits[0].Status != store.JobCancelled) {
			t.Errorf("it waits for %+v", j.Waits)
		}
	}
}
