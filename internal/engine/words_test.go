package engine

import (
	"strings"
	"testing"

	"github.com/saltbo/midwatch/internal/store"
)

// These are the words that agents read and that databases hold. An app knows
// them again whichever version wrote them, so an entry here is never changed.
func TestSaid(t *testing.T) {
	for text, want := range map[string]Reason{
		"it was there before you were":                                                             Before,
		"the secretary could not say: no answer":                                                   Unsaid,
		"the secretary said nothing of it":                                                         Silent,
		"could not be started: no answer":                                                          Unstarted,
		"No session could be started for it: no":                                                   NoSession,
		"Its session broke off for good: no answer":                                                BrokeOff,
		"Its session ended again and again without saying how the job stands. Its last words:\nno": Unreported,
		"Midwatch stopped while it was starting":                                                   Stopped,
		"it left the queue":                                                                        Left,
		"the job is queued now":                                                                    Requeued,
		"the job is cancelled now":                                                                 Cancelled,
		"用户访问不了自己的文件":                                                                              "",
		"":                                                                                         "",
	} {
		got, rest := Said(text)
		if got != want || !strings.HasSuffix(text, rest) || got == "" && rest != text {
			t.Errorf("Said(%q) = %q, %q", text, got, rest)
		}
	}
}

func TestWaits(t *testing.T) {
	w := newWorld(t)
	w.quota["claude"].Windows[0].Used = 99
	w.quiet()
	w.agents.scripts[store.Crew] = func(c *conv, _ string) string { c.busy = true; return "" }
	w.set("seats", 1)
	a := w.add("a", "--model", "codex/x")
	w.until("a begins", w.is(a.ID, store.JobRunning))
	w.set("seats", 2)
	b := w.add("b", "--model", "claude/x")
	c := w.add("c", "--after", "1,2")
	w.tick()
	set, err := w.Settings(w.fleet.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		id   int64
		note string
		want []Wait
	}{
		{b.ID, "Claude's week is 99% used, and 15% is kept for you", []Wait{{For: WaitWeek, Provider: "claude", Used: 99, Share: 15}}},
		{c.ID, "after job 1, which is running", []Wait{{For: WaitJob, Job: a.ID, Status: store.JobRunning}, {For: WaitJob, Job: b.ID, Status: store.JobQueued}}},
	} {
		j := w.job(x.id)
		got, err := w.Waits(w.fleet, set, j)
		if err != nil || len(got) != len(x.want) || got[0] != x.want[0] || got[len(got)-1] != x.want[len(got)-1] {
			t.Errorf("job %d waits for %+v, %v", x.id, got, err)
		}
		if j.Note != x.note {
			t.Errorf("mw says %q of job %d", j.Note, x.id)
		}
	}
	for want, x := range map[string]Wait{
		"Codex's 5-hour limit is 95% used":        {For: WaitHours, Provider: "codex", Used: 95},
		"This fleet may not use Codex":            {For: WaitBarred, Provider: "codex"},
		"This fleet used its 40% of Codex's week": {For: WaitShare, Provider: "codex", Share: 40},
		`t3 has no provider "pi"`:                 {For: WaitProvider, Provider: "pi", Runtime: "t3"},
	} {
		if got := x.text(w.fleet); got != want {
			t.Errorf("mw says %q, and not %q", got, want)
		}
	}
}
