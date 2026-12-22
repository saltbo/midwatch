package store

import "encoding/json"

// Fleet is a captain and the projects it looks after.
type Fleet struct {
	ID       int64   `db:"id" json:"id"`
	Name     string  `db:"name" json:"name"`
	Goal     string  `db:"goal" json:"goal"`
	Language string  `db:"language" json:"language"`
	Paused   bool    `db:"paused" json:"paused"`
	Token    string  `db:"token" json:"-"`
	Tactics  Tactics `db:"tactics" json:"tactics"`
	Created  string  `db:"created" json:"created"`
}

// Tactics is how a fleet works towards its goal. The captain may change it;
// each change is kept as a Change, which the user can take back.
type Tactics struct {
	MaxParallel  int      `json:"max_parallel"`  // work sessions at once
	PatrolMins   int      `json:"patrol_mins"`   // minutes between looks at each source
	WorkOrder    []string `json:"work_order"`    // providers for work, best first
	ReviewOrder  []string `json:"review_order"`  // providers for review, best first
	Explore      bool     `json:"explore"`       // take improvements, not only bugs
	MaxRounds    int      `json:"max_rounds"`    // times work is sent back before the captain is asked
	CaptainModel Model    `json:"captain_model"` // what the captain runs on
}

// Model is a provider's model and how hard it thinks.
type Model struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Effort   string `json:"effort"`
}

// DefaultTactics is what a new fleet starts with.
func DefaultTactics() Tactics {
	return Tactics{MaxParallel: 2, PatrolMins: 5, WorkOrder: []string{"codex", "claude"}, ReviewOrder: []string{"claude", "codex"}, MaxRounds: 3, CaptainModel: Model{Provider: "claude"}}
}

// Policy says which acts need the user's approval, each Ask or Auto.
type Policy struct {
	Reply   string `json:"reply"`
	Merge   string `json:"merge"`
	Release string `json:"release"`
}

// The values of a Policy.
const (
	Ask  = "ask"
	Auto = "auto"
)

// DefaultPolicy lets agents talk and propose, and asks before what users feel.
func DefaultPolicy() Policy { return Policy{Reply: Auto, Merge: Ask, Release: Ask} }

// Project is what a captain maintains: one product, in one or more repositories.
type Project struct {
	ID        int64  `db:"id" json:"id"`
	FleetID   int64  `db:"fleet_id" json:"fleet_id"`
	Name      string `db:"name" json:"name"`
	Goal      string `db:"goal" json:"goal"`
	Rules     string `db:"rules" json:"rules"`
	LiveCheck string `db:"live_check" json:"live_check"` // how a change is seen working once merged
	Policy    Policy `db:"policy" json:"policy"`
	Paused    bool   `db:"paused" json:"paused"`
	Created   string `db:"created" json:"created"`
}

// Repo is a repository of a project, and Midwatch's own clone of it.
type Repo struct {
	ID        int64  `db:"id" json:"id"`
	ProjectID int64  `db:"project_id" json:"project_id"`
	Slug      string `db:"slug" json:"slug"`
	Trunk     string `db:"trunk" json:"trunk"`
	Path      string `db:"path" json:"path"`
	Cursor    string `db:"cursor" json:"-"`
	Polled    string `db:"polled" json:"polled"`
	Error     string `db:"error" json:"error"`
}

// The statuses of an Event.
const (
	EventNew     = "new"
	EventReading = "reading"
	EventHandled = "handled"
)

// Event is something a source reported: a hint to look, never an instruction.
type Event struct {
	ID          int64  `db:"id" json:"id"`
	ProjectID   int64  `db:"project_id" json:"project_id"`
	RepoID      int64  `db:"repo_id" json:"repo_id"`
	Source      string `db:"source" json:"source"`
	Key         string `db:"key" json:"key"`
	Fingerprint string `db:"fingerprint" json:"-"`
	Kind        string `db:"kind" json:"kind"`
	Title       string `db:"title" json:"title"`
	URL         string `db:"url" json:"url"`
	Author      string `db:"author" json:"author"`
	Body        string `db:"body" json:"body"`
	Backlog     bool   `db:"backlog" json:"backlog"`
	Status      string `db:"status" json:"status"`
	Outcome     string `db:"outcome" json:"outcome"`
	SessionID   int64  `db:"session_id" json:"session_id"`
	Created     string `db:"created" json:"created"`
	Updated     string `db:"updated" json:"updated"`
}

// The statuses of a Task, in the order a task goes through them.
const (
	TaskQueued    = "queued"
	TaskWorking   = "working"
	TaskReviewing = "reviewing"
	TaskChecking  = "checking" // waiting for CI
	TaskApproval  = "approval" // waiting for the user
	TaskVerifying = "verifying"
	TaskDone      = "done"
	TaskBlocked   = "blocked" // waiting for the captain or the user
	TaskCancelled = "cancelled"
)

// Task is one piece of work, from its brief to seen working.
type Task struct {
	ID          int64  `db:"id" json:"id"`
	ProjectID   int64  `db:"project_id" json:"project_id"`
	RepoID      int64  `db:"repo_id" json:"repo_id"`
	Title       string `db:"title" json:"title"`
	Brief       string `db:"brief" json:"brief"`
	Kind        string `db:"kind" json:"kind"`
	Origin      string `db:"origin" json:"origin"` // key of the event it came from
	Priority    int    `db:"priority" json:"priority"`
	Status      string `db:"status" json:"status"`
	Note        string `db:"note" json:"note"` // what it waits for, or why it stopped
	Summary     string `db:"summary" json:"summary"`
	WorkSession int64  `db:"work_session" json:"work_session"`
	Workdir     string `db:"workdir" json:"workdir"`
	Branch      string `db:"branch" json:"branch"`
	Head        string `db:"head" json:"head"`
	Reviewed    string `db:"reviewed" json:"reviewed"` // the head a review accepted
	PR          int    `db:"pr" json:"pr"`
	PRURL       string `db:"pr_url" json:"pr_url"`
	Rounds      int    `db:"rounds" json:"rounds"`
	Checked     string `db:"checked" json:"-"`
	Created     string `db:"created" json:"created"`
	Updated     string `db:"updated" json:"updated"`
}

// Open reports whether the task still has work ahead.
func (t Task) Open() bool { return t.Status != TaskDone && t.Status != TaskCancelled }

// The kinds of a Session.
const (
	Captain = "captain"
	Triage  = "triage"
	Work    = "work"
	Review  = "review"
	Verify  = "verify"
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
	TaskID    int64  `db:"task_id" json:"task_id"`
	Kind      string `db:"kind" json:"kind"`
	Runtime   string `db:"runtime" json:"runtime"`
	Provider  string `db:"provider" json:"provider"`
	Model     string `db:"model" json:"model"`
	Ref       string `db:"ref" json:"ref"`
	Status    string `db:"status" json:"status"`
	Link      string `db:"link" json:"link"`
	Retries   int    `db:"retries" json:"retries"`
	Error     string `db:"error" json:"error"`
	Started   string `db:"started" json:"started"`
	Ended     string `db:"ended" json:"ended"`
}

// The roles of a Message.
const (
	RoleUser    = "user"
	RoleCaptain = "captain"
	RoleSystem  = "system" // Midwatch telling the captain what happened
)

// Message is a line of the conversation between the user and a captain.
type Message struct {
	ID      int64  `db:"id" json:"id"`
	FleetID int64  `db:"fleet_id" json:"fleet_id"`
	Ext     string `db:"ext" json:"-"` // the runtime's name for it
	Role    string `db:"role" json:"role"`
	Text    string `db:"text" json:"text"`
	Sent    bool   `db:"sent" json:"sent"`
	Created string `db:"created" json:"created"`
}

// The kinds and statuses of an Approval.
const (
	ApproveMerge   = "merge"
	ApproveRelease = "release"
	ApproveReply   = "reply"
	ApproveAnswer  = "question"
	ApproveCard    = "card"

	Pending  = "pending"
	Approved = "approved"
	Rejected = "rejected"
)

// Approval is something only the user can decide.
type Approval struct {
	ID        int64          `db:"id" json:"id"`
	ProjectID int64          `db:"project_id" json:"project_id"`
	TaskID    int64          `db:"task_id" json:"task_id"`
	Kind      string         `db:"kind" json:"kind"`
	Title     string         `db:"title" json:"title"`
	Detail    string         `db:"detail" json:"detail"`
	URL       string         `db:"url" json:"url"`
	Payload   map[string]any `db:"payload" json:"payload"`
	Status    string         `db:"status" json:"status"`
	Answer    string         `db:"answer" json:"answer"`
	Created   string         `db:"created" json:"created"`
	Decided   string         `db:"decided" json:"decided"`
}

// The kinds of a Record.
const (
	Decision = "decision"
	Lesson   = "lesson"
)

// Record is a decision or a lesson of a project, given to every later session of it.
type Record struct {
	ID        int64  `db:"id" json:"id"`
	ProjectID int64  `db:"project_id" json:"project_id"`
	TaskID    int64  `db:"task_id" json:"task_id"`
	Kind      string `db:"kind" json:"kind"`
	Text      string `db:"text" json:"text"`
	Created   string `db:"created" json:"created"`
}

// Change is a change of tactics by the captain.
type Change struct {
	ID       int64   `db:"id" json:"id"`
	FleetID  int64   `db:"fleet_id" json:"fleet_id"`
	Reason   string  `db:"reason" json:"reason"`
	Before   Tactics `db:"before" json:"before"`
	After    Tactics `db:"after" json:"after"`
	Reverted bool    `db:"reverted" json:"reverted"`
	Created  string  `db:"created" json:"created"`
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

func (Fleet) table() string     { return "fleets" }
func (Project) table() string   { return "projects" }
func (Repo) table() string      { return "repos" }
func (Event) table() string     { return "events" }
func (Task) table() string      { return "tasks" }
func (Session) table() string   { return "sessions" }
func (Message) table() string   { return "messages" }
func (Approval) table() string  { return "approvals" }
func (Record) table() string    { return "records" }
func (Change) table() string    { return "changes" }
func (Account) table() string   { return "accounts" }
func (Allotment) table() string { return "allotments" }
