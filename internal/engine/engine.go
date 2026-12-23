// Package engine keeps a fleet working. It schedules sessions and keeps what
// they must not forget: it brings the captain its mail, wakes it when there is
// something to decide, fills free seats from the queue the captain made, and
// remembers. What to do, and how, is decided by the agents.
package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"

	"github.com/saltbo/midwatch/internal/home"
	"github.com/saltbo/midwatch/internal/plugin"
	"github.com/saltbo/midwatch/internal/runtime"
	"github.com/saltbo/midwatch/internal/store"
)

// Engine runs every fleet of this machine.
type Engine struct {
	Store    *store.Store
	Home     home.Dir
	Plugins  map[string]*plugin.Plugin
	Runtimes map[string]runtime.Runtime
	Git      Git
	// Ask puts a question to a model that has no tools, for the secretary.
	Ask func(ctx context.Context, m store.Model, prompt string) (string, error)
	// ReadQuota reads a provider's account.
	ReadQuota func(ctx context.Context, provider string) (store.Account, error)
	// UseCard spends a reset the user was granted, once for a key.
	UseCard func(ctx context.Context, provider, key string) error
	// Self is the midwatch program, which agents call as mw.
	Self string
	Log  *slog.Logger

	mu   sync.Mutex
	busy map[string]bool
	wg   sync.WaitGroup
}

const (
	quotaEvery = 5 * time.Minute
	maxRetries = 2
	limitWait  = 20 * time.Minute
)

// Tests shorten these.
var (
	tickEvery = 2 * time.Second
	settle    = 20 * time.Second // how long a burst of mail is waited out
)

// Declare makes known what may be kept: the types of the core, of the plugins,
// and of each fleet's toolbox.
func (e *Engine) Declare() error {
	for name, t := range coreTypes {
		if err := e.Store.Declare("core/"+name, t); err != nil {
			return err
		}
	}
	for _, p := range e.Plugins {
		for name, t := range p.Types {
			if err := e.Store.Declare(p.Name+"/"+name, t); err != nil {
				return err
			}
		}
	}
	fleets, err := store.Find[store.Fleet](e.Store, "")
	if err != nil {
		return err
	}
	for _, f := range fleets {
		if err := e.declareOwn(f.ID); err != nil {
			e.Log.Error("the types of a toolbox", "fleet", f.Name, "err", err)
		}
	}
	return nil
}

// Recover gives up the sessions that were being started when the core stopped:
// nobody knows whether their runtime has them. It is for a core that knows to be
// the only one.
func (e *Engine) Recover() error {
	ss, err := store.Find[store.Session](e.Store, "WHERE status = ? AND ref = ''", store.SessionRunning)
	if err != nil {
		return err
	}
	for _, s := range ss {
		if err := e.unopened(s, errors.New("Midwatch stopped while it was starting")); err != nil {
			return err
		}
	}
	return nil
}

// Run works until ctx ends.
func (e *Engine) Run(ctx context.Context) error {
	t := time.NewTicker(tickEvery)
	defer t.Stop()
	for {
		if err := e.Tick(ctx); err != nil {
			e.Log.Error("tick", "err", err)
		}
		select {
		case <-t.C:
		case <-ctx.Done():
			e.wg.Wait()
			return nil
		}
	}
}

// Tick starts a step for everything that may have one to take. Steps of
// different things run side by side; two steps of one thing never do.
func (e *Engine) Tick(ctx context.Context) error {
	e.step(ctx, "quota", e.stepQuota)
	fleets, err := store.Find[store.Fleet](e.Store, "")
	if err != nil {
		return err
	}
	for _, f := range fleets {
		e.step(ctx, fmt.Sprintf("chat/%d", f.ID), func(ctx context.Context) error { return e.stepChat(ctx, f.ID) })
		if f.Paused {
			continue
		}
		set, err := e.settings(f.ID)
		if err != nil {
			return err
		}
		conns, err := store.Find[store.Connection](e.Store, "WHERE project_id IN (SELECT id FROM projects WHERE fleet_id = ? AND paused = 0)", f.ID)
		if err != nil {
			return err
		}
		for _, c := range conns {
			if store.Since(c.Polled) >= time.Duration(set.Poll)*time.Minute {
				e.step(ctx, fmt.Sprintf("connection/%d", c.ID), func(ctx context.Context) error { return e.poll(ctx, f.ID, c.ID) })
			}
		}
		wakes, err := store.Find[store.Wake](e.Store, "WHERE fleet_id = ? AND due = 0 AND done = 0", f.ID)
		if err != nil {
			return err
		}
		for _, w := range wakes {
			if w.Command != "" || w.At <= store.Now() {
				e.step(ctx, fmt.Sprintf("wake/%d", w.ID), func(ctx context.Context) error { return e.wait(ctx, w.ID) })
			}
		}
		crew, err := store.Find[store.Session](e.Store, "WHERE fleet_id = ? AND kind = ? AND status IN (?, ?)", f.ID, store.Crew, store.SessionRunning, store.SessionIdle)
		if err != nil {
			return err
		}
		for _, s := range crew {
			e.step(ctx, fmt.Sprintf("crew/%d", s.ID), func(ctx context.Context) error { return e.stepCrew(ctx, s.ID) })
		}
		e.step(ctx, fmt.Sprintf("secretary/%d", f.ID), func(ctx context.Context) error { return e.stepSecretary(ctx, f.ID) })
		e.step(ctx, fmt.Sprintf("office/%d", f.ID), func(ctx context.Context) error { return e.stepOffice(ctx, f.ID) })
		e.step(ctx, fmt.Sprintf("dispatch/%d", f.ID), func(ctx context.Context) error { return e.dispatch(ctx, f.ID) })
	}
	return nil
}

// step runs fn unless a step of the same key still runs.
func (e *Engine) step(ctx context.Context, key string, fn func(context.Context) error) {
	if !e.claim(key) {
		return
	}
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		defer e.release(key)
		defer func() {
			if r := recover(); r != nil {
				e.Log.Error("step panicked", "step", key, "panic", r, "stack", string(debug.Stack()))
			}
		}()
		if err := fn(ctx); err != nil && ctx.Err() == nil {
			e.Log.Error("step", "step", key, "err", err)
		}
	}()
}

func (e *Engine) claim(key string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.busy == nil {
		e.busy = map[string]bool{}
	}
	if e.busy[key] {
		return false
	}
	e.busy[key] = true
	return true
}

func (e *Engine) release(key string) {
	e.mu.Lock()
	delete(e.busy, key)
	e.mu.Unlock()
}

// hold runs fn while no step of key does.
func (e *Engine) hold(ctx context.Context, key string, fn func() error) error {
	for !e.claim(key) {
		select {
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	defer e.release(key)
	return fn()
}

// Wait returns once every step that runs has ended.
func (e *Engine) Wait() { e.wg.Wait() }

// Runtime is the runtime new sessions start in.
func (e *Engine) Runtime() (runtime.Runtime, error) {
	name := or(e.Store.Setting("runtime"), "t3")
	r, ok := e.Runtimes[name]
	if !ok {
		return nil, fmt.Errorf("no runtime called %q", name)
	}
	return r, nil
}

// open starts a session. It is recorded first, because its prompt names the
// tool that speaks for it.
func (e *Engine) open(ctx context.Context, s store.Session, m store.Model, spec func(s store.Session) (runtime.Spec, error)) (store.Session, error) {
	r, err := e.Runtime()
	if err != nil {
		return s, err
	}
	s.Runtime, s.Model, s.Token, s.Status, s.Started = r.Name(), m.String(), token(), store.SessionRunning, store.Now()
	if err := store.Insert(e.Store, &s); err != nil {
		return s, err
	}
	what, err := spec(s)
	if err == nil {
		what.Model = m
		s.Ref, err = r.Start(ctx, what)
	}
	if err != nil {
		s.Status, s.Ended, s.Error = store.SessionFailed, store.Now(), err.Error()
		return s, errors.Join(err, store.Update(e.Store, &s, "status", "ended", "error"))
	}
	return s, store.Update(e.Store, &s, "ref")
}

// tired reports whether a session of a kind could not be started a moment ago,
// so that it is not tried without pause.
func (e *Engine) tired(ctx context.Context, fleet int64, kind string) (bool, error) {
	r, err := e.Runtime()
	if err != nil {
		return true, err
	}
	if err := r.Check(ctx); err != nil {
		return true, err
	}
	s, err := store.One[store.Session](e.Store, "WHERE fleet_id = ? AND kind = ? ORDER BY id DESC", fleet, kind)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return s.Status == store.SessionFailed && s.Ref == "" && store.Since(s.Ended) < time.Minute, err
}

func (e *Engine) runtimeOf(s store.Session) (runtime.Runtime, error) {
	r, ok := e.Runtimes[s.Runtime]
	if !ok {
		return nil, fmt.Errorf("session %d ran in %q, which is not there", s.ID, s.Runtime)
	}
	return r, nil
}

// send continues a session.
func (e *Engine) send(ctx context.Context, s *store.Session, prompt string) error {
	r, err := e.runtimeOf(*s)
	if err != nil {
		return err
	}
	ref, err := r.Send(ctx, s.Ref, prompt)
	if err != nil {
		return err
	}
	s.Ref, s.Status, s.Ended = ref, store.SessionRunning, ""
	return store.Update(e.Store, s, "ref", "status", "ended")
}

// errGaveUp is returned when a session failed for good.
var errGaveUp = errors.New("the session failed")

// look reads how a session stands. It returns true once its turn is over,
// sends the session on when it stumbled, and returns errGaveUp when it
// stumbled too often.
func (e *Engine) look(ctx context.Context, s *store.Session) (reply string, over bool, err error) {
	r, err := e.runtimeOf(*s)
	if err != nil {
		return "", false, err
	}
	st, err := r.State(ctx, s.Ref)
	if err != nil {
		return "", false, err
	}
	if st.Link != s.Link || st.Workdir != s.Workdir {
		s.Link, s.Workdir = st.Link, st.Workdir
		if err := store.Update(e.Store, s, "link", "workdir"); err != nil {
			return "", false, err
		}
	}
	switch st.Status {
	case runtime.Idle:
		s.Status, s.Error, s.Ended = store.SessionIdle, "", store.Now()
		return st.Reply, true, store.Update(e.Store, s, "status", "error", "ended")
	case runtime.NeedsInput:
		if s.Kind == store.Chat { // its owner is there, and can answer where it asks
			return "", false, nil
		}
		return "", false, r.Stop(ctx, s.Ref) // and it goes on below as a turn cut short
	case runtime.Failed:
	default:
		return "", false, nil
	}
	// A limit passes by itself, so it is waited out and not counted.
	if limited(st.Error) {
		if s.Error != st.Error {
			s.Error, s.Ended = st.Error, store.Now()
			return "", false, store.Update(e.Store, s, "error", "ended")
		}
		if store.Since(s.Ended) < limitWait {
			return "", false, nil
		}
		s.Retries--
	}
	s.Error = st.Error
	if s.Retries >= maxRetries {
		s.Status, s.Ended = store.SessionFailed, store.Now()
		return "", false, errors.Join(fmt.Errorf("%w: %s", errGaveUp, s.Error), store.Update(e.Store, s, "status", "ended", "error"))
	}
	s.Retries++
	if err := store.Update(e.Store, s, "retries", "error"); err != nil {
		return "", false, err
	}
	return "", false, e.send(ctx, s, mark+"The last turn ended early. Go on from where it stopped. Nobody sits at this session, so a question to the user in it is never answered.")
}

// mark begins what Midwatch itself says in a session.
const mark = "[Midwatch] "

// transcribe keeps what was said in a session, whatever its runtime forgets.
func (e *Engine) transcribe(ctx context.Context, s store.Session) ([]runtime.Message, error) {
	r, err := e.runtimeOf(s)
	if err != nil {
		return nil, err
	}
	said, err := r.Messages(ctx, s.Ref, 200)
	if err != nil {
		return nil, err
	}
	return said, e.Store.Tx(func(tx *store.Store) error {
		for _, m := range said {
			role := "agent"
			if m.User {
				role = "prompt"
			}
			if err := tx.Exec(`INSERT INTO lines (session_id, ext, role, text, at) VALUES (?, ?, ?, ?, ?) ON CONFLICT (session_id, ext) DO UPDATE SET text = excluded.text WHERE text <> excluded.text`,
				s.ID, m.ID, role, m.Text, store.Now()); err != nil {
				return err
			}
		}
		return nil
	})
}

// notify leaves news for the sessions that run, which hear of it with the
// next answer of their tool, or when their turn ends.
func (e *Engine) notify(tx *store.Store, text, where string, args ...any) error {
	ss, err := store.Find[store.Session](tx, "WHERE status IN ('running', 'idle') AND "+where, args...)
	if err != nil {
		return err
	}
	for _, s := range ss {
		if err := store.Insert(tx, &store.Notice{SessionID: s.ID, Text: text}); err != nil {
			return err
		}
	}
	return nil
}

// notices takes the news a session has not heard.
func (e *Engine) notices(session int64) ([]string, error) {
	ns, err := store.Find[store.Notice](e.Store, "WHERE session_id = ? AND given = 0 ORDER BY id", session)
	if err != nil || len(ns) == 0 {
		return nil, err
	}
	out := make([]string, len(ns))
	for i, n := range ns {
		out[i] = n.Text
	}
	return out, e.Store.Exec("UPDATE notices SET given = 1 WHERE session_id = ? AND id <= ?", session, ns[len(ns)-1].ID)
}

func token() string {
	var b [24]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func or[T comparable](a, b T) T {
	var zero T
	if a == zero {
		return b
	}
	return a
}

// say picks a text for the owner of a fleet, in the language they chose.
func say(f store.Fleet, en, zh string) string {
	if f.Language == "zh" {
		return zh
	}
	return en
}
