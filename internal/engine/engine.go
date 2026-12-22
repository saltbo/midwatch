// Package engine is what keeps a fleet working: it reads what sources report,
// opens the sessions that judge, build, review and verify, and carries each
// task from its brief to seen working. Programs decide here what programs can
// decide; agents are asked only for judgment.
package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/saltbo/midwatch/internal/home"
	"github.com/saltbo/midwatch/internal/plugin"
	"github.com/saltbo/midwatch/internal/runtime"
	"github.com/saltbo/midwatch/internal/store"
)

// Forge is a plugin that watches repositories and acts on them.
type Forge interface {
	Poll(ctx context.Context, repo, trunk, cursor string) (plugin.Polled, error)
	Do(ctx context.Context, action string, args, into any) error
}

// Engine runs every fleet of this machine.
type Engine struct {
	Store    *store.Store
	Home     home.Dir
	Forge    Forge
	Runtimes map[string]runtime.Runtime
	Git      Git
	// ReadQuota reads a provider's account.
	ReadQuota func(ctx context.Context, provider string) (store.Account, error)
	// UseCard spends a reset the user was granted, once for a key.
	UseCard func(ctx context.Context, provider, key string) error
	// Self is the midwatch program, which captains call.
	Self string
	Log  *slog.Logger

	mu    sync.Mutex
	busy  map[string]bool
	wg    sync.WaitGroup
	sends sync.Mutex // one dispatch at a time counts what runs
}

const (
	tickEvery   = 3 * time.Second
	quotaEvery  = 5 * time.Minute
	maxRetries  = 2
	limitWait   = 20 * time.Minute
	triageBatch = 8
)

// Tests shorten these.
var (
	pullEvery   = 45 * time.Second
	eventSettle = 20 * time.Second
)

// Run works until ctx ends.
func (e *Engine) Run(ctx context.Context) error {
	fleets, err := store.Find[store.Fleet](e.Store, "")
	if err != nil {
		return err
	}
	for _, f := range fleets { // a new version may tell its captains more
		if _, err := e.quarters(f); err != nil {
			return err
		}
	}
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
		e.step(ctx, fmt.Sprintf("fleet/%d", f.ID), func(ctx context.Context) error { return e.stepCaptain(ctx, f.ID) })
		if f.Paused {
			continue
		}
		projects, err := store.Find[store.Project](e.Store, "WHERE fleet_id = ? AND paused = 0", f.ID)
		if err != nil {
			return err
		}
		for _, p := range projects {
			repos, err := store.Find[store.Repo](e.Store, "WHERE project_id = ?", p.ID)
			if err != nil {
				return err
			}
			for _, r := range repos {
				e.step(ctx, fmt.Sprintf("repo/%d", r.ID), func(ctx context.Context) error { return e.stepRepo(ctx, r.ID) })
			}
			e.step(ctx, fmt.Sprintf("project/%d", p.ID), func(ctx context.Context) error { return e.stepTriage(ctx, p.ID) })
			tasks, err := store.Find[store.Task](e.Store, "WHERE project_id = ? AND status NOT IN (?, ?, ?, ?)", p.ID, store.TaskDone, store.TaskCancelled, store.TaskQueued, store.TaskBlocked)
			if err != nil {
				return err
			}
			for _, t := range tasks {
				e.step(ctx, taskKey(t.ID), func(ctx context.Context) error { return e.stepTask(ctx, t.ID) })
			}
		}
		e.step(ctx, fmt.Sprintf("dispatch/%d", f.ID), func(ctx context.Context) error { return e.dispatch(ctx, f.ID) })
	}
	return nil
}

func taskKey(id int64) string { return fmt.Sprintf("task/%d", id) }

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

// hold runs fn while no step of key does, for what a person or a captain asks.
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
	name := e.Store.Setting("runtime")
	if name == "" {
		name = "t3"
	}
	r, ok := e.Runtimes[name]
	if !ok {
		return nil, fmt.Errorf("no runtime called %q", name)
	}
	return r, nil
}

// models are what each kind of session runs on, unless a setting says otherwise.
var models = map[string]map[string]store.Model{
	"claude": {
		"":            {Provider: "claude", Model: "claude-opus-5-6", Effort: "high"},
		store.Captain: {Provider: "claude", Model: "claude-opus-5-6", Effort: "medium"},
		store.Triage:  {Provider: "claude", Model: "claude-opus-5-6", Effort: "medium"},
		store.Verify:  {Provider: "claude", Model: "claude-sonnet-5-6", Effort: "medium"},
	},
	"codex": {"": {Provider: "codex", Model: "gpt-6.2-sol", Effort: "high"}},
}

func (e *Engine) model(provider, kind string) store.Model {
	m, ok := models[provider][kind]
	if !ok {
		m = models[provider][""]
	}
	if v := e.Store.Setting("model." + provider); v != "" {
		m.Model = v
	}
	return m
}

// open starts a session and records it.
func (e *Engine) open(ctx context.Context, s store.Session, spec runtime.Spec) (store.Session, error) {
	r, err := e.Runtime()
	if err != nil {
		return s, err
	}
	ref, err := r.Start(ctx, spec)
	if err != nil {
		return s, err
	}
	s.Runtime, s.Provider, s.Model, s.Ref = r.Name(), spec.Model.Provider, spec.Model.Model, ref
	s.Status, s.Started = store.SessionRunning, store.Now()
	return s, store.Insert(e.Store, &s)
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
	s.Ref, s.Status, s.Error, s.Ended = ref, store.SessionRunning, "", ""
	return store.Update(e.Store, s)
}

// errGaveUp is returned when a session failed for good.
var errGaveUp = errors.New("the session failed")

// look reads how a session stands. It returns ok once the turn ended with an
// answer that check accepts, sends the session on when it stumbled, and
// returns errGaveUp when it stumbled too often.
func (e *Engine) look(ctx context.Context, s *store.Session, check func(reply string) error) (st runtime.State, ok bool, err error) {
	r, err := e.runtimeOf(*s)
	if err != nil {
		return st, false, err
	}
	if st, err = r.State(ctx, s.Ref); err != nil {
		return st, false, err
	}
	if st.Link != s.Link {
		s.Link = st.Link
		if err := store.Update(e.Store, s, "link"); err != nil {
			return st, false, err
		}
	}
	var say string
	switch st.Status {
	case runtime.Idle:
		if err := check(st.Reply); err == nil {
			s.Status, s.Error, s.Retries, s.Ended = store.SessionIdle, "", 0, store.Now()
			return st, true, store.Update(e.Store, s)
		} else {
			s.Error = err.Error()
			say = "Midwatch could not use your last reply: " + err.Error() + ". Reply again, ending with the JSON object you were asked for."
		}
	case runtime.Failed:
		// A limit passes by itself, so it is waited out and not counted.
		if limited(st.Error) {
			if s.Error != st.Error {
				s.Error, s.Ended = st.Error, store.Now()
				return st, false, store.Update(e.Store, s)
			}
			if store.Since(s.Ended) < limitWait {
				return st, false, nil
			}
			s.Retries--
		}
		s.Error = st.Error
		say = "The last turn ended early. Continue where it stopped, and finish as you were asked."
	default:
		return st, false, nil
	}
	if s.Retries >= maxRetries {
		s.Status, s.Ended = store.SessionFailed, store.Now()
		return st, false, errors.Join(fmt.Errorf("%w: %s", errGaveUp, s.Error), store.Update(e.Store, s))
	}
	s.Retries++
	why := s.Error
	if err := e.send(ctx, s, say); err != nil {
		return st, false, err
	}
	s.Error = why
	return st, false, store.Update(e.Store, s, "error")
}

// context is what every session of a project is given.
type projectContext struct {
	fleet   store.Fleet
	project store.Project
	repos   []store.Repo
	records []store.Record
}

func (e *Engine) context(projectID int64) (c projectContext, err error) {
	if c.project, err = store.Get[store.Project](e.Store, projectID); err != nil {
		return c, err
	}
	if c.fleet, err = store.Get[store.Fleet](e.Store, c.project.FleetID); err != nil {
		return c, err
	}
	if c.repos, err = store.Find[store.Repo](e.Store, "WHERE project_id = ? ORDER BY id", projectID); err != nil {
		return c, err
	}
	c.records, err = store.Find[store.Record](e.Store, "WHERE project_id = ? ORDER BY id DESC LIMIT 60", projectID)
	slices.Reverse(c.records)
	return c, err
}

func (e *Engine) record(projectID, taskID int64, kind, text string) error {
	if text == "" {
		return nil
	}
	return store.Insert(e.Store, &store.Record{ProjectID: projectID, TaskID: taskID, Kind: kind, Text: text, Created: store.Now()})
}

func token() string {
	var b [24]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// say picks a text for the owner of a fleet, in the language they chose.
func say(f store.Fleet, en, zh string) string {
	if f.Language == "zh" {
		return zh
	}
	return en
}
