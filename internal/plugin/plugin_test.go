package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/saltbo/midwatch/internal/store"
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
	const manifest = `{"name":"x","hosts":["api.test"],"auth":{"api.test":"tok"},"types":{"thing":{"fields":{"n":{"type":"int"}}}}}`
	run := func(t *testing.T, body string, net fake) (string, error) {
		p := load(t, manifest, "export async function connect() {"+body+"}")
		p.http = net
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		c, err := p.Connect(ctx, "t")
		return c.Target, err
	}
	none := func(r *http.Request) (int, any) { t.Errorf("reached %s", r.URL); return 200, nil }

	t.Run("a script cannot see or set the credential", func(t *testing.T) {
		var auth string
		_, err := run(t, `const r = await fetch("https://api.test/a", {headers: {Authorization: "mine"}}); return {target: r.headers.get("x") ?? ""};`,
			func(r *http.Request) (int, any) { auth = r.Header.Get("Authorization"); return 200, "ok" })
		if err != nil || auth != "Bearer secret" {
			t.Fatalf("auth = %q, %v", auth, err)
		}
	})
	t.Run("credentials do not travel in the clear", func(t *testing.T) {
		if _, err := run(t, `await fetch("http://api.test/a"); return {};`, none); err == nil {
			t.Fatal("no error")
		}
	})
	t.Run("other hosts are out of reach", func(t *testing.T) {
		if _, err := run(t, `await fetch("https://evil.test/"); return {};`, none); err == nil {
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
		if _, err := run(t, `const xs: any[] = []; try { for (;;) xs.push(new Array(1000).fill("x")); } catch { return {}; }`, none); err == nil {
			t.Fatal("no error")
		}
	})
	t.Run("a thrown error keeps its message", func(t *testing.T) {
		if _, err := run(t, `throw new Error("it broke")`, none); err == nil || !strings.Contains(err.Error(), "it broke") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("a promise that never settles is an error", func(t *testing.T) {
		if _, err := run(t, `await new Promise(() => {}); return {};`, none); err == nil {
			t.Fatal("no error")
		}
	})
	t.Run("a poll knows what was reported, and names its types", func(t *testing.T) {
		p := load(t, manifest, `declare const host: any;
export function poll() { return {cursor: "c", puts: [{type: "thing", key: "1", patch: {n: JSON.parse(host.known(JSON.stringify(["thing", "1"]))).n + 1}}]}; }`)
		got, err := p.Poll(t.Context(), "t", "", "", func(typ, key string) (map[string]any, error) { return map[string]any{"n": len(typ + key)}, nil })
		if err != nil || len(got.Puts) != 1 || got.Puts[0].Type != "x/thing" || got.Puts[0].Patch["n"] != 9.0 {
			t.Fatalf("polled = %+v, %v", got, err)
		}
	})
	t.Run("a type that makes no sense is refused", func(t *testing.T) {
		_, err := Load(fstest.MapFS{"plugin.json": {Data: []byte(`{"name":"x","hosts":["h"],"types":{"a":{"fields":{"f":{"type":"strnig"}}}}}`)}}, secret)
		if err == nil || !strings.Contains(err.Error(), `x/a.f: there is no type "strnig"`) {
			t.Fatal(err)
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

// watched keeps what a plugin reports in a real store, as the core does.
type watched struct {
	t      *testing.T
	p      *Plugin
	db     *store.Store
	at     store.Scope
	cursor string
}

func (w *watched) poll() (mail []string) {
	w.t.Helper()
	got, err := w.p.Poll(w.t.Context(), "o/r", "main", w.cursor, func(typ, key string) (map[string]any, error) {
		return w.db.Known(w.at, typ, key)
	})
	if err != nil {
		w.t.Fatal(err)
	}
	for _, x := range got.Puts {
		if _, _, err := w.db.Commit(w.at, store.Actor{Name: "github"}, x); err != nil {
			w.t.Fatal(err)
		}
		if x.Mail != "" {
			mail = append(mail, x.Mail)
		}
	}
	w.cursor = got.Cursor
	return mail
}

func TestGitHub(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	p := github(t, secret)
	for name, typ := range p.Types {
		if err := db.Declare("github/"+name, typ); err != nil {
			t.Fatal(err)
		}
	}
	f := store.Fleet{Name: "F"}
	if err := store.Insert(db, &f); err != nil {
		t.Fatal(err)
	}
	type obj = map[string]any
	user := func(n string) obj { return obj{"login": n} }
	now := time.Now().UTC().Format(time.RFC3339)
	issue := obj{"number": 1, "title": "Crash", "body": "It crashes", "state": "open", "comments": 0, "labels": []any{obj{"name": "bug"}}, "user": user("ann"), "created_at": now}
	pull := obj{"number": 2, "title": "Fix", "body": "ours <!-- midwatch -->", "state": "open", "comments": 0, "labels": []any{}, "user": user("me"), "pull_request": obj{}, "created_at": now}
	old := obj{"number": 3, "title": "Old", "body": "", "state": "closed", "comments": 1, "labels": []any{}, "user": user("bob"), "created_at": now}
	comments, run, reviews, items := []any{}, obj{"id": 8, "conclusion": "success"}, []any{}, []any{issue, pull}
	p.http = fake(func(r *http.Request) (int, any) {
		if r.URL.Query().Get("page") > "1" {
			return 200, []any{}
		}
		switch path := r.URL.Path; {
		case strings.HasSuffix(path, "/issues"):
			return 200, items
		case strings.HasSuffix(path, "/issues/1/comments"):
			return 200, comments
		case strings.HasSuffix(path, "/issues/3/comments"):
			return 200, []any{obj{"id": 5, "body": "Still happens", "user": user("bob"), "created_at": time.Now().UTC().Add(time.Minute).Format(time.RFC3339)}}
		case strings.HasSuffix(path, "/pulls/2"):
			return 200, obj{"state": "open", "merged": false, "body": pull["body"], "head": obj{"sha": "abc", "label": "o:fix"}, "base": obj{"ref": "main"}}
		case strings.HasSuffix(path, "/pulls/2/reviews"):
			return 200, reviews
		case strings.HasSuffix(path, "/actions/runs"):
			run["workflow_id"], run["name"], run["head_sha"], run["display_title"], run["event"] = 1, "CI", "abc", "Fix", "push"
			return 200, obj{"workflow_runs": []any{run, obj{"id": 7, "workflow_id": 1, "conclusion": "failure"}}}
		case strings.HasSuffix(path, "/releases"):
			return 200, []any{obj{"tag_name": "v1", "name": "One", "body": "notes", "published_at": now}}
		}
		return 404, obj{"message": "Not Found"}
	})
	w := &watched{t: t, p: p, db: db, at: store.Scope{Fleet: f.ID, Project: 1}}
	expect := func(what string, want ...string) {
		t.Helper()
		if got := w.poll(); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("%s: mail = %q, want %q", what, got, want)
		}
	}
	expect("first look", "Open issue #1 Crash")
	expect("nothing new")
	if o, _ := db.Object(w.at, "github/issue", "1"); o.Rev != 1 {
		t.Errorf("looking again made revision %d", o.Rev)
	}
	comments, issue["comments"] = append(comments, obj{"id": 7, "body": "On it. <!-- midwatch -->", "user": user("me")}), 1
	expect("our own comment")
	comments, issue["comments"] = append(comments, obj{"id": 9, "body": "Thanks", "user": user("ann")}), 2
	expect("a comment", "ann commented on #1 Crash")
	issue["body"] = "It crashes on start"
	expect("an edit", "Edited: #1 Crash")
	issue["state"] = "closed"
	expect("closed")
	issue["state"] = "open"
	expect("reopened", "Reopened: #1 Crash")
	items = append(items, old)
	expect("a comment on what was closed long ago", "bob commented on #3 Old")
	reviews = append(reviews, obj{"id": 4, "state": "CHANGES_REQUESTED", "user": user("eve"), "body": "no"})
	expect("a review", "eve reviewed #2 Fix: changes requested")
	run = obj{"id": 9, "conclusion": "failure"}
	expect("a broken trunk", "CI fails on main: Fix")
	expect("the same run")
	run = obj{"id": 10, "conclusion": "success"}
	expect("a trunk that is well again")
	if o, _ := db.Object(w.at, "github/workflow", "1"); o.Text("state") != "passing" {
		t.Errorf("workflow = %+v", o)
	}
}

func TestGitHubReleases(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	p := github(t, secret)
	for name, typ := range p.Types {
		if err := db.Declare("github/"+name, typ); err != nil {
			t.Fatal(err)
		}
	}
	f := store.Fleet{Name: "F"}
	if err := store.Insert(db, &f); err != nil {
		t.Fatal(err)
	}
	type obj = map[string]any
	ago := func(d time.Duration) string { return time.Now().UTC().Add(-d).Format(time.RFC3339) }
	release := func(tag, name, body string, published any) obj {
		return obj{"tag_name": tag, "name": name, "body": body, "published_at": published, "draft": published == nil, "html_url": "https://github.com/o/r/releases/tag/" + tag}
	}
	const month = 30 * 24 * time.Hour
	releases := []any{release("v1", "v1", "first", ago(month)), release("v0", "", "", ago(2*month))}
	p.http = fake(func(r *http.Request) (int, any) {
		switch path := r.URL.Path; {
		case strings.HasSuffix(path, "/issues"):
			return 200, []any{}
		case strings.HasSuffix(path, "/actions/runs"):
			return 200, obj{"workflow_runs": []any{}}
		case strings.HasSuffix(path, "/releases"):
			return 200, releases
		}
		return 404, obj{"message": "Not Found"}
	})
	w := &watched{t: t, p: p, db: db, at: store.Scope{Fleet: f.ID, Project: 1}}
	expect := func(what string, want ...string) {
		t.Helper()
		if got := w.poll(); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("%s: mail = %q, want %q", what, got, want)
		}
	}
	publish := func(r obj) { releases = append([]any{r}, releases...) }

	expect("first look at a repository with releases")
	expect("nothing new")

	publish(release("v2", "Autumn", "What is new", ago(0)))
	expect("a release", "Released: v2 Autumn")
	expect("the same release")
	releases[0].(obj)["body"] = "What is new, and more"
	expect("edited notes")

	publish(release("v3", "v3", "soon", nil))
	expect("a draft")
	releases[0] = release("v3", "v3", "soon", ago(0))
	expect("the draft published", "Released: v3")
	releases[0].(obj)["draft"] = true
	expect("taken back to a draft")
	releases[0].(obj)["draft"], releases[0].(obj)["published_at"] = false, ago(0)
	expect("published again")

	publish(release("v4", "", "made by the fleet\n<!-- midwatch -->", ago(0)))
	expect("the fleet's own release")
	releases[0].(obj)["body"] = "the mark is gone"
	expect("the fleet's own release, edited")

	publish(release("v5", "", "", ago(0)))
	releases[0].(obj)["body"] = nil
	expect("a release without name or notes", "Released: v5")

	// What a longer list, or a deleted release, brings into view was there all
	// along.
	releases = append(releases, release("v0.0", "", "", ago(3*month)))
	expect("an old release not seen before")

	ms, err := store.Find[store.Mail](db, "ORDER BY id")
	if err != nil || len(ms) != 3 {
		t.Fatalf("mail = %+v, %v", ms, err)
	}
	o, err := db.Known(w.at, "github/release", "v2")
	if err != nil || o["tag"] != "v2" || o["notes"] != "What is new, and more" || o["url"] != "https://github.com/o/r/releases/tag/v2" {
		t.Errorf("release = %v, %v", o, err)
	}
}

// Before releases were news, the core kept them without mail. Updating must not
// turn them, or any other old one, into mail.
func TestGitHubReleasesAfterUpdate(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	p := github(t, secret)
	for name, typ := range p.Types {
		if err := db.Declare("github/"+name, typ); err != nil {
			t.Fatal(err)
		}
	}
	f := store.Fleet{Name: "F"}
	if err := store.Insert(db, &f); err != nil {
		t.Fatal(err)
	}
	at := store.Scope{Fleet: f.ID, Project: 1}
	if _, _, err := db.Commit(at, store.Actor{Name: "github"}, store.Put{Type: "github/release", Key: "v2", Patch: map[string]any{"tag": "v2"}}); err != nil {
		t.Fatal(err)
	}
	old := time.Now().UTC().Add(-30 * 24 * time.Hour).Format(time.RFC3339)
	p.http = fake(func(r *http.Request) (int, any) {
		switch path := r.URL.Path; {
		case strings.HasSuffix(path, "/actions/runs"):
			return 200, map[string]any{"workflow_runs": []any{}}
		case strings.HasSuffix(path, "/releases"):
			return 200, []any{
				map[string]any{"tag_name": "v2", "body": "kept before", "published_at": old},
				map[string]any{"tag_name": "v1", "body": "never kept", "published_at": old},
			}
		}
		return 200, []any{}
	})
	w := &watched{t: t, p: p, db: db, at: at, cursor: time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)}
	if got := w.poll(); len(got) != 0 {
		t.Errorf("mail = %q, want none", got)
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
	got, err := p.Poll(t.Context(), repo, "main", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range got.Puts {
		fmt.Printf("%-16s %-8s %-10s %s\n", x.Type, x.Key, x.Event, x.Mail)
	}
	c, err := p.Connect(t.Context(), "https://github.com/"+repo)
	fmt.Printf("%+v\n", c)
	if err != nil {
		t.Fatal(err)
	}
}
