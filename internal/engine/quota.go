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
			for _, news := range shifts(old, now, time.Now()) {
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
func shifts(old, now store.Account, at time.Time) []string {
	var out []string
	name := title(now.Provider)
	if old.Plan != "" && now.Plan != old.Plan {
		out = append(out, fmt.Sprintf("%s's plan changed from %s to %s.", name, old.Plan, now.Plan))
	}
	if now.Cards > old.Cards {
		out = append(out, fmt.Sprintf("Your owner has %s. Each makes %s's limits start again at once, which pays off when a limit is nearly used up and its reset is far away: `mw card` uses one.", cards(now), name))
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
			out = append(out, fmt.Sprintf("%s's %s limit was reset early: it went from %.0f%% to %.0f%% used, and resets next in %s. There is more room than planned.", name, w.Name, was.Used, w.Used, left))
		case w.Used < was.Used-1:
			out = append(out, fmt.Sprintf("%s's %s limit started again: %.0f%% used, next reset in %s.", name, w.Name, w.Used, left))
		case math.Abs(next.Sub(due).Hours()) > 1:
			out = append(out, fmt.Sprintf("%s's %s limit now resets in %s, not when it was going to (%s).", name, w.Name, left, was.Resets))
		case was.Used < 80 && w.Used >= 80:
			out = append(out, fmt.Sprintf("%s's %s limit is %.0f%% used, and resets in %s.", name, w.Name, w.Used, left))
		}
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

// quotaNews posts what changed to every fleet that works.
func (e *Engine) quotaNews(provider, news string) error {
	return e.Store.Tx(func(tx *store.Store) error {
		fleets, err := store.Find[store.Fleet](tx, "WHERE paused = 0")
		if err != nil {
			return err
		}
		for _, f := range fleets {
			if _, _, err := tx.Commit(store.Scope{Fleet: f.ID}, store.Actor{Name: "quota"}, store.Put{
				Type: "core/quota", Key: provider, Patch: map[string]any{"provider": provider}, Event: "shifted", Payload: map[string]any{"news": news}, Mail: news,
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

// room says whether a fleet may start a session on a provider now.
func (e *Engine) room(f store.Fleet, provider string) (bool, string, error) {
	a, err := store.One[store.Account](e.Store, "WHERE provider = ?", provider)
	if errors.Is(err, store.ErrNotFound) {
		return true, "", nil // not read yet: the session itself will tell
	}
	if err != nil {
		return false, "", err
	}
	name := title(provider)
	if w, ok := a.Window("5h"); ok && w.Used >= 90 && fresh(w) {
		return false, fmt.Sprintf(say(f, "%s's 5-hour limit is %.0f%% used", "%s 的 5 小时额度已用 %.0f%%"), name, w.Used), nil
	}
	if w, ok := a.Window("7d"); ok && w.Used >= float64(100-a.Reserve) && fresh(w) {
		return false, fmt.Sprintf(say(f, "%s's week is %.0f%% used, and %d%% is kept for you", "%s 的周额度已用 %.0f%%，其中 %d%% 给你留着"), name, w.Used, a.Reserve), nil
	}
	l, err := store.One[store.Allotment](e.Store, "WHERE fleet_id = ? AND provider = ?", f.ID, provider)
	if errors.Is(err, store.ErrNotFound) {
		return true, "", nil
	}
	if err != nil {
		return false, "", err
	}
	if l.Share == 0 {
		return false, fmt.Sprintf(say(f, "This fleet may not use %s", "这支舰队不能用 %s"), name), nil
	}
	if l.Spent >= float64(l.Share) {
		return false, fmt.Sprintf(say(f, "This fleet used its %d%% of %s's week", "这支舰队用完了自己的 %d%% %s 周额度"), l.Share, name), nil
	}
	return true, "", nil
}

// fresh reports whether a window's reading still holds: past its reset, it
// starts from nothing.
func fresh(w store.Window) bool {
	t, err := time.Parse(time.RFC3339, w.Resets)
	return err != nil || time.Now().Before(t)
}

// pick returns the first model that may be used now, or why none may.
func (e *Engine) pick(f store.Fleet, list []store.Model) (store.Model, string, error) {
	r, err := e.Runtime()
	if err != nil {
		return store.Model{}, "", err
	}
	var why []string
	for _, m := range list {
		if !r.Runs(m.Provider) {
			why = append(why, fmt.Sprintf("%s has no provider %q", r.Name(), m.Provider))
			continue
		}
		ok, no, err := e.room(f, m.Provider)
		if err != nil {
			return store.Model{}, "", err
		}
		if ok {
			return m, "", nil
		}
		why = append(why, no)
	}
	return store.Model{}, strings.Join(why, "; "), nil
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
