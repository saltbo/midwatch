package desktop

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/saltbo/midwatch/internal/api"
	"github.com/saltbo/midwatch/internal/launch"
)

// ErrByHand is returned by Repair when this app does not run the core itself.
var ErrByHand = errors.New("start the core with: midwatch serve")

// Trouble is why the window has nothing new from the core. The zero value is
// that all is well.
type Trouble struct {
	Kind string
	launch.Failure
}

const (
	starting = "starting" // nothing is wrong
	slow     = "slow"     // nothing is known to be wrong, and it takes long
	failed   = "failed"   // the core ended, or could not be started
	lost     = "lost"     // the core cannot be reached, or gives errors
	byHand   = "by hand"  // the user has to start it
)

func (t Trouble) bad() bool { return t.Kind != "" && t.Kind != starting }

const (
	maxRepairs = 3
	// The system starts the core at once; its first word follows soon.
	repairTime = 15 * time.Second
	// A core of another version that still answers was not replaced.
	replaceTime = 3 * time.Second
	slowTime    = time.Minute
	// The system tries a core that failed again and again. A run this young has
	// not come further than the one before it.
	youngTime = 3 * time.Second
	// A cut connection, or a run that was ended to make way for the next.
	blinkTime = 4 * time.Second
)

// outage is what is known since the core last answered, or the user last had
// it started.
type outage struct {
	before   string // how the latest run stood then: that is no news
	since    time.Time
	repaired time.Time
	repairs  int
	err      error // why it could not be started
	ended    string
	endedAt  time.Time
	shown    Trouble
	silent   *launch.Failure // what was found out about a core that says nothing
}

func standing(r launch.Run) string {
	if r.ID == "" {
		return ""
	}
	return fmt.Sprint(r.ID, r.State, r.State == launch.Starting && r.Alive)
}

// judge says what to show while the core does not answer, and whether to have
// it started.
func (o *outage) judge(now time.Time, run launch.Run, call error, explain func(error) launch.Failure) (Trouble, bool) {
	if o.since.IsZero() {
		o.since = now
	}
	news := run.ID != "" && standing(run) != o.before
	switch {
	case run.State == launch.Starting && run.Alive:
		age := now.Sub(run.Began)
		switch {
		case age > slowTime:
			o.shown = Trouble{Kind: slow}
		case age > youngTime || age < 0 || !o.shown.bad(): // below 0 the clock was set back
			o.shown = Trouble{Kind: starting}
		}
		return o.shown, false
	case news && run.State == launch.Failed:
		return o.show(Trouble{failed, run.Failure})
	case news && run.State == launch.Starting: // it is gone, and said nothing
		if o.ended != run.ID {
			o.ended, o.endedAt = run.ID, now
		}
		if now.Sub(o.endedAt) < blinkTime {
			return o.wait()
		}
		return o.show(Trouble{failed, o.guess(explain)})
	case !errors.Is(call, api.ErrNotRunning):
		if now.Sub(o.since) < blinkTime {
			return o.wait()
		}
		return o.show(Trouble{lost, launch.Failure{Error: call.Error()}})
	case o.repairs > 0 && o.err == nil && now.Sub(o.repaired) < repairTime:
		return o.wait()
	case o.repairs > 0 && o.err == nil && o.guess(explain).Reason != "":
		// Starting it once more does not help, and the core could not say so.
		return o.show(Trouble{failed, o.guess(explain)})
	case o.repairs < maxRepairs:
		return o.shown, true
	case o.err != nil:
		return o.show(o.unstarted(explain))
	}
	return o.show(Trouble{lost, o.guess(explain)})
}

func (o *outage) show(t Trouble) (Trouble, bool) {
	o.shown = t
	return t, false
}

// wait shows nothing bad that is not known to be, and keeps what is.
func (o *outage) wait() (Trouble, bool) {
	if !o.shown.bad() {
		o.shown = Trouble{Kind: starting}
	}
	return o.shown, false
}

// unstarted is why the core could not be started.
func (o *outage) unstarted(explain func(error) launch.Failure) Trouble {
	if errors.Is(o.err, ErrByHand) {
		return Trouble{Kind: byHand}
	}
	return Trouble{failed, explain(o.err)}
}

// guess finds out once what may keep the core from saying anything.
func (o *outage) guess(explain func(error) launch.Failure) launch.Failure {
	if o.silent == nil {
		f := explain(nil)
		o.silent = &f
	}
	return *o.silent
}

// repair has the core started. An error that will not pass is not tried again.
func (o *outage) repair(ctx context.Context, a *App) {
	o.before = standing(a.Run())
	o.err = a.Repair(ctx)
	o.repairs++
	o.repaired, o.silent = a.now(), nil
	select { // a click meanwhile wanted what was just done
	case <-a.again:
	default:
	}
	if t := o.unstarted(a.Explain); o.err != nil && (t.Kind == byHand || t.Reason != "") {
		o.repairs = maxRepairs
	}
}

// Follow keeps the state fresh until ctx ends.
func (a *App) Follow(ctx context.Context) {
	var rev int64
	o := &outage{before: standing(a.Run())}
	again := false // the user wants the core started
	tell := func(t Trouble) { a.Post(func() { a.Trouble.Set(t) }) }
	for ctx.Err() == nil {
		var st api.State
		var err error
		if !again {
			again, err = a.state(ctx, rev, &st)
		}
		other := err == nil && a.Version != "" && st.Version != "dev" && st.Version != a.Version
		switch {
		case ctx.Err() != nil:
			return
		case again:
			again, o = false, &outage{}
			tell(Trouble{Kind: starting})
			o.repair(ctx, a)
		case other && o.repairs < maxRepairs:
			// The app was updated, and the core of before still runs.
			if o.repairs == 0 || o.err != nil || a.now().Sub(o.repaired) > replaceTime {
				tell(Trouble{Kind: starting})
				o.repair(ctx, a)
			}
		case err == nil:
			rev = st.Rev
			var t Trouble
			if !other {
				o = &outage{before: standing(a.Run())}
				select { // it runs, so what was asked for is done
				case <-a.again:
				default:
				}
			} else if o.err != nil { // it works on, as the version it is
				t = o.unstarted(a.Explain)
			}
			a.Post(func() { a.Receive(&st); a.Trouble.Set(t) })
			continue
		default:
			t, repair := o.judge(a.now(), a.Run(), err, a.Explain)
			if repair {
				if !t.bad() {
					t = Trouble{Kind: starting}
				}
				tell(t)
				o.repair(ctx, a)
			} else {
				tell(t)
			}
		}
		rev = 0
		select {
		case <-ctx.Done():
		case <-a.again:
			again = true
		case <-time.After(a.pause):
		}
	}
}

// state asks the core for its state, unless the user wants the core started.
func (a *App) state(ctx context.Context, rev int64, st *api.State) (again bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Core.Call(ctx, "state", map[string]any{"rev": rev}, st) }()
	select {
	case err := <-done:
		return false, err
	case <-a.again:
		cancel()
		<-done // it writes to st
		return true, nil
	}
}

// repair is what the button does.
func (a *App) repair() {
	a.Trouble.Set(Trouble{Kind: starting})
	select {
	case a.again <- struct{}{}:
	default:
	}
}

// says is a trouble in the user's language: what it is, what it means and what
// to do, and what the core itself said.
func (a *App) says(t Trouble) (head, text, detail string) {
	again := a.t("then click “Start it again”.", "再点“重新启动”。")
	untouched := a.t("Your data was not touched. ", "原来的数据没有动。")
	room := a.t("Free some space, ", "腾出一些空间，") + again
	allow := fmt.Sprintf(a.t("Let your account write in %s, ", "让你的账户可以写入 %s，"), a.Folder) + again
	log := fmt.Sprintf(a.t("Its log is %s", "日志在 %s"), a.Log)
	if t.Error != "" {
		detail = t.Error + "\n" + log
	}
	switch t.Kind {
	case starting:
		return a.t("Midwatch's core is starting…", "Midwatch 后台正在启动…"), "", ""
	case slow:
		return a.t("Midwatch's core is still starting", "Midwatch 后台还在启动"),
			a.t("It takes longer than usual. After an update, it can need some minutes for the database, and starting it again begins anew.", "这次比平时久。刚更新过的话，整理数据库可能要几分钟，重新启动会从头再来。"), log
	case byHand:
		return a.t("Midwatch's core is not running", "Midwatch 后台没有运行"),
			a.t("This app does not start it by itself. In Terminal, run midwatch serve.", "这个应用不会自己启动它。在终端里运行 midwatch serve。"), ""
	}
	switch t.Reason + " " + t.Cause {
	case launch.Newer + " ":
		return a.t("Your data is from a newer Midwatch", "你的数据来自更新版本的 Midwatch"),
			a.t("All of it is still there, and nothing was changed. This older app cannot read it, so go back to the newer one: https://github.com/saltbo/midwatch/releases", "数据都还在，一点没动，只是这个旧一些的应用读不了。请换回较新的应用：https://github.com/saltbo/midwatch/releases"), ""
	case launch.Backup + " " + launch.Full:
		return a.t("The disk is too full to back up the database before updating it", "磁盘满了，更新数据库之前的备份写不下"), untouched + room, detail
	case launch.Backup + " " + launch.ReadOnly:
		return a.t("The database could not be backed up before updating it: its folder is read-only", "更新数据库之前的备份写不进去：数据目录是只读的"), untouched + allow, detail
	case launch.Backup + " ":
		return a.t("The database could not be backed up before updating it", "更新数据库之前的备份没有做成"),
			untouched + a.t("Solve what is said below, ", "先解决下面说的问题，") + again, detail
	case launch.Write + " " + launch.Full:
		return a.t("The disk is full, and Midwatch's core cannot run", "磁盘满了，Midwatch 后台没法运行"), a.t("Your data is still there. ", "你的数据还在。") + room, detail
	case launch.Write + " " + launch.ReadOnly:
		return a.t("Midwatch's core cannot run: its data folder is read-only", "Midwatch 后台没法运行：数据目录是只读的"), untouched + allow, detail
	}
	if t.Error == "" {
		return a.t("Midwatch's core does not answer", "Midwatch 后台没有响应"), a.t("It did not say why.", "它没有说明原因。"), log
	}
	if t.Kind == lost {
		return a.t("Midwatch's core does not answer as it should", "Midwatch 后台没有正常响应"), a.t("The last error:", "最后的错误："), detail
	}
	return a.t("Midwatch's core could not start", "Midwatch 后台没能启动"), a.t("The last error:", "最后的错误："), detail
}

// troubled is the trouble over a page that shows what was known before.
func (a *App) troubled() {
	ui.Dynamic(func() {
		t := a.Trouble.Get()
		if t.Kind == "" {
			return
		}
		head, text, detail := a.says(t)
		ui.Row().Style(bar, s.Padding(8, 28), s.Gap(12), s.Width(s.Fill)).Children(func() {
			if t.bad() && t.Kind != slow {
				ui.Icon(warnIcon).Style(s.TextColor(lantern))
			} else {
				ui.Spinner().Style(s.Width(14), s.Height(14))
			}
			ui.Column().Style(grow, s.Gap(2)).Children(func() {
				ui.Text(head).Style(s.FontSize(12), strong)
				a.more(text, detail)
			})
			if t.bad() {
				ui.Button(a.t("Start it again", "重新启动")).OnClick(a.repair)
			}
		})
	})
}

func (a *App) more(text, detail string, style ...s.Attr) {
	for _, x := range append([]string{text}, strings.Split(detail, "\n")...) {
		if x = strings.TrimSpace(x); x != "" {
			ui.Text(x).Selectable().Style(append([]s.Attr{muted}, style...)...)
		}
	}
}
