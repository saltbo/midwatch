package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/saltbo/midwatch/internal/runtime"
	"github.com/saltbo/midwatch/internal/store"
)

// poll has a plugin look at what it is connected to, and keeps what it saw.
func (e *Engine) poll(ctx context.Context, fleet, id int64) error {
	c, err := store.Get[store.Connection](e.Store, id)
	if err != nil {
		return err
	}
	fail := func(err error) error {
		c.Error, c.Polled = err.Error(), store.Now()
		return errors.Join(err, store.Update(e.Store, &c, "error", "polled"))
	}
	p, ok := e.Plugins[c.Plugin]
	if !ok {
		return fail(fmt.Errorf("there is no plugin %q", c.Plugin))
	}
	at := store.Scope{Fleet: fleet, Project: c.ProjectID}
	got, err := p.Poll(ctx, c.Target, c.Trunk, c.Cursor, func(typ, key string) (map[string]any, error) {
		return e.Store.Known(at, typ, c.Key(key))
	})
	if err != nil {
		return fail(err)
	}
	// All of a look is kept, or none, so a look that broke off is made again.
	err = e.Store.Tx(func(tx *store.Store) error {
		for _, x := range got.Puts {
			x.Key = c.Key(x.Key)
			if _, _, err := tx.Commit(at, store.Actor{Name: c.Plugin}, x); err != nil {
				return err
			}
		}
		if c.Cursor == "" {
			if err := welcome(tx, fleet, c); err != nil {
				return err
			}
		}
		c.Cursor, c.Polled, c.Error = got.Cursor, store.Now(), ""
		return store.Update(tx, &c, "cursor", "polled", "error")
	})
	if err != nil {
		return fail(err)
	}
	return nil
}

// welcome has the captain look over what was there when a connection was made.
// It is woken for all of it once, and not for one thing after another.
func welcome(tx *store.Store, fleet int64, c store.Connection) error {
	ms, err := store.Find[store.Mail](tx, "WHERE state = 'open' AND object_id IN (SELECT id FROM objects WHERE project_id = ? AND substr(key, 1, ?) = ?)", c.ProjectID, len([]rune(c.Key(""))), c.Key(""))
	if err != nil {
		return err
	}
	for _, m := range ms {
		m.JudgedRev, m.RungRev, m.Why = m.ToRev, m.ToRev, wordsBefore
		if err := store.Update(tx, &m, "judged_rev", "rung_rev", "why"); err != nil {
			return err
		}
	}
	p, err := store.Get[store.Project](tx, c.ProjectID)
	if err != nil {
		return err
	}
	return store.Insert(tx, &store.Wake{FleetID: fleet, Due: true, Created: store.Now(),
		Why: fmt.Sprintf("%s was just connected to the project %s. %d things that were open before are in the mail. Get to know the project before you decide on them.", c.Target, p.Name, len(ms))})
}

const batch = 12

// stepSecretary has a small model say of each new mail from outside whether
// the captain should be woken for it now. That is all it decides: the captain
// sees every mail, whatever the answer.
func (e *Engine) stepSecretary(ctx context.Context, fleet int64) error {
	ms, err := store.Find[store.Mail](e.Store, "WHERE fleet_id = ? AND state = 'open' AND object_id IS NOT NULL AND judged_rev < to_rev AND read_rev < to_rev AND until <= ? ORDER BY id", fleet, store.Now())
	if err != nil || len(ms) == 0 {
		return err
	}
	for _, m := range ms {
		if store.Since(m.Updated) < settle && store.Since(m.Created) < 5*settle {
			return nil // more of a burst may come
		}
	}
	ms = ms[:min(len(ms), batch)]
	answers, err := e.judge(ctx, fleet, ms)
	if err != nil {
		e.Log.Warn("the secretary could not say", "fleet", fleet, "err", err)
	}
	return e.Store.Tx(func(tx *store.Store) error {
		for _, m := range ms {
			// Who cannot tell wakes the captain.
			v, ok := answers[m.ID]
			switch {
			case err != nil:
				v = verdict{Wake: true, Why: wordsUnsaid + clip(err.Error(), 200)}
			case !ok:
				v = verdict{Wake: true, Why: wordsSilent}
			}
			if err := tx.Exec("UPDATE mail SET judged_rev = ?, urgent = max(urgent, ?), why = ? WHERE id = ?", m.ToRev, v.Wake, v.Why, m.ID); err != nil {
				return err
			}
		}
		return nil
	})
}

type verdict struct {
	Mail int64  `json:"mail"`
	Wake bool   `json:"wake"`
	Why  string `json:"why"`
}

func (e *Engine) judge(ctx context.Context, fleet int64, ms []store.Mail) (map[int64]verdict, error) {
	f, err := store.Get[store.Fleet](e.Store, fleet)
	if err != nil {
		return nil, err
	}
	set, err := e.settings(fleet)
	if err != nil {
		return nil, err
	}
	list, err := models(set.Secretary)
	if err != nil {
		return nil, err
	}
	m, waits, err := e.pick(f, list)
	if err != nil {
		return nil, err
	}
	if len(waits) > 0 {
		return nil, errors.New(noteOf(f, waits))
	}
	prompt, err := e.secretaryPrompt(f, ms)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	reply, err := e.Ask(ctx, m, prompt)
	if err != nil {
		return nil, err
	}
	var a struct {
		Mail []verdict `json:"mail"`
	}
	if err := runtime.Answer(reply, &a); err != nil {
		return nil, err
	}
	out := map[int64]verdict{}
	for _, v := range a.Mail {
		out[v.Mail] = v
	}
	return out, nil
}

func (e *Engine) secretaryPrompt(f store.Fleet, ms []store.Mail) (string, error) {
	how, err := e.handbook(store.Scope{Fleet: f.ID}, "secretary")
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, `You are the secretary of a captain who looks after software projects. The captain is asleep. Mail came in. Say of each mail whether to wake the captain for it now, or to leave it for the next time they are up, which is within hours. You decide nothing else: the captain reads every mail either way, and you do not answer, sort or drop any.

%s

%s

# The mail
`, how, untrusted)
	projects := map[int64]string{}
	for _, m := range ms {
		if m.ProjectID != 0 && projects[m.ProjectID] == "" {
			p, err := store.Get[store.Project](e.Store, m.ProjectID)
			if err != nil {
				return "", err
			}
			projects[m.ProjectID] = p.Name
		}
		o, err := store.Get[store.Object](e.Store, *m.ObjectID)
		if err != nil {
			return "", err
		}
		text, err := e.render(o, m.FromRev, 2500)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "\n## Mail %d: %s\nProject: %s\n%s\n", m.ID, m.Subject, or(projects[m.ProjectID], "the whole fleet"), text)
	}
	b.WriteString("\nAnswer with one JSON object that has an entry for every mail, and nothing else:\n{\"mail\": [{\"mail\": 1, \"wake\": true, \"why\": \"a few words, in " + language(f) + "\"}]}\n")
	return b.String(), nil
}
