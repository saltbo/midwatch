package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/saltbo/midwatch/internal/home"
)

const captainUsage = `The captain's tool. It reaches this fleet alone.

  ./mw status                               projects, tasks, approvals, quota, tactics
  ./mw project <project>                    one project, its records and latest events
  ./mw task new --project P --title T [--repo owner/name] [--kind bug|feature|chore] [--priority 0-3] < brief
  ./mw task show <id>
  ./mw task answer <id> < text              let a blocked task go on, with what it was missing
  ./mw task retry <id>                      take a blocked task up where it stopped
  ./mw task cancel <id> <reason>
  ./mw decide <project> <text>              record a decision
  ./mw learn <project> <text>               record a lesson
  ./mw goal <project> <text>                what the owner wants of the project
  ./mw rules <project> < text               the owner's rules, replacing the ones there are
  ./mw live-check <project> < text          how a merged change is seen working
  ./mw tactics                              how the fleet works now
  ./mw tactics '<json>' <reason>            change it; name only the fields that change
  ./mw release <project>                    what each repository last released, and the commits since
  ./mw release <project> --tag v1.2.3 [--repo owner/name] < notes
  ./mw card <project> <provider> <reason>   ask the owner to use a reset card; name the project that needs it most

A brief is read by an agent that knows nothing of your conversation: say what
is wanted and why, what must be true when it is done, and what must stay.
Fields of tactics: max_parallel, patrol_mins, work_order, review_order,
explore (take improvements, not only bugs), max_rounds.
`

func captain(ctx context.Context, dir home.Dir, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		_, err := io.WriteString(out, captainUsage)
		return err
	}
	token := os.Getenv("MIDWATCH_TOKEN")
	if token == "" {
		return errors.New("a captain's tool is the mw in its folder")
	}
	ask := func(op string, a map[string]any) error { return call(ctx, dir, token, out, op, a) }
	stdin := func() (string, error) {
		b, err := io.ReadAll(io.LimitReader(in, 1<<20))
		if err == nil && strings.TrimSpace(string(b)) == "" {
			err = errors.New("the text comes on standard input, and there is none")
		}
		return strings.TrimSpace(string(b)), err
	}
	need := func(n int, how string) error {
		if len(args) < n {
			return fmt.Errorf("usage: ./mw %s", how)
		}
		return nil
	}
	switch args[0] {
	case "status":
		return ask("status", nil)
	case "project":
		if err := need(2, "project <project>"); err != nil {
			return err
		}
		return ask("project", map[string]any{"name": args[1]})
	case "decide", "learn", "goal":
		if err := need(3, args[0]+" <project> <text>"); err != nil {
			return err
		}
		text := strings.Join(args[2:], " ")
		if args[0] == "goal" {
			return ask("direct", map[string]any{"project": args[1], "field": "goal", "text": text})
		}
		kind := map[string]string{"decide": "decision", "learn": "lesson"}[args[0]]
		return ask("note", map[string]any{"project": args[1], "kind": kind, "text": text})
	case "rules", "live-check":
		if err := need(2, args[0]+" <project> < text"); err != nil {
			return err
		}
		text, err := stdin()
		if err != nil {
			return err
		}
		return ask("direct", map[string]any{"project": args[1], "field": strings.ReplaceAll(args[0], "-", "_"), "text": text})
	case "tactics":
		if len(args) == 1 {
			return ask("tactics", nil)
		}
		if err := need(3, "tactics '<json>' <reason>"); err != nil {
			return err
		}
		if !json.Valid([]byte(args[1])) {
			return errors.New("the change is not JSON")
		}
		return ask("tactics", map[string]any{"set": json.RawMessage(args[1]), "reason": strings.Join(args[2:], " ")})
	case "release":
		if err := need(2, "release <project>"); err != nil {
			return err
		}
		if len(args) == 2 {
			return ask("latest", map[string]any{"project": args[1]})
		}
		fs := flag.NewFlagSet("release", flag.ContinueOnError)
		tag, repo := fs.String("tag", "", ""), fs.String("repo", "", "")
		if err := fs.Parse(args[2:]); err != nil {
			return err
		}
		notes, err := stdin()
		if err != nil {
			return err
		}
		return ask("release", map[string]any{"project": args[1], "repo": *repo, "tag": *tag, "notes": notes})
	case "card":
		if err := need(4, "card <project> <provider> <reason>"); err != nil {
			return err
		}
		return ask("card", map[string]any{"project": args[1], "provider": args[2], "reason": strings.Join(args[3:], " ")})
	case "task":
		return captainTask(args[1:], ask, stdin)
	}
	return fmt.Errorf("there is no command %q; see ./mw help", args[0])
}

func captainTask(args []string, ask func(string, map[string]any) error, stdin func() (string, error)) error {
	if len(args) == 0 {
		return errors.New("task new, show, answer, retry or cancel")
	}
	if args[0] == "new" {
		fs := flag.NewFlagSet("task new", flag.ContinueOnError)
		project, repo := fs.String("project", "", ""), fs.String("repo", "", "")
		title, kind := fs.String("title", "", ""), fs.String("kind", "feature", "")
		priority := fs.Int("priority", 1, "")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		brief, err := stdin()
		if err != nil {
			return err
		}
		return ask("task.new", map[string]any{"project": *project, "repo": *repo, "title": *title, "brief": brief, "kind": *kind, "priority": *priority})
	}
	if len(args) < 2 {
		return fmt.Errorf("which task? ./mw task %s <id>", args[0])
	}
	id, err := strconv.ParseInt(args[1], 10, 64)
	if err != nil {
		return fmt.Errorf("%q is not a task's number", args[1])
	}
	switch args[0] {
	case "show", "retry":
		return ask("task."+args[0], map[string]any{"id": id})
	case "answer":
		text, err := stdin()
		if err != nil {
			return err
		}
		return ask("task.answer", map[string]any{"id": id, "text": text})
	case "cancel":
		return ask("task.cancel", map[string]any{"id": id, "reason": strings.Join(args[2:], " ")})
	}
	return fmt.Errorf("a task has no %q", args[0])
}
