package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/saltbo/midwatch/plugins"
)

type fake func(r *http.Request) (int, any)

func (f fake) RoundTrip(r *http.Request) (*http.Response, error) {
	code, body := f(r)
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(b))), Request: r}, nil
}

func secret(context.Context, string) (string, error) { return "Bearer secret", nil }

func load(t *testing.T, manifest, src string) *Plugin {
	t.Helper()
	p, err := Load(fstest.MapFS{"plugin.json": {Data: []byte(manifest)}, "main.ts": {Data: []byte(src)}}, secret)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSandbox(t *testing.T) {
	const manifest = `{"name":"x","hosts":["api.test"],"auth":{"api.test":"tok"},"actions":["go"]}`
	run := func(t *testing.T, body string, net fake) (string, error) {
		p := load(t, manifest, "export async function action(a: {name: string; args: any}) {"+body+"}")
		p.http = net
		var out string
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		return out, errors.Join(p.Do(ctx, "go", map[string]any{"n": 1}, &out), nil)
	}
	none := func(r *http.Request) (int, any) { t.Errorf("reached %s", r.URL); return 200, nil }

	t.Run("a script cannot see or set the credential", func(t *testing.T) {
		var auth string
		_, err := run(t, `const r = await fetch("https://api.test/a", {headers: {Authorization: "mine"}}); return r.headers.get("x") ?? "";`,
			func(r *http.Request) (int, any) { auth = r.Header.Get("Authorization"); return 200, "ok" })
		if err != nil || auth != "Bearer secret" {
			t.Fatalf("auth = %q, %v", auth, err)
		}
	})
	t.Run("credentials do not travel in the clear", func(t *testing.T) {
		if _, err := run(t, `await fetch("http://api.test/a"); return "";`, none); err == nil {
			t.Fatal("no error")
		}
	})
	t.Run("other hosts are out of reach", func(t *testing.T) {
		if _, err := run(t, `await fetch("https://evil.test/"); return "";`, none); err == nil {
			t.Fatal("no error")
		}
	})
	t.Run("an endless loop is stopped", func(t *testing.T) {
		start := time.Now()
		if _, err := run(t, `for (;;) {}`, none); err == nil || time.Since(start) > 5*time.Second {
			t.Fatalf("err = %v after %v", err, time.Since(start))
		}
	})
	t.Run("memory is bounded", func(t *testing.T) {
		if _, err := run(t, `const xs: any[] = []; try { for (;;) xs.push(new Array(1000).fill("x")); } catch { return "caught"; }`, none); err == nil {
			t.Fatal("no error")
		}
	})
	t.Run("a thrown error keeps its message", func(t *testing.T) {
		if _, err := run(t, `throw new Error("it broke")`, none); err == nil || !strings.Contains(err.Error(), "it broke") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("a promise that never settles is an error", func(t *testing.T) {
		if _, err := run(t, `await new Promise(() => {}); return "";`, none); err == nil {
			t.Fatal("no error")
		}
	})
	t.Run("an action not in the manifest is refused", func(t *testing.T) {
		if err := load(t, manifest, "export function action() {}").Do(t.Context(), "other", nil, nil); err == nil {
			t.Fatal("no error")
		}
	})
}

func github(t *testing.T, creds Credentials) *Plugin {
	t.Helper()
	dir, err := fs.Sub(plugins.FS, "github")
	if err != nil {
		t.Fatal(err)
	}
	p, err := Load(dir, creds)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestGitHubPoll(t *testing.T) {
	p := github(t, secret)
	comments := []any{map[string]any{"id": 7, "body": "still broken", "user": map[string]any{"login": "ann"}, "updated_at": "1"}}
	p.http = fake(func(r *http.Request) (int, any) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/issues"):
			return 200, []any{
				map[string]any{"number": 1, "title": "Crash", "body": "It crashes", "comments": len(comments), "user": map[string]any{"login": "ann"}, "author_association": "NONE"},
				map[string]any{"number": 2, "title": "Fix", "body": "ours <!-- midwatch -->", "comments": 0, "pull_request": map[string]any{}},
			}
		case strings.HasSuffix(r.URL.Path, "/issues/1/comments"):
			return 200, comments
		case strings.HasSuffix(r.URL.Path, "/actions/runs"):
			run := func(id, wf int, concl string) any {
				return map[string]any{"id": id, "workflow_id": wf, "conclusion": concl, "name": "CI", "head_sha": "abc"}
			}
			// Workflow 1 failed and then passed; workflow 2 is broken now.
			return 200, map[string]any{"workflow_runs": []any{run(9, 1, "success"), run(8, 2, "failure"), run(7, 1, "failure")}}
		}
		return 404, map[string]any{"message": "Not Found"}
	})
	first, err := p.Poll(t.Context(), "o/r", "main", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Events) != 2 || first.Events[0].Key != "issue/1" || first.Events[1].Key != "workflow/2" || first.Cursor == "" {
		t.Fatalf("polled = %+v", first)
	}
	if !strings.Contains(first.Events[0].Body, "still broken") {
		t.Errorf("body = %q", first.Events[0].Body)
	}

	comments = append(comments, map[string]any{"id": 8, "body": "On it. <!-- midwatch -->", "updated_at": "2"})
	second, err := p.Poll(t.Context(), "o/r", "main", first.Cursor)
	if err != nil {
		t.Fatal(err)
	}
	if second.Events[0].Fingerprint != first.Events[0].Fingerprint {
		t.Error("Midwatch's own comment made the issue new again")
	}
	comments = append(comments, map[string]any{"id": 9, "body": "thanks", "updated_at": "3"})
	third, err := p.Poll(t.Context(), "o/r", "main", first.Cursor)
	if err != nil {
		t.Fatal(err)
	}
	if third.Events[0].Fingerprint == first.Events[0].Fingerprint {
		t.Error("someone's comment did not make the issue new")
	}
}

func TestGitHubPull(t *testing.T) {
	for _, tc := range []struct {
		runs      []any
		want      string
		mergeable any
	}{
		{nil, "passed", true},
		{nil, "pending", nil}, // GitHub has not worked out whether it conflicts
		{[]any{map[string]any{"status": "completed", "conclusion": "success"}, map[string]any{"status": "in_progress"}}, "pending", true},
		{[]any{map[string]any{"status": "completed", "conclusion": "timed_out"}, map[string]any{"status": "in_progress"}}, "failed", nil},
	} {
		p := github(t, secret)
		p.http = fake(func(r *http.Request) (int, any) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/check-runs"):
				if tc.runs == nil {
					return 200, map[string]any{"check_runs": []any{}}
				}
				return 200, map[string]any{"check_runs": tc.runs}
			case strings.HasSuffix(r.URL.Path, "/status"):
				return 200, map[string]any{"statuses": []any{}}
			case strings.HasSuffix(r.URL.Path, "/reviews"):
				return 200, []any{
					map[string]any{"id": 1, "state": "CHANGES_REQUESTED", "user": map[string]any{"login": "bob"}, "body": "no"},
					map[string]any{"id": 2, "state": "APPROVED", "user": map[string]any{"login": "bob"}},
				}
			}
			return 200, map[string]any{"state": "open", "head": map[string]any{"sha": "abc"}, "mergeable": tc.mergeable}
		})
		var out struct {
			State      string
			Conflict   bool
			Checks     struct{ State string }
			Objections []any
		}
		if err := p.Do(t.Context(), "pull", map[string]any{"repo": "o/r", "number": 3}, &out); err != nil {
			t.Fatal(err)
		}
		if out.Checks.State != tc.want || out.Conflict || len(out.Objections) != 0 {
			t.Errorf("pull = %+v, want checks %s", out, tc.want)
		}
	}
}

// TestLiveGitHub reads a public repository: MIDWATCH_LIVE=github go test ./internal/plugin -run Live
func TestLiveGitHub(t *testing.T) {
	if !strings.Contains(os.Getenv("MIDWATCH_LIVE"), "github") {
		t.Skip("set MIDWATCH_LIVE=github")
	}
	p := github(t, func(ctx context.Context, _ string) (string, error) {
		out, err := exec.CommandContext(ctx, "gh", "auth", "token").Output()
		return "Bearer " + strings.TrimSpace(string(out)), err
	})
	repo := os.Getenv("MIDWATCH_LIVE_REPO")
	got, err := p.Poll(t.Context(), repo, "main", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range got.Events {
		fmt.Printf("%-14s %-6s %s\n", e.Key, e.Kind, e.Title)
	}
	var r map[string]any
	if err := p.Do(t.Context(), "repo", map[string]any{"repo": repo}, &r); err != nil {
		t.Fatal(err)
	}
	fmt.Println(r)
}
