package desktop

import (
	"fmt"
	"reflect"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/saltbo/midwatch/internal/api"
	"github.com/saltbo/midwatch/internal/store"
)

func (a *App) settings() {
	scroll(func() {
		ui.Text(a.t("Settings", "设置")).Style(title)
		ui.Column().Style(card).Children(func() {
			ui.Text(a.t("This Mac", "这台 Mac")).Style(heading)
			a.checks()
		})
		ui.Column().Style(card, s.Gap(14)).Children(func() {
			lang := ui.NewSignal(a.Lang.Peek())
			setting(a.t("Language", "语言"), "", func() {
				ui.SelectNamed(lang, []string{"en", "zh"}, language).Label(a.t("Language", "语言")).Style(s.Width(150))
			})
			ui.Watch(lang.Get, func(v, _ string) { a.SaveLanguage(v); a.Lang.Set(v) })
			setting(a.t("Runs agents with", "用什么来跑智能体"), a.t("Sessions that run now stay where they are.", "正在跑的会话不受影响。"), func() {
				st := a.State.Peek()
				rt := ui.NewSignal(st.Runtime)
				ui.SelectNamed(rt, st.Runtimes, func(n string) string {
					if n == "claude" {
						return "Claude Code"
					}
					return provider(n)
				}).Label(a.t("Runs agents with", "用什么来跑智能体")).Style(s.Width(150))
				ui.Watch(rt.Get, func(v, _ string) { a.do("runtime.set", map[string]any{"name": v}, nil) })
			})
			a.atLogin()
		})
		fleets := look(a, func(st *api.State) []int64 { return ids(st.Fleets, func(f api.Fleet) int64 { return f.ID }) })
		ui.For(fleets, func(id int64) int64 { return id }, a.fleetSettings)
		ui.Row().Style(bar).Children(func() {
			ui.Button(a.t("New fleet…", "新建舰队…")).OnClick(func() { a.fleeting.Set(true) })
			ui.Text(a.t("A fleet is a captain with projects and a share of the quota of its own.", "一支舰队有自己的舰长、项目和额度。")).Style(muted)
		})
		ui.Text(func() string { return "Midwatch " + a.State.Get().Version }).Style(muted)
	})
}

func (a *App) atLogin() {
	on := ui.NewSignal(a.OpenAtLogin())
	setting(a.t("Open at login", "登录时打开"), a.t("The watch goes on either way. Notifications need the app.", "不打开也照样值守，但收通知需要这个应用开着。"), func() {
		ui.Switch(on, "").Label(a.t("Open at login", "登录时打开"))
	})
	ui.Watch(on.Get, func(v, _ bool) {
		if err := a.SetOpenAtLogin(v); err != nil {
			a.toast(err.Error(), true)
		}
	})
}

func language(l string) string {
	if l == "zh" {
		return "简体中文"
	}
	return "English"
}

// checks shows what Midwatch needs of this machine, and what is missing.
func (a *App) checks() {
	checks := look(a, func(st *api.State) []api.Check { return st.Checks })
	looking := ui.NewSignal(false)
	ui.For(checks, func(c api.Check) string { return c.Name }, func(c api.Check) {
		ui.Row().Style(s.Gap(10), s.Align(s.Start)).Children(func() {
			if c.Error == "" {
				ui.Icon(okIcon).Style(s.TextColor(s.Palette.Success), s.Width(16), s.Height(16))
			} else {
				ui.Icon(warnIcon).Style(s.TextColor(lantern), s.Width(16), s.Height(16))
			}
			ui.Column().Style(grow, s.Gap(2)).Children(func() {
				ui.Text(a.checkName(c.Name))
				if c.Error != "" {
					ui.Text(c.Error).Selectable().Style(muted)
				}
			})
		})
	})
	ui.Row().Style(bar).Children(func() {
		ui.Button(a.t("Look again", "重新检查")).Disabled(looking).OnClick(func() {
			looking.Set(true)
			var got []api.Check
			a.ask("check", nil, &got, func(err error) {
				looking.Set(false)
				if err != nil {
					a.toast(err.Error(), true)
					return
				}
				next := *a.State.Peek()
				next.Checks = got
				a.State.Set(&next)
			})
		})
	})
}

func (a *App) checkName(name string) string {
	switch name {
	case "github":
		return "GitHub"
	case "t3", "codex":
		return provider(name)
	case "claude":
		return "Claude Code"
	}
	return name
}

func (a *App) fleetSettings(id int64) {
	f := look(a, func(st *api.State) api.Fleet {
		f := fleetOf(st, id)
		f.Projects, f.Messages, f.Allotments = nil, nil, nil
		return f
	})
	now := f.Peek()
	name, goal, lang := ui.NewSignal(now.Name), ui.NewSignal(now.Goal), ui.NewSignal(now.Language)
	ui.Column().Style(card, s.Gap(14)).Children(func() {
		field(a.t("Fleet", "舰队"), "", func() { ui.TextInput(name).Label(a.t("Fleet", "舰队")) })
		field(a.t("Goal", "目标"), a.t("What the captain steers by, over all its projects.", "舰长照着它安排所有项目。"), func() { area(goal, a.t("Goal of the fleet", "舰队的目标"), 2, 8) })
		setting(a.t("The captain speaks", "舰长说"), "", func() {
			ui.SelectNamed(lang, []string{"en", "zh"}, language).Label(a.t("The captain speaks", "舰长说")).Style(s.Width(150))
		})
		ui.Row().Style(s.Justify(s.End)).Children(func() {
			ui.PrimaryButton(a.t("Save", "保存")).Disabled(func() bool {
				f := f.Get()
				return strings.TrimSpace(name.Get()) == "" || (name.Get() == f.Name && goal.Get() == f.Goal && lang.Get() == f.Language)
			}).OnClick(func() {
				next := f.Peek().Fleet
				next.Name, next.Goal, next.Language = strings.TrimSpace(name.Peek()), strings.TrimSpace(goal.Peek()), lang.Peek()
				a.do("fleet.set", next, func() { a.toast(a.t("Saved", "已保存"), false) })
			})
		})
		ui.Show(func() bool { return len(f.Get().Changes) > 0 }, func() {
			ui.Divider()
			ui.Text(a.t("What the captain changed about how it works", "舰长改过的打法")).Style(heading)
			ui.Dynamic(func() {
				for _, x := range f.Get().Changes {
					ui.Row().Style(bar).Children(func() {
						ui.Column().Style(grow, s.Gap(2)).Children(func() {
							ui.Text(x.Reason).Selectable()
							ui.Text(difference(x.Before, x.After) + " · " + a.when(x.Created)).Style(muted)
						})
						if x.Reverted {
							ui.Text(a.t("Taken back", "已撤回")).Style(muted)
						} else {
							ui.Button(a.t("Take back", "撤回")).OnClick(func() { a.do("tactics.revert", map[string]any{"id": x.ID}, nil) })
						}
					})
				}
			})
		})
	})
}

// difference says what changed between two tactics.
func difference(x, y store.Tactics) string {
	var out []string
	a, b := reflect.ValueOf(x), reflect.ValueOf(y)
	for i := range a.NumField() {
		if !reflect.DeepEqual(a.Field(i).Interface(), b.Field(i).Interface()) {
			out = append(out, fmt.Sprintf("%s: %v → %v", a.Type().Field(i).Tag.Get("json"), a.Field(i).Interface(), b.Field(i).Interface()))
		}
	}
	return strings.Join(out, ", ")
}
