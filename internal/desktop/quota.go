package desktop

import (
	"fmt"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/saltbo/midwatch/internal/api"
	"github.com/saltbo/midwatch/internal/store"
)

func (a *App) quota() {
	accounts := look(a, sortedProviders)
	scroll(func() {
		ui.Column().Style(s.Gap(4)).Children(func() {
			ui.Text(a.t("Quota", "额度")).Style(title)
			ui.Text(a.t("What your subscriptions have left, and how much of it each fleet may use.", "你的订阅还剩多少，以及每支舰队能用多少。")).Style(muted)
		})
		ui.Show(func() bool { return len(accounts.Get()) == 0 }, func() {
			empty(quotaIcon, a.t("Not read yet", "还没读到"), a.t("Sign in to Claude Code or Codex on this Mac.", "请先在这台 Mac 上登录 Claude Code 或 Codex。"))
		})
		ui.For(accounts, func(p string) string { return p }, a.account)
	})
}

func (a *App) account(name string) {
	acc := look(a, func(st *api.State) store.Account { return accountOf(st, name) })
	fleets := look(a, func(st *api.State) []int64 { return ids(st.Fleets, func(f api.Fleet) int64 { return f.ID }) })
	ui.Column().Style(card, s.Gap(14)).Children(func() {
		ui.Row().Style(bar).Children(func() {
			ui.Text(provider(name)).Style(strong, s.FontSize(15))
			ui.Text(func() string { return acc.Get().Plan }).Style(muted, grow)
			ui.Text(func() string { return a.t("Read ", "读取于 ") + a.when(acc.Get().Read) }).Style(muted)
		})
		ui.Show(func() bool { return acc.Get().Error != "" }, func() {
			ui.Text(func() string { return acc.Get().Error }).Selectable().Style(s.TextColor(s.Palette.Danger), s.FontSize(12))
		})
		windows := look(a, func(st *api.State) []string {
			var out []string
			for _, w := range accountOf(st, name).Windows {
				out = append(out, w.Name)
			}
			return out
		})
		ui.For(windows, func(w string) string { return w }, func(w string) {
			win := look(a, func(st *api.State) store.Window { x, _ := accountOf(st, name).Window(w); return x })
			ui.Column().Style(s.Gap(5)).Children(func() {
				ui.Row().Children(func() {
					ui.Text(a.span(w)).Style(grow)
					ui.Text(func() string {
						x := win.Get()
						return fmt.Sprintf(a.t("%.0f%% left, starts again %s", "还剩 %.0f%%，%s 重置"), 100-x.Used, a.when(x.Resets))
					}).Style(muted)
				})
				ui.Meter(func() float64 { return win.Get().Used }, 0, 100, &ui.MeterLevels{Warning: 80, Critical: 95, NormalColor: calm}).Label(a.span(w))
			})
		})
		ui.Show(func() bool { return acc.Get().Cards > 0 }, func() {
			ui.Text(func() string {
				x := acc.Get()
				out := fmt.Sprintf(a.t("Reset cards: %d", "重置卡：%d 张"), x.Cards)
				if x.CardExpires != "" {
					out += a.t(", the first expires ", "，最早一张过期时间：") + a.when(x.CardExpires)
				}
				return out + a.t(". The captain uses one when the work is worth it.", "。舰长觉得值得时会用。")
			}).Style(muted)
		})
		ui.Divider()
		setting(a.t("Kept for you", "给你自己留着"), a.t("Percent of the week no fleet touches.", "每周额度里，舰队都不能动的百分比。"), func() {
			a.percent(float64(acc.Peek().Reserve), a.t("Kept for you", "给你自己留着"), func(n int) {
				a.do("reserve.set", map[string]any{"provider": name, "reserve": n}, nil)
			})
		})
		ui.For(fleets, func(id int64) int64 { return id }, func(id int64) {
			f := look(a, func(st *api.State) api.Fleet { return fleetOf(st, id) })
			al := func(f api.Fleet) store.Allotment {
				for _, x := range f.Allotments {
					if x.Provider == name {
						return x
					}
				}
				return store.Allotment{Share: 100}
			}
			ui.Row().Style(s.Gap(16), s.Align(s.Center)).Children(func() {
				ui.Column().Style(grow, s.Gap(2)).Children(func() {
					ui.Text(func() string { return f.Get().Name })
					ui.Text(func() string {
						return fmt.Sprintf(a.t("Used about %.0f%% of the week so far", "这周大约用了 %.0f%%"), al(f.Get()).Spent)
					}).Style(muted)
				})
				a.percent(float64(al(f.Peek()).Share), f.Peek().Name, func(n int) {
					a.do("share.set", map[string]any{"fleet": id, "provider": name, "share": n}, nil)
				})
			})
		})
	})
}

func (a *App) span(window string) string {
	switch window {
	case "5h":
		return a.t("5 hours", "5 小时")
	case "7d":
		return a.t("Week", "一周")
	}
	return window
}

// percent edits a percentage, which is saved once the user stops changing it.
func (a *App) percent(v float64, name string, save func(int)) {
	n := ui.NewSignal(v)
	c := ui.Current()
	turn := 0
	ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
		ui.NumberInput(n, 0, 100, 5).Label(name).Style(s.Width(130))
		ui.Text("%").Style(muted)
	})
	ui.Watch(n.Get, func(v, _ float64) {
		turn++
		mine := turn
		c.After(700*time.Millisecond, func() {
			if mine == turn {
				save(int(v))
			}
		})
	})
}

func accountOf(st *api.State, provider string) store.Account {
	for _, x := range st.Accounts {
		if x.Provider == provider {
			return x
		}
	}
	return store.Account{}
}
