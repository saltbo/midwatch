package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/saltbo/midwatch/internal/api"
	"github.com/saltbo/midwatch/internal/engine"
	"github.com/saltbo/midwatch/internal/home"
	"github.com/saltbo/midwatch/internal/store"
)

// arrives has a core read an account twice, and returns the mail a fleet has
// then, as an app receives it.
func arrives(t *testing.T, was, is store.Account) []api.Mail {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	reading := was
	e := &engine.Engine{
		Store: db, Home: home.Dir(t.TempDir()), Log: slog.New(slog.DiscardHandler),
		Ask: func(context.Context, store.Model, string) (string, error) { return "", errors.New("nobody to ask") },
		ReadQuota: func(_ context.Context, p string) (store.Account, error) {
			if p != reading.Provider {
				return store.Account{}, errors.New("not signed in")
			}
			return reading, nil
		},
	}
	if err := e.Declare(); err != nil {
		t.Fatal(err)
	}
	f, err := e.NewFleet("Home", "Keep it well", "en", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, next := range []store.Account{was, is} {
		reading = next
		if err := errors.Join(db.SetSetting("quota.read", ""), e.Tick(t.Context())); err != nil {
			t.Fatal(err)
		}
		e.Wait()
	}
	out, err := (&api.Server{Engine: e, Home: e.Home}).Fleet(f)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(out.Mail)
	if err != nil {
		t.Fatal(err)
	}
	var ms []api.Mail
	if err := json.Unmarshal(raw, &ms); err != nil {
		t.Fatal(err)
	}
	return ms
}

func TestQuotaChangesArriveAsMail(t *testing.T) {
	soon, later := store.Stamp(time.Now().Add(48*time.Hour)), store.Stamp(time.Now().Add(168*time.Hour))
	past := store.Stamp(time.Now().Add(-time.Hour))
	when := func(stamp, layout string) string {
		at, _ := time.Parse(time.RFC3339, stamp)
		return at.Local().Format(layout)
	}
	s, l := when(soon, "Jan 2 15:04"), when(later, "Jan 2 15:04")
	sz, lz := when(soon, "1月2日 15:04"), when(later, "1月2日 15:04")
	// What a reading holds where the vendor gave no time: claude, then codex.
	none, epoch := store.Stamp(time.Time{}), store.Stamp(time.Unix(0, 0))

	w := func(name string, used float64, resets string) store.Window {
		return store.Window{Name: name, Used: used, Resets: resets}
	}
	week := func(used float64, resets string) store.Window { return w("7d", used, resets) }
	on := func(plan string, cards int, windows ...store.Window) store.Account {
		return store.Account{Provider: "codex", Plan: plan, Cards: cards, Windows: windows}
	}
	acc := func(windows ...store.Window) store.Account { return on("plus", 0, windows...) }

	for _, c := range []struct {
		name, change string
		was, is      store.Account
		en, zh       string
	}{
		{"nearly used", "nearly_used", acc(week(70, soon)), acc(week(83, soon)),
			"Codex's week limit is nearly used up: 83% used, next reset " + s, "Codex 的周额度快用完：已用 83%，下次重置 " + sz},
		{"nearly used, no reset time from claude", "nearly_used", acc(week(70, none)), acc(week(83, none)),
			"Codex's week limit is nearly used up: 83% used", "Codex 的周额度快用完：已用 83%"},
		{"nearly used, no reset time from codex", "nearly_used", acc(week(70, epoch)), acc(week(83, epoch)),
			"Codex's week limit is nearly used up: 83% used", "Codex 的周额度快用完：已用 83%"},
		{"nearly used, an empty reset time", "nearly_used", acc(week(70, "")), acc(week(83, "")),
			"Codex's week limit is nearly used up: 83% used", "Codex 的周额度快用完：已用 83%"},
		{"nearly used, a window of thirty days", "nearly_used", acc(w("30d", 70, soon)), acc(w("30d", 83, soon)),
			"Codex's 30d limit is nearly used up: 83% used, next reset " + s, "Codex 的 30d 额度快用完：已用 83%，下次重置 " + sz},
		{"reset early", "early_reset", acc(week(70, soon)), acc(week(0, later)),
			"Codex's week limit reset early: 0% used (was 70%), next reset " + l, "Codex 的周额度提前重置：已用 0%（原来 70%），下次重置 " + lz},
		{"reset early, no new reset time", "early_reset", acc(week(70, soon)), acc(week(0, none)),
			"Codex's week limit reset early: 0% used (was 70%)", "Codex 的周额度提前重置：已用 0%（原来 70%）"},
		{"reset", "reset", acc(week(70, past)), acc(week(0, later)),
			"Codex's week limit started again: 0% used, next reset " + l, "Codex 的周额度到期重新开始：已用 0%，下次重置 " + lz},
		{"reset, no reset time", "reset", acc(week(70, none)), acc(week(0, none)),
			"Codex's week limit started again: 0% used", "Codex 的周额度到期重新开始：已用 0%"},
		{"reset time", "reset_time", acc(week(70, soon)), acc(week(70, later)),
			"Codex's week limit reset time changed: 70% used, next reset " + l, "Codex 的周额度重置时间变了：已用 70%，下次重置 " + lz},
		{"reset time, gone", "reset_time", acc(week(70, soon)), acc(week(70, none)),
			"Codex's week limit reset time changed: 70% used, no new reset time given", "Codex 的周额度重置时间变了：已用 70%，没有给新的时间"},
		{"reset time, first given", "reset_time", acc(week(70, "")), acc(week(70, later)),
			"Codex's week limit reset time changed: 70% used, next reset " + l, "Codex 的周额度重置时间变了：已用 70%，下次重置 " + lz},
		{"cards", "cards", on("plus", 1, week(83, soon)), on("plus", 2, week(83, soon)),
			"Codex has 2 reset cards: week limit 83% used, next reset " + s, "Codex 现在有 2 张重置卡：周额度已用 83%，下次重置 " + sz},
		{"a first card, no reset time", "cards", on("plus", 0, week(83, none)), on("plus", 1, week(83, none)),
			"Codex has 1 reset card: week limit 83% used", "Codex 现在有 1 张重置卡：周额度已用 83%"},
		{"cards, only five hours", "cards", on("plus", 0, w("5h", 40, soon)), on("plus", 2, w("5h", 40, soon)),
			"Codex has 2 reset cards: 5-hour limit 40% used, next reset " + s, "Codex 现在有 2 张重置卡：5 小时额度已用 40%，下次重置 " + sz},
		{"cards, no window", "cards", on("plus", 0), on("plus", 2),
			"Codex has 2 reset cards", "Codex 现在有 2 张重置卡"},
		{"plan", "plan", on("plus", 0, week(83, soon)), on("pro", 0, week(83, soon)),
			"Codex's plan changed to pro: week limit 83% used, next reset " + s, "Codex 的套餐变了：pro，周额度已用 83%，下次重置 " + sz},
		{"plan, no reset time", "plan", on("plus", 0, week(83, none)), on("pro", 0, week(83, none)),
			"Codex's plan changed to pro: week limit 83% used", "Codex 的套餐变了：pro，周额度已用 83%"},
		{"plan, only five hours", "plan", on("plus", 0, w("5h", 40, soon)), on("pro", 0, w("5h", 40, soon)),
			"Codex's plan changed to pro: 5-hour limit 40% used, next reset " + s, "Codex 的套餐变了：pro，5 小时额度已用 40%，下次重置 " + sz},
		{"plan, no window", "plan", on("plus", 0), on("pro", 0),
			"Codex's plan changed to pro", "Codex 的套餐变了：pro"},
		{"plan, no longer told", "plan", on("plus", 0), on("", 0),
			"Codex's plan changed", "Codex 的套餐变了"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ms := arrives(t, c.was, c.is)
			if len(ms) != 1 || ms[0].Entry == nil {
				t.Fatalf("mail = %+v", ms)
			}
			if got := ms[0].Entry.Payload["change"]; got != c.change {
				t.Errorf("change = %v", got)
			}
			// An agent reads the sentence, not what the app makes of the entry.
			if got := ms[0].Entry.Payload["news"]; ms[0].Subject == "" || ms[0].Subject != got {
				t.Errorf("an agent reads %q, and the news is %q", ms[0].Subject, got)
			}
			for lang, want := range map[string]string{"en": c.en, "zh": c.zh} {
				got := New(nil, lang).subject(&api.State{}, ms[0])
				t.Log(got)
				if got != want {
					t.Errorf("%s: %q, want %q", lang, got, want)
				}
			}
		})
	}
}

// No change of a 5-hour limit is sent today, so these entries are made up: the
// subject has its words for one all the same.
func TestSubjectsOfFiveHours(t *testing.T) {
	for change, want := range map[string][2]string{
		"early_reset": {"Claude's 5-hour limit reset early: 83% used (was 90%)", "Claude 的 5 小时额度提前重置：已用 83%（原来 90%）"},
		"reset":       {"Claude's 5-hour limit started again: 83% used", "Claude 的 5 小时额度到期重新开始：已用 83%"},
		"reset_time":  {"Claude's 5-hour limit reset time changed: 83% used, no new reset time given", "Claude 的 5 小时额度重置时间变了：已用 83%，没有给新的时间"},
		"nearly_used": {"Claude's 5-hour limit is nearly used up: 83% used", "Claude 的 5 小时额度快用完：已用 83%"},
	} {
		d := map[string]any{"change": change, "window": "5h", "used": 83.0, "from_used": 90.0}
		for i, lang := range []string{"en", "zh"} {
			got := New(nil, lang).quotaSubject("Claude", d)
			t.Log(got)
			if got != want[i] {
				t.Errorf("%s: %q, want %q", change, got, want[i])
			}
		}
	}
}
