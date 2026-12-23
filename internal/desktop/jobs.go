package desktop

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/saltbo/midwatch/internal/api"
	"github.com/saltbo/midwatch/internal/store"
)

func (a *App) jobs() {
	seats := look(a, func(st *api.State) [3]int {
		var out [3]int
		for _, f := range st.Fleets {
			out[1] += f.Settings.Seats
		}
		out[0], out[2] = len(jobsIn(st, 0, store.JobRunning)), len(jobsIn(st, 0, store.JobQueued))
		return out
	})
	scroll(func() {
		ui.Column().Style(s.Gap(4)).Children(func() {
			ui.Text(a.t("Jobs", "任务")).Style(title)
			ui.Text(func() string {
				n := seats.Get()
				return fmt.Sprintf(a.t("%d of %d seats taken, %d in the queue", "%d/%d 个席位在干活，%d 个在排队"), n[0], n[1], n[2])
			}).Style(muted)
		})
		a.jobGroups(0)
	})
}

// jobsIn are the jobs of a project, or of all, in some statuses.
func jobsIn(st *api.State, project int64, statuses ...string) []int64 {
	var out []int64
	for _, f := range st.Fleets {
		for _, j := range f.Jobs {
			if (project == 0 || j.ProjectID == project) && slices.Contains(statuses, j.Status) {
				out = append(out, j.ID)
			}
		}
	}
	return out
}

// jobGroups shows the jobs of a project, or of all, by how far they are.
func (a *App) jobGroups(project int64) {
	groups := []struct {
		name string
		in   []string
	}{
		{a.t("Stuck, for the captain to look at", "卡住了，等舰长处理"), []string{store.JobStuck}},
		{a.t("Under way", "进行中"), []string{store.JobRunning, store.JobWaiting}},
		{a.t("Next, in this order", "接下来，按这个顺序"), []string{store.JobQueued}},
		{a.t("Finished lately", "最近结束"), []string{store.JobDone, store.JobCancelled}},
	}
	some := look(a, func(st *api.State) bool {
		for _, g := range groups {
			if len(jobsIn(st, project, g.in...)) > 0 {
				return true
			}
		}
		return false
	})
	ui.Show(some, func() {}, func() {
		empty(jobsIcon, a.t("No jobs yet", "还没有任务"), a.t("The captain plans them from what comes in, or when you ask for something.", "舰长会根据收到的消息安排，你也可以直接让它做。"))
	})
	for _, g := range groups {
		jobs := look(a, func(st *api.State) []int64 { return jobsIn(st, project, g.in...) })
		ui.Show(func() bool { return len(jobs.Get()) > 0 }, func() {
			ui.Column().Style(s.Gap(6), s.Width(s.Fill)).Children(func() {
				ui.Text(g.name).Style(heading)
				ui.Column().Style(s.Gap(2), s.Width(s.Fill)).Children(func() {
					ui.For(jobs, func(id int64) int64 { return id }, a.jobRow)
				})
			})
		})
	}
}

func (a *App) jobRow(id int64) {
	j := look(a, func(st *api.State) api.Job { j, _ := jobOf(st, id); return j })
	ui.Row().Style(rowStyle, s.Cursor(s.CursorPointer), s.Width(s.Fill)).Label(func() string { return j.Get().Title }).OnClick(func() { a.job.Set(id) }).Children(func() {
		ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(func() s.Color { return statusColor(j.Get().Status) }))
		ui.Column().Style(grow, s.Gap(2)).Children(func() {
			ui.Text(func() string { return j.Get().Title }).Style(s.MaxLines(1))
			ui.Text(func() string {
				j := j.Get()
				line := fmt.Sprintf("%s · #%d · %s", j.Project, j.ID, a.when(j.Updated))
				if m := doneBy(j); m != "" {
					line += " · " + model(m)
				}
				if j.Status == store.JobQueued && len(j.After) > 0 {
					var after []string
					for _, x := range j.After {
						after = append(after, fmt.Sprintf("#%d", x))
					}
					line += a.t(" · after ", " · 排在后面：先等 ") + strings.Join(after, ", ")
				}
				if j.Note != "" && j.Open() {
					line += " · " + plain(j.Note, 120)
				}
				return line
			}).Style(muted, s.MaxLines(1))
		})
		ui.Text(func() string { return a.status(j.Get().Status) }).Style(s.FontSize(12), s.TextColor(func() s.Color { return statusColor(j.Get().Status) }))
	})
}

// doneBy is the model that does a job, or that is meant to.
func doneBy(j api.Job) string {
	if n := len(j.Sessions); n > 0 {
		return j.Sessions[n-1].Model
	}
	return j.Model
}

func (a *App) jobDialog() {
	c := ui.Current()
	ui.DialogFor(a.job, func(id int64, panel ui.Element) {
		j := look(a, func(st *api.State) api.Job { j, _ := jobOf(st, id); return j })
		fleet := look(a, func(st *api.State) string { _, f := jobOf(st, id); return f.Name })
		mw := func(then func(), argv ...string) {
			a.do("mw", api.Run{Fleet: fleet.Peek(), Argv: argv}, then)
		}
		number := fmt.Sprint(id)
		part := func(name string, text func(api.Job) string) {
			ui.Show(func() bool { return text(j.Get()) != "" }, func() {
				ui.Column().Style(s.Gap(5), s.Width(s.Fill)).Children(func() {
					ui.Text(name).Style(heading)
					markdown.View(func() string { return text(j.Get()) }, nil)
				})
			})
		}
		panel.Style(s.Width(680), s.MaxWidth(680), s.MaxHeight(620), s.Gap(14)).Label(j.Peek().Title)
		ui.Row().Style(bar).Children(func() {
			ui.Text(func() string { return j.Get().Title }).Selectable().Style(strong, s.FontSize(16), grow)
			ui.Text(func() string { return a.status(j.Get().Status) }).Style(s.TextColor(func() s.Color { return statusColor(j.Get().Status) }))
		})
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Gap(14)).Children(func() {
			ui.Show(func() bool { return j.Get().Note != "" && j.Get().Open() }, func() {
				ui.Text(func() string { return j.Get().Note }).Selectable().Style(s.TextColor(lantern))
			})
			part(a.t("What came of it", "结果"), func(j api.Job) string { return j.Result })
			part(a.t("What is to be done", "要做什么"), func(j api.Job) string { return j.Brief })
			part(a.t("Done when", "做到什么算完成"), func(j api.Job) string { return j.Acceptance })
			ui.Show(func() bool { return len(j.Get().Sessions) > 0 }, func() {
				ui.Text(a.t("Who does it", "谁在做")).Style(heading)
				ui.Dynamic(func() {
					for _, x := range j.Get().Sessions {
						ui.Row().Style(bar).Children(func() {
							i, color := okIcon, s.Palette.Success
							switch x.Status {
							case store.SessionRunning, store.SessionIdle:
								i, color = playIcon, calm
							case store.SessionFailed:
								i, color = badIcon, s.Palette.Danger
							}
							ui.Icon(i).Style(s.TextColor(color))
							line := model(x.Model) + " · " + a.when(x.Started)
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
		ui.Show(func() bool { return j.Get().Open() && j.Get().Status != store.JobQueued }, func() {
			text := a.draft("job/" + number)
			hint := a.t("Say something to whoever does it", "跟做这件事的人说一句")
			tell := func() {
				if t := strings.TrimSpace(text.Peek()); t != "" {
					mw(func() { text.Set("") }, "job", "tell", number, "--", t)
				}
			}
			ui.Row().Style(bar).Children(func() {
				ui.TextInput(text).Placeholder(hint).OnSubmit(tell).Label(hint).Style(grow)
				ui.Button(a.t("Tell", "告诉它")).Disabled(func() bool { return strings.TrimSpace(text.Get()) == "" }).OnClick(tell)
			})
		})
		ui.Row().Style(bar, s.Justify(s.End)).Children(func() {
			ui.Show(func() bool { return j.Get().Open() }, func() {
				ui.Button(a.t("Give it up", "放弃这个任务")).OnClick(func() {
					mw(func() { a.job.Set(0) }, "job", "stop", number, a.t("The owner gave it up in the app.", "主人在应用里放弃了。"))
				})
			})
			ui.Show(func() bool { return j.Get().Status == store.JobStuck }, func() {
				ui.Button(a.t("Start over", "重新开始")).OnClick(func() { mw(nil, "job", "again", number) })
			})
			ui.Spacer()
			ui.PrimaryButton(a.t("Close", "关闭")).OnClick(func() { a.job.Set(0) })
		})
	})
}
