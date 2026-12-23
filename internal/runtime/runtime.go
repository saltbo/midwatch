// Package runtime is what Midwatch needs of the program that runs coding
// agents: open a conversation, continue it, see how it stands, stop it. The
// engine knows only this, so the program behind it can be replaced without a
// captain forgetting anything.
package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/saltbo/midwatch/internal/store"
)

// Spec is a conversation to open.
type Spec struct {
	Dir    string // the folder the agent works in, or the clone a worktree comes from
	Base   string // the commit of a worktree of its own; empty to work in Dir
	Folder string // what Dir is called where a person sees it; empty for its own name
	Title  string
	Prompt string
	Model  store.Model
}

// The statuses of a State.
const (
	Running    = "running"
	Idle       = "idle"        // the turn is over and Reply holds its answer
	NeedsInput = "needs_input" // the agent asked something outside its reply
	Failed     = "failed"
)

// State is how a conversation stands.
type State struct {
	Status  string
	Reply   string
	Error   string
	Workdir string
	Branch  string
	Link    string // where a person can open the conversation
}

// Message is a line of a conversation.
type Message struct {
	ID   string // stable, unique in the conversation
	User bool
	Text string
}

// Lack is something this machine needs and that its user can mend.
type Lack struct {
	What string // one of the constants below
	Text string
}

// What can be lacking of a program.
const (
	NotInstalled = "installed"
	NotSignedIn  = "signed-in"
	NotRunning   = "running"
	NotReady     = "ready" // it is still starting
)

func (l *Lack) Error() string { return l.Text }

// Runtime runs agents. A ref names a conversation and the turn last asked of
// it; Send returns the ref to use from then on.
type Runtime interface {
	Name() string
	// Runs reports whether it can run a provider's models.
	Runs(provider string) bool
	// Models are those the user prefers, or has.
	Models() []store.Model
	// Check says what is missing for the runtime to work, or nil.
	Check(ctx context.Context) error
	Start(ctx context.Context, spec Spec) (ref string, err error)
	Send(ctx context.Context, ref, prompt string) (string, error)
	State(ctx context.Context, ref string) (State, error)
	Messages(ctx context.Context, ref string, last int) ([]Message, error)
	Stop(ctx context.Context, ref string) error
	// Forget removes what a finished conversation left on disk.
	Forget(ctx context.Context, ref string) error
}

// ErrNoAnswer is returned when a reply holds no JSON object.
var ErrNoAnswer = errors.New("the reply does not end with a JSON object")

// Answer decodes the JSON object a reply ends with.
func Answer(reply string, into any) error {
	s := strings.TrimSpace(reply)
	if i := strings.LastIndex(s, "```json"); i >= 0 {
		body := s[i+len("```json"):]
		if j := strings.LastIndex(body, "```"); j >= 0 {
			body = body[:j]
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(body)), into); err == nil {
			return nil
		}
	}
	end := strings.LastIndex(s, "}")
	for i := strings.Index(s, "{"); i >= 0 && i < end; {
		if json.Unmarshal([]byte(s[i:end+1]), into) == nil {
			return nil
		}
		next := strings.Index(s[i+1:], "{")
		if next < 0 {
			break
		}
		i += 1 + next
	}
	return ErrNoAnswer
}
