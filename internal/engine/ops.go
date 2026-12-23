package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/saltbo/midwatch/internal/store"
	"github.com/saltbo/midwatch/internal/toolbox"
)

// Providers are the providers whose accounts Midwatch reads, and which it can
// begin with.
var Providers = []string{"claude", "codex"}

// NewFleet creates a fleet and its captain. Providers are those the user has.
func (e *Engine) NewFleet(name, goal, lang string, providers []string) (f store.Fleet, err error) {
	f = store.Fleet{Name: strings.TrimSpace(name), Goal: strings.TrimSpace(goal), Language: or(lang, "en"), Created: store.Now()}
	if f.Name == "" {
		return f, errors.New("a fleet needs a name")
	}
	if len(providers) == 0 {
		providers = Providers
	}
	return f, e.Store.Tx(func(tx *store.Store) error {
		if err := store.Insert(tx, &f); err != nil {
			return err
		}
		if _, _, err := tx.Commit(store.Scope{Fleet: f.ID}, store.Actor{Name: "midwatch"}, store.Put{Type: "core/settings", Key: settingsKey, Patch: fields(defaults(providers))}); err != nil {
			return err
		}
		if err := seed(tx, f.ID); err != nil {
			return err
		}
		return store.Insert(tx, &store.Message{FleetID: f.ID, Role: store.RoleCaptain, Created: store.Now(), Text: say(f,
			"I am your captain. Connect a repository, and I will get to know it, set up how we work, and start on what is open. Tell me here what the project is for and what must never happen. You can talk to me at any time, also while I work.",
			"我是你的舰长。接上一个仓库，我会先熟悉它，定好做事的方法，然后开始处理现在开着的事情。这个项目是为了什么、哪些事绝对不能发生，直接在这里告诉我。我在干活的时候你也随时可以找我说话。")})
	})
}

// SetFleet changes a fleet's name, goal or language, or pauses it.
func (e *Engine) SetFleet(f store.Fleet) error {
	if strings.TrimSpace(f.Name) == "" {
		return errors.New("a fleet needs a name")
	}
	return store.Update(e.Store, &f, "name", "goal", "language", "paused")
}

// Project returns a fleet's project by name.
func (e *Engine) Project(fleetID int64, name string) (store.Project, error) {
	p, err := store.One[store.Project](e.Store, "WHERE fleet_id = ? AND name = ? COLLATE NOCASE", fleetID, name)
	if errors.Is(err, store.ErrNotFound) {
		all, err := store.Find[store.Project](e.Store, "WHERE fleet_id = ?", fleetID)
		names := make([]string, len(all))
		for i, x := range all {
			names[i] = x.Name
		}
		return p, errors.Join(err, fmt.Errorf("there is no project %q; there are: %s", name, strings.Join(names, ", ")))
	}
	return p, err
}

// Target is something to connect: a plugin's name, and what it is pointed at.
type Target struct {
	Plugin string `json:"plugin"`
	Target string `json:"target"`
}

// NewProject puts a project in a fleet's care.
func (e *Engine) NewProject(ctx context.Context, fleetID int64, name, goal string, targets []Target) (store.Project, error) {
	p := store.Project{FleetID: fleetID, Name: strings.TrimSpace(name), Goal: strings.TrimSpace(goal), Created: store.Now()}
	if p.Name == "" {
		return p, errors.New("a project needs a name")
	}
	if _, err := store.One[store.Project](e.Store, "WHERE fleet_id = ? AND name = ? COLLATE NOCASE", fleetID, p.Name); err == nil {
		return p, fmt.Errorf("this fleet already has a project called %q", p.Name)
	}
	// Everything is checked before anything is kept.
	var conns []store.Connection
	for _, t := range targets {
		c, err := e.connection(ctx, t)
		if err != nil {
			return p, err
		}
		conns = append(conns, c)
	}
	return p, e.Store.Tx(func(tx *store.Store) error {
		if err := store.Insert(tx, &p); err != nil {
			return err
		}
		for _, c := range conns {
			c.ProjectID = p.ID
			if err := addConnection(tx, c); err != nil {
				return err
			}
		}
		return nil
	})
}

func (e *Engine) connection(ctx context.Context, t Target) (store.Connection, error) {
	p, ok := e.Plugins[or(t.Plugin, "github")]
	if !ok {
		return store.Connection{}, fmt.Errorf("there is no plugin %q", t.Plugin)
	}
	got, err := p.Connect(ctx, t.Target)
	if err != nil {
		return store.Connection{}, err
	}
	return store.Connection{Plugin: p.Name, Target: or(got.Target, t.Target), Facts: got.Facts, Clone: got.Clone, Trunk: got.Trunk}, nil
}

// Connect adds a connection to a project.
func (e *Engine) Connect(ctx context.Context, projectID int64, t Target) error {
	c, err := e.connection(ctx, t)
	if err != nil {
		return err
	}
	c.ProjectID = projectID
	if _, err := store.One[store.Connection](e.Store, "WHERE project_id = ? AND plugin = ? AND target = ?", projectID, c.Plugin, c.Target); err == nil {
		return fmt.Errorf("%s is connected already", c.Target)
	}
	return e.Store.Tx(func(tx *store.Store) error { return addConnection(tx, c) })
}

// lastConnection is the setting with the highest number that a connection of a
// removed project had.
const lastConnection = "connection.last"

// addConnection keeps a new connection under a number that none had before.
// The database would give the number of a removed one again, and with it the
// folder where that one may have left clones that are not its own.
func addConnection(tx *store.Store, c store.Connection) error {
	if err := store.Insert(tx, &c); err != nil {
		return err
	}
	last, err := removedConnections(tx)
	if err != nil || c.ID > last {
		return err
	}
	return tx.Exec("UPDATE connections SET id = ? WHERE id = ?", last+1, c.ID)
}

func removedConnections(tx *store.Store) (last int64, err error) {
	if v := tx.Setting(lastConnection); v != "" {
		last, err = strconv.ParseInt(v, 10, 64)
	}
	return last, err
}

// SetProject changes a project's name or goal, or pauses it.
func (e *Engine) SetProject(p store.Project) error {
	if strings.TrimSpace(p.Name) == "" {
		return errors.New("a project needs a name")
	}
	return store.Update(e.Store, &p, "name", "goal", "paused")
}

// RemoveProject takes a project out of the fleet's care: its sessions stop and
// its records and its own clones go. What is outside stays as it is, and so do
// clones of others in the same folders.
func (e *Engine) RemoveProject(ctx context.Context, id int64) error {
	p, err := store.Get[store.Project](e.Store, id)
	if err != nil {
		return err
	}
	p.Paused = true // so that nothing begins anew
	if err := store.Update(e.Store, &p, "paused"); err != nil {
		return err
	}
	return e.hold(ctx, fmt.Sprintf("dispatch/%d", p.FleetID), func() error {
		crew, err := store.Find[store.Session](e.Store, "WHERE project_id = ? AND kind = 'crew' AND status IN ('running', 'idle')", id)
		if err != nil {
			return err
		}
		if err := e.Store.Exec("UPDATE jobs SET status = 'cancelled' WHERE project_id = ? AND status <> 'done'", id); err != nil {
			return err
		}
		for _, s := range crew {
			if err := e.hold(ctx, fmt.Sprintf("crew/%d", s.ID), func() error { return e.evict(ctx, s) }); err != nil {
				return err
			}
		}
		var conns []store.Connection
		if err := e.Store.Tx(func(tx *store.Store) (err error) {
			if conns, err = store.Find[store.Connection](tx, "WHERE project_id = ?", id); err != nil {
				return err
			}
			last, err := removedConnections(tx)
			if err != nil {
				return err
			}
			for _, c := range conns {
				last = max(last, c.ID)
			}
			if err := tx.SetSetting(lastConnection, strconv.FormatInt(last, 10)); err != nil {
				return err
			}
			for _, q := range []string{"DELETE FROM objects WHERE project_id = ?", "DELETE FROM projects WHERE id = ?", "DELETE FROM sessions WHERE project_id = ?"} {
				if err := tx.Exec(q, id); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
		for _, c := range conns {
			err = errors.Join(err, e.dropClone(c))
		}
		return err
	})
}

// evict stops a session and removes its files without waiting for its end to
// be told.
func (e *Engine) evict(ctx context.Context, s store.Session) error {
	for try := 0; ; try++ {
		if err := e.dismiss(ctx, s); err != nil {
			return err
		}
		now, err := store.Get[store.Session](e.Store, s.ID)
		if err != nil || now.Status == store.SessionEnded {
			return err
		}
		if try == 20 {
			return fmt.Errorf("session %d does not stop", s.ID)
		}
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// job returns a job of the fleet.
func (e *Engine) job(fleet, id int64) (store.Job, error) {
	j, err := store.One[store.Job](e.Store, "WHERE id = ? AND project_id IN (SELECT id FROM projects WHERE fleet_id = ?)", id, fleet)
	if errors.Is(err, store.ErrNotFound) {
		return j, fmt.Errorf("there is no job %d", id)
	}
	return j, err
}

// NewJob puts a job at the end of the queue.
func (e *Engine) NewJob(fleet int64, j store.Job) (store.Job, error) {
	if strings.TrimSpace(j.Title) == "" || strings.TrimSpace(j.Brief) == "" || strings.TrimSpace(j.Acceptance) == "" {
		return j, errors.New("a job needs a title, a brief, and an acceptance: what can be seen when it is done")
	}
	if err := e.checkJob(fleet, j); err != nil {
		return j, err
	}
	if j.ConnectionID == 0 {
		cs, err := store.Find[store.Connection](e.Store, "WHERE project_id = ? AND clone <> ''", j.ProjectID)
		if err != nil {
			return j, err
		}
		if len(cs) > 1 {
			names := make([]string, len(cs))
			for i, c := range cs {
				names[i] = c.Target
			}
			return j, fmt.Errorf("the project has several repositories: say with --in which one of %s", strings.Join(names, ", "))
		}
		if len(cs) == 1 {
			j.ConnectionID = cs[0].ID
		}
	}
	last, err := store.Find[store.Job](e.Store, "ORDER BY place DESC LIMIT 1")
	if err != nil {
		return j, err
	}
	if len(last) > 0 {
		j.Place = last[0].Place
	}
	j.Place++
	j.Status, j.Created, j.Updated = store.JobQueued, store.Now(), store.Now()
	return j, e.Store.Tx(func(tx *store.Store) error {
		if err := store.Insert(tx, &j); err != nil {
			return err
		}
		return tx.Exec("UPDATE fleets SET idle = 0 WHERE id = ?", fleet)
	})
}

func (e *Engine) checkJob(fleet int64, j store.Job) error {
	r, err := e.Runtime()
	if err != nil {
		return err
	}
	for _, s := range []string{j.Model, j.Backup} {
		if s == "" {
			continue
		}
		ms, err := models(s)
		if err != nil {
			return err
		}
		for _, m := range ms {
			if !r.Runs(m.Provider) {
				return fmt.Errorf("%s has no provider %q; `mw models` lists what there is", r.Name(), m.Provider)
			}
		}
	}
	for _, id := range j.After {
		first, err := e.job(fleet, id)
		if err != nil {
			return err
		}
		if first.Status == store.JobCancelled {
			return fmt.Errorf("job %d was cancelled, so nothing can come after it", id)
		}
		if id == j.ID || slices.Contains(first.After, j.ID) && j.ID != 0 {
			return fmt.Errorf("job %d would wait for itself", j.ID)
		}
	}
	return nil
}

// Tell passes a word of the captain to whoever does a job, and sets a stuck
// one going again.
func (e *Engine) Tell(fleet, id int64, text string) error {
	j, err := e.job(fleet, id)
	if err != nil {
		return err
	}
	if strings.TrimSpace(text) == "" {
		return errors.New("say what they should hear")
	}
	switch j.Status {
	case store.JobQueued:
		j.Brief += "\n\n" + text
		return store.Update(e.Store, &j, "brief")
	case store.JobDone, store.JobCancelled:
		return fmt.Errorf("job %d is %s, and nobody is at it: add a new job that says what is missing", id, j.Status)
	}
	return e.Store.Tx(func(tx *store.Store) error {
		s, err := store.Get[store.Session](tx, j.SessionID)
		if err != nil {
			return err
		}
		if s.Ref == "" || s.Status == store.SessionEnded {
			return fmt.Errorf("the session of job %d is gone: start it over with `mw job again %d`", id, id)
		}
		s.Retries = 0
		if s.Status == store.SessionFailed {
			s.Status = store.SessionIdle
		}
		if err := store.Update(tx, &s, "status", "retries"); err != nil {
			return err
		}
		return store.Insert(tx, &store.Notice{SessionID: s.ID, Text: fromCaptain + text})
	})
}

// Stop gives a job up. Its session ends with the next step.
func (e *Engine) Stop(fleet, id int64, why string) error {
	return e.leave(fleet, id, store.JobCancelled, why)
}

// Again puts a job back at the head of the queue, for a new session.
func (e *Engine) Again(fleet, id int64) error { return e.leave(fleet, id, store.JobQueued, "") }

func (e *Engine) leave(fleet, id int64, status, note string) error {
	j, err := e.job(fleet, id)
	if err != nil {
		return err
	}
	if j.Status == store.JobDone || j.Status == status {
		return fmt.Errorf("job %d is %s", id, j.Status)
	}
	return e.Store.Tx(func(tx *store.Store) error {
		// A failed session has files too, and is dismissed like one that rests.
		if err := tx.Exec("UPDATE sessions SET status = 'idle' WHERE id = ? AND status = 'failed' AND ref <> ''", j.SessionID); err != nil {
			return err
		}
		if status == store.JobQueued {
			first, err := store.Find[store.Job](tx, "ORDER BY place LIMIT 1")
			if err != nil {
				return err
			}
			j.Place, j.SessionID = first[0].Place-1, 0
		}
		j.Status, j.Note, j.Updated = status, note, store.Now()
		if err := store.Update(tx, &j, "status", "note", "updated", "place", "session_id"); err != nil {
			return err
		}
		return tx.Exec("UPDATE mail SET state = 'done', outcome = ?, updated = ? WHERE job_id = ? AND state = 'open'", fmt.Sprintf(wordsMoved, status), store.Now(), j.ID)
	})
}

// toolboxOf returns a fleet's published toolbox, or nil.
func (e *Engine) toolboxOf(fleet int64) (*Tools, error) {
	o, err := e.Store.Object(store.Scope{Fleet: fleet}, "core/toolbox", toolboxKey)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	t := &Tools{ID: o.ID, Version: o.Rev}
	for _, c := range o.Data["commands"].([]any) {
		t.Commands = append(t.Commands, c.(string))
	}
	text, err := e.Store.Blob(o.Text("files"))
	if err != nil {
		return nil, err
	}
	return t, json.Unmarshal([]byte(text), &t.Files)
}

const toolboxKey = "toolbox"

// Tools is a fleet's published toolbox.
type Tools struct {
	ID       int64         `json:"-"`
	Version  int64         `json:"version"`
	Commands []string      `json:"commands"` // "mw pr land <number>  Merge it."
	Files    toolbox.Files `json:"files"`
}

func (e *Engine) declareOwn(fleet int64) error {
	t, err := e.toolboxOf(fleet)
	if err != nil || t == nil || t.Files["types.json"] == "" {
		return err
	}
	var own map[string]store.Type
	if err := json.Unmarshal([]byte(t.Files["types.json"]), &own); err != nil {
		return err
	}
	return e.Store.DeclareOwn(fleet, own)
}

// Publish takes the captain's toolbox into use, if it loads and its tests hold.
func (e *Engine) Publish(ctx context.Context, fleet int64, by store.Actor, why string) (string, error) {
	files, err := toolbox.Read(e.Home.Fleet(fleet, "toolbox"))
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, loadTimeout)
	defer cancel()
	box, err := toolbox.Load(ctx, files, reserved())
	if err != nil {
		return "", err
	}
	n, err := box.Test(ctx)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(files)
	if err != nil {
		return "", err
	}
	lines := []string{}
	for _, c := range box.Commands {
		lines = append(lines, c.Usage()+"  "+c.Summary)
	}
	var o store.Object
	err = e.Store.Tx(func(tx *store.Store) error {
		var changed bool
		o, changed, err = tx.Commit(store.Scope{Fleet: fleet}, by, store.Put{Type: "core/toolbox", Key: toolboxKey, Patch: map[string]any{"commands": lines, "files": string(b)}, Note: why})
		if err != nil || !changed {
			return err
		}
		return e.notify(tx, "The toolbox has a new version. `mw toolbox` lists its commands.", "fleet_id = ? AND id <> ?", fleet, by.Session)
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("version %d is in use: %d commands, %d tests passed", o.Rev, len(lines), n), e.declareOwn(fleet)
}

// RevertObject takes a page of the handbook, the settings or the toolbox back
// to an earlier revision.
func (e *Engine) RevertObject(fleet, id, rev int64, by store.Actor, why string) error {
	o, err := store.One[store.Object](e.Store, "WHERE id = ? AND fleet_id = ?", id, fleet)
	if err != nil {
		return err
	}
	if !slices.Contains([]string{"core/handbook", "core/settings", "core/toolbox"}, o.Type) {
		return fmt.Errorf("a %s cannot be taken back", o.Type)
	}
	if _, err := e.Store.Revert(id, rev, by, why); err != nil {
		return err
	}
	if err := e.notify(e.Store, fmt.Sprintf("%s %s went back to revision %d. %s", o.Type, o.Key, rev, why), "fleet_id = ? AND kind IN ('chat', 'office') AND id <> ?", fleet, by.Session); err != nil {
		return err
	}
	if o.Type != "core/toolbox" {
		return nil
	}
	t, err := e.toolboxOf(fleet)
	if err != nil {
		return err
	}
	return errors.Join(toolbox.Write(e.Home.Fleet(fleet, "toolbox"), t.Files), e.declareOwn(fleet))
}
