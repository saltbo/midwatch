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

// Server answers the user's programs and the tools of sessions.
type Server struct {
	Engine  *engine.Engine
	Home    home.Dir
	Version string
	// Checks finds out what is missing on this machine.
	Checks func(ctx context.Context) []Check
	// Providers are those the user has the programs of.
	Providers func() []string
	// Refresh updates process-wide discovery state before an explicit check.
	Refresh func(context.Context)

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
			who, err := s.caller(tok)
			if err != nil {
				answer(w, http.StatusUnauthorized, map[string]string{"error": "this session is over"})
				return
			}
			ops = s.toolOps(func(string) (engine.Caller, error) { return who, nil })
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

// caller finds the session a token speaks for, while it lasts.
func (s *Server) caller(token string) (engine.Caller, error) {
	var c engine.Caller
	var err error
	if token == "" {
		return c, store.ErrNotFound
	}
	if c.Session, err = store.One[store.Session](s.Engine.Store, "WHERE token = ? AND status IN ('running', 'idle')", token); err != nil {
		return c, err
	}
	c.Fleet, err = store.Get[store.Fleet](s.Engine.Store, c.Session.FleetID)
	return c, err
}

// asOwner is the owner speaking to a fleet, which need not be named while
// there is one.
func (s *Server) asOwner(name string) (engine.Caller, error) {
	fs, err := store.Find[store.Fleet](s.Engine.Store, "WHERE ? IN ('', name)", name)
	if err != nil {
		return engine.Caller{}, err
	}
	switch {
	case len(fs) == 1:
		return engine.Caller{Fleet: fs[0]}, nil
	case len(fs) == 0:
		return engine.Caller{}, errors.New("there is no such fleet")
	}
	return engine.Caller{}, errors.New("there are several fleets: name one with --fleet")
}

// Run is a run of mw.
type Run struct {
	Fleet string   `json:"fleet,omitempty"` // from the owner, who has several
	Argv  []string `json:"argv"`
	Stdin string   `json:"stdin,omitempty"`
	Dir   string   `json:"dir,omitempty"`
}

// ToolCall is what a command of a toolbox asks while it runs.
type ToolCall struct {
	Fleet string          `json:"fleet,omitempty"`
	Op    string          `json:"op"`
	Args  json.RawMessage `json:"args"`
	Dir   string          `json:"dir"`
}

// Ran reports a run of a toolbox's command.
type Ran struct {
	Fleet string `json:"fleet,omitempty"`
	store.ToolRun
}

// toolOps are what mw needs, for whoever runs it.
func (s *Server) toolOps(who func(fleet string) (engine.Caller, error)) map[string]op {
	e := s.Engine
	return map[string]op{
		"mw": take(func(ctx context.Context, a Run) (any, error) {
			c, err := who(a.Fleet)
			if err != nil {
				return nil, err
			}
			return e.MW(ctx, c, a.Argv, a.Stdin, a.Dir)
		}),
		"tool": take(func(ctx context.Context, a ToolCall) (any, error) {
			c, err := who(a.Fleet)
			if err != nil {
				return nil, err
			}
			return e.Tool(ctx, c, a.Op, a.Args, a.Dir)
		}),
		"ran": take(func(_ context.Context, a Ran) (any, error) {
			c, err := who(a.Fleet)
			if err != nil {
				return nil, err
			}
			return done(e.Ran(c, a.ToolRun))
		}),
	}
}

func (s *Server) ownerOps() map[string]op {
	e := s.Engine
	ops := map[string]op{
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
			if s.Refresh != nil {
				s.Refresh(ctx)
			}
			s.forget()
			return s.look(ctx), nil
		}),
		"say": take(func(_ context.Context, a struct {
			Fleet int64  `json:"fleet"`
			Text  string `json:"text"`
		}) (any, error) {
			return done(e.Say(a.Fleet, a.Text))
		}),
		"fleet.new": take(func(_ context.Context, a struct{ Name, Goal, Language string }) (any, error) {
			return e.NewFleet(a.Name, a.Goal, a.Language, s.Providers())
		}),
		"fleet.set": take(func(_ context.Context, a store.Fleet) (any, error) {
			f, err := store.Get[store.Fleet](e.Store, a.ID)
			if err != nil {
				return nil, err
			}
			f.Name, f.Goal, f.Language, f.Paused = a.Name, a.Goal, a.Language, a.Paused
			return done(e.SetFleet(f))
		}),
		"project.set": take(func(_ context.Context, p store.Project) (any, error) { return done(e.SetProject(p)) }),
		"project.new": take(func(ctx context.Context, a struct {
			Fleet   int64
			Name    string
			Goal    string
			Connect []engine.Target
		}) (any, error) {
			return e.NewProject(ctx, a.Fleet, a.Name, a.Goal, a.Connect)
		}),
		"project.connect": take(func(ctx context.Context, a struct {
			Project int64
			engine.Target
		}) (any, error) {
			return done(e.Connect(ctx, a.Project, a.Target))
		}),
		"project.remove": take(func(ctx context.Context, a id) (any, error) { return done(e.RemoveProject(ctx, a.ID)) }),
		"revert": take(func(_ context.Context, a struct{ Fleet, ID, Rev int64 }) (any, error) {
			return done(e.RevertObject(a.Fleet, a.ID, a.Rev, store.Actor{Name: "owner"}, ""))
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
			s.forget()
			return s.look(ctx), nil
		}),
	}
	for name, fn := range s.toolOps(s.asOwner) {
		ops[name] = fn
	}
	return ops
}

// forget has the next look at this machine be a new one.
func (s *Server) forget() {
	s.mu.Lock()
	s.checked = time.Time{}
	s.mu.Unlock()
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
	if info, err := os.Stat(s.Home.LegacyDB()); err == nil && !info.IsDir() {
		st.LegacyDB = s.Home.LegacyDB()
	}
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
func (s *Server) Fleet(f store.Fleet) (out Fleet, err error) {
	db := s.Engine.Store
	out.Fleet = f
	chat, err := store.One[store.Session](db, "WHERE fleet_id = ? AND kind = 'chat' ORDER BY id DESC", f.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return out, err
	}
	out.Busy, out.Link = chat.Status == store.SessionRunning, chat.Link
	office, err := store.One[store.Session](db, "WHERE fleet_id = ? AND kind = 'office' AND status = 'running'", f.ID)
	if err == nil {
		out.Office = &office
	} else if !errors.Is(err, store.ErrNotFound) {
		return out, err
	}
	if out.Messages, err = store.Find[store.Message](db, "WHERE id IN (SELECT id FROM messages WHERE fleet_id = ? ORDER BY id DESC LIMIT 200) ORDER BY id", f.ID); err != nil {
		return out, err
	}
	if out.Settings, err = s.Engine.Settings(f.ID); err != nil {
		return out, err
	}
	if out.Allotments, err = store.Find[store.Allotment](db, "WHERE fleet_id = ? ORDER BY provider", f.ID); err != nil {
		return out, err
	}
	if out.Models, err = s.Engine.Records(f.ID); err != nil {
		return out, err
	}
	projects, err := store.Find[store.Project](db, "WHERE fleet_id = ? ORDER BY id", f.ID)
	if err != nil {
		return out, err
	}
	names := map[int64]string{}
	for _, p := range projects {
		names[p.ID] = p.Name
		cs, err := store.Find[store.Connection](db, "WHERE project_id = ? ORDER BY id", p.ID)
		if err != nil {
			return out, err
		}
		out.Projects = append(out.Projects, Project{Project: p, Connections: cs})
	}
	if err := s.work(&out, names); err != nil {
		return out, err
	}
	return out, s.book(&out, names)
}

// work gathers the mail and the jobs.
func (s *Server) work(out *Fleet, names map[int64]string) error {
	db := s.Engine.Store
	ms, err := store.Find[store.Mail](db, `WHERE fleet_id = ? AND (state = 'open' OR id IN (SELECT id FROM mail WHERE fleet_id = ? AND state = 'done' ORDER BY updated DESC LIMIT 50))
		ORDER BY state = 'done', urgent DESC, CASE state WHEN 'done' THEN updated END DESC, id`, out.ID, out.ID)
	if err != nil {
		return err
	}
	for _, m := range ms {
		x := Mail{Mail: m, Project: names[m.ProjectID]}
		if m.ObjectID != nil {
			o, err := store.Get[store.Object](db, *m.ObjectID)
			if err != nil {
				return err
			}
			x.URL = o.Text("url")
			if x.Object, x.Entry, err = about(db, o, m.ToRev); err != nil {
				return err
			}
		}
		if m.JobID != nil {
			j, err := store.Get[store.Job](db, *m.JobID)
			if err != nil {
				return err
			}
			// Nothing is reported of a job after it is done, so every report but
			// the last said that it was stuck.
			x.Report = &Report{Title: j.Title, Status: store.JobStuck}
			if j.Status == store.JobDone && m.ToRev == j.Rev {
				x.Report.Status = store.JobDone
			}
		}
		out.Mail = append(out.Mail, x)
	}
	jobs, err := store.Find[store.Job](db, `WHERE project_id IN (SELECT id FROM projects WHERE fleet_id = ?) AND (status NOT IN ('done', 'cancelled')
		OR id IN (SELECT id FROM jobs WHERE status IN ('done', 'cancelled') AND project_id IN (SELECT id FROM projects WHERE fleet_id = ?) ORDER BY updated DESC LIMIT 60))
		ORDER BY CASE status WHEN 'stuck' THEN 0 WHEN 'running' THEN 1 WHEN 'waiting' THEN 2 WHEN 'queued' THEN 3 ELSE 4 END, CASE WHEN status IN ('done', 'cancelled') THEN updated END DESC, place, id`, out.ID, out.ID)
	if err != nil {
		return err
	}
	for _, j := range jobs {
		ss, err := store.Find[store.Session](db, "WHERE job_id = ? ORDER BY id", j.ID)
		if err != nil {
			return err
		}
		x := Job{Job: j, Project: names[j.ProjectID], Sessions: ss}
		if j.Status == store.JobQueued {
			// The queue reports its own trouble in the log: here it must not take
			// everything else from the user's sight.
			x.Waits, _ = s.Engine.Waits(out.Fleet, out.Settings, j)
		}
		out.Jobs = append(out.Jobs, x)
	}
	return nil
}

// about returns an object as it was at a revision, and the change that made it so.
func about(db *store.Store, o store.Object, rev int64) (*store.Object, *store.Entry, error) {
	x, err := store.One[store.Entry](db, "WHERE object_id = ? AND rev = ?", o.ID, rev)
	if errors.Is(err, store.ErrNotFound) {
		return &o, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	x.Patch = nil
	if o.Rev > rev {
		o.Data, err = db.Was(o.ID, rev)
	}
	return &o, &x, err
}

// book gathers how the fleet works: the handbook, the toolbox, what was
// decided and learned, and how that changed.
func (s *Server) book(out *Fleet, names map[int64]string) error {
	db := s.Engine.Store
	kept := func(typ string) ([]store.Object, error) {
		return store.Find[store.Object](db, "WHERE fleet_id = ? AND type = ? AND json_extract(data, '$.status') = 'active' ORDER BY project_id, id DESC", out.ID, typ)
	}
	pages, err := kept("core/handbook")
	if err != nil {
		return err
	}
	for _, p := range pages {
		text, err := db.Blob(p.Text("text"))
		if err != nil {
			return err
		}
		out.Handbook = append(out.Handbook, Page{Object: p, Project: names[p.ProjectID], Text: text})
	}
	if out.Decisions, err = kept("core/decision"); err != nil {
		return err
	}
	if out.Lessons, err = kept("core/lesson"); err != nil {
		return err
	}
	box, err := db.Object(store.Scope{Fleet: out.ID}, "core/toolbox", "toolbox")
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if list, ok := box.Data["commands"].([]any); ok {
		for _, c := range list {
			out.Commands = append(out.Commands, fmt.Sprint(c))
		}
	}
	es, err := store.Find[store.Entry](db, "WHERE actor <> 'midwatch' AND object_id IN (SELECT id FROM objects WHERE fleet_id = ? AND type IN ('core/handbook', 'core/settings', 'core/toolbox')) ORDER BY id DESC LIMIT 30", out.ID)
	if err != nil {
		return err
	}
	for _, x := range es {
		o, err := store.Get[store.Object](db, x.ObjectID)
		if err != nil {
			return err
		}
		// What it changed can be long, and is not shown.
		x.Patch = nil
		if o.Type == "core/settings" {
			full, err := store.Get[store.Entry](db, x.ID)
			if err != nil {
				return err
			}
			x.Patch = full.Patch
		}
		out.Changes = append(out.Changes, Change{Entry: x, Type: o.Type, Key: o.Key, Now: o.Rev})
	}
	return nil
}
