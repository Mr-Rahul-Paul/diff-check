package ui

import (
	"fmt"
	"image/color"

	"diffdeck/internal/pr"

	"fyne.io/fyne/v2"
)

func center(cw, ch float32) func(w, h float32) box {
	return func(w, h float32) box {
		cw, ch := min(cw, w-24), min(ch, h-24)
		return box{(w - cw) / 2, (h - ch) * 0.4, cw, ch}
	}
}

func (a *App) dialogHead(g *gfx, c box, title string) {
	g.text(c.x+22, c.y+16, 28, title, a.pal.Text, 16, styleBold)
	a.button(g, c.x+c.w-44, c.y+14, 32, "x", "", btnGhost, "", a.closePopup)
}

func (a *App) openSettings() {
	if a.popup != nil {
		return
	}
	a.openPopup("settings", true, center(480, 326), func(g *gfx, c box) {
		p := &a.pal
		a.dialogHead(g, c, "Settings")
		y := c.y + 60
		row := func(label, sub string, control func(right, y float32)) {
			g.rect(c.x+22, y, c.w-44, 1, p.Border)
			if sub == "" {
				g.text(c.x+22, y, 54, label, p.Text, 13, styleUI)
			} else {
				g.text(c.x+22, y+9, 20, label, p.Text, 13, styleUI)
				g.text(c.x+22, y+28, 18, fitEnd(sub, c.w-110, 11, styleUI), p.TextMuted, 11, styleUI)
			}
			control(c.x+c.w-22, y+12)
		}
		row("Theme", "", func(right, y float32) {
			segs := []segment{
				{"Dark", a.cfg.Theme != "light", false, "", func() { a.setTheme("dark") }},
				{"Light", a.cfg.Theme == "light", false, "", func() { a.setTheme("light") }},
			}
			a.segments(g, right-segmentsW(segs), y, 30, segs)
		})
		y += 54
		row("Code size", "", func(right, y float32) {
			a.button(g, right-30, y, 30, "plus", "", btnPlain, "", func() { a.setFontSize(a.cfg.FontSize + 1) })
			s := fmt.Sprint(a.cfg.FontSize)
			g.text(right-30-22-textW(s, 13, styleUI)/2, y, 30, s, p.Text, 13, styleUI)
			a.button(g, right-104, y, 30, "minus", "", btnPlain, "", func() { a.setFontSize(a.cfg.FontSize - 1) })
		})
		y += 54
		row("Tab width", "", func(right, y float32) {
			var segs []segment
			for _, n := range []int{2, 4, 8} {
				segs = append(segs, segment{fmt.Sprint(n), a.cfg.TabWidth == n, false, "", func() { a.setTabWidth(n) }})
			}
			a.segments(g, right-segmentsW(segs), y, 30, segs)
		})
		y += 54
		status := "Asks the gh command line tool. Nothing else uses the network."
		if a.cfg.PREnabled && a.prReason != "" {
			status = a.prReason
		}
		row("Show the pull request of a branch", status, func(right, y float32) {
			a.toggle(g, right-38, y+4, a.cfg.PREnabled, func() { a.setPR(!a.cfg.PREnabled) })
		})
		y += 62
		g.rect(c.x+22, y, c.w-44, 1, p.Border)
		g.text(c.x+22, y+8, 24, "Diffdeck "+a.version+"  ·  read-only, never changes a repository", p.TextFaint, 11, styleUI)
	})
	a.popup.key = a.escCloses
}

func (a *App) escCloses(k fyne.KeyName) bool {
	if k == fyne.KeyEscape || k == fyne.KeyReturn {
		a.closePopup()
	}
	return true
}

func (a *App) toggle(g *gfx, x, y float32, on bool, tap func()) {
	p := &a.pal
	bg, kx := p.Border, x+3
	if on {
		bg, kx = p.Accent, x+19
	}
	g.rrect(x, y, 38, 22, 11, bg, color.NRGBA{})
	knob := p.Text
	if on {
		knob = p.OnAccent
	}
	g.rrect(kx, y+3, 16, 16, 8, knob, color.NRGBA{})
	g.hit(x, y, 38, 22, "", tap)
}

var shortcuts = [][2]string{
	{"j  k", "Next, previous file"},
	{"n  p", "Next, previous change"},
	{"v", "Mark viewed, go to the next file"},
	{"x", "Collapse or expand the file"},
	{"c", "Copy the current change for the agent"},
	{"b", "Choose a branch"},
	{"1  2  3", "All, committed, uncommitted"},
	{"/", "Filter files by name"},
	{"r", "Refresh now"},
	{"Space", "Page down (Shift: page up)"},
	{"g  G", "Go to the top, to the end"},
	{"Ctrl+B", "Show or hide the folders"},
	{"Shift+wheel", "Scroll long lines sideways"},
	{"?", "This list"},
}

func (a *App) openShortcuts() {
	if a.popup != nil {
		return
	}
	const rowH = float32(29)
	a.openPopup("keys", true, center(460, 72+rowH*float32(len(shortcuts))+10), func(g *gfx, c box) {
		p := &a.pal
		a.dialogHead(g, c, "Keyboard shortcuts")
		y := c.y + 60
		for _, s := range shortcuts {
			if y+rowH > c.y+c.h-4 {
				break
			}
			w := textW(s[0], 12, styleMono) + 16
			g.rrect(c.x+22, y+3, w, rowH-7, 5, p.BgSurface, p.Border)
			g.text(c.x+30, y, rowH-1, s[0], p.Text, 12, styleMono)
			g.text(c.x+142, y, rowH-1, s[1], p.TextMuted, 13, styleUI)
			y += rowH
		}
	})
	a.popup.key = a.escCloses
}

func (a *App) openPR() {
	if a.prInfo == nil {
		return
	}
	url := a.prInfo.URL
	go func() {
		if err := pr.OpenURL(url); err != nil {
			a.onUI(func() { a.toast("Could not open the browser") })
		}
	}()
}

func (a *App) openPRMenu(at fyne.Position) {
	if a.prInfo == nil {
		return
	}
	url := a.prInfo.URL // a refresh may clear prInfo while the menu is open
	a.openMenu(at, []menuItem{
		{"external", "Open in browser", a.openPR},
		{"copy", "Copy link", func() { a.copyText(url, "Link copied") }},
	})
}
