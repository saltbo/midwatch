package runtime

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/saltbo/midwatch/internal/store"
)

// Claude runs Claude Code directly, a process for each turn. A turn writes to
// files and does not end with Midwatch, which finds it again after a restart.
type Claude struct {
	Bin string
	Dir string // where conversations keep their files
}

type claudeSession struct {
	Workdir string `json:"workdir"`
	Repo    string `json:"repo"` // the clone the worktree belongs to, if it has one
	Branch  string `json:"branch"`
	Model   string `json:"model"`
	Effort  string `json:"effort"`
}

// Name implements Runtime.
func (*Claude) Name() string { return "claude" }

// Runs implements Runtime.
func (*Claude) Runs(provider string) bool { return provider == "claude" }

// Models implements Runtime.
func (*Claude) Models() []store.Model {
	return []store.Model{{Provider: "claude", Model: "claude-opus-5-6"}, {Provider: "claude", Model: "claude-sonnet-5-6"}, {Provider: "claude", Model: "claude-haiku-5-5"}}
}

// Check implements Runtime.
func (c *Claude) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := run(ctx, "", "", c.Bin, "auth", "status")
	if strings.Contains(out, `"loggedIn": false`) { // it says so with an exit code, too
		return &Lack{NotSignedIn, "Claude Code is not signed in: run `claude auth login`"}
	}
	return err
}

// Start implements Runtime.
func (c *Claude) Start(ctx context.Context, spec Spec) (string, error) {
	if spec.Model.Provider != "claude" {
		return "", fmt.Errorf("the direct Claude Code runtime cannot run %q", spec.Model.Provider)
	}
	id := uuid()
	s := claudeSession{Workdir: spec.Dir, Model: spec.Model.Model, Effort: spec.Model.Effort}
	dir := filepath.Join(c.Dir, id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if spec.Base != "" {
		s.Repo, s.Workdir, s.Branch = spec.Dir, filepath.Join(dir, "worktree"), "midwatch/"+id[:8]
		if _, err := run(ctx, spec.Dir, "", "git", "worktree", "add", "-q", "-b", s.Branch, s.Workdir, spec.Base); err != nil {
			return "", err
		}
	}
	b, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "session.json"), b, 0o600); err != nil {
		return "", err
	}
	return c.turn(id, 1, spec.Prompt)
}

// Send implements Runtime.
func (c *Claude) Send(ctx context.Context, ref, prompt string) (string, error) {
	id, n := splitRef(ref)
	st, err := c.State(ctx, ref)
	if err != nil {
		return "", err
	}
	if st.Status == Running {
		return "", errors.New("the session is busy")
	}
	return c.turn(id, n+1, prompt)
}

func (c *Claude) turn(id string, n int, prompt string) (string, error) {
	s, err := c.load(id)
	if err != nil {
		return "", err
	}
	base := c.file(id, n, "")
	if err := os.WriteFile(base+"in", []byte(prompt), 0o600); err != nil {
		return "", err
	}
	args := []string{"-p", "--output-format", "json", "--permission-mode", "bypassPermissions"}
	if s.Model != "" {
		args = append(args, "--model", s.Model)
	}
	if s.Effort != "" {
		args = append(args, "--effort", s.Effort)
	}
	if n == 1 {
		args = append(args, "--session-id", id)
	} else {
		args = append(args, "--resume", id)
	}
	// The shell records how the turn ended even when Midwatch is gone.
	script := `base=$1; shift; "$@" <"${base}in" >"${base}out" 2>"${base}err"; echo $? >"${base}exit"`
	cmd := exec.Command("/bin/sh", append([]string{"-c", script, "sh", base, c.Bin}, args...)...)
	cmd.Dir, cmd.Env = s.Workdir, Env()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	pid := cmd.Process.Pid
	go func() { _ = cmd.Wait() }()
	if err := os.WriteFile(base+"pid", []byte(strconv.Itoa(pid)), 0o600); err != nil {
		return "", err
	}
	return id + "#" + strconv.Itoa(n), nil
}

func (c *Claude) file(id string, n int, ext string) string {
	return filepath.Join(c.Dir, id, fmt.Sprintf("%03d.%s", n, ext))
}

func (c *Claude) load(id string) (claudeSession, error) {
	var s claudeSession
	b, err := os.ReadFile(filepath.Join(c.Dir, id, "session.json"))
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(b, &s)
}

// State implements Runtime.
func (c *Claude) State(_ context.Context, ref string) (State, error) {
	id, n := splitRef(ref)
	s, err := c.load(id)
	if err != nil {
		return State{}, err
	}
	st := State{Status: Running, Workdir: s.Workdir, Branch: s.Branch}
	exit, err := os.ReadFile(c.file(id, n, "exit"))
	if err != nil {
		if pid := c.pid(id, n); pid > 0 && syscall.Kill(pid, 0) != nil {
			st.Status, st.Error = Failed, "the turn ended without a result"
		}
		return st, nil
	}
	var res struct {
		Result  string `json:"result"`
		IsError bool   `json:"is_error"`
	}
	out, _ := os.ReadFile(c.file(id, n, "out"))
	perr := json.Unmarshal(out, &res)
	st.Status, st.Reply = Idle, res.Result
	if strings.TrimSpace(string(exit)) != "0" || res.IsError || perr != nil {
		stderr, _ := os.ReadFile(c.file(id, n, "err"))
		st.Status = Failed
		st.Error = strings.TrimSpace(res.Result + "\n" + string(stderr))
		if st.Error == "" {
			st.Error = "Claude Code exited with " + strings.TrimSpace(string(exit))
		}
	}
	return st, nil
}

func (c *Claude) pid(id string, n int) int {
	b, _ := os.ReadFile(c.file(id, n, "pid"))
	pid, _ := strconv.Atoi(string(b))
	return pid
}

// Messages implements Runtime.
func (c *Claude) Messages(ctx context.Context, ref string, last int) ([]Message, error) {
	id, n := splitRef(ref)
	var out []Message
	for i := max(1, n-(last+1)/2+1); i <= n; i++ {
		in, err := os.ReadFile(c.file(id, i, "in"))
		if err != nil {
			return nil, err
		}
		out = append(out, Message{ID: fmt.Sprintf("%d/user", i), User: true, Text: string(in)})
		st, err := c.State(ctx, id+"#"+strconv.Itoa(i))
		if err != nil {
			return nil, err
		}
		if st.Reply != "" {
			out = append(out, Message{ID: fmt.Sprintf("%d/assistant", i), Text: st.Reply})
		}
	}
	return out, nil
}

// Stop implements Runtime.
func (c *Claude) Stop(ctx context.Context, ref string) error {
	st, err := c.State(ctx, ref)
	if err != nil || st.Status != Running {
		return err
	}
	id, n := splitRef(ref)
	// The turn leads its own process group, so this reaches what it started.
	if pid := c.pid(id, n); pid > 0 {
		if err := syscall.Kill(-pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
	}
	return nil
}

// Forget implements Runtime.
func (c *Claude) Forget(ctx context.Context, ref string) error {
	id, _ := splitRef(ref)
	s, err := c.load(id)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if s.Repo != "" {
		if err := dropWorktree(ctx, s.Workdir, s.Branch); err != nil {
			return err
		}
	}
	return os.RemoveAll(filepath.Join(c.Dir, id))
}

func uuid() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
