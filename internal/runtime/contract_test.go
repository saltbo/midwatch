package runtime

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saltbo/midwatch/internal/store"
)

func repo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-qb", "main"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "first"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	return dir
}

func settle(t *testing.T, r Runtime, ref string) State {
	t.Helper()
	for end := time.Now().Add(100 * time.Second); time.Now().Before(end); time.Sleep(300 * time.Millisecond) {
		st, err := r.State(t.Context(), ref)
		if err != nil {
			t.Fatal(err)
		}
		if st.Status != Running {
			return st
		}
	}
	t.Fatal("the turn did not end")
	return State{}
}

// contract is what the engine relies on, whatever runs the agents.
func contract(t *testing.T, r Runtime, m store.Model) {
	ctx := t.Context()
	if err := r.Check(ctx); err != nil {
		t.Fatal(err)
	}
	dir := repo(t)
	ref, err := r.Start(ctx, Spec{Dir: dir, Base: "main", Title: "contract", Model: m,
		Prompt: "Create the file ok.txt containing ok. Then end your reply with exactly:\n```json\n{\"word\":\"heron\"}\n```"})
	if err != nil {
		t.Fatal(err)
	}
	st := settle(t, r, ref)
	if st.Status != Idle {
		t.Fatalf("state = %+v", st)
	}
	var a struct{ Word string }
	if err := Answer(st.Reply, &a); err != nil || a.Word != "heron" {
		t.Fatalf("answer = %+v, %v in %q", a, err, st.Reply)
	}
	if st.Workdir == "" || st.Workdir == dir || st.Branch == "" {
		t.Fatalf("no worktree of its own: %+v", st)
	}
	if _, err := os.Stat(filepath.Join(st.Workdir, "ok.txt")); err != nil {
		t.Fatal(err)
	}

	first := ref
	ref, err = r.Send(ctx, ref, "Which word was in the JSON you just wrote? Reply with that word only.")
	if err != nil {
		t.Fatal(err)
	}
	if ref == first {
		t.Fatal("the second turn has the first one's ref")
	}
	if st = settle(t, r, ref); !strings.Contains(strings.ToLower(st.Reply), "heron") {
		t.Fatalf("the session forgot: %+v", st)
	}
	ms, err := r.Messages(ctx, ref, 10)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, m := range ms {
		ids[m.ID] = true
	}
	if len(ms) < 4 || len(ids) != len(ms) || !ms[0].User {
		t.Fatalf("messages = %+v", ms)
	}

	ref, err = r.Send(ctx, ref, "Run the shell command `sleep 60` in the foreground, then say done.")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(6 * time.Second)
	if err := r.Stop(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if st = settle(t, r, ref); st.Status != Failed {
		t.Fatalf("after a stop: %+v", st)
	}
	if err := r.Forget(context.Background(), ref); err != nil {
		t.Fatal(err)
	}
}

// The live contracts need the programs signed in, and use a little quota:
//
//	MIDWATCH_LIVE=claude,t3 go test ./internal/runtime -run Live
func live(t *testing.T, name string) {
	if !strings.Contains(os.Getenv("MIDWATCH_LIVE"), name) {
		t.Skip("set MIDWATCH_LIVE=" + name)
	}
	t.Parallel()
}

func TestLiveClaude(t *testing.T) {
	live(t, "claude")
	contract(t, &Claude{Bin: "claude", Dir: t.TempDir()}, store.Model{Provider: "claude", Model: "claude-haiku-5-5"})
}

func TestLiveT3(t *testing.T) {
	live(t, "t3")
	contract(t, &T3{Bin: "t3", Home: os.Getenv("MIDWATCH_LIVE_T3_HOME")}, store.Model{Provider: "claude", Model: "claude-haiku-5-5"})
}

// TestClaude holds the direct runtime to the contract with a stand-in for the
// program, so it runs anywhere.
func TestClaude(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "claude")
	script := `#!/bin/sh
[ "$1" = auth ] && { echo '{"loggedIn": true}'; exit; }
in=$(cat)
case $in in
  Create*) echo ok >ok.txt; printf '%s' '{"result":"Done. {\"word\":\"heron\"}"}' ;;
  Which*) case "$*" in *--resume*) echo '{"result":"heron"}' ;; esac ;;
  *) sleep 60 ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	contract(t, &Claude{Bin: bin, Dir: t.TempDir()}, store.Model{Provider: "claude"})
}

func TestAnswer(t *testing.T) {
	for in, want := range map[string]string{
		"text {not json} then\n```json\n{\"word\":\"a\"}\n```\nbye": "a",
		"no fence {\"word\":\"b\"}":                                 "b",
		"{\"word\":\"c\"}":                                          "c",
		"```json\n{\"word\":\"code: ```x``` end\"}\n```":            "code: ```x``` end",
	} {
		var a struct{ Word string }
		if err := Answer(in, &a); err != nil || a.Word != want {
			t.Errorf("Answer(%q) = %q, %v", in, a.Word, err)
		}
	}
	if err := Answer("nothing here", &struct{}{}); err == nil {
		t.Error("no error for a reply without JSON")
	}
}

func TestT3State(t *testing.T) {
	th := t3Thread{}
	th.Thread.LatestRunID, th.Thread.Status = "run:thread:x:ordinal:1", "completed"
	if st := t3State(th, 2); st.Status != Running {
		t.Errorf("an earlier run's end was taken for the new one's: %+v", st)
	}
	if st := t3State(th, 1); st.Status != Idle {
		t.Errorf("state = %+v", st)
	}
	th.Thread.Pending = 1
	if st := t3State(th, 1); st.Status != NeedsInput {
		t.Errorf("state = %+v", st)
	}
}
