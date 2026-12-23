package engine

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/saltbo/midwatch/internal/plugin"
	"github.com/saltbo/midwatch/internal/runtime"
	"github.com/saltbo/midwatch/internal/store"
	"github.com/saltbo/midwatch/plugins"
)

// TestLiveSecretary plays things that really happened to a project to the
// secretary, and counts what each model would have slept through. It uses a
// little quota:
//
//	MIDWATCH_SECRETARY="claude/claude-haiku-5-5 codex/gpt-6-luna@low" go test ./internal/engine -run LiveSecretary -v
func TestLiveSecretary(t *testing.T) {
	names := strings.Fields(os.Getenv("MIDWATCH_SECRETARY"))
	if len(names) == 0 {
		t.Skip("set MIDWATCH_SECRETARY to the models to try")
	}
	var cases []struct {
		Kind, Title, Subject, Body, Author string
		Wake                               bool
	}
	b, err := os.ReadFile("testdata/secretary.json")
	if err == nil {
		err = json.Unmarshal(b, &cases)
	}
	if err != nil {
		t.Fatal(err)
	}
	files, err := fs.Sub(plugins.FS, "github")
	if err != nil {
		t.Fatal(err)
	}
	gh, err := plugin.Load(files, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.Plugins["github"], w.Ask = gh, runtime.Ask
			if err := w.Declare(); err != nil {
				t.Fatal(err)
			}
			w.set("secretary", name)
			want := map[int64]int{}
			var ms []store.Mail
			for i, c := range cases {
				put := store.Put{Type: "github/" + c.Kind, Key: fmt.Sprintf("o/r#%d", i+100), Mail: c.Subject}
				switch c.Kind {
				case "workflow":
					put.Patch, put.Event = map[string]any{"name": c.Title, "state": "failing"}, "failed"
				case "comment":
					put.Type, put.Event = "github/issue", "commented"
					put.Patch = map[string]any{"number": i, "title": c.Title, "state": "open"}
					put.Payload = map[string]any{"author": c.Author, "body": c.Body}
				default:
					put.Patch = map[string]any{"number": i, "title": c.Title, "state": "open", "author": c.Author, "body": c.Body}
				}
				if _, _, err := w.Store.Commit(store.Scope{Fleet: w.fleet.ID, Project: w.project.ID}, store.Actor{Name: "github"}, put); err != nil {
					t.Fatal(err)
				}
				m, err := store.One[store.Mail](w.Store, "ORDER BY id DESC")
				if err != nil {
					t.Fatal(err)
				}
				want[m.ID] = i
				ms = append(ms, m)
			}
			var mu sync.Mutex
			var wg sync.WaitGroup
			missed, early := 0, 0
			for len(ms) > 0 {
				n := min(5, len(ms))
				part := ms[:n]
				ms = ms[n:]
				wg.Go(func() {
					got, err := w.judge(t.Context(), w.fleet.ID, part)
					mu.Lock()
					defer mu.Unlock()
					if err != nil {
						t.Error(err)
						return
					}
					for _, m := range part {
						c, v := cases[want[m.ID]], got[m.ID]
						switch {
						case c.Wake && !v.Wake:
							missed++
							t.Logf("MISSED %s (%s)", c.Subject, v.Why)
						case !c.Wake && v.Wake:
							early++
							t.Logf("woken for %s (%s)", c.Subject, v.Why)
						}
					}
				})
			}
			wg.Wait()
			t.Logf("%s: missed %d, woken for nothing %d, of %d", name, missed, early, len(cases))
		})
	}
}
