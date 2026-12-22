// Package desktop is what the desktop app shows. It knows the core only by its
// API, and the system only by the functions the app gives it.
package desktop

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/saltbo/midwatch/internal/api"
	"github.com/saltbo/midwatch/internal/store"
)

// Core is how the app asks the core.
type Core interface {
	Call(ctx context.Context, op string, args, into any) error
}

// App is the state of the window.
type App struct {
	Core Core
	// Post runs a function on the main thread.
	Post func(func())
	// Notify shows a system notification that opens a page.
	Notify func(title, body, page string)
	// Repair starts the core, or starts it again.
	Repair func(ctx context.Context) error
	// SaveLanguage remembers the language chosen.
	SaveLanguage func(lang string)
	// OpenAtLogin reads and changes whether the app opens at login.
	OpenAtLogin    func() bool
	SetOpenAtLogin func(on bool) error
	// Focused says whether the user is looking.
	Focused func() bool
	Version string
	// Changed runs after each new state.
	Changed func()

	State   *ui.Signal[*api.State] // nil until the core answered
	Trouble *ui.Signal[string]     // why the core cannot be reached
	Page    *ui.Signal[string]
	Lang    *ui.Signal[string]

	task     *ui.Signal[int64] // the task looked at
	adding   *ui.Signal[int64] // the fleet a project is being added to
	fleeting *ui.Signal[bool]  // a fleet is being made
	unread   *ui.Signal[map[int64]int]
	drafts   map[string]*ui.Signal[string]
	seen     map[int64]int64 // the last message told of, by fleet
	told     map[string]bool // what was notified
	started  bool
	ctx      *ui.Context
	flush    func() // runs what was posted, in tests
}

// New is an app that has not heard from the core yet.
func New(core Core, lang string) *App {
	if lang != "zh" {
		lang = "en"
	}
	return &App{
		Core: core, Post: func(f func()) { f() }, Notify: func(string, string, string) {},
		Repair: func(context.Context) error { return nil }, SaveLanguage: func(string) {},
		OpenAtLogin: func() bool { return false }, SetOpenAtLogin: func(bool) error { return nil }, Focused: func() bool { return true }, Changed: func() {},
		State: ui.NewSignal[*api.State](nil), Trouble: ui.NewSignal(""), Page: ui.NewSignal("approvals"), Lang: ui.NewSignal(lang),
		task: ui.NewSignal[int64](0), adding: ui.NewSignal[int64](0), fleeting: ui.NewSignal(false),
		unread: ui.NewSignalFunc(map[int64]int{}, func(a, b map[int64]int) bool { return reflect.DeepEqual(a, b) }),
		drafts: map[string]*ui.Signal[string]{}, seen: map[int64]int64{}, told: map[string]bool{},
	}
}

// t is a text in the user's language.
func (a *App) t(en, zh string) string {
	if a.Lang.Peek() == "zh" {
		return zh
	}
	return en
}

// Follow keeps the state fresh until ctx ends.
func (a *App) Follow(ctx context.Context) {
	var rev int64
	tries := 0
	for ctx.Err() == nil {
		var st api.State
		err := a.Core.Call(ctx, "state", map[string]any{"rev": rev}, &st)
		if err == nil && a.Version != "" && st.Version != "dev" && st.Version != a.Version && tries < 3 {
			// The app was updated, and the core of before still runs.
			err = fmt.Errorf("the core is version %s, and the app %s", st.Version, a.Version)
			tries++
			if e := a.Repair(ctx); e != nil {
				err = errors.Join(err, e)
			}
		} else if errors.Is(err, api.ErrNotRunning) && tries < 3 {
			tries++
			if e := a.Repair(ctx); e != nil {
				err = e
			}
		}
		if err != nil {
			rev = 0
			msg := err.Error()
			a.Post(func() { a.Trouble.Set(msg) })
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
			continue
		}
		rev, tries = st.Rev, 0
		a.Post(func() { a.Receive(&st) })
	}
}

// Receive shows a new state, and tells the user what they should hear of.
func (a *App) Receive(st *api.State) {
	a.Trouble.Set("")
	first := !a.started
	a.started = true
	unread := map[int64]int{}
	for k, v := range a.unread.Peek() {
		unread[k] = v
	}
	for _, f := range st.Fleets {
		page := fmt.Sprintf("chat/%d", f.ID)
		for _, m := range f.Messages {
			if m.ID <= a.seen[f.ID] {
				continue
			}
			a.seen[f.ID] = m.ID
			if first || m.Role != store.RoleCaptain || (a.Page.Peek() == page && a.Focused()) {
				continue
			}
			unread[f.ID]++
			a.Notify(a.t("Captain of ", "舰长 · ")+f.Name, plain(m.Text, 160), page)
		}
		for _, p := range f.Projects {
			for _, x := range p.Approvals {
				key := fmt.Sprintf("approval/%d", x.ID)
				if !a.told[key] && !first {
					a.Notify(p.Name+" · "+a.kind(x.Kind), x.Title, "approvals")
				}
				a.told[key] = true
			}
		}
	}
	a.unread.Set(unread)
	if first && a.Page.Peek() == "approvals" && len(st.Fleets) > 0 && len(pending(st)) == 0 {
		a.Page.Set(fmt.Sprintf("chat/%d", st.Fleets[0].ID))
	}
	a.State.Set(st)
	a.read()
	a.Changed()
}

// read clears the count of the chat that shows.
func (a *App) read() {
	var id int64
	if _, err := fmt.Sscanf(a.Page.Peek(), "chat/%d", &id); err != nil || a.unread.Peek()[id] == 0 || !a.Focused() {
		return
	}
	next := map[int64]int{}
	for k, v := range a.unread.Peek() {
		if k != id {
			next[k] = v
		}
	}
	a.unread.Set(next)
}

// Attention is how many things wait for the user.
func (a *App) Attention() int { return len(pending(a.State.Peek())) }

// Open shows a page, as a notification that was clicked does.
func (a *App) Open(page string) {
	a.Page.Set(page)
	a.read()
}

// do asks the core for something, tells what went wrong, and runs then when
// it went well.
func (a *App) do(op string, args any, then func()) {
	a.ask(op, args, nil, func(err error) {
		if err != nil {
			a.toast(err.Error(), true)
		} else if then != nil {
			then()
		}
	})
}

func (a *App) ask(op string, args, into any, then func(error)) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		err := a.Core.Call(ctx, op, args, into)
		a.Post(func() { then(err) })
	}()
}

func (a *App) toast(text string, bad bool) {
	if a.ctx == nil {
		return
	}
	t := ui.Toast{Title: text}
	if bad {
		t.Type, t.Timeout = "error", 8*time.Second
	}
	a.ctx.AddToast(t)
}

func (a *App) background() context.Context { return context.Background() }

// draft is a text the user is writing. It outlives the page it is on.
func (a *App) draft(key string) *ui.Signal[string] {
	if a.drafts[key] == nil {
		a.drafts[key] = ui.NewSignal("")
	}
	return a.drafts[key]
}

// look derives something from the state for the view that calls it.
func look[T any](a *App, fn func(st *api.State) T) *ui.Memo[T] {
	return ui.NewMemoFunc(func() T {
		st := a.State.Get()
		if st == nil {
			st = &api.State{}
		}
		return fn(st)
	}, func(x, y T) bool { return reflect.DeepEqual(x, y) })
}

func fleetOf(st *api.State, id int64) api.Fleet {
	for _, f := range st.Fleets {
		if f.ID == id {
			return f
		}
	}
	return api.Fleet{}
}

func projectOf(st *api.State, id int64) api.Project {
	for _, f := range st.Fleets {
		for _, p := range f.Projects {
			if p.ID == id {
				return p
			}
		}
	}
	return api.Project{}
}

func taskOf(st *api.State, id int64) (api.Task, api.Project) {
	for _, f := range st.Fleets {
		for _, p := range f.Projects {
			for _, t := range p.Tasks {
				if t.ID == id {
					return t, p
				}
			}
		}
	}
	return api.Task{}, api.Project{}
}

func pending(st *api.State) []store.Approval {
	var out []store.Approval
	if st == nil {
		return nil
	}
	for _, f := range st.Fleets {
		for _, p := range f.Projects {
			out = append(out, p.Approvals...)
		}
	}
	return out
}

func ids[T any](items []T, id func(T) int64) []int64 {
	out := make([]int64, 0, len(items))
	for _, it := range items {
		out = append(out, id(it))
	}
	return out
}

// plain is the beginning of a Markdown text on one line.
func plain(s string, n int) string {
	s = strings.Join(strings.Fields(strings.NewReplacer("**", "", "`", "", "#", "").Replace(s)), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func (a *App) kind(kind string) string {
	switch kind {
	case store.ApproveMerge:
		return a.t("Merge", "合并")
	case store.ApproveRelease:
		return a.t("Release", "发版")
	case store.ApproveReply:
		return a.t("Reply", "回复")
	case store.ApproveCard:
		return a.t("Reset card", "重置卡")
	case store.ApproveAnswer:
		return a.t("Question", "问题")
	}
	return kind
}

func (a *App) status(status string) string {
	switch status {
	case store.TaskQueued:
		return a.t("Waiting to start", "等待开工")
	case store.TaskWorking:
		return a.t("Being worked on", "正在做")
	case store.TaskReviewing:
		return a.t("In review", "正在审查")
	case store.TaskChecking:
		return a.t("Waiting for CI", "等 CI")
	case store.TaskApproval:
		return a.t("Waiting for you", "等你批准")
	case store.TaskVerifying:
		return a.t("Checking it works", "合并后验证")
	case store.TaskBlocked:
		return a.t("Stuck", "卡住了")
	case store.TaskDone:
		return a.t("Done", "已完成")
	case store.TaskCancelled:
		return a.t("Cancelled", "已取消")
	}
	return status
}

func (a *App) session(kind string) string {
	switch kind {
	case store.Work:
		return a.t("Work", "开发")
	case store.Review:
		return a.t("Review", "审查")
	case store.Verify:
		return a.t("Verification", "验证")
	}
	return kind
}

func provider(name string) string {
	switch name {
	case "claude":
		return "Claude"
	case "codex":
		return "Codex"
	case "t3":
		return "T3 Code"
	}
	return name
}

// when is a time as people say it.
func (a *App) when(at string) string {
	t, err := time.Parse(time.RFC3339, at)
	if err != nil {
		return ""
	}
	t = t.Local()
	d := time.Since(t)
	switch {
	case d < -24*time.Hour:
		return t.Format(a.t("Mon, Jan 2 15:04", "1月2日 15:04"))
	case d < 0:
		return t.Format("15:04")
	case d < time.Minute:
		return a.t("just now", "刚刚")
	case d < time.Hour:
		return fmt.Sprintf(a.t("%d min ago", "%d 分钟前"), int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf(a.t("%d h ago", "%d 小时前"), int(d.Hours()))
	}
	return t.Format(a.t("Jan 2 15:04", "1月2日 15:04"))
}

func sortedProviders(st *api.State) []string {
	var out []string
	for _, x := range st.Accounts {
		out = append(out, x.Provider)
	}
	slices.Sort(out)
	return out
}
