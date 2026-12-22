package desktop

import (
	"embed"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/saltbo/midwatch/internal/store"
)

//go:embed icons/*.svg
var iconFiles embed.FS

func icon(name string) *ui.SVG {
	b, err := iconFiles.ReadFile("icons/" + name + ".svg")
	if err != nil {
		panic(err)
	}
	return ui.MustParseSVG(b)
}

var (
	chatIcon     = icon("message-circle")
	approveIcon  = icon("stamp")
	tasksIcon    = icon("list-checks")
	quotaIcon    = icon("gauge")
	projectIcon  = icon("folder")
	settingsIcon = icon("settings")
	plusIcon     = icon("plus")
	pauseIcon    = icon("pause")
	playIcon     = icon("play")
	linkIcon     = icon("external-link")
	okIcon       = icon("circle-check")
	warnIcon     = icon("triangle-alert")
	badIcon      = icon("circle-x")
	wheelIcon    = icon("ship-wheel")
	trashIcon    = icon("trash-2")
	sendIcon     = icon("send-horizontal")
	openIcon     = icon("chevron-right")
)

// The look: the system's own, with the blue of a night at sea, and the amber
// of a lantern for what waits for the user.
var (
	lantern = s.LightDark(s.RGB(180, 95, 6), s.RGB(245, 176, 65))
	calm    = s.LightDark(s.RGB(38, 92, 168), s.RGB(110, 168, 254))

	fill     = s.Of(s.Width(s.Fill), s.Height(s.Fill))
	page     = s.Of(s.Padding(20, 28, 40, 28), s.Gap(18), s.Width(s.Fill), s.MaxWidth(860))
	title    = s.Of(s.FontSize(20), s.FontWeight(s.Bold))
	heading  = s.Of(s.FontSize(13), s.FontWeight(s.Semibold))
	muted    = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	strong   = s.Of(s.FontWeight(s.Semibold))
	bar      = s.Of(s.Gap(8), s.Align(s.Center))
	card     = s.Of(s.Padding(14, 16), s.Gap(10), s.Radius(10), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Background(s.Palette.Background))
	rowStyle = s.Of(s.Padding(9, 12), s.Gap(10), s.Align(s.Center), s.Radius(8), s.Hover(s.Background(s.Palette.SurfaceHover)))
	grow     = s.Of(s.Grow(1), s.MinWidth(0))
)

func themes(c *ui.Context) {
	light, dark := ui.LightTheme(), ui.DarkTheme()
	light.Accent, light.AccentHover, light.AccentPressed, light.AccentText = s.RGB(38, 92, 168), s.RGB(32, 80, 148), s.RGB(26, 68, 128), s.RGB(255, 255, 255)
	dark.Accent, dark.AccentHover, dark.AccentPressed, dark.AccentText = s.RGB(62, 122, 210), s.RGB(76, 136, 222), s.RGB(50, 104, 186), s.RGB(255, 255, 255)
	c.SetThemes(light, dark)
}

func statusColor(status string) s.Color {
	switch status {
	case store.TaskApproval, store.TaskBlocked:
		return lantern
	case store.TaskDone:
		return s.Palette.Success
	case store.TaskQueued, store.TaskCancelled:
		return s.Palette.TextMuted
	}
	return calm
}

// iconButton is a small button that shows an icon, named for those who do not
// see it.
func iconButton(name string, i *ui.SVG, fn func()) ui.Element {
	return ui.Button("").Label(name).Tooltip(name).OnClick(fn).Children(func() { ui.Icon(i) })
}

// scroll is a page that scrolls, with its title in the window's title bar.
func scroll(fn func()) {
	ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Center)).Children(func() {
		ui.Column().Style(page).Children(fn)
	})
}

func empty(i *ui.SVG, head, text string) {
	ui.Column().Style(s.Align(s.Center), s.Gap(8), s.Padding(60, 20), s.Width(s.Fill)).Children(func() {
		ui.Icon(i).Style(s.Width(32), s.Height(32), s.TextColor(s.Palette.TextMuted))
		ui.Text(head).Style(strong)
		ui.Text(text).Style(muted, s.MaxWidth(380), s.TextAlign(s.Center))
	})
}

// setting is a row with what it is on the left and its control on the right.
func setting(name, hint string, control func()) {
	ui.Row().Style(s.Gap(16), s.Align(s.Center)).Children(func() {
		ui.Column().Style(grow, s.Gap(2)).Children(func() {
			ui.Text(name)
			if hint != "" {
				ui.Text(hint).Style(muted)
			}
		})
		control()
	})
}

// field is a text over the control it names.
func field(name, hint string, control func()) {
	ui.Column().Style(s.Gap(5)).Children(func() {
		ui.Text(name).Style(heading)
		control()
		if hint != "" {
			ui.Text(hint).Style(muted)
		}
	})
}

// danger is a button for what cannot be undone.
func danger(name string) ui.Element {
	return ui.Button(name).Style(s.TextColor(s.Palette.Danger))
}

// area is a field of several lines, as high as what is written needs.
func area(text *ui.Signal[string], name string, least, most int) *ui.TextAreaElement {
	in := ui.TextArea(text).Lines(least, most)
	in.Label(name).Style(s.MinHeight(0), s.Width(s.Fill))
	return in
}
