package desktop

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/saltbo/midwatch/internal/api"
	"github.com/saltbo/midwatch/internal/store"
)

// chat is the conversation with a captain.
func (a *App) chat(id int64) {
	f := look(a, func(st *api.State) api.Fleet {
		f := fleetOf(st, id)
		f.Projects, f.Messages = nil, nil
		return f
	})
	messages := look(a, func(st *api.State) []store.Message { return fleetOf(st, id).Messages })
	c := ui.Current()
	var list *ui.ListElement[store.Message, int64]
	ui.Row().Style(bar, s.Padding(0, 28, 12, 28), s.Width(s.Fill)).Children(func() {
		ui.Column().Style(grow, s.Gap(2)).Children(func() {
			ui.Text(func() string { return f.Get().Name }).Style(title)
			ui.Text(func() string {
				if g := f.Get().Goal; g != "" {
					return g
				}
				return a.t("Tell the captain what to aim for, and what never to touch.", "告诉舰长目标是什么、哪些不能碰。")
			}).Style(muted, s.MaxLines(1))
		})
		ui.Show(func() bool { return f.Get().Link != "" && a.State.Get().Runtime == "t3" }, func() {
			iconButton(a.t("Open in T3 Code", "在 T3 Code 里打开"), linkIcon, func() { c.OpenURL(f.Peek().Link) })
		})
		ui.Dynamic(func() {
			paused := f.Get().Paused
			label, i := a.t("Pause the fleet", "暂停舰队"), pauseIcon
			if paused {
				label, i = a.t("Resume the fleet", "继续"), playIcon
			}
			iconButton(label, i, func() {
				next := f.Peek().Fleet
				next.Paused = !paused
				a.do("fleet.set", next, nil)
			})
		})
	})
	ui.Show(func() bool { return f.Get().Paused }, func() {
		ui.Row().Style(bar, s.Padding(0, 28, 8, 28)).Children(func() {
			ui.Icon(pauseIcon).Style(s.TextColor(lantern))
			ui.Text(a.t("Paused: no new work starts, and what runs may finish. The captain still answers.", "已暂停：不再开始新工作，正在做的会做完。舰长仍会回复你。")).Style(muted)
		})
	})
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		list = ui.List(messages, func(m store.Message) int64 { return m.ID }, func(m store.Message, _ ui.ListRow) { a.message(m) }).
			RowStyle(s.Of(s.Padding(7, 28)))
		list.Style(s.Grow(1)).Label(a.t("Conversation", "对话"))
	})
	end := func() {
		if n := len(messages.Peek()); n > 0 && list.Valid() {
			list.ScrollTo(n-1, s.End)
		}
	}
	c.After(0, end)
	ui.Watch(func() int64 {
		if ms := messages.Get(); len(ms) > 0 {
			return ms[len(ms)-1].ID
		}
		return 0
	}, func(int64, int64) { c.After(0, end) })
	ui.Show(func() bool { return f.Get().Busy }, func() {
		ui.Row().Style(bar, s.Padding(4, 28)).Children(func() {
			ui.Spinner().Style(s.Width(14), s.Height(14))
			ui.Text(a.t("The captain is thinking…", "舰长在想…")).Style(muted)
		})
	})
	draft := a.draft(fmt.Sprintf("chat/%d", id))
	send := func() {
		text := strings.TrimSpace(draft.Peek())
		if text == "" {
			return
		}
		draft.Set("")
		a.ask("say", map[string]any{"fleet": id, "text": text}, nil, func(err error) {
			if err != nil {
				a.toast(err.Error(), true)
				if draft.Peek() == "" {
					draft.Set(text)
				}
			}
		})
	}
	ui.Row().Style(s.Gap(8), s.Align(s.End), s.Padding(8, 28, 20, 28), s.Width(s.Fill)).Children(func() {
		in := area(draft, a.t("Message the captain", "跟舰长说点什么"), 1, 8).Placeholder(a.t("Message the captain", "跟舰长说点什么")).OnTextKey(func(k ui.TextKey) bool {
			if k.Key != ui.KeyEnter || k.Mods != 0 {
				return false
			}
			send()
			return true
		})
		in.Style(grow)
		in.Focus()
		ui.PrimaryButton("").Label(a.t("Send", "发送")).Disabled(func() bool { return strings.TrimSpace(draft.Get()) == "" }).OnClick(send).Children(func() { ui.Icon(sendIcon) })
	})
}

func (a *App) message(m store.Message) {
	switch m.Role {
	case store.RoleUser:
		ui.Row().Style(s.Justify(s.End), s.Width(s.Fill)).Children(func() {
			ui.Column().Style(s.Gap(3), s.Align(s.End), s.MaxWidth(560)).Children(func() {
				ui.Text(m.Text).Selectable().Style(s.Padding(8, 12), s.Radius(14), s.Background(s.Palette.Accent), s.TextColor(s.Palette.AccentText))
				if !m.Sent {
					ui.Text(a.t("Waits until the captain is free", "等舰长忙完就送到")).Style(muted)
				}
			})
		})
	case store.RoleCaptain:
		ui.Column().Style(s.Width(s.Fill), s.MaxWidth(760)).Children(func() { markdown.View(m.Text, nil) })
	default:
		// What Midwatch told the captain: there to look up, not to read.
		open := ui.NewSignal(false)
		ui.Column().Style(s.Width(s.Fill), s.MaxWidth(760), s.Gap(6)).Children(func() {
			ui.Row().Style(bar, s.Cursor(s.CursorPointer)).Label(a.t("What the captain was told", "舰长收到的消息")).OnClick(func() { open.Update(func(o bool) bool { return !o }) }).Children(func() {
				ui.Icon(openIcon).Style(s.Width(12), s.Height(12), s.TextColor(s.Palette.TextMuted), s.Rotate(func() float32 {
					if open.Get() {
						return 90
					}
					return 0
				}))
				ui.Text(plain(m.Text, 110)).Style(muted, s.MaxLines(1), grow)
			})
			ui.Show(open, func() {
				ui.Text(m.Text).Selectable().Style(muted, s.Padding(0, 0, 0, 20))
			})
		})
	}
}
