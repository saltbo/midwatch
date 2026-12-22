package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/saltbo/midwatch/internal/runtime"
	"github.com/saltbo/midwatch/internal/store"
)

const source = "github"

// stepRepo looks at a repository's source when it is time.
func (e *Engine) stepRepo(ctx context.Context, id int64) error {
	r, err := store.Get[store.Repo](e.Store, id)
	if err != nil {
		return err
	}
	c, err := e.context(r.ProjectID)
	if err != nil {
		return err
	}
	if store.Since(r.Polled) < time.Duration(max(1, c.fleet.Tactics.PatrolMins))*time.Minute {
		return nil
	}
	first := r.Cursor == ""
	got, err := e.Forge.Poll(ctx, r.Slug, r.Trunk, r.Cursor)
	r.Polled = store.Now()
	if err != nil {
		r.Error = err.Error()
		return errors.Join(err, store.Update(e.Store, &r, "polled", "error"))
	}
	for _, ev := range got.Events {
		if err := e.receive(r, first, store.Event{
			Source: source, Key: r.Slug + "/" + ev.Key, Fingerprint: ev.Fingerprint, Kind: ev.Kind,
			Title: ev.Title, URL: ev.URL, Author: ev.Author, Body: ev.Body,
		}); err != nil {
			return err
		}
	}
	// The cursor moves only once everything before it is kept.
	r.Cursor, r.Error = got.Cursor, ""
	return store.Update(e.Store, &r, "cursor", "polled", "error")
}

// receive keeps an event: what is known and unchanged is dropped here, before
// any agent hears of it.
func (e *Engine) receive(r store.Repo, first bool, ev store.Event) error {
	old, err := store.One[store.Event](e.Store, "WHERE project_id = ? AND source = ? AND key = ?", r.ProjectID, ev.Source, ev.Key)
	switch {
	case errors.Is(err, store.ErrNotFound):
		ev.ProjectID, ev.RepoID, ev.Status, ev.Backlog = r.ProjectID, r.ID, store.EventNew, first
		ev.Created, ev.Updated = store.Now(), store.Now()
		return store.Insert(e.Store, &ev)
	case err != nil:
		return err
	case old.Fingerprint == ev.Fingerprint:
		return nil
	}
	old.Fingerprint, old.Title, old.URL, old.Author, old.Body = ev.Fingerprint, ev.Title, ev.URL, ev.Author, ev.Body
	old.Status, old.Backlog, old.Updated = store.EventNew, false, store.Now()
	return store.Update(e.Store, &old)
}

type verdicts struct {
	Items   []verdict `json:"items"`
	Lessons []string  `json:"lessons"`
}

type verdict struct {
	Item     int64  `json:"item"`
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
	Reply    string `json:"reply"`
	Task     struct {
		Title    string `json:"title"`
		Brief    string `json:"brief"`
		Kind     string `json:"kind"`
		Repo     string `json:"repo"`
		Priority int    `json:"priority"`
	} `json:"task"`
}

// stepTriage has a project's new events judged, a batch at a time, by a
// session that knows this project and starts afresh.
func (e *Engine) stepTriage(ctx context.Context, projectID int64) error {
	c, err := e.context(projectID)
	if err != nil {
		return err
	}
	s, err := store.One[store.Session](e.Store, "WHERE project_id = ? AND kind = ? AND status = ?", projectID, store.Triage, store.SessionRunning)
	if errors.Is(err, store.ErrNotFound) {
		return e.startTriage(ctx, c)
	}
	if err != nil {
		return err
	}
	events, err := store.Find[store.Event](e.Store, "WHERE session_id = ? AND status = ?", s.ID, store.EventReading)
	if err != nil {
		return err
	}
	var v verdicts
	_, ok, err := e.look(ctx, &s, func(reply string) error {
		v = verdicts{}
		if err := runtime.Answer(reply, &v); err != nil {
			return err
		}
		return v.check(events, c.repos)
	})
	if errors.Is(err, errGaveUp) {
		// The events are not lost: the captain hears of them.
		var names []string
		for _, ev := range events {
			names = append(names, ev.Title+" "+ev.URL)
			ev.Status, ev.Outcome = store.EventHandled, "could not be judged"
			if err := store.Update(e.Store, &ev, "status", "outcome"); err != nil {
				return err
			}
		}
		return e.tell(c.fleet.ID, fmt.Sprintf("The watch over %s failed (%s), so nobody judged these:\n- %s", c.project.Name, s.Error, strings.Join(names, "\n- ")))
	}
	if err != nil || !ok {
		return err
	}
	for _, it := range v.Items {
		i := slices.IndexFunc(events, func(ev store.Event) bool { return ev.ID == it.Item })
		if err := e.apply(ctx, c, events[i], it); err != nil {
			return err
		}
	}
	for _, l := range v.Lessons {
		if err := e.record(projectID, 0, store.Lesson, l); err != nil {
			return err
		}
	}
	return e.finish(ctx, s)
}

// finish ends a session that is not needed again.
func (e *Engine) finish(ctx context.Context, s store.Session) error {
	s.Status = store.SessionEnded
	if s.Ended == "" {
		s.Ended = store.Now()
	}
	r, err := e.runtimeOf(s)
	if err != nil {
		return err
	}
	if err := store.Update(e.Store, &s, "status", "ended"); err != nil {
		return err
	}
	// What it leaves on disk must not cost the answer it gave.
	if err := r.Forget(ctx, s.Ref); err != nil {
		e.Log.Warn("clean up after a session", "session", s.ID, "err", err)
	}
	return nil
}

func (v verdicts) check(events []store.Event, repos []store.Repo) error {
	seen := map[int64]bool{}
	for _, it := range v.Items {
		if !slices.ContainsFunc(events, func(e store.Event) bool { return e.ID == it.Item }) {
			return fmt.Errorf("there is no item %d", it.Item)
		}
		if seen[it.Item] {
			return fmt.Errorf("item %d has two decisions", it.Item)
		}
		seen[it.Item] = true
		switch it.Decision {
		case "task":
			if it.Task.Title == "" || it.Task.Brief == "" {
				return fmt.Errorf("the task of item %d has no title or no brief", it.Item)
			}
			if it.Task.Repo != "" && !slices.ContainsFunc(repos, func(r store.Repo) bool { return r.Slug == it.Task.Repo }) {
				return fmt.Errorf("the task of item %d names the repository %q, which this project does not have", it.Item, it.Task.Repo)
			}
		case "reply", "close":
			if it.Reply == "" {
				return fmt.Errorf("item %d has no reply", it.Item)
			}
		case "captain", "nothing":
		default:
			return fmt.Errorf("item %d has the decision %q", it.Item, it.Decision)
		}
	}
	for _, e := range events {
		if !seen[e.ID] {
			return fmt.Errorf("item %d has no decision", e.ID)
		}
	}
	return nil
}

func (e *Engine) startTriage(ctx context.Context, c projectContext) error {
	events, err := store.Find[store.Event](e.Store, "WHERE project_id = ? AND status = ? ORDER BY backlog, id LIMIT ?", c.project.ID, store.EventNew, triageBatch)
	if err != nil || len(events) == 0 || len(c.repos) == 0 {
		return err
	}
	// News comes in bursts; wait until it has settled.
	for _, ev := range events {
		if store.Since(ev.Updated) < eventSettle {
			return nil
		}
	}
	m, err := e.pick(c.fleet, store.Triage, []string{"claude", "codex"}, "")
	if errors.Is(err, errNoRoom) {
		return nil
	}
	if err != nil {
		return err
	}
	for i := range c.repos {
		if err := e.sync(ctx, &c.repos[i]); err != nil {
			return err
		}
	}
	open, err := store.Find[store.Task](e.Store, "WHERE project_id = ? AND status NOT IN (?, ?)", c.project.ID, store.TaskDone, store.TaskCancelled)
	if err != nil {
		return err
	}
	s, err := e.open(ctx, store.Session{FleetID: c.fleet.ID, ProjectID: c.project.ID, Kind: store.Triage}, runtime.Spec{
		Dir: c.repos[0].Path, Title: "Watch: " + c.project.Name, Prompt: c.triagePrompt(events, open), Model: m,
	})
	if err != nil {
		return err
	}
	for _, ev := range events {
		ev.Status, ev.SessionID = store.EventReading, s.ID
		if err := store.Update(e.Store, &ev, "status", "session_id"); err != nil {
			return err
		}
	}
	return nil
}

// apply carries out what was decided about an event. It is safe to run again
// when a later item failed: an event is applied once.
func (e *Engine) apply(ctx context.Context, c projectContext, ev store.Event, v verdict) error {
	if ev.Status == store.EventHandled {
		return nil
	}
	ev.Status, ev.Outcome = store.EventHandled, strings.TrimSpace(v.Decision+": "+v.Reason)
	switch v.Decision {
	case "task":
		open, err := store.One[store.Task](e.Store, "WHERE project_id = ? AND origin = ? AND status NOT IN (?, ?)", c.project.ID, ev.Key, store.TaskDone, store.TaskCancelled)
		if err == nil {
			// More about something already in hand.
			if err := e.tell(c.fleet.ID, fmt.Sprintf("There is more on %s (%s), which task %d (%s) already covers. The watch says: %s\n\nIts new brief would be: %s", ev.Title, ev.URL, open.ID, open.Status, v.Reason, v.Task.Brief)); err != nil {
				return err
			}
			break
		}
		if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		repo := c.repos[0]
		for _, r := range c.repos {
			if r.Slug == v.Task.Repo || (v.Task.Repo == "" && r.ID == ev.RepoID) {
				repo = r
			}
		}
		if err := store.Insert(e.Store, &store.Task{
			ProjectID: c.project.ID, RepoID: repo.ID, Title: v.Task.Title, Brief: v.Task.Brief + "\n\nReported at " + ev.URL, Kind: or(v.Task.Kind, "bug"),
			Origin: ev.Key, Priority: min(3, max(0, v.Task.Priority)), Status: store.TaskQueued, Created: store.Now(), Updated: store.Now(),
		}); err != nil {
			return err
		}
	case "captain":
		if err := e.tell(c.fleet.ID, fmt.Sprintf("%s: %s needs your judgment (%s by %s).\n%s\nThe watch says: %s", c.project.Name, ev.Title, ev.Kind, ev.Author, ev.URL, v.Reason)); err != nil {
			return err
		}
	}
	// The event is settled before anything is published, so a restart in
	// between loses a reply rather than sending it twice.
	if err := store.Update(e.Store, &ev, "status", "outcome"); err != nil {
		return err
	}
	// Taking over a project must not write to everyone who ever reported
	// something: an old issue taken up is answered when it is fixed.
	if v.Reply == "" || v.Decision == "captain" || v.Decision == "nothing" || ev.Backlog && v.Decision == "task" {
		return nil
	}
	return e.reply(ctx, c.fleet, c.project, ev, v.Reply, v.Decision == "close")
}

// reply publishes an answer on an issue or pull request, or asks to.
func (e *Engine) reply(ctx context.Context, f store.Fleet, p store.Project, ev store.Event, text string, closing bool) error {
	number := numberOf(ev.Key)
	if number == 0 {
		return nil
	}
	repo, err := store.Get[store.Repo](e.Store, ev.RepoID)
	if err != nil {
		return err
	}
	payload := map[string]any{"repo": repo.Slug, "number": number, "body": text, "close": closing && ev.Kind == "issue", "reason": "not_planned"}
	if p.Policy.Reply == store.Auto && !ev.Backlog {
		return e.publish(ctx, payload)
	}
	verb := say(f, "Reply on ", "回复 ")
	if closing {
		verb = say(f, "Reply on and close ", "回复并关闭 ")
	}
	return store.Insert(e.Store, &store.Approval{
		ProjectID: p.ID, Kind: store.ApproveReply, Title: verb + ev.Title, Detail: text, URL: ev.URL,
		Payload: payload, Status: store.Pending, Created: store.Now(),
	})
}

func (e *Engine) publish(ctx context.Context, payload map[string]any) error {
	if err := e.Forge.Do(ctx, "comment", payload, nil); err != nil {
		return err
	}
	if c, _ := payload["close"].(bool); c {
		return e.Forge.Do(ctx, "close_issue", payload, nil)
	}
	return nil
}

// numberOf is the number in a key such as "owner/name/issue/12", or 0.
func numberOf(key string) int {
	parts := strings.Split(key, "/")
	if k := len(parts) - 2; k < 0 || (parts[k] != "issue" && parts[k] != "pull") {
		return 0
	}
	n, _ := strconv.Atoi(parts[len(parts)-1])
	return n
}
