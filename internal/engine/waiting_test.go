package engine

import (
	"fmt"
	"strings"
	"testing"

	"github.com/saltbo/midwatch/internal/store"
)

// says checks what status, queue and show job each say of a job in the queue.
func (w *world) says(j store.Job, want, gone string) {
	w.t.Helper()
	line := fmt.Sprintf("%d  queued: %s", j.ID, j.Title)
	for _, args := range [][]string{{"status"}, {"queue"}, {"show", "job", fmt.Sprint(j.ID)}} {
		out := w.must(nil, "", args...)
		if args[0] != "show" { // the line of this job
			_, out, _ = strings.Cut(out, line)
			out, _, _ = strings.Cut(out, "\n")
		} else {
			out, _, _ = strings.Cut(out, "\nBrief:")
		}
		if want != "" && !strings.Contains(out, want) || gone != "" && strings.Contains(out, gone) {
			w.t.Errorf("mw %s says %q of job %d; wanted %q and not %q", args[0], out, j.ID, want, gone)
		}
	}
}

// With every seat taken dispatch writes nothing, and what it wrote before has
// to give way to how things are.
func TestTheAwaitedJobIsToldAsItIsNow(t *testing.T) {
	w := newWorld(t)
	w.quiet()
	w.set("seats", 1)
	w.agents.scripts[store.Crew] = func(c *conv, _ string) string { c.busy = true; return "" }
	b := w.add("b")
	c := w.add("c", "--after", fmt.Sprint(b.ID), "--first")
	w.tick()
	if w.job(b.ID).Status != store.JobRunning {
		t.Fatalf("b = %+v", w.job(b.ID))
	}
	w.says(c, fmt.Sprintf("after job %d, which is running", b.ID), "which is queued")

	d := w.add("d", "--after", fmt.Sprint(b.ID))
	w.says(d, fmt.Sprintf("after job %d, which is running", b.ID), "")

	crew := w.agents.of(store.Crew)[0]
	w.must(crew, "", "stuck", "no way")
	w.agents.scripts[store.Crew] = func(c *conv, _ string) string { c.busy = true; return "" }
	w.says(d, fmt.Sprintf("after job %d, which is stuck", b.ID), "which is running")
}

func TestWhatIsDoneIsAwaitedNoMore(t *testing.T) {
	w := newWorld(t)
	w.quiet()
	w.set("seats", 1)
	w.agents.scripts[store.Crew] = func(c *conv, _ string) string { c.busy = true; return "" }
	a := w.add("a")
	b := w.add("b", "--after", fmt.Sprint(a.ID))
	w.tick()
	w.add("c", "--first")
	w.must(w.agents.of(store.Crew)[0], "", "done", "ok")
	w.says(b, "", "after")
}

func TestQuotaWaitsAreToldAsTheyAreNow(t *testing.T) {
	w := newWorld(t)
	w.quiet()
	w.set("seats", 1)
	w.agents.scripts[store.Crew] = func(c *conv, _ string) string { c.busy = true; return "" }
	week := func(used float64) {
		t.Helper()
		a := w.quota["claude"]
		a.Windows[0].Used, a.Reserve = used, 15
		if err := w.Store.SaveAccount(a); err != nil {
			t.Fatal(err)
		}
	}
	week(99)
	b := w.add("b", "--model", "claude/x")
	w.add("a", "--model", "codex/x")
	w.tick()
	w.says(b, "Claude's week is 99% used", "")

	week(10) // it started again, and no seat is free
	w.says(b, "", "Claude")
	week(90)
	w.says(b, "Claude's week is 90% used", "99%")
	week(10)
	if err := w.SetShare(w.fleet.ID, "claude", 0); err != nil {
		t.Fatal(err)
	}
	w.says(b, "This fleet may not use Claude", "week")
}

func TestWhyASessionDidNotStartIsKept(t *testing.T) {
	w := newWorld(t)
	w.quiet()
	w.agents.down = fmt.Errorf("no answer")
	a := w.add("a")
	_ = w.Tick(t.Context())
	w.Wait()
	w.says(a, "could not be started: no answer", "")
}
