package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/saltbo/midwatch/internal/runtime"
	"github.com/saltbo/midwatch/internal/store"
	"github.com/saltbo/midwatch/internal/toolbox"
)

// Say leaves a captain a message from the user.
func (e *Engine) Say(fleet int64, text string) error {
	if strings.TrimSpace(text) == "" {
		return errors.New("the message is empty")
	}
	return store.Insert(e.Store, &store.Message{FleetID: fleet, Role: store.RoleUser, Text: text, Created: store.Now()})
}

// live returns the session a captain has open of a kind, if any.
func (e *Engine) live(fleet int64, kind string) (s store.Session, ok bool, err error) {
	s, err = store.One[store.Session](e.Store, "WHERE fleet_id = ? AND kind = ? AND status IN ('running', 'idle') ORDER BY id DESC", fleet, kind)
	if errors.Is(err, store.ErrNotFound) {
		return s, false, nil
	}
	return s, err == nil, err
}

// stepChat passes on what the user said, and takes down what is said back.
// The conversation is one session for as long as it can be: its owner should
// not have to say things twice.
func (e *Engine) stepChat(ctx context.Context, fleet int64) error {
	f, err := store.Get[store.Fleet](e.Store, fleet)
	if err != nil {
		return err
	}
	s, open, err := e.live(f.ID, store.Chat)
	if err != nil {
		return err
	}
	if open && s.Status == store.SessionRunning {
		_, over, err := e.look(ctx, &s)
		if errors.Is(err, errGaveUp) {
			// The next message opens a new session, which reads what was said here.
			return store.Insert(e.Store, &store.Message{FleetID: f.ID, Role: store.RoleCaptain, Sent: true, Text: "⚠︎ " + err.Error(), Created: store.Now()})
		}
		if err != nil {
			return err
		}
		if err := e.converse(ctx, f, s, over); err != nil || !over {
			return err
		}
	}
	waiting, err := store.Find[store.Message](e.Store, "WHERE fleet_id = ? AND sent = 0 ORDER BY id", f.ID)
	if err != nil || !slices.ContainsFunc(waiting, func(m store.Message) bool { return m.Role == store.RoleUser }) {
		return err
	}
	if no, err := e.tired(ctx, f.ID, store.Chat); err != nil || no {
		return err
	}
	set, err := e.settings(f.ID)
	if err != nil {
		return err
	}
	list, err := models(set.Chat)
	if err != nil {
		return err
	}
	if open {
		// The user may have written in the runtime's own app meanwhile.
		if err := e.converse(ctx, f, s, true); err != nil {
			return err
		}
		m, err := store.ParseModel(s.Model)
		if err != nil {
			return err
		}
		if !slices.Contains(list, m) { // another model was chosen
			s.Status = store.SessionEnded
			if err := store.Update(e.Store, &s, "status"); err != nil {
				return err
			}
			open = false
		}
	}
	news := []string{}
	if open {
		if news, err = e.notices(s.ID); err != nil {
			return err
		}
	}
	prompt := chatPrompt(waiting, news)
	if open {
		s.Retries = 0
		if err := errors.Join(e.send(ctx, &s, prompt), store.Update(e.Store, &s, "retries")); err != nil {
			return err
		}
	} else {
		m, _, err := e.pick(f, list)
		if err != nil {
			return err
		}
		if m.Model == "" {
			m = list[0] // the owner is always answered
		}
		before, err := e.said(f, waiting[0].ID, 30)
		if err != nil {
			return err
		}
		if _, err = e.open(ctx, store.Session{FleetID: f.ID, Kind: store.Chat}, m, func(s store.Session) (runtime.Spec, error) {
			dir, err := e.quarters(f, s)
			return runtime.Spec{Dir: dir, Folder: f.Name + " · chat", Title: f.Name + ": " + say(f, "captain", "舰长"), Prompt: before + prompt}, err
		}); err != nil {
			return err
		}
	}
	return e.Store.Exec("UPDATE messages SET sent = 1 WHERE fleet_id = ? AND id <= ?", f.ID, waiting[len(waiting)-1].ID)
}

// said is what was said in the conversation before a message, for a session
// that was not there.
func (e *Engine) said(f store.Fleet, before int64, last int) (string, error) {
	ms, err := store.Find[store.Message](e.Store, "WHERE fleet_id = ? AND id < ? AND sent = 1 ORDER BY id DESC LIMIT ?", f.ID, before, last)
	if err != nil || len(ms) == 0 {
		return "", err
	}
	slices.Reverse(ms)
	var b strings.Builder
	b.WriteString(mark + "This conversation goes on from an earlier session of yours. The last things said in it:\n\n")
	for _, m := range ms {
		who := "You"
		if m.Role == store.RoleUser {
			who = "Owner"
		}
		fmt.Fprintf(&b, "%s: %s\n\n", who, clip(m.Text, 1500))
	}
	b.WriteString("Now your owner says:\n\n")
	return b.String(), nil
}

func chatPrompt(waiting []store.Message, news []string) string {
	var out, users []string
	for _, m := range waiting {
		if m.Role == store.RoleUser {
			users = append(users, m.Text)
		} else {
			out = append(out, "While you were at your mail you wrote to your owner here: "+m.Text)
		}
	}
	out = append(out, news...)
	prompt := strings.Join(users, "\n\n")
	if len(out) > 0 {
		prompt = mark + "Since the last message:\n- " + strings.Join(out, "\n- ") + "\n\nYour owner says:\n\n" + prompt
	}
	return prompt
}

// converse copies what was said in the chat's session, from wherever it was
// said, into the conversation.
func (e *Engine) converse(ctx context.Context, f store.Fleet, s store.Session, over bool) error {
	said, err := e.transcribe(ctx, s)
	if err != nil {
		return err
	}
	for i, m := range said {
		if m.User || strings.TrimSpace(m.Text) == "" || i+1 == len(said) && !over {
			continue // the last thing may still be written
		}
		if i+1 < len(said) && !said[i+1].User {
			continue // only what a turn ends with is said to the user
		}
		if err := e.hear(f, s, m, store.RoleCaptain, m.Text); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) hear(f store.Fleet, s store.Session, m runtime.Message, role, text string) error {
	return e.Store.Exec("INSERT OR IGNORE INTO messages (fleet_id, ext, role, text, sent, created) VALUES (?, ?, ?, ?, 1, ?)",
		f.ID, fmt.Sprintf("%d/%s", s.ID, m.ID), role, text, store.Now())
}

// quarters lays out the folder a captain's session works in: what it must know
// of itself, and its tool.
func (e *Engine) quarters(f store.Fleet, s store.Session) (string, error) {
	if err := e.migrateLegacyCaptainFiles(f.ID); err != nil {
		return "", err
	}
	dir := e.Home.Fleet(f.ID, s.Kind)
	guide, err := e.captainGuide(f, s)
	if err != nil {
		return "", err
	}
	if err := toolbox.Make(e.Home.Fleet(f.ID, "toolbox")); err != nil {
		return "", err
	}
	if err := e.tool(dir, s); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(guide), 0o600); err != nil {
		return "", err
	}
	return dir, os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte("@AGENTS.md\n"), 0o600)
}

func (e *Engine) migrateLegacyCaptainFiles(fleet int64) error {
	root := e.Home.Fleet(fleet)
	legacy := filepath.Join(root, "legacy-0.1")
	for _, name := range []string{"AGENTS.md", "CLAUDE.md", "mw"} {
		from := filepath.Join(root, name)
		if _, err := os.Lstat(from); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return err
		}
		if err := os.MkdirAll(legacy, 0o700); err != nil {
			return err
		}
		to := filepath.Join(legacy, name)
		for n := 1; ; n++ {
			if _, err := os.Lstat(to); os.IsNotExist(err) {
				break
			} else if err != nil {
				return err
			}
			to = filepath.Join(legacy, fmt.Sprintf("%s.%d", name, n))
		}
		if err := os.Rename(from, to); err != nil {
			return err
		}
		if e.Log != nil {
			e.Log.Warn("moved legacy captain file", "fleet", fleet, "from", from, "to", to)
		}
	}
	return nil
}

// tool writes the program mw that speaks for a session.
func (e *Engine) tool(dir string, s store.Session) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	text := fmt.Sprintf("#!/bin/sh\nMIDWATCH_HOME=%s MIDWATCH_TOKEN=%s exec %s mw \"$@\"\n", quote(string(e.Home)), quote(s.Token), quote(e.Self))
	return os.WriteFile(filepath.Join(dir, "mw"), []byte(text), 0o700)
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// stepOffice follows the captain at its mail, and calls it when there is a
// reason to. Each call is a new session: what it needs to know is in the
// store, and not in what it remembers.
func (e *Engine) stepOffice(ctx context.Context, fleet int64) error {
	f, err := store.Get[store.Fleet](e.Store, fleet)
	if err != nil {
		return err
	}
	s, open, err := e.live(f.ID, store.Office)
	if err != nil {
		return err
	}
	if open {
		if s.Status == store.SessionRunning {
			_, over, err := e.look(ctx, &s)
			if errors.Is(err, errGaveUp) {
				// What it was woken for still waits.
				return e.ringAgain(f.ID)
			}
			if err != nil || !over {
				return err
			}
			if _, err := e.transcribe(ctx, s); err != nil {
				return err
			}
		}
		s.Status = store.SessionEnded
		return store.Update(e.Store, &s, "status")
	}
	set, err := e.settings(f.ID)
	if err != nil {
		return err
	}
	why, err := e.reasons(f, set)
	if err != nil || len(why) == 0 {
		return err
	}
	if no, err := e.tired(ctx, f.ID, store.Office); err != nil || no {
		return err
	}
	list, err := models(set.Office)
	if err != nil {
		return err
	}
	m, no, err := e.pick(f, list)
	if err != nil {
		return err
	}
	if m.Model == "" {
		e.Log.Debug("the captain stays asleep", "fleet", f.Name, "why", noteOf(f, no))
		return nil
	}
	// What comes from here on is not in this call, and rings again.
	last, err := store.Find[store.Wake](e.Store, "WHERE fleet_id = ? AND due = 1 ORDER BY id DESC LIMIT 1", f.ID)
	if err != nil {
		return err
	}
	if err := e.Store.Exec("UPDATE mail SET rung_rev = to_rev WHERE fleet_id = ? AND state = 'open' AND until <= ?", f.ID, store.Now()); err != nil {
		return err
	}
	s, err = e.open(ctx, store.Session{FleetID: f.ID, Kind: store.Office}, m, func(s store.Session) (runtime.Spec, error) {
		dir, err := e.quarters(f, s)
		if err != nil {
			return runtime.Spec{}, err
		}
		prompt, err := e.officePrompt(f, s, why)
		return runtime.Spec{Dir: dir, Folder: f.Name + " · office", Title: fmt.Sprintf("%s: %s", f.Name, clip(why[0], 60)), Prompt: prompt}, err
	})
	if err != nil {
		return errors.Join(err, e.unopened(s, err))
	}
	e.Log.Info("captain woken", "fleet", f.Name, "session", s.ID, "why", why[0])
	if len(last) == 0 {
		return nil
	}
	return e.Store.Exec("UPDATE wakes SET done = 1 WHERE fleet_id = ? AND session_id = 0 AND due = 1 AND id <= ?", f.ID, last[0].ID)
}

// ringAgain has the open mail wake the captain anew, after a session that did
// not get to it.
func (e *Engine) ringAgain(fleet int64) error {
	return e.Store.Exec("UPDATE mail SET rung_rev = 0 WHERE fleet_id = ? AND state = 'open'", fleet)
}

// reasons says why the captain should get up now, if it should.
func (e *Engine) reasons(f store.Fleet, set Settings) ([]string, error) {
	var why []string
	wakes, err := store.Find[store.Wake](e.Store, "WHERE fleet_id = ? AND session_id = 0 AND due = 1 AND done = 0 ORDER BY id", f.ID)
	if err != nil {
		return nil, err
	}
	for _, w := range wakes {
		text := w.Why
		if w.Command != "" {
			text += fmt.Sprintf(" (`%s` ended: %s)", w.Command, w.Outcome)
		}
		why = append(why, text)
	}
	// Nothing to look after yet, or it was not looked at yet.
	n, err := store.Find[store.Connection](e.Store, "WHERE cursor <> '' AND project_id IN (SELECT id FROM projects WHERE fleet_id = ?) LIMIT 1", f.ID)
	if err != nil || len(n) == 0 {
		return why, err
	}
	ms, err := store.Find[store.Mail](e.Store, "WHERE fleet_id = ? AND state = 'open' AND to_rev > rung_rev AND until <= ? ORDER BY id", f.ID, store.Now())
	if err != nil {
		return nil, err
	}
	for _, m := range ms {
		switch {
		case m.Until != "":
			why = append(why, fmt.Sprintf("mail %d, which you put off, is due: %s", m.ID, m.Subject))
		case m.Urgent:
			why = append(why, fmt.Sprintf("mail %d should not wait: %s (%s)", m.ID, m.Subject, m.Why))
		case m.JobID != nil && store.Since(m.Created) >= time.Duration(set.Ripen)*time.Minute:
			why = append(why, fmt.Sprintf("mail %d waits for you: %s", m.ID, m.Subject))
		}
	}
	last, err := store.One[store.Session](e.Store, "WHERE fleet_id = ? AND kind = 'office' ORDER BY id DESC", f.ID)
	if errors.Is(err, store.ErrNotFound) {
		return append(why, "this is your first time in the office"), nil
	}
	if err != nil {
		return nil, err
	}
	if !f.Idle {
		// Only a job that left the queue since makes it worth asking again.
		row, err := store.Find[store.Job](e.Store, "WHERE project_id IN (SELECT id FROM projects WHERE fleet_id = ? AND paused = 0) AND (status = 'queued' OR started >= ?)", f.ID, last.Ended)
		if err != nil {
			return nil, err
		}
		queued, left := 0, false
		for _, j := range row {
			if j.Status == store.JobQueued {
				queued++
			} else {
				left = true
			}
		}
		if queued < set.LowWater && left {
			why = append(why, fmt.Sprintf("the queue is running dry: %d jobs wait, for %d seats", queued, set.Seats))
		}
	}
	if store.Since(last.Started) >= time.Duration(set.Cycle)*time.Minute {
		why = append(why, "it is time for your round")
	}
	return why, nil
}
