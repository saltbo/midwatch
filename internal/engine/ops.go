package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/saltbo/midwatch/internal/store"
)

// These are what the user, or a captain within its fleet, can ask for. Those
// a captain may call take the fleet's ID and refuse what belongs to another.

// NewFleet creates a fleet and its captain.
func (e *Engine) NewFleet(name, goal, language string) (store.Fleet, error) {
	f := store.Fleet{Name: strings.TrimSpace(name), Goal: strings.TrimSpace(goal), Language: or(language, "en"), Token: token(), Tactics: store.DefaultTactics(), Created: store.Now()}
	if f.Name == "" {
		return f, errors.New("a fleet needs a name")
	}
	if err := store.Insert(e.Store, &f); err != nil {
		return f, err
	}
	hello := "You just came aboard. Greet your owner in one or two sentences, and say what you need from them next."
	return f, e.tell(f.ID, hello)
}

// SetFleet changes a fleet's name, goal or language, or pauses it.
func (e *Engine) SetFleet(f store.Fleet) error {
	if err := store.Update(e.Store, &f, "name", "goal", "language", "paused"); err != nil {
		return err
	}
	_, err := e.quarters(f) // its captain's instructions carry the name and language
	return err
}

// Project returns a fleet's project by name.
func (e *Engine) Project(fleetID int64, name string) (store.Project, error) {
	p, err := store.One[store.Project](e.Store, "WHERE fleet_id = ? AND name = ? COLLATE NOCASE", fleetID, name)
	if errors.Is(err, store.ErrNotFound) {
		return p, fmt.Errorf("this fleet has no project called %q", name)
	}
	return p, err
}

var slugPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// NewProject puts a project in a fleet's care.
func (e *Engine) NewProject(ctx context.Context, fleetID int64, name, goal string, slugs []string) (store.Project, error) {
	p := store.Project{FleetID: fleetID, Name: strings.TrimSpace(name), Goal: strings.TrimSpace(goal), Policy: store.DefaultPolicy(), Created: store.Now()}
	if p.Name == "" {
		return p, errors.New("a project needs a name")
	}
	if len(slugs) == 0 {
		return p, errors.New("a project needs a repository")
	}
	// Every repository is checked before anything is kept.
	var repos []store.Repo
	for _, s := range slugs {
		r, err := e.repo(ctx, s)
		if err != nil {
			return p, err
		}
		repos = append(repos, r)
	}
	if _, err := e.Project(fleetID, p.Name); err == nil {
		return p, fmt.Errorf("this fleet already has a project called %q", p.Name)
	}
	if err := store.Insert(e.Store, &p); err != nil {
		return p, err
	}
	for _, r := range repos {
		r.ProjectID = p.ID
		if err := store.Insert(e.Store, &r); err != nil {
			return p, err
		}
	}
	return p, e.tell(fleetID, fmt.Sprintf("Your owner put the project %s in your care: %s. The watch is reading its open issues now.", p.Name, strings.Join(slugs, ", ")))
}

func (e *Engine) repo(ctx context.Context, slug string) (store.Repo, error) {
	slug = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(slug), "https://github.com/"), ".git")
	if !slugPattern.MatchString(slug) {
		return store.Repo{}, fmt.Errorf("%q is not a repository: write it as owner/name", slug)
	}
	var r struct {
		Slug    string `json:"slug"`
		Trunk   string `json:"trunk"`
		CanPush bool   `json:"can_push"`
	}
	if err := e.Forge.Do(ctx, "repo", map[string]any{"repo": slug}, &r); err != nil {
		return store.Repo{}, err
	}
	if !r.CanPush {
		return store.Repo{}, fmt.Errorf("you may not push to %s", r.Slug)
	}
	return store.Repo{Slug: r.Slug, Trunk: r.Trunk}, nil
}

// AddRepo adds a repository to a project.
func (e *Engine) AddRepo(ctx context.Context, projectID int64, slug string) error {
	r, err := e.repo(ctx, slug)
	if err != nil {
		return err
	}
	r.ProjectID = projectID
	return store.Insert(e.Store, &r)
}

// SetProject changes what the user decides about a project.
func (e *Engine) SetProject(p store.Project) error {
	for _, v := range []string{p.Policy.Reply, p.Policy.Merge, p.Policy.Release} {
		if v != store.Ask && v != store.Auto {
			return fmt.Errorf("a policy is %q or %q, not %q", store.Ask, store.Auto, v)
		}
	}
	return store.Update(e.Store, &p, "name", "goal", "rules", "live_check", "policy", "paused")
}

// RemoveProject takes a project out of the fleet's care: its sessions stop and
// its records and clones go. What is on GitHub stays.
func (e *Engine) RemoveProject(ctx context.Context, id int64) error {
	p, err := store.Get[store.Project](e.Store, id)
	if err != nil {
		return err
	}
	p.Paused = true // so that no step begins anew
	if err := store.Update(e.Store, &p, "paused"); err != nil {
		return err
	}
	tasks, err := store.Find[store.Task](e.Store, "WHERE project_id = ? AND status NOT IN (?, ?)", id, store.TaskDone, store.TaskCancelled)
	if err != nil {
		return err
	}
	for _, t := range tasks {
		if err := e.hold(ctx, taskKey(t.ID), func() error { return e.cancel(ctx, t, "its project left the fleet") }); err != nil {
			return err
		}
	}
	return e.hold(ctx, fmt.Sprintf("project/%d", id), func() error {
		watch, err := store.Find[store.Session](e.Store, "WHERE project_id = ? AND status = ?", id, store.SessionRunning)
		if err != nil {
			return err
		}
		for _, s := range watch {
			if r, err := e.runtimeOf(s); err == nil {
				if err := r.Stop(ctx, s.Ref); err != nil {
					e.Log.Warn("stop a session", "session", s.ID, "err", err)
				}
			}
			if err := e.finish(ctx, s); err != nil {
				e.Log.Warn("clean up after a session", "session", s.ID, "err", err)
			}
		}
		repos, err := store.Find[store.Repo](e.Store, "WHERE project_id = ?", id)
		if err != nil {
			return err
		}
		if err := e.Store.Exec("DELETE FROM projects WHERE id = ?", id); err != nil {
			return err
		}
		for _, r := range repos {
			if r.Path != "" {
				if err := os.RemoveAll(e.Home.Repo(r.ID, "")); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// NewTask queues a task a person or a captain thought of.
func (e *Engine) NewTask(fleetID int64, project, repo, title, brief, kind string, priority int) (store.Task, error) {
	var t store.Task
	p, err := e.Project(fleetID, project)
	if err != nil {
		return t, err
	}
	if strings.TrimSpace(title) == "" || strings.TrimSpace(brief) == "" {
		return t, errors.New("a task needs a title and a brief")
	}
	repos, err := store.Find[store.Repo](e.Store, "WHERE project_id = ? AND (? = '' OR slug = ?) ORDER BY id", p.ID, repo, repo)
	if err != nil {
		return t, err
	}
	if len(repos) == 0 {
		return t, fmt.Errorf("%s has no repository %q", p.Name, repo)
	}
	if repo == "" && len(repos) > 1 {
		return t, fmt.Errorf("%s has %d repositories: say which", p.Name, len(repos))
	}
	t = store.Task{ProjectID: p.ID, RepoID: repos[0].ID, Title: title, Brief: brief, Kind: or(kind, "feature"), Priority: min(3, max(0, priority)), Status: store.TaskQueued, Created: store.Now(), Updated: store.Now()}
	return t, store.Insert(e.Store, &t)
}

// Task returns a task of the fleet.
func (e *Engine) Task(fleetID, id int64) (store.Task, error) {
	t, err := store.One[store.Task](e.Store, "WHERE id = ? AND project_id IN (SELECT id FROM projects WHERE fleet_id = ?)", id, fleetID)
	if errors.Is(err, store.ErrNotFound) {
		return t, fmt.Errorf("this fleet has no task %d", id)
	}
	return t, err
}

// Answer lets a blocked task go on, with what it was missing.
func (e *Engine) Answer(ctx context.Context, fleetID, id int64, text string) error {
	return e.withTask(ctx, fleetID, id, func(t store.Task) error {
		if t.Status != store.TaskBlocked {
			return fmt.Errorf("task %d is %s, and only a blocked task waits for an answer", id, t.Status)
		}
		if strings.TrimSpace(text) == "" {
			return errors.New("the answer is empty")
		}
		if t.PR > 0 {
			var p pull
			r, err := store.Get[store.Repo](e.Store, t.RepoID)
			if err != nil {
				return err
			}
			if err := e.Forge.Do(ctx, "pull", map[string]any{"repo": r.Slug, "number": t.PR}, &p); err != nil {
				return err
			}
			if p.State == "merged" {
				return fmt.Errorf("task %d is merged already: retry checks it again, done accepts it, and a new task changes it", id)
			}
		}
		if t.WorkSession == 0 {
			t.Brief += "\n\nAdded later: " + text
			return e.move(&t, store.TaskQueued, "")
		}
		t.Rounds = 0
		return e.continueWork(ctx, t, "The captain answers: "+text)
	})
}

// Retry takes a blocked task up where it stopped.
func (e *Engine) Retry(ctx context.Context, fleetID, id int64) error {
	return e.withTask(ctx, fleetID, id, func(t store.Task) error {
		if t.Status != store.TaskBlocked {
			return fmt.Errorf("task %d is %s, and only a blocked task can be retried", id, t.Status)
		}
		t.Rounds = 0
		switch {
		case t.WorkSession == 0:
			return e.move(&t, store.TaskQueued, "")
		case t.PR == 0:
			return e.continueWork(ctx, t, "Take the task up again where it stopped.")
		case t.Reviewed != t.Head:
			return e.move(&t, store.TaskReviewing, "")
		}
		return e.move(&t, store.TaskChecking, "") // finds out whether it is merged
	})
}

// Done accepts a merged task whose effect no agent could see.
func (e *Engine) Done(ctx context.Context, id int64) error {
	t, err := store.Get[store.Task](e.Store, id)
	if err != nil {
		return err
	}
	return e.hold(ctx, taskKey(id), func() error { return e.end(ctx, t, store.TaskDone, "accepted by its owner") })
}

// Cancel ends a task, and closes its pull request.
func (e *Engine) Cancel(ctx context.Context, fleetID, id int64, why string) error {
	return e.withTask(ctx, fleetID, id, func(t store.Task) error {
		if !t.Open() {
			return fmt.Errorf("task %d is %s already", id, t.Status)
		}
		if t.PR > 0 && t.Status != store.TaskVerifying {
			r, err := store.Get[store.Repo](e.Store, t.RepoID)
			if err != nil {
				return err
			}
			if err := e.Forge.Do(ctx, "close_pull", map[string]any{"repo": r.Slug, "number": t.PR, "branch": t.Branch}, nil); err != nil {
				return err
			}
		}
		if err := e.Store.Exec("UPDATE approvals SET status = ?, answer = 'withdrawn: the task was cancelled', decided = ? WHERE task_id = ? AND status = ?", store.Rejected, store.Now(), t.ID, store.Pending); err != nil {
			return err
		}
		return e.cancel(ctx, t, or(why, "cancelled"))
	})
}

func (e *Engine) withTask(ctx context.Context, fleetID, id int64, fn func(store.Task) error) error {
	return e.hold(ctx, taskKey(id), func() error {
		t, err := e.Task(fleetID, id)
		if err != nil {
			return err
		}
		return fn(t)
	})
}

// Note records a decision or a lesson of a project.
func (e *Engine) Note(fleetID int64, project, kind, text string) error {
	p, err := e.Project(fleetID, project)
	if err != nil {
		return err
	}
	if strings.TrimSpace(text) == "" {
		return errors.New("there is nothing to record")
	}
	return e.record(p.ID, 0, kind, text)
}

// Direct writes down a project's goal or rules as the owner told the captain.
func (e *Engine) Direct(fleetID int64, project, field, text string) error {
	p, err := e.Project(fleetID, project)
	if err != nil {
		return err
	}
	switch field {
	case "goal":
		p.Goal = text
	case "rules":
		p.Rules = text
	case "live_check":
		p.LiveCheck = text
	default:
		return fmt.Errorf("a project has no %q", field)
	}
	return store.Update(e.Store, &p, field)
}

// SetTactics changes how a fleet works, and keeps what it was.
func (e *Engine) SetTactics(fleetID int64, next store.Tactics, reason string) error {
	f, err := store.Get[store.Fleet](e.Store, fleetID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(reason) == "" {
		return errors.New("say why the tactics change")
	}
	if next.MaxParallel < 0 || next.MaxParallel > 10 {
		return errors.New("max_parallel is 0 to 10")
	}
	if next.PatrolMins < 1 || next.PatrolMins > 1440 {
		return errors.New("patrol_mins is 1 to 1440")
	}
	if next.MaxRounds < 1 || next.MaxRounds > 10 {
		return errors.New("max_rounds is 1 to 10")
	}
	for _, order := range [][]string{next.WorkOrder, next.ReviewOrder} {
		if len(order) == 0 {
			return errors.New("an order names at least one provider")
		}
		for _, p := range order {
			if _, ok := models[p]; !ok {
				return fmt.Errorf("there is no provider %q", p)
			}
		}
	}
	if err := store.Insert(e.Store, &store.Change{FleetID: f.ID, Reason: reason, Before: f.Tactics, After: next, Created: store.Now()}); err != nil {
		return err
	}
	f.Tactics = next
	return store.Update(e.Store, &f, "tactics")
}

// Revert takes back a change of tactics.
func (e *Engine) Revert(changeID int64) error {
	c, err := store.Get[store.Change](e.Store, changeID)
	if err != nil {
		return err
	}
	f, err := store.Get[store.Fleet](e.Store, c.FleetID)
	if err != nil {
		return err
	}
	f.Tactics, c.Reverted = c.Before, true
	if err := errors.Join(store.Update(e.Store, &f, "tactics"), store.Update(e.Store, &c, "reverted")); err != nil {
		return err
	}
	return e.tell(f.ID, fmt.Sprintf("Your owner took back your change of tactics made because: %s. Do not make it again for the same reason.", c.Reason))
}

// Release proposes a release, or makes it where the user allowed that.
func (e *Engine) Release(ctx context.Context, fleetID int64, project, repo, tag, notes string) (string, error) {
	p, err := e.Project(fleetID, project)
	if err != nil {
		return "", err
	}
	if tag == "" || notes == "" {
		return "", errors.New("a release needs a tag and notes")
	}
	repos, err := store.Find[store.Repo](e.Store, "WHERE project_id = ? AND (? = '' OR slug = ?)", p.ID, repo, repo)
	if err != nil {
		return "", err
	}
	if len(repos) != 1 {
		return "", errors.New("say which repository is released, as owner/name")
	}
	r := repos[0]
	payload := map[string]any{"repo": r.Slug, "trunk": r.Trunk, "tag": tag, "notes": notes}
	if p.Policy.Release == store.Auto {
		return "released", e.publishRelease(ctx, p.ID, payload)
	}
	return "waiting for the owner's approval", store.Insert(e.Store, &store.Approval{
		ProjectID: p.ID, Kind: store.ApproveRelease, Title: r.Slug + " " + tag, Detail: notes, URL: "https://github.com/" + r.Slug + "/releases",
		Payload: payload, Status: store.Pending, Created: store.Now(),
	})
}

func (e *Engine) publishRelease(ctx context.Context, projectID int64, payload map[string]any) error {
	if err := e.Forge.Do(ctx, "release", payload, nil); err != nil {
		return err
	}
	return e.record(projectID, 0, store.Decision, fmt.Sprintf("Released %v %v.", payload["repo"], payload["tag"]))
}

// Released is what a repository released last, and the titles of the commits
// its trunk has that the release has not.
type Released struct {
	Tag       string   `json:"tag"`
	Published string   `json:"published"`
	Since     []string `json:"since"`
}

// LatestRelease looks up the last release of a repository.
func (e *Engine) LatestRelease(ctx context.Context, repo store.Repo) (Released, error) {
	var r Released
	err := e.Forge.Do(ctx, "latest_release", map[string]any{"repo": repo.Slug, "trunk": repo.Trunk}, &r)
	return r, err
}

// Decide is the user's answer to an approval. What it allows is done at once,
// except a merge, which the task takes from here.
func (e *Engine) Decide(ctx context.Context, id int64, approve bool, answer string) error {
	return e.hold(ctx, fmt.Sprintf("approval/%d", id), func() error {
		a, err := store.Get[store.Approval](e.Store, id)
		if err != nil {
			return err
		}
		if a.Status != store.Pending {
			return fmt.Errorf("this was %s already", a.Status)
		}
		if approve {
			switch a.Kind {
			case store.ApproveReply:
				err = e.publish(ctx, a.Payload)
			case store.ApproveRelease:
				err = e.publishRelease(ctx, a.ProjectID, a.Payload)
			case store.ApproveCard:
				err = e.useCard(ctx, a.Payload)
			}
			if err != nil {
				return err
			}
		}
		a.Status, a.Answer, a.Decided = store.Rejected, strings.TrimSpace(answer), store.Now()
		if approve {
			a.Status = store.Approved
		}
		if err := store.Update(e.Store, &a, "status", "answer", "decided"); err != nil {
			return err
		}
		if approve || a.Kind == store.ApproveMerge {
			return nil
		}
		p, err := store.Get[store.Project](e.Store, a.ProjectID)
		if err != nil {
			return err
		}
		return e.tell(p.FleetID, fmt.Sprintf("%s: your owner rejected %q. %s", p.Name, a.Title, or(a.Answer, "They gave no reason.")))
	})
}

// SetShare sets how much of a provider's week a fleet may use.
func (e *Engine) SetShare(fleetID int64, provider string, share int) error {
	if share < 0 || share > 100 {
		return errors.New("a share is 0 to 100")
	}
	return e.Store.Exec(`INSERT INTO allotments (fleet_id, provider, share) VALUES (?, ?, ?)
		ON CONFLICT (fleet_id, provider) DO UPDATE SET share = excluded.share`, fleetID, provider, share)
}

// SetReserve sets how much of a provider's week is kept for the user.
func (e *Engine) SetReserve(provider string, reserve int) error {
	if reserve < 0 || reserve > 100 {
		return errors.New("a reserve is 0 to 100")
	}
	return e.Store.Exec("UPDATE accounts SET reserve = ? WHERE provider = ?", reserve, provider)
}
