package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/saltbo/midwatch/internal/runtime"
	"github.com/saltbo/midwatch/internal/store"
)

const systemMark = "[Midwatch] "

// tell leaves a captain a message from Midwatch. Messages wait while the
// captain is busy and arrive together, so a burst wakes it once.
func (e *Engine) tell(fleetID int64, text string) error {
	return store.Insert(e.Store, &store.Message{FleetID: fleetID, Role: store.RoleSystem, Text: text, Created: store.Now()})
}

func (e *Engine) tellAll(text string) error {
	fleets, err := store.Find[store.Fleet](e.Store, "WHERE paused = 0")
	if err != nil {
		return err
	}
	for _, f := range fleets {
		if err := e.tell(f.ID, text); err != nil {
			return err
		}
	}
	return nil
}

// Say leaves a captain a message from the user.
func (e *Engine) Say(fleetID int64, text string) error {
	if strings.TrimSpace(text) == "" {
		return errors.New("the message is empty")
	}
	return store.Insert(e.Store, &store.Message{FleetID: fleetID, Role: store.RoleUser, Text: text, Created: store.Now()})
}

// stepCaptain passes a captain what waits for it, and takes down what it says.
func (e *Engine) stepCaptain(ctx context.Context, fleetID int64) error {
	f, err := store.Get[store.Fleet](e.Store, fleetID)
	if err != nil {
		return err
	}
	s, err := store.One[store.Session](e.Store, "WHERE fleet_id = ? AND kind = ? AND status IN (?, ?) ORDER BY id DESC", f.ID, store.Captain, store.SessionRunning, store.SessionIdle)
	found := err == nil
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if found && s.Status == store.SessionRunning {
		_, ok, err := e.look(ctx, &s, func(reply string) error {
			if strings.TrimSpace(reply) == "" {
				return errors.New("it was empty")
			}
			return nil
		})
		if errors.Is(err, errGaveUp) {
			// The next message opens a new session; what matters is in the records.
			return store.Insert(e.Store, &store.Message{FleetID: f.ID, Role: store.RoleCaptain, Sent: true, Text: "⚠︎ " + err.Error(), Created: store.Now()})
		}
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		if err := e.transcribe(ctx, f, s); err != nil {
			return err
		}
	}
	if !f.Paused {
		if err := e.daily(f); err != nil {
			return err
		}
	}
	waiting, err := store.Find[store.Message](e.Store, "WHERE fleet_id = ? AND sent = 0 ORDER BY id", f.ID)
	if err != nil {
		return err
	}
	fromUser := false
	var parts []string
	for _, m := range waiting {
		if m.Role == store.RoleUser {
			fromUser = true
			parts = append(parts, m.Text)
		} else {
			parts = append(parts, systemMark+m.Text)
		}
	}
	// A paused fleet still answers its owner.
	if len(waiting) == 0 || f.Paused && !fromUser {
		return nil
	}
	prompt := strings.Join(parts, "\n\n")
	if found {
		// The user may have written in the runtime's own app meanwhile.
		if err := e.transcribe(ctx, f, s); err != nil {
			return err
		}
		if err := e.send(ctx, &s, prompt); err != nil {
			return err
		}
	} else {
		if err := e.openCaptain(ctx, f, prompt); err != nil {
			return err
		}
	}
	for _, m := range waiting {
		m.Sent = true
		if err := store.Update(e.Store, &m, "sent"); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) openCaptain(ctx context.Context, f store.Fleet, prompt string) error {
	r, err := e.Runtime()
	if err != nil {
		return err
	}
	dir, err := e.quarters(f)
	if err != nil {
		return err
	}
	m := f.Tactics.CaptainModel
	if m.Model == "" {
		order := []string{or(m.Provider, "claude")}
		for _, p := range r.Providers() {
			if p != order[0] {
				order = append(order, p)
			}
		}
		if m, err = e.pick(f, store.Captain, order, ""); errors.Is(err, errNoRoom) {
			m = e.model(order[0], store.Captain) // the owner is always answered
		} else if err != nil {
			return err
		}
	}
	first := "Read AGENTS.md in this folder first: it says who you are and what you can do. Then look at `./mw status`, and answer this:\n\n" + prompt
	s, err := e.open(ctx, store.Session{FleetID: f.ID, Kind: store.Captain}, runtime.Spec{Dir: dir, Title: "Captain: " + f.Name, Prompt: first, Model: m})
	if err != nil {
		return err
	}
	e.Log.Info("captain aboard", "fleet", f.Name, "session", s.ID)
	return nil
}

// quarters writes the folder a captain works in: its instructions, and the
// one tool that reaches its own fleet.
func (e *Engine) quarters(f store.Fleet) (string, error) {
	dir := e.Home.Fleet(f.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	mw := fmt.Sprintf("#!/bin/sh\nMIDWATCH_HOME=%s MIDWATCH_TOKEN=%s exec %s captain \"$@\"\n", quote(string(e.Home)), quote(f.Token), quote(e.Self))
	if err := os.WriteFile(filepath.Join(dir, "mw"), []byte(mw), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(captainGuide(f)), 0o600); err != nil {
		return "", err
	}
	return dir, os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte("@AGENTS.md\n"), 0o600)
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// transcribe copies what was said in a captain's session, from wherever it
// was said, into the conversation.
func (e *Engine) transcribe(ctx context.Context, f store.Fleet, s store.Session) error {
	r, err := e.runtimeOf(s)
	if err != nil {
		return err
	}
	said, err := r.Messages(ctx, s.Ref, 30)
	if err != nil {
		return err
	}
	for i, m := range said {
		ext := fmt.Sprintf("%d/%s", s.ID, m.ID)
		if _, err := store.One[store.Message](e.Store, "WHERE fleet_id = ? AND ext = ?", f.ID, ext); err == nil {
			continue
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		role := store.RoleCaptain
		if m.User {
			ours, err := e.passedOn(f, m.Text)
			if err != nil {
				return err
			}
			if ours {
				continue
			}
			role = store.RoleUser
		} else if i+1 < len(said) && !said[i+1].User {
			continue // only what a turn ends with is said to the user
		}
		if strings.TrimSpace(m.Text) == "OK" || strings.TrimSpace(m.Text) == "" {
			continue
		}
		if err := store.Insert(e.Store, &store.Message{FleetID: f.ID, Ext: ext, Role: role, Text: m.Text, Sent: true, Created: store.Now()}); err != nil {
			return err
		}
	}
	return nil
}

// passedOn reports whether a message in the session is one Midwatch passed on.
func (e *Engine) passedOn(f store.Fleet, text string) (bool, error) {
	recent, err := store.Find[store.Message](e.Store, "WHERE fleet_id = ? AND ext = '' AND sent = 1 ORDER BY id DESC LIMIT 60", f.ID)
	if err != nil {
		return false, err
	}
	for _, m := range recent {
		if m.Role != store.RoleCaptain && strings.Contains(text, strings.TrimSpace(m.Text)) {
			return true, nil
		}
	}
	return false, nil
}

// daily asks a captain once a day to look back, when anything happened.
func (e *Engine) daily(f store.Fleet) error {
	key := fmt.Sprintf("daily/%d", f.ID)
	last := e.Store.Setting(key)
	if last == "" {
		return e.Store.SetSetting(key, store.Now())
	}
	if store.Since(last) < 24*time.Hour {
		return nil
	}
	if err := e.Store.SetSetting(key, store.Now()); err != nil {
		return err
	}
	tasks, err := store.Find[store.Task](e.Store, "WHERE updated > ? AND project_id IN (SELECT id FROM projects WHERE fleet_id = ?) ORDER BY id", last, f.ID)
	if err != nil || len(tasks) == 0 {
		return err
	}
	var b strings.Builder
	b.WriteString("A day has passed. These tasks moved:\n")
	for _, t := range tasks {
		fmt.Fprintf(&b, "- task %d, %s: %s %s (sent back %d times) %s\n", t.ID, t.Status, t.Title, t.PRURL, t.Rounds, clip(t.Note, 200))
	}
	b.WriteString(`
Look back on them. Give your owner a short report: what users have now that they did not have yesterday, what waits for them, and what is stuck. Then look for what to do better: where work was sent back or got stuck for a reason that will come again, record a lesson in that project; where the pace does not fit the quota left, change the tactics; where a project has merged changes its users are waiting for, propose a release.`)
	return e.tell(f.ID, b.String())
}
