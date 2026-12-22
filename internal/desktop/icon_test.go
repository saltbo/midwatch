package desktop

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// TestIcon draws the app's icon and the one in the menu bar. They are written
// to the repository when MIDWATCH_ICONS is set.
func TestIcon(t *testing.T) {
	middle := s.Of(s.Align(s.Center), s.Justify(s.Center))
	app := ui.Render(func() {
		ui.Box().Style(fill, middle).Children(func() {
			ui.Box().Style(middle, s.Width(824), s.Height(824), s.Radius(185),
				ui.GradientFill(&ui.LinearGradient{From: s.RGB(36, 66, 134), To: s.RGB(9, 15, 38), Angle: 180}),
				s.Shadow(s.BoxShadow{Y: 10, Blur: 20, Color: s.RGBA(0, 0, 0, 0.3)})).Children(func() {
				ui.Icon(wheelIcon).Style(s.Width(560), s.Height(560), s.TextColor(s.RGB(250, 190, 88)))
			})
		})
	}, 1024, 1024, 1)

	// The menu bar tints a black shape: how dark a pixel is, is how solid.
	drawn := ui.Render(func() {
		ui.Box().Style(fill, middle, s.Background(s.RGB(255, 255, 255))).Children(func() {
			ui.Icon(wheelIcon).Style(s.Width(17), s.Height(17), s.TextColor(s.RGB(0, 0, 0)))
		})
	}, 18, 18, 2)
	tray := image.NewNRGBA(drawn.Bounds())
	solid := 0
	for y := range tray.Rect.Dy() {
		for x := range tray.Rect.Dx() {
			a := 255 - drawn.RGBAAt(x, y).R
			tray.SetNRGBA(x, y, color.NRGBA{A: a})
			if a > 128 {
				solid++
			}
		}
	}
	if solid < 100 || solid > 900 {
		t.Errorf("%d of %d pixels of the menu bar's icon are drawn", solid, 36*36)
	}
	if os.Getenv("MIDWATCH_ICONS") == "" {
		return
	}
	for file, img := range map[string]image.Image{"../../resources/icon.png": app, "../../cmd/midwatch-app/tray.png": tray} {
		f, err := os.Create(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
