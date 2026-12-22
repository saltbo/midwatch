package desktop

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/saltbo/midwatch/internal/api"
	"github.com/saltbo/midwatch/internal/store"
)

// View is the window.
func (a *App) View() {
	a.ctx = ui.Current()
	themes(a.ctx)
	ui.Shortcut(ui.Cmd, ui.Key1, func() { a.Open("approvals") })
	ui.Shortcut(ui.Cmd, ui.Key2, func() { a.Open("tasks") })
	ui.Shortcut(ui.Cmd, ui.Key3, func() { a.Open("quota") })
	ui.Shortcut(ui.Cmd, ui.KeyComma, func() { a.Open("settings") })
	ui.Dynamic(func() { // made anew when the language changes
		a.Lang.Get()
		ui.Untrack(func() bool { a.window(); return true })
	})
}

// phase says which of its three faces the window shows.
func (a *App) phase() string {
	st := a.State.Get()
	switch {
	case st == nil:
		return "starting"
	case len(st.Fleets) == 0:
		return "welcome"
	}
	return "watch"
}

func (a *App) window() {
	phase := ui.NewMemo(a.phase)
	ui.Dynamic(func() {
		p := phase.Get()
		ui.Untrack(func() bool {
			switch p {
			case "starting":
				a.starting()
			case "welcome":
				a.welcome()
			default:
				a.watch()
			}
			return true
		})
	})
}

func (a *App) starting() {
	ui.Column().Style(fill, s.Align(s.Center), s.Justify(s.Center), s.Gap(12)).Children(func() {
		ui.Icon(wheelIcon).Style(s.Width(44), s.Height(44), s.TextColor(calm))
		ui.Text(a.t("Coming on watch…", "正在上岗…")).Style(strong)
		ui.Show(func() bool { return a.Trouble.Get() != "" }, func() {
			ui.Text(a.Trouble).Selectable().Style(muted, s.MaxWidth(520), s.TextAlign(s.Center))
			ui.Button(a.t("Start it again", "重新启动")).OnClick(a.repair)
		})
	})
}

func (a *App) watch() {
	ui.Row().Style(fill).Children(func() {
		a.sidebar()
		ui.Box().Style(s.Width(1), s.Height(s.Fill), s.Background(s.Palette.Border))
		ui.Column().Style(grow, s.Height(s.Fill)).Children(func() {
			ui.Box().Style(s.Height(28), s.Width(s.Fill)).DragWindow()
			ui.Show(func() bool { return a.Trouble.Get() != "" }, a.troubled)
			ui.Dynamic(func() {
				p := a.Page.Get()
				ui.Untrack(func() bool { a.page(p); return true })
			})
		})
	})
	a.taskDialog()
	a.addProjectDialog()
	a.addFleetDialog()
}

func (a *App) troubled() {
	ui.Row().Style(bar, s.Padding(8, 28), s.Width(s.Fill)).Children(func() {
		ui.Icon(warnIcon).Style(s.TextColor(lantern))
		ui.Text(func() string {
			return a.t("Midwatch's core does not answer: ", "Midwatch 后台没有响应：") + a.Trouble.Get()
		}).Style(grow, muted)
		ui.Button(a.t("Start it again", "重新启动")).OnClick(a.repair)
	})
}

func (a *App) page(p string) {
	var id int64
	switch {
	case p == "approvals":
		a.approvals()
	case p == "tasks":
		a.tasks()
	case p == "quota":
		a.quota()
	case p == "settings":
		a.settings()
	case scan(p, "chat/%d", &id):
		a.chat(id)
	case scan(p, "project/%d", &id):
		a.project(id)
	}
}

func scan(p, format string, id *int64) bool {
	n, err := fmt.Sscanf(p, format, id)
	return n == 1 && err == nil
}

func (a *App) sidebar() {
	fleets := look(a, func(st *api.State) []int64 { return ids(st.Fleets, func(f api.Fleet) int64 { return f.ID }) })
	waiting := look(a, func(st *api.State) int { return len(pending(st)) })
	open := look(a, func(st *api.State) int { return len(openTasks(st)) })
	page := ui.NewSignal(a.Page.Peek())
	ui.Effect(func() { page.Set(a.Page.Get()) })
	ui.Effect(func() {
		if p := page.Get(); p != a.Page.Peek() {
			a.Page.Set(p)
			ui.Untrack(func() bool { a.read(); return true })
		}
	})
	ui.Column().Style(s.Width(232), s.Height(s.Fill), s.Background(s.Palette.Surface)).Children(func() {
		ui.Box().Style(s.Height(44), s.Width(s.Fill)).DragWindow()
		ui.Sidebar(page, func() {
			ui.SidebarItem("approvals", approveIcon, a.t("Waiting for you", "等你决定")).Children(func() {
				ui.Show(func() bool { return waiting.Get() > 0 }, func() {
					ui.Badge(func() string { return fmt.Sprint(waiting.Get()) }).Style(s.Background(lantern), s.TextColor(s.Palette.Background))
				})
			})
			ui.SidebarItem("tasks", tasksIcon, a.t("Tasks", "任务")).Children(func() {
				ui.Show(func() bool { return open.Get() > 0 }, func() { ui.Badge(func() string { return fmt.Sprint(open.Get()) }) })
			})
			ui.SidebarItem("quota", quotaIcon, a.t("Quota", "额度"))
			ui.For(fleets, func(id int64) int64 { return id }, func(id int64) {
				f := look(a, func(st *api.State) api.Fleet { return fleetOf(st, id) })
				projects := look(a, func(st *api.State) []int64 {
					return ids(fleetOf(st, id).Projects, func(p api.Project) int64 { return p.ID })
				})
				ui.SidebarSectionWith(func() string { return f.Get().Name }, nil, ui.SidebarSectionOptions{
					Action: &ui.SidebarAction{Icon: plusIcon, Label: a.t("Add a project", "添加项目"), OnClick: func() { a.adding.Set(id) }},
				}, func() {
					ui.SidebarItem(fmt.Sprintf("chat/%d", id), wheelIcon, a.t("Captain", "舰长")).Children(func() {
						ui.Show(func() bool { return a.unread.Get()[id] > 0 }, func() {
							ui.Badge(func() string { return fmt.Sprint(a.unread.Get()[id]) }).Style(s.Background(s.Palette.Accent), s.TextColor(s.Palette.AccentText))
						})
					})
					ui.For(projects, func(p int64) int64 { return p }, func(p int64) {
						pr := look(a, func(st *api.State) api.Project { return projectOf(st, p) })
						ui.SidebarItem(fmt.Sprintf("project/%d", p), projectIcon, func() string { return pr.Get().Name }).Children(func() {
							ui.Show(func() bool { return pr.Get().Paused }, func() { ui.Icon(pauseIcon).Style(s.TextColor(s.Palette.TextMuted)) })
						})
					})
				})
			})
		}).Label(a.t("Pages", "页面")).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
		ui.Row().Style(bar, s.Padding(10, 14), s.Width(s.Fill)).Children(func() {
			ui.Text(func() string { return a.summary(a.State.Get()) }).Style(muted, grow)
			iconButton(a.t("Settings", "设置"), settingsIcon, func() { a.Open("settings") })
		})
	})
}

// summary is what goes on, in a few words.
func (a *App) summary(st *api.State) string {
	if st == nil {
		return ""
	}
	paused, running := 0, 0
	for _, f := range st.Fleets {
		if f.Paused {
			paused++
		}
		for _, p := range f.Projects {
			if p.Watching {
				running++
			}
			for _, t := range p.Tasks {
				for _, x := range t.Sessions {
					if x.Status == store.SessionRunning {
						running++
					}
				}
			}
		}
	}
	for _, c := range st.Checks {
		if c.Error != "" {
			return a.t("Something needs a look", "有东西需要处理")
		}
	}
	switch {
	case paused == len(st.Fleets):
		return a.t("Paused", "已暂停")
	case running > 0:
		return fmt.Sprintf(a.t("%d agents at work", "%d 个智能体在干活"), running)
	}
	return a.t("On watch, all quiet", "值守中，一切安静")
}

func openTasks(st *api.State) []int64 {
	var out []int64
	for _, f := range st.Fleets {
		for _, p := range f.Projects {
			for _, t := range p.Tasks {
				if t.Open() {
					out = append(out, t.ID)
				}
			}
		}
	}
	return out
}

func (a *App) repair() {
	go func() {
		err := a.Repair(a.background())
		if err != nil {
			a.Post(func() { a.toast(err.Error(), true) })
		}
	}()
}

// links is a link for each repository of a project.
func links(repos []store.Repo) string {
	var out []string
	for _, r := range repos {
		out = append(out, r.Slug)
	}
	return strings.Join(out, ", ")
}
