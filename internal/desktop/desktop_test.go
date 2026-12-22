package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/saltbo/midwatch/internal/api"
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
	task := func(id int64, title, status, note string, pr int) api.Task {
		t := api.Task{Task: store.Task{ID: id, ProjectID: 1, Title: title, Brief: "## What is wrong\n\nThe upload stops at **5 GB**.", Status: status, Note: note, PR: pr, Updated: ago(time.Duration(id) * 11 * time.Minute)}, Repo: "saltbo/zpan"}
		if pr > 0 {
			t.PRURL = "https://github.com/saltbo/zpan/pull/1"
			t.Summary = "Splits large files into parts, and resumes an upload that broke."
		}
		t.Sessions = []store.Session{
			{Kind: store.Work, Provider: "codex", Model: "gpt-6.2-sol", Status: store.SessionIdle, Started: ago(2 * time.Hour), Link: "https://app.t3.codes/x"},
			{Kind: store.Review, Provider: "claude", Model: "claude-opus-5-6", Status: store.SessionRunning, Started: ago(20 * time.Minute)},
		}
		return t
	}
	return &api.State{
		Rev: 3, Version: "dev", Runtime: "t3", Runtimes: []string{"t3", "claude"},
		Checks: []api.Check{{Name: "github"}, {Name: "t3"}},
		Accounts: []store.Account{
			{Provider: "claude", Plan: "max", Reserve: 20, Read: ago(time.Minute), Windows: []store.Window{{Name: "5h", Used: 22, Resets: ago(-2 * time.Hour)}, {Name: "7d", Used: 83, Resets: ago(-90 * time.Hour)}}},
			{Provider: "codex", Plan: "pro", Read: ago(time.Minute), Windows: []store.Window{{Name: "7d", Used: 64, Resets: ago(-100 * time.Hour)}}},
		},
		Fleets: []api.Fleet{{
			Fleet: store.Fleet{ID: 1, Name: "开源舰队", Goal: "让 ZPan 稳定、好装，用户报的问题当天有回应。", Language: "zh", Tactics: store.DefaultTactics()},
			Link:  "https://app.t3.codes/x",
			Messages: []store.Message{
				{ID: 1, Role: store.RoleSystem, Text: "Your owner put the project ZPan in your care: saltbo/zpan.", Sent: true, Created: ago(3 * time.Hour)},
				{ID: 2, Role: store.RoleCaptain, Text: "ZPan 已接手。眼下有 **两件事**值得先做：\n\n1. 大文件上传会断，影响最大，已经排给 Codex。\n2. 安装脚本在 Debian 13 上报错。\n\n合并前我会来问你。", Sent: true, Created: ago(2 * time.Hour)},
				{ID: 3, Role: store.RoleUser, Text: "先做上传。登录相关的代码别动。", Sent: true, Created: ago(time.Hour)},
				{ID: 4, Role: store.RoleCaptain, Text: "明白。已经记成规矩：不改登录相关的代码。上传这件事改好了，正等你批准合并。", Sent: true, Created: ago(time.Minute)},
			},
			Allotments: []store.Allotment{{FleetID: 1, Provider: "claude", Share: 60, Spent: 12}},
			Changes:    []store.Change{{ID: 1, Reason: "Codex 这周额度更宽松，先让它写代码", Before: store.DefaultTactics(), After: store.Tactics{MaxParallel: 3, PatrolMins: 5, WorkOrder: []string{"codex", "claude"}, ReviewOrder: []string{"claude", "codex"}, MaxRounds: 3}, Created: ago(5 * time.Hour)}},
			Projects: []api.Project{{
				Project: store.Project{ID: 1, FleetID: 1, Name: "ZPan", Goal: "稳定、好装", Rules: "不改登录相关的代码", Policy: store.DefaultPolicy()},
				Repos:   []store.Repo{{ID: 1, Slug: "saltbo/zpan", Polled: ago(3 * time.Minute)}},
				Tasks: []api.Task{
					task(12, "大于 5 GB 的文件上传会中断", store.TaskApproval, "", 402),
					task(14, "Debian 13 上安装脚本报错", store.TaskReviewing, "", 0),
					task(15, "分享链接的过期时间差一天", store.TaskQueued, "", 0),
					task(13, "Docker 镜像启动时丢配置", store.TaskBlocked, "两种修法都会改变默认行为，要选哪一种？", 0),
					task(9, "修正文档里的端口", store.TaskDone, "", 398),
				},
				Approvals: []store.Approval{
					{ID: 1, ProjectID: 1, TaskID: 12, Kind: store.ApproveMerge, Title: "合并：大于 5 GB 的文件上传会中断", Detail: "大文件改为分片上传，断了能接着传。\n\n- CI 全部通过\n- Claude 审查过两轮，第一轮指出的并发问题已修好", URL: "https://github.com/saltbo/zpan/pull/402", Created: ago(9 * time.Minute), Status: store.Pending},
					{ID: 2, ProjectID: 1, Kind: store.ApproveAnswer, Title: "Docker 镜像的默认数据目录要不要改？", Detail: "改了以后新用户不会再丢配置，老用户升级时要挪一次目录。", Created: ago(40 * time.Minute), Status: store.Pending},
				},
				Records: []store.Record{{ID: 1, Kind: store.Decision, Text: "不改登录相关的代码", Created: ago(time.Hour)}, {ID: 2, Kind: store.Lesson, Text: "跑集成测试前要先起 MinIO，否则会全部超时。", Created: ago(26 * time.Hour)}},
			}},
		}},
	}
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
		"approvals": "Docker 镜像的默认数据目录要不要改？", "tasks": "分享链接的过期时间差一天", "quota": "给你自己留着",
		"settings": "舰长改过的打法", "chat/1": "明白。已经记成规矩", "project/1": "要拿主意",
	} {
		a.Open(page)
		tt.Advance(time.Second)
		if !tt.HasText(want) {
			t.Errorf("%s does not show %q: %q", page, want, tt.Texts())
		}
		shoot(t, tt, strings.ReplaceAll(page, "/", "-"))
	}
	tt.SetDark(true)
	a.Open("chat/1")
	tt.Advance(time.Second)
	shoot(t, tt, "dark")
}

func TestApprove(t *testing.T) {
	a, c, tt := open(t, scene())
	click(t, tt, "批准")
	got := c.next(t)
	if got.op != "decide" || got.args["id"] != 1.0 || got.args["approve"] != true {
		t.Errorf("asked %+v", got)
	}
	a.flush()

	// Rejecting needs a reason, for the agent that works on it again.
	click(t, tt, "拒绝…")
	click(t, tt, "拒绝")
	select {
	case x := <-c.calls:
		t.Fatalf("rejected without a reason: %+v", x)
	case <-time.After(50 * time.Millisecond):
	}
	if err := tt.Focus("原因"); err != nil {
		t.Fatal(err)
	}
	tt.Type("并发还是不对")
	click(t, tt, "拒绝")
	if got := c.next(t); got.args["approve"] != false || got.args["answer"] != "并发还是不对" {
		t.Errorf("asked %+v", got)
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

func TestTask(t *testing.T) {
	a, c, tt := open(t, scene())
	a.Open("tasks")
	tt.Advance(time.Second)
	click(t, tt, "Docker 镜像启动时丢配置")
	shoot(t, tt, "task")
	click(t, tt, "再试一次")
	if got := c.next(t); got.op != "task.retry" || got.args["id"] != 13.0 {
		t.Errorf("asked %+v", got)
	}
	click(t, tt, "关闭")
	if a.task.Peek() != 0 {
		t.Error("the task did not close")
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
	f.Messages = append(f.Messages, store.Message{ID: 5, Role: store.RoleCaptain, Text: "**上线了**"}, store.Message{ID: 6, Role: store.RoleSystem, Text: "x"})
	f.Projects[0].Approvals = append(f.Projects[0].Approvals, store.Approval{ID: 3, ProjectID: 1, Kind: store.ApproveRelease, Title: "发布 v2.1"})
	a.Receive(next)
	a.Receive(next)
	if len(told) != 2 || told[0] != "舰长 · 开源舰队|上线了|chat/1" || told[1] != "ZPan · 发版|发布 v2.1|approvals" {
		t.Errorf("told %q", told)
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
	if repos, _ := json.Marshal(got.args["repos"]); got.op != "project.new" || got.args["fleet"] != 7.0 || string(repos) != `["o/app","o/site"]` {
		t.Errorf("asked %+v", got)
	}
}

func TestLanguage(t *testing.T) {
	a, _, tt := open(t, scene())
	a.Lang.Set("en")
	tt.Advance(time.Second)
	if !tt.HasText("Waiting for you") {
		t.Errorf("still not English: %q", tt.Texts())
	}
	shoot(t, tt, "english")
}
