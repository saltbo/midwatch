package desktop

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/saltbo/midwatch/internal/api"
	"github.com/saltbo/midwatch/internal/engine"
	"github.com/saltbo/midwatch/internal/store"
)

// welcome takes a new user from nothing to a captain with a first project.
func (a *App) welcome() {
	repos, goal := a.draft("welcome/repos"), a.draft("welcome/goal")
	busy := ui.NewSignal(false)
	legacy := look(a, func(st *api.State) string {
		if len(st.Fleets) == 0 {
			return st.LegacyDB
		}
		return ""
	})
	ready := look(a, func(st *api.State) bool {
		for _, c := range st.Checks {
			if c.Error != "" {
				return false
			}
		}
		return len(st.Checks) > 0
	})
	begin := func() {
		slugs := split(repos.Peek())
		name := nameOf(slugs)
		busy.Set(true)
		fail := func(err error) {
			busy.Set(false)
			a.toast(err.Error(), true)
		}
		var f store.Fleet
		a.ask("fleet.new", map[string]any{"name": a.t("My fleet", "我的舰队"), "language": a.Lang.Peek()}, &f, func(err error) {
			if err != nil {
				fail(err)
				return
			}
			a.ask("project.new", map[string]any{"fleet": f.ID, "name": name, "goal": strings.TrimSpace(goal.Peek()), "connect": targets(slugs)}, nil, func(err error) {
				a.Open(fmt.Sprintf("chat/%d", f.ID))
				if err != nil { // the fleet is there; its project can be added again
					a.draft("project/repos").Set(repos.Peek())
					a.draft("project/goal").Set(goal.Peek())
					a.adding.Set(f.ID)
					fail(err)
				}
				repos.Set("")
				goal.Set("")
			})
		})
	}
	ui.Column().Style(fill).Children(func() {
		ui.Box().Style(s.Height(36), s.Width(s.Fill)).DragWindow()
		scroll(func() {
			ui.Column().Style(s.Gap(24), s.Width(s.Fill), s.MaxWidth(560), s.AlignSelf(s.Center), s.Padding(24, 0)).Children(func() {
				ui.Column().Style(s.Gap(8)).Children(func() {
					ui.Icon(wheelIcon).Style(s.Width(40), s.Height(40), s.TextColor(calm), s.AlignSelf(s.Start))
					ui.Text(a.t("Someone to keep your projects while you sleep", "你睡觉时，有人替你看着项目")).Style(s.FontSize(24), s.FontWeight(s.Bold))
					ui.Text(a.t("A captain watches your repositories, decides what is worth doing, and has agents do it to the end: fix, merge, release and check that it works. It asks you when it is truly unsure.",
						"舰长会盯着你的仓库，自己判断什么值得做，安排智能体一件件做到底：修好、合并、发布、确认真的好了。拿不准的才来问你。")).Style(s.TextColor(s.Palette.TextMuted))
				})
				ui.Show(func() bool { return legacy.Get() != "" }, func() {
					ui.Column().Style(card).Children(func() {
						ui.Text(a.t("Your previous data is still here", "你以前的数据还在这里")).Style(heading)
						ui.Text(func() string {
							return fmt.Sprintf(a.t("This version does not read data from 0.1, so you need to create a new fleet. Nothing was deleted; the old database is at %s.", "这个版本不读取 0.1 的数据，所以需要重新建舰队。旧数据没有删除，旧数据库在 %s。"), legacy.Get())
						}).Style(s.TextColor(s.Palette.TextMuted))
					})
				})
				ui.Column().Style(card).Children(func() {
					ui.Text(a.t("1. What this Mac needs", "1. 这台 Mac 需要")).Style(heading)
					a.runsWith(a.t("T3 Code lets you open any session and watch. With Claude Code alone, you can do without it.", "T3 Code 能让你打开任何一个会话看。只用 Claude Code 的话，可以不装它。"))
					a.checks()
				})
				ui.Column().Style(card, s.Gap(14)).Children(func() {
					ui.Text(a.t("2. Your first project", "2. 你的第一个项目")).Style(heading)
					a.projectFields(repos, goal)
				})
				ui.Column().Style(card).Children(a.atLogin)
				ui.Row().Style(bar, s.Justify(s.End)).Children(func() {
					ui.Show(busy, func() { ui.Spinner().Style(s.Width(16), s.Height(16)) })
					ui.PrimaryButton(a.t("Go on watch", "开始值守")).Disabled(func() bool {
						return busy.Get() || !ready.Get() || len(split(repos.Get())) == 0
					}).OnClick(begin)
				})
			})
		})
	})
}

func (a *App) projectFields(repos, goal *ui.Signal[string]) {
	field(a.t("GitHub repositories", "GitHub 仓库"), a.t("owner/name. One product may live in several: one on each line.", "写成 owner/name。一个产品有好几个仓库的话，每行一个。"), func() {
		area(repos, a.t("GitHub repositories", "GitHub 仓库"), 1, 5).Placeholder("owner/name")
	})
	field(a.t("Goal", "目标"), a.t("What it should become. You can also tell the captain later.", "你希望它变成什么样。也可以之后再告诉舰长。"), func() {
		area(goal, a.t("Goal", "目标"), 2, 6)
	})
}

func (a *App) addProjectDialog() {
	ui.DialogFor(a.adding, func(fleet int64, panel ui.Element) {
		name := a.t("Add a project", "添加项目")
		panel.Label(name).Style(s.Width(480), s.Gap(16))
		repos, goal := a.draft("project/repos"), a.draft("project/goal")
		busy := ui.NewSignal(false)
		ui.Text(name).Style(strong, s.FontSize(16))
		a.projectFields(repos, goal)
		ui.Row().Style(bar, s.Justify(s.End)).Children(func() {
			ui.Button(a.t("Cancel", "取消")).OnClick(func() { a.adding.Set(0) })
			ui.PrimaryButton(a.t("Add", "添加")).Disabled(func() bool { return busy.Get() || len(split(repos.Get())) == 0 }).OnClick(func() {
				busy.Set(true)
				slugs := split(repos.Peek())
				var p store.Project
				a.ask("project.new", map[string]any{"fleet": fleet, "name": nameOf(slugs), "goal": strings.TrimSpace(goal.Peek()), "connect": targets(slugs)}, &p, func(err error) {
					busy.Set(false)
					if err != nil {
						a.toast(err.Error(), true)
						return
					}
					repos.Set("")
					goal.Set("")
					a.adding.Set(0)
					a.Open(fmt.Sprintf("project/%d", p.ID))
				})
			})
		})
	})
}

func (a *App) addFleetDialog() {
	ui.Dialog(a.fleeting, func(panel ui.Element) {
		title := a.t("New fleet", "新建舰队")
		panel.Label(title).Style(s.Width(440), s.Gap(16))
		name, goal := ui.NewSignal(""), ui.NewSignal("")
		ui.Text(title).Style(strong, s.FontSize(16))
		field(a.t("Name", "名字"), "", func() { ui.TextInput(name).Label(a.t("Name", "名字")).Focus() })
		field(a.t("Goal", "目标"), "", func() { area(goal, a.t("Goal", "目标"), 2, 6) })
		ui.Row().Style(bar, s.Justify(s.End)).Children(func() {
			ui.Button(a.t("Cancel", "取消")).OnClick(func() { a.fleeting.Set(false) })
			ui.PrimaryButton(a.t("Create", "创建")).Disabled(func() bool { return strings.TrimSpace(name.Get()) == "" }).OnClick(func() {
				a.do("fleet.new", map[string]any{"name": strings.TrimSpace(name.Peek()), "goal": strings.TrimSpace(goal.Peek()), "language": a.Lang.Peek()}, func() { a.fleeting.Set(false) })
			})
		})
	})
}

// split reads repositories as people write them, links included.
func split(text string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(" ,，、\n\t", r) }) {
		f = strings.TrimPrefix(strings.TrimPrefix(f, "https://"), "github.com/")
		f = strings.TrimSuffix(strings.Trim(f, "/"), ".git")
		if parts := strings.Split(f, "/"); len(parts) >= 2 && parts[0] != "" && parts[1] != "" {
			out = append(out, parts[0]+"/"+parts[1])
		}
	}
	return out
}

func nameOf(slugs []string) string {
	if len(slugs) == 0 {
		return ""
	}
	return slugs[0][strings.LastIndex(slugs[0], "/")+1:]
}

func targets(slugs []string) []engine.Target {
	var out []engine.Target
	for _, x := range slugs {
		out = append(out, engine.Target{Plugin: "github", Target: x})
	}
	return out
}
