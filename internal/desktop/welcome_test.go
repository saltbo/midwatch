package desktop

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/saltbo/midwatch/internal/api"
	"github.com/saltbo/midwatch/internal/store"
)

func newUser(rt string, checks ...api.Check) *api.State {
	return &api.State{Version: "dev", Runtime: rt, Runtimes: []string{"t3", "claude"}, Checks: checks}
}

const runsWith = "用什么来跑智能体"

// choose picks a runtime in the control of the page that shows.
func choose(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	click(t, tt, runsWith)
	click(t, tt, name)
}

// area is the field called name, as a screen reader finds it: its label is
// written over it too.
func fieldOf(t *testing.T, tt *ui.Tester, name string) ui.AccessInfo {
	t.Helper()
	for _, x := range tt.AccessAll() {
		if x.Name == name && x.Focusable {
			return x
		}
	}
	t.Fatalf("there is no %q: %q", name, tt.Texts())
	return ui.AccessInfo{}
}

func value(t *testing.T, tt *ui.Tester, name string) string {
	t.Helper()
	return fieldOf(t, tt, name).Value
}

func disabled(t *testing.T, tt *ui.Tester, name string) bool {
	t.Helper()
	x, ok := tt.AccessNamed(name)
	if !ok {
		t.Fatalf("there is no %q: %q", name, tt.Texts())
	}
	return x.Disabled
}

// write puts text in the place of what the field has.
func write(t *testing.T, tt *ui.Tester, name, text string) {
	t.Helper()
	tt.ClickAt(fieldOf(t, tt, name).Bounds.Center())
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type(text)
	tt.Frame()
}

func toBottom(tt *ui.Tester) {
	tt.Scroll(ui.Point{X: 560, Y: 400}, 0, 2000)
	tt.Advance(time.Second)
}

// Without T3 Code a new user changes to Claude Code where they are, and back.
func TestWelcomeRuntime(t *testing.T) {
	noT3 := api.Check{Name: "t3", Lack: "installed", Error: "t3 is not installed"}
	a, c, tt := open(t, newUser("t3", api.Check{Name: "github"}, noT3))
	if got := value(t, tt, runsWith); got != "T3 Code" {
		t.Errorf("by default it runs with %q", got)
	}
	shoot(t, tt, "welcome-no-t3")
	a.Lang.Set("en")
	tt.Advance(time.Second)
	if got := value(t, tt, "Runs agents with"); got != "T3 Code" || !tt.HasText("With Claude Code alone") {
		t.Errorf("in English it shows %q: %q", got, tt.Texts())
	}
	shoot(t, tt, "welcome-no-t3-english")
	a.Lang.Set("zh")
	tt.Advance(time.Second)
	write(t, tt, "GitHub 仓库", "o/app")
	toBottom(tt)
	if !disabled(t, tt, "开始值守") {
		t.Error("it goes on watch without a runtime")
	}
	tt.Scroll(ui.Point{X: 560, Y: 400}, 0, -2000)
	tt.Advance(time.Second)

	answer := []api.Check{{Name: "github"}, {Name: "claude", Lack: "signed-in", Error: "x"}}
	c.reply = func(op string, into any) error {
		if got, ok := into.(*[]api.Check); ok {
			*got = answer
		}
		return nil
	}
	pick := func(label, name string) {
		t.Helper()
		choose(t, tt, label)
		if got := c.next(t); got.op != "runtime.set" || got.args["name"] != name {
			t.Errorf("asked %+v", got)
		}
		a.flush()
		if got := value(t, tt, runsWith); got != label {
			t.Errorf("it shows %q, not %q", got, label)
		}
	}
	pick("Claude Code", "claude")
	if !tt.HasText("还没有登录 Claude Code") || tt.HasText("没有安装 T3 Code") {
		t.Errorf("what is missing is not said: %q", tt.Texts())
	}
	shoot(t, tt, "welcome-claude-signed-out")

	answer = []api.Check{{Name: "github"}, noT3}
	pick("T3 Code", "t3")
	if !tt.HasText("没有安装 T3 Code") {
		t.Errorf("what is missing is not said: %q", tt.Texts())
	}

	answer = []api.Check{{Name: "github"}, {Name: "claude"}}
	pick("Claude Code", "claude")
	// The same check, mended, no longer complains.
	a.Receive(newUser("claude", api.Check{Name: "github"}, api.Check{Name: "claude", Lack: "signed-in", Error: "x"}))
	tt.Advance(time.Second)
	a.Receive(newUser("claude", answer...))
	tt.Advance(time.Second)
	if tt.HasText("还没有登录") {
		t.Errorf("what was mended is still said: %q", tt.Texts())
	}
	toBottom(tt)
	if disabled(t, tt, "开始值守") {
		t.Errorf("it cannot go on watch: %q", tt.Texts())
	}

	// A core that refuses leaves the choice that holds.
	tt.Scroll(ui.Point{X: 560, Y: 400}, 0, -2000)
	tt.Advance(time.Second)
	c.reply = func(string, any) error { return errors.New("no core") }
	choose(t, tt, "T3 Code")
	c.next(t)
	a.flush()
	if got := value(t, tt, runsWith); got != "Claude Code" || !tt.HasText("no core") {
		t.Errorf("after a refusal it shows %q: %q", got, tt.Texts())
	}
	select {
	case got := <-c.calls:
		t.Errorf("asked again: %+v", got)
	case <-time.After(50 * time.Millisecond):
	}

	// What the core says holds, and the settings show the same.
	st := scene()
	st.Runtime, st.Checks = "claude", answer
	a.Receive(st)
	a.Open("settings")
	tt.Advance(time.Second)
	if got := value(t, tt, runsWith); got != "Claude Code" {
		t.Errorf("the settings show %q", got)
	}
}

func TestWelcomeLegacyDBNotice(t *testing.T) {
	a, _, tt := open(t, &api.State{Version: "dev", Runtime: "t3", Checks: []api.Check{{Name: "github"}, {Name: "t3"}}, LegacyDB: "/tmp/custom-midwatch/midwatch.db"})
	if !tt.HasText("旧数据没有删除") || !tt.HasText("/tmp/custom-midwatch/midwatch.db") {
		t.Fatalf("legacy data notice is missing: %q", tt.Texts())
	}
	shoot(t, tt, "welcome-legacy-zh")
	a.Lang.Set("en")
	tt.Advance(time.Second)
	if !tt.HasText("Nothing was deleted") || !tt.HasText("/tmp/custom-midwatch/midwatch.db") {
		t.Fatalf("English legacy data notice is missing: %q", tt.Texts())
	}
	shoot(t, tt, "welcome-legacy-en")
	a.Receive(&api.State{Version: "dev", Runtime: "t3", Checks: []api.Check{{Name: "github"}, {Name: "t3"}}, LegacyDB: "/tmp/custom-midwatch/midwatch.db", Fleets: []api.Fleet{{Fleet: store.Fleet{ID: 1}}}})
	tt.Advance(time.Second)
	if tt.HasText("Nothing was deleted") {
		t.Fatal("legacy notice remains after creating a fleet")
	}
}

// A first repository that cannot be connected is not typed again.
func TestWelcomeProjectRefused(t *testing.T) {
	a, c, tt := open(t, newUser("t3", api.Check{Name: "github"}, api.Check{Name: "t3"}))
	write(t, tt, "GitHub 仓库", "o/apq")
	write(t, tt, "目标", "稳定")
	toBottom(tt)
	refuse := true
	c.reply = func(op string, into any) error {
		if f, ok := into.(*store.Fleet); ok {
			f.ID = 1
		}
		if op == "project.new" && refuse {
			return errors.New("there is no o/apq")
		}
		return nil
	}
	click(t, tt, "开始值守")
	c.next(t)
	a.flush()
	c.next(t)
	a.flush()
	a.Receive(scene()) // the fleet, which the core made
	tt.Advance(time.Second)
	shoot(t, tt, "add-project-again")
	if repo, goal := value(t, tt, "GitHub 仓库"), value(t, tt, "目标"); repo != "o/apq" || goal != "稳定" {
		t.Fatalf("the dialog has %q and %q", repo, goal)
	}

	refuse = false
	write(t, tt, "GitHub 仓库", "o/app")
	click(t, tt, "添加")
	got := c.next(t)
	if to, _ := json.Marshal(got.args["connect"]); got.op != "project.new" || got.args["fleet"] != 1.0 || got.args["goal"] != "稳定" || string(to) != `[{"plugin":"github","target":"o/app"}]` {
		t.Errorf("asked %+v", got)
	}
	a.flush()
	a.adding.Set(1)
	tt.Advance(time.Second)
	if repo, goal := value(t, tt, "GitHub 仓库"), value(t, tt, "目标"); repo != "" || goal != "" {
		t.Errorf("opened again, the dialog has %q and %q", repo, goal)
	}
}
