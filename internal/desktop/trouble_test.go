package desktop

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/saltbo/midwatch/internal/api"
	"github.com/saltbo/midwatch/internal/launch"
)

var (
	newer = launch.Failure{Reason: launch.Newer, Error: "the database is from a newer Midwatch (version 9, this one knows 1)"}
	full  = launch.Failure{Reason: launch.Backup, Cause: launch.Full, Error: "backup before migration from version 1: sqlite3: database or disk is full"}
	other = launch.Failure{Error: "plugin github: line 3: unexpected token"}
)

// machine is a core and the system under it, in a time of its own.
type machine struct {
	mu      sync.Mutex
	now     time.Time
	run     launch.Run
	call    error // what the core answers; nil is a state
	version string
	repairs int
	repair  func() error // with mu held
	blocked launch.Failure
	main    sync.Mutex // the main thread, which alone may touch what shows
}

func (m *machine) set(fn func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	fn()
}

func (m *machine) Call(ctx context.Context, _ string, _, into any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.call == nil {
		*into.(*api.State) = api.State{Rev: 1, Version: m.version}
	}
	return m.call
}

func follow(t *testing.T, m *machine, version string) *App {
	t.Helper()
	a := New(m, "zh")
	a.Version = version
	a.Post = func(f func()) { m.main.Lock(); defer m.main.Unlock(); f() }
	m.now = time.Now()
	a.pause = time.Millisecond
	a.now = func() time.Time { m.mu.Lock(); defer m.mu.Unlock(); m.now = m.now.Add(time.Second); return m.now }
	a.Run = func() launch.Run { m.mu.Lock(); defer m.mu.Unlock(); return m.run }
	a.Repair = func(context.Context) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.repairs++
		if m.repair == nil {
			return nil
		}
		return m.repair()
	}
	a.Explain = func(err error) launch.Failure {
		if err != nil {
			return launch.Failure{Error: err.Error()}
		}
		return m.blocked
	}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); a.Follow(ctx) }()
	t.Cleanup(func() { stop(); <-done })
	return a
}

func shows(t *testing.T, a *App, want Trouble) {
	t.Helper()
	var got Trouble
	for range 3000 {
		if a.Post(func() { got = a.Trouble.Peek() }); got == want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("it shows %+v, and not %+v", got, want)
}

// again clicks the button, which takes away what it was about.
func again(t *testing.T, a *App) {
	t.Helper()
	a.Post(func() {
		if a.repair(); a.Trouble.Peek().bad() {
			t.Errorf("the old error stays after the click: %+v", a.Trouble.Peek())
		}
	})
}

func TestFollowShowsWhyAndRecovers(t *testing.T) {
	m := &machine{call: api.ErrNotRunning, version: "1"}
	// What the run of yesterday died of is not the trouble of now.
	m.run = launch.Run{ID: "old", State: launch.Failed, Failure: other}
	m.repair = func() error {
		m.run = launch.Run{ID: "one", State: launch.Failed, Failure: newer}
		return nil
	}
	a := follow(t, m, "")
	shows(t, a, Trouble{failed, newer})
	m.set(func() {
		if m.repairs != 1 {
			t.Errorf("a core that said why was started %d times", m.repairs)
		}
		m.repair = func() error {
			m.run = launch.Run{ID: "two", State: launch.Up, Alive: true}
			m.call = nil
			return nil
		}
	})
	again(t, a)
	shows(t, a, Trouble{})
}

func TestFollowGivesUpOnWhatDoesNotStart(t *testing.T) {
	m := &machine{call: api.ErrNotRunning}
	a := follow(t, m, "")
	shows(t, a, Trouble{Kind: lost})
	m.set(func() {
		if m.repairs != maxRepairs {
			t.Errorf("started %d times", m.repairs)
		}
		m.repair = func() error { return errors.New("it is disabled") }
	})
	again(t, a)
	shows(t, a, Trouble{failed, launch.Failure{Error: "it is disabled"}})
	m.set(func() { m.repair = func() error { return ErrByHand } })
	again(t, a)
	shows(t, a, Trouble{Kind: byHand})
}

func TestFollowReplacesTheCoreOfBefore(t *testing.T) {
	m := &machine{version: "1", run: launch.Run{ID: "one", State: launch.Up, Alive: true}}
	m.repair = func() error { return errors.New("no") }
	a := follow(t, m, "2")
	// It could not be replaced: it is used as it is, and the app says why.
	shows(t, a, Trouble{failed, launch.Failure{Error: "no"}})
	a.Post(func() {
		if a.State.Peek() == nil {
			t.Error("the core of before is not used")
		}
	})
	m.set(func() { m.repair = func() error { m.version = "2"; return nil } })
	again(t, a)
	shows(t, a, Trouble{})
}

func TestJudge(t *testing.T) {
	start := time.Now()
	at := func(s int) time.Time { return start.Add(time.Duration(s) * time.Second) }
	run := func(id, state string, began int, f launch.Failure) launch.Run {
		return launch.Run{ID: id, Began: at(began), State: state, Failure: f, Alive: state == launch.Starting}
	}
	dead := func(r launch.Run) launch.Run { r.Alive = false; return r }
	down, cut := api.ErrNotRunning, errors.New("EOF")
	fine := func(error) launch.Failure { return launch.Failure{} }
	noRoom := func(err error) launch.Failure {
		if err != nil {
			t.Error("asked to explain ", err)
		}
		return launch.Failure{Reason: launch.Write, Cause: launch.Full}
	}
	type step struct {
		at     int
		run    launch.Run
		call   error
		want   Trouble
		repair bool
	}
	calm := Trouble{Kind: starting}
	for _, x := range []struct {
		name    string
		o       outage
		explain func(error) launch.Failure
		steps   []step
	}{
		{"a slow start, and a long update", outage{repairs: 1, repaired: at(0)}, fine, []step{
			{0, launch.Run{}, down, calm, false},
			{1, run("a", launch.Starting, 1, launch.Failure{}), down, calm, false},
			{40, run("a", launch.Starting, 1, launch.Failure{}), down, calm, false},
			{90, run("a", launch.Starting, 1, launch.Failure{}), down, Trouble{Kind: slow}, false},
		}},
		{"a core that starts is not started again", outage{}, fine, []step{
			{0, run("a", launch.Starting, -8, launch.Failure{}), down, calm, false},
		}},
		{"the system tries again and again, until it works", outage{repairs: 1, repaired: at(0)}, fine, []step{
			{1, run("a", launch.Failed, 0, full), down, Trouble{failed, full}, false},
			{10, run("b", launch.Starting, 10, launch.Failure{}), down, Trouble{failed, full}, false},
			{11, run("b", launch.Failed, 10, newer), down, Trouble{failed, newer}, false},
			{20, run("c", launch.Starting, 20, launch.Failure{}), down, Trouble{failed, newer}, false},
			{25, run("c", launch.Starting, 20, launch.Failure{}), down, calm, false},
		}},
		{"the error of an earlier run", outage{before: standing(run("a", launch.Failed, -100, other)), repairs: 1, repaired: at(0)}, fine, []step{
			{0, run("a", launch.Failed, -100, other), down, calm, false},
			{14, run("a", launch.Failed, -100, other), down, calm, false},
			{16, run("a", launch.Failed, -100, other), down, calm, true},
		}},
		{"a run that was ended for the next", outage{repairs: 1, repaired: at(0)}, fine, []step{
			{0, dead(run("a", launch.Starting, -1, launch.Failure{})), down, calm, false},
			{1, run("b", launch.Starting, 1, launch.Failure{}), down, calm, false},
		}},
		{"a run that died without a word", outage{repairs: 1, repaired: at(0)}, noRoom, []step{
			{0, dead(run("a", launch.Starting, 0, launch.Failure{})), down, calm, false},
			{5, dead(run("a", launch.Starting, 0, launch.Failure{})), down, Trouble{failed, launch.Failure{Reason: launch.Write, Cause: launch.Full}}, false},
		}},
		{"a cut connection", outage{}, fine, []step{
			{0, run("a", launch.Up, -900, launch.Failure{}), cut, calm, false},
			{1, run("a", launch.Up, -900, launch.Failure{}), cut, calm, false},
			{6, run("a", launch.Up, -900, launch.Failure{}), cut, Trouble{lost, launch.Failure{Error: "EOF"}}, false},
		}},
		{"nothing helps, and the core is silent", outage{repairs: maxRepairs, repaired: at(0)}, noRoom, []step{
			{5, launch.Run{}, down, calm, false},
			{16, launch.Run{}, down, Trouble{failed, launch.Failure{Reason: launch.Write, Cause: launch.Full}}, false},
		}},
		{"the disk is so full that no record could be made", outage{repairs: 1, repaired: at(0)}, noRoom, []step{
			{5, launch.Run{}, down, calm, false},
			{16, launch.Run{}, down, Trouble{failed, launch.Failure{Reason: launch.Write, Cause: launch.Full}}, false},
		}},
		{"nothing is found out", outage{repairs: maxRepairs, repaired: at(0)}, fine, []step{
			{16, launch.Run{}, down, Trouble{Kind: lost}, false},
		}},
		{"a clock that was set back", outage{repairs: 1, repaired: at(0), shown: Trouble{failed, full}}, fine, []step{
			{1, run("b", launch.Starting, 3600, launch.Failure{}), down, calm, false},
		}},
	} {
		o := x.o
		for i, s := range x.steps {
			got, repair := o.judge(at(s.at), s.run, s.call, x.explain)
			if repair != s.repair || !repair && got != s.want {
				t.Errorf("%s, step %d: %+v, %v", x.name, i+1, got, repair)
			}
		}
	}
}

func TestTroubleInBothLanguages(t *testing.T) {
	readOnly := launch.Failure{Reason: launch.Backup, Cause: launch.ReadOnly, Error: "backup before migration from version 1: mkdir: permission denied"}
	const log = "/Users/ann/.midwatch/midwatch.log"
	for _, x := range []struct {
		name   string
		t      Trouble
		en, zh []string
		button bool
	}{
		{"starting", Trouble{Kind: starting}, nil, nil, false},
		{"slow", Trouble{Kind: slow}, []string{"still starting", "some minutes", log}, []string{"还在启动", "几分钟", log}, true},
		{"newer", Trouble{failed, newer}, []string{"from a newer Midwatch", "still there", "go back to the newer one"}, []string{"来自更新版本", "数据都还在", "换回较新的应用"}, true},
		{"backup-full", Trouble{failed, full}, []string{"disk is too full", "not touched", "Free some space", "Start it again"}, []string{"磁盘满了", "原来的数据没有动", "腾出一些空间", "再点“重新启动”"}, true},
		{"backup-readonly", Trouble{failed, readOnly}, []string{"read-only", "not touched", "write in /Users/ann/.midwatch,"}, []string{"只读", "原来的数据没有动", "可以写入 /Users/ann/.midwatch，"}, true},
		{"backup-other", Trouble{failed, launch.Failure{Reason: launch.Backup, Error: "integrity check: x"}}, []string{"could not be backed up", "not touched", "integrity check: x", log}, []string{"备份没有做成", "没有动", "integrity check: x", log}, true},
		{"write-full", Trouble{lost, launch.Failure{Reason: launch.Write, Cause: launch.Full}}, []string{"disk is full", "still there"}, []string{"磁盘满了", "数据还在"}, true},
		{"write-readonly", Trouble{failed, launch.Failure{Reason: launch.Write, Cause: launch.ReadOnly}}, []string{"read-only", "not touched"}, []string{"只读", "没有动"}, true},
		{"other", Trouble{failed, other}, []string{"could not start", other.Error, log}, []string{"没能启动", other.Error, log}, true},
		{"lost", Trouble{Kind: lost}, []string{"does not answer", log}, []string{"没有响应", log}, true},
		{"by-hand", Trouble{Kind: byHand}, []string{"run midwatch serve"}, []string{"运行 midwatch serve"}, true},
	} {
		for _, face := range []string{"page", "banner"} {
			st := scene()
			if face == "page" {
				st = nil
			}
			a, _, tt := open(t, st)
			a.Folder, a.Log = "/Users/ann/.midwatch", log
			a.Trouble.Set(x.t)
			for _, l := range []struct {
				lang, button string
				want         []string
			}{{"zh", "重新启动", x.zh}, {"en", "Start it again", x.en}} { // the language changes under it
				a.Lang.Set(l.lang)
				tt.Advance(time.Second)
				all := strings.Join(tt.Texts(), "|")
				for _, w := range l.want {
					if !strings.Contains(all, w) {
						t.Errorf("%s, %s in %s does not show %q: %q", x.name, face, l.lang, w, all)
					}
				}
				if tt.HasText(l.button) != x.button {
					t.Errorf("%s, %s in %s: the button is wrong", x.name, face, l.lang)
				}
				shoot(t, tt, "trouble-"+x.name+"-"+face+"-"+l.lang)
			}
			if x.button {
				click(t, tt, "Start it again")
				if a.Trouble.Peek().bad() || len(a.again) != 1 {
					t.Errorf("%s, %s: the button does nothing", x.name, face)
				}
			}
			a.Trouble.Set(Trouble{})
			tt.Advance(time.Second)
			if all := strings.Join(tt.Texts(), "|"); x.en != nil && strings.Contains(all, x.en[0]) {
				t.Errorf("%s, %s: it stays when all is well: %q", x.name, face, all)
			}
		}
	}
}
