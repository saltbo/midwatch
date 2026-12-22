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

// approvals is everything that waits for the user, of every project.
func (a *App) approvals() {
	waiting := look(a, func(st *api.State) []int64 {
		return ids(pending(st), func(x store.Approval) int64 { return x.ID })
	})
	stuck := look(a, stuckTasks)
	scroll(func() {
		ui.Text(a.t("Waiting for you", "等你决定")).Style(title)
		ui.Show(func() bool { return len(waiting.Get())+len(stuck.Get()) == 0 }, func() {
			empty(okIcon, a.t("Nothing waits for you", "没有事情等你"), a.t("Merges, releases and questions show up here.", "要合并、要发版、要问你的事都会出现在这里。"))
		})
		ui.For(waiting, func(id int64) int64 { return id }, a.approval)
		ui.Show(func() bool { return len(stuck.Get()) > 0 }, func() {
			ui.Text(a.t("Stuck, and in the captain's hands", "卡住了，舰长在处理")).Style(heading)
			a.taskList(stuck)
		})
	})
}

func stuckTasks(st *api.State) []int64 {
	var out []int64
	for _, f := range st.Fleets {
		for _, p := range f.Projects {
			for _, t := range p.Tasks {
				if t.Status == store.TaskBlocked {
					out = append(out, t.ID)
				}
			}
		}
	}
	return out
}

func (a *App) approval(id int64) {
	st := a.State.Peek()
	var x store.Approval
	for _, p := range pending(st) {
		if p.ID == id {
			x = p
		}
	}
	project := projectOf(st, x.ProjectID)
	c := ui.Current()
	answer := a.draft(fmt.Sprintf("approval/%d", id))
	busy := ui.NewSignal(false)
	asking := ui.NewSignal(false)
	decide := func(ok bool) {
		busy.Set(true)
		a.ask("decide", map[string]any{"id": id, "approve": ok, "answer": strings.TrimSpace(answer.Peek())}, nil, func(err error) {
			busy.Set(false)
			if err != nil {
				a.toast(err.Error(), true)
				return
			}
			answer.Set("")
		})
	}
	blank := func() bool { return strings.TrimSpace(answer.Get()) == "" }
	ui.Column().Style(card).Label(x.Title).Children(func() {
		ui.Row().Style(bar).Children(func() {
			ui.Badge(a.kind(x.Kind)).Style(s.Background(lantern), s.TextColor(s.Palette.Background))
			ui.Text(project.Name+" · "+a.when(x.Created)).Style(muted, grow)
			if x.TaskID != 0 {
				ui.Button(a.t("The task", "看任务")).OnClick(func() { a.task.Set(x.TaskID) })
			}
			if x.URL != "" {
				iconButton(a.t("Open on GitHub", "在 GitHub 上打开"), linkIcon, func() { c.OpenURL(x.URL) })
			}
		})
		ui.Text(x.Title).Selectable().Style(strong, s.FontSize(15))
		if x.Detail != "" {
			markdown.View(x.Detail, nil)
		}
		if x.Kind == store.ApproveAnswer {
			ui.Row().Style(s.Gap(8), s.Align(s.End)).Children(func() {
				area(answer, a.t("Your answer", "你的回答"), 1, 6).Placeholder(a.t("Your answer", "你的回答")).Style(grow)
				ui.PrimaryButton(a.t("Answer", "回答")).Disabled(func() bool { return busy.Get() || blank() }).OnClick(func() { decide(true) })
			})
			return
		}
		ui.Show(asking, func() {
			area(answer, a.t("Reason", "原因"), 2, 6).Placeholder(a.t("What is wrong with it?", "哪里不对？")).Focus()
			ui.Row().Style(bar, s.Justify(s.End)).Children(func() {
				ui.Button(a.t("Back", "返回")).OnClick(func() { asking.Set(false) })
				danger(a.t("Reject", "拒绝")).Disabled(func() bool { return busy.Get() || blank() }).OnClick(func() { decide(false) })
			})
		}, func() {
			ui.Row().Style(bar, s.Justify(s.End)).Children(func() {
				ui.Button(a.t("Reject…", "拒绝…")).Disabled(busy).OnClick(func() { asking.Set(true) })
				ui.PrimaryButton(a.t("Approve", "批准")).Disabled(busy).OnClick(func() { decide(true) })
			})
		})
	})
}
