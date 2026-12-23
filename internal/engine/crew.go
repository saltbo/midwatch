package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/saltbo/midwatch/internal/runtime"
	"github.com/saltbo/midwatch/internal/store"
)

// dispatch gives free seats to the jobs that wait, in the captain's order.
func (e *Engine) dispatch(ctx context.Context, fleet int64) error {
	f, err := store.Get[store.Fleet](e.Store, fleet)
	if err != nil {
		return err
	}
	set, err := e.settings(fleet)
	if err != nil {
		return err
	}
	running, err := store.Find[store.Session](e.Store, "WHERE fleet_id = ? AND kind = ? AND status = ?", fleet, store.Crew, store.SessionRunning)
	if err != nil {
		return err
	}
	free := set.Seats - len(running)
	if free <= 0 {
		return nil
	}
	jobs, err := store.Find[store.Job](e.Store, "WHERE status = 'queued' AND project_id IN (SELECT id FROM projects WHERE fleet_id = ? AND paused = 0) ORDER BY place, id", fleet)
	if err != nil || len(jobs) == 0 {
		return err
	}
	r, err := e.Runtime()
	if err != nil {
		return err
	}
	if err := r.Check(ctx); err != nil {
		return err // it will be back, and the queue waits for it
	}
	var errs []error
	for _, j := range jobs {
		if free == 0 {
			break
		}
		ready, note, err := e.ready(j)
		if err != nil {
			return err
		}
		var m store.Model
		if ready {
			list, err := models(or(j.Model, set.Crew))
			if err != nil {
				return err
			}
			if j.Backup != "" {
				b, err := models(j.Backup)
				if err != nil {
					return err
				}
				list = append(list, b...)
			}
			if m, note, err = e.pick(f, list); err != nil {
				return err
			}
			ready = note == ""
		}
		if !ready {
			if j.Note != note {
				j.Note = note
				if err := store.Update(e.Store, &j, "note"); err != nil {
					return err
				}
			}
			continue
		}
		free--
		if err := e.begin(ctx, f, j, m); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// ready reports whether the jobs that must come first are done.
func (e *Engine) ready(j store.Job) (bool, string, error) {
	for _, id := range j.After {
		first, err := store.Get[store.Job](e.Store, id)
		if err != nil {
			return false, "", err
		}
		if first.Status != store.JobDone {
			return false, fmt.Sprintf("after job %d, which is %s", id, first.Status), nil
		}
	}
	return true, "", nil
}

// begin seats a crew member at a job.
func (e *Engine) begin(ctx context.Context, f store.Fleet, j store.Job, m store.Model) error {
	c, err := e.sync(ctx, j.ConnectionID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err // the network, most likely: the job stays where it is
	}
	p, err := store.Get[store.Project](e.Store, j.ProjectID)
	if err != nil {
		return err
	}
	s, err := e.open(ctx, store.Session{FleetID: f.ID, ProjectID: p.ID, JobID: j.ID, Kind: store.Crew}, m, func(s store.Session) (runtime.Spec, error) {
		// The captain may have changed it while its files were fetched.
		now, err := store.Get[store.Job](e.Store, j.ID)
		if err != nil || now.Status != store.JobQueued {
			return runtime.Spec{}, errors.Join(err, errors.New("it left the queue"))
		}
		j = now
		j.Status, j.SessionID, j.Note, j.Started, j.Updated = store.JobRunning, s.ID, "", store.Now(), store.Now()
		if err := store.Update(e.Store, &j, "status", "session_id", "note", "started", "updated"); err != nil {
			return runtime.Spec{}, err
		}
		if err := e.tool(e.Home.Session(s.ID), s); err != nil {
			return runtime.Spec{}, err
		}
		prompt, err := e.crewPrompt(f, p, c, j, s)
		spec := runtime.Spec{Title: fmt.Sprintf("%s #%d: %s", p.Name, j.ID, j.Title), Prompt: prompt}
		if c.Path != "" {
			spec.Dir, spec.Base = c.Path, "origin/"+c.Trunk
		} else {
			spec.Dir, spec.Folder = e.Home.Work(j.ID), p.Name
			err = errors.Join(err, os.MkdirAll(spec.Dir, 0o700))
		}
		return spec, err
	})
	if err != nil {
		return errors.Join(err, e.unopened(s, err))
	}
	e.Log.Info("job begun", "job", j.ID, "title", j.Title, "model", m.String(), "session", s.ID)
	return nil
}

// unopened clears up after a session that never began.
func (e *Engine) unopened(s store.Session, why error) error {
	s.Status, s.Ended, s.Error = store.SessionFailed, store.Now(), why.Error()
	if err := store.Update(e.Store, &s, "status", "ended", "error"); err != nil {
		return err
	}
	switch s.Kind {
	case store.Chat:
		return nil // the message was not marked as sent
	case store.Office:
		return e.ringAgain(s.FleetID)
	}
	j, err := store.Get[store.Job](e.Store, s.JobID)
	if err != nil || j.SessionID != s.ID || j.Status != store.JobRunning {
		return err
	}
	// Tried again a few times, it is the captain's to look at.
	failed, err := store.Find[store.Session](e.Store, "WHERE job_id = ? AND status = 'failed' AND ref = ''", j.ID)
	if err != nil {
		return err
	}
	if len(failed) > maxRetries {
		return e.Report(j.ID, store.JobStuck, "No session could be started for it: "+why.Error())
	}
	j.Status, j.Note, j.Updated = store.JobQueued, "could not be started: "+clip(why.Error(), 300), store.Now()
	return store.Update(e.Store, &j, "status", "note", "updated")
}

// Report ends a job, done or stuck, and lets the captain know.
func (e *Engine) Report(id int64, status, result string) error {
	return e.Store.Tx(func(tx *store.Store) error {
		j, err := store.Get[store.Job](tx, id)
		if err != nil {
			return err
		}
		if !j.Open() {
			return fmt.Errorf("job %d is %s already", id, j.Status)
		}
		j.Status, j.Result, j.Note, j.Updated, j.Rev = status, result, "", store.Now(), j.Rev+1
		if err := store.Update(tx, &j, "status", "result", "note", "updated", "rev"); err != nil {
			return err
		}
		if err := tx.Exec("UPDATE wakes SET done = 1 WHERE session_id = ?", j.SessionID); err != nil {
			return err
		}
		p, err := store.Get[store.Project](tx, j.ProjectID)
		if err != nil {
			return err
		}
		return tx.Post(store.Mail{FleetID: p.FleetID, ProjectID: p.ID, JobID: &j.ID, Subject: fmt.Sprintf("Job %d is %s: %s", j.ID, status, j.Title), FromRev: j.Rev, ToRev: j.Rev})
	})
}

// stepCrew follows a crew member.
func (e *Engine) stepCrew(ctx context.Context, id int64) error {
	s, err := store.Get[store.Session](e.Store, id)
	if err != nil {
		return err
	}
	if s.Ref == "" {
		return nil // it is being started
	}
	last := ""
	if s.Status == store.SessionRunning {
		if j, err := store.Get[store.Job](e.Store, s.JobID); err != nil {
			return err
		} else if j.Status == store.JobCancelled {
			return e.dismiss(ctx, s)
		}
		reply, over, err := e.look(ctx, &s)
		if errors.Is(err, errGaveUp) {
			_, terr := e.transcribe(ctx, s)
			return errors.Join(terr, e.unfinished(s, "Its session broke off for good: "+s.Error))
		}
		if err != nil || !over {
			return err
		}
		if _, err := e.transcribe(ctx, s); err != nil {
			return err
		}
		last = reply
	}
	// The turn is over. What comes next is as the job says.
	j, err := store.Get[store.Job](e.Store, s.JobID)
	if err != nil {
		return err
	}
	if j.SessionID != s.ID || !j.Open() {
		return e.dismiss(ctx, s)
	}
	wakes, err := store.Find[store.Wake](e.Store, "WHERE session_id = ? AND done = 0 ORDER BY id", s.ID)
	if err != nil {
		return err
	}
	news, err := store.Find[store.Notice](e.Store, "WHERE session_id = ? AND given = 0", s.ID)
	if err != nil {
		return err
	}
	var due []string
	for _, w := range wakes {
		if w.Due {
			text := "You asked to be woken: " + w.Why
			if w.Command != "" {
				text += fmt.Sprintf("\n`%s` ended: %s", w.Command, w.Outcome)
			}
			due = append(due, text)
		}
	}
	prompt := ""
	switch {
	case len(due) > 0:
		prompt, s.Retries = strings.Join(due, "\n\n"), 0
		if err := e.Store.Exec("UPDATE wakes SET done = 1 WHERE session_id = ? AND due = 1", s.ID); err != nil {
			return err
		}
	case len(news) > 0 && (j.Status == store.JobRunning || told(news)):
	case len(wakes) > 0:
		if j.Status == store.JobRunning {
			j.Status, j.Note, j.Updated = store.JobWaiting, wakes[0].Why, store.Now()
			return store.Update(e.Store, &j, "status", "note", "updated")
		}
		return nil
	case j.Status == store.JobRunning:
		if s.Retries >= maxRetries {
			return e.unfinished(s, "Its session ended again and again without saying how the job stands. Its last words:\n"+clip(last, 3000))
		}
		s.Retries++
		prompt = "Your turn ended, and the job is not reported. Nobody reads what you write here. When it is done to the end, report it with `mw done`. If you wait for something, say so with `mw wake`. If you cannot go on, use `mw stuck`. Otherwise go on."
	default:
		return nil // stuck: the captain's turn
	}
	if len(news) > 0 {
		more, err := e.notices(s.ID)
		if err != nil {
			return err
		}
		prompt = strings.TrimSpace(prompt + "\n\n" + strings.Join(more, "\n\n"))
	}
	if j.Status != store.JobRunning {
		j.Status, j.Note, j.Updated = store.JobRunning, "", store.Now()
		if err := store.Update(e.Store, &j, "status", "note", "updated"); err != nil {
			return err
		}
	}
	if err := store.Update(e.Store, &s, "retries"); err != nil {
		return err
	}
	return e.send(ctx, &s, mark+prompt)
}

// fromCaptain begins a notice that a captain wrote to one session. Only such a
// one sets a stuck job going again.
const fromCaptain = "Your captain says: "

func told(news []store.Notice) bool {
	for _, n := range news {
		if strings.HasPrefix(n.Text, fromCaptain) {
			return true
		}
	}
	return false
}

func (e *Engine) unfinished(s store.Session, why string) error {
	j, err := store.Get[store.Job](e.Store, s.JobID)
	if err != nil || j.SessionID != s.ID || j.Status == store.JobStuck || !j.Open() {
		return err
	}
	return e.Report(j.ID, store.JobStuck, why)
}

// dismiss ends a crew member's session and removes what it left on disk.
func (e *Engine) dismiss(ctx context.Context, s store.Session) error {
	r, err := e.runtimeOf(s)
	if err != nil {
		return err
	}
	if s.Ref != "" {
		st, err := r.State(ctx, s.Ref)
		if err != nil {
			return err
		}
		if st.Status == runtime.Running || st.Status == runtime.NeedsInput {
			return r.Stop(ctx, s.Ref) // it is dismissed once it has stopped
		}
		if _, err := e.transcribe(ctx, s); err != nil {
			return err
		}
		if err := r.Forget(ctx, s.Ref); err != nil {
			return err
		}
	}
	if err := errors.Join(os.RemoveAll(e.Home.Session(s.ID)), os.RemoveAll(e.Home.Work(s.JobID))); err != nil {
		return err
	}
	s.Status, s.Ended = store.SessionEnded, or(s.Ended, store.Now())
	return errors.Join(store.Update(e.Store, &s, "status", "ended"), e.Store.Exec("UPDATE wakes SET done = 1 WHERE session_id = ?", s.ID))
}

const waitMost = 6 * time.Hour

// wait has a wake come due: at its time, or when its command ends. A command
// that was cut off by a restart of the core is run again, so it should be one
// that waits, such as watching a build.
func (e *Engine) wait(ctx context.Context, id int64) error {
	w, err := store.Get[store.Wake](e.Store, id)
	if err != nil || w.Due || w.Done {
		return err
	}
	if w.Command != "" {
		run, cancel := context.WithTimeout(ctx, waitMost)
		defer cancel()
		cmd := exec.CommandContext(run, "/bin/sh", "-c", w.Command)
		cmd.Dir, cmd.Env, cmd.WaitDelay = w.Dir, runtime.Env(), time.Second
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		err := cmd.Run()
		if ctx.Err() != nil {
			return nil // the core stops, and waits again when it is back
		}
		text := strings.TrimSpace(out.String())
		if len(text) > 2000 {
			text = "…" + strings.ToValidUTF8(text[len(text)-2000:], "")
		}
		w.Outcome = "it succeeded"
		if run.Err() != nil {
			w.Outcome = fmt.Sprintf("it was stopped after %v", waitMost)
		} else if err != nil {
			w.Outcome = err.Error()
		}
		if text != "" {
			w.Outcome += "\n" + text
		}
	}
	w.Due = true
	return store.Update(e.Store, &w, "due", "outcome")
}
