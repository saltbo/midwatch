package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/saltbo/midwatch/internal/engine"
	"github.com/saltbo/midwatch/internal/home"
	"github.com/saltbo/midwatch/internal/store"
)

// Server answers the user's programs and the captains' tools.
type Server struct {
	Engine  *engine.Engine
	Home    home.Dir
	Version string
	// Checks finds out what is missing on this machine.
	Checks func(ctx context.Context) []Check

	mu      sync.Mutex
	checks  []Check
	checked time.Time
}

type op func(ctx context.Context, raw json.RawMessage) (any, error)

// take makes an op of a function with typed arguments.
func take[A any](fn func(ctx context.Context, a A) (any, error)) op {
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		var a A
		if len(raw) > 0 && string(raw) != "null" {
			if err := json.Unmarshal(raw, &a); err != nil {
				return nil, fmt.Errorf("the arguments do not fit: %w", err)
			}
		}
		return fn(ctx, a)
	}
}

// done is for ops that only succeed or fail.
func done(err error) (any, error) { return struct{}{}, err }

// Listen serves until ctx ends.
func (s *Server) Listen(ctx context.Context) error {
	owner, err := ownerToken(s.Home)
	if err != nil {
		return err
	}
	path := s.Home.Socket()
	if c, err := net.Dial("unix", path); err == nil {
		_ = c.Close()
		return errors.New("Midwatch is already running")
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return errors.Join(err, l.Close())
	}
	srv := &http.Server{Handler: s.handler(owner), BaseContext: func(net.Listener) context.Context { return ctx }, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func (s *Server) handler(owner string) http.Handler {
	ownerOps := s.ownerOps()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/{op}", func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		ops := ownerOps
		if subtle.ConstantTimeCompare([]byte(tok), []byte(owner)) != 1 {
			f, err := store.One[store.Fleet](s.Engine.Store, "WHERE token = ?", tok)
			if err != nil {
				answer(w, http.StatusUnauthorized, map[string]string{"error": "this token opens nothing"})
				return
			}
			ops = s.captainOps(f.ID)
		}
		fn, ok := ops[r.PathValue("op")]
		if !ok {
			answer(w, http.StatusNotFound, map[string]string{"error": "you cannot ask for " + r.PathValue("op")})
			return
		}
		var raw json.RawMessage
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&raw); err != nil {
			answer(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		out, err := fn(r.Context(), raw)
		if err != nil {
			answer(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
			return
		}
		answer(w, http.StatusOK, out)
	})
	return mux
}

func answer(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

type id struct {
	ID int64 `json:"id"`
}

func (s *Server) ownerOps() map[string]op {
	e := s.Engine
	return map[string]op{
		"ping": take(func(context.Context, struct{}) (any, error) { return struct{}{}, nil }),
		"state": take(func(ctx context.Context, a struct {
			Rev int64 `json:"rev"`
		}) (any, error) {
			ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
			defer cancel()
			if a.Rev > 0 {
				e.Store.Wait(ctx, a.Rev)
			}
			return s.State(context.WithoutCancel(ctx))
		}),
		"check": take(func(ctx context.Context, _ struct{}) (any, error) {
			s.mu.Lock()
			s.checked = time.Time{}
			s.mu.Unlock()
			return s.look(ctx), nil
		}),
		"say": take(func(_ context.Context, a struct {
			Fleet int64  `json:"fleet"`
			Text  string `json:"text"`
		}) (any, error) {
			return done(e.Say(a.Fleet, a.Text))
		}),
		"decide": take(func(ctx context.Context, a struct {
			ID      int64  `json:"id"`
			Approve bool   `json:"approve"`
			Answer  string `json:"answer"`
		}) (any, error) {
			return done(e.Decide(ctx, a.ID, a.Approve, a.Answer))
		}),
		"fleet.new": take(func(_ context.Context, a struct{ Name, Goal, Language string }) (any, error) {
			return e.NewFleet(a.Name, a.Goal, a.Language)
		}),
		"fleet.set":   take(func(_ context.Context, f store.Fleet) (any, error) { return done(s.setFleet(f)) }),
		"project.set": take(func(_ context.Context, p store.Project) (any, error) { return done(e.SetProject(p)) }),
		"project.new": take(func(ctx context.Context, a struct {
			Fleet int64
			Name  string
			Goal  string
			Repos []string
		}) (any, error) {
			return e.NewProject(ctx, a.Fleet, a.Name, a.Goal, a.Repos)
		}),
		"project.remove": take(func(ctx context.Context, a id) (any, error) { return done(e.RemoveProject(ctx, a.ID)) }),
		"repo.add": take(func(ctx context.Context, a struct {
			Project int64
			Slug    string
		}) (any, error) {
			return done(e.AddRepo(ctx, a.Project, a.Slug))
		}),
		"task.done": take(func(ctx context.Context, a id) (any, error) { return done(e.Done(ctx, a.ID)) }),
		"task.retry": take(func(ctx context.Context, a id) (any, error) {
			f, err := s.fleetOf(a.ID)
			if err != nil {
				return nil, err
			}
			return done(e.Retry(ctx, f, a.ID))
		}),
		"task.cancel": take(func(ctx context.Context, a id) (any, error) {
			f, err := s.fleetOf(a.ID)
			if err != nil {
				return nil, err
			}
			return done(e.Cancel(ctx, f, a.ID, "cancelled by its owner"))
		}),
		"tactics.revert": take(func(_ context.Context, a id) (any, error) { return done(e.Revert(a.ID)) }),
		"record.remove": take(func(_ context.Context, a id) (any, error) {
			return done(e.Store.Exec("DELETE FROM records WHERE id = ?", a.ID))
		}),
		"share.set": take(func(_ context.Context, a struct {
			Fleet    int64
			Provider string
			Share    int
		}) (any, error) {
			return done(e.SetShare(a.Fleet, a.Provider, a.Share))
		}),
		"reserve.set": take(func(_ context.Context, a struct {
			Provider string
			Reserve  int
		}) (any, error) {
			return done(e.SetReserve(a.Provider, a.Reserve))
		}),
		"runtime.set": take(func(ctx context.Context, a struct{ Name string }) (any, error) {
			if _, ok := e.Runtimes[a.Name]; !ok {
				return nil, fmt.Errorf("there is no runtime %q", a.Name)
			}
			if err := e.Store.SetSetting("runtime", a.Name); err != nil {
				return nil, err
			}
			s.mu.Lock()
			s.checked = time.Time{}
			s.mu.Unlock()
			return s.look(ctx), nil
		}),
	}
}

// setFleet keeps what the app does not know, such as the token.
func (s *Server) setFleet(next store.Fleet) error {
	f, err := store.Get[store.Fleet](s.Engine.Store, next.ID)
	if err != nil {
		return err
	}
	f.Name, f.Goal, f.Language, f.Paused = next.Name, next.Goal, next.Language, next.Paused
	return s.Engine.SetFleet(f)
}

func (s *Server) fleetOf(task int64) (int64, error) {
	t, err := store.Get[store.Task](s.Engine.Store, task)
	if err != nil {
		return 0, err
	}
	p, err := store.Get[store.Project](s.Engine.Store, t.ProjectID)
	return p.FleetID, err
}

func (s *Server) look(ctx context.Context) []Check {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Since(s.checked) > time.Minute {
		s.checks, s.checked = s.Checks(ctx), time.Now()
	}
	return s.checks
}

// State gathers everything the user's programs show.
func (s *Server) State(ctx context.Context) (State, error) {
	db := s.Engine.Store
	st := State{Rev: db.Rev(), Version: s.Version, Checks: s.look(ctx)}
	r, err := s.Engine.Runtime()
	if err != nil {
		return st, err
	}
	st.Runtime = r.Name()
	for _, n := range []string{"t3", "claude"} {
		if _, ok := s.Engine.Runtimes[n]; ok {
			st.Runtimes = append(st.Runtimes, n)
		}
	}
	if st.Accounts, err = store.Find[store.Account](db, "ORDER BY provider"); err != nil {
		return st, err
	}
	fleets, err := store.Find[store.Fleet](db, "ORDER BY id")
	if err != nil {
		return st, err
	}
	for _, f := range fleets {
		x, err := s.Fleet(f)
		if err != nil {
			return st, err
		}
		st.Fleets = append(st.Fleets, x)
	}
	return st, nil
}

// Fleet gathers a fleet with what is in it.
func (s *Server) Fleet(f store.Fleet) (Fleet, error) {
	db := s.Engine.Store
	out := Fleet{Fleet: f}
	c, err := store.One[store.Session](db, "WHERE fleet_id = ? AND kind = ? ORDER BY id DESC", f.ID, store.Captain)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return out, err
	}
	out.Busy, out.Link = c.Status == store.SessionRunning, c.Link
	if out.Messages, err = store.Find[store.Message](db, "WHERE id IN (SELECT id FROM messages WHERE fleet_id = ? ORDER BY id DESC LIMIT 200) ORDER BY id", f.ID); err != nil {
		return out, err
	}
	if out.Changes, err = store.Find[store.Change](db, "WHERE fleet_id = ? ORDER BY id DESC LIMIT 20", f.ID); err != nil {
		return out, err
	}
	if out.Allotments, err = store.Find[store.Allotment](db, "WHERE fleet_id = ? ORDER BY provider", f.ID); err != nil {
		return out, err
	}
	projects, err := store.Find[store.Project](db, "WHERE fleet_id = ? ORDER BY id", f.ID)
	if err != nil {
		return out, err
	}
	for _, p := range projects {
		x, err := s.project(p)
		if err != nil {
			return out, err
		}
		out.Projects = append(out.Projects, x)
	}
	return out, nil
}

func (s *Server) project(p store.Project) (Project, error) {
	db := s.Engine.Store
	out := Project{Project: p}
	var err error
	if out.Repos, err = store.Find[store.Repo](db, "WHERE project_id = ? ORDER BY id", p.ID); err != nil {
		return out, err
	}
	slugs := map[int64]string{}
	for _, r := range out.Repos {
		slugs[r.ID] = r.Slug
	}
	tasks, err := store.Find[store.Task](db, `WHERE project_id = ? AND (status NOT IN ('done', 'cancelled')
		OR id IN (SELECT id FROM tasks WHERE project_id = ? AND status IN ('done', 'cancelled') ORDER BY updated DESC LIMIT 30))
		ORDER BY status IN ('done', 'cancelled'), CASE WHEN status IN ('done', 'cancelled') THEN updated END DESC, priority DESC, id`, p.ID, p.ID)
	if err != nil {
		return out, err
	}
	for _, t := range tasks {
		ss, err := store.Find[store.Session](db, "WHERE task_id = ? ORDER BY id", t.ID)
		if err != nil {
			return out, err
		}
		out.Tasks = append(out.Tasks, Task{Task: t, Repo: slugs[t.RepoID], Sessions: ss})
	}
	if out.Approvals, err = store.Find[store.Approval](db, "WHERE project_id = ? AND status = 'pending' ORDER BY id", p.ID); err != nil {
		return out, err
	}
	if out.Records, err = store.Find[store.Record](db, "WHERE project_id = ? ORDER BY id DESC LIMIT 100", p.ID); err != nil {
		return out, err
	}
	events, err := store.Find[store.Event](db, "WHERE project_id = ? AND status <> 'handled'", p.ID)
	for _, ev := range events {
		if ev.Status == store.EventReading {
			out.Watching = true
		} else {
			out.Unread++
		}
	}
	return out, err
}
