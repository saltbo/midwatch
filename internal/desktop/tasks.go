package desktop

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/saltbo/midwatch/internal/api"
	"github.com/saltbo/midwatch/internal/store"
)

func (a *App) tasks() {
	scroll(func() {
		ui.Text(a.t("Tasks", "任务")).Style(title)
		a.taskGroups(func(st *api.State) []api.Project {
			var out []api.Project
			for _, f := range st.Fleets {
				out = append(out, f.Projects...)
			}
			return out
		})
	})
}

// taskGroups shows the tasks of some projects, by what they wait for.
func (a *App) taskGroups(of func(*api.State) []api.Project) {
	groups := []struct {
		name string
		in   []string
	}{
		{a.t("Need a decision", "要拿主意"), []string{store.TaskApproval, store.TaskBlocked}},
		{a.t("Under way", "进行中"), []string{store.TaskWorking, store.TaskReviewing, store.TaskChecking, store.TaskVerifying}},
		{a.t("Next", "排队中"), []string{store.TaskQueued}},
		{a.t("Finished lately", "最近结束"), []string{store.TaskDone, store.TaskCancelled}},
	}
	any := look(a, func(st *api.State) bool {
		for _, p := range of(st) {
			if len(p.Tasks) > 0 {
				return true
			}
		}
		return false
	})
	ui.Show(any, func() {}, func() {
		empty(tasksIcon, a.t("No tasks yet", "还没有任务"), a.t("The watch makes them from issues, and the captain when you ask.", "看守会从 issue 里发现任务，你也可以直接让舰长安排。"))
	})
	for _, g := range groups {
		tasks := look(a, func(st *api.State) []int64 {
			var out []int64
			for _, p := range of(st) {
				for _, t := range p.Tasks {
					for _, status := range g.in {
						if t.Status == status {
							out = append(out, t.ID)
						}
					}
				}
			}
			return out
		})
		ui.Show(func() bool { return len(tasks.Get()) > 0 }, func() {
			ui.Column().Style(s.Gap(6), s.Width(s.Fill)).Children(func() {
				ui.Text(g.name).Style(heading)
				a.taskList(tasks)
			})
		})
	}
}

func (a *App) taskList(tasks *ui.Memo[[]int64]) {
	ui.Column().Style(s.Gap(2), s.Width(s.Fill)).Children(func() {
		ui.For(tasks, func(id int64) int64 { return id }, func(id int64) {
			t := look(a, func(st *api.State) api.Task { t, _ := taskOf(st, id); return t })
			project := look(a, func(st *api.State) string { _, p := taskOf(st, id); return p.Name })
			ui.Row().Style(rowStyle, s.Cursor(s.CursorPointer), s.Width(s.Fill)).Label(func() string { return t.Get().Title }).OnClick(func() { a.task.Set(id) }).Children(func() {
				ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(func() s.Color { return statusColor(t.Get().Status) }))
				ui.Column().Style(grow, s.Gap(2)).Children(func() {
					ui.Text(func() string { return t.Get().Title }).Style(s.MaxLines(1))
					ui.Text(func() string {
						t := t.Get()
						line := fmt.Sprintf("%s · #%d · %s", project.Get(), t.ID, a.when(t.Updated))
						if t.Note != "" && t.Open() {
							line += " · " + plain(t.Note, 120)
						}
						return line
					}).Style(muted, s.MaxLines(1))
				})
				ui.Text(func() string { return a.status(t.Get().Status) }).Style(s.FontSize(12), s.TextColor(func() s.Color { return statusColor(t.Get().Status) }))
			})
		})
	})
}

func (a *App) taskDialog() {
	c := ui.Current()
	ui.DialogFor(a.task, func(id int64, panel ui.Element) {
		t := look(a, func(st *api.State) api.Task { t, _ := taskOf(st, id); return t })
		panel.Style(s.Width(680), s.MaxWidth(680), s.MaxHeight(600), s.Gap(14)).Label(t.Peek().Title)
		ui.Row().Style(bar).Children(func() {
			ui.Text(func() string { return t.Get().Title }).Selectable().Style(strong, s.FontSize(16), grow)
			ui.Text(func() string { return a.status(t.Get().Status) }).Style(s.TextColor(func() s.Color { return statusColor(t.Get().Status) }))
		})
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Gap(14)).Children(func() {
			ui.Show(func() bool { return t.Get().Note != "" && t.Get().Open() }, func() {
				ui.Text(func() string { return t.Get().Note }).Selectable().Style(s.TextColor(lantern))
			})
			ui.Show(func() bool { return t.Get().Summary != "" }, func() {
				ui.Text(a.t("What was done", "做了什么")).Style(heading)
				markdown.View(func() string { return t.Get().Summary }, nil)
			})
			ui.Text(a.t("The brief", "任务说明")).Style(heading)
			markdown.View(func() string { return t.Get().Brief }, nil)
			ui.Show(func() bool { return len(t.Get().Sessions) > 0 }, func() {
				ui.Text(a.t("Who worked on it", "谁做的")).Style(heading)
				ui.Dynamic(func() {
					for _, x := range t.Get().Sessions {
						ui.Row().Style(bar).Children(func() {
							i, color := okIcon, s.Palette.Success
							switch x.Status {
							case store.SessionRunning:
								i, color = playIcon, calm
							case store.SessionFailed:
								i, color = badIcon, s.Palette.Danger
							}
							ui.Icon(i).Style(s.TextColor(color))
							line := a.session(x.Kind) + " · " + provider(x.Provider) + " " + x.Model + " · " + a.when(x.Started)
							if x.Error != "" {
								line += " · " + plain(x.Error, 100)
							}
							ui.Text(line).Style(s.FontSize(12), grow)
							if x.Link != "" {
								ui.Button(a.t("Open", "打开")).Label(a.t("Open the session", "打开会话")).OnClick(func() { c.OpenURL(x.Link) })
							}
						})
					}
				})
			})
		})
		ui.Row().Style(bar, s.Justify(s.End)).Children(func() {
			ui.Show(func() bool { return t.Get().PRURL != "" }, func() {
				ui.Button(func() string { return fmt.Sprintf("PR #%d", t.Get().PR) }).OnClick(func() { c.OpenURL(t.Peek().PRURL) })
			})
			ui.Spacer()
			ui.Show(func() bool { return t.Get().Open() }, func() {
				ui.Button(a.t("Cancel the task", "取消任务")).OnClick(func() { a.do("task.cancel", map[string]any{"id": id}, func() { a.task.Set(0) }) })
			})
			ui.Show(func() bool { return t.Get().Status == store.TaskBlocked }, func() {
				ui.Button(a.t("It is done", "算完成")).OnClick(func() { a.do("task.done", map[string]any{"id": id}, func() { a.task.Set(0) }) })
				ui.Button(a.t("Try again", "再试一次")).OnClick(func() { a.do("task.retry", map[string]any{"id": id}, nil) })
			})
			ui.PrimaryButton(a.t("Close", "关闭")).OnClick(func() { a.task.Set(0) })
		})
	})
}
