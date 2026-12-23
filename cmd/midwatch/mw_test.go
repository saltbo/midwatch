package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saltbo/midwatch/internal/api"
	"github.com/saltbo/midwatch/internal/engine"
	"github.com/saltbo/midwatch/internal/home"
	"github.com/saltbo/midwatch/internal/runtime"
	"github.com/saltbo/midwatch/internal/store"
	"github.com/saltbo/midwatch/internal/toolbox"
)

// A captain writes a command, publishes it, and a crew member runs it where it
// works, through the real program and the real socket.
func TestToolboxCommand(t *testing.T) {
	dir := home.Dir(t.TempDir())
	db, err := store.Open(dir.DB())
	if err != nil {
		t.Fatal(err)
	}
	e := &engine.Engine{Store: db, Home: dir, Runtimes: map[string]runtime.Runtime{"t3": &runtime.T3{}}}
	if err := e.Declare(); err != nil {
		t.Fatal(err)
	}
	f, err := e.NewFleet("F", "", "en", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { ended <- (&api.Server{Engine: e, Home: dir}).Listen(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-ended; err != nil {
			t.Error(err)
		}
		_ = db.Close()
	})
	for range 200 {
		if _, err := os.Stat(dir.Socket()); err == nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	session := func(token, kind string) {
		if err := store.Insert(db, &store.Session{FleetID: f.ID, Kind: kind, Token: token, Runtime: "t3", Model: "codex/x", Ref: "1", Status: store.SessionRunning, Started: store.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	session("captain", store.Office)
	session("crew", store.Crew)
	run := func(token string, args ...string) (string, error) {
		t.Setenv("MIDWATCH_TOKEN", token)
		var out bytes.Buffer
		err := mw(t.Context(), dir, args, strings.NewReader(""), &out)
		return strings.TrimSpace(out.String()), err
	}
	box := dir.Fleet(f.ID, "toolbox")
	if err := toolbox.Make(box); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"types.json": `{"own/count": {"fields": {"n": {"type": "int", "required": true}}}}`,
		"commands/count.ts": `import { command, sh, objects, context } from "midwatch";
export default command({
  summary: "Count the files here.", returns: "how many there are",
  args: { pattern: { type: "string", required: true, summary: "which" } },
  run({ pattern }) {
    const n = Number(sh("ls " + pattern + " | wc -l").stdout.trim());
    if (n === 0) throw new Error("there are none");
    objects.put("own/count", "last", { n });
    return context().kind + " " + objects.get("own/count", "last")!.data.n;
  },
});`,
	} {
		if err := os.WriteFile(filepath.Join(box, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := run("captain", "toolbox", "publish", "first"); err != nil {
		t.Fatal(out, err)
	}
	t.Chdir(box)
	if out, err := run("crew", "count", "*.ts"); err != nil || out != "crew 1" {
		t.Fatalf("count = %q, %v", out, err)
	}
	if _, err := run("crew", "count", "/dev/null/*"); err == nil {
		t.Error("a failed command succeeded")
	}
	if _, err := run("crew", "nothing"); err == nil || !strings.Contains(err.Error(), "there is no `mw nothing`") {
		t.Errorf("err = %v", err)
	}
	runs, err := store.Find[store.ToolRun](db, "ORDER BY id")
	if err != nil || len(runs) != 2 || runs[0].Error != "" || runs[1].Error == "" || runs[0].Version != 1 {
		t.Errorf("runs = %+v, %v", runs, err)
	}
}
