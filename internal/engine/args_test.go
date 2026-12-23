package engine

import (
	"fmt"
	"strings"
	"testing"

	"github.com/saltbo/midwatch/internal/store"
)

func TestExtraArgumentsAreRefused(t *testing.T) {
	w := newWorld(t)
	w.quiet()
	w.set("seats", 1)
	w.agents.scripts[store.Crew] = func(c *conv, _ string) string { c.busy = true; return "" }
	a, b := w.add("a"), w.add("b")
	w.until("a begins", w.is(a.ID, store.JobRunning))
	w.agents.scripts[store.Office] = func(c *conv, _ string) string { c.busy = true; return "" }
	w.happens("please")
	w.until("the captain wakes", func() bool { return len(w.agents.of(store.Office)) > 1 })
	captain := w.agents.of(store.Office)[1]
	crew := w.agents.of(store.Crew)[0]
	number := fmt.Sprint(b.ID)

	for _, x := range []struct {
		who  *conv
		args string
		says []string
	}{
		{captain, "mail 10", []string{"takes no arguments", "mw mail read 10"}},
		{captain, "mail #10 11", []string{"mw mail read 10 11"}},
		{captain, "mail ten", []string{"takes no arguments", `"ten"`}},
		{nil, "mail 10", []string{"takes no arguments", "Usage: mw mail"}},
		{nil, "mail read 10", []string{"there is no `mw mail read` for you"}},
		{crew, "handbook set x", []string{"there is no `mw handbook set` for you"}},
		{captain, "status now", []string{"takes no arguments", `"now"`, "Usage: mw status"}},
		{captain, "status -- --full", []string{"takes no arguments"}},
		{crew, "status 1", []string{"takes no arguments"}},
		{captain, "queue " + number, []string{"takes no arguments", "Usage: mw queue"}},
		{captain, "quota claude", []string{"takes no arguments", "Usage: mw quota"}},
		{captain, "models claude", []string{"takes no arguments", "Usage: mw models"}},
		{captain, "chat 5", []string{"takes no arguments", "Usage: mw chat [--last …]"}},
		{captain, "session list 5", []string{"takes no arguments", "Usage: mw session list"}},
		{captain, "session read 1 2", []string{`too many`, `"2"`, "Usage: mw session read <id>"}},
		{captain, "show job " + number + " 3", []string{`too many`, `"3"`, "Usage: mw show"}},
		{captain, "log forge/issue o/r#1 2", []string{`too many`, "Usage: mw log"}},
		{captain, "handbook one two", []string{`too many`, "Usage: mw handbook [page]"}},
		{captain, "handbook drop one two", []string{`too many`, "Usage: mw handbook drop"}},
		{captain, "revert settings 1 2 3", []string{`too many`, "Usage: mw revert"}},
		{captain, "revert settings seats 2", []string{`too many`, "Usage: mw revert"}},
		{captain, "queue set " + number + " new title", []string{`too many`, `"new" "title"`, "Usage: mw queue set"}},
		{captain, "queue move " + number + " first 3", []string{`too many`, "Usage: mw queue move"}},
		{captain, "queue move " + number + " before 1 2", []string{`too many`, "Usage: mw queue move"}},
		{captain, "job again " + number + " 3", []string{`too many`, "Usage: mw job again"}},
		{captain, "suggestion 1 taken now", []string{`too many`, "Usage: mw suggestion"}},
	} {
		out, err := w.mw(x.who, "", strings.Fields(x.args)...)
		if err == nil {
			t.Errorf("mw %s was taken:\n%s", x.args, out)
			continue
		}
		for _, s := range x.says {
			if !strings.Contains(err.Error(), s) {
				t.Errorf("mw %s says %q, and not %q", x.args, err, s)
			}
		}
	}
}

func TestCorrectArgumentsStillWork(t *testing.T) {
	w := newWorld(t)
	w.quiet()
	w.set("seats", 1)
	w.agents.scripts[store.Crew] = func(c *conv, _ string) string { c.busy = true; return "" }
	a, b := w.add("a"), w.add("b")
	w.until("a begins", w.is(a.ID, store.JobRunning))
	w.agents.scripts[store.Office] = func(c *conv, _ string) string { c.busy = true; return "" }
	w.happens("please")
	w.until("the captain wakes", func() bool { return len(w.agents.of(store.Office)) > 1 })
	captain := w.agents.of(store.Office)[1]
	crew := w.agents.of(store.Crew)[0]
	number := fmt.Sprint(b.ID)
	mail := fmt.Sprint(w.open()[len(w.open())-1].ID)

	for _, args := range [][]string{
		{"status"}, {"mail"}, {"queue"}, {"quota"}, {"models"}, {"session", "list"}, {"session", "list", "--limit", "2"}, {"chat", "--last", "5"}, {"chat", "--last=5"},
		{"mail", "read", mail}, {"mail", "read", "#" + mail, "--full"},
		{"show", "job", number}, {"show", "forge/issue", "o/r#1"}, {"log", "forge/issue", "#1", "--from", "1"},
		{"session", "read", fmt.Sprint(crew.session.ID), "--last", "1"},
		{"handbook"}, {"handbook", "crew"}, {"handbook", "set", "notes", "a long", "text", "--for", "all"}, {"handbook", "drop", "notes"},
		{"set"}, {"set", "seats=1", "ripen=0"}, {"revert", "settings", "1"},
		{"queue", "add", "a title with spaces", "--accept", "it works"}, {"queue", "add", "an", "unquoted", "title", "--accept", "it works"},
		{"queue", "set", number, "--title", "a long title"}, {"queue", "move", number, "last"}, {"queue", "move", number, "first"}, {"queue", "move", number, "before", "3"},
		{"job", "tell", number, "--", "--not-an-option", "and more"},
		{"mail", "done", mail, "seen", "and", "done"},
		{"list"}, {"list", "forge/issue", "state=open", "title=Old crash"}, {"recall", "old", "crash"}, {"help"}, {"help", "queue", "add"},
		{"learn", "a lesson with spaces"}, {"learn", "--", "--not-an-option"}, {"decide", "keep", "it", "small"},
		{"models", "note", "claude/x", "good", "at it"}, {"toolbox"}, {"say", "hello", "there"}, {"wake", "for", "it", "--in", "1h"},
		{"idle", "nothing", "to", "do"},
	} {
		who := captain
		if args[0] == "handbook" && len(args) > 1 && args[1] == "set" {
			who = nil
		}
		if _, err := w.mw(who, "a brief", args...); err != nil {
			t.Errorf("mw %q: %v", args, err)
		}
	}
	w.must(crew, "", "status")
	w.must(crew, "", "suggest", "a", "thought", "--", "--with-dashes")
	w.must(crew, "", "done", "it", "works")
}
