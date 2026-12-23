// Command midwatch-app is the desktop app: a window on the core, which runs on
// its own. Closing the app leaves the watch as it is.
package main

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"

	"github.com/saltbo/midwatch/internal/api"
	"github.com/saltbo/midwatch/internal/desktop"
	"github.com/saltbo/midwatch/internal/home"
	"github.com/saltbo/midwatch/internal/launch"
)

//go:embed tray.png
var trayIcon []byte

func main() {
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	mygo.App.SetName("Midwatch")
	dir, err := home.Default()
	if err != nil {
		log.Fatal(err)
	}
	mygo.Use(updater.Plugin)
	mygo.App.SetMenu(mygo.NewMenu([]*mygo.MenuItem{
		{Label: "Midwatch", Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleAbout}, updater.MenuItem(), mygo.Separator(),
			{Role: mygo.RoleHide}, {Role: mygo.RoleHideOthers}, {Role: mygo.RoleUnhide}, mygo.Separator(),
			{Role: mygo.RoleQuit},
		}},
		{Role: mygo.RoleEditMenu},
		{Role: mygo.RoleWindowMenu},
	}))
	m := &shell{dir: dir}
	mygo.App.WhenReady(m.ready)
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

type shell struct {
	dir  home.Dir
	app  *desktop.App
	win  *mygo.Window
	tray *mygo.Tray
}

func (m *shell) ready() {
	lang := "en"
	if strings.HasPrefix(strings.ToLower(mygo.App.Locale()), "zh") {
		lang = "zh"
	}
	saved := filepath.Join(string(m.dir), "language")
	if b, err := os.ReadFile(saved); err == nil {
		lang = strings.TrimSpace(string(b))
	}
	a := desktop.New(core{m.dir}, lang)
	m.app = a
	a.Repair = m.startCore
	a.Run = func() launch.Run { return launch.Read(m.dir.Launch()) }
	a.Explain = func(err error) launch.Failure { return launch.Explain(string(m.dir), err) }
	a.Folder, a.Log = string(m.dir), m.dir.Log()
	a.SaveLanguage = func(l string) {
		if err := errors.Join(m.dir.Make(), os.WriteFile(saved, []byte(l), 0o600)); err != nil {
			log.Print(err)
		}
	}
	a.OpenAtLogin = mygo.App.OpenAtLogin
	a.SetOpenAtLogin = mygo.App.SetOpenAtLogin
	if mygo.App.IsPackaged() {
		a.Version = mygo.App.Version()
	}

	m.win = mygo.NewWindow(mygo.WindowOptions{
		Title: "Midwatch", Width: 1120, Height: 740, MinWidth: 860, MinHeight: 540,
		TitleBarStyle: mygo.TitleBarHiddenInset, Hidden: mygo.App.WasOpenedAtLogin(),
		Content: ui.View(a.View),
	})
	a.Post = m.win.Update
	m.win.OnClose(func(e *mygo.CloseEvent) {
		if !e.Quitting { // it stays in the menu bar, to tell what happens
			e.PreventDefault()
			m.win.Hide()
		}
	})
	m.win.OnFocus(func() { m.win.Update(func() { a.Open(a.Page.Peek()) }) })
	a.Focused = func() bool { return m.win.IsVisible() && m.win.IsFocused() }
	a.Notify = func(title, body, page string) {
		n := mygo.NewNotification(mygo.NotificationOptions{Title: title, Body: body, Group: page})
		n.OnClick(func() {
			n.Close()
			m.win.Update(func() { a.Open(page) })
			m.show()
		})
		go func() {
			if err := n.Show(); err != nil && !errors.Is(err, mygo.ErrNotificationsDenied) {
				log.Print("notification: ", err)
			}
		}()
	}
	m.makeTray(lang)
	mygo.App.OnActivate(func(visible bool) {
		if !visible {
			m.show()
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) { cancel() })
	a.Changed = func() {
		title := ""
		if n := a.Attention(); n > 0 {
			title = fmt.Sprint(n)
		}
		m.tray.SetTitle(title)
	}
	go a.Follow(ctx)
}

func (m *shell) makeTray(lang string) {
	open, quit := "Open Midwatch", "Quit (the watch goes on)"
	if lang == "zh" {
		open, quit = "打开 Midwatch", "退出（后台继续值守）"
	}
	var err error
	m.tray, err = mygo.NewTray(mygo.TrayOptions{
		ID: "midwatch", Icon: trayIcon, IconIsTemplate: true, ToolTip: "Midwatch",
		Menu: mygo.NewMenu([]*mygo.MenuItem{
			{Label: open, Click: func(*mygo.MenuItem, *mygo.Window) { m.show() }},
			mygo.Separator(),
			{Label: quit, Click: func(*mygo.MenuItem, *mygo.Window) { mygo.App.Quit() }},
		}),
	})
	if err != nil {
		log.Print("tray: ", err)
	}
}

func (m *shell) show() {
	m.win.Show()
	m.win.Focus()
}

// core calls the core, reading its token each time: a core that starts for the
// first time makes it.
type core struct{ dir home.Dir }

func (c core) Call(ctx context.Context, op string, args, into any) error {
	cl, err := api.Dial(c.dir, "")
	if err != nil {
		return err
	}
	defer cl.Close()
	return cl.Call(ctx, op, args, into)
}

// startCore has the system run the core this app came with.
func (m *shell) startCore(ctx context.Context) error {
	// The system runs one core, that of the user's own data. Any other is
	// someone trying things out, and runs only while they do.
	if !mygo.App.IsPackaged() || os.Getenv("MIDWATCH_HOME") != "" {
		return desktop.ErrByHand
	}
	res, err := mygo.App.Path(mygo.PathResources)
	if err != nil {
		return err
	}
	return install(ctx, filepath.Join(res, "bin", "midwatch"), m.dir, func(ctx context.Context, bin string, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, bin, args...).CombinedOutput()
	})
}

// install puts a core in the data directory, where moving or updating the app
// does not pull it from under the watch, and makes it the system's service.
func install(ctx context.Context, from string, dir home.Dir, run func(ctx context.Context, bin string, args ...string) ([]byte, error)) error {
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	bin := filepath.Join(string(dir), "bin", "midwatch")
	if old, err := os.ReadFile(bin); err != nil || !bytes.Equal(old, b) {
		if err := os.MkdirAll(filepath.Dir(bin), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(bin+".new", b, 0o700); err != nil {
			return errors.Join(err, ignoreMissing(os.Remove(bin+".new")))
		}
		if err := os.Rename(bin+".new", bin); err != nil {
			return err
		}
	}
	if out, err := run(ctx, bin, "service", "install"); err != nil {
		if said := strings.TrimSpace(string(out)); said != "" {
			return errors.New(said)
		}
		return err
	}
	return nil
}

func ignoreMissing(err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
