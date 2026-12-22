package api

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/saltbo/midwatch/internal/engine"
	"github.com/saltbo/midwatch/internal/store"
)

// captainOps are what the captain of a fleet can ask for. Approvals are not
// among them, and neither are quota shares and policies.
func (s *Server) captainOps(fleet int64) map[string]op {
	e := s.Engine
	return map[string]op{
		"status": take(func(_ context.Context, _ struct{}) (any, error) {
			f, err := store.Get[store.Fleet](e.Store, fleet)
			if err != nil {
				return nil, err
			}
			x, err := s.Fleet(f)
			if err != nil {
				return nil, err
			}
			x.Messages = nil // it was there
			for i := range x.Projects {
				x.Projects[i].Records = nil
			}
			acc, err := store.Find[store.Account](e.Store, "ORDER BY provider")
			return map[string]any{"fleet": x, "accounts": acc, "providers": engine.Providers}, err
		}),
		"project": take(func(_ context.Context, a struct{ Name string }) (any, error) {
			p, err := e.Project(fleet, a.Name)
			if err != nil {
				return nil, err
			}
			x, err := s.project(p)
			if err != nil {
				return nil, err
			}
			ev, err := store.Find[store.Event](e.Store, "WHERE project_id = ? ORDER BY updated DESC LIMIT 40", p.ID)
			for i := range ev {
				ev[i].Body = ""
			}
			return map[string]any{"project": x, "events": ev}, err
		}),
		"latest": take(func(ctx context.Context, a struct{ Project string }) (any, error) {
			p, err := e.Project(fleet, a.Project)
			if err != nil {
				return nil, err
			}
			repos, err := store.Find[store.Repo](e.Store, "WHERE project_id = ?", p.ID)
			if err != nil {
				return nil, err
			}
			out := map[string]engine.Released{}
			for _, r := range repos {
				if out[r.Slug], err = e.LatestRelease(ctx, r); err != nil {
					return nil, err
				}
			}
			return out, nil
		}),
		"task.new": take(func(_ context.Context, a struct {
			Project, Repo, Title, Brief, Kind string
			Priority                          int
		}) (any, error) {
			return e.NewTask(fleet, a.Project, a.Repo, a.Title, a.Brief, a.Kind, a.Priority)
		}),
		"task.show": take(func(_ context.Context, a id) (any, error) {
			t, err := e.Task(fleet, a.ID)
			if err != nil {
				return nil, err
			}
			ss, err := store.Find[store.Session](e.Store, "WHERE task_id = ? ORDER BY id", t.ID)
			return Task{Task: t, Sessions: ss}, err
		}),
		"task.answer": take(func(ctx context.Context, a struct {
			ID   int64
			Text string
		}) (any, error) {
			return done(e.Answer(ctx, fleet, a.ID, a.Text))
		}),
		"task.retry": take(func(ctx context.Context, a id) (any, error) { return done(e.Retry(ctx, fleet, a.ID)) }),
		"task.cancel": take(func(ctx context.Context, a struct {
			ID     int64
			Reason string
		}) (any, error) {
			if a.Reason == "" {
				return nil, errors.New("say why it is cancelled")
			}
			return map[string]string{"result": "cancelled, and its pull request is closed if it had one"}, e.Cancel(ctx, fleet, a.ID, a.Reason)
		}),
		"note": take(func(_ context.Context, a struct{ Project, Kind, Text string }) (any, error) {
			return done(e.Note(fleet, a.Project, a.Kind, a.Text))
		}),
		"direct": take(func(_ context.Context, a struct{ Project, Field, Text string }) (any, error) {
			return done(e.Direct(fleet, a.Project, a.Field, a.Text))
		}),
		"tactics": take(func(_ context.Context, a struct {
			Set    json.RawMessage
			Reason string
		}) (any, error) {
			f, err := store.Get[store.Fleet](e.Store, fleet)
			if err != nil || len(a.Set) == 0 {
				return f.Tactics, err
			}
			next := f.Tactics
			if err := json.Unmarshal(a.Set, &next); err != nil { // the rest stays as it is
				return nil, err
			}
			return next, e.SetTactics(fleet, next, a.Reason)
		}),
		"card": take(func(ctx context.Context, a struct{ Project, Provider, Reason string }) (any, error) {
			return map[string]string{"result": "waiting for the owner's approval"}, e.Card(ctx, fleet, a.Project, a.Provider, a.Reason)
		}),
		"release": take(func(ctx context.Context, a struct{ Project, Repo, Tag, Notes string }) (any, error) {
			how, err := e.Release(ctx, fleet, a.Project, a.Repo, a.Tag, a.Notes)
			return map[string]string{"result": how}, err
		}),
	}
}
