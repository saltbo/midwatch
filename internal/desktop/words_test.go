package desktop

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/saltbo/midwatch/internal/api"
	"github.com/saltbo/midwatch/internal/engine"
	"github.com/saltbo/midwatch/internal/runtime"
	"github.com/saltbo/midwatch/internal/store"
)

// letters are the kinds of mail there are, each with its two subjects.
func letters() (ms []api.Mail, en, zh []string) {
	add := func(m api.Mail, e, z string) {
		m.ID, m.ProjectID, m.State, m.Updated = int64(100+len(ms)), 1, store.MailOpen, ago(time.Minute)
		if m.JobID == nil {
			m.ObjectID = &m.ID
		}
		ms, en, zh = append(ms, m), append(en, e), append(zh, z)
	}
	thing := func(typ string, data map[string]any) *store.Object {
		return &store.Object{Type: typ, Key: "saltbo/zpan#x", Data: data}
	}
	pull := thing("github/pull", map[string]any{"number": 8.0, "title": "Fix the crash"})
	said := func(what, author, verdict string) *store.Entry {
		return event(what, map[string]any{"author": author, "verdict": verdict})
	}
	job := int64(5)
	about := func(o *store.Object, x *store.Entry) api.Mail { return api.Mail{Object: o, Entry: x} }

	add(api.Mail{Mail: store.Mail{JobID: &job}, Report: &api.Report{Title: "Mend it", Status: store.JobDone}}, "Job #5 is done: Mend it", "任务 #5 做完了：Mend it")
	add(api.Mail{Mail: store.Mail{JobID: &job}, Report: &api.Report{Title: "Mend it", Status: store.JobStuck}}, "Job #5 is stuck: Mend it", "任务 #5 卡住了：Mend it")
	add(about(issue(7, "It crashes"), event("opened", nil)), "New issue #7 It crashes", "新 issue #7 It crashes")
	was := about(issue(7, "It crashes"), event("opened", nil))
	was.Why = "it was there before you were"
	add(was, "Open issue #7 It crashes", "已有的 issue #7 It crashes")
	add(about(pull, event("opened", nil)), "New pull request #8 Fix the crash", "新 PR #8 Fix the crash")
	add(about(issue(7, "It crashes"), said("commented", "ann", "")), "ann commented on #7 It crashes", "ann 评论了 #7 It crashes")
	add(about(pull, said("reviewed", "bob", "APPROVED")), "bob approved #8 Fix the crash", "bob 评审通过了 #8 Fix the crash")
	add(about(pull, said("reviewed", "bob", "CHANGES_REQUESTED")), "bob asked for changes to #8 Fix the crash", "bob 评审后要求修改 #8 Fix the crash")
	add(about(pull, said("reviewed", "bob", "COMMENTED")), "bob reviewed #8 Fix the crash", "bob 评审了 #8 Fix the crash")
	add(about(pull, event("pushed", nil)), "New commits on #8 Fix the crash", "有新的提交：#8 Fix the crash")
	add(about(issue(7, "It crashes"), event("edited", nil)), "Edited: #7 It crashes", "内容有改动：#7 It crashes")
	add(about(issue(7, "It crashes"), event("reopened", nil)), "Reopened: #7 It crashes", "重新打开了 #7 It crashes")
	add(about(thing("github/release", map[string]any{"tag": "v2.9", "name": "Autumn"}), event("", nil)), "Released: v2.9 Autumn", "发布了新版本：v2.9 Autumn")
	add(about(thing("github/workflow", map[string]any{"name": "CI", "commit_title": "feat: x"}), event("failed", nil)), "CI fails on main: feat: x", "CI 在 main 上没通过：feat: x")
	add(about(thing("core/suggestion", map[string]any{"text": "Cache it", "job": 5.0}), event("", nil)), "A suggestion from job #5: Cache it", "任务 #5 的建议：Cache it")
	quota := about(thing("core/quota", map[string]any{"provider": "claude"}), event("shifted", nil))
	quota.Subject = "Claude's 7d limit is 83% used."
	add(quota, "Claude's 7d limit is 83% used.", "Claude 的额度有变化")
	return ms, en, zh
}

// The mail that is in the list already follows the language, too.
func TestMailInBothLanguages(t *testing.T) {
	st := scene()
	ms, en, zh := letters()
	st.Fleets[0].Mail = ms
	st.Fleets[0].Projects[0].Connections[0].Trunk = "main"
	a, _, tt := open(t, st)
	a.Open("mail")
	for _, x := range []struct {
		lang  string
		want  []string
		never string
	}{{"zh", append(zh, "接手之前就有的"), "before you were"}, {"en", append(en, "It was there before the watch began"), "接手"}, {"zh", zh, "It was there"}} {
		a.Lang.Set(x.lang)
		tt.Advance(time.Second)
		all := strings.Join(tt.Texts(), "|")
		for _, w := range x.want {
			if !strings.Contains(all, w) {
				t.Errorf("%s does not show %q: %q", x.lang, w, tt.Texts())
			}
		}
		if strings.Contains(all, x.never) {
			t.Errorf("%s shows %q", x.lang, x.never)
		}
		shoot(t, tt, "mail-kinds-"+x.lang)
	}
}

// Mail that says less than expected shows what it was sent with.
func TestStrangeMail(t *testing.T) {
	a := New(nil, "zh")
	id := int64(1)
	for name, m := range map[string]api.Mail{
		"a core of before": {}, "another plugin's": {Object: &store.Object{Type: "forge/bug"}},
		"no entry": {Object: issue(1, "x")}, "an unknown event": {Object: issue(1, "x"), Entry: event("moved", nil)},
		"a job without its report": {Mail: store.Mail{JobID: &id}},
	} {
		m.Subject = "as it came"
		if got := a.subject(&api.State{}, m); got != "as it came" {
			t.Errorf("%s: %q", name, got)
		}
	}
	if got := a.subject(&api.State{}, api.Mail{Object: &store.Object{Type: "github/issue"}, Entry: event("commented", nil)}); got == "" {
		t.Error("nothing is shown")
	}
}

func TestQuotaSubjectsUseStructuredChanges(t *testing.T) {
	a := New(nil, "zh")
	base := func(change string) api.Mail {
		return api.Mail{Subject: "old English news", Object: &store.Object{Type: "core/quota", Data: map[string]any{"provider": "claude"}}, Entry: &store.Entry{Event: "shifted", Payload: map[string]any{
			"change": change, "window": "7d", "used": 83.0, "resets": "2026-12-24T15:00:00Z", "plan": "Pro", "cards": 2.0,
		}}}
	}
	for change, want := range map[string]string{"early_reset": "提前重置", "reset": "到期重新开始", "reset_time": "重置时间变了", "nearly_used": "快用完", "plan": "套餐变了", "cards": "重置卡"} {
		if got := a.subject(&api.State{}, base(change)); !strings.Contains(got, want) || !strings.Contains(got, "83%") || !strings.Contains(got, "下次重置") {
			t.Errorf("%s: %q", change, got)
		}
	}
}

// What was open before the watch began is told from what is new, also when the
// mail has another reason by now.
func TestAlready(t *testing.T) {
	st := scene()
	st.Fleets[0].Projects[0].Created = ago(24 * time.Hour)
	a := New(nil, "zh")
	for since, want := range map[time.Duration]string{48 * time.Hour: "已有的 issue #7 x", time.Hour: "新 issue #7 x"} {
		o := issue(7, "x")
		o.Data["opened"] = ago(since)
		if got := a.subject(st, api.Mail{Mail: store.Mail{ProjectID: 1, Why: "等作者回复"}, Object: o, Entry: event("opened", nil)}); got != want {
			t.Errorf("opened %v ago: %q", since, got)
		}
	}
}

func TestNotes(t *testing.T) {
	for _, x := range []struct {
		status, note string
		waits        []engine.Wait
		en, zh       string
	}{
		{store.JobQueued, "after job 3, which is queued", []engine.Wait{{For: engine.WaitJob, Job: 3, Status: store.JobQueued}, {For: engine.WaitJob, Job: 4, Status: store.JobRunning}},
			"waits for job #3 (in the queue), #4 (being done)", "在等任务 #3（排队中）、#4（正在做）"},
		{store.JobQueued, "Claude 的周额度已用 90%", []engine.Wait{{For: engine.WaitWeek, Provider: "claude", Used: 90, Share: 15}, {For: engine.WaitHours, Provider: "codex", Used: 95}},
			"waits for quota: Claude's week is 90% used, and 15% is kept for you; Codex's 5-hour limit is 95% used", "在等额度：Claude 的周额度已用 90%，其中 15% 给你留着；Codex 的 5 小时额度已用 95%"},
		{store.JobQueued, "", []engine.Wait{{For: engine.WaitShare, Provider: "codex", Share: 40}}, "waits for quota: this fleet used its 40% of Codex's week", "在等额度：这支舰队用完了自己的 40% Codex 周额度"},
		{store.JobQueued, "", []engine.Wait{{For: engine.WaitBarred, Provider: "codex"}, {For: engine.WaitProvider, Provider: "pi", Runtime: "t3"}},
			"no model can be used: this fleet may not use Codex; T3 Code does not have pi", "没有能用的模型：这支舰队不能用 Codex；T3 Code 里没有 pi"},
		{store.JobQueued, "could not be started: Midwatch stopped while it was starting", nil, "Could not be started, and is tried again: Midwatch stopped while it was starting", "没能启动，会再试：启动到一半时 Midwatch 停了"},
		{store.JobQueued, "could not be started: exit status 3", nil, "Could not be started, and is tried again: exit status 3", "没能启动，会再试：exit status 3"},
		// The wait is over, and the core has not come round to take it down.
		{store.JobQueued, "after job 3, which is queued", nil, "", ""},
		{store.JobWaiting, "等 CI 跑完", nil, "等 CI 跑完", "等 CI 跑完"},
		{store.JobCancelled, "The owner gave it up in the app.", nil, "", ""},
	} {
		j := api.Job{Job: store.Job{Status: x.status, Note: x.note}, Waits: x.waits}
		for lang, want := range map[string]string{"en": x.en, "zh": x.zh} {
			if got := New(nil, lang).note(j); got != want {
				t.Errorf("%s: %q, and not %q", lang, got, want)
			}
		}
	}
}

func TestJobsInBothLanguages(t *testing.T) {
	st := scene()
	st.Fleets[0].Jobs[0].Result = "Its session broke off for good: exit status 1"
	a, _, tt := open(t, st)
	a.Open("jobs")
	for _, x := range []struct{ lang, wait, result string }{
		{"zh", "在等任务 #12（正在做）、#15（排队中）", "它的会话中断了，没能恢复：exit status 1"},
		{"en", "waits for job #12 (being done), #15 (in the queue)", "Its session broke off for good: exit status 1"},
	} {
		a.Lang.Set(x.lang)
		tt.Advance(time.Second)
		shoot(t, tt, "jobs-"+x.lang)
		if all := strings.Join(tt.Texts(), "|"); !strings.Contains(all, x.wait) {
			t.Errorf("%s: %q", x.lang, tt.Texts())
		}
		a.job.Set(13)
		tt.Advance(time.Second)
		if all := strings.Join(tt.Texts(), "|"); !strings.Contains(all, x.result) {
			t.Errorf("%s: %q", x.lang, tt.Texts())
		}
		a.job.Set(0)
		tt.Advance(time.Second)
	}
}

func TestChecksInBothLanguages(t *testing.T) {
	for i, lack := range []struct{ name, what, en, zh string }{
		{"github", runtime.NotSignedIn, "run gh auth login", "运行 gh auth login 登录"},
		{"github", runtime.NotInstalled, "brew install gh", "没有安装 GitHub 命令行工具"},
		{"t3", runtime.NotInstalled, "Get it from https://t3.codes", "从 https://t3.codes 安装"},
		{"t3", runtime.NotRunning, "Open it", "请打开它"},
		{"t3", runtime.NotReady, "Look again", "重新检查"},
		{"claude", runtime.NotInstalled, "Get it from", "没有安装 Claude Code"},
		{"claude", runtime.NotSignedIn, "run claude auth login", "运行 claude auth login 登录"},
		{"t3", "", "raw trouble", "raw trouble"}, // a program's own complaint
	} {
		st := &api.State{Version: "dev", Runtime: "t3", Checks: []api.Check{{Name: lack.name, Lack: lack.what, Error: "raw trouble"}}}
		a, _, tt := open(t, st)
		for lang, want := range map[string]string{"zh": lack.zh, "en": lack.en} {
			a.Lang.Set(lang)
			tt.Advance(time.Second)
			if all := strings.Join(tt.Texts(), "|"); !strings.Contains(all, want) {
				t.Errorf("%s %s in %s: %q", lack.name, lack.what, lang, tt.Texts())
			}
			if i == 0 {
				st := *st
				st.Checks = append(st.Checks, api.Check{Name: "t3", Lack: runtime.NotRunning, Error: "T3 Code is not running"})
				a.Receive(&st)
				tt.Advance(time.Second)
				shoot(t, tt, fmt.Sprintf("welcome-%s", lang))
			}
		}
	}
}
