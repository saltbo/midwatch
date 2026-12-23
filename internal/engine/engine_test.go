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
	"testing/fstest"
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

// conv is a conversation of the scripted runtime.
type conv struct {
	kind, dir, title string
	model            store.Model
	session          store.Session
	turns            []runtime.Message
	failed           string
	busy             bool // its turn goes on until the test ends it
}

func (c *conv) prompts() (out []string) {
	for _, m := range c.turns {
		if m.User {
			out = append(out, m.Text)
		}
	}
	return out
}

// agents is a runtime whose agents follow a script, by the kind of session,
// and use mw as real ones do.
type agents struct {
	w       *world
	mu      sync.Mutex
	convs   []*conv
	scripts map[string]func(c *conv, prompt string) string
	down    error // starting fails with it
}

func (a *agents) Name() string                { return "t3" }
func (a *agents) Runs(p string) bool          { return p != "nobody" }
func (a *agents) Models() []store.Model       { return []store.Model{{Provider: "pi", Model: "fast"}} }
func (a *agents) Check(context.Context) error { return nil }

func (a *agents) say(c *conv, prompt string) {
	c.failed = ""
	c.turns = append(c.turns, runtime.Message{ID: fmt.Sprint(len(c.turns)), User: true, Text: prompt})
	reply := a.scripts[c.kind](c, prompt)
	c.turns = append(c.turns, runtime.Message{ID: fmt.Sprint(len(c.turns)), Text: reply})
}

func (a *agents) Start(_ context.Context, s runtime.Spec) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.down != nil {
		return "", a.down
	}
	c := &conv{dir: s.Dir, title: s.Title, model: s.Model, kind: filepath.Base(s.Dir)}
	if c.kind != store.Chat && c.kind != store.Office {
		c.kind = store.Crew
	}
	var err error
	if c.session, err = store.One[store.Session](a.w.Store, "WHERE kind = ? AND ref = '' ORDER BY id DESC", c.kind); err != nil {
		return "", err
	}
	if s.Base != "" {
		c.dir = filepath.Join(a.w.t.TempDir(), "wt")
		git(a.w.t, s.Dir, "worktree", "add", "-q", "--detach", c.dir, s.Base)
	}
	a.convs = append(a.convs, c)
	a.say(c, s.Prompt)
	return fmt.Sprint(len(a.convs)), nil
}

func (a *agents) conv(ref string) *conv {
	var n int
	_, _ = fmt.Sscan(ref, &n)
	return a.convs[n-1]
}

func (a *agents) Send(_ context.Context, ref, p string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.say(a.conv(ref), p)
	return ref, nil
}

func (a *agents) State(_ context.Context, ref string) (runtime.State, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := a.conv(ref)
	st := runtime.State{Status: runtime.Idle, Workdir: c.dir, Reply: c.turns[len(c.turns)-1].Text}
	if c.failed != "" {
		st.Status, st.Error = runtime.Failed, c.failed
	} else if c.busy {
		st.Status = runtime.Running
	}
	return st, nil
}

func (a *agents) Messages(_ context.Context, ref string, _ int) ([]runtime.Message, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]runtime.Message(nil), a.conv(ref).turns...), nil
}

func (a *agents) Stop(_ context.Context, ref string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.conv(ref).busy = false
	return nil
}

func (a *agents) Forget(_ context.Context, ref string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return os.RemoveAll(a.conv(ref).dir)
}

func (a *agents) of(kind string) (out []*conv) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, c := range a.convs {
		if c.kind == kind {
			out = append(out, c)
		}
	}
	return out
}

// forge is a plugin that connects to a repository on this disk.
const forgeManifest = `{"name": "forge", "hosts": ["localhost"], "types": {"issue": {
	"fields": {"title": {"type": "string", "required": true}, "state": {"type": "enum", "values": ["open", "closed"], "required": true}, "body": {"type": "blob"}},
	"events": {"opened": {}, "commented": {"author": {"type": "string"}, "body": {"type": "blob"}}}}}}`
const forgeMain = `
export const connect = ({target}: any) => ({target: "o/r" + (target.endsWith("2") ? "2" : ""), clone: target.replace(/2$/, ""), trunk: "main", facts: {language: "Go"}});
export const poll = ({cursor}: any) => ({cursor: "c", puts: cursor ? [] : [{type: "issue", key: "1", patch: {title: "Old crash", state: "open", body: "It crashes"}, event: "opened", mail: "Open issue #1 Old crash"}]});`

type world struct {
	*Engine
	t       *testing.T
	agents  *agents
	fleet   store.Fleet
	project store.Project
	quota   map[string]store.Account
	asked   []string // what the secretary was asked
	verdict func(prompt string) string
	origin  string
}

func newWorld(t *testing.T) *world {
	settle = 0
	w := &world{t: t, quota: map[string]store.Account{}, origin: filepath.Join(t.TempDir(), "r.git")}
	seedDir := t.TempDir()
	git(t, filepath.Dir(w.origin), "init", "-q", "--bare", "-b", "main", w.origin)
	git(t, seedDir, "init", "-qb", "main")
	git(t, seedDir, "commit", "-q", "--allow-empty", "-m", "first")
	git(t, seedDir, "push", "-q", w.origin, "main")
	for _, p := range Providers {
		w.quota[p] = store.Account{Provider: p, Windows: []store.Window{{Name: "7d", Used: 10, Resets: store.Stamp(time.Now().Add(72 * time.Hour))}}}
	}
	w.agents = &agents{w: w, scripts: map[string]func(*conv, string) string{
		store.Chat:   func(*conv, string) string { return "Aye." },
		store.Office: func(*conv, string) string { return "" },
		store.Crew:   func(*conv, string) string { return "" },
	}}
	w.verdict = func(string) string { return `{"mail": []}` }
	db, err := store.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	w.restart(db, home.Dir(t.TempDir()))
	if w.fleet, err = w.NewFleet("Home", "Keep it well", "en", nil); err != nil {
		t.Fatal(err)
	}
	if w.project, err = w.NewProject(t.Context(), w.fleet.ID, "R", "", []Target{{"forge", w.origin}}); err != nil {
		t.Fatal(err)
	}
	w.set("ripen", 0)
	return w
}

// restart puts a new core on the same data, as after a crash.
func (w *world) restart(db *store.Store, dir home.Dir) {
	w.t.Helper()
	p, err := plugin.Load(fstest.MapFS{"plugin.json": {Data: []byte(forgeManifest)}, "main.ts": {Data: []byte(forgeMain)}}, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	w.Engine = &Engine{
		Store: db, Home: dir, Self: "/bin/midwatch",
		Plugins:  map[string]*plugin.Plugin{"forge": p},
		Runtimes: map[string]runtime.Runtime{"t3": w.agents},
		Ask: func(_ context.Context, _ store.Model, prompt string) (string, error) {
			w.asked = append(w.asked, prompt)
			return w.verdict(prompt), nil
		},
		ReadQuota: func(_ context.Context, p string) (store.Account, error) { return w.quota[p], nil },
		Log:       slog.New(slog.NewTextHandler(w.t.Output(), &slog.HandlerOptions{Level: slog.LevelWarn})),
	}
	if err := errors.Join(w.Declare(), w.Recover()); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) set(k string, v any) {
	w.t.Helper()
	if err := w.SetSettings(w.fleet.ID, store.Actor{Name: "owner"}, map[string]any{k: v}, ""); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) tick() {
	w.t.Helper()
	if err := w.Tick(w.t.Context()); err != nil {
		w.t.Fatal(err)
	}
	w.Wait()
}

func (w *world) until(what string, done func() bool) {
	w.t.Helper()
	for range 100 {
		w.tick()
		if done() {
			return
		}
	}
	jobs, _ := store.Find[store.Job](w.Store, "")
	mail, _ := store.Find[store.Mail](w.Store, "")
	w.t.Fatalf("never: %s\njobs = %+v\nmail = %+v", what, jobs, mail)
}

// mw runs mw as a session, or as the owner when c is nil.
func (w *world) mw(c *conv, stdin string, args ...string) (string, error) {
	who := Caller{Fleet: w.fleet}
	if c != nil {
		who.Session = c.session
	}
	r, err := w.MW(w.t.Context(), who, args, stdin, w.t.TempDir())
	return r.Text, err
}

func (w *world) must(c *conv, stdin string, args ...string) string {
	w.t.Helper()
	out, err := w.mw(c, stdin, args...)
	if err != nil {
		w.t.Fatalf("mw %v: %v", args, err)
	}
	return out
}

func (w *world) add(title string, more ...string) store.Job {
	w.t.Helper()
	w.must(nil, "Do "+title, append([]string{"queue", "add", title, "--accept", "it works"}, more...)...)
	j, err := store.One[store.Job](w.Store, "ORDER BY id DESC")
	if err != nil {
		w.t.Fatal(err)
	}
	return j
}

func (w *world) job(id int64) store.Job {
	j, err := store.Get[store.Job](w.Store, id)
	if err != nil {
		w.t.Fatal(err)
	}
	return j
}

func (w *world) is(id int64, status string) func() bool {
	return func() bool { return w.job(id).Status == status }
}

// report has something happen to the issue, as the plugin would tell it.
func (w *world) happens(text string) {
	w.t.Helper()
	if _, _, err := w.Store.Commit(store.Scope{Fleet: w.fleet.ID, Project: w.project.ID}, store.Actor{Name: "forge"}, store.Put{Type: "forge/issue", Key: "o/r#1",
		Patch: map[string]any{"title": "Old crash", "state": "open"}, Event: "commented", Payload: map[string]any{"author": "ann", "body": text}, Mail: "ann commented on #1"}); err != nil {
		w.t.Fatal(err)
	}
}

// quiet lets the first look round pass, so that a test begins with a captain
// that sleeps and has an empty mailbox.
func (w *world) quiet() {
	w.t.Helper()
	w.agents.scripts[store.Office] = func(c *conv, _ string) string {
		for _, m := range w.open() {
			w.must(c, "", "mail", "read", fmt.Sprint(m.ID))
			w.must(c, "", "mail", "done", fmt.Sprint(m.ID), "seen")
		}
		return ""
	}
	w.until("the first round", func() bool {
		s, err := store.One[store.Session](w.Store, "WHERE kind = 'office'")
		return err == nil && s.Status == store.SessionEnded
	})
	w.agents.scripts[store.Office] = func(*conv, string) string { return "" }
}

func (w *world) open() []store.Mail {
	ms, err := store.Find[store.Mail](w.Store, "WHERE state = 'open' ORDER BY id")
	if err != nil {
		w.t.Fatal(err)
	}
	return ms
}

func TestFirstRound(t *testing.T) {
	w := newWorld(t)
	w.quiet()
	offices := w.agents.of(store.Office)
	if len(offices) != 1 {
		t.Fatalf("the captain was woken %d times for what was there before", len(offices))
	}
	for _, want := range []string{"o/r was just connected to the project R. 1 things", "Open issue #1 Old crash", "Your fleet is new"} {
		if p := offices[0].prompts()[0]; !strings.Contains(p, want) {
			t.Errorf("the prompt lacks %q:\n%s", want, p)
		}
	}
	guide, err := os.ReadFile(filepath.Join(offices[0].dir, "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"You are the captain of Home", "Keep it well", "How the captain works", "**office**"} {
		if !strings.Contains(string(guide), want) {
			t.Errorf("the guide lacks %q", want)
		}
	}
	if len(w.asked) != 0 {
		t.Error("the secretary was asked about what was there before")
	}
	for range 5 {
		w.tick()
	}
	if n := len(w.agents.of(store.Office)); n != 1 {
		t.Errorf("woken %d times with nothing to do", n)
	}
}

func TestSecretary(t *testing.T) {
	for name, c := range map[string]struct {
		answer string
		wakes  int
	}{
		"now":               {`{"mail": [{"mail": %d, "wake": true, "why": "data loss"}]}`, 2},
		"later":             {`{"mail": [{"mail": %d, "wake": false, "why": "thanks"}]}`, 1},
		"a broken answer":   {`I would rather not say`, 2},
		"a mail left out":   {`{"mail": []}`, 2},
		"an answer in talk": {"Here:\n```json\n{\"mail\": [{\"mail\": %d, \"wake\": false, \"why\": \"x\"}]}\n```", 1},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.quiet()
			w.happens("I lost my files")
			m := w.open()[0]
			w.verdict = func(string) string {
				if strings.Contains(c.answer, "%d") {
					return fmt.Sprintf(c.answer, m.ID)
				}
				return c.answer
			}
			for range 6 {
				w.tick()
			}
			if n := len(w.agents.of(store.Office)); n != c.wakes {
				t.Errorf("the captain was woken %d times, want %d", n, c.wakes)
			}
			if len(w.asked) != 1 || !strings.Contains(w.asked[0], "I lost my files") || !strings.Contains(w.asked[0], "When to wake the captain") {
				t.Errorf("asked %d times: %q", len(w.asked), w.asked)
			}
			if open := w.open(); len(open) != 1 || open[0].Why == "" {
				t.Errorf("the mail is not there for the captain: %+v", open)
			}
		})
	}
}

func TestMailThatComesWhileItIsHandled(t *testing.T) {
	w := newWorld(t)
	w.quiet()
	wake := func(p string) string {
		return fmt.Sprintf(`{"mail": [{"mail": %d, "wake": true, "why": "x"}]}`, w.open()[0].ID)
	}
	w.verdict = wake
	n := 0
	w.agents.scripts[store.Office] = func(c *conv, _ string) string {
		id := fmt.Sprint(w.open()[0].ID)
		out := w.must(c, "", "mail", "read", id)
		if n++; n == 1 {
			w.happens("second") // while the captain answers the first
		} else if !strings.Contains(out, "second") || strings.Contains(out, "What happened since revision 2") {
			t.Errorf("the second reading shows:\n%s", out)
		}
		w.must(c, "", "mail", "done", id, "answered")
		return ""
	}
	w.happens("first")
	w.until("both are handled", func() bool { return len(w.open()) == 0 })
	if n != 2 {
		t.Errorf("the captain was woken %d times, want 2", n)
	}
}

func TestJobFromQueueToDone(t *testing.T) {
	w := newWorld(t)
	w.quiet()
	w.agents.scripts[store.Crew] = func(c *conv, p string) string {
		w.must(c, "It no longer crashes. I ran it.", "done")
		return "Done."
	}
	j := w.add("Fix the crash", "--about", "forge/issue 1", "--model", "pi/fast@high")
	w.until("done", w.is(j.ID, store.JobDone))
	c := w.agents.of(store.Crew)[0]
	if c.model.String() != "pi/fast@high" {
		t.Errorf("model = %v", c.model)
	}
	for _, want := range []string{"Do Fix the crash", "it works", "mw show forge/issue 'o/r#1'", "language: Go", "How the crew works"} {
		if !strings.Contains(c.prompts()[0], want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}
	// The captain hears of it, and the session leaves nothing behind.
	w.until("the captain is told", func() bool { return len(w.agents.of(store.Office)) == 2 })
	if p := w.agents.of(store.Office)[1].prompts()[0]; !strings.Contains(p, "Job 1 is done: Fix the crash") {
		t.Errorf("prompt = %s", p)
	}
	if s, _ := store.Get[store.Session](w.Store, w.job(j.ID).SessionID); s.Status != store.SessionEnded {
		t.Errorf("session = %+v", s)
	}
	if _, err := os.Stat(c.dir); !errors.Is(err, os.ErrNotExist) {
		t.Error("its worktree is still there")
	}
	if out := w.must(nil, "", "recall", "no", "longer"); !strings.Contains(out, "job 1") {
		t.Errorf("recall = %s", out)
	}
}

func TestSeatsAndOrder(t *testing.T) {
	w := newWorld(t)
	w.quiet()
	w.set("seats", 2)
	w.agents.scripts[store.Crew] = func(c *conv, _ string) string { c.busy = true; return "" }
	a, b, c := w.add("a"), w.add("b"), w.add("c", "--after", "1")
	d := w.add("d", "--first")
	w.tick()
	if w.job(d.ID).Status != store.JobRunning || w.job(a.ID).Status != store.JobRunning || w.job(b.ID).Status != store.JobQueued {
		t.Fatalf("not in the captain's order: %+v %+v %+v", w.job(a.ID), w.job(b.ID), w.job(d.ID))
	}
	finish := func(j store.Job) {
		for _, x := range w.agents.of(store.Crew) {
			if x.session.JobID == j.ID {
				x.busy = false
				w.must(x, "", "done", "ok")
			}
		}
	}
	finish(d)
	w.until("the next one sits down", w.is(b.ID, store.JobRunning))
	finish(b)
	for range 3 {
		w.tick()
	}
	if j := w.job(c.ID); j.Status != store.JobQueued || !strings.Contains(j.Note, "after job 1") {
		t.Fatalf("c began before a was done: %+v", j)
	}
	finish(a)
	w.until("c begins", w.is(c.ID, store.JobRunning))
}

func TestCrewSleepsAndWakes(t *testing.T) {
	w := newWorld(t)
	w.quiet()
	w.set("seats", 1)
	flag := filepath.Join(t.TempDir(), "flag")
	w.agents.scripts[store.Crew] = func(c *conv, p string) string {
		if len(c.prompts()) == 1 && c.session.JobID == 1 {
			w.must(c, "", "wake", "--after", "until [ -e "+flag+" ]; do sleep 0.05; done; echo green", "the checks")
			return "Waiting."
		}
		w.must(c, p, "done", "-")
		return ""
	}
	a, b := w.add("a"), w.add("b")
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	tickEvery = 20 * time.Millisecond
	go func() { defer close(stopped); _ = w.Run(ctx) }()
	wait := func(what string, done func() bool) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); !done(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("never: %s: %+v", what, w.job(a.ID))
			}
		}
	}
	wait("its seat is free for the other", w.is(b.ID, store.JobDone))
	if !w.is(a.ID, store.JobWaiting)() {
		t.Fatalf("a = %+v", w.job(a.ID))
	}
	// The core dies while the command runs, and takes it up again.
	cancel()
	<-stopped
	w.restart(w.Store, w.Home)
	if err := os.WriteFile(flag, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	w.until("a is done", w.is(a.ID, store.JobDone))
	if r := w.job(a.ID).Result; !strings.Contains(r, "the checks") || !strings.Contains(r, "green") {
		t.Errorf("woken with %q", r)
	}
}

func TestSilentCrewIsAskedAndThenStuck(t *testing.T) {
	w := newWorld(t)
	w.quiet()
	w.agents.scripts[store.Crew] = func(*conv, string) string { return "All good, I think." }
	j := w.add("a")
	w.until("stuck", w.is(j.ID, store.JobStuck))
	c := w.agents.of(store.Crew)[0]
	if n := len(c.prompts()); n != 1+maxRetries {
		t.Errorf("%d prompts", n)
	}
	if r := w.job(j.ID).Result; !strings.Contains(r, "All good, I think.") {
		t.Errorf("result = %q", r)
	}
	// The captain's word sets it going again, in the same session.
	w.agents.scripts[store.Crew] = func(c *conv, p string) string { w.must(c, p, "done", "-"); return "" }
	w.must(nil, "", "job", "tell", "1", "Use the other door")
	w.until("done", w.is(j.ID, store.JobDone))
	if len(w.agents.of(store.Crew)) != 1 || !strings.Contains(w.job(j.ID).Result, "Use the other door") {
		t.Errorf("result = %q", w.job(j.ID).Result)
	}
}

func TestJobAgainAndStop(t *testing.T) {
	w := newWorld(t)
	w.quiet()
	w.agents.scripts[store.Crew] = func(c *conv, _ string) string { w.must(c, "", "stuck", "no idea"); return "" }
	j := w.add("a")
	w.until("stuck", w.is(j.ID, store.JobStuck))
	w.agents.scripts[store.Crew] = func(c *conv, _ string) string { c.busy = true; return "" }
	w.must(nil, "", "job", "again", "1", "--model", "codex/x")
	w.until("again", w.is(j.ID, store.JobRunning))
	first, second := w.agents.of(store.Crew)[0], w.agents.of(store.Crew)[1]
	if _, err := w.mw(first, "", "done", "I did it after all"); err == nil {
		t.Error("the first session reported a job that was taken from it")
	}
	w.must(nil, "", "job", "stop", "1", "not worth it")
	w.until("its session ends", func() bool {
		s, _ := store.Get[store.Session](w.Store, second.session.ID)
		return s.Status == store.SessionEnded
	})
	for _, c := range []*conv{first, second} {
		if _, err := os.Stat(c.dir); !errors.Is(err, os.ErrNotExist) {
			t.Error("a worktree is still there")
		}
	}
	rs, err := w.Records(w.fleet.ID)
	if err != nil || rs[0].Stuck != 1 {
		t.Errorf("records = %+v, %v", rs, err)
	}
}

func TestQuotaPicksTheBackup(t *testing.T) {
	w := newWorld(t)
	w.quota["claude"].Windows[0].Used = 99
	w.quiet() // codex runs the office
	w.agents.scripts[store.Crew] = func(c *conv, _ string) string { c.busy = true; return "" }
	a := w.add("a", "--model", "claude/x", "--backup", "codex/y")
	b := w.add("b", "--model", "claude/x")
	w.until("a begins", w.is(a.ID, store.JobRunning))
	if m := w.agents.of(store.Crew)[0].model.String(); m != "codex/y" {
		t.Errorf("model = %s", m)
	}
	if j := w.job(b.ID); j.Status != store.JobQueued || !strings.Contains(j.Note, "Claude's week is 99% used") {
		t.Errorf("b = %+v", j)
	}
}

func TestQueueRunningDry(t *testing.T) {
	w := newWorld(t)
	w.quiet()
	w.set("ripen", 600)
	// Stamps count seconds, and a captain takes longer than one.
	w.agents.scripts[store.Office] = func(*conv, string) string { time.Sleep(1100 * time.Millisecond); return "" }
	w.agents.scripts[store.Crew] = func(c *conv, _ string) string { w.must(c, "", "done", "ok"); return "" }
	w.add("a")
	w.until("the captain is asked for more", func() bool { return len(w.agents.of(store.Office)) == 2 })
	if p := w.agents.of(store.Office)[1].prompts()[0]; !strings.Contains(p, "the queue is running dry") {
		t.Errorf("prompt = %s", p)
	}
	for range 5 {
		w.tick()
	}
	if n := len(w.agents.of(store.Office)); n != 2 {
		t.Errorf("woken %d times though nothing left the queue", n)
	}
	office := w.agents.of(store.Office)[1]
	w.must(office, "", "idle", "nothing is open")
	if f, _ := store.Get[store.Fleet](w.Store, w.fleet.ID); !f.Idle {
		t.Error("not idle")
	}
	w.add("b")
	if f, _ := store.Get[store.Fleet](w.Store, w.fleet.ID); f.Idle {
		t.Error("idle with a job in the queue")
	}
}

func TestChat(t *testing.T) {
	w := newWorld(t)
	w.quiet()
	w.agents.scripts[store.Crew] = func(c *conv, _ string) string { c.busy = true; return "" }
	j := w.add("a")
	w.until("a crew member works", w.is(j.ID, store.JobRunning))
	office := w.agents.of(store.Office)[0]
	w.must(office, "", "say", "I released v2.")
	w.agents.scripts[store.Chat] = func(c *conv, p string) string {
		w.must(c, "", "decide", "Never touch the payment code")
		return "Noted: " + p[len(p)-5:]
	}
	if err := w.Say(w.fleet.ID, "Leave payment alone!"); err != nil {
		t.Fatal(err)
	}
	last := func() store.Message {
		m, _ := store.One[store.Message](w.Store, "ORDER BY id DESC")
		return m
	}
	w.until("answered", func() bool { return strings.HasPrefix(last().Text, "Noted") })
	if p := w.agents.of(store.Chat)[0].prompts()[0]; !strings.Contains(p, "I released v2.") {
		t.Errorf("the chat does not know what the office said: %s", p)
	}
	// What was settled reaches who works now, and binds the office.
	crew := w.agents.of(store.Crew)[0]
	if out := w.must(crew, "", "status"); !strings.Contains(out, "A new decision by the owner (1): Never touch the payment code") {
		t.Errorf("status = %s", out)
	}
	if out := w.must(crew, "", "status"); strings.Contains(out, "A new decision") {
		t.Error("told twice")
	}
	if _, err := w.mw(office, "", "decide", "Touch it", "--replaces", "1"); err == nil {
		t.Error("the captain changed its owner's decision")
	}
	// The same session goes on, until another model is chosen.
	_ = w.Say(w.fleet.ID, "Thanks")
	w.until("answered", func() bool { return last().Text == "Noted: hanks" })
	if len(w.agents.of(store.Chat)) != 1 {
		t.Error("the chat began anew")
	}
	w.set("chat", "codex/z")
	_ = w.Say(w.fleet.ID, "Hello")
	w.until("answered", func() bool { return last().Text == "Noted: Hello" })
	chats := w.agents.of(store.Chat)
	if len(chats) != 2 || !strings.Contains(chats[1].prompts()[0], "Leave payment alone!") {
		t.Errorf("the new session does not know the conversation")
	}
}

func TestStatusWakeDescriptions(t *testing.T) {
	w := newWorld(t)
	for _, wake := range []store.Wake{
		{FleetID: w.fleet.ID, At: "tomorrow at noon", Why: "time"},
		{FleetID: w.fleet.ID, Command: "go test ./...", Why: "command"},
		{FleetID: w.fleet.ID, Due: true, Why: "connected"},
	} {
		if err := store.Insert(w.Store, &wake); err != nil {
			t.Fatal(err)
		}
	}
	out := w.must(nil, "", "status")
	for _, want := range []string{
		"tomorrow at noon: time",
		"when `go test ./...` ends: command",
		"already due: connected",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("status = %s, missing %q", out, want)
		}
	}
	if strings.Contains(out, "when `` ends") {
		t.Errorf("status has an empty command wake: %s", out)
	}
}

func TestCoreDiesInTheOffice(t *testing.T) {
	w := newWorld(t)
	w.quiet()
	w.verdict = func(string) string { return "" } // wakes
	w.happens("help")
	id := w.open()[0].ID
	// It dies while the session is being started: nobody knows whether it runs.
	w.agents.down = context.Canceled
	w.until("a start that failed", func() bool {
		s, _ := store.One[store.Session](w.Store, "WHERE kind = 'office' ORDER BY id DESC")
		return s.Status == store.SessionFailed
	})
	if err := w.Store.Exec("UPDATE sessions SET status = 'running', ended = '' WHERE status = 'failed'"); err != nil {
		t.Fatal(err)
	}
	w.agents.down = nil
	w.restart(w.Store, w.Home)
	if err := w.Store.Exec("UPDATE sessions SET ended = '2020-01-01T00:00:00Z' WHERE status = 'failed'"); err != nil {
		t.Fatal(err)
	}
	// Then its session breaks off for good, before it read the mail.
	w.agents.scripts[store.Office] = func(c *conv, _ string) string { c.failed = "crashed"; return "" }
	w.until("it gave up", func() bool { return len(w.agents.of(store.Office)) == 2 && w.agents.of(store.Office)[1].failed != "" })
	w.agents.scripts[store.Office] = func(c *conv, _ string) string {
		w.must(c, "", "mail", "read", fmt.Sprint(id))
		w.must(c, "", "mail", "done", fmt.Sprint(id), "helped")
		return ""
	}
	w.until("the mail is handled", func() bool { return len(w.open()) == 0 })
	if m, _ := store.Get[store.Mail](w.Store, id); m.Outcome != "helped" {
		t.Errorf("mail = %+v", m)
	}
}

func TestLimitIsWaitedOut(t *testing.T) {
	w := newWorld(t)
	w.quiet()
	w.agents.scripts[store.Crew] = func(c *conv, _ string) string { c.failed = "You've hit your limit · resets 5pm"; return "" }
	j := w.add("a")
	for range 5 {
		w.tick()
	}
	if n := len(w.agents.of(store.Crew)[0].prompts()); n != 1 || w.job(j.ID).Status != store.JobRunning {
		t.Fatalf("%d prompts while a limit holds; job = %+v", n, w.job(j.ID))
	}
}

func TestLaterAndWake(t *testing.T) {
	w := newWorld(t)
	w.quiet()
	office := w.agents.of(store.Office)[0]
	w.verdict = func(string) string {
		return fmt.Sprintf(`{"mail": [{"mail": %d, "wake": false, "why": "x"}]}`, w.open()[0].ID)
	}
	w.happens("maybe")
	w.tick()
	id := fmt.Sprint(w.open()[0].ID)
	w.must(office, "", "mail", "later", id, "--for", "2h", "ann answers")
	w.tick()
	if n := len(w.agents.of(store.Office)); n != 1 {
		t.Fatal("woken for what was put off")
	}
	if err := w.Store.Exec("UPDATE mail SET until = ? WHERE id = ?", store.Stamp(time.Now().Add(-time.Second)), id); err != nil {
		t.Fatal(err)
	}
	w.until("woken when it is due", func() bool { return len(w.agents.of(store.Office)) == 2 })
	if p := w.agents.of(store.Office)[1].prompts()[0]; !strings.Contains(p, "which you put off, is due") {
		t.Errorf("prompt = %s", p)
	}
	w.must(office, "", "wake", "--after", "echo deployed", "look at the site")
	w.until("woken by its command", func() bool { return len(w.agents.of(store.Office)) == 3 })
	if p := w.agents.of(store.Office)[2].prompts()[0]; !strings.Contains(p, "look at the site") || !strings.Contains(p, "deployed") {
		t.Errorf("prompt = %s", p)
	}
}

func TestProjectsAreApart(t *testing.T) {
	w := newWorld(t)
	w.quiet()
	q, err := w.NewProject(t.Context(), w.fleet.ID, "Q", "", []Target{{"forge", w.origin + "2"}})
	if err != nil {
		t.Fatal(err)
	}
	w.until("Q is looked at", func() bool {
		o, err := store.Find[store.Object](w.Store, "WHERE project_id = ?", q.ID)
		return err == nil && len(o) > 0
	})
	w.must(nil, "", "learn", "R needs Go", "--project", "R")
	w.must(nil, "", "decide", "Q is frozen", "--project", "Q")
	w.agents.scripts[store.Crew] = func(c *conv, _ string) string { c.busy = true; return "" }
	j := w.add("a", "--project", "Q")
	w.until("running", w.is(j.ID, store.JobRunning))
	c := w.agents.of(store.Crew)[0]
	p := c.prompts()[0]
	if strings.Contains(p, "R needs Go") || !strings.Contains(p, "Q is frozen") {
		t.Error("the prompt has another project's lessons, or lacks its own")
	}
	if out := w.must(c, "", "list", "forge/issue"); strings.Contains(out, "o/r#1") || !strings.Contains(out, "o/r2#1") {
		t.Errorf("list = %s", out)
	}
	if out, _ := w.mw(c, "", "list", "forge/issue", "--project", "R"); strings.Contains(out, "o/r#1") {
		t.Errorf("list of another project = %s", out)
	}
	if _, err := w.mw(c, "", "show", "forge/issue", "o/r#1"); err == nil {
		t.Error("showed an issue of another project")
	}
	if out := w.must(c, "", "recall", "needs"); strings.Contains(out, "R needs Go") {
		t.Errorf("recall = %s", out)
	}
	for _, verb := range [][]string{{"mail"}, {"queue", "add", "x"}, {"set", "seats=9"}, {"session", "read", "1"}, {"decide", "x"}} {
		if _, err := w.mw(c, "x", verb...); err == nil {
			t.Errorf("a crew member may %v", verb)
		}
	}
	if err := w.RemoveProject(t.Context(), q.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(c.dir); !errors.Is(err, os.ErrNotExist) {
		t.Error("a worktree outlived its project")
	}
}

func TestToolbox(t *testing.T) {
	w := newWorld(t)
	w.quiet()
	office := w.agents.of(store.Office)[0]
	dir := w.Home.Fleet(w.fleet.ID, "toolbox")
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	src := func(sum string) string {
		return `import { command } from "midwatch"; export default command({ summary: "` + sum + `", returns: "x", run: () => "x" });`
	}
	write("types.json", `{"own/deploy": {"fields": {"state": {"type": "enum", "values": ["ok", "bad"], "required": true}}}}`)
	write("commands/go.ts", src("One."))
	w.must(office, "", "toolbox", "publish", "the first")
	w.must(office, `{"state": "ok"}`, "put", "own/deploy", "1")
	if _, err := w.mw(office, `{"state": "so so"}`, "put", "own/deploy", "1"); err == nil {
		t.Error("a value outside the enum was kept")
	}
	if _, err := w.mw(office, `{"state": "closed"}`, "put", "forge/issue", "o/r#1"); err == nil {
		t.Error("an agent wrote what a plugin reports")
	}
	write("commands/go.ts", src("Two."))
	write("tests/bad.ts", `import { test, assert } from "midwatch"; test("bad", () => assert(false));`)
	if _, err := w.mw(office, "", "toolbox", "publish", "the second"); err == nil {
		t.Fatal("published with a failing test")
	}
	if err := os.Remove(filepath.Join(dir, "tests/bad.ts")); err != nil {
		t.Fatal(err)
	}
	w.must(office, "", "toolbox", "publish", "the second")
	if out := w.must(office, "", "toolbox"); !strings.Contains(out, "mw go  Two.") {
		t.Errorf("toolbox = %s", out)
	}
	w.must(office, "", "revert", "toolbox", "1")
	r, err := w.MW(t.Context(), Caller{Fleet: w.fleet, Session: office.session}, []string{"go", "x"}, "", dir)
	if err != nil || r.Tools == nil || r.Tools.Files["commands/go.ts"] != src("One.") {
		t.Fatalf("reply = %+v, %v", r, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "commands/go.ts")); string(b) != src("One.") {
		t.Error("the captain's files were not taken back")
	}
	// A core that starts anew knows the types.
	w.restart(w.Store, w.Home)
	w.must(office, `{"state": "bad"}`, "put", "own/deploy", "1")
}

func TestHandbookAndSettings(t *testing.T) {
	w := newWorld(t)
	w.quiet()
	office := w.agents.of(store.Office)[0]
	w.must(office, "Always run make.", "handbook", "set", "build", "--project", "R", "--for", "crew", "--why", "it failed twice")
	w.agents.scripts[store.Crew] = func(c *conv, _ string) string { c.busy = true; return "" }
	j := w.add("a")
	w.until("running", w.is(j.ID, store.JobRunning))
	if p := w.agents.of(store.Crew)[0].prompts()[0]; !strings.Contains(p, "Always run make.") || strings.Contains(p, "How the captain works") {
		t.Error("the crew's handbook is not the crew's")
	}
	before := w.must(office, "", "handbook", "crew")
	w.must(office, "Do as you like.", "handbook", "set", "crew", "--why", "a try")
	if out := w.must(office, "", "log", "core/handbook", "crew"); !strings.Contains(out, "a try") || !strings.Contains(out, "captain in session") {
		t.Errorf("log = %s", out)
	}
	w.must(office, "", "revert", "handbook", "crew", "1")
	if after := w.must(office, "", "handbook", "crew"); !strings.Contains(after, "Reproduce, then fix the cause") || !strings.Contains(before, "Reproduce, then fix the cause") {
		t.Errorf("after = %s", after)
	}
	for _, bad := range []string{"seats=0", "seats=many", "colour=red", "crew=opus", "secretary=pi/fast"} {
		if _, err := w.mw(office, "", "set", bad); err == nil {
			t.Errorf("%s was taken", bad)
		}
	}
	w.must(office, "", "set", "seats=5", "secretary=codex/gpt-6-luna@low", "--why", "there is room")
	if s, _ := w.Settings(w.fleet.ID); s.Seats != 5 || s.Cycle != 240 {
		t.Errorf("settings = %+v", s)
	}
}

func TestShifts(t *testing.T) {
	now := time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)
	account := func(used float64, resets time.Duration, cards int) store.Account {
		return store.Account{Provider: "codex", Plan: "pro", Cards: cards, Windows: []store.Window{{Name: "7d", Used: used, Resets: store.Stamp(now.Add(resets))}}}
	}
	for want, c := range map[string][2]store.Account{
		"was reset early":          {account(70, 48*time.Hour, 0), account(0, 168*time.Hour, 0)},
		"started again":            {account(70, -time.Hour, 0), account(0, 167*time.Hour, 0)},
		"now resets in":            {account(70, 48*time.Hour, 0), account(70, 20*time.Hour, 0)},
		"is 81% used":              {account(79, 48*time.Hour, 0), account(81, 48*time.Hour, 0)},
		"Your owner has 1 Codex r": {account(70, 48*time.Hour, 0), account(70, 48*time.Hour, 1)},
	} {
		if got := shifts(c[0], c[1], now); len(got) != 1 || !strings.Contains(got[0], want) {
			t.Errorf("%q: %q", want, got)
		}
	}
	if got := shifts(account(70, 48*time.Hour, 1), account(71, 48*time.Hour, 1), now); len(got) != 0 {
		t.Errorf("nothing shifted, but %q", got)
	}
}

func TestQuotaNewsIsMail(t *testing.T) {
	w := newWorld(t)
	w.quiet()
	a := w.quota["codex"]
	a.Windows = []store.Window{{Name: "7d", Used: 0, Resets: store.Stamp(time.Now().Add(168 * time.Hour))}}
	w.quota["codex"] = a
	if err := w.Store.SetSetting("quota.read", ""); err != nil {
		t.Fatal(err)
	}
	w.verdict = func(string) string { return "" }
	w.until("the captain is woken", func() bool { return len(w.agents.of(store.Office)) == 2 })
	if p := w.agents.of(store.Office)[1].prompts()[0]; !strings.Contains(p, "was reset early") {
		t.Errorf("prompt = %s", p)
	}
}
