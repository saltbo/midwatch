package engine

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/saltbo/midwatch/internal/store"
)

// stepQuota reads the accounts, charges the fleets for what their sessions
// used, and tells the captains when the ground shifted.
func (e *Engine) stepQuota(ctx context.Context) error {
	if store.Since(e.Store.Setting("quota.read")) < quotaEvery {
		return nil
	}
	if err := e.Store.SetSetting("quota.read", store.Now()); err != nil {
		return err
	}
	var errs []error
	for _, p := range Providers {
		now, err := e.ReadQuota(ctx, p)
		old, oldErr := store.One[store.Account](e.Store, "WHERE provider = ?", p)
		if oldErr != nil && !errors.Is(oldErr, store.ErrNotFound) {
			return oldErr
		}
		now.Provider, now.Read = p, store.Now()
		if err != nil {
			// The last good reading stays; only the error is new.
			now, now.Error = old, err.Error()
			now.Provider = p
			errs = append(errs, e.Store.SaveAccount(now))
			continue
		}
		errs = append(errs, e.Store.SaveAccount(now), e.charge(p, old, now))
		if oldErr == nil {
			for _, news := range shiftsDetailed(old, now, time.Now()) {
				errs = append(errs, e.quotaNews(p, news))
			}
		}
	}
	return errors.Join(errs...)
}

// charge estimates what each fleet used between two readings. A vendor only
// tells what the whole account used, so all of it is laid on the sessions
// that ran, which counts the user's own use at the time as the fleet's: a
// fleet may stop early, and never late.
func (e *Engine) charge(provider string, old, now store.Account) error {
	was, ok1 := old.Window("7d")
	is, ok2 := now.Window("7d")
	if !ok1 || !ok2 {
		return nil
	}
	used := is.Used - was.Used
	if used < 0 {
		if err := e.Store.Exec("UPDATE allotments SET spent = 0 WHERE provider = ?", provider); err != nil {
			return err
		}
		used = is.Used
	}
	if used == 0 {
		return nil
	}
	ran, err := store.Find[store.Session](e.Store, "WHERE model LIKE ? AND (status = ? OR ended > ?)", provider+"/%", store.SessionRunning, old.Read)
	if err != nil || len(ran) == 0 {
		return err
	}
	for _, s := range ran {
		if err := e.Store.Exec(`INSERT INTO allotments (fleet_id, provider, spent) VALUES (?, ?, ?)
			ON CONFLICT (fleet_id, provider) DO UPDATE SET spent = spent + excluded.spent`, s.FleetID, provider, used/float64(len(ran))); err != nil {
			return err
		}
	}
	return nil
}

// shifts says what changed about an account that a plan made before would not
// expect.
type quotaShift struct {
	news, change, window, resets, fromResets, plan string
	used, fromUsed                                 float64
	cards                                          int
}

func shiftsDetailed(old, now store.Account, at time.Time) []quotaShift {
	var out []quotaShift
	name := title(now.Provider)
	// A change of the whole account is told with how much of its week is used,
	// or of its five hours where it has no week, or with neither.
	measured := func(s quotaShift) quotaShift {
		for _, n := range []string{"7d", "5h"} {
			if w, ok := now.Window(n); ok {
				s.window, s.used, s.resets = n, w.Used, w.Resets
				break
			}
		}
		return s
	}
	if old.Plan != "" && now.Plan != old.Plan {
		out = append(out, measured(quotaShift{change: "plan", plan: now.Plan, news: fmt.Sprintf("%s's plan changed from %s to %s.", name, old.Plan, now.Plan)}))
	}
	if now.Cards > old.Cards {
		out = append(out, measured(quotaShift{change: "cards", cards: now.Cards, news: fmt.Sprintf("Your owner has %s. Each makes %s's limits start again at once, which pays off when a limit is nearly used up and its reset is far away: `mw card` uses one.", cards(now), name)}))
	}
	for _, w := range now.Windows {
		was, ok := old.Window(w.Name)
		if !ok || w.Name == "5h" {
			continue
		}
		due, _ := time.Parse(time.RFC3339, was.Resets)
		next, _ := time.Parse(time.RFC3339, w.Resets)
		left := next.Sub(at).Round(time.Hour)
		switch {
		case w.Used < was.Used-1 && at.Before(due.Add(-10*time.Minute)):
			out = append(out, quotaShift{change: "early_reset", window: w.Name, used: w.Used, fromUsed: was.Used, resets: w.Resets, fromResets: was.Resets, news: fmt.Sprintf("%s's %s limit was reset early: it went from %.0f%% to %.0f%% used, and resets next in %s. There is more room than planned.", name, w.Name, was.Used, w.Used, left)})
		case w.Used < was.Used-1:
			out = append(out, quotaShift{change: "reset", window: w.Name, used: w.Used, resets: w.Resets, news: fmt.Sprintf("%s's %s limit started again: %.0f%% used, next reset in %s.", name, w.Name, w.Used, left)})
		case math.Abs(next.Sub(due).Hours()) > 1:
			out = append(out, quotaShift{change: "reset_time", window: w.Name, used: w.Used, resets: w.Resets, fromResets: was.Resets, news: fmt.Sprintf("%s's %s limit now resets in %s, not when it was going to (%s).", name, w.Name, left, was.Resets)})
		case was.Used < 80 && w.Used >= 80:
			out = append(out, quotaShift{change: "nearly_used", window: w.Name, used: w.Used, resets: w.Resets, news: fmt.Sprintf("%s's %s limit is %.0f%% used, and resets in %s.", name, w.Name, w.Used, left)})
		}
	}
	return out
}

func shifts(old, now store.Account, at time.Time) []string {
	out := make([]string, 0)
	for _, s := range shiftsDetailed(old, now, at) {
		out = append(out, s.news)
	}
	return out
}

func cards(a store.Account) string {
	out := fmt.Sprintf("%d %s reset card(s)", a.Cards, title(a.Provider))
	if a.CardExpires != "" {
		out += ", the first of which expires at " + a.CardExpires
	}
	return out
}

// given returns a reset time, or nothing when the vendor told none: a reading
// then holds nothing, or the zero of the vendor's clock.
func given(stamp string) string {
	if t, err := time.Parse(time.RFC3339, stamp); err != nil || t.Year() < 2000 {
		return ""
	}
	return stamp
}

// payload is what an app makes its subject from. What is not known is left
// out, because an entry with a time that is none is refused as a whole.
func (s quotaShift) payload() map[string]any {
	p := map[string]any{"news": s.news, "change": s.change, "plan": s.plan, "cards": s.cards}
	if s.window != "" {
		p["window"], p["used"], p["from_used"] = s.window, s.used, s.fromUsed
	}
	for name, at := range map[string]string{"resets": s.resets, "from_resets": s.fromResets} {
		if at = given(at); at != "" {
			p[name] = at
		}
	}
	return p
}

// quotaNews posts what changed to every fleet that works.
func (e *Engine) quotaNews(provider string, s quotaShift) error {
	return e.Store.Tx(func(tx *store.Store) error {
		fleets, err := store.Find[store.Fleet](tx, "WHERE paused = 0")
		if err != nil {
			return err
		}
		for _, f := range fleets {
			if _, _, err := tx.Commit(store.Scope{Fleet: f.ID}, store.Actor{Name: "quota"}, store.Put{
				Type: "core/quota", Key: provider, Patch: map[string]any{"provider": provider}, Event: "shifted", Payload: s.payload(), Mail: s.news,
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// Card spends a reset card, and has the account read again at once.
func (e *Engine) Card(ctx context.Context, provider string) error {
	return e.hold(ctx, "card/"+provider, func() error {
		a, err := store.One[store.Account](e.Store, "WHERE provider = ?", provider)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if a.Cards == 0 {
			return fmt.Errorf("there is no reset card for %q", provider)
		}
		// The key stays until the card is spent, so a call that broke off and is
		// made again spends no second one.
		key := "card." + provider
		id := e.Store.Setting(key)
		if id == "" {
			id = rand.Text()
			if err := e.Store.SetSetting(key, id); err != nil {
				return err
			}
		}
		if err := e.UseCard(ctx, provider, id); err != nil {
			return err
		}
		return errors.Join(e.Store.SetSetting(key, ""), e.Store.SetSetting("quota.read", ""))
	})
}

func title(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// room says what keeps a fleet from starting a session on a provider now, or nil.
func (e *Engine) room(f store.Fleet, provider string) (*Wait, error) {
	a, err := store.One[store.Account](e.Store, "WHERE provider = ?", provider)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil // not read yet: the session itself will tell
	}
	if err != nil {
		return nil, err
	}
	if w, ok := a.Window("5h"); ok && w.Used >= 90 && fresh(w) {
		return &Wait{For: WaitHours, Provider: provider, Used: w.Used}, nil
	}
	if w, ok := a.Window("7d"); ok && w.Used >= float64(100-a.Reserve) && fresh(w) {
		return &Wait{For: WaitWeek, Provider: provider, Used: w.Used, Share: a.Reserve}, nil
	}
	l, err := store.One[store.Allotment](e.Store, "WHERE fleet_id = ? AND provider = ?", f.ID, provider)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if l.Share == 0 {
		return &Wait{For: WaitBarred, Provider: provider}, nil
	}
	if l.Spent >= float64(l.Share) {
		return &Wait{For: WaitShare, Provider: provider, Share: l.Share}, nil
	}
	return nil, nil
}

// fresh reports whether a window's reading still holds: past its reset, it
// starts from nothing.
func fresh(w store.Window) bool {
	t, err := time.Parse(time.RFC3339, w.Resets)
	return err != nil || time.Now().Before(t)
}

// pick returns the first model that may be used now, or what each waits for.
func (e *Engine) pick(f store.Fleet, list []store.Model) (store.Model, []Wait, error) {
	r, err := e.Runtime()
	if err != nil {
		return store.Model{}, nil, err
	}
	var waits []Wait
	for _, m := range list {
		if !r.Runs(m.Provider) {
			waits = append(waits, Wait{For: WaitProvider, Provider: m.Provider, Runtime: r.Name()})
			continue
		}
		w, err := e.room(f, m.Provider)
		if err != nil {
			return store.Model{}, nil, err
		}
		if w == nil {
			return m, nil, nil
		}
		waits = append(waits, *w)
	}
	return store.Model{}, waits, nil
}

// limited reports whether a failure says that a limit was reached.
func limited(msg string) bool {
	m := strings.ToLower(msg)
	return strings.Contains(m, "usage limit") || strings.Contains(m, "rate limit") || strings.Contains(m, "hit your limit") || strings.Contains(m, "usage_limit")
}

// SetShare sets how much of a provider's week a fleet may use.
func (e *Engine) SetShare(fleetID int64, provider string, share int) error {
	if share < 0 || share > 100 {
		return errors.New("a share is 0 to 100")
	}
	return e.Store.Exec(`INSERT INTO allotments (fleet_id, provider, share) VALUES (?, ?, ?)
		ON CONFLICT (fleet_id, provider) DO UPDATE SET share = excluded.share`, fleetID, provider, share)
}

// SetReserve sets how much of a provider's week is kept for the user.
func (e *Engine) SetReserve(provider string, reserve int) error {
	if reserve < 0 || reserve > 100 {
		return errors.New("a reserve is 0 to 100")
	}
	return e.Store.Exec("UPDATE accounts SET reserve = ? WHERE provider = ?", reserve, provider)
}
