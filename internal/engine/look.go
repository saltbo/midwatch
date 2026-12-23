package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/saltbo/midwatch/internal/store"
)

// The verbs that only look.

// all returns the objects of a type that the caller sees.
func (c *call) all(typ string) ([]store.Object, error) {
	if _, err := c.e.Store.TypeOf(c.Fleet.ID, typ); err != nil {
		return nil, err
	}
	at, err := c.project()
	if err != nil {
		return nil, err
	}
	return store.Find[store.Object](c.e.Store, "WHERE fleet_id = ? AND type = ? AND (? = 0 OR project_id IN (0, ?)) ORDER BY id DESC", at.Fleet, typ, at.Project, at.Project)
}

// find returns the object with a key, or with a key that ends in "#" and the
// given one, since "#12" is enough while one thing is called so.
func (c *call) find(typ, key string) (store.Object, error) {
	if _, err := c.e.Store.TypeOf(c.Fleet.ID, typ); err != nil {
		return store.Object{}, err
	}
	at, err := c.project()
	if err != nil {
		return store.Object{}, err
	}
	key = strings.TrimPrefix(key, "#")
	got, err := store.Find[store.Object](c.e.Store, "WHERE fleet_id = ? AND type = ? AND (? = 0 OR project_id IN (0, ?)) AND (key = ? OR substr(key, -?) = ?) ORDER BY id",
		at.Fleet, typ, at.Project, at.Project, key, len([]rune(key))+1, "#"+key)
	if err != nil {
		return store.Object{}, err
	}
	switch len(got) {
	case 0:
		return store.Object{}, fmt.Errorf("there is no %s %s: %w", typ, key, store.ErrNotFound)
	case 1:
		return got[0], nil
	}
	names := make([]string, len(got))
	for i, o := range got {
		names[i] = o.Key
	}
	return store.Object{}, fmt.Errorf("several are called %s: %s. Name one in full, or its --project", key, strings.Join(names, ", "))
}

func (c *call) limit(n int) int {
	if v, err := strconv.Atoi(c.opt("limit")); err == nil && v > 0 {
		return v
	}
	return n
}

func (c *call) list() (string, error) {
	if len(c.args) == 0 {
		var b strings.Builder
		for _, n := range c.e.Store.TypeNames(c.Fleet.ID) {
			t, err := c.e.Store.TypeOf(c.Fleet.ID, n)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&b, "%s: %s\n", n, strings.Join(slices.Sorted(maps.Keys(t.Fields)), ", "))
		}
		return b.String(), nil
	}
	t, err := c.e.Store.TypeOf(c.Fleet.ID, c.args[0])
	if err != nil {
		return "", err
	}
	os, err := c.all(c.args[0])
	if err != nil {
		return "", err
	}
	for _, f := range c.args[1:] {
		k, v, ok := strings.Cut(f, "=")
		if _, there := t.Fields[k]; !ok || !there {
			return "", fmt.Errorf("%q is not a condition: write field=value, with one of the fields %s", f, strings.Join(slices.Sorted(maps.Keys(t.Fields)), ", "))
		}
		os = slices.DeleteFunc(os, func(o store.Object) bool {
			if l, ok := o.Data[k].([]any); ok {
				return !slices.Contains(l, any(v))
			}
			return value(o.Data[k]) != v
		})
	}
	var b strings.Builder
	n := c.limit(60)
	for i, o := range os {
		if i == n {
			fmt.Fprintf(&b, "… and %d more: --limit %d\n", len(os)-n, len(os))
			break
		}
		fmt.Fprintf(&b, "%s  %s", o.Key, titleOf(o))
		for _, k := range slices.Sorted(maps.Keys(t.Fields)) {
			if f := t.Fields[k]; f.Type == "enum" || f.Type == "string[]" || f.Type == "bool" {
				if s := value(o.Data[k]); s != "" && s != "false" {
					fmt.Fprintf(&b, " · %s: %s", k, s)
				}
			}
		}
		fmt.Fprintf(&b, " · changed %s\n", ago(o.Updated))
		if o.Head != "" {
			fmt.Fprintf(&b, "    %s\n", clip(strings.ReplaceAll(o.Head, "\n", " "), 240))
		}
	}
	return or(b.String(), "none\n"), nil
}

// render writes an object for an agent: how it stands, and its log from a
// revision on. Long texts are cut at most characters, or not at all when most
// is 0.
func (e *Engine) render(o store.Object, from int64, most int) (string, error) {
	t, err := e.Store.TypeOf(o.FleetID, o.Type)
	if err != nil {
		return "", err
	}
	outside := !strings.HasPrefix(o.Type, "core/") && !strings.HasPrefix(o.Type, "own/")
	var b, long strings.Builder
	fmt.Fprintf(&b, "%s %s · revision %d · changed %s\n", o.Type, o.Key, o.Rev, ago(o.Updated))
	if o.Head != "" {
		behind := ""
		if n := o.Rev - o.HeadRev; n > 0 {
			behind = fmt.Sprintf(", before the last %d changes", n)
		}
		fmt.Fprintf(&b, "In short%s: %s\n", behind, o.Head)
	}
	for _, k := range slices.Sorted(maps.Keys(t.Fields)) {
		v := o.Data[k]
		if v == nil {
			continue
		}
		f := t.Fields[k]
		if f.Type != "blob" && f.Type != "text" {
			if s := value(v); s != "" {
				fmt.Fprintf(&b, "%s: %s\n", k, s)
			}
			continue
		}
		s, _ := v.(string)
		if f.Type == "blob" {
			if s, err = e.Store.Blob(s); err != nil {
				return "", err
			}
		}
		if strings.TrimSpace(s) == "" {
			continue
		}
		fmt.Fprintf(&long, "\n%s:\n%s\n", k, enclose(cut(s, most), outside))
	}
	b.WriteString(long.String())
	from = max(from, 1)
	entries, err := store.Find[store.Entry](e.Store, "WHERE object_id = ? AND rev >= ? ORDER BY rev", o.ID, from)
	if err != nil {
		return "", err
	}
	b.WriteString("\nWhat happened")
	if from > 1 {
		fmt.Fprintf(&b, " since revision %d", from)
	}
	b.WriteString(":\n")
	for _, x := range entries {
		line, err := e.entry(t, x, most, outside)
		if err != nil {
			return "", err
		}
		b.WriteString(line)
	}
	return b.String(), nil
}

func cut(s string, most int) string {
	if most == 0 {
		return s
	}
	return clip(s, most)
}

func enclose(s string, outside bool) string {
	if outside {
		return report(s)
	}
	return s
}

func (e *Engine) entry(t store.Type, x store.Entry, most int, outside bool) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "- %d, %s, %s", x.Rev, ago(x.At), x.Actor)
	if x.SessionID != 0 {
		fmt.Fprintf(&b, " in session %d", x.SessionID)
	}
	if x.Event != "" {
		b.WriteString(": " + x.Event)
	}
	var changed []string
	for _, k := range slices.Sorted(maps.Keys(x.Patch)) {
		if f := t.Fields[k]; x.Rev > 1 && f.Type != "blob" && f.Type != "text" {
			changed = append(changed, k+" → "+or(value(x.Patch[k]), "nothing"))
		} else if x.Rev > 1 {
			changed = append(changed, k+" changed")
		}
	}
	if len(changed) > 0 {
		fmt.Fprintf(&b, " (%s)", clip(strings.Join(changed, "; "), 500))
	}
	if x.Note != "" {
		b.WriteString(". " + x.Note)
	}
	b.WriteString("\n")
	ev := t.Events[x.Event]
	for _, k := range slices.Sorted(maps.Keys(x.Payload)) {
		// Quota news has structured fields for the app, while news remains the
		// single sentence agents have always read.
		if x.Event == "shifted" && x.Payload["news"] != nil && x.Payload["change"] != nil && k != "news" {
			continue
		}
		s := value(x.Payload[k])
		if ev[k].Type == "blob" {
			var err error
			if s, err = e.Store.Blob(s); err != nil {
				return "", err
			}
			if strings.TrimSpace(s) != "" {
				fmt.Fprintf(&b, "%s\n", enclose(cut(s, most), outside))
			}
		} else if s != "" {
			fmt.Fprintf(&b, "  %s: %s\n", k, s)
		}
	}
	return b.String(), nil
}

func (c *call) show() (string, error) {
	if len(c.args) < 2 {
		return "", errors.New("show what? Name its type and its key")
	}
	if c.args[0] == "job" {
		return c.job()
	}
	o, err := c.find(c.args[0], c.args[1])
	if err != nil {
		return "", err
	}
	most, from := 3000, max(1, o.Rev-9)
	if c.opt("full") != "" {
		most, from = 0, 1
	}
	text, err := c.e.render(o, from, most)
	if err != nil {
		return "", err
	}
	linked, err := c.e.Store.Pointing(o.ID)
	if err != nil {
		return "", err
	}
	for _, l := range linked {
		text += fmt.Sprintf("Referred to by %s %s %s\n", l.Type, l.Key, titleOf(l))
	}
	jobs, err := store.Find[store.Job](c.e.Store, "WHERE id IN (SELECT jobs.id FROM jobs, json_each(jobs.refs) WHERE json_each.value = ?) ORDER BY id", o.ID)
	if err != nil {
		return "", err
	}
	for _, j := range jobs {
		text += fmt.Sprintf("Job %d (%s) is about it: %s\n", j.ID, j.Status, j.Title)
	}
	return text, nil
}

func (c *call) log() (string, error) {
	if len(c.args) < 2 {
		return "", errors.New("the log of what? Name its type and its key")
	}
	o, err := c.find(c.args[0], c.args[1])
	if err != nil {
		return "", err
	}
	t, err := c.e.Store.TypeOf(c.Fleet.ID, o.Type)
	if err != nil {
		return "", err
	}
	from, _ := strconv.ParseInt(c.opt("from"), 10, 64)
	es, err := store.Find[store.Entry](c.e.Store, "WHERE object_id = ? AND rev >= ? ORDER BY rev", o.ID, from)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, x := range es {
		line, err := c.e.entry(t, x, 1500, !strings.HasPrefix(o.Type, "core/") && !strings.HasPrefix(o.Type, "own/"))
		if err != nil {
			return "", err
		}
		b.WriteString(line)
	}
	return b.String(), nil
}

// own checks that the caller may see a job or a session of a project.
func (c *call) own(project int64) bool {
	return c.Kind() != store.Crew || project == c.Session.ProjectID
}

func (c *call) job() (string, error) {
	id, err := c.id(1, "job")
	if err != nil {
		return "", err
	}
	j, err := c.e.job(c.Fleet.ID, id)
	if err != nil {
		return "", err
	}
	if !c.own(j.ProjectID) {
		return "", fmt.Errorf("there is no job %d", id)
	}
	return c.e.renderJob(j)
}

func (e *Engine) renderJob(j store.Job) (string, error) {
	p, err := store.Get[store.Project](e.Store, j.ProjectID)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Job %d: %s\n%s, in %s, changed %s\n", j.ID, j.Title, j.Status, p.Name, ago(j.Updated))
	f, err := store.Get[store.Fleet](e.Store, p.FleetID)
	if err != nil {
		return "", err
	}
	set, err := e.settings(f.ID)
	if err != nil {
		return "", err
	}
	if note := e.noteNow(f, set, j); note != "" {
		fmt.Fprintf(&b, "Note: %s\n", note)
	}
	if j.Model != "" {
		fmt.Fprintf(&b, "Model: %s", j.Model)
		if j.Backup != "" {
			fmt.Fprintf(&b, ", or %s", j.Backup)
		}
		b.WriteString("\n")
	}
	if len(j.After) > 0 {
		fmt.Fprintf(&b, "After jobs: %s\n", strings.Trim(fmt.Sprint(j.After), "[]"))
	}
	for _, id := range j.Refs {
		if o, err := store.Get[store.Object](e.Store, id); err == nil {
			fmt.Fprintf(&b, "About: %s %s %s\n", o.Type, o.Key, titleOf(o))
		}
	}
	ss, err := store.Find[store.Session](e.Store, "WHERE job_id = ? ORDER BY id", j.ID)
	if err != nil {
		return "", err
	}
	for _, s := range ss {
		took := ""
		if j.Started != "" && s.Ended != "" {
			took = ", ended " + ago(s.Ended)
		}
		fmt.Fprintf(&b, "Session %d: %s, %s, began %s%s %s\n", s.ID, s.Model, s.Status, ago(s.Started), took, s.Error)
	}
	fmt.Fprintf(&b, "\nBrief:\n%s\n\nDone when:\n%s\n", j.Brief, j.Acceptance)
	if j.Result != "" {
		fmt.Fprintf(&b, "\nReport:\n%s\n", j.Result)
	}
	return b.String(), nil
}

func like(words []string, column string) (string, []any) {
	var cond []string
	var args []any
	esc := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)
	for _, w := range words {
		cond = append(cond, column+` LIKE ? ESCAPE '\'`)
		args = append(args, "%"+esc.Replace(w)+"%")
	}
	return "(" + strings.Join(cond, " AND ") + ")", args
}

// around cuts a text to what surrounds a word.
func around(s, word string) string {
	s = strings.Join(strings.Fields(s), " ")
	i := strings.Index(strings.ToLower(s), strings.ToLower(word))
	if i < 0 || i > len(s) {
		return clip(s, 240)
	}
	from, to := max(0, i-120), min(len(s), i+200)
	return strings.ToValidUTF8(s[from:to], "")
}

func (c *call) recall() (string, error) {
	if len(c.args) == 0 {
		return "", errors.New("recall what? Give the words to look for")
	}
	at, err := c.project()
	if err != nil {
		return "", err
	}
	words := strings.Fields(strings.Join(c.args, " "))
	n := c.limit(12)
	db := c.e.Store
	var b strings.Builder
	cond, args := like(words, "(key || ' ' || data || ' ' || head)")
	os, err := store.Find[store.Object](db, "WHERE fleet_id = ? AND (? = 0 OR project_id IN (0, ?)) AND type NOT IN ('core/toolbox', 'core/settings') AND "+cond+" ORDER BY updated DESC LIMIT ?", append(append([]any{at.Fleet, at.Project, at.Project}, args...), n)...)
	if err != nil {
		return "", err
	}
	for _, o := range os {
		fmt.Fprintf(&b, "%s %s  %s\n", o.Type, o.Key, titleOf(o))
	}
	cond, args = like(words, "(title || ' ' || brief || ' ' || result || ' ' || note)")
	js, err := store.Find[store.Job](db, "WHERE project_id IN (SELECT id FROM projects WHERE fleet_id = ? AND ? IN (0, id)) AND "+cond+" ORDER BY id DESC LIMIT ?", append(append([]any{at.Fleet, at.Project}, args...), n)...)
	if err != nil {
		return "", err
	}
	for _, j := range js {
		fmt.Fprintf(&b, "job %d (%s)  %s\n", j.ID, j.Status, j.Title)
	}
	// What the captain and its owner said is not for the crew.
	who := "AND sessions.kind <> 'chat'"
	if c.Kind() != store.Crew {
		who = ""
	}
	cond, args = like(words, "text")
	ls, err := store.Find[store.Line](db, "WHERE role = 'agent' AND session_id IN (SELECT id FROM sessions WHERE fleet_id = ? AND (? = 0 OR project_id = ?) "+who+") AND "+cond+" ORDER BY id DESC LIMIT ?", append(append([]any{at.Fleet, at.Project, at.Project}, args...), n)...)
	if err != nil {
		return "", err
	}
	for _, l := range ls {
		fmt.Fprintf(&b, "session %d line %d  …%s…\n", l.SessionID, l.ID, around(l.Text, words[0]))
	}
	if b.Len() == 0 {
		return "nothing. Try fewer or other words: every word must be there.\n", nil
	}
	b.WriteString("\nRead on with `mw show <type> <key>`, `mw show job <id>`, or `mw session read <id> --from <line>`.\n")
	return b.String(), nil
}

func (c *call) sessions() (string, error) {
	at, err := c.project()
	if err != nil {
		return "", err
	}
	ss, err := store.Find[store.Session](c.e.Store, "WHERE fleet_id = ? AND (? = 0 OR project_id = ?) ORDER BY id DESC LIMIT ?", at.Fleet, at.Project, at.Project, c.limit(30))
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, s := range ss {
		what := s.Kind
		if s.JobID != 0 {
			j, err := store.Get[store.Job](c.e.Store, s.JobID)
			if err != nil {
				return "", err
			}
			what = fmt.Sprintf("job %d, %s", j.ID, j.Title)
		}
		fmt.Fprintf(&b, "%d  %s · %s · %s · began %s\n", s.ID, what, s.Model, s.Status, ago(s.Started))
	}
	return or(b.String(), "none\n"), nil
}

func (c *call) session() (string, error) {
	id, err := c.id(0, "session")
	if err != nil {
		return "", err
	}
	s, err := store.Get[store.Session](c.e.Store, id)
	if err != nil || s.FleetID != c.Fleet.ID || !c.own(s.ProjectID) {
		return "", fmt.Errorf("there is no session %d", id)
	}
	if s.Status == store.SessionRunning && s.Ref != "" && s.ID != c.Session.ID {
		if _, err := c.e.transcribe(c.ctx, s); err != nil {
			return "", err
		}
	}
	from, _ := strconv.ParseInt(c.opt("from"), 10, 64)
	ls, err := store.Find[store.Line](c.e.Store, "WHERE session_id = ? AND id >= ? ORDER BY id", id, from)
	if err != nil {
		return "", err
	}
	most, n := 1500, 40
	if c.opt("full") != "" {
		most, n = 0, len(ls)
	}
	if v, err := strconv.Atoi(c.opt("last")); err == nil && v > 0 {
		ls = ls[max(0, len(ls)-v):]
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Session %d, %s, %s, began %s\n", s.ID, s.Kind, s.Model, ago(s.Started))
	for i, l := range ls {
		if i == n {
			fmt.Fprintf(&b, "\n… %d more lines: --from %d, or --last 5\n", len(ls)-n, l.ID)
			break
		}
		fmt.Fprintf(&b, "\n[%d] %s:\n%s\n", l.ID, l.Role, cut(l.Text, most))
	}
	return b.String(), nil
}

func (c *call) status() (string, error) { return c.e.status(c.Fleet, c.Session) }

// status says how things stand, as far as a session sees them.
func (e *Engine) status(f store.Fleet, s store.Session) (string, error) {
	var b strings.Builder
	if s.Kind == store.Crew {
		j, err := store.Get[store.Job](e.Store, s.JobID)
		if err != nil {
			return "", err
		}
		text, err := e.renderJob(j)
		if err != nil {
			return "", err
		}
		others, err := store.Find[store.Job](e.Store, "WHERE project_id = ? AND id <> ? AND status IN ('running', 'waiting') ORDER BY id", j.ProjectID, j.ID)
		if err != nil {
			return "", err
		}
		b.WriteString("You are at " + text)
		for _, o := range others {
			fmt.Fprintf(&b, "\nMeanwhile job %d is %s: %s", o.ID, o.Status, o.Title)
		}
		return b.String(), nil
	}
	set, err := e.settings(f.ID)
	if err != nil {
		return "", err
	}
	fmt.Fprintf(&b, "Fleet %s, %s", f.Name, time.Now().Format("Monday 2006-01-02 15:04 MST"))
	if f.Paused {
		b.WriteString(", PAUSED by its owner: no job starts")
	}
	if f.Idle {
		b.WriteString(", idle: you said there is no work worth queueing")
	}
	b.WriteString("\n")
	ps, err := store.Find[store.Project](e.Store, "WHERE fleet_id = ? ORDER BY id", f.ID)
	if err != nil {
		return "", err
	}
	for _, p := range ps {
		fmt.Fprintf(&b, "\nProject %s", p.Name)
		if p.Paused {
			b.WriteString(" (paused)")
		}
		if p.Goal != "" {
			fmt.Fprintf(&b, ": %s", p.Goal)
		}
		b.WriteString("\n")
		cs, err := store.Find[store.Connection](e.Store, "WHERE project_id = ? ORDER BY id", p.ID)
		if err != nil {
			return "", err
		}
		for _, c := range cs {
			fmt.Fprintf(&b, "  %s %s, looked at %s", c.Plugin, c.Target, ago(c.Polled))
			if c.Path != "" {
				fmt.Fprintf(&b, "; a clone for reading: %s", c.Path)
			}
			if c.Error != "" {
				fmt.Fprintf(&b, "; the last look failed: %s", c.Error)
			}
			b.WriteString("\n")
		}
	}
	mail, err := e.mailList(f, 25)
	if err != nil {
		return "", err
	}
	queue, err := e.queueList(f, set)
	if err != nil {
		return "", err
	}
	quota, err := e.quotaText(f)
	if err != nil {
		return "", err
	}
	fmt.Fprintf(&b, "\n# Mail\n%s\n# Jobs\n%s\n# Quota\n%s", mail, queue, quota)
	wakes, err := store.Find[store.Wake](e.Store, "WHERE fleet_id = ? AND session_id = 0 AND done = 0 ORDER BY id", f.ID)
	if err != nil {
		return "", err
	}
	for i, w := range wakes {
		if i == 0 {
			b.WriteString("\n# Wakes\n")
		}
		fmt.Fprintf(&b, "%s: %s\n", wakeWhen(w), w.Why)
	}
	return b.String(), nil
}

func wakeWhen(w store.Wake) string {
	if w.At != "" {
		return w.At
	}
	if w.Command != "" {
		if w.Due {
			return "after `" + w.Command + "` ended"
		}
		return "when `" + w.Command + "` ends"
	}
	if w.Due {
		return "already due"
	}
	return "when this is due"
}

func (e *Engine) mailList(f store.Fleet, most int) (string, error) {
	ms, err := store.Find[store.Mail](e.Store, "WHERE fleet_id = ? AND state = 'open' ORDER BY urgent DESC, id", f.ID)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for i, m := range ms {
		if i == most {
			fmt.Fprintf(&b, "… and %d more: `mw mail`\n", len(ms)-most)
			break
		}
		fmt.Fprintf(&b, "%d  %s · %s", m.ID, m.Subject, ago(m.Updated))
		if m.Urgent {
			b.WriteString(" · urgent")
		}
		if m.Why != "" {
			fmt.Fprintf(&b, " (secretary: %s)", m.Why)
		}
		if m.Until > store.Now() {
			fmt.Fprintf(&b, " · put off until %s", m.Until)
		}
		if m.ReadRev >= m.ToRev {
			b.WriteString(" · read")
		}
		b.WriteString("\n")
	}
	return or(b.String(), "none\n"), nil
}

func (e *Engine) queueList(f store.Fleet, set Settings) (string, error) {
	js, err := store.Find[store.Job](e.Store, `WHERE project_id IN (SELECT id FROM projects WHERE fleet_id = ?) AND status NOT IN ('done', 'cancelled')
		ORDER BY status = 'queued', place, id`, f.ID)
	if err != nil {
		return "", err
	}
	count := map[string]int{}
	for _, j := range js {
		count[j.Status]++
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d of %d seats taken; %d jobs wait in the queue, %d for something outside, %d are stuck\n", count[store.JobRunning], set.Seats, count[store.JobQueued], count[store.JobWaiting], count[store.JobStuck])
	for _, j := range js {
		fmt.Fprintf(&b, "%d  %s: %s", j.ID, j.Status, j.Title)
		if j.Model != "" {
			fmt.Fprintf(&b, " · %s", j.Model)
		}
		if j.Status == store.JobRunning {
			fmt.Fprintf(&b, " · since %s", ago(j.Started))
		}
		if note := e.noteNow(f, set, j); note != "" {
			fmt.Fprintf(&b, " · %s", clip(note, 200))
		}
		b.WriteString("\n")
	}
	return b.String(), nil
}

func (e *Engine) quotaText(f store.Fleet) (string, error) {
	as, err := store.Find[store.Account](e.Store, "ORDER BY provider")
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, a := range as {
		fmt.Fprintf(&b, "%s", a.Provider)
		if a.Plan != "" {
			fmt.Fprintf(&b, " (%s)", a.Plan)
		}
		if a.Error != "" && len(a.Windows) == 0 {
			fmt.Fprintf(&b, ": could not be read: %s\n", a.Error)
			continue
		}
		for _, w := range a.Windows {
			left := ""
			if t, err := time.Parse(time.RFC3339, w.Resets); err == nil {
				left = ", starts again in " + span(time.Until(t))
			}
			fmt.Fprintf(&b, "; %s: %.0f%% used%s", w.Name, w.Used, left)
		}
		fmt.Fprintf(&b, "; %d%% of the week is kept for your owner", a.Reserve)
		if l, err := store.One[store.Allotment](e.Store, "WHERE fleet_id = ? AND provider = ?", f.ID, a.Provider); err == nil {
			fmt.Fprintf(&b, "; this fleet may use %d%% of it and used about %.0f%%", l.Share, l.Spent)
		}
		if a.Cards > 0 {
			fmt.Fprintf(&b, "; %s", cards(a))
		}
		if no, err := e.room(f, a.Provider); err != nil {
			return "", err
		} else if no != nil {
			fmt.Fprintf(&b, ". Nothing new starts on it: %s", no.text(f))
		}
		b.WriteString("\n")
	}
	return or(b.String(), "not read yet\n"), nil
}

func (c *call) quota() (string, error) { return c.e.quotaText(c.Fleet) }

func (c *call) mail() (string, error) { return c.e.mailList(c.Fleet, 200) }

func (c *call) queue() (string, error) {
	set, err := c.e.settings(c.Fleet.ID)
	if err != nil {
		return "", err
	}
	return c.e.queueList(c.Fleet, set)
}

func (c *call) chat() (string, error) {
	n, err := strconv.Atoi(or(c.opt("last"), "20"))
	if err != nil {
		return "", err
	}
	ms, err := store.Find[store.Message](c.e.Store, "WHERE fleet_id = ? ORDER BY id DESC LIMIT ?", c.Fleet.ID, n)
	if err != nil {
		return "", err
	}
	slices.Reverse(ms)
	var b strings.Builder
	for _, m := range ms {
		fmt.Fprintf(&b, "%s, %s:\n%s\n\n", m.Role, ago(m.Created), m.Text)
	}
	return b.String(), nil
}

func (c *call) handbook() (string, error) {
	at, err := c.project()
	if err != nil {
		return "", err
	}
	ps, err := store.Find[store.Object](c.e.Store, "WHERE fleet_id = ? AND (? = 0 OR project_id IN (0, ?)) AND type = 'core/handbook' AND json_extract(data, '$.status') = 'active' ORDER BY project_id, key", at.Fleet, at.Project, at.Project)
	if err != nil {
		return "", err
	}
	names := map[int64]string{}
	projects, err := store.Find[store.Project](c.e.Store, "WHERE fleet_id = ?", c.Fleet.ID)
	if err != nil {
		return "", err
	}
	for _, p := range projects {
		names[p.ID] = p.Name
	}
	var b strings.Builder
	for _, p := range ps {
		if len(c.args) > 0 && c.args[0] != p.Key {
			continue
		}
		fmt.Fprintf(&b, "%s: %s · for %s · %s · revision %d, %s\n", p.Key, p.Text("title"), p.Text("for"), or(names[p.ProjectID], "every project"), p.Rev, ago(p.Updated))
		if len(c.args) > 0 {
			text, err := c.e.Store.Blob(p.Text("text"))
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&b, "\n%s\n\n", text)
		}
	}
	return or(b.String(), "there is no such page\n"), nil
}

func (c *call) toolbox() (string, error) {
	t, err := c.e.toolboxOf(c.Fleet.ID)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if t != nil {
		want := strings.Join(c.args, " ")
		if want != "" {
			for name, text := range t.Files {
				if name == "commands/"+strings.ReplaceAll(want, " ", "/")+".ts" {
					return text, nil
				}
			}
			return "", fmt.Errorf("there is no command %q", want)
		}
		fmt.Fprintf(&b, "Version %d\n", t.Version)
		type use struct {
			Command string
			N, Bad  int
		}
		runs, err := store.Find[store.ToolRun](c.e.Store, "WHERE fleet_id = ? AND at > ?", c.Fleet.ID, store.Stamp(time.Now().Add(-14*24*time.Hour)))
		if err != nil {
			return "", err
		}
		used := map[string]*use{}
		for _, r := range runs {
			if used[r.Command] == nil {
				used[r.Command] = &use{}
			}
			used[r.Command].N++
			if r.Error != "" {
				used[r.Command].Bad++
			}
		}
		for _, line := range t.Commands {
			fmt.Fprintf(&b, "%s", line)
			for name, u := range used {
				if strings.HasPrefix(line, "mw "+name+" ") && c.Kind() != store.Crew {
					fmt.Fprintf(&b, " · used %d times in 14 days, failed %d", u.N, u.Bad)
				}
			}
			b.WriteString("\n")
		}
	} else {
		b.WriteString("There is no toolbox yet.\n")
	}
	if c.Kind() != store.Crew {
		fmt.Fprintf(&b, "\nIts sources are in %s, and README.md there says how to write a command. `mw toolbox publish <why>` takes them into use.\n", c.e.Home.Fleet(c.Fleet.ID, "toolbox"))
	}
	return b.String(), nil
}

// Record is how a model did.
type Record struct {
	Model   string `json:"model"`
	Done    int    `json:"done"`
	Stuck   int    `json:"stuck"`
	Running int    `json:"running"`
	Hours   string `json:"hours"` // the middle of how long its finished jobs took
	GoodAt  string `json:"good_at"`
}

// Records are the models at hand and those that were used.
func (e *Engine) Records(fleet int64) ([]Record, error) {
	by := map[string]*Record{}
	var order []string
	get := func(m string) *Record {
		if by[m] == nil {
			by[m] = &Record{Model: m}
			order = append(order, m)
		}
		return by[m]
	}
	ss, err := store.Find[store.Session](e.Store, "WHERE fleet_id = ? AND kind = 'crew' ORDER BY id", fleet)
	if err != nil {
		return nil, err
	}
	took := map[string][]time.Duration{}
	for _, s := range ss {
		j, err := store.Get[store.Job](e.Store, s.JobID)
		if err != nil {
			return nil, err
		}
		r := get(s.Model)
		switch {
		case s.Status == store.SessionRunning:
			r.Running++
		case j.Status == store.JobDone && j.SessionID == s.ID:
			r.Done++
			a, _ := time.Parse(time.RFC3339, s.Started)
			b, _ := time.Parse(time.RFC3339, s.Ended)
			took[s.Model] = append(took[s.Model], b.Sub(a))
		case s.Ref != "" && (j.SessionID != s.ID || j.Status == store.JobStuck):
			r.Stuck++
		}
	}
	for m, ds := range took {
		slices.Sort(ds)
		by[m].Hours = span(ds[len(ds)/2])
	}
	if r, err := e.Runtime(); err == nil {
		for _, m := range r.Models() {
			known := slices.ContainsFunc(order, func(x string) bool { return x == m.String() || strings.HasPrefix(x, m.String()+"@") })
			if !known {
				get(m.String())
			}
		}
	}
	notes, err := store.Find[store.Object](e.Store, "WHERE fleet_id = ? AND type = 'core/model'", fleet)
	if err != nil {
		return nil, err
	}
	for _, o := range notes {
		get(o.Key).GoodAt = o.Text("good_at")
	}
	out := make([]Record, len(order))
	for i, m := range order {
		out[i] = *by[m]
	}
	return out, nil
}

func (c *call) models() (string, error) {
	rs, err := c.e.Records(c.Fleet.ID)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, r := range rs {
		fmt.Fprintf(&b, "%s", r.Model)
		if r.Done+r.Stuck+r.Running > 0 {
			fmt.Fprintf(&b, " · %d done, %d stuck or taken over, %d running", r.Done, r.Stuck, r.Running)
		}
		if r.Hours != "" {
			fmt.Fprintf(&b, ", mostly in %s", r.Hours)
		}
		if r.GoodAt != "" {
			fmt.Fprintf(&b, "\n    %s", r.GoodAt)
		}
		b.WriteString("\n")
	}
	b.WriteString("\nWrite a model as provider/model@effort, such as claude/claude-opus-5-6@high. Any provider set up in the runtime can be named, listed here or not.\n")
	return b.String(), nil
}

func (c *call) set() (string, error) {
	if len(c.args) > 0 {
		change := map[string]any{}
		for _, a := range c.args {
			k, v, ok := strings.Cut(a, "=")
			if !ok {
				return "", fmt.Errorf("%q: write name=value", a)
			}
			change[k] = v
			if n, err := strconv.Atoi(v); err == nil {
				change[k] = n
			}
		}
		if err := c.e.SetSettings(c.Fleet.ID, c.actor(), change, c.opt("why")); err != nil {
			return "", err
		}
	}
	s, err := c.e.settings(c.Fleet.ID)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	about := map[string]string{
		"seats": "how many crew members work at once", "low_water": "you are woken when fewer jobs wait", "ripen": "minutes a finished job waits for company before it wakes you",
		"cycle": "minutes after which you are woken in any case", "poll": "minutes between looks at what is connected",
		"chat": "your model in the chat", "office": "your model in the office", "crew": "the model of a job that names none", "secretary": "the secretary's model, on claude or codex",
	}
	var all map[string]any
	if err := json.Unmarshal(b, &all); err != nil {
		return "", err
	}
	var out strings.Builder
	for _, k := range settingNames() {
		fmt.Fprintf(&out, "%s=%s  %s\n", k, value(all[k]), about[k])
	}
	out.WriteString("\nA model setting can name several, with commas: the first with quota left is used.\n")
	return out.String(), nil
}
