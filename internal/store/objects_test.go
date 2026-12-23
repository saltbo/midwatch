package store

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

var issue = Type{
	Fields: Fields{
		"title": {Type: "string", Required: true, Max: 20}, "state": {Type: "enum", Values: []string{"open", "closed"}, Required: true},
		"number": {Type: "int"}, "labels": {Type: "string[]"}, "body": {Type: "blob"}, "fixes": {Type: "ref[]", To: "x/issue"}, "opened": {Type: "time"},
	},
	Events: map[string]Fields{"commented": {"author": {Type: "string", Required: true}, "body": {Type: "blob"}}},
}

func open(t *testing.T) (*Store, Scope) {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Declare("x/issue", issue); err != nil {
		t.Fatal(err)
	}
	f := Fleet{Name: "F", Created: Now()}
	if err := Insert(s, &f); err != nil {
		t.Fatal(err)
	}
	p := Project{FleetID: f.ID, Name: "P", Created: Now()}
	if err := Insert(s, &p); err != nil {
		t.Fatal(err)
	}
	return s, Scope{f.ID, p.ID}
}

var plug = Actor{Name: "x"}

func put(t *testing.T, s *Store, at Scope, p Put) Object {
	t.Helper()
	p.Type = "x/issue"
	o, _, err := s.Commit(at, plug, p)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func TestCommit(t *testing.T) {
	s, at := open(t)
	o := put(t, s, at, Put{Key: "1", Patch: map[string]any{"title": "Crash", "state": "open", "body": "long text", "number": 1.0}})
	if o.Rev != 1 || !strings.HasPrefix(o.Text("body"), blobPrefix) {
		t.Fatalf("object = %+v", o)
	}
	if text, err := s.Blob(o.Text("body")); err != nil || text != "long text" {
		t.Fatalf("blob = %q, %v", text, err)
	}
	// Seen again and unchanged, it leaves no trace.
	if o = put(t, s, at, Put{Key: "1", Patch: map[string]any{"title": "Crash", "body": "long text", "number": 1.0}}); o.Rev != 1 {
		t.Fatalf("rev = %d after no change", o.Rev)
	}
	two := put(t, s, at, Put{Key: "2", Patch: map[string]any{"title": "Fix", "state": "open", "fixes": []any{"1"}}})
	if from, err := s.Pointing(o.ID); err != nil || len(from) != 1 || from[0].ID != two.ID {
		t.Fatalf("pointing = %+v, %v", from, err)
	}
	put(t, s, at, Put{Key: "2", Patch: map[string]any{"fixes": nil}})
	if from, _ := s.Pointing(o.ID); len(from) != 0 {
		t.Fatalf("a link outlived its ref: %+v", from)
	}
}

func TestCommitRefuses(t *testing.T) {
	s, at := open(t)
	put(t, s, at, Put{Key: "1", Patch: map[string]any{"title": "Crash", "state": "open"}})
	one := int64(7)
	for what, c := range map[string]struct {
		put  Put
		want string
	}{
		"unknown type":     {Put{Type: "x/none", Key: "1"}, `there is no type "x/none"; there are x/issue`},
		"unknown field":    {Put{Key: "1", Patch: map[string]any{"colour": "red"}}, "colour: there is no such field"},
		"wrong type":       {Put{Key: "1", Patch: map[string]any{"number": "three"}}, `number wants a whole number, and got "three"`},
		"fraction":         {Put{Key: "1", Patch: map[string]any{"number": 1.5}}, "number wants a whole number"},
		"outside an enum":  {Put{Key: "1", Patch: map[string]any{"state": "gone"}}, `state wants one of open, closed, and got "gone"`},
		"too long":         {Put{Key: "1", Patch: map[string]any{"title": strings.Repeat("é", 21)}}, "at most 20 characters, and got 21"},
		"list item":        {Put{Key: "1", Patch: map[string]any{"labels": []any{"a", 2.0}}}, "labels item 2 wants a string"},
		"not a time":       {Put{Key: "1", Patch: map[string]any{"opened": "yesterday"}}, "opened wants a time"},
		"missing required": {Put{Key: "9", Patch: map[string]any{"title": "No state"}}, "state: is required"},
		"required removed": {Put{Key: "1", Patch: map[string]any{"title": nil}}, "title: is required"},
		"dangling ref":     {Put{Key: "1", Patch: map[string]any{"fixes": []any{"404"}}}, "which is not there"},
		"unknown event":    {Put{Key: "1", Event: "sung"}, `there is no event "sung"; there are commented`},
		"event payload":    {Put{Key: "1", Event: "commented", Payload: map[string]any{}}, "author: is required"},
		"stale":            {Put{Key: "1", IfRev: &one, Patch: map[string]any{"title": "x"}}, "has moved on: you knew revision 7, and it is at 1"},
	} {
		if c.put.Type == "" {
			c.put.Type = "x/issue"
		}
		_, changed, err := s.Commit(at, plug, c.put)
		if err == nil || !strings.Contains(err.Error(), c.want) || changed {
			t.Errorf("%s: %v, want %q", what, err, c.want)
		}
	}
	if o, _ := s.Object(at, "x/issue", "1"); o.Rev != 1 {
		t.Errorf("a refused write left rev %d", o.Rev)
	}
}

func TestProjectsAreApart(t *testing.T) {
	s, at := open(t)
	put(t, s, at, Put{Key: "1", Patch: map[string]any{"title": "Crash", "state": "open"}})
	other := Project{FleetID: at.Fleet, Name: "Q", Created: Now()}
	if err := Insert(s, &other); err != nil {
		t.Fatal(err)
	}
	_, _, err := s.Commit(Scope{at.Fleet, other.ID}, plug, Put{Type: "x/issue", Key: "5", Patch: map[string]any{"title": "x", "state": "open", "fixes": []any{"1"}}})
	if err == nil {
		t.Fatal("one project pointed into another")
	}
}

func TestRevert(t *testing.T) {
	s, at := open(t)
	put(t, s, at, Put{Key: "1", Patch: map[string]any{"title": "One", "state": "open", "body": "first"}})
	put(t, s, at, Put{Key: "1", Patch: map[string]any{"title": "Two", "body": "second", "number": 3.0}})
	o := put(t, s, at, Put{Key: "1", Patch: map[string]any{"state": "closed"}})
	o, err := s.Revert(o.ID, 1, Actor{Name: "owner"}, "it was better")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := s.Blob(o.Text("body"))
	if o.Rev != 4 || o.Text("title") != "One" || o.Text("state") != "open" || body != "first" || o.Data["number"] != nil {
		t.Fatalf("object = %+v, body %q", o, body)
	}
	if _, err := s.Revert(o.ID, 4, plug, ""); err == nil {
		t.Fatal("went back to now")
	}
}

func TestMail(t *testing.T) {
	s, at := open(t)
	say := func(who string) Object {
		return put(t, s, at, Put{Key: "1", Event: "commented", Payload: map[string]any{"author": who}, Mail: who + " said something"})
	}
	put(t, s, at, Put{Key: "1", Patch: map[string]any{"title": "Crash", "state": "open"}, Mail: "new"})
	o := say("ann")
	m, err := One[Mail](s, "WHERE state = 'open'")
	if err != nil || m.FromRev != 1 || m.ToRev != 2 || m.Subject != "ann said something" {
		t.Fatalf("mail = %+v, %v", m, err)
	}
	if _, err := s.Ack(m.ID, "done"); err == nil {
		t.Fatal("acknowledged what nobody read")
	}
	m.ReadRev = 2
	if err := Update(s, &m, "read_rev"); err != nil {
		t.Fatal(err)
	}
	say("bob") // while the captain answers ann
	if closed, err := s.Ack(m.ID, "answered ann"); err != nil || closed {
		t.Fatalf("closed = %v, %v: bob was lost", closed, err)
	}
	if m, err = Get[Mail](s, m.ID); err != nil || m.State != MailOpen || m.FromRev != o.Rev+1 || m.ToRev != 3 {
		t.Fatalf("mail = %+v, %v", m, err)
	}
	m.ReadRev = 3
	_ = Update(s, &m, "read_rev")
	if closed, err := s.Ack(m.ID, "answered bob"); err != nil || !closed {
		t.Fatalf("closed = %v, %v", closed, err)
	}
	say("eve")
	if open, _ := Find[Mail](s, "WHERE state = 'open'"); len(open) != 1 || open[0].ID == m.ID {
		t.Fatalf("open = %+v", open)
	}
}

func TestTxKeepsAllOrNothing(t *testing.T) {
	s, at := open(t)
	boom := errors.New("boom")
	err := s.Tx(func(tx *Store) error {
		if _, _, err := tx.Commit(at, plug, Put{Type: "x/issue", Key: "1", Patch: map[string]any{"title": "x", "state": "open"}, Mail: "new"}); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if _, err := s.Object(at, "x/issue", "1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("half a transaction stayed: %v", err)
	}
}

func TestParseModel(t *testing.T) {
	for in, want := range map[string]Model{
		"codex/gpt-6.2-sol@high": {"codex", "gpt-6.2-sol", "high"}, "pi/magpie/qoder/dmodel": {"pi", "magpie/qoder/dmodel", ""},
	} {
		if m, err := ParseModel(in); err != nil || m != want || m.String() != in {
			t.Errorf("%s = %+v, %v", in, m, err)
		}
	}
	if _, err := ParseModel("opus"); err == nil {
		t.Error("a bare name was taken")
	}
}
