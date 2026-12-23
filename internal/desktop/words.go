package desktop

import (
	"fmt"
	"strings"
	"time"

	"github.com/saltbo/midwatch/internal/api"
	"github.com/saltbo/midwatch/internal/engine"
	"github.com/saltbo/midwatch/internal/runtime"
	"github.com/saltbo/midwatch/internal/store"
)

// The core keeps the words agents read, in English. What the user reads is
// made here, from what a thing is and how it stands.

// subject says what a mail is about. A kind of thing that is not known here
// keeps the subject it came with.
func (a *App) subject(st *api.State, m api.Mail) string {
	if r := m.Report; r != nil && m.JobID != nil {
		if r.Status == store.JobDone {
			return fmt.Sprintf(a.t("Job #%d is done: %s", "任务 #%d 做完了：%s"), *m.JobID, r.Title)
		}
		return fmt.Sprintf(a.t("Job #%d is stuck: %s", "任务 #%d 卡住了：%s"), *m.JobID, r.Title)
	}
	if m.Object == nil {
		return m.Subject
	}
	o, x := *m.Object, store.Entry{}
	if m.Entry != nil {
		x = *m.Entry
	}
	switch o.Type {
	case "github/issue", "github/pull":
		if s := a.thread(st, m, o, x); s != "" {
			return s
		}
	case "github/workflow":
		if x.Event == "failed" {
			on := o.Text("name")
			for _, c := range projectOf(st, m.ProjectID).Connections {
				if c.Trunk != "" && strings.HasPrefix(o.Key, c.Key("")) {
					return fmt.Sprintf(a.t("%s fails on %s: %s", "%s 在 %s 上没通过：%s"), on, c.Trunk, o.Text("commit_title"))
				}
			}
			return fmt.Sprintf(a.t("%s fails: %s", "%s 没通过：%s"), on, o.Text("commit_title"))
		}
	case "github/release":
		name := o.Text("tag")
		if n := o.Text("name"); n != "" && n != name {
			name += " " + n
		}
		return a.t("Released: ", "发布了新版本：") + name
	case "core/quota":
		if x.Event == "shifted" && x.Payload["change"] != nil {
			return a.quotaSubject(provider(o.Text("provider")), x.Payload)
		}
		// Older quota mail contains only the English news sentence.
		return a.t(m.Subject, provider(o.Text("provider"))+" 的额度有变化")
	case "core/suggestion":
		text := plain(o.Text("text"), 100)
		if n := o.Int("job"); n != 0 {
			return fmt.Sprintf(a.t("A suggestion from job #%d: %s", "任务 #%d 的建议：%s"), n, text)
		}
		return a.t("A suggestion: ", "建议：") + text
	}
	return m.Subject
}

func (a *App) quotaSubject(p string, d map[string]any) string {
	change, _ := d["change"].(string)
	window, _ := d["window"].(string)
	used, _ := d["used"].(float64)
	reset, _ := d["resets"].(string)
	when := reset
	if t, err := time.Parse(time.RFC3339, reset); err == nil {
		when = t.Local().Format("Jan 2 15:04")
	}
	name := provider(p)
	if window != "" {
		label := map[string][2]string{"7d": {"week", "周"}, "5h": {"5-hour", "5 小时"}}[window]
		if label[0] == "" {
			label = [2]string{window, window}
		}
		switch change {
		case "plan":
			plan, _ := d["plan"].(string)
			return fmt.Sprintf(a.t("%s's plan changed to %s: %s%% used, next reset %s", "%s 的套餐变了：%s，已用 %.0f%%，下次重置 %s"), name, plan, used, when)
		case "cards":
			cards, _ := d["cards"].(float64)
			return fmt.Sprintf(a.t("%s has %d reset cards: %.0f%% used, next reset %s", "%s 多了 %d 张重置卡：已用 %.0f%%，下次重置 %s"), name, int(cards), used, when)
		case "early_reset":
			from, _ := d["from_used"].(float64)
			return fmt.Sprintf(a.t("%s's %s limit reset early: %.0f%% used, next reset %s (was %.0f%%)", "%s 的%s额度提前重置：已用 %.0f%%，下次重置 %s（原来 %.0f%%）"), name, label[0], used, when, from)
		case "reset":
			return fmt.Sprintf(a.t("%s's %s limit started again: %.0f%% used, next reset %s", "%s 的%s额度到期重新开始：已用 %.0f%%，下次重置 %s"), name, label[0], used, when)
		case "reset_time":
			return fmt.Sprintf(a.t("%s's %s limit reset time changed: %.0f%% used, next reset %s", "%s 的%s额度重置时间变了：已用 %.0f%%，下次重置 %s"), name, label[0], used, when)
		case "nearly_used":
			return fmt.Sprintf(a.t("%s's %s limit is nearly used up: %.0f%% used, next reset %s", "%s 的%s额度快用完：已用 %.0f%%，下次重置 %s"), name, label[0], used, when)
		}
	}
	switch change {
	case "plan":
		plan, _ := d["plan"].(string)
		return fmt.Sprintf(a.t("%s's plan changed to %s", "%s 的套餐变了：%s"), name, plan)
	case "cards":
		cards, _ := d["cards"].(float64)
		return fmt.Sprintf(a.t("%s has %d reset cards", "%s 多了 %d 张重置卡"), name, int(cards))
	}
	return a.t(p+" quota changed", name+" 的额度有变化")
}

// thread says what happened to an issue or a pull request, or nothing when it
// does not know the event.
func (a *App) thread(st *api.State, m api.Mail, o store.Object, x store.Entry) string {
	en, zh := "issue", "issue"
	if o.Type == "github/pull" {
		en, zh = "pull request", "PR"
	}
	name := fmt.Sprintf("#%d %s", o.Int("number"), o.Text("title"))
	who, _ := x.Payload["author"].(string)
	switch x.Event {
	case "opened":
		if already(st, m, o) {
			return a.t("Open "+en+" ", "已有的 "+zh+" ") + name
		}
		return a.t("New "+en+" ", "新 "+zh+" ") + name
	case "reopened":
		return a.t("Reopened: ", "重新打开了 ") + name
	case "edited":
		return a.t("Edited: ", "内容有改动：") + name
	case "pushed":
		return a.t("New commits on ", "有新的提交：") + name
	case "commented":
		return fmt.Sprintf(a.t("%s commented on %s", "%s 评论了 %s"), who, name)
	case "reviewed":
		verdict, _ := x.Payload["verdict"].(string)
		switch verdict {
		case "APPROVED":
			return fmt.Sprintf(a.t("%s approved %s", "%s 评审通过了 %s"), who, name)
		case "CHANGES_REQUESTED":
			return fmt.Sprintf(a.t("%s asked for changes to %s", "%s 评审后要求修改 %s"), who, name)
		}
		return fmt.Sprintf(a.t("%s reviewed %s", "%s 评审了 %s"), who, name)
	}
	return ""
}

// already reports whether something was open before the watch over it began.
func already(st *api.State, m api.Mail, o store.Object) bool {
	if why, _ := engine.Said(m.Why); why == engine.Before {
		return true
	}
	// The reason can have made way for a later one.
	opened, err1 := time.Parse(time.RFC3339, o.Text("opened"))
	began, err2 := time.Parse(time.RFC3339, projectOf(st, m.ProjectID).Created)
	return err1 == nil && err2 == nil && opened.Before(began)
}

// own says a reason the core gave in the user's language, and leaves what
// anybody else wrote as it is.
func (a *App) own(text string) string {
	why, rest := engine.Said(text)
	switch why {
	case engine.Before:
		return a.t("It was there before the watch began", "接手之前就有的")
	case engine.Unsaid:
		return a.t("The small model could not judge it, so it counts as urgent", "小模型没能判断，先当急件处理")
	case engine.Silent:
		return a.t("The small model said nothing of it, so it counts as urgent", "小模型漏掉了这一封，先当急件处理")
	case engine.Unstarted:
		return a.t("Could not be started, and is tried again: ", "没能启动，会再试：") + a.own(rest)
	case engine.NoSession:
		return a.t("No session could be started for it: ", "一直没能为它启动会话：") + a.own(rest)
	case engine.BrokeOff:
		return a.t("Its session broke off for good: ", "它的会话中断了，没能恢复：") + rest
	case engine.Unreported:
		return a.t("Its session ended again and again without saying how the job stands. Its last words:", "它的会话几次结束都没说任务做得怎样。最后说的是：") + "\n\n" + rest
	case engine.Stopped:
		return a.t("Midwatch stopped while it was starting", "启动到一半时 Midwatch 停了")
	case engine.Left:
		return a.t("it left the queue", "它已经不在队列里了")
	case engine.Requeued:
		return a.t("The job is back in the queue", "任务已重新排队")
	case engine.Cancelled:
		return a.t("The job was given up", "任务已放弃")
	}
	return text
}

// note says what a job waits for.
func (a *App) note(j api.Job) string {
	switch {
	case !j.Open():
		return ""
	case len(j.Waits) > 0:
		return a.waits(j.Waits)
	case j.Status == store.JobQueued:
		// Only the core writes on a job in the queue. What it wrote of the
		// waits is out of date once there are none.
		if why, _ := engine.Said(j.Note); why == "" {
			return ""
		}
	}
	return a.own(j.Note)
}

func (a *App) waits(ws []engine.Wait) string {
	var jobs, quota []string
	passes := true // it is only a matter of time
	for _, w := range ws {
		name := provider(w.Provider)
		switch w.For {
		case engine.WaitJob:
			jobs = append(jobs, fmt.Sprintf(a.t("#%d (%s)", "#%d（%s）"), w.Job, strings.ToLower(a.status(w.Status))))
		case engine.WaitProvider:
			passes = false
			quota = append(quota, fmt.Sprintf(a.t("%s does not have %s", "%s 里没有 %s"), a.checkName(w.Runtime), name))
		case engine.WaitHours:
			quota = append(quota, fmt.Sprintf(a.t("%s's 5-hour limit is %.0f%% used", "%s 的 5 小时额度已用 %.0f%%"), name, w.Used))
		case engine.WaitWeek:
			quota = append(quota, fmt.Sprintf(a.t("%s's week is %.0f%% used, and %d%% is kept for you", "%s 的周额度已用 %.0f%%，其中 %d%% 给你留着"), name, w.Used, w.Share))
		case engine.WaitBarred:
			passes = false
			quota = append(quota, fmt.Sprintf(a.t("this fleet may not use %s", "这支舰队不能用 %s"), name))
		case engine.WaitShare:
			quota = append(quota, fmt.Sprintf(a.t("this fleet used its %d%% of %s's week", "这支舰队用完了自己的 %d%% %s 周额度"), w.Share, name))
		}
	}
	if len(jobs) > 0 {
		return a.t("waits for job ", "在等任务 ") + strings.Join(jobs, a.t(", ", "、"))
	}
	why := strings.Join(quota, a.t("; ", "；"))
	if passes {
		return a.t("waits for quota: ", "在等额度：") + why
	}
	return a.t("no model can be used: ", "没有能用的模型：") + why
}

// lacking says what is wrong with something Midwatch needs, and what to do.
// What a program itself complained of is shown as it is.
func (a *App) lacking(c api.Check) string {
	switch c.Name + " " + c.Lack {
	case "github " + runtime.NotInstalled:
		return a.t("The GitHub command line (gh) is not installed. In Terminal, run brew install gh, then gh auth login.",
			"没有安装 GitHub 命令行工具（gh）。在终端里运行 brew install gh 安装，再运行 gh auth login 登录。")
	case "github " + runtime.NotSignedIn:
		return a.t("GitHub is not signed in. In Terminal, run gh auth login.", "还没有登录 GitHub。在终端里运行 gh auth login 登录。")
	case "t3 " + runtime.NotInstalled:
		return a.t("T3 Code is not installed: there is no t3 command. Get it from https://t3.codes and open it.",
			"没有安装 T3 Code：找不到 t3 命令。从 https://t3.codes 安装，然后打开它。")
	case "t3 " + runtime.NotRunning:
		return a.t("T3 Code is not running. Open it.", "T3 Code 没有运行。请打开它。")
	case "t3 " + runtime.NotReady:
		return a.t("T3 Code is still starting. Look again in a moment.", "T3 Code 还在启动，稍等一下再重新检查。")
	case "claude " + runtime.NotInstalled:
		return a.t("Claude Code is not installed: there is no claude command. Get it from https://claude.com/claude-code.",
			"没有安装 Claude Code：找不到 claude 命令。从 https://claude.com/claude-code 安装。")
	case "claude " + runtime.NotSignedIn:
		return a.t("Claude Code is not signed in. In Terminal, run claude auth login.", "还没有登录 Claude Code。在终端里运行 claude auth login 登录。")
	}
	return c.Error
}
