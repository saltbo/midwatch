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

func openMail(st *api.State) int {
	n := 0
	for _, f := range st.Fleets {
		for _, m := range f.Mail {
			if m.State == store.MailOpen {
				n++
			}
		}
	}
	return n
}

// mail shows what came in for the captains, and what they made of it.
func (a *App) mail() {
	groups := []struct {
		name string
		in   func(api.Mail) bool
	}{
		{a.t("Urgent: the captain is woken for these", "急件：会立刻叫醒舰长"), func(m api.Mail) bool { return m.State == store.MailOpen && m.Until == "" && m.Urgent }},
		{a.t("For the captain's next round", "不急：等舰长下次处理"), func(m api.Mail) bool { return m.State == store.MailOpen && m.Until == "" && !m.Urgent }},
		{a.t("Put off", "舰长推迟了"), func(m api.Mail) bool { return m.State == store.MailOpen && m.Until != "" }},
		{a.t("Dealt with", "已处理"), func(m api.Mail) bool { return m.State == store.MailDone }},
	}
	all := look(a, func(st *api.State) map[int64]api.Mail {
		out := map[int64]api.Mail{}
		for _, f := range st.Fleets {
			for _, m := range f.Mail {
				out[m.ID] = m
			}
		}
		return out
	})
	scroll(func() {
		ui.Column().Style(s.Gap(4)).Children(func() {
			ui.Text(a.t("Mailbox", "信箱")).Style(title)
			ui.Text(a.t("What happened outside and what crews reported. A small model decides only whether to wake the captain; the captain reads all of it.", "外面发生的事和船员的汇报都在这里。小模型只判断要不要现在叫醒舰长，每一封舰长都会看。")).Style(muted)
		})
		ui.Show(func() bool { return len(all.Get()) == 0 }, func() {
			empty(mailIcon, a.t("No mail", "没有邮件"), a.t("New issues, comments, failed checks and finished jobs arrive here.", "新 issue、评论、失败的检查、做完的任务都会送到这里。"))
		})
		for _, g := range groups {
			mails := look(a, func(st *api.State) []int64 {
				var out []int64
				for _, f := range st.Fleets {
					for _, m := range f.Mail {
						if g.in(m) {
							out = append(out, m.ID)
						}
					}
				}
				return out
			})
			ui.Show(func() bool { return len(mails.Get()) > 0 }, func() {
				ui.Column().Style(s.Gap(2), s.Width(s.Fill)).Children(func() {
					ui.Text(g.name).Style(heading, s.Padding(0, 0, 4, 0))
					ui.For(mails, func(id int64) int64 { return id }, func(id int64) {
						m := ui.NewMemoFunc(func() api.Mail { return all.Get()[id] }, func(x, y api.Mail) bool { return reflect.DeepEqual(x, y) })
						subject := look(a, func(st *api.State) string { return a.subject(st, m.Get()) })
						a.mailRow(m, subject)
					})
				})
			})
		}
	})
}

func (a *App) mailRow(m *ui.Memo[api.Mail], subject *ui.Memo[string]) {
	c := ui.Current()
	open := func() {
		switch m := m.Peek(); {
		case m.JobID != nil:
			a.job.Set(*m.JobID)
		case m.URL != "":
			c.OpenURL(m.URL)
		}
	}
	ui.Row().Style(rowStyle, s.Cursor(s.CursorPointer), s.Width(s.Fill)).Label(subject.Get).OnClick(open).Children(func() {
		ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(func() s.Color {
			switch m := m.Get(); {
			case m.State == store.MailDone:
				return s.Palette.Success
			case m.Urgent:
				return lantern
			}
			return s.Palette.TextMuted
		}))
		ui.Column().Style(grow, s.Gap(2)).Children(func() {
			ui.Text(subject).Style(s.MaxLines(1))
			ui.Text(func() string {
				m := m.Get()
				parts := []string{a.when(m.Updated)}
				if m.Project != "" {
					parts = append([]string{m.Project}, parts...)
				}
				if m.State == store.MailOpen && m.ToRev-m.FromRev > 1 {
					parts = append(parts, fmt.Sprintf(a.t("%d changes", "%d 处变化"), m.ToRev-m.FromRev))
				}
				switch {
				case m.Outcome != "":
					parts = append(parts, plain(a.own(m.Outcome), 160))
				case m.Until != "":
					parts = append(parts, a.t("until ", "推迟到 ")+a.when(m.Until))
				case m.Why != "":
					parts = append(parts, plain(a.own(m.Why), 160))
				}
				return strings.Join(parts, " · ")
			}).Style(muted, s.MaxLines(2))
		})
	})
}
