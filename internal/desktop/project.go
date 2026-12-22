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
		ui.Tabs(tab, a.t("Tasks", "任务"), a.t("Goal and rules", "目标和规矩"), a.t("What was learnt", "学到的"), a.t("Settings", "设置"))
		ui.TabPanels(tab, func() {
			ui.Column().Style(s.Gap(18), s.Width(s.Fill)).Children(func() {
				a.taskGroups(func(st *api.State) []api.Project { return []api.Project{projectOf(st, id)} })
			})
		}, func() {
			now := p.Peek()
			goal, rules, live := ui.NewSignal(now.Goal), ui.NewSignal(now.Rules), ui.NewSignal(now.LiveCheck)
			changed := func() bool {
				p := p.Get()
				return goal.Get() != p.Goal || rules.Get() != p.Rules || live.Get() != p.LiveCheck
			}
			ui.Column().Style(s.Gap(16), s.Width(s.Fill)).Children(func() {
				field(a.t("Goal", "目标"), "", func() { area(goal, a.t("Goal", "目标"), 2, 8) })
				field(a.t("Rules", "规矩"), a.t("What agents must never do here, and what they must always do.", "在这个项目里，智能体绝不能做什么、必须做什么。"), func() { area(rules, a.t("Rules", "规矩"), 3, 12) })
				field(a.t("How to see that it works", "怎么确认真的好了"), a.t("Used after each merge: where the product runs and how to try it.", "每次合并后用它验证：产品跑在哪里、怎么试。"), func() {
					area(live, a.t("How to see that it works", "怎么确认真的好了"), 3, 12)
				})
				ui.Row().Style(s.Justify(s.End)).Children(func() {
					ui.PrimaryButton(a.t("Save", "保存")).Disabled(func() bool { return !changed() }).OnClick(func() {
						set(func(p *store.Project) { p.Goal, p.Rules, p.LiveCheck = goal.Peek(), rules.Peek(), live.Peek() }, func() { a.toast(a.t("Saved", "已保存"), false) })
					})
				})
			})
		}, func() { a.records(id) }, func() {
			ui.Column().Style(s.Gap(16), s.Width(s.Fill)).Children(func() {
				policy := p.Peek().Policy
				for _, x := range []struct {
					name, hint, now string
					set             func(*store.Policy, string)
				}{
					{a.t("Replies on GitHub", "在 GitHub 上回复"), "", policy.Reply, func(p *store.Policy, v string) { p.Reply = v }},
					{a.t("Merging", "合并"), a.t("Only after CI is green and a review accepted the change.", "前提永远是 CI 通过、审查认可。"), policy.Merge, func(p *store.Policy, v string) { p.Merge = v }},
					{a.t("Releasing", "发版"), "", policy.Release, func(p *store.Policy, v string) { p.Release = v }},
				} {
					v := ui.NewSignal(x.now)
					setting(x.name, x.hint, func() {
						ui.SelectNamed(v, []string{store.Ask, store.Auto}, func(v string) string {
							if v == store.Auto {
								return a.t("On its own", "自己做主")
							}
							return a.t("Ask me first", "先问我")
						}).Label(x.name).Style(s.Width(150))
					})
					ui.Watch(v.Get, func(v, _ string) { set(func(p *store.Project) { x.set(&p.Policy, v) }, nil) })
				}
				ui.Divider()
				ui.Text(a.t("Repositories", "仓库")).Style(heading)
				ui.Dynamic(func() {
					for _, r := range p.Get().Repos {
						ui.Row().Style(bar).Children(func() {
							ui.Column().Style(grow, s.Gap(2)).Children(func() {
								ui.Text(r.Slug)
								if r.Error != "" {
									ui.Text(r.Error).Selectable().Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
								} else if r.Polled != "" {
									ui.Text(a.t("Looked at ", "上次查看：") + a.when(r.Polled)).Style(muted)
								}
							})
							iconButton(a.t("Open on GitHub", "在 GitHub 上打开"), linkIcon, func() { c.OpenURL("https://github.com/" + r.Slug) })
						})
					}
				})
				repo := a.draft(fmt.Sprintf("repo/%d", id))
				add := func() {
					a.do("repo.add", map[string]any{"project": id, "slug": strings.TrimSpace(repo.Peek())}, func() { repo.Set("") })
				}
				ui.Row().Style(bar).Children(func() {
					ui.TextInput(repo).Placeholder("owner/name").OnSubmit(add).Label(a.t("Another repository", "再加一个仓库")).Style(grow)
					ui.Button(a.t("Add", "添加")).Disabled(func() bool { return !strings.Contains(repo.Get(), "/") }).OnClick(add)
				})
				ui.Divider()
				setting(a.t("Remove the project", "移除项目"), a.t("Midwatch forgets it. Nothing on GitHub changes.", "Midwatch 不再管它，GitHub 上什么都不会变。"), func() {
					danger(a.t("Remove…", "移除…")).OnClick(func() { removing.Set(true) })
				})
			})
		})
	})
	ui.AlertDialog(removing, a.t("Remove this project?", "移除这个项目？"), a.t("Its tasks, decisions and lessons are deleted here.", "它的任务、决定和经验会从这里删除。"),
		ui.AlertButton{Label: a.t("Remove", "移除"), Destructive: true, OnClick: func() {
			a.do("project.remove", map[string]any{"id": id}, func() { a.Open("tasks") })
		}},
		ui.AlertButton{Label: a.t("Keep it", "保留")})
}

func (a *App) watching(p api.Project) string {
	for _, r := range p.Repos {
		if r.Error != "" {
			return a.t("Cannot reach ", "访问不了 ") + r.Slug
		}
	}
	switch {
	case p.Paused:
		return a.t("Paused", "已暂停")
	case p.Watching:
		return a.t("Reading what came in", "正在看新消息")
	case p.Unread > 0:
		return fmt.Sprintf(a.t("%d new things to read", "%d 条新消息待看"), p.Unread)
	}
	return links(p.Repos)
}

// records are the decisions and lessons every later session is given.
func (a *App) records(id int64) {
	records := look(a, func(st *api.State) []store.Record { return projectOf(st, id).Records })
	ui.Column().Style(s.Gap(4), s.Width(s.Fill)).Children(func() {
		ui.Text(a.t("Every agent that works here is given these. Remove what is wrong.", "在这个项目干活的每个智能体都会读到这些。不对的可以删掉。")).Style(muted)
		ui.Show(func() bool { return len(records.Get()) == 0 }, func() {
			empty(okIcon, a.t("Nothing yet", "还没有"), a.t("Your decisions, and what agents learnt the hard way, gather here.", "你做过的决定、智能体踩过的坑，都会记在这里。"))
		})
		ui.For(records, func(r store.Record) int64 { return r.ID }, func(r store.Record) {
			ui.Row().Style(rowStyle, s.Width(s.Fill)).Children(func() {
				ui.Column().Style(grow, s.Gap(2)).Children(func() {
					ui.Text(r.Text).Selectable()
					name := a.t("Lesson", "经验")
					if r.Kind == store.Decision {
						name = a.t("Decision", "决定")
					}
					ui.Text(name + " · " + a.when(r.Created)).Style(muted)
				})
				iconButton(a.t("Remove", "删除"), trashIcon, func() { a.do("record.remove", map[string]any{"id": r.ID}, nil) })
			})
		})
	})
}
