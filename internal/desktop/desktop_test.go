package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/saltbo/midwatch/internal/api"
	"github.com/saltbo/midwatch/internal/engine"
	"github.com/saltbo/midwatch/internal/store"
)

// core remembers what it was asked.
type core struct {
	calls chan call
	reply func(op string, into any) error
}

type call struct {
	op   string
	args map[string]any
}

func (c *core) Call(_ context.Context, op string, args, into any) error {
	b, _ := json.Marshal(args)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	c.calls <- call{op, m}
	if c.reply != nil {
		return c.reply(op, into)
	}
	return nil
}

func ago(d time.Duration) string { return time.Now().Add(-d).UTC().Format(time.RFC3339) }

func scene() *api.State {
	job := func(id int64, title, status, note string, after ...int64) api.Job {
		j := api.Job{Job: store.Job{ID: id, ProjectID: 1, Title: title, Brief: "用户报告大文件传到一半就断。改成**分片上传**，断了能接着传。做到合并、上线、在线上确认为止，最后回复 issue。", Acceptance: "线上传一个 6 GB 的文件，中途断网再连上，能传完。",
			Model: "codex/gpt-6.2-sol@high", Status: status, Note: note, After: after, Updated: ago(time.Duration(id) * 11 * time.Minute)}, Project: "ZPan"}
		if status != store.JobQueued {
			j.Sessions = []store.Session{{Kind: store.Crew, Model: "codex/gpt-6.2-sol@high", Status: store.SessionIdle, Started: ago(2 * time.Hour), Link: "https://app.t3.codes/x"}}
		}
		if status == store.JobDone {
			j.Result = "端口已经改对，文档站已更新。"
		}
		return j
	}
	number := func(n int64) *int64 { return &n }
	page := func(id int64, title, who, text string) api.Page {
		return api.Page{Object: store.Object{ID: id, FleetID: 1, Type: "core/handbook", Key: title, Rev: 1, Data: map[string]any{"title": title, "for": who}}, Text: text}
	}
	st := &api.State{
		Rev: 3, Version: "dev", Runtime: "t3", Runtimes: []string{"t3", "claude"},
		Checks: []api.Check{{Name: "github"}, {Name: "t3"}},
		Accounts: []store.Account{
			{Provider: "claude", Plan: "max", Reserve: 20, Read: ago(time.Minute), Windows: []store.Window{{Name: "5h", Used: 22, Resets: ago(-2 * time.Hour)}, {Name: "7d", Used: 83, Resets: ago(-90 * time.Hour)}}},
			{Provider: "codex", Plan: "pro", Read: ago(time.Minute), Cards: 1, CardExpires: ago(-200 * time.Hour), Windows: []store.Window{{Name: "7d", Used: 64, Resets: ago(-100 * time.Hour)}}},
		},
		Fleets: []api.Fleet{{
			Fleet:  store.Fleet{ID: 1, Name: "开源舰队", Goal: "让 ZPan 稳定、好装，用户报的问题当天有回应。", Language: "zh"},
			Link:   "https://app.t3.codes/x",
			Office: &store.Session{ID: 9, Kind: store.Office, Status: store.SessionRunning},
			Messages: []store.Message{
				{ID: 2, Role: store.RoleCaptain, Text: "ZPan 已接手。眼下有 **两件事**值得先做：\n\n1. 大文件上传会断，影响最大，已经排给 Codex。\n2. 安装脚本在 Debian 13 上报错。\n\n做好就直接合并上线，我会在线上确认一遍。", Sent: true, Created: ago(2 * time.Hour)},
				{ID: 3, Role: store.RoleUser, Text: "先做上传。登录相关的代码别动。", Sent: true, Created: ago(time.Hour)},
				{ID: 4, Role: store.RoleCaptain, Text: "明白，已经记成你的决定：不改登录相关的代码。上传的修复已经上线，我用 6 GB 的文件试过，断网重连后能传完。", Sent: true, Created: ago(time.Minute)},
			},
			Mail: []api.Mail{
				{Mail: store.Mail{ID: 21, ObjectID: number(5), Subject: "New issue #931 升级后所有分享链接都打不开", ToRev: 1, State: store.MailOpen, Urgent: true, Why: "用户访问不了自己的文件", Updated: ago(time.Minute)}, Project: "ZPan", Object: issue(931, "升级后所有分享链接都打不开"), Entry: event("opened", nil), URL: "https://github.com/saltbo/zpan/issues/931"},
				{Mail: store.Mail{ID: 20, ObjectID: number(6), Subject: "New issue #930 希望支持深色主题", ToRev: 3, State: store.MailOpen, Why: "新愿望，不急", Updated: ago(50 * time.Minute)}, Project: "ZPan", Object: issue(930, "希望支持深色主题"), Entry: event("opened", nil)},
				{Mail: store.Mail{ID: 18, JobID: number(13), Subject: "Job 13 is stuck: Docker 镜像启动时丢配置", ToRev: 1, State: store.MailOpen, Until: ago(-3 * time.Hour), Updated: ago(3 * time.Hour)}, Project: "ZPan", Report: &api.Report{Title: "Docker 镜像启动时丢配置", Status: store.JobStuck}},
				{Mail: store.Mail{ID: 12, ObjectID: number(7), Subject: "a user commented on #902 上传到 99% 卡住", ToRev: 2, State: store.MailDone, Outcome: "排成任务 #12", Updated: ago(4 * time.Hour)}, Project: "ZPan", Object: issue(902, "上传到 99% 卡住"), Entry: event("commented", map[string]any{"author": "ann"})},
			},
			Jobs: []api.Job{
				job(13, "Docker 镜像启动时丢配置", store.JobStuck, "两种修法都会改变默认行为，要选哪一种？"),
				job(12, "大于 5 GB 的文件上传会中断", store.JobRunning, ""),
				job(14, "Debian 13 上安装脚本报错", store.JobWaiting, "等 CI 跑完"),
				job(15, "分享链接的过期时间差一天", store.JobQueued, ""),
				job(16, "发布 v2.9", store.JobQueued, "", 12, 15),
				job(9, "修正文档里的端口", store.JobDone, ""),
			},
			Settings:  engine.Settings{Seats: 3, LowWater: 2, Ripen: 15, Cycle: 240, Poll: 3, Chat: "claude/claude-opus-5-6@medium", Office: "claude/claude-opus-5-6@high", Crew: "codex/gpt-6.2-sol@high, claude/claude-opus-5-6@high", Secretary: "codex/gpt-6-luna@low"},
			Handbook:  []api.Page{page(31, "怎么带船员", "captain", "一件事交给**一个人**做到底。"), page(32, "怎么做一件事", "crew", "先复现，再动手。"), page(33, "什么时候叫醒舰长", "secretary", "等几个小时会出事的，就叫。")},
			Commands:  []string{"release", "issue reply"},
			Decisions: []store.Object{{ID: 41, ProjectID: 1, Data: map[string]any{"text": "不改登录相关的代码", "by": "owner"}, Updated: ago(time.Hour)}},
			Lessons:   []store.Object{{ID: 42, ProjectID: 1, Data: map[string]any{"text": "跑集成测试前要先起 MinIO，否则会全部超时。"}, Updated: ago(26 * time.Hour)}},
			Models:    []engine.Record{{Model: "codex/gpt-6.2-sol", Done: 6, Stuck: 1, Running: 2, GoodAt: "后端改动又快又准，界面文案要盯着"}, {Model: "claude/claude-opus-5-6"}},
			Changes: []api.Change{
				{Entry: store.Entry{ID: 52, ObjectID: 8, Rev: 3, Actor: "captain", Note: "Codex 这周额度更宽松，先让它写代码", Patch: map[string]any{"seats": 3.0}, At: ago(5 * time.Hour)}, Type: "core/settings", Key: "fleet", Now: 3},
				{Entry: store.Entry{ID: 50, ObjectID: 32, Rev: 1, Actor: "captain", At: ago(9 * time.Hour)}, Type: "core/handbook", Key: "work", Now: 1},
				{Entry: store.Entry{ID: 49, ObjectID: 8, Rev: 2, Actor: "owner", Patch: map[string]any{"crew": "codex/gpt-6.2-sol@high, claude/claude-opus-5-6@high", "ripen": 30.0, "low_water": 4.0}, At: ago(20 * time.Hour)}, Type: "core/settings", Key: "fleet", Now: 3},
				{Entry: store.Entry{ID: 48, ObjectID: 99, Rev: 2, Actor: "captain", At: ago(30 * time.Hour)}, Type: "core/handbook", Key: "crew", Now: 3},
			},
			Allotments: []store.Allotment{{FleetID: 1, Provider: "claude", Share: 60, Spent: 12}},
			Projects: []api.Project{{
				Project:     store.Project{ID: 1, FleetID: 1, Name: "ZPan", Goal: "稳定、好装"},
				Connections: []store.Connection{{ID: 1, Plugin: "github", Target: "saltbo/zpan", Polled: ago(3 * time.Minute)}},
			}},
		}},
	}
	st.Fleets[0].Jobs[4].Waits = []engine.Wait{{For: engine.WaitJob, Job: 12, Status: store.JobRunning}, {For: engine.WaitJob, Job: 15, Status: store.JobQueued}}
	return st
}

func issue(n int, title string) *store.Object {
	return &store.Object{Type: "github/issue", Key: fmt.Sprintf("saltbo/zpan#%d", n), Data: map[string]any{"number": float64(n), "title": title, "state": "open"}}
}

func event(name string, payload map[string]any) *store.Entry {
	return &store.Entry{Event: name, Payload: payload}
}

func open(t *testing.T, st *api.State) (*App, *core, *ui.Tester) {
	t.Helper()
	c := &core{calls: make(chan call, 20)}
	a := New(c, "zh")
	posts := make(chan func(), 50)
	a.Post = func(f func()) { posts <- f }
	if st != nil {
		a.Receive(st)
	}
	tt := ui.NewTester(a.View, 1120, 740)
	t.Cleanup(tt.Close)
	t.Cleanup(func() {
		if u := tt.Untracked(); len(u) > 0 {
			t.Errorf("reads that will not be followed: %v", u)
		}
	})
	tt.Advance(time.Second)
	a.flush = func() {
		for {
			select {
			case f := <-posts:
				f()
			case <-time.After(30 * time.Millisecond):
				tt.Advance(time.Second)
				return
			}
		}
	}
	return a, c, tt
}

// shoot keeps a picture of the window where MIDWATCH_SHOTS says.
func shoot(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("MIDWATCH_SHOTS")
	if dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func (c *core) next(t *testing.T) call {
	t.Helper()
	select {
	case x := <-c.calls:
		return x
	case <-time.After(2 * time.Second):
		t.Fatal("the core was not asked")
		return call{}
	}
}

func click(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	if err := tt.Click(name); err != nil {
		t.Fatalf("%v; it shows %q", err, tt.Texts())
	}
	tt.Advance(time.Second)
}

func TestPages(t *testing.T) {
	a, _, tt := open(t, scene())
	for page, want := range map[string]string{
		"jobs": "1/3 个席位在干活，2 个在排队", "mail": "用户访问不了自己的文件", "quota": "给你自己留着",
		"settings": "重新检查", "chat/1": "舰长同时还在处理信箱", "project/1": "接下来，按这个顺序", "book/1": "怎么带船员",
	} {
		a.Open(page)
		tt.Advance(time.Second)
		if !strings.Contains(strings.Join(tt.Texts(), "|"), want) {
			t.Errorf("%s does not show %q: %q", page, want, tt.Texts())
		}
		shoot(t, tt, strings.ReplaceAll(page, "/", "-"))
	}
	tt.SetDark(true)
	a.Open("chat/1")
	tt.Advance(time.Second)
	shoot(t, tt, "dark")
}

func TestBook(t *testing.T) {
	a, c, tt := open(t, scene())
	a.Open("book/1")
	tt.Advance(time.Second)
	has := func(want string) {
		t.Helper()
		if !strings.Contains(strings.Join(tt.Texts(), "|"), want) {
			t.Errorf("it does not show %q: %q", want, tt.Texts())
		}
	}
	click(t, tt, "怎么带船员")
	has("一个人")
	for i, want := range []string{"你定的", "mw release", "做完 6，卡住 1，正在做 2", "设置：席位 = 3"} {
		tab := []string{"决定和经验", "工具箱", "参数", "改动记录"}[i]
		click(t, tt, tab)
		has(want)
		shoot(t, tt, "book-"+fmt.Sprint(i+1))
	}
	click(t, tt, "撤回")
	if got := c.next(t); got.op != "revert" || got.args["id"] != 8.0 || got.args["rev"] != 2.0 {
		t.Errorf("asked %+v", got)
	}
}

func TestMail(t *testing.T) {
	a, _, tt := open(t, scene())
	a.Open("mail")
	tt.Advance(time.Second)
	click(t, tt, "任务 #13 卡住了：Docker 镜像启动时丢配置")
	if a.job.Peek() != 13 {
		t.Error("the job did not open")
	}
}

func TestSay(t *testing.T) {
	a, c, tt := open(t, scene())
	a.Open("chat/1")
	tt.Advance(time.Second)
	if err := tt.Focus("跟舰长说点什么"); err != nil {
		t.Fatal(err)
	}
	tt.Type("今天先歇歇")
	tt.Key(0, ui.KeyEnter)
	if got := c.next(t); got.op != "say" || got.args["text"] != "今天先歇歇" {
		t.Errorf("asked %+v", got)
	}
	a.flush()
	// What did not arrive is not lost.
	c.reply = func(string, any) error { return errors.New("no core") }
	tt.Type("第二句")
	tt.Key(0, ui.KeyEnter)
	c.next(t)
	a.flush()
	if a.draft("chat/1").Peek() != "第二句" || !tt.HasText("no core") {
		t.Errorf("the message was lost: %q %q", a.draft("chat/1").Peek(), tt.Texts())
	}
}

func TestJob(t *testing.T) {
	a, c, tt := open(t, scene())
	a.Open("jobs")
	tt.Advance(time.Second)
	click(t, tt, "Docker 镜像启动时丢配置")
	shoot(t, tt, "job")
	asked := func(want ...any) {
		t.Helper()
		if got := c.next(t); got.op != "mw" || got.args["fleet"] != "开源舰队" || !reflect.DeepEqual(got.args["argv"], want) {
			t.Errorf("asked %+v", got)
		}
		a.flush()
	}
	if err := tt.Focus("跟做这件事的人说一句"); err != nil {
		t.Fatal(err)
	}
	tt.Type("选第一种")
	tt.Key(0, ui.KeyEnter)
	asked("job", "tell", "13", "--", "选第一种")
	click(t, tt, "重新开始")
	asked("job", "again", "13")
	click(t, tt, "关闭")
	if a.job.Peek() != 0 {
		t.Error("the job did not close")
	}
}

func TestNotify(t *testing.T) {
	first := scene()
	a, _, _ := open(t, first)
	var told []string
	a.Notify = func(title, body, page string) { told = append(told, title+"|"+body+"|"+page) }
	a.Focused = func() bool { return false }
	a.Receive(first)
	if len(told) != 0 {
		t.Fatalf("told of what is old: %q", told)
	}
	next := scene()
	f := &next.Fleets[0]
	f.Messages = append(f.Messages, store.Message{ID: 5, Role: store.RoleCaptain, Text: "**上线了**"})
	a.Receive(next)
	a.Receive(next)
	if len(told) != 1 || told[0] != "舰长 · 开源舰队|上线了|chat/1" || a.Attention() != 1 {
		t.Errorf("told %q, %d unread", told, a.Attention())
	}
}

func TestWelcome(t *testing.T) {
	a, c, tt := open(t, &api.State{Version: "dev", Runtime: "t3", Checks: []api.Check{{Name: "github", Error: "run gh auth login"}, {Name: "t3"}}})
	if !tt.HasText("run gh auth login") {
		t.Errorf("what is missing is not said: %q", tt.Texts())
	}
	shoot(t, tt, "welcome")
	a.Receive(&api.State{Version: "dev", Runtime: "t3", Checks: []api.Check{{Name: "github"}, {Name: "t3"}}})
	tt.Advance(time.Second)
	at, _ := tt.Find("GitHub 仓库") // the field is under its name
	tt.ClickAt(ui.Point{X: at.X + 20, Y: at.Y + at.H + 20})
	tt.Type("https://github.com/o/app o/site")
	tt.Frame()
	c.reply = func(op string, into any) error {
		if f, ok := into.(*store.Fleet); ok {
			f.ID = 7
		}
		return nil
	}
	tt.Scroll(ui.Point{X: 560, Y: 400}, 0, 800)
	tt.Advance(time.Second)
	click(t, tt, "开始值守")
	if got := c.next(t); got.op != "fleet.new" || got.args["language"] != "zh" {
		t.Errorf("asked %+v", got)
	}
	a.flush()
	got := c.next(t)
	if to, _ := json.Marshal(got.args["connect"]); got.op != "project.new" || got.args["fleet"] != 7.0 || string(to) != `[{"plugin":"github","target":"o/app"},{"plugin":"github","target":"o/site"}]` {
		t.Errorf("asked %+v", got)
	}
}

func TestLanguage(t *testing.T) {
	a, _, tt := open(t, scene())
	a.Lang.Set("en")
	tt.Advance(time.Second)
	if !tt.HasText("Mailbox") {
		t.Errorf("still not English: %q", tt.Texts())
	}
	shoot(t, tt, "english")
}
