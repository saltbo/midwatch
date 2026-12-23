package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"
)

// Object is a document of a declared type, as it stands.
type Object struct {
	ID        int64          `db:"id" json:"id"`
	FleetID   int64          `db:"fleet_id" json:"fleet_id"`
	ProjectID int64          `db:"project_id" json:"project_id"` // 0 is the whole fleet
	Type      string         `db:"type" json:"type"`
	Key       string         `db:"key" json:"key"`
	Rev       int64          `db:"rev" json:"rev"`
	Data      map[string]any `db:"data" json:"data"`
	Head      string         `db:"head" json:"head"`         // what an agent said of it, in short
	HeadRev   int64          `db:"head_rev" json:"head_rev"` // the revision that was said of
	Created   string         `db:"created" json:"created"`
	Updated   string         `db:"updated" json:"updated"`
}

// Text returns a field that holds a text, or "".
func (o Object) Text(field string) string { s, _ := o.Data[field].(string); return s }

// Int returns a field that holds a whole number, or 0.
func (o Object) Int(field string) int64 {
	switch n := o.Data[field].(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	}
	return 0
}

// Entry is one change of an object.
type Entry struct {
	ID        int64          `db:"id" json:"id"`
	ObjectID  int64          `db:"object_id" json:"object_id"`
	Rev       int64          `db:"rev" json:"rev"`
	Actor     string         `db:"actor" json:"actor"` // owner, captain, crew, or the plugin
	SessionID int64          `db:"session_id" json:"session_id"`
	Event     string         `db:"event" json:"event"`
	Payload   map[string]any `db:"payload" json:"payload"`
	Patch     map[string]any `db:"patch" json:"patch"` // a JSON merge patch
	Note      string         `db:"note" json:"note"`
	At        string         `db:"at" json:"at"`
}

// Scope is whose an object is.
type Scope struct{ Fleet, Project int64 }

// Actor is who changes something.
type Actor struct {
	Name    string
	Session int64
}

// Put is a change to an object, which is made when it is not there.
type Put struct {
	Type    string         `json:"type"`
	Key     string         `json:"key"`
	IfRev   *int64         `json:"if_rev,omitempty"` // refuse when it has moved on; 0 means it must be new
	Patch   map[string]any `json:"patch"`            // a JSON merge patch: null takes a field away
	Event   string         `json:"event,omitempty"`
	Payload map[string]any `json:"payload,omitempty"`
	Note    string         `json:"note,omitempty"`
	Mail    string         `json:"mail,omitempty"` // the subject of the mail this is worth, if any
}

const maxNote = 2000

// Commit makes the change, together with its entry in the log and its mail.
// A change that changes nothing leaves no trace, so a plugin can report what
// it sees each time it looks.
func (s *Store) Commit(at Scope, by Actor, p Put) (o Object, changed bool, err error) {
	err = s.Tx(func(tx *Store) error {
		o, changed, err = tx.commit(at, by, p)
		return err
	})
	return o, changed, err
}

func (s *Store) commit(at Scope, by Actor, p Put) (Object, bool, error) {
	t, err := s.TypeOf(at.Fleet, p.Type)
	if err != nil {
		return Object{}, false, err
	}
	if p.Key == "" || len(p.Key) > 300 {
		return Object{}, false, fmt.Errorf("%s: a key has 1 to 300 characters", p.Type)
	}
	if n := utf8.RuneCountInString(p.Note); n > maxNote {
		return Object{}, false, fmt.Errorf("%s %s: a note has at most %d characters, and this one %d", p.Type, p.Key, maxNote, n)
	}
	o, err := s.Object(at, p.Type, p.Key)
	fresh := errors.Is(err, ErrNotFound)
	if err != nil && !fresh {
		return o, false, err
	}
	if fresh {
		o = Object{FleetID: at.Fleet, ProjectID: at.Project, Type: p.Type, Key: p.Key, Data: map[string]any{}, Created: Now()}
	}
	if p.IfRev != nil && *p.IfRev != o.Rev {
		return o, false, fmt.Errorf("%s %s has moved on: you knew revision %d, and it is at %d. Read it again before you change it", p.Type, p.Key, *p.IfRev, o.Rev)
	}
	next, patch := maps.Clone(o.Data), map[string]any{}
	for name := range next {
		if _, ok := t.Fields[name]; !ok { // the type no longer has it
			delete(next, name)
			patch[name] = nil
		}
	}
	given := map[string]any{}
	for name, v := range p.Patch {
		if v == nil {
			if _, ok := t.Fields[name]; !ok {
				return o, false, s.misfit(p.Type, p.Key, fmt.Errorf("%s: there is no such field", name))
			}
			if _, had := next[name]; had {
				delete(next, name)
				patch[name] = nil
			}
			continue
		}
		given[name] = v
	}
	fitted, err := s.fitAll(at, t.Fields, given, false)
	if err != nil {
		return o, false, s.misfit(p.Type, p.Key, err)
	}
	for name, v := range fitted {
		if !same(next[name], v) {
			next[name], patch[name] = v, v
		}
	}
	for name, f := range t.Fields {
		if _, ok := next[name]; f.Required && !ok {
			return o, false, s.misfit(p.Type, p.Key, fmt.Errorf("%s: is required", name))
		}
	}
	payload := map[string]any{}
	if p.Event != "" {
		ev, ok := t.Events[p.Event]
		if !ok {
			return o, false, s.misfit(p.Type, p.Key, fmt.Errorf("there is no event %q; there are %s", p.Event, strings.Join(slices.Sorted(maps.Keys(t.Events)), ", ")))
		}
		if payload, err = s.fitAll(at, ev, p.Payload, true); err != nil {
			return o, false, s.misfit(p.Type, p.Key+" "+p.Event, err)
		}
	}
	if !fresh && len(patch) == 0 && p.Event == "" && p.Note == "" {
		return o, false, nil
	}
	o.Data, o.Rev, o.Updated = next, o.Rev+1, Now()
	if fresh {
		err = Insert(s, &o)
	} else {
		err = Update(s, &o, "data", "rev", "updated")
	}
	if err != nil {
		return o, false, err
	}
	if err := Insert(s, &Entry{ObjectID: o.ID, Rev: o.Rev, Actor: by.Name, SessionID: by.Session, Event: p.Event, Payload: payload, Patch: patch, Note: p.Note, At: o.Updated}); err != nil {
		return o, false, err
	}
	if err := s.relink(o, t); err != nil {
		return o, false, err
	}
	if p.Mail != "" {
		err = s.Post(Mail{FleetID: at.Fleet, ProjectID: at.Project, ObjectID: &o.ID, Subject: p.Mail, FromRev: o.Rev, ToRev: o.Rev})
	}
	return o, true, err
}

func (s *Store) misfit(typ, key string, err error) error {
	return fmt.Errorf("%s %s was not kept: %w", typ, key, err)
}

// fitAll checks values against fields, and tells of everything wrong at once.
func (s *Store) fitAll(at Scope, fields Fields, in map[string]any, whole bool) (map[string]any, error) {
	out := map[string]any{}
	var errs []error
	find := func(to string, v any) (int64, error) { return s.pointed(at, to, v) }
	for _, name := range slices.Sorted(maps.Keys(in)) {
		f, ok := fields[name]
		if !ok {
			errs = append(errs, fmt.Errorf("%s: there is no such field; there are %s", name, strings.Join(slices.Sorted(maps.Keys(fields)), ", ")))
			continue
		}
		v, err := f.fit(in[name], find, s.keep)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s %w", name, err))
			continue
		}
		out[name] = v
	}
	if whole {
		for name, f := range fields {
			if _, ok := in[name]; f.Required && !ok {
				errs = append(errs, fmt.Errorf("%s: is required", name))
			}
		}
	}
	return out, errors.Join(errs...)
}

// pointed finds what a ref means: an object of the same project, or of the
// whole fleet.
func (s *Store) pointed(at Scope, to string, v any) (int64, error) {
	var o Object
	var err error
	switch x := v.(type) {
	case string:
		o, err = One[Object](s, "WHERE fleet_id = ? AND project_id IN (0, ?) AND type = ? AND key = ? ORDER BY project_id DESC", at.Fleet, at.Project, to, x)
	case float64:
		o, err = One[Object](s, "WHERE fleet_id = ? AND project_id IN (0, ?) AND type = ? AND id = ?", at.Fleet, at.Project, to, int64(x))
	case int64:
		o, err = One[Object](s, "WHERE fleet_id = ? AND project_id IN (0, ?) AND type = ? AND id = ?", at.Fleet, at.Project, to, x)
	default:
		return 0, fmt.Errorf("wants the ID or the key of a %s, and got %s", to, brief(v))
	}
	if errors.Is(err, ErrNotFound) {
		return 0, fmt.Errorf("points at the %s %s, which is not there", to, brief(v))
	}
	return o.ID, err
}

func same(a, b any) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && reflect.DeepEqual(x, y)
}

func (s *Store) relink(o Object, t Type) error {
	if err := s.Exec("DELETE FROM links WHERE src = ?", o.ID); err != nil {
		return err
	}
	for name, f := range t.Fields {
		if !strings.HasPrefix(f.Type, "ref") || o.Data[name] == nil {
			continue
		}
		ids, ok := o.Data[name].([]any)
		if !ok {
			ids = []any{o.Data[name]}
		}
		for _, id := range ids {
			if err := s.Exec("INSERT OR IGNORE INTO links (src, rel, dst) VALUES (?, ?, ?)", o.ID, name, id); err != nil {
				return err
			}
		}
	}
	return nil
}

// Object returns an object by its type and key.
func (s *Store) Object(at Scope, typ, key string) (Object, error) {
	return One[Object](s, "WHERE fleet_id = ? AND project_id = ? AND type = ? AND key = ?", at.Fleet, at.Project, typ, key)
}

// Pointing returns the objects that refer to one.
func (s *Store) Pointing(id int64) ([]Object, error) {
	return Find[Object](s, "WHERE id IN (SELECT src FROM links WHERE dst = ?) ORDER BY id", id)
}

// Was returns an object's data as it stood at a revision.
func (s *Store) Was(id, rev int64) (map[string]any, error) {
	entries, err := Find[Entry](s, "WHERE object_id = ? AND rev <= ? ORDER BY rev", id, rev)
	if err != nil {
		return nil, err
	}
	was := map[string]any{}
	for _, e := range entries {
		for k, v := range e.Patch {
			if v == nil {
				delete(was, k)
			} else {
				was[k] = v
			}
		}
	}
	return was, nil
}

// Revert makes an object what it was at a revision, as a new one.
func (s *Store) Revert(id, rev int64, by Actor, why string) (o Object, err error) {
	err = s.Tx(func(tx *Store) error {
		if o, err = Get[Object](tx, id); err != nil {
			return err
		}
		if rev < 1 || rev >= o.Rev {
			return fmt.Errorf("%s %s is at revision %d, so it cannot go back to %d", o.Type, o.Key, o.Rev, rev)
		}
		was, err := tx.Was(id, rev)
		if err != nil {
			return err
		}
		patch := maps.Clone(was)
		for k := range o.Data {
			if _, ok := was[k]; !ok {
				patch[k] = nil
			}
		}
		// A blob is given as its text.
		t, err := tx.TypeOf(o.FleetID, o.Type)
		if err != nil {
			return err
		}
		for k, v := range patch {
			f, ok := t.Fields[k]
			if !ok {
				delete(patch, k)
			} else if f.Type == "blob" && v != nil {
				if patch[k], err = tx.Blob(v.(string)); err != nil {
					return err
				}
			}
		}
		o, _, err = tx.commit(Scope{o.FleetID, o.ProjectID}, by, Put{Type: o.Type, Key: o.Key, Patch: patch, Note: strings.TrimSpace(fmt.Sprintf("back to revision %d. %s", rev, why))})
		return err
	})
	return o, err
}

const blobPrefix = "sha256:"

// keep writes a text by its hash and returns the name it can be had by. It is
// written before the row that names it, so a name always leads to a text.
func (s *Store) keep(text string) (string, error) {
	if rest, ok := strings.CutPrefix(text, blobPrefix); ok && len(rest) == 64 {
		if _, err := os.Stat(s.blobPath(rest)); err == nil {
			return text, nil
		}
	}
	sum := sha256.Sum256([]byte(text))
	h := hex.EncodeToString(sum[:])
	path := s.blobPath(h)
	if _, err := os.Stat(path); err == nil {
		return blobPrefix + h, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "new-*")
	if err != nil {
		return "", err
	}
	_, werr := f.WriteString(text)
	if err := errors.Join(werr, f.Close()); err != nil {
		return "", errors.Join(err, os.Remove(f.Name()))
	}
	return blobPrefix + h, os.Rename(f.Name(), path)
}

func (s *Store) blobPath(h string) string { return filepath.Join(s.blobs, h[:2], h[2:]) }

// Blob returns the text a blob's name stands for.
func (s *Store) Blob(name string) (string, error) {
	h, ok := strings.CutPrefix(name, blobPrefix)
	if !ok || len(h) != 64 || strings.Trim(h, "0123456789abcdef") != "" {
		return "", fmt.Errorf("%q is not the name of a blob", name)
	}
	b, err := os.ReadFile(s.blobPath(h))
	return string(b), err
}

// Post adds to the open mail about the same thing, or opens one. What came
// while the captain looked at it is told apart by its revision.
func (s *Store) Post(m Mail) error {
	return s.Tx(func(tx *Store) error {
		old, err := One[Mail](tx, "WHERE state = 'open' AND (object_id = ? OR job_id = ?)", m.ObjectID, m.JobID)
		if errors.Is(err, ErrNotFound) {
			m.State, m.Created, m.Updated = MailOpen, Now(), Now()
			return Insert(tx, &m)
		}
		if err != nil {
			return err
		}
		old.Subject, old.ToRev, old.Until, old.Updated = m.Subject, m.ToRev, "", Now()
		old.Urgent = old.Urgent || m.Urgent
		return Update(tx, &old, "subject", "to_rev", "until", "updated", "urgent")
	})
}

// Ack closes a mail as handled, as far as it was read. When more came since,
// it stays open for that. It reports whether it closed.
func (s *Store) Ack(id int64, outcome string) (closed bool, err error) {
	err = s.Tx(func(tx *Store) error {
		m, err := Get[Mail](tx, id)
		if err != nil {
			return err
		}
		switch {
		case m.State != MailOpen:
			return fmt.Errorf("mail %d is closed already", id)
		case m.ReadRev < m.FromRev:
			return fmt.Errorf("mail %d was not read yet", id)
		}
		m.Outcome, m.Updated = outcome, Now()
		if closed = m.ToRev <= m.ReadRev; closed {
			m.State = MailDone
		} else {
			m.FromRev, m.Urgent = m.ReadRev+1, false
		}
		return Update(tx, &m, "outcome", "updated", "state", "from_rev", "urgent")
	})
	return closed, err
}

// Known returns an object's data with its blobs as their texts, or nil when it
// is not there.
func (s *Store) Known(at Scope, typ, key string) (map[string]any, error) {
	o, err := s.Object(at, typ, key)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	t, err := s.TypeOf(at.Fleet, typ)
	if err != nil {
		return nil, err
	}
	return s.Unfold(t.Fields, o.Data)
}

// Unfold returns values with the blobs among them as their texts.
func (s *Store) Unfold(fields Fields, data map[string]any) (map[string]any, error) {
	out := maps.Clone(data)
	for name, f := range fields {
		if v, ok := out[name].(string); ok && f.Type == "blob" {
			text, err := s.Blob(v)
			if err != nil {
				return nil, err
			}
			out[name] = text
		}
	}
	return out, nil
}
