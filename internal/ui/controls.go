package ui

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/widget"
)

type btnStyle uint8

const (
	btnGhost   btnStyle = iota // no background until hovered
	btnPlain                   // outlined
	btnPrimary                 // filled with the accent
)

func buttonW(ic, label string, h float32) float32 {
	switch {
	case label == "":
		return h
	case ic == "":
		return textW(label, 13, styleUI) + 26
	}
	return textW(label, 13, styleUI) + 26 + 22
}

// button draws a button and returns its width.
func (a *App) button(g *gfx, x, y, h float32, ic, label string, st btnStyle, tip string, tap func()) float32 {
	p := &a.pal
	w := buttonW(ic, label, h)
	hot := g.hover(x, y, w, h)
	fg := p.TextMuted
	switch st {
	case btnGhost:
		if hot {
			g.rrect(x, y, w, h, 7, p.BgHover, color.NRGBA{})
			fg = p.Text
		}
	case btnPlain:
		bg := p.BgSurface
		if hot {
			bg = p.BgRaised
		}
		g.rrect(x, y, w, h, 7, bg, p.Border)
		fg = p.Text
	case btnPrimary:
		bg := p.Accent
		if hot {
			bg = mix(bg, p.Text, 0.15)
		}
		g.rrect(x, y, w, h, 7, bg, color.NRGBA{})
		fg = p.OnAccent
	}
	tx := x + 13
	if ic != "" {
		const is = 16
		if label == "" {
			g.icon(x+(w-is)/2, y+(h-is)/2, is, ic, fg)
		} else {
			g.icon(x+11, y+(h-is)/2, is, ic, fg)
			tx += 22
		}
	}
	g.text(tx, y, h, label, fg, 13, styleUI)
	g.hit(x, y, w, h, tip, tap)
	return w
}

func mix(a, b color.NRGBA, t float32) color.NRGBA {
	f := func(x, y uint8) uint8 { return uint8(float32(x) + (float32(y)-float32(x))*t) }
	return color.NRGBA{R: f(a.R, b.R), G: f(a.G, b.G), B: f(a.B, b.B), A: a.A}
}

func chipW(s string) float32 { return textW(s, 11, styleUI) + 14 }

func chip(g *gfx, _ *Palette, x, y, h float32, s string, fg, bg color.NRGBA) float32 {
	w := chipW(s)
	g.rrect(x, y, w, h, h/2, bg, color.NRGBA{})
	g.text(x+7, y, h, s, fg, 11, styleUI)
	return w
}

type segment struct {
	label    string
	on       bool
	disabled bool
	tip      string
	tap      func()
}

func segmentsW(segs []segment) float32 {
	w := float32(4)
	for _, s := range segs {
		w += textW(s.label, 13, styleUI) + 22
	}
	return w
}

// segments draws a set of choices of which one is active.
func (a *App) segments(g *gfx, x, y, h float32, segs []segment) float32 {
	p := &a.pal
	total := segmentsW(segs)
	g.rrect(x, y, total, h, 8, p.BgSidebar, p.Border)
	cx := x + 2
	for _, s := range segs {
		w := textW(s.label, 13, styleUI) + 22
		fg := p.TextMuted
		switch {
		case s.disabled:
			fg = p.TextFaint
			fg.A = 0x90
		case s.on:
			g.rrect(cx, y+2, w, h-4, 6, p.BgRaised, p.Border)
			fg = p.Text
		case g.hover(cx, y, w, h):
			fg = p.Text
		}
		g.text(cx+11, y, h, s.label, fg, 13, styleUI)
		tap := s.tap
		if s.disabled {
			tap = nil
		}
		g.hit(cx, y, w, h, s.tip, tap)
		cx += w
	}
	return total
}

// navEntry is a text field that passes navigation keys to its owner.
type navEntry struct {
	widget.Entry
	onKey  func(fyne.KeyName) bool
	toggle func()      // Ctrl+B, which the field would otherwise swallow
	skip   func() bool // true while Tab must not move the focus here
}

// AcceptsTab keeps the focus in the field: Tab would move it behind an open popup.
func (e *navEntry) AcceptsTab() bool { return true }

func (e *navEntry) Disabled() bool { return e.skip != nil && e.skip() || e.Entry.Disabled() }

func (e *navEntry) TypedShortcut(s fyne.Shortcut) {
	if c, ok := s.(*desktop.CustomShortcut); ok && c.KeyName == fyne.KeyB && c.Modifier == fyne.KeyModifierControl {
		if e.toggle != nil {
			e.toggle()
		}
		return
	}
	e.Entry.TypedShortcut(s)
}

func newNavEntry(placeholder string, ic fyne.Resource) *navEntry {
	e := &navEntry{}
	e.ExtendBaseWidget(e)
	e.PlaceHolder = placeholder
	e.Icon = ic
	e.Scroll = fyne.ScrollNone
	return e
}

func (e *navEntry) TypedKey(ev *fyne.KeyEvent) {
	if e.onKey != nil && e.onKey(ev.Name) || ev.Name == fyne.KeyTab {
		return
	}
	e.Entry.TypedKey(ev)
}

// grip is the invisible handle between the sidebar and the diff.
type grip struct {
	widget.BaseWidget
	moved func(dx float32)
	done  func()
}

func newGrip(moved func(float32), done func()) *grip {
	g := &grip{moved: moved, done: done}
	g.ExtendBaseWidget(g)
	return g
}

func (g *grip) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(&fyne.Container{})
}
func (g *grip) Cursor() desktop.Cursor     { return desktop.HResizeCursor }
func (g *grip) Dragged(ev *fyne.DragEvent) { g.moved(ev.Dragged.DX) }
func (g *grip) DragEnd()                   { g.done() }
