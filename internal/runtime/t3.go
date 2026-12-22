package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// T3 runs agents as threads of a T3 Code server on this machine, through its
// command line. The user sees the same threads in T3 Code, on every device.
type T3 struct {
	Bin  string // the t3 command
	Home string // T3's data directory; empty for the user's own
}

// t3Providers are T3's names of the providers.
var t3Providers = map[string]struct{ id, effort string }{
	"claude": {"claudeAgent", "effort"},
	"codex":  {"codex", "reasoningEffort"},
}

// t3Protocol is the version of T3's own protocol that Stop speaks. A server
// that speaks another refuses the connection.
const t3Protocol = "2"

type t3Thread struct {
	Thread struct {
		ThreadID     string `json:"threadId"`
		Link         string `json:"link"`
		Status       string `json:"status"`
		ActiveRunID  string `json:"activeRunId"`
		LatestRunID  string `json:"latestRunId"`
		Branch       string `json:"branch"`
		WorktreePath string `json:"worktreePath"`
		RunCount     int    `json:"runCount"`
		Pending      int    `json:"pendingRequestCount"`
	} `json:"thread"`
	Messages []struct {
		Role  string `json:"role"`
		RunID string `json:"runId"`
		Text  string `json:"text"`
	} `json:"messages"`
	Error any `json:"error"`
}

// Name implements Runtime.
func (*T3) Name() string { return "t3" }

// Providers implements Runtime.
func (*T3) Providers() []string { return []string{"claude", "codex"} }

func (t *T3) run(ctx context.Context, stdin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	if t.Home != "" {
		// Flags come after the subcommand, which is one or two words.
		n := 2
		args = append(append(append([]string{}, args[:n]...), "--base-dir", t.Home), args[n:]...)
	}
	return run(ctx, "", stdin, t.Bin, args...)
}

// Check implements Runtime.
func (t *T3) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if _, err := run(ctx, "", "", t.Bin, "--version"); err != nil {
		return err
	}
	origin, err := t.origin()
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/.well-known/t3/environment", nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return errors.New("T3 Code is not running")
	}
	defer res.Body.Close()
	var env struct {
		ID string `json:"environmentId"`
	}
	if err := json.NewDecoder(res.Body).Decode(&env); err != nil || env.ID == "" {
		return errors.New("T3 Code is still starting")
	}
	return nil
}

// Start implements Runtime.
func (t *T3) Start(ctx context.Context, spec Spec) (string, error) {
	p, ok := t3Providers[spec.Model.Provider]
	if !ok {
		return "", fmt.Errorf("T3 Code: provider %q is not supported", spec.Model.Provider)
	}
	if out, err := t.run(ctx, "", "project", "add", spec.Dir); err != nil && !strings.Contains(out+err.Error(), "already") {
		return "", err
	}
	args := []string{"thread", "start", "--json", "--title", spec.Title, "--provider", p.id, "--model", spec.Model.Model}
	if spec.Model.Effort != "" {
		args = append(args, "--option", p.effort+"="+spec.Model.Effort)
	}
	if spec.Base != "" {
		args = append(args, "--worktree", spec.Base)
	}
	out, err := t.run(ctx, spec.Prompt, append(args, spec.Dir, "-")...)
	if err != nil {
		return "", err
	}
	return t3Ref(out, "")
}

// Send implements Runtime.
func (t *T3) Send(ctx context.Context, ref, prompt string) (string, error) {
	id, _ := splitRef(ref)
	out, err := t.run(ctx, prompt, "thread", "send", "--json", id, "-")
	if err != nil {
		return "", err
	}
	return t3Ref(out, id)
}

// t3Ref reads the thread and its run from what start or send printed. A run
// is known by its number, since a thread shows the state of an earlier run
// until the new one begins.
func t3Ref(out, id string) (string, error) {
	var r struct {
		ThreadID string `json:"threadId"`
		RunID    string `json:"runId"`
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		return "", fmt.Errorf("T3 Code answered %.200q: %w", out, err)
	}
	if r.ThreadID == "" {
		r.ThreadID = id
	}
	if r.ThreadID == "" {
		return "", fmt.Errorf("T3 Code named no thread: %.200q", out)
	}
	return r.ThreadID + "#" + strconv.Itoa(ordinal(r.RunID)), nil
}

func ordinal(run string) int {
	n, _ := strconv.Atoi(run[strings.LastIndex(run, ":")+1:])
	return n
}

func splitRef(ref string) (id string, turn int) {
	i := strings.LastIndex(ref, "#")
	if i < 0 {
		return ref, 0
	}
	turn, _ = strconv.Atoi(ref[i+1:])
	return ref[:i], turn
}

func (t *T3) show(ctx context.Context, id string, last int) (t3Thread, error) {
	var th t3Thread
	out, err := t.run(ctx, "", "thread", "show", "--json", "--messages", strconv.Itoa(last), id)
	if err != nil {
		return th, err
	}
	return th, json.Unmarshal([]byte(out), &th)
}

// State implements Runtime.
func (t *T3) State(ctx context.Context, ref string) (State, error) {
	id, turn := splitRef(ref)
	th, err := t.show(ctx, id, 4)
	if err != nil {
		return State{}, err
	}
	return t3State(th, turn), nil
}

func t3State(th t3Thread, turn int) State {
	st := State{Status: Running, Workdir: th.Thread.WorktreePath, Branch: th.Thread.Branch, Link: th.Thread.Link}
	switch {
	case th.Thread.Pending > 0:
		st.Status = NeedsInput
	case ordinal(th.Thread.LatestRunID) < turn || th.Thread.ActiveRunID != "":
	case th.Thread.Status == "completed" || th.Thread.Status == "idle":
		st.Status = Idle
	case th.Thread.Status == "failed" || th.Thread.Status == "error" || th.Thread.Status == "interrupted" || th.Thread.Status == "cancelled":
		st.Status = Failed
		st.Error = "the run was " + th.Thread.Status
		if b, err := json.Marshal(th.Error); err == nil && th.Error != nil {
			st.Error += ": " + string(b)
		}
	}
	for _, m := range th.Messages {
		if m.Role == "assistant" && m.RunID == th.Thread.LatestRunID {
			st.Reply = m.Text
		}
	}
	return st
}

// Messages implements Runtime.
func (t *T3) Messages(ctx context.Context, ref string, last int) ([]Message, error) {
	id, _ := splitRef(ref)
	th, err := t.show(ctx, id, last)
	if err != nil {
		return nil, err
	}
	var out []Message
	seen := map[string]int{}
	for i, m := range th.Messages {
		// The window can start inside a run, whose lines would then be counted
		// from the wrong one: leave that run to an earlier or a larger look.
		if len(th.Messages) == last && m.RunID == th.Messages[0].RunID && m.RunID != th.Thread.LatestRunID {
			continue
		}
		k := m.RunID + "/" + m.Role
		out = append(out, Message{ID: fmt.Sprintf("%s/%d", k, seen[k]), User: m.Role == "user", Text: th.Messages[i].Text})
		seen[k]++
	}
	return out, nil
}

// origin finds where the server listens, from the file it keeps while it runs.
func (t *T3) origin() (string, error) {
	home := t.Home
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		home = filepath.Join(h, ".t3")
	}
	b, err := os.ReadFile(filepath.Join(home, "userdata", "server-runtime.json"))
	if err != nil {
		return "", errors.New("T3 Code is not running")
	}
	var r struct {
		Origin string `json:"origin"`
	}
	if err := json.Unmarshal(b, &r); err != nil || r.Origin == "" {
		return "", errors.New("T3 Code does not say where it listens")
	}
	return r.Origin, nil
}

// Stop implements Runtime. The command line cannot stop a run, so this is the
// one call made over the protocol of T3's own apps.
func (t *T3) Stop(ctx context.Context, ref string) error {
	id, _ := splitRef(ref)
	th, err := t.show(ctx, id, 1)
	if err != nil || th.Thread.ActiveRunID == "" {
		return err
	}
	origin, err := t.origin()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	args := []string{"auth", "session", "issue"}
	if t.Home != "" {
		args = append(args, "--base-dir", t.Home)
	}
	token, err := run(ctx, "", "", t.Bin, append(args, "--token-only", "--ttl", "5m", "--label", "Midwatch", "--scope", "orchestration:read", "--scope", "orchestration:operate")...)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/api/auth/websocket-ticket", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var ticket struct {
		Ticket string `json:"ticket"`
	}
	if err := json.NewDecoder(res.Body).Decode(&ticket); err != nil || ticket.Ticket == "" {
		return fmt.Errorf("T3 Code gave no ticket (HTTP %d)", res.StatusCode)
	}
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(origin, "http")+"/ws?orchestrationProtocol="+t3Protocol+"&wsTicket="+url.QueryEscape(ticket.Ticket), nil)
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	ws.SetReadLimit(1 << 22)
	if err := wsjson.Write(ctx, ws, map[string]any{
		"_tag": "Request", "id": "1", "tag": "orchestration.dispatchCommand", "headers": []any{},
		"payload": map[string]any{
			"type": "run.interrupt", "commandId": fmt.Sprintf("midwatch-stop-%d", time.Now().UnixNano()),
			"threadId": id, "runId": th.Thread.ActiveRunID, "reason": "Stopped by Midwatch",
		},
	}); err != nil {
		return err
	}
	for {
		var m struct {
			Tag  string          `json:"_tag"`
			Exit json.RawMessage `json:"exit"`
		}
		if err := wsjson.Read(ctx, ws, &m); err != nil {
			return fmt.Errorf("T3 Code did not answer the stop: %w", err)
		}
		if m.Tag == "Exit" {
			if strings.Contains(string(m.Exit), `"Failure"`) {
				return fmt.Errorf("T3 Code refused to stop: %.300s", m.Exit)
			}
			return nil
		}
		if m.Tag == "Defect" {
			return errors.New("T3 Code does not know the stop command")
		}
	}
}

// Forget implements Runtime. The thread stays readable in T3; only its worktree
// goes, because T3 keeps one for every thread and a watch starts many a day.
func (t *T3) Forget(ctx context.Context, ref string) error {
	id, _ := splitRef(ref)
	th, err := t.show(ctx, id, 1)
	if err != nil || th.Thread.WorktreePath == "" {
		return err
	}
	return dropWorktree(ctx, th.Thread.WorktreePath, th.Thread.Branch)
}
