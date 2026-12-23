package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/saltbo/midwatch/internal/store"
)

// The verbs that change something.

func (c *call) sum() (string, error) {
	if len(c.args) < 2 {
		return "", errors.New("the summary of what? Name its type and its key")
	}
	o, err := c.find(c.args[0], c.args[1])
	if err != nil {
		return "", err
	}
	text, err := c.text(2)
	if err != nil {
		return "", err
	}
	if len(text) > 4000 {
		return "", errors.New("a summary that long is none: keep it under 4000 characters")
	}
	o.Head, o.HeadRev = text, o.Rev
	return "kept\n", store.Update(c.e.Store, &o, "head", "head_rev")
}

func (c *call) learn() (string, error) {
	at, err := c.project()
	if err != nil {
		return "", err
	}
	if key := c.opt("drop"); key != "" {
		o, err := c.find("core/lesson", key)
		if err != nil {
			return "", err
		}
		_, _, err = c.e.Store.Commit(store.Scope{Fleet: o.FleetID, Project: o.ProjectID}, c.actor(), store.Put{Type: o.Type, Key: o.Key, Patch: map[string]any{"status": "dropped"}, Note: strings.Join(c.args, " ")})
		return "dropped\n", err
	}
	text, err := c.text(0)
	if err != nil {
		return "", err
	}
	key, err := c.e.Learn(at, c.actor(), text)
	return fmt.Sprintf("lesson %s\n", key), err
}

func (c *call) decide() (string, error) {
	at, err := c.project()
	if err != nil {
		return "", err
	}
	text, err := c.text(0)
	if err != nil {
		return "", err
	}
	whose := owner
	if c.Kind() == store.Office || c.opt("mine") != "" {
		whose = "captain"
	}
	key, err := c.e.Decide(at, c.actor(), text, whose, c.opt("replaces"))
	return fmt.Sprintf("decision %s, by the %s\n", key, whose), err
}

func (c *call) handbookSet() (string, error) {
	if len(c.args) == 0 {
		return "", errors.New("which page?")
	}
	at, err := c.project()
	if err != nil {
		return "", err
	}
	text, err := c.text(1)
	if err != nil {
		return "", err
	}
	key := c.args[0]
	patch := map[string]any{"text": text, "status": "active"}
	old, err := c.e.Store.Object(at, "core/handbook", key)
	if errors.Is(err, store.ErrNotFound) {
		if c.opt("for") == "" {
			return "", errors.New("say who the page is --for: captain, crew, secretary or all")
		}
		patch["title"] = key
	} else if err != nil {
		return "", err
	}
	for _, k := range []string{"for", "title"} {
		if v := c.opt(k); v != "" {
			patch[k] = v
		}
	}
	o, changed, err := c.e.Store.Commit(at, c.actor(), store.Put{Type: "core/handbook", Key: key, Patch: patch, Note: c.opt("why")})
	if err != nil {
		return "", err
	}
	if !changed {
		return "that is what it says already\n", nil
	}
	if o.Text("for") != "crew" { // the crew has it from the next job on
		if err := c.e.notify(c.e.Store, fmt.Sprintf("The page %s of the handbook changed: `mw handbook %s`", key, key), "fleet_id = ? AND kind IN ('chat', 'office') AND id <> ?", c.Fleet.ID, c.Session.ID); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("revision %d (was %d). It holds for every session that starts from now on.\n", o.Rev, old.Rev), nil
}

func (c *call) handbookDrop() (string, error) {
	if len(c.args) == 0 {
		return "", errors.New("which page?")
	}
	o, err := c.find("core/handbook", c.args[0])
	if err != nil {
		return "", err
	}
	_, _, err = c.e.Store.Commit(store.Scope{Fleet: o.FleetID, Project: o.ProjectID}, c.actor(), store.Put{Type: o.Type, Key: o.Key, Patch: map[string]any{"status": "dropped"}, Note: c.opt("why")})
	return "dropped\n", err
}

func (c *call) revert() (string, error) {
	if len(c.args) < 2 {
		return "", errors.New("name what goes back, and the revision")
	}
	key := map[string]string{"settings": settingsKey, "toolbox": toolboxKey}[c.args[0]]
	if key == "" {
		key = c.args[1]
	}
	rev, err := strconv.ParseInt(c.args[len(c.args)-1], 10, 64)
	if err != nil {
		return "", fmt.Errorf("%q is not a revision", c.args[len(c.args)-1])
	}
	o, err := c.find("core/"+c.args[0], key)
	if err != nil {
		return "", err
	}
	return "done\n", c.e.RevertObject(c.Fleet.ID, o.ID, rev, c.actor(), c.opt("why"))
}

func (c *call) letter(id int64) (store.Mail, error) {
	m, err := store.One[store.Mail](c.e.Store, "WHERE id = ? AND fleet_id = ?", id, c.Fleet.ID)
	if err != nil {
		return m, fmt.Errorf("there is no mail %d", id)
	}
	return m, nil
}

func (c *call) mailRead() (string, error) {
	if len(c.args) == 0 {
		return "", errors.New("which mail? `mw mail` lists it")
	}
	most := 2500
	if c.opt("full") != "" {
		most = 0
	}
	var b strings.Builder
	for i := range c.args {
		id, err := c.id(i, "mail")
		if err != nil {
			return "", err
		}
		m, err := c.letter(id)
		if err != nil {
			return "", err
		}
		var text string
		var rev int64
		if m.JobID != nil {
			j, err := store.Get[store.Job](c.e.Store, *m.JobID)
			if err != nil {
				return "", err
			}
			rev = j.Rev
			text, err = c.e.renderJob(j)
			if err != nil {
				return "", err
			}
		} else {
			o, err := store.Get[store.Object](c.e.Store, *m.ObjectID)
			if err != nil {
				return "", err
			}
			rev = o.Rev
			if text, err = c.e.render(o, m.FromRev, most); err != nil {
				return "", err
			}
		}
		if err := c.e.Store.Exec("UPDATE mail SET read_rev = ?, rung_rev = max(rung_rev, to_rev) WHERE id = ?", rev, id); err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "# Mail %d: %s\n%s\n", m.ID, m.Subject, text)
	}
	return b.String(), nil
}

func (c *call) mailDone() (string, error) {
	var ids []int64
	for i := range c.args {
		id, err := c.id(i, "mail")
		if err != nil {
			break
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return "", errors.New("which mail?")
	}
	outcome, err := c.text(len(ids))
	if err != nil {
		return "", errors.New("say what came of it")
	}
	var b strings.Builder
	for _, id := range ids {
		if _, err := c.letter(id); err != nil {
			return b.String(), err
		}
		closed, err := c.e.Store.Ack(id, outcome)
		if err != nil {
			return b.String(), err
		}
		if closed {
			fmt.Fprintf(&b, "mail %d is closed\n", id)
		} else {
			fmt.Fprintf(&b, "mail %d stays open: more came since you read it\n", id)
		}
	}
	return b.String(), nil
}

func (c *call) mailLater() (string, error) {
	id, err := c.id(0, "mail")
	if err != nil {
		return "", err
	}
	m, err := c.letter(id)
	if err != nil {
		return "", err
	}
	d, err := duration(c.opt("for"))
	if err != nil {
		return "", err
	}
	why, err := c.text(1)
	if err != nil {
		return "", errors.New("say what you wait for")
	}
	m.Until, m.Why, m.RungRev = store.Stamp(time.Now().Add(d)), why, 0
	return "put off until " + m.Until + "\n", store.Update(c.e.Store, &m, "until", "why", "rung_rev")
}

// duration reads a time such as 45m, 6h or 2d.
func duration(s string) (time.Duration, error) {
	if n, ok := strings.CutSuffix(s, "d"); ok {
		if v, err := strconv.Atoi(n); err == nil {
			return time.Duration(v) * 24 * time.Hour, nil
		}
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%q is not a time: write 45m, 6h or 2d", s)
	}
	return d, nil
}

// fill sets what options say of a job.
func (c *call) fill(j *store.Job) error {
	for name, to := range map[string]*string{"title": &j.Title, "model": &j.Model, "backup": &j.Backup} {
		if v := c.opts[name]; v != nil {
			*to = v[len(v)-1]
		}
	}
	if v := c.opts["accept"]; v != nil {
		j.Acceptance = v[0]
		if len(v) > 1 {
			j.Acceptance = "- " + strings.Join(v, "\n- ")
		}
	}
	if v := c.opts["after"]; v != nil {
		j.After = nil
		for _, s := range strings.FieldsFunc(strings.Join(v, ","), func(r rune) bool { return r == ',' || r == ' ' || r == '#' }) {
			id, err := strconv.ParseInt(s, 10, 64)
			if err != nil {
				return fmt.Errorf("--after names jobs by their numbers, and not %q", s)
			}
			j.After = append(j.After, id)
		}
	}
	if v := c.opts["about"]; v != nil {
		j.Refs = nil
		for _, s := range v {
			typ, key, ok := strings.Cut(strings.TrimSpace(s), " ")
			if !ok {
				return fmt.Errorf("--about names a thing by type and key, such as \"github/issue 12\", and not %q", s)
			}
			o, err := c.find(typ, key)
			if err != nil {
				return err
			}
			if o.ProjectID != 0 && o.ProjectID != j.ProjectID {
				return fmt.Errorf("%s %s belongs to another project", typ, key)
			}
			j.Refs = append(j.Refs, o.ID)
		}
	}
	return nil
}

func (c *call) queueAdd() (string, error) {
	at, err := c.project()
	if err != nil {
		return "", err
	}
	if at.Project == 0 {
		ps, err := store.Find[store.Project](c.e.Store, "WHERE fleet_id = ?", c.Fleet.ID)
		if err != nil {
			return "", err
		}
		if len(ps) != 1 {
			return "", errors.New("say for which --project")
		}
		at.Project = ps[0].ID
		c.opts["project"] = []string{ps[0].Name}
	}
	j := store.Job{ProjectID: at.Project, Title: strings.Join(c.args, " "), Brief: strings.TrimSpace(c.stdin)}
	if t := c.opt("in"); t != "" {
		conn, err := store.One[store.Connection](c.e.Store, "WHERE project_id = ? AND target = ?", at.Project, t)
		if err != nil {
			return "", fmt.Errorf("the project is not connected to %s", t)
		}
		j.ConnectionID = conn.ID
	}
	if err := c.fill(&j); err != nil {
		return "", err
	}
	if j, err = c.e.NewJob(c.Fleet.ID, j); err != nil {
		return "", err
	}
	if c.opt("first") != "" {
		if err := c.move(j, "first", 0); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("job %d is in the queue\n", j.ID), nil
}

func (c *call) waiting() (store.Job, error) {
	id, err := c.id(0, "job")
	if err != nil {
		return store.Job{}, err
	}
	j, err := c.e.job(c.Fleet.ID, id)
	if err == nil && j.Status != store.JobQueued {
		err = fmt.Errorf("job %d is %s, and no longer in the queue; `mw job tell` reaches who does it", id, j.Status)
	}
	return j, err
}

func (c *call) queueSet() (string, error) {
	j, err := c.waiting()
	if err != nil {
		return "", err
	}
	if err := c.fill(&j); err != nil {
		return "", err
	}
	if c.opt("brief") != "" {
		if j.Brief = strings.TrimSpace(c.stdin); j.Brief == "" {
			return "", errors.New("--brief takes the new brief from the standard input")
		}
	}
	if err := c.e.checkJob(c.Fleet.ID, j); err != nil {
		return "", err
	}
	j.Note, j.Updated = "", store.Now()
	return "changed\n", store.Update(c.e.Store, &j, "title", "brief", "acceptance", "model", "backup", "after", "refs", "note", "updated")
}

func (c *call) queueMove() (string, error) {
	j, err := c.waiting()
	if err != nil {
		return "", err
	}
	if len(c.args) < 2 {
		return "", errors.New("where to? first, last, or before <id>")
	}
	var before int64
	if c.args[1] == "before" {
		if before, err = c.id(2, "job"); err != nil {
			return "", err
		}
	}
	if err := c.move(j, c.args[1], before); err != nil {
		return "", err
	}
	return c.queue()
}

func (c *call) move(j store.Job, where string, before int64) error {
	js, err := store.Find[store.Job](c.e.Store, "WHERE status = 'queued' AND id <> ? ORDER BY place, id", j.ID)
	if err != nil {
		return err
	}
	if len(js) == 0 {
		return nil
	}
	switch where {
	case "first":
		j.Place = js[0].Place - 1
	case "last":
		j.Place = js[len(js)-1].Place + 1
	case "before":
		found := false
		for i, x := range js {
			if x.ID != before {
				continue
			}
			found = true
			if j.Place = x.Place - 1; i > 0 {
				j.Place = (js[i-1].Place + x.Place) / 2
			}
		}
		if !found {
			return fmt.Errorf("job %d does not wait in the queue", before)
		}
	default:
		return errors.New("where to? first, last, or before <id>")
	}
	return store.Update(c.e.Store, &j, "place")
}

func (c *call) jobTell() (string, error) {
	id, err := c.id(0, "job")
	if err != nil {
		return "", err
	}
	text, err := c.text(1)
	if err != nil {
		return "", err
	}
	return "they hear it with their next step\n", c.e.Tell(c.Fleet.ID, id, text)
}

func (c *call) jobAgain() (string, error) {
	id, err := c.id(0, "job")
	if err != nil {
		return "", err
	}
	if m := c.opt("model"); m != "" {
		j, err := c.e.job(c.Fleet.ID, id)
		if err != nil {
			return "", err
		}
		j.Model = m
		if err := c.e.checkJob(c.Fleet.ID, j); err != nil {
			return "", err
		}
		if err := store.Update(c.e.Store, &j, "model"); err != nil {
			return "", err
		}
	}
	return "it is first in the queue\n", c.e.Again(c.Fleet.ID, id)
}

func (c *call) jobStop() (string, error) {
	id, err := c.id(0, "job")
	if err != nil {
		return "", err
	}
	why, err := c.text(1)
	if err != nil {
		return "", errors.New("say why")
	}
	return "stopped\n", c.e.Stop(c.Fleet.ID, id, why)
}

func (c *call) wake() (string, error) {
	why, err := c.text(0)
	if err != nil {
		return "", errors.New("say what you wait for")
	}
	w := store.Wake{FleetID: c.Fleet.ID, Why: why, Dir: c.dir, Command: c.opt("after"), Created: store.Now()}
	if c.Kind() == store.Crew {
		w.SessionID = c.Session.ID
		if _, err := c.mine(); err != nil {
			return "", err
		}
	}
	switch {
	case c.opt("in") != "":
		d, err := duration(c.opt("in"))
		if err != nil {
			return "", err
		}
		w.At = store.Stamp(time.Now().Add(d))
	case c.opt("at") != "":
		t, err := time.Parse(time.RFC3339, c.opt("at"))
		if err != nil {
			return "", fmt.Errorf("%q is not a time: write 2026-01-31T09:00:00Z", c.opt("at"))
		}
		w.At = store.Stamp(t)
	case w.Command == "":
		return "", errors.New("say when: --in, --at or --after")
	}
	if w.At != "" && w.Command != "" {
		return "", errors.New("either a time or a command")
	}
	if err := store.Insert(c.e.Store, &w); err != nil {
		return "", err
	}
	if c.Kind() == store.Crew {
		return "Set. End your turn now: you are woken here, with what the command printed if you gave one.\n", nil
	}
	return "Set. Your office wakes for it.\n", nil
}

func (c *call) idle() (string, error) {
	why, err := c.text(0)
	if err != nil {
		return "", errors.New("say why nothing is worth doing")
	}
	c.e.Log.Info("the captain is idle", "fleet", c.Fleet.Name, "why", why)
	return "You are not woken for the queue until you add a job.\n", c.e.Store.Exec("UPDATE fleets SET idle = 1 WHERE id = ?", c.Fleet.ID)
}

func (c *call) say() (string, error) {
	text, err := c.text(0)
	if err != nil {
		return "", err
	}
	return "sent. If they answer, they answer in the chat, where you take it from there.\n",
		store.Insert(c.e.Store, &store.Message{FleetID: c.Fleet.ID, Role: store.RoleCaptain, Text: text, Created: store.Now()})
}

func (c *call) modelNote() (string, error) {
	if len(c.args) == 0 {
		return "", errors.New("which model?")
	}
	if _, err := store.ParseModel(c.args[0]); err != nil {
		return "", err
	}
	text, err := c.text(1)
	if err != nil {
		return "", err
	}
	_, _, err = c.e.Store.Commit(store.Scope{Fleet: c.Fleet.ID}, c.actor(), store.Put{Type: "core/model", Key: c.args[0], Patch: map[string]any{"good_at": text}})
	return "noted\n", err
}

func (c *call) card() (string, error) {
	if len(c.args) < 2 {
		return "", errors.New("name the provider, and why now")
	}
	if err := c.e.Card(c.ctx, c.args[0]); err != nil {
		return "", err
	}
	c.e.Log.Info("reset card used", "provider", c.args[0], "why", strings.Join(c.args[1:], " "))
	return "used. The account is read again now.\n", store.Insert(c.e.Store, &store.Message{FleetID: c.Fleet.ID, Role: store.RoleCaptain, Created: store.Now(),
		Text: say(c.Fleet, "I used a reset card of "+title(c.args[0])+": ", "我用了一张 "+title(c.args[0])+" 的重置卡：") + strings.Join(c.args[1:], " ")})
}

func (c *call) projectAdd() (string, error) {
	var ts []Target
	for _, s := range c.opts["connect"] {
		ts = append(ts, target(s))
	}
	p, err := c.e.NewProject(c.ctx, c.Fleet.ID, strings.Join(c.args, " "), c.opt("goal"), ts)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s is in your care\n", p.Name), nil
}

// target reads plugin:target. A target alone belongs to github.
func target(s string) Target {
	if p, t, ok := strings.Cut(s, ":"); ok && !strings.HasPrefix(t, "//") {
		return Target{p, t}
	}
	return Target{Target: s}
}

func (c *call) projectSet() (string, error) {
	if len(c.args) == 0 {
		return "", errors.New("which project?")
	}
	p, err := c.e.Project(c.Fleet.ID, strings.Join(c.args, " "))
	if err != nil {
		return "", err
	}
	if v := c.opts["goal"]; v != nil {
		p.Goal = v[0]
	}
	if v := c.opt("name"); v != "" {
		p.Name = v
	}
	if c.opt("pause") != "" {
		p.Paused = true
	}
	if c.opt("resume") != "" {
		p.Paused = false
	}
	return "changed\n", c.e.SetProject(p)
}

func (c *call) projectConnect() (string, error) {
	if len(c.args) < 2 {
		return "", errors.New("name the project, and what to connect")
	}
	p, err := c.e.Project(c.Fleet.ID, strings.Join(c.args[:len(c.args)-1], " "))
	if err != nil {
		return "", err
	}
	return "connected\n", c.e.Connect(c.ctx, p.ID, target(c.args[len(c.args)-1]))
}

func (c *call) toolboxPublish() (string, error) {
	why, err := c.text(0)
	if err != nil {
		return "", errors.New("say what changed, and why")
	}
	out, err := c.e.Publish(c.ctx, c.Fleet.ID, c.actor(), why)
	return out + "\n", err
}

func (c *call) put() (string, error) {
	if len(c.args) < 2 {
		return "", errors.New("name the type and the key")
	}
	text, err := c.text(2)
	if err != nil {
		return "", err
	}
	var patch map[string]any
	if err := json.Unmarshal([]byte(text), &patch); err != nil {
		return "", fmt.Errorf("the change is a JSON object: %w", err)
	}
	return "kept\n", c.write(c.args[0], c.args[1], patch, c.opt("note"))
}

func (c *call) write(typ, key string, patch map[string]any, note string) error {
	if !strings.HasPrefix(typ, "own/") {
		return fmt.Errorf("%s is not yours to write: plugins report what is outside, and mw has a verb for everything else. Your own types are declared in the toolbox", typ)
	}
	at, err := c.project()
	if err != nil {
		return err
	}
	_, _, err = c.e.Store.Commit(at, c.actor(), store.Put{Type: typ, Key: key, Patch: patch, Note: note})
	return err
}

// mine returns the caller's job, unless it was taken from this session.
func (c *call) mine() (store.Job, error) {
	j, err := store.Get[store.Job](c.e.Store, c.Session.JobID)
	if err == nil && j.SessionID != c.Session.ID {
		err = errors.New("your captain took this job from you: end your turn")
	} else if err == nil && !j.Open() {
		err = fmt.Errorf("your job is %s: end your turn", j.Status)
	}
	return j, err
}

func (c *call) report(status string) (string, error) {
	text, err := c.text(0)
	if err != nil {
		return "", err
	}
	if _, err := c.mine(); err != nil {
		return "", err
	}
	return "Reported. End your turn.\n", c.e.Report(c.Session.JobID, status, text)
}

func (c *call) done() (string, error)  { return c.report(store.JobDone) }
func (c *call) stuck() (string, error) { return c.report(store.JobStuck) }

func (c *call) suggest() (string, error) {
	text, err := c.text(0)
	if err != nil {
		return "", err
	}
	at := store.Scope{Fleet: c.Fleet.ID, Project: c.Session.ProjectID}
	return "your captain will read it\n", c.e.Store.Tx(func(tx *store.Store) error {
		key, err := number(tx, at, "core/suggestion")
		if err != nil {
			return err
		}
		_, _, err = tx.Commit(at, c.actor(), store.Put{Type: "core/suggestion", Key: key, Patch: map[string]any{"text": text, "job": c.Session.JobID, "status": "open"}, Mail: "A suggestion from job " + fmt.Sprint(c.Session.JobID) + ": " + clip(strings.ReplaceAll(text, "\n", " "), 100)})
		if err != nil {
			return err
		}
		// It comes from inside, so no secretary looks at it.
		return tx.Exec("UPDATE mail SET judged_rev = to_rev WHERE object_id IN (SELECT id FROM objects WHERE type = 'core/suggestion')")
	})
}

func (c *call) suggestion() (string, error) {
	if len(c.args) < 2 {
		return "", errors.New("name the suggestion, and taken or declined")
	}
	o, err := c.find("core/suggestion", c.args[0])
	if err != nil {
		return "", err
	}
	_, _, err = c.e.Store.Commit(store.Scope{Fleet: o.FleetID, Project: o.ProjectID}, c.actor(), store.Put{Type: o.Type, Key: o.Key, Patch: map[string]any{"status": c.args[1]}, Note: c.opt("why")})
	return "noted\n", err
}
