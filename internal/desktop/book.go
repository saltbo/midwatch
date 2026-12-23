package desktop

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/saltbo/midwatch/internal/api"
	"github.com/saltbo/midwatch/internal/engine"
	"github.com/saltbo/midwatch/internal/store"
)

// book is how a fleet works: all of it the captain's to change, and the
// user's to take back.
func (a *App) book(id int64) {
	tab := ui.NewSignal(0)
	scroll(func() {
		ui.Column().Style(s.Gap(4)).Children(func() {
			ui.Text(a.t("How it works", "工作方式")).Style(title)
			ui.Text(a.t("The captain writes all of this and changes it as it learns. To have it otherwise, tell the captain, or take a change back.", "这些都由舰长自己写、边干边改。想改哪里，跟舰长说一声，或者撤回它的改动。")).Style(muted)
		})
		ui.Tabs(tab, a.t("Handbook", "手册"), a.t("Decisions and lessons", "决定和经验"), a.t("Toolbox", "工具箱"), a.t("Numbers", "参数"), a.t("Changes", "改动记录"))
		ui.TabPanels(tab, func() { a.handbook(id) }, func() { a.records(id) }, func() { a.toolbox(id) }, func() { a.numbers(id) }, func() { a.changes(id) })
	})
}

func (a *App) reader(who string) string {
	switch who {
	case "captain":
		return a.t("for the captain", "给舰长")
	case "crew":
		return a.t("for the crew", "给船员")
	case "secretary":
		return a.t("for the secretary", "给秘书")
	}
	return a.t("for everyone", "给所有人")
}

func (a *App) handbook(id int64) {
	pages := look(a, func(st *api.State) []api.Page {
		ps := slices.Clone(fleetOf(st, id).Handbook)
		slices.SortStableFunc(ps, func(x, y api.Page) int { return strings.Compare(x.Object.Text("for"), y.Object.Text("for")) })
		return ps
	})
	ui.Column().Style(s.Gap(4), s.Width(s.Fill)).Children(func() {
		ui.For(pages, func(p api.Page) string { return fmt.Sprint(p.ID, "/", p.Rev) }, func(p api.Page) {
			open := ui.NewSignal(false)
			name := p.Object.Text("title")
			ui.Column().Style(s.Width(s.Fill)).Children(func() {
				ui.Row().Style(rowStyle, s.Cursor(s.CursorPointer), s.Width(s.Fill)).Label(name).OnClick(func() { open.Update(func(o bool) bool { return !o }) }).Children(func() {
					ui.Icon(openIcon).Style(s.Width(12), s.Height(12), s.TextColor(s.Palette.TextMuted), s.Rotate(func() float32 {
						if open.Get() {
							return 90
						}
						return 0
					}))
					ui.Text(name).Style(grow)
					who := a.reader(p.Object.Text("for"))
					if p.Project != "" {
						who = p.Project + " · " + who
					}
					ui.Text(who).Style(muted)
				})
				ui.Show(open, func() {
					ui.Column().Style(s.Padding(6, 12, 14, 34), s.Width(s.Fill)).Children(func() { markdown.View(p.Text, nil) })
				})
			})
		})
	})
}

func (a *App) records(id int64) {
	list := func(name, none string, of func(api.Fleet) []store.Object) {
		items := look(a, func(st *api.State) []store.Object { return of(fleetOf(st, id)) })
		projects := look(a, func(st *api.State) map[int64]string {
			out := map[int64]string{}
			for _, p := range fleetOf(st, id).Projects {
				out[p.ID] = p.Name
			}
			return out
		})
		ui.Column().Style(s.Gap(4), s.Width(s.Fill)).Children(func() {
			ui.Text(name).Style(heading)
			ui.Show(func() bool { return len(items.Get()) == 0 }, func() { ui.Text(none).Style(muted) })
			ui.For(items, func(o store.Object) int64 { return o.ID }, func(o store.Object) {
				ui.Column().Style(s.Gap(2), s.Padding(7, 0), s.Width(s.Fill)).Children(func() {
					ui.Text(o.Text("text")).Selectable()
					ui.Text(func() string {
						var parts []string
						if p := projects.Get()[o.ProjectID]; p != "" {
							parts = append(parts, p)
						}
						switch o.Text("by") {
						case "owner":
							parts = append(parts, a.t("yours", "你定的"))
						case "captain":
							parts = append(parts, a.t("the captain's", "舰长定的"))
						}
						return strings.Join(append(parts, a.when(o.Updated)), " · ")
					}).Style(muted)
				})
			})
		})
	}
	ui.Column().Style(s.Gap(20), s.Width(s.Fill)).Children(func() {
		list(a.t("Decisions", "决定"), a.t("None yet. What you decide in the chat is kept here, and only you can change it.", "还没有。你在对话里定下的事会记在这里，只有你能改。"), func(f api.Fleet) []store.Object { return f.Decisions })
		list(a.t("Lessons", "经验"), a.t("None yet. What agents learn the hard way gathers here.", "还没有。智能体踩过的坑会记在这里。"), func(f api.Fleet) []store.Object { return f.Lessons })
	})
}

func (a *App) toolbox(id int64) {
	commands := look(a, func(st *api.State) []string { return fleetOf(st, id).Commands })
	ui.Column().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
		ui.Text(a.t("Commands the captain wrote for this fleet, in one TypeScript code base with tests of its own.", "舰长给这支舰队写的命令，都在同一份 TypeScript 代码里，带测试。")).Style(muted)
		ui.Show(func() bool { return len(commands.Get()) == 0 }, func() {
			empty(jobsIcon, a.t("No commands yet", "还没有命令"), a.t("The captain writes one when it sees agents do the same thing by hand again and again.", "舰长发现大家反复手工做同一件事时，会把它写成命令。"))
		})
		ui.For(commands, func(c string) string { return c }, func(c string) {
			ui.Text("mw "+c).Selectable().Style(s.Font("Menlo"), s.FontSize(12))
		})
	})
}

// numbers are the settings, for reading.
func (a *App) numbers(id int64) {
	set := look(a, func(st *api.State) engine.Settings { return fleetOf(st, id).Settings })
	models := look(a, func(st *api.State) []engine.Record { return fleetOf(st, id).Models })
	many := func(list string) string {
		var out []string
		for _, m := range strings.Split(list, ",") {
			out = append(out, model(strings.TrimSpace(m)))
		}
		return strings.Join(out, a.t(", else ", "，没额度时用 "))
	}
	minutes := func(n int) string { return fmt.Sprintf(a.t("%d min", "%d 分钟"), n) }
	ui.Column().Style(s.Gap(14), s.Width(s.Fill)).Children(func() {
		for _, x := range []struct {
			name, hint string
			value      func(engine.Settings) string
		}{
			{a.t("Seats", "席位"), a.t("How many jobs are done at once.", "同时做几件事。"), func(x engine.Settings) string { return fmt.Sprint(x.Seats) }},
			{a.t("Low water", "补货线"), a.t("With fewer jobs than this in the queue, the captain is woken to plan more.", "排队的任务少于这个数，就叫舰长来安排。"), func(x engine.Settings) string { return fmt.Sprint(x.LowWater) }},
			{a.t("Results wait", "结果攒多久"), a.t("How long a finished job waits for others before the captain looks.", "做完的任务最多等多久，跟别的一起交给舰长看。"), func(x engine.Settings) string { return minutes(x.Ripen) }},
			{a.t("Rounds", "定期巡视"), a.t("The captain is woken this often in any case.", "再安静，隔这么久舰长也会起来看一遍。"), func(x engine.Settings) string { return minutes(x.Cycle) }},
			{a.t("Captain, in the chat", "舰长（跟你对话）"), "", func(x engine.Settings) string { return many(x.Chat) }},
			{a.t("Captain, at its mail", "舰长（处理信箱）"), "", func(x engine.Settings) string { return many(x.Office) }},
			{a.t("Crew", "船员"), a.t("For jobs the captain names no model for.", "舰长没指定模型时用。"), func(x engine.Settings) string { return many(x.Crew) }},
			{a.t("Secretary", "秘书"), a.t("Decides only whether to wake the captain now.", "只判断要不要现在叫醒舰长。"), func(x engine.Settings) string { return many(x.Secretary) }},
		} {
			setting(x.name, x.hint, func() {
				ui.Text(func() string { return x.value(set.Get()) }).Selectable().Style(s.MaxWidth(380), s.TextAlign(s.End))
			})
		}
		ui.Divider()
		ui.Text(a.t("How each model did", "各个模型干得怎么样")).Style(heading)
		used := ui.NewMemoFunc(func() []engine.Record {
			return slices.DeleteFunc(slices.Clone(models.Get()), func(m engine.Record) bool { return m.Done+m.Stuck+m.Running == 0 && m.GoodAt == "" })
		}, func(x, y []engine.Record) bool { return slices.Equal(x, y) })
		ui.Show(func() bool { return len(used.Get()) == 0 }, func() {
			ui.Text(a.t("No job was finished yet.", "还没有做完的任务。")).Style(muted)
		})
		ui.For(used, func(m engine.Record) string { return fmt.Sprint(m) }, func(m engine.Record) {
			ui.Column().Style(s.Gap(2)).Children(func() {
				ui.Text(model(m.Model))
				line := fmt.Sprintf(a.t("%d done, %d stuck, %d running", "做完 %d，卡住 %d，正在做 %d"), m.Done, m.Stuck, m.Running)
				if m.GoodAt != "" {
					line += " · " + plain(m.GoodAt, 200)
				}
				ui.Text(line).Style(muted)
			})
		})
	})
}

func (a *App) changes(id int64) {
	changes := look(a, func(st *api.State) []api.Change { return fleetOf(st, id).Changes })
	ui.Column().Style(s.Gap(4), s.Width(s.Fill)).Children(func() {
		ui.Show(func() bool { return len(changes.Get()) == 0 }, func() {
			empty(bookIcon, a.t("Nothing changed yet", "还没有改动"), a.t("When the captain changes how it works, what and why is listed here.", "舰长改了工作方式，改了什么、为什么改，都会列在这里。"))
		})
		ui.For(changes, func(x api.Change) string { return fmt.Sprint(x.ID, "/", x.Now) }, func(x api.Change) {
			ui.Row().Style(rowStyle, s.Width(s.Fill)).Children(func() {
				ui.Column().Style(grow, s.Gap(2)).Children(func() {
					what := a.changed(x)
					ui.Text(what)
					line := a.t("The captain", "舰长")
					if x.Actor == "owner" {
						line = a.t("You", "你")
					}
					line += " · " + a.when(x.At)
					if x.Note != "" {
						line += " · " + x.Note
					}
					ui.Text(line).Selectable().Style(muted)
				})
				if x.Rev == x.Now && x.Rev > 1 {
					ui.Button(a.t("Take back", "撤回")).OnClick(func() {
						a.do("revert", map[string]any{"fleet": id, "id": x.ObjectID, "rev": x.Rev - 1}, nil)
					})
				}
			})
		})
	})
}

func (a *App) changed(x api.Change) string {
	switch x.Type {
	case "core/handbook":
		return a.t("Handbook: ", "手册：") + x.Key
	case "core/toolbox":
		return a.t("A new version of the toolbox", "工具箱新版本")
	}
	var parts []string
	for k, v := range x.Patch {
		parts = append(parts, fmt.Sprintf("%s = %v", k, v))
	}
	slices.Sort(parts)
	return a.t("Settings: ", "设置：") + strings.Join(parts, ", ")
}
