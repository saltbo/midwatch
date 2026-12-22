package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/saltbo/midwatch/internal/home"
	"github.com/saltbo/midwatch/internal/plugin"
	"github.com/saltbo/midwatch/internal/runtime"
	"github.com/saltbo/midwatch/internal/store"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// agents is a runtime whose agents answer from a script, by the kind of
// session, and really commit in real worktrees.
type agents struct {
	t       *testing.T
	mu      sync.Mutex
	n       int
	convs   map[string]*conv
	scripts map[string]func(c *conv, prompt string) string
	prompts []string
}

type conv struct {
	kind, dir string
	model     store.Model
	turns     []runtime.Message
	failed    string
}

func (a *agents) Name() string                { return "t3" }
func (a *agents) Providers() []string         { return []string{"claude", "codex"} }
func (a *agents) Check(context.Context) error { return nil }
func (a *agents) say(c *conv, prompt string) {
	a.prompts = append(a.prompts, prompt)
	c.failed = ""
	c.turns = append(c.turns, runtime.Message{ID: fmt.Sprint(len(c.turns)), User: true, Text: prompt})
	reply := a.scripts[c.kind](c, prompt)
	c.turns = append(c.turns, runtime.Message{ID: fmt.Sprint(len(c.turns)), Text: reply})
}

func (a *agents) Start(_ context.Context, s runtime.Spec) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.n++
	c := &conv{dir: s.Dir, model: s.Model}
	switch {
	case strings.HasPrefix(s.Title, "Watch"):
		c.kind = store.Triage
	case strings.HasPrefix(s.Title, "Review"):
		c.kind = store.Review
	case strings.HasPrefix(s.Title, "Verify"):
		c.kind = store.Verify
	case strings.HasPrefix(s.Title, "Captain"):
		c.kind = store.Captain
	default:
		c.kind = store.Work
	}
	if s.Base != "" {
		c.dir = filepath.Join(a.t.TempDir(), "wt")
		git(a.t, s.Dir, "worktree", "add", "-q", "-b", fmt.Sprintf("tmp-%d", a.n), c.dir, s.Base)
	}
	ref := fmt.Sprint(a.n)
	a.convs[ref] = c
	a.say(c, s.Prompt)
	return ref, nil
}

func (a *agents) Send(_ context.Context, ref, p string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.say(a.convs[ref], p)
	return ref, nil
}

func (a *agents) State(_ context.Context, ref string) (runtime.State, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := a.convs[ref]
	if c.failed != "" {
		return runtime.State{Status: runtime.Failed, Error: c.failed}, nil
	}
	return runtime.State{Status: runtime.Idle, Reply: c.turns[len(c.turns)-1].Text, Workdir: c.dir}, nil
}

func (a *agents) Messages(_ context.Context, ref string, _ int) ([]runtime.Message, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]runtime.Message(nil), a.convs[ref].turns...), nil
}
func (a *agents) Stop(context.Context, string) error   { return nil }
func (a *agents) Forget(context.Context, string) error { return nil }

// forge is a GitHub with one repository.
type forge struct {
	mu     sync.Mutex
	origin string
	t      *testing.T
	events []plugin.Event
	checks string
	total  int
	failed []string
	state  string
	branch string
	log    []string
}

func (f *forge) Poll(context.Context, string, string, string) (plugin.Polled, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return plugin.Polled{Events: f.events, Cursor: "c"}, nil
}

func (f *forge) Do(_ context.Context, action string, args, into any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, _ := args.(map[string]any)
	switch action {
	case "repo":
		set(into, `{"slug":"o/r","trunk":"main","can_push":true}`)
	case "create_pull":
		f.branch, f.state = a["branch"].(string), "open"
		set(into, `{"number":7,"url":"https://github.com/o/r/pull/7"}`)
	case "pull":
		head := git(f.t, f.origin, "rev-parse", f.branch)
		set(into, fmt.Sprintf(`{"state":%q,"head":%q,"checks":{"state":%q,"failed":["test: failure"],"total":%d}}`, f.state, head, f.checks, f.total))
		return nil
	case "merge":
		if head := git(f.t, f.origin, "rev-parse", f.branch); head != a["head"] {
			return errors.New("the head moved")
		}
		git(f.t, f.origin, "update-ref", "refs/heads/main", f.branch)
		f.state = "merged"
	}
	f.log = append(f.log, action)
	return nil
}

func set(into any, js string) {
	if err := runtime.Answer(js, into); err != nil {
		panic(err)
	}
}

func (f *forge) did(action string) (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, a := range f.log {
		if a == action {
			n++
		}
	}
	return n
}

type world struct {
	*Engine
	t      *testing.T
	agents *agents
	forge  *forge
	fleet  store.Fleet
	quota  map[string]store.Account
}

const issueKey = "o/r/issue/1"

func newWorld(t *testing.T) *world {
	pullEvery, eventSettle = 0, 0
	origin := filepath.Join(t.TempDir(), "o", "r.git")
	if err := os.MkdirAll(origin, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, origin, "init", "-q", "--bare", "-b", "main")
	seed := t.TempDir()
	git(t, seed, "init", "-qb", "main")
	git(t, seed, "commit", "-q", "--allow-empty", "-m", "first")
	git(t, seed, "push", "-q", origin, "main")

	db, err := store.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	w := &world{t: t, forge: &forge{t: t, origin: origin, checks: "passed", total: 1}}
	w.quota = map[string]store.Account{}
	for _, p := range Providers {
		w.quota[p] = store.Account{Provider: p, Windows: []store.Window{{Name: "7d", Used: 10, Resets: store.Stamp(time.Now().Add(72 * time.Hour))}}}
	}
	w.agents = &agents{t: t, convs: map[string]*conv{}, scripts: map[string]func(*conv, string) string{
		store.Captain: func(*conv, string) string { return "Aye." },
		store.Triage: func(_ *conv, p string) string {
			return `{"items":[{"item":1,"decision":"task","reason":"real","reply":"On it.","task":{"title":"Fix the crash","brief":"It crashes.","kind":"bug","priority":2}}],"lessons":["The tests need Go."]}`
		},
		store.Work: func(c *conv, p string) string {
			if err := os.WriteFile(filepath.Join(c.dir, fmt.Sprintf("fix%d.txt", len(c.turns))), []byte("x"), 0o600); err != nil {
				t.Error(err)
			}
			git(t, c.dir, "add", ".")
			git(t, c.dir, "commit", "-qm", "fix")
			return `{"status":"ready","pr_title":"Fix the crash","pr_body":"It no longer crashes.","summary":"Users see no crash."}`
		},
		store.Review: func(*conv, string) string { return `{"verdict":"accept","summary":"Fine.","findings":[]}` },
		store.Verify: func(*conv, string) string {
			return `{"verdict":"working","evidence":"I opened it.","report":"It runs."}`
		},
	}}
	w.Engine = &Engine{
		Store: db, Home: home.Dir(t.TempDir()), Forge: w.forge, Self: "/bin/midwatch",
		Runtimes:  map[string]runtime.Runtime{"t3": w.agents},
		Git:       Git{Base: filepath.Dir(filepath.Dir(origin)) + "/", Token: func(context.Context) (string, error) { return "x", nil }},
		ReadQuota: func(_ context.Context, p string) (store.Account, error) { return w.quota[p], nil },
		Log:       slog.New(slog.NewTextHandler(t.Output(), &slog.HandlerOptions{Level: slog.LevelWarn})),
	}
	if w.fleet, err = w.NewFleet("Home", "", "en"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.NewProject(t.Context(), w.fleet.ID, "R", "", []string{"o/r"}); err != nil {
		t.Fatal(err)
	}
	// It was watched before the issue came.
	if err := w.Store.Exec("UPDATE repos SET cursor = 'c'"); err != nil {
		t.Fatal(err)
	}
	w.forge.events = []plugin.Event{{Key: "issue/1", Fingerprint: "a", Kind: "issue", Title: "#1 Crash", URL: "https://github.com/o/r/issues/1", Body: "It crashes"}}
	return w
}

// until ticks until done, or fails.
func (w *world) until(what string, done func() bool) {
	w.t.Helper()
	for range 60 {
		if err := w.Tick(w.t.Context()); err != nil {
			w.t.Fatal(err)
		}
		w.Wait()
		if done() {
			return
		}
	}
	tasks, _ := store.Find[store.Task](w.Store, "")
	w.t.Fatalf("never: %s; tasks = %+v; forge = %v", what, tasks, w.forge.log)
}

func (w *world) task() store.Task {
	t, err := store.One[store.Task](w.Store, "ORDER BY id")
	if err != nil {
		return store.Task{}
	}
	return t
}

func (w *world) status(s string) func() bool { return func() bool { return w.task().Status == s } }

func (w *world) told(part string) bool {
	ms, _ := store.Find[store.Message](w.Store, "WHERE role = 'system'")
	for _, m := range ms {
		if strings.Contains(m.Text, part) {
			return true
		}
	}
	return false
}

func (w *world) approval() store.Approval {
	a, err := store.One[store.Approval](w.Store, "WHERE status = 'pending' ORDER BY id DESC")
	if err != nil {
		w.t.Fatal(err)
	}
	return a
}

func TestIssueToWorking(t *testing.T) {
	w := newWorld(t)
	w.until("approval", w.status(store.TaskApproval))
	if w.forge.did("merge") != 0 {
		t.Fatal("merged without approval")
	}
	if n := w.forge.did("comment"); n != 1 {
		t.Fatalf("%d replies on the issue, want 1", n)
	}
	if err := w.Decide(t.Context(), w.approval().ID, true, ""); err != nil {
		t.Fatal(err)
	}
	w.until("done", w.status(store.TaskDone))
	if w.forge.did("merge") != 1 || w.forge.did("close_issue") != 1 {
		t.Fatalf("forge = %v", w.forge.log)
	}
	// The author and the reviewer are different providers.
	work, _ := store.One[store.Session](w.Store, "WHERE kind = 'work'")
	review, _ := store.One[store.Session](w.Store, "WHERE kind = 'review'")
	if work.Provider == review.Provider {
		t.Errorf("%s reviewed itself", work.Provider)
	}
	// The lesson reaches the later sessions of the project.
	if last := w.agents.prompts[len(w.agents.prompts)-1]; !strings.Contains(strings.Join(w.agents.prompts, "\n"), "The tests need Go.") {
		t.Errorf("no lesson in %q", last)
	}
	// An event seen again and unchanged wakes nobody.
	sessions, _ := store.Find[store.Session](w.Store, "WHERE kind = 'triage'")
	if err := w.Store.Exec("UPDATE repos SET polled = ''"); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		_ = w.Tick(t.Context())
		w.Wait()
	}
	if again, _ := store.Find[store.Session](w.Store, "WHERE kind = 'triage'"); len(again) != len(sessions) {
		t.Error("an unchanged event was judged again")
	}
}

func TestReviewSendsBack(t *testing.T) {
	w := newWorld(t)
	reviews := 0
	w.agents.scripts[store.Review] = func(*conv, string) string {
		if reviews++; reviews == 1 {
			return `{"verdict":"reject","summary":"No.","findings":["a.go:1 loses data"]}`
		}
		return `{"verdict":"accept","summary":"Fine.","findings":[]}`
	}
	w.until("approval", w.status(store.TaskApproval))
	if got := w.task(); got.Rounds != 1 || got.Reviewed != got.Head {
		t.Fatalf("task = %+v", got)
	}
	works, _ := store.Find[store.Session](w.Store, "WHERE kind = 'work'")
	if len(works) != 1 {
		t.Errorf("%d work sessions, want the same one sent back", len(works))
	}
	if !strings.Contains(strings.Join(w.agents.prompts, "\n"), "a.go:1 loses data") {
		t.Error("the finding did not reach the author")
	}
}

func TestGivesUpAndIsAnswered(t *testing.T) {
	w := newWorld(t)
	w.forge.checks = "failed"
	w.until("blocked", w.status(store.TaskBlocked))
	if got := w.task(); got.Rounds != store.DefaultTactics().MaxRounds {
		t.Errorf("sent back %d times", got.Rounds)
	}
	if !w.told("stopped and waits for you") {
		t.Error("the captain was not told")
	}
	w.forge.checks = "passed"
	if err := w.Answer(t.Context(), w.fleet.ID, 1, "CI was down. Try again."); err != nil {
		t.Fatal(err)
	}
	w.until("approval", w.status(store.TaskApproval))
}

func TestOwnerRejects(t *testing.T) {
	t.Run("with a wish", func(t *testing.T) {
		w := newWorld(t)
		w.until("approval", w.status(store.TaskApproval))
		if err := w.Decide(t.Context(), w.approval().ID, false, "Keep the old name."); err != nil {
			t.Fatal(err)
		}
		head := w.task().Head
		w.until("asked again", func() bool { return w.task().Status == store.TaskApproval && w.task().Head != head })
		if !strings.Contains(strings.Join(w.agents.prompts, "\n"), "Keep the old name.") {
			t.Error("the wish did not reach the author")
		}
	})
	t.Run("outright", func(t *testing.T) {
		w := newWorld(t)
		w.until("approval", w.status(store.TaskApproval))
		if err := w.Decide(t.Context(), w.approval().ID, false, ""); err != nil {
			t.Fatal(err)
		}
		w.until("cancelled", w.status(store.TaskCancelled))
		if w.forge.did("close_pull") != 1 || w.forge.did("merge") != 0 {
			t.Errorf("forge = %v", w.forge.log)
		}
	})
}

func TestApprovalIsForWhatWasSeen(t *testing.T) {
	w := newWorld(t)
	w.until("approval", w.status(store.TaskApproval))
	old := w.approval()
	// Someone pushes to the pull request before the owner answers.
	other := t.TempDir()
	git(t, other, "clone", "-q", "-b", w.task().Branch, w.forge.origin, ".")
	git(t, other, "commit", "-q", "--allow-empty", "-m", "more")
	git(t, other, "push", "-q")
	w.until("asked anew", func() bool { return w.task().Status == store.TaskApproval && w.approval().ID != old.ID })
	if err := w.Decide(t.Context(), old.ID, true, ""); err == nil {
		t.Error("the old approval could still be given")
	}
	if reviews, _ := store.Find[store.Session](w.Store, "WHERE kind = 'review'"); len(reviews) != 2 {
		t.Errorf("%d reviews, want the new head reviewed too", len(reviews))
	}
}

func TestBrokenAfterMerge(t *testing.T) {
	w := newWorld(t)
	w.agents.scripts[store.Verify] = func(*conv, string) string { return `{"verdict":"broken","evidence":"Blank page."}` }
	p, _ := store.Get[store.Project](w.Store, 1)
	p.Policy.Merge = store.Auto
	if err := w.SetProject(p); err != nil {
		t.Fatal(err)
	}
	w.until("a repair", func() bool {
		fix, err := store.One[store.Task](w.Store, "WHERE title LIKE 'Repair:%'")
		return err == nil && fix.Priority == 3
	})
	if !w.told("is broken: Blank page.") || w.forge.did("close_issue") != 0 {
		t.Errorf("forge = %v", w.forge.log)
	}
}

func TestQuota(t *testing.T) {
	use := func(w *world, p string, used float64) {
		a := w.quota[p]
		a.Windows = []store.Window{{Name: "7d", Used: used, Resets: a.Windows[0].Resets}}
		w.quota[p] = a
		if err := errors.Join(w.Store.SetSetting("quota.read", ""), w.stepQuota(t.Context())); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("work goes where there is room, and waits when there is none", func(t *testing.T) {
		w := newWorld(t)
		use(w, "codex", 90)
		if m, err := w.pick(w.fleet, store.Work, w.fleet.Tactics.WorkOrder, ""); err != nil || m.Provider != "claude" {
			t.Fatalf("picked %+v, %v", m, err)
		}
		if err := w.SetShare(w.fleet.ID, "claude", 0); err != nil {
			t.Fatal(err)
		}
		if _, err := w.pick(w.fleet, store.Work, w.fleet.Tactics.WorkOrder, ""); !errors.Is(err, errNoRoom) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("an early reset frees the share and is told", func(t *testing.T) {
		w := newWorld(t)
		use(w, "codex", 10)
		if err := store.Insert(w.Store, &store.Session{FleetID: w.fleet.ID, Kind: store.Work, Provider: "codex", Status: store.SessionRunning}); err != nil {
			t.Fatal(err)
		}
		if err := w.SetShare(w.fleet.ID, "codex", 30); err != nil {
			t.Fatal(err)
		}
		use(w, "codex", 45)
		if ok, why, _ := w.room(w.fleet, "codex"); ok {
			t.Fatal("over its share and still let in")
		} else if !strings.Contains(why, "30%") {
			t.Errorf("why = %q", why)
		}
		use(w, "codex", 0)
		if ok, why, _ := w.room(w.fleet, "codex"); !ok {
			t.Fatalf("still shut out after the reset: %s", why)
		}
		if !w.told("was reset early") {
			t.Error("the captain was not told")
		}
	})
	t.Run("a reset card is used once, and only when the owner says so", func(t *testing.T) {
		w := newWorld(t)
		var used []string
		use(w, "codex", 90)
		w.UseCard = func(_ context.Context, p, key string) error { used = append(used, p+key); return nil }
		if err := w.Card(t.Context(), w.fleet.ID, "R", "codex", "x"); err == nil {
			t.Fatal("asked without a card")
		}
		a := w.quota["codex"]
		a.Cards = 1
		w.quota["codex"] = a
		use(w, "codex", 95)
		if !w.told("reset card") {
			t.Error("the captain was not told")
		}
		if err := w.Card(t.Context(), w.fleet.ID, "R", "codex", "The week is used up."); err != nil {
			t.Fatal(err)
		}
		if err := w.Card(t.Context(), w.fleet.ID, "R", "codex", "Again."); err == nil || len(used) != 0 {
			t.Fatalf("asked twice, or used unasked: %v", used)
		}
		if err := w.Decide(t.Context(), w.approval().ID, true, ""); err != nil || len(used) != 1 || len(used[0]) < 20 {
			t.Fatalf("used %v, %v", used, err)
		}
	})
}

func TestStumbles(t *testing.T) {
	w := newWorld(t)
	good := w.agents.scripts[store.Triage]
	n := 0
	w.agents.scripts[store.Triage] = func(c *conv, p string) string {
		if n++; n == 1 {
			return "I think it is a bug."
		}
		return good(c, p)
	}
	w.until("a task", func() bool { return w.task().ID == 1 })

	// An answer that never comes does not lose the events.
	w = newWorld(t)
	w.agents.scripts[store.Triage] = func(*conv, string) string { return "?" }
	w.until("told", func() bool { return w.told("nobody judged these") })
}

func TestCaptain(t *testing.T) {
	w := newWorld(t)
	w.forge.events = nil
	w.agents.scripts[store.Captain] = func(_ *conv, p string) string {
		if strings.Contains(p, "How are things?") {
			return "All quiet."
		}
		return "OK"
	}
	if err := w.Say(w.fleet.ID, "How are things?"); err != nil {
		t.Fatal(err)
	}
	said := func(role, text string) func() bool {
		return func() bool {
			ms, _ := store.Find[store.Message](w.Store, "WHERE role = ? AND text = ?", role, text)
			if len(ms) > 1 {
				t.Fatalf("%q is there %d times", text, len(ms))
			}
			return len(ms) == 1
		}
	}
	w.until("an answer", said(store.RoleCaptain, "All quiet."))
	said(store.RoleUser, "How are things?")()

	// What the user writes in the runtime's own app joins the conversation.
	s, _ := store.One[store.Session](w.Store, "WHERE kind = 'captain'")
	w.agents.mu.Lock()
	w.agents.say(w.agents.convs[s.Ref], "From my phone")
	w.agents.mu.Unlock()
	if err := w.Say(w.fleet.ID, "And now?"); err != nil {
		t.Fatal(err)
	}
	w.until("the phone's message", said(store.RoleUser, "From my phone"))

	dir := w.Home.Fleet(w.fleet.ID)
	if fi, err := os.Stat(filepath.Join(dir, "mw")); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("mw: %v, %v", fi, err)
	}
	if out, err := exec.Command("sh", "-n", filepath.Join(dir, "mw")).CombinedOutput(); err != nil {
		t.Errorf("mw does not parse: %s", out)
	}
}

func TestFleetsAreSeparate(t *testing.T) {
	w := newWorld(t)
	w.until("a task", func() bool { return w.task().ID == 1 })
	other, err := w.NewFleet("Other", "", "en")
	if err != nil {
		t.Fatal(err)
	}
	for what, err := range map[string]error{
		"task":   w.Cancel(t.Context(), other.ID, 1, ""),
		"note":   w.Note(other.ID, "R", store.Decision, "x"),
		"direct": w.Direct(other.ID, "R", "rules", "x"),
	} {
		if err == nil {
			t.Errorf("another fleet reached the %s", what)
		}
	}
}

func TestTacticsCanBeTakenBack(t *testing.T) {
	w := newWorld(t)
	next := w.fleet.Tactics
	next.MaxParallel = 4
	if err := w.SetTactics(w.fleet.ID, next, "Codex was reset early"); err != nil {
		t.Fatal(err)
	}
	if err := w.Revert(1); err != nil {
		t.Fatal(err)
	}
	f, _ := store.Get[store.Fleet](w.Store, w.fleet.ID)
	if f.Tactics.MaxParallel != 2 || !w.told("took back your change") {
		t.Errorf("tactics = %+v", f.Tactics)
	}
}

func TestRemoveProject(t *testing.T) {
	w := newWorld(t)
	w.until("approval", w.status(store.TaskApproval))
	if err := w.RemoveProject(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if ts, _ := store.Find[store.Task](w.Store, ""); len(ts) != 0 {
		t.Errorf("tasks = %+v", ts)
	}
	if _, err := os.Stat(w.Home.Repo(1, "")); !os.IsNotExist(err) {
		t.Errorf("the clone is still there: %v", err)
	}
}

// CI that broke outside the code runs again, and what was reviewed is not
// reviewed again.
func TestRerunCI(t *testing.T) {
	w := newWorld(t)
	w.forge.checks, w.forge.failed = "failed", []string{"mac: cancelled"}
	work := w.agents.scripts[store.Work]
	w.agents.scripts[store.Work] = func(c *conv, p string) string {
		if !strings.Contains(p, "CI failed") {
			return work(c, p)
		}
		w.forge.mu.Lock()
		defer w.forge.mu.Unlock()
		w.forge.checks, w.forge.failed = "passed", nil
		return `{"status":"ready","pr_title":"Fix the crash","pr_body":"x","summary":"Nothing new."}`
	}
	w.until("approval", w.status(store.TaskApproval))
	reviews, err := store.Find[store.Session](w.Store, "WHERE kind = 'review'")
	if err != nil || len(reviews) != 1 {
		t.Errorf("%d reviews of the same code, %v", len(reviews), err)
	}
	if d := w.approval().Detail; !strings.Contains(d, "Users see no crash.") || !strings.Contains(d, "Fine.") {
		t.Errorf("the owner reads %q", d)
	}
}

// Merging on its own needs CI that passed. Where nothing ran, the owner is
// asked and told so.
func TestNoChecksNoAutoMerge(t *testing.T) {
	w := newWorld(t)
	w.forge.total = 0
	p, err := store.One[store.Project](w.Store, "")
	if err != nil {
		t.Fatal(err)
	}
	p.Policy.Merge = store.Auto
	if err := w.SetProject(p); err != nil {
		t.Fatal(err)
	}
	w.until("CI is waited for", w.status(store.TaskChecking))
	task := w.task()
	task.Updated = store.Stamp(time.Now().Add(-time.Hour))
	if err := store.Update(w.Store, &task, "updated"); err != nil {
		t.Fatal(err)
	}
	w.until("approval", w.status(store.TaskApproval))
	if w.forge.did("merge") != 0 || !strings.Contains(w.approval().Detail, "nothing checked this change") {
		t.Errorf("merged %d times; the owner reads %q", w.forge.did("merge"), w.approval().Detail)
	}
}

func TestNothingToChange(t *testing.T) {
	w := newWorld(t)
	w.agents.scripts[store.Work] = func(*conv, string) string {
		return `{"status":"nothing","summary":"It already works."}`
	}
	w.until("blocked", w.status(store.TaskBlocked))
	if w.forge.did("create_pull") != 0 || !w.told("It already works.") {
		t.Fatalf("forge = %v", w.forge.log)
	}
}

func TestTakingOverWritesToNobody(t *testing.T) {
	for _, decision := range []string{"task", "close"} {
		t.Run(decision, func(t *testing.T) {
			w := newWorld(t)
			if err := w.Store.Exec("UPDATE repos SET cursor = ''"); err != nil {
				t.Fatal(err)
			}
			if decision == "close" {
				w.agents.scripts[store.Triage] = func(*conv, string) string {
					return `{"items":[{"item":1,"decision":"close","reason":"Old.","reply":"This works since 1.2."}],"lessons":[]}`
				}
			}
			asked := func() bool {
				_, err := store.One[store.Approval](w.Store, "WHERE status = 'pending'")
				return err == nil
			}
			w.until("the owner is asked", asked)
			if w.forge.did("comment")+w.forge.did("close_issue") != 0 {
				t.Fatalf("forge = %v", w.forge.log)
			}
			if a := w.approval(); (a.Kind == store.ApproveReply) != (decision == "close") {
				t.Fatalf("approval = %+v", a)
			}
		})
	}
}
