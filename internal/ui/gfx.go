package ui

import (
	"image"
	"image/color"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/widget"
)

// This file is a small immediate-mode layer on top of Fyne's canvas primitives.
//
// Every pane is one widget with one draw function. Drawing re-emits the visible content into
// pooled primitives, so the number of live objects depends on the window size and never on the
// size of the diff. Fyne caches text textures by content, which makes re-emitting cheap.

var (
	styleUI   = fyne.TextStyle{}
	styleBold = fyne.TextStyle{Bold: true}
	styleMono = fyne.TextStyle{Monospace: true}
)

type box struct{ x, y, w, h float32 }

func (b box) has(x, y float32) bool {
	return x >= b.x && x < b.x+b.w && y >= b.y && y < b.y+b.h
}

// region is an interactive area emitted while drawing. The last one drawn wins.
type region struct {
	box
	tap  func()
	alt  func(abs fyne.Position)
	tip  string
	drag func(dx, dy float32) // press-and-drag target (scroll bars)
	text bool                 // clickable, but keep the normal pointer
}

type gfx struct {
	objs    []fyne.CanvasObject
	rects   []*canvas.Rectangle
	texts   []*canvas.Text
	images  map[iconKey][]*canvas.Image
	usedImg map[iconKey]int
	pics    []*canvas.Image
	nr, nt  int
	np      int
	regions []region
	hovers  []box
	mx, my  float32
	inside  bool
}

func (g *gfx) begin() {
	g.objs = g.objs[:0]
	g.nr, g.nt, g.np = 0, 0, 0
	g.regions = g.regions[:0]
	g.hovers = g.hovers[:0]
	if g.images == nil {
		g.images = map[iconKey][]*canvas.Image{}
		g.usedImg = map[iconKey]int{}
	}
	for k := range g.usedImg {
		g.usedImg[k] = 0
	}
}

func (g *gfx) rect(x, y, w, h float32, fill color.NRGBA) *canvas.Rectangle {
	return g.rrect(x, y, w, h, 0, fill, color.NRGBA{})
}

func (g *gfx) rrect(x, y, w, h, radius float32, fill, stroke color.NRGBA) *canvas.Rectangle {
	var r *canvas.Rectangle
	if g.nr < len(g.rects) {
		r = g.rects[g.nr]
	} else {
		r = canvas.NewRectangle(fill)
		g.rects = append(g.rects, r)
	}
	g.nr++
	r.FillColor = fill
	r.CornerRadius = radius
	r.TopLeftCornerRadius, r.TopRightCornerRadius = 0, 0
	r.BottomLeftCornerRadius, r.BottomRightCornerRadius = 0, 0
	r.Shadow = canvas.Shadow{}
	r.StrokeColor, r.StrokeWidth = nil, 0
	if stroke.A > 0 {
		r.StrokeColor, r.StrokeWidth = stroke, 1
	}
	r.Move(fyne.NewPos(x, y))
	r.Resize(fyne.NewSize(max(w, 0), max(h, 0)))
	g.objs = append(g.objs, r)
	return r
}

// text draws s vertically centred in a row that starts at y and is h high. It returns the width.
func (g *gfx) text(x, y, h float32, s string, col color.NRGBA, size float32, style fyne.TextStyle) float32 {
	if s == "" {
		return 0
	}
	var t *canvas.Text
	if g.nt < len(g.texts) {
		t = g.texts[g.nt]
	} else {
		t = canvas.NewText("", col)
		g.texts = append(g.texts, t)
	}
	g.nt++
	t.Text, t.Color, t.TextSize, t.TextStyle = s, col, size, style
	sz := textSize(s, size, style)
	t.Move(fyne.NewPos(x, y+(h-sz.Height)/2))
	t.Resize(sz)
	g.objs = append(g.objs, t)
	return sz.Width
}

func (g *gfx) icon(x, y, size float32, name string, col color.NRGBA) {
	k := iconKey{name, col}
	n := g.usedImg[k]
	pool := g.images[k]
	var im *canvas.Image
	if n < len(pool) {
		im = pool[n]
	} else {
		im = canvas.NewImageFromResource(icon(name, col))
		im.FillMode = canvas.ImageFillContain
		g.images[k] = append(pool, im)
	}
	g.usedImg[k] = n + 1
	im.Move(fyne.NewPos(x, y))
	im.Resize(fyne.NewSize(size, size))
	g.objs = append(g.objs, im)
}

// picture draws a decoded image stretched to the given size.
func (g *gfx) picture(x, y, w, h float32, img image.Image) {
	if g.np == len(g.pics) {
		g.pics = append(g.pics, &canvas.Image{FillMode: canvas.ImageFillStretch})
	}
	im := g.pics[g.np]
	g.np++
	im.Move(fyne.NewPos(x, y))
	im.Resize(fyne.NewSize(w, h))
	if im.Image != img {
		im.Image = img
		im.Refresh()
	}
	g.objs = append(g.objs, im)
}

// hover reports whether the pointer is over the area, and remembers that the answer mattered.
func (g *gfx) hover(x, y, w, h float32) bool {
	b := box{x, y, w, h}
	g.hovers = append(g.hovers, b)
	return g.inside && b.has(g.mx, g.my)
}

func (g *gfx) hit(x, y, w, h float32, tip string, tap func()) {
	g.regions = append(g.regions, region{box: box{x, y, w, h}, tap: tap, tip: tip})
}

func (g *gfx) at(x, y float32) *region {
	for i := len(g.regions) - 1; i >= 0; i-- {
		if g.regions[i].has(x, y) {
			return &g.regions[i]
		}
	}
	return nil
}

func (g *gfx) hoverMask() uint64 {
	h := uint64(1469598103934665603)
	for i, b := range g.hovers {
		if g.inside && b.has(g.mx, g.my) {
			h = (h ^ uint64(i+1)) * 1099511628211
		}
	}
	return h
}

// --- text measuring -----------------------------------------------------------------------

type measureKey struct {
	s     string
	size  float32
	style fyne.TextStyle
}

var measured = map[measureKey]fyne.Size{}

func textSize(s string, size float32, style fyne.TextStyle) fyne.Size {
	k := measureKey{s, size, style}
	if v, ok := measured[k]; ok {
		return v
	}
	if len(measured) > 20000 {
		clear(measured)
	}
	v := fyne.MeasureText(s, size, style)
	measured[k] = v
	return v
}

func textW(s string, size float32, style fyne.TextStyle) float32 {
	return textSize(s, size, style).Width
}

// fitEnd shortens s with a trailing ellipsis so that it is at most w wide.
func fitEnd(s string, w, size float32, style fyne.TextStyle) string {
	return fit(s, w, size, style, func(r []rune, n int) string { return string(r[:n]) + "…" })
}

// fitStart keeps the end of s, which is the useful part of a path.
func fitStart(s string, w, size float32, style fyne.TextStyle) string {
	return fit(s, w, size, style, func(r []rune, n int) string { return "…" + string(r[len(r)-n:]) })
}

func fit(s string, w, size float32, style fyne.TextStyle, cut func([]rune, int) string) string {
	if s == "" || w <= 0 {
		return ""
	}
	if textW(s, size, style) <= w {
		return s
	}
	r := []rune(s)
	lo, hi := 0, len(r)-1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if fyne.MeasureText(cut(r, mid), size, style).Width <= w {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	if lo == 0 {
		return ""
	}
	return cut(r, lo)
}

// wrapText breaks text into lines no wider than w. Newlines are kept.
func wrapText(s string, w, size float32, style fyne.TextStyle) []string {
	var out []string
	for _, para := range strings.Split(s, "\n") {
		line := ""
		for _, word := range strings.Fields(para) {
			try := word
			if line != "" {
				try = line + " " + word
			}
			if fyne.MeasureText(try, size, style).Width <= w {
				line = try
				continue
			}
			if line != "" {
				out = append(out, line)
			}
			for fyne.MeasureText(word, size, style).Width > w && utf8.RuneCountInString(word) > 1 {
				r := []rune(word)
				n := len(r) - 1
				for n > 1 && fyne.MeasureText(string(r[:n]), size, style).Width > w {
					n--
				}
				out = append(out, string(r[:n]))
				word = string(r[n:])
			}
			line = word
		}
		out = append(out, line)
	}
	return out
}

// --- pane: the widget behind every custom-drawn area ----------------------------------------

type pane struct {
	widget.BaseWidget
	app      *App
	g        gfx
	draw     func(g *gfx, w, h float32)
	min      fyne.Size // zero: the parent layout decides
	onScroll func(*fyne.ScrollEvent)
	cursor   desktop.Cursor
	mask     uint64
	scale    float32
	bg       *canvas.Rectangle
}

func newPane(a *App, draw func(g *gfx, w, h float32)) *pane {
	p := &pane{app: a, draw: draw, bg: canvas.NewRectangle(color.Transparent)}
	p.ExtendBaseWidget(p)
	return p
}

func (p *pane) CreateRenderer() fyne.WidgetRenderer { return &paneRenderer{p: p} }

func (p *pane) redraw() {
	sz := p.Size()
	p.g.begin()
	// bg takes part in the tree so that refreshing it repaints the window. Refreshing the pane
	// itself would also work, but it throws away every icon texture on each frame.
	p.bg.Resize(sz)
	p.g.objs = append(p.g.objs, p.bg)
	if s := p.app.scale(); s != p.scale {
		p.scale = s
		for _, pool := range p.g.images {
			for _, im := range pool {
				im.Refresh() // icons are bitmaps made for one display scale
			}
		}
	}
	if sz.Width > 0 && sz.Height > 0 && p.draw != nil {
		p.draw(&p.g, sz.Width, sz.Height)
	}
	p.mask = p.g.hoverMask()
	canvas.Refresh(p.bg)
}

func (p *pane) Tapped(ev *fyne.PointEvent) {
	p.app.hideTip()
	if r := p.g.at(ev.Position.X, ev.Position.Y); r != nil && r.tap != nil {
		r.tap()
	}
}

func (p *pane) TappedSecondary(ev *fyne.PointEvent) {
	p.app.hideTip()
	if r := p.g.at(ev.Position.X, ev.Position.Y); r != nil && r.alt != nil {
		r.alt(ev.AbsolutePosition)
	}
}

func (p *pane) MouseIn(ev *desktop.MouseEvent) { p.MouseMoved(ev) }

func (p *pane) MouseMoved(ev *desktop.MouseEvent) {
	p.g.mx, p.g.my, p.g.inside = ev.Position.X, ev.Position.Y, true
	r := p.g.at(ev.Position.X, ev.Position.Y)
	p.cursor = desktop.DefaultCursor
	tip := ""
	if r != nil {
		tip = r.tip
		if r.tap != nil && r.drag == nil && !r.text {
			p.cursor = desktop.PointerCursor
		}
	}
	p.app.offerTip(tip, ev.AbsolutePosition)
	if p.g.hoverMask() != p.mask {
		p.redraw()
	}
}

func (p *pane) MouseOut() {
	p.g.inside = false
	p.app.hideTip()
	if p.g.hoverMask() != p.mask {
		p.redraw()
	}
}

func (p *pane) Cursor() desktop.Cursor {
	if p.cursor == nil {
		return desktop.DefaultCursor
	}
	return p.cursor
}

type paneRenderer struct {
	p    *pane
	last fyne.Size
}

func (r *paneRenderer) Layout(sz fyne.Size) {
	if sz != r.last {
		r.last = sz
		r.p.redraw()
	}
}

func (r *paneRenderer) MinSize() fyne.Size {
	return r.p.min
}
func (r *paneRenderer) Refresh() {
	r.last = r.p.Size()
	r.p.redraw()
}
func (r *paneRenderer) Objects() []fyne.CanvasObject { return r.p.g.objs }
func (r *paneRenderer) Destroy()                     {}
func (r *paneRenderer) IsClip()                      {}

// --- scrolling ------------------------------------------------------------------------------

// scroller holds one vertical scroll position. Offsets are float64 because a long diff is
// millions of pixels tall, which is beyond exact float32 range.
type scroller struct {
	off, target   float64
	content, view float64
	anim          *fyne.Animation
	from, done    float64 // where the running glide started, and how much of it is over (0 to 1)
	changed       func()
	user          func() // called when the pointer moves the content
}

func (s *scroller) max() float64 { return math.Max(0, s.content-s.view) }

func (s *scroller) clamp(v float64) float64 { return math.Max(0, math.Min(v, s.max())) }

func (s *scroller) stop() {
	if s.anim != nil {
		s.anim.Stop()
		s.anim = nil
	}
}

func (s *scroller) jump(v float64) {
	s.stop()
	s.off = s.clamp(v)
	s.target = s.off
	if s.changed != nil {
		s.changed()
	}
}

func (s *scroller) glide(v float64, d time.Duration) {
	v = s.clamp(v)
	s.stop()
	s.target = v
	s.from, s.done = s.off, 0
	if math.Abs(v-s.from) < 1 {
		s.jump(v)
		return
	}
	// Do not animate across a huge distance: show the last screenful of the movement.
	if limit := s.view * 1.5; math.Abs(v-s.from) > limit && limit > 0 {
		s.from = v - math.Copysign(limit, v-s.from)
	}
	s.anim = fyne.NewAnimation(d, func(p float32) {
		s.done = float64(p)
		s.off = s.clamp(s.from + (s.target-s.from)*s.done)
		if p >= 1 {
			s.anim = nil
		}
		if s.changed != nil {
			s.changed()
		}
	})
	s.anim.Curve = func(p float32) float32 { q := 1 - p; return 1 - q*q*q }
	s.anim.Start()
}

// rebase adjusts a running glide after the content changed: what was at the current position is
// now at off, and what the glide was heading for is now at target.
func (s *scroller) rebase(off, target float64) {
	if s.anim == nil || s.done > 0.97 {
		s.jump(target)
		return
	}
	s.off, s.target = s.clamp(off), s.clamp(target)
	s.from = (s.off - s.target*s.done) / (1 - s.done)
	if s.changed != nil {
		s.changed()
	}
}

func (s *scroller) byUser() {
	if s.user != nil {
		s.user()
	}
}

// wheel applies a scroll event. Mouse-wheel notches glide; touchpad movement is followed 1:1.
func (s *scroller) wheel(dy float32) {
	s.byUser()
	notches := math.Abs(float64(dy)) / 12.5
	if notches >= 2 && math.Abs(notches-math.Round(notches)) < 0.001 {
		s.glide(s.target-float64(dy)*1.7, 130*time.Millisecond)
		return
	}
	s.jump(s.off - float64(dy))
}

// bar draws the scroll bar at the right edge and returns its thumb.
func (s *scroller) bar(g *gfx, a *App, x, y, w, h float32) {
	if s.max() <= 0 || h < 40 {
		return
	}
	thumb := max(float32(s.view/s.content)*h, 32)
	ty := y + float32(s.off/s.max())*(h-thumb)
	hot := g.hover(x-4, y, w+4, h)
	col := a.pal.ScrollBar
	tw := w - 5
	if hot {
		tw = w - 3
		col.A = 0xB0
	}
	g.rrect(x+w-tw-2, ty+2, tw, thumb-4, tw/2, col, color.NRGBA{})
	g.regions = append(g.regions, region{box: box{x - 4, y, w + 4, h}, drag: func(_, dy float32) { s.dragBy(dy, h) }, tap: func() {
		// A click on the track moves one page towards the pointer.
		s.byUser()
		if g.my < ty {
			s.glide(s.off-s.view*0.9, 150*time.Millisecond)
		} else if g.my > ty+thumb {
			s.glide(s.off+s.view*0.9, 150*time.Millisecond)
		}
	}})
}

// dragBy converts a thumb movement into a scroll offset.
func (s *scroller) dragBy(dy, trackH float32) {
	thumb := math.Max(s.view/s.content*float64(trackH), 32)
	s.byUser()
	if free := float64(trackH) - thumb; free > 0 {
		s.jump(s.off + float64(dy)/free*s.max())
	}
}

// scrollPane is a pane that scrolls. It is separate because Fyne treats a small pointer
// movement on a draggable widget as a drag, which would swallow clicks on ordinary buttons.
type scrollPane struct {
	pane
	sc       scroller
	dragging bool
	drag     func(dx, dy float32)
	start    fyne.Position
	moved    float32
}

func newScrollPane(a *App, draw func(g *gfx, w, h float32)) *scrollPane {
	p := &scrollPane{pane: pane{app: a, draw: draw, bg: canvas.NewRectangle(color.Transparent)}}
	p.sc.changed = p.redraw
	p.ExtendBaseWidget(p)
	return p
}

func (p *scrollPane) Scrolled(ev *fyne.ScrollEvent) {
	p.app.hideTip()
	if p.onScroll != nil {
		p.onScroll(ev)
		return
	}
	p.sc.wheel(ev.Scrolled.DY)
}

func (p *scrollPane) Dragged(ev *fyne.DragEvent) {
	if !p.dragging {
		p.dragging = true
		p.moved = 0
		p.drag = nil
		p.start = ev.Position.SubtractXY(ev.Dragged.DX, ev.Dragged.DY)
		if r := p.g.at(p.start.X, p.start.Y); r != nil {
			p.drag = r.drag
		}
	}
	p.moved += float32(math.Abs(float64(ev.Dragged.DX)) + math.Abs(float64(ev.Dragged.DY)))
	if p.drag != nil {
		p.drag(ev.Dragged.DX, ev.Dragged.DY)
	}
}

func (p *scrollPane) DragEnd() {
	p.dragging = false
	if p.drag == nil && p.moved < 8 { // a click with a slightly unsteady hand is still a click
		p.Tapped(&fyne.PointEvent{Position: p.start})
	}
	p.drag = nil
}
