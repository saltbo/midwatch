package store

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Fleet is a captain and the projects it looks after.
type Fleet struct {
	ID       int64  `db:"id" json:"id"`
	Name     string `db:"name" json:"name"`
	Goal     string `db:"goal" json:"goal"`
	Language string `db:"language" json:"language"`
	Paused   bool   `db:"paused" json:"paused"`
	Idle     bool   `db:"idle" json:"idle"` // the captain said there is no work worth queueing
	Created  string `db:"created" json:"created"`
}

// Project is one thing a fleet looks after. Its crew sees nothing of others.
type Project struct {
	ID      int64  `db:"id" json:"id"`
	FleetID int64  `db:"fleet_id" json:"fleet_id"`
	Name    string `db:"name" json:"name"`
	Goal    string `db:"goal" json:"goal"`
	Paused  bool   `db:"paused" json:"paused"`
	Created string `db:"created" json:"created"`
}

// Connection is something outside, such as a repository, that a plugin
// watches for a project.
type Connection struct {
	ID        int64          `db:"id" json:"id"`
	ProjectID int64          `db:"project_id" json:"project_id"`
	Plugin    string         `db:"plugin" json:"plugin"`
	Target    string         `db:"target" json:"target"`
	Facts     map[string]any `db:"facts" json:"facts"`
	Clone     string         `db:"clone" json:"-"`       // where its files come from, if it has any
	Trunk     string         `db:"trunk" json:"trunk"`   // the branch work starts from
	Path      string         `db:"path" json:"path"`     // Midwatch's own clone
	Cursor    string         `db:"cursor" json:"-"`      // where the next look starts
	Polled    string         `db:"polled" json:"polled"` // the last look
	Error     string         `db:"error" json:"error"`
}

// Key is the key of something its plugin calls k. Two connections of a project
// may each have an issue 1.
func (c Connection) Key(k string) string { return c.Target + "#" + k }

// Model is a provider's model and how hard it thinks. It is written
// provider/model@effort, such as codex/gpt-6.2-sol@high.
type Model struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Effort   string `json:"effort"`
}

func (m Model) String() string {
	s := m.Provider + "/" + m.Model
	if m.Effort != "" {
		s += "@" + m.Effort
	}
	return s
}

// ParseModel reads a model as String writes it.
func ParseModel(s string) (Model, error) {
	p, rest, ok := strings.Cut(strings.TrimSpace(s), "/")
	if !ok || p == "" || rest == "" {
		return Model{}, fmt.Errorf("%q is not a model: write provider/model@effort, such as codex/gpt-6.2-sol@high", s)
	}
	m := Model{Provider: p, Model: rest}
	if i := strings.LastIndex(rest, "@"); i > 0 {
		m.Model, m.Effort = rest[:i], rest[i+1:]
	}
	return m, nil
}

// The statuses of a Job.
const (
	JobQueued    = "queued"
	JobRunning   = "running"
	JobWaiting   = "waiting" // its crew sleeps until something it named happens
	JobDone      = "done"
	JobStuck     = "stuck"
	JobCancelled = "cancelled"
)

// Job is one thing to get done, from start to finish, by one crew member.
type Job struct {
	ID           int64   `db:"id" json:"id"`
	ProjectID    int64   `db:"project_id" json:"project_id"`
	Title        string  `db:"title" json:"title"`
	Brief        string  `db:"brief" json:"brief"`
	Acceptance   string  `db:"acceptance" json:"acceptance"`
	Model        string  `db:"model" json:"model"`
	Backup       string  `db:"backup" json:"backup"` // used while the model has no quota
	ConnectionID int64   `db:"connection_id" json:"connection_id"`
	After        []int64 `db:"after" json:"after"` // jobs that must be done first
	Refs         []int64 `db:"refs" json:"refs"`   // the objects it is about
	Place        float64 `db:"place" json:"place"` // its place in the queue
	Status       string  `db:"status" json:"status"`
	Note         string  `db:"note" json:"note"`     // what it waits for, or why it stopped
	Result       string  `db:"result" json:"result"` // what its crew reported last
	SessionID    int64   `db:"session_id" json:"session_id"`
	Rev          int64   `db:"rev" json:"rev"` // counts its reports
	Created      string  `db:"created" json:"created"`
	Started      string  `db:"started" json:"started"`
	Updated      string  `db:"updated" json:"updated"`
}

// Open reports whether the job still has work ahead.
func (j Job) Open() bool { return j.Status != JobDone && j.Status != JobCancelled }

// The states of a Mail.
const (
	MailOpen = "open"
	MailDone = "done"
)

// Mail says that something changed: the log of an object from FromRev to
// ToRev, or the reports of a job.
type Mail struct {
	ID        int64  `db:"id" json:"id"`
	FleetID   int64  `db:"fleet_id" json:"fleet_id"`
	ProjectID int64  `db:"project_id" json:"project_id"`
	ObjectID  *int64 `db:"object_id" json:"object_id"`
	JobID     *int64 `db:"job_id" json:"job_id"`
	Subject   string `db:"subject" json:"subject"`
	FromRev   int64  `db:"from_rev" json:"from_rev"`
	ToRev     int64  `db:"to_rev" json:"to_rev"`
	ReadRev   int64  `db:"read_rev" json:"read_rev"`
	JudgedRev int64  `db:"judged_rev" json:"judged_rev"`
	Urgent    bool   `db:"urgent" json:"urgent"`
	Why       string `db:"why" json:"why"` // the secretary's reason
	RungRev   int64  `db:"rung_rev" json:"-"`
	State     string `db:"state" json:"state"`
	Until     string `db:"until" json:"until"` // put off until then
	Outcome   string `db:"outcome" json:"outcome"`
	Created   string `db:"created" json:"created"`
	Updated   string `db:"updated" json:"updated"`
}

// The kinds of a Session.
const (
	Chat   = "chat"   // the captain, talking with its owner
	Office = "office" // the captain, at its mail
	Crew   = "crew"   // someone doing a job
)

// The statuses of a Session.
const (
	SessionRunning = "running"
	SessionIdle    = "idle"
	SessionEnded   = "ended"
	SessionFailed  = "failed"
)

// Session is an agent's conversation in a runtime.
type Session struct {
	ID        int64  `db:"id" json:"id"`
	FleetID   int64  `db:"fleet_id" json:"fleet_id"`
	ProjectID int64  `db:"project_id" json:"project_id"`
	JobID     int64  `db:"job_id" json:"job_id"`
	Kind      string `db:"kind" json:"kind"`
	Token     string `db:"token" json:"-"`
	Runtime   string `db:"runtime" json:"runtime"`
	Model     string `db:"model" json:"model"`
	Ref       string `db:"ref" json:"ref"`
	Status    string `db:"status" json:"status"`
	Link      string `db:"link" json:"link"`
	Workdir   string `db:"workdir" json:"workdir"`
	Retries   int    `db:"retries" json:"retries"`
	Error     string `db:"error" json:"error"`
	Started   string `db:"started" json:"started"`
	Ended     string `db:"ended" json:"ended"`
}

// Line is something said in a session.
type Line struct {
	ID        int64  `db:"id" json:"id"`
	SessionID int64  `db:"session_id" json:"session_id"`
	Ext       string `db:"ext" json:"-"` // the runtime's name for it
	Role      string `db:"role" json:"role"`
	Text      string `db:"text" json:"text"`
	At        string `db:"at" json:"at"`
}

// Notice is news for a session that runs.
type Notice struct {
	ID        int64  `db:"id" json:"id"`
	SessionID int64  `db:"session_id" json:"session_id"`
	Text      string `db:"text" json:"text"`
	Given     bool   `db:"given" json:"given"`
}

// Wake is when a session asked to be woken.
type Wake struct {
	ID        int64  `db:"id" json:"id"`
	FleetID   int64  `db:"fleet_id" json:"fleet_id"`
	SessionID int64  `db:"session_id" json:"session_id"` // 0 is the captain at work
	At        string `db:"at" json:"at"`
	Command   string `db:"command" json:"command"`
	Dir       string `db:"dir" json:"dir"`
	Why       string `db:"why" json:"why"`
	Outcome   string `db:"outcome" json:"outcome"` // how the command ended
	Due       bool   `db:"due" json:"due"`
	Done      bool   `db:"done" json:"done"`
	Created   string `db:"created" json:"created"`
}

// The roles of a Message.
const (
	RoleUser    = "user"
	RoleCaptain = "captain"
)

// Message is a line of the conversation between the user and a captain. One
// of the captain's that is not Sent was written while it worked, and the
// captain in the conversation has yet to hear of it.
type Message struct {
	ID      int64  `db:"id" json:"id"`
	FleetID int64  `db:"fleet_id" json:"fleet_id"`
	Ext     string `db:"ext" json:"-"`
	Role    string `db:"role" json:"role"`
	Text    string `db:"text" json:"text"`
	Sent    bool   `db:"sent" json:"sent"`
	Created string `db:"created" json:"created"`
}

// ToolRun is one use of a command of a fleet's toolbox.
type ToolRun struct {
	ID        int64  `db:"id" json:"id"`
	FleetID   int64  `db:"fleet_id" json:"fleet_id"`
	Command   string `db:"command" json:"command"`
	Version   int64  `db:"version" json:"version"`
	SessionID int64  `db:"session_id" json:"session_id"`
	Args      string `db:"args" json:"args"`
	Error     string `db:"error" json:"error"`
	MS        int64  `db:"ms" json:"ms"`
	At        string `db:"at" json:"at"`
}

// Window is a stretch of time a subscription limits use in.
type Window struct {
	Name   string  `json:"name"`   // "5h" or "7d"
	Used   float64 `json:"used"`   // percent
	Resets string  `json:"resets"` // when it starts again
}

// Account is a provider's subscription, as last read.
type Account struct {
	Provider string   `db:"provider" json:"provider"`
	Plan     string   `db:"plan" json:"plan"`
	Windows  []Window `db:"windows" json:"windows"`
	Reserve  int      `db:"reserve" json:"reserve"` // percent kept for the user
	// Cards are resets the user was granted and has not used, and CardExpires
	// is when the first of them is lost.
	Cards       int    `db:"cards" json:"cards"`
	CardExpires string `db:"card_expires" json:"card_expires"`
	Error       string `db:"error" json:"error"`
	Read        string `db:"read" json:"read"`
}

// Window returns the window called name.
func (a Account) Window(name string) (Window, bool) {
	for _, w := range a.Windows {
		if w.Name == name {
			return w, true
		}
	}
	return Window{}, false
}

// SaveAccount writes a reading, keeping the user's reserve.
func (s *Store) SaveAccount(a Account) error {
	w, err := json.Marshal(a.Windows)
	if err != nil {
		return err
	}
	return s.Exec(`INSERT INTO accounts (provider, plan, windows, cards, card_expires, error, read) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (provider) DO UPDATE SET plan = excluded.plan, windows = excluded.windows, cards = excluded.cards, card_expires = excluded.card_expires, error = excluded.error, read = excluded.read`,
		a.Provider, a.Plan, string(w), a.Cards, a.CardExpires, a.Error, a.Read)
}

// Allotment is the share of a subscription's week a fleet may use, and an
// estimate of what it used since the week began, both in percent.
type Allotment struct {
	FleetID  int64   `db:"fleet_id" json:"fleet_id"`
	Provider string  `db:"provider" json:"provider"`
	Share    int     `db:"share" json:"share"`
	Spent    float64 `db:"spent" json:"spent"`
}

func (Fleet) table() string      { return "fleets" }
func (Project) table() string    { return "projects" }
func (Connection) table() string { return "connections" }
func (Object) table() string     { return "objects" }
func (Entry) table() string      { return "log" }
func (Job) table() string        { return "jobs" }
func (Mail) table() string       { return "mail" }
func (Session) table() string    { return "sessions" }
func (Line) table() string       { return "lines" }
func (Notice) table() string     { return "notices" }
func (Wake) table() string       { return "wakes" }
func (Message) table() string    { return "messages" }
func (ToolRun) table() string    { return "tool_runs" }
func (Account) table() string    { return "accounts" }
func (Allotment) table() string  { return "allotments" }
