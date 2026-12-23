package desktop

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/saltbo/midwatch/internal/api"
	"github.com/saltbo/midwatch/internal/store"
)

func (a *App) project(id int64) {
	p := look(a, func(st *api.State) api.Project { return projectOf(st, id) })
	c := ui.Current()
	tab := ui.NewSignal(0)
	removing := ui.NewSignal(false)
	set := func(change func(*store.Project), then func()) {
		next := p.Peek().Project
		change(&next)
		a.do("project.set", next, then)
	}
	scroll(func() {
		ui.Row().Style(bar).Children(func() {
			ui.Column().Style(grow, s.Gap(2)).Children(func() {
				ui.Text(func() string { return p.Get().Name }).Style(title)
				ui.Text(func() string { return a.watching(p.Get()) }).Style(muted)
			})
			ui.Dynamic(func() {
				paused := p.Get().Paused
				label, i := a.t("Pause the project", "暂停项目"), pauseIcon
				if paused {
					label, i = a.t("Resume the project", "继续"), playIcon
				}
				iconButton(label, i, func() { set(func(p *store.Project) { p.Paused = !paused }, nil) })
			})
		})
		ui.Tabs(tab, a.t("Jobs", "任务"), a.t("Goal", "目标"), a.t("Connections", "连接"))
		ui.TabPanels(tab, func() {
			ui.Column().Style(s.Gap(18), s.Width(s.Fill)).Children(func() { a.jobGroups(id) })
		}, func() {
			goal := ui.NewSignal(p.Peek().Goal)
			ui.Column().Style(s.Gap(16), s.Width(s.Fill)).Children(func() {
				field(a.t("Goal", "目标"), a.t("What it should become. What never to touch, and how to see that it works, you can tell the captain.", "你希望它变成什么样。哪些不能碰、怎么确认真的好了，直接告诉舰长就行。"), func() {
					area(goal, a.t("Goal", "目标"), 3, 12)
				})
				ui.Row().Style(s.Justify(s.End)).Children(func() {
					ui.PrimaryButton(a.t("Save", "保存")).Disabled(func() bool { return goal.Get() == p.Get().Goal }).OnClick(func() {
						set(func(p *store.Project) { p.Goal = goal.Peek() }, func() { a.toast(a.t("Saved", "已保存"), false) })
					})
				})
			})
		}, func() {
			ui.Column().Style(s.Gap(16), s.Width(s.Fill)).Children(func() {
				ui.Dynamic(func() {
					for _, r := range p.Get().Connections {
						ui.Row().Style(bar).Children(func() {
							ui.Column().Style(grow, s.Gap(2)).Children(func() {
								ui.Text(r.Target)
								if r.Error != "" {
									ui.Text(r.Error).Selectable().Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
								} else if r.Polled != "" {
									ui.Text(a.t("Looked at ", "上次查看：") + a.when(r.Polled)).Style(muted)
								}
							})
							if r.Plugin == "github" {
								iconButton(a.t("Open on GitHub", "在 GitHub 上打开"), linkIcon, func() { c.OpenURL("https://github.com/" + r.Target) })
							}
						})
					}
				})
				repo := a.draft(fmt.Sprintf("repo/%d", id))
				add := func() {
					if slugs := split(repo.Peek()); len(slugs) > 0 {
						a.do("project.connect", map[string]any{"project": id, "plugin": "github", "target": slugs[0]}, func() { repo.Set("") })
					}
				}
				ui.Row().Style(bar).Children(func() {
					ui.TextInput(repo).Placeholder("owner/name").OnSubmit(add).Label(a.t("Another GitHub repository", "再连一个 GitHub 仓库")).Style(grow)
					ui.Button(a.t("Connect", "连接")).Disabled(func() bool { return len(split(repo.Get())) == 0 }).OnClick(add)
				})
				ui.Divider()
				setting(a.t("Remove the project", "移除项目"), a.t("Midwatch forgets it. Nothing on GitHub changes.", "Midwatch 不再管它，GitHub 上什么都不会变。"), func() {
					danger(a.t("Remove…", "移除…")).OnClick(func() { removing.Set(true) })
				})
			})
		})
	})
	ui.AlertDialog(removing, a.t("Remove this project?", "移除这个项目？"), a.t("Its jobs, mail, decisions and lessons are deleted here.", "它的任务、邮件、决定和经验会从这里删除。"),
		ui.AlertButton{Label: a.t("Remove", "移除"), Destructive: true, OnClick: func() {
			a.do("project.remove", map[string]any{"id": id}, func() { a.Open("jobs") })
		}},
		ui.AlertButton{Label: a.t("Keep it", "保留")})
}

func (a *App) watching(p api.Project) string {
	var out []string
	for _, r := range p.Connections {
		if r.Error != "" {
			return a.t("Cannot reach ", "访问不了 ") + r.Target
		}
		out = append(out, r.Target)
	}
	if p.Paused {
		return a.t("Paused", "已暂停")
	}
	return strings.Join(out, ", ")
}
