package ui

import (
	"image/color"
	"math"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
)

// popup is one floating card: a dropdown, a menu or a dialog. It is a single pane that covers
// the window, so a click anywhere outside the card closes it.
type popup struct {
	id      string
	pane    *scrollPane
	entry   *navEntry
	entryAt box
	obj     *fyne.Container
	key     func(fyne.KeyName) bool
	card    box
}

// openPopup shows a card. place decides where it goes for a given window size, so popups stay
// in the right spot when the window is resized. body draws inside the card.
func (a *App) openPopup(id string, dim bool, place func(w, h float32) box, body func(g *gfx, c box)) *popup {
	return a.openLayer(id, func(pp *popup, g *gfx, w, h float32) {
		p := &a.pal
		if dim {
			g.rect(0, 0, w, h, p.Scrim)
		}
		g.regions = append(g.regions, region{box: box{0, 0, w, h}, text: true, tap: a.closePopup, alt: func(fyne.Position) { a.closePopup() }})
		c := place(w, h)
		c.x = min(max(c.x, 8), max(w-c.w-8, 8))
		c.y = min(max(c.y, 8), max(h-c.h-8, 8))
		pp.card = c
		r := g.rrect(c.x, c.y, c.w, c.h, 11, p.BgRaised, p.Border)
		r.Shadow = canvas.Shadow{Color: p.Shadow, BlurRadius: 24, Offset: fyne.NewPos(0, 8)}
		g.regions = append(g.regions, region{box: c, text: true, tap: func() {}, alt: func(fyne.Position) {}})
		body(g, c)
		if pp.entry != nil {
			pp.entry.Move(fyne.NewPos(pp.entryAt.x, pp.entryAt.y))
			pp.entry.Resize(fyne.NewSize(pp.entryAt.w, pp.entryAt.h))
		}
	})
}

// openLayer covers the window with whatever draw paints, and replaces any open popup.
func (a *App) openLayer(id string, draw func(pp *popup, g *gfx, w, h float32)) *popup {
	a.closePopup()
	pp := &popup{id: id}
	pp.pane = newScrollPane(a, func(g *gfx, w, h float32) { draw(pp, g, w, h) })
	pp.obj = &fyne.Container{Layout: fillLayout{}, Objects: []fyne.CanvasObject{pp.pane}}
	a.popup = pp
	a.popupLayer.Objects = []fyne.CanvasObject{pp.obj}
	a.popupLayer.Refresh()
	pp.obj.Resize(a.popupLayer.Size())
	return pp
}

// fillLayout stretches the first object and leaves the others where they were put.
type fillLayout struct{}

func (fillLayout) Layout(o []fyne.CanvasObject, s fyne.Size) {
	if len(o) > 0 {
		o[0].Move(fyne.NewPos(0, 0))
		o[0].Resize(s)
	}
}
func (fillLayout) MinSize([]fyne.CanvasObject) fyne.Size { return fyne.NewSize(1, 1) }

func (pp *popup) addEntry(a *App, e *navEntry) {
	pp.entry = e
	pp.obj.Objects = append(pp.obj.Objects, e)
	pp.pane.redraw()
	pp.obj.Refresh()
	a.win.Canvas().Focus(e)
}

func (a *App) closePopup() {
	if a.popup == nil {
		return
	}
	a.popup = nil
	a.hideTip()
	a.win.Canvas().Unfocus()
	a.popupLayer.Objects = nil
	a.popupLayer.Refresh()
	a.top.redraw()
	a.toolbar.redraw()
}

// --- menu -----------------------------------------------------------------------------------

type menuItem struct {
	icon, label string
	run         func()
}

func (a *App) openMenu(at fyne.Position, items []menuItem) {
	const rowH = float32(32)
	w := float32(160)
	for _, it := range items {
		w = max(w, textW(it.label, 13, styleUI)+60)
	}
	a.openPopup("menu", false, func(_, _ float32) box {
		return box{at.X, at.Y, w, rowH*float32(len(items)) + 10}
	}, func(g *gfx, c box) {
		p := &a.pal
		y := c.y + 5
		for _, it := range items {
			if g.hover(c.x+5, y, c.w-10, rowH) {
				g.rrect(c.x+5, y, c.w-10, rowH, 7, p.BgHover, color.NRGBA{})
			}
			g.icon(c.x+16, y+9, 14, it.icon, p.TextMuted)
			g.text(c.x+40, y, rowH, it.label, p.Text, 13, styleUI)
			g.hit(c.x+5, y, c.w-10, rowH, "", func() { a.closePopup(); it.run() })
			y += rowH
		}
	})
}

// --- searchable list ------------------------------------------------------------------------

type pickItem struct {
	icon   string
	title  string
	sub    string
	right  string
	badges []badge
	on     bool
	search string // lower case text the query is matched against
	run    func()
}

type badge struct {
	text string
	col  color.NRGBA
}

type picker struct {
	a        *App
	pp       *popup
	items    []pickItem
	shown    []pickItem
	hi       int
	note     string // one line under the search box
	empty    string
	foot     string // action at the bottom
	footRun  func()
	query    string
	tab      func()
	onQuery  func(q string) // when set, the owner supplies the items for each query
	rowH     float32
	listTop  float32
	listH    float32
	keepOpen bool
	stale    bool // the list still belongs to an earlier query; nothing can be picked
	enter    bool // Enter was pressed meanwhile
}

const pickerHead float32 = 52

func (a *App) openPicker(id string, dim bool, placeholder string, k *picker, place func(w, h float32) box) {
	k.a = a
	if k.rowH == 0 {
		k.rowH = 48
	}
	k.pp = a.openPopup(id, dim, func(w, h float32) box {
		// Only whole rows are shown, because nothing can clip a row at the edge of the card.
		c := place(w, h)
		if room := c.h - k.chrome(); float32(len(k.shown))*k.rowH > room && room > k.rowH {
			c.h -= room - float32(int(room/k.rowH))*k.rowH
		}
		return c
	}, k.paint)
	k.pp.pane.onScroll = func(ev *fyne.ScrollEvent) { k.pp.pane.sc.wheel(ev.Scrolled.DY) }
	e := newNavEntry(placeholder, icon("search", a.pal.TextFaint))
	e.onKey = k.key
	e.OnChanged = func(q string) {
		k.query = strings.TrimSpace(q)
		k.hi = 0
		k.pp.pane.sc.off = 0
		if k.onQuery != nil {
			k.onQuery(k.query)
			return
		}
		k.refilter()
	}
	k.refilter()
	for i, it := range k.shown {
		if it.on {
			k.hi = i
		}
	}
	k.pp.addEntry(a, e)
	k.reveal()
}

func (k *picker) refilter() {
	q := strings.ToLower(k.query)
	k.shown = k.shown[:0]
	for _, it := range k.items {
		if k.onQuery != nil || q == "" || strings.Contains(it.search, q) {
			k.shown = append(k.shown, it)
		}
	}
	k.hi = min(k.hi, max(len(k.shown)-1, 0))
	k.pp.pane.redraw()
}

func (k *picker) key(n fyne.KeyName) bool {
	move := func(d int) bool {
		if len(k.shown) > 0 {
			k.hi = min(max(k.hi+d, 0), len(k.shown)-1)
			k.reveal()
		}
		return true
	}
	switch n {
	case fyne.KeyEscape:
		k.a.closePopup()
		return true
	case fyne.KeyDown:
		return move(1)
	case fyne.KeyUp:
		return move(-1)
	case fyne.KeyPageDown:
		return move(8)
	case fyne.KeyPageUp:
		return move(-8)
	case fyne.KeyTab:
		if k.tab != nil {
			k.tab()
		}
		return true
	case fyne.KeyReturn, fyne.KeyEnter:
		k.pick(k.hi)
		return true
	}
	return false
}

func (k *picker) reveal() {
	sc := &k.pp.pane.sc
	top, bot := float64(float32(k.hi)*k.rowH), float64(float32(k.hi+1)*k.rowH)
	if top < sc.off {
		sc.off = top
	} else if bot > sc.off+float64(k.listH) {
		sc.off = bot - float64(k.listH)
	}
	sc.target = sc.off
	k.pp.pane.redraw()
}

func (k *picker) head() float32 {
	if k.note != "" {
		return pickerHead + 24
	}
	return pickerHead
}

func (k *picker) bottom() float32 {
	if k.foot != "" {
		return 44
	}
	return 6
}

func (k *picker) chrome() float32 { return k.head() + k.bottom() }

func (k *picker) pick(i int) {
	if k.stale {
		k.enter = true
		return
	}
	if i < 0 || i >= len(k.shown) {
		return
	}
	run := k.shown[i].run
	if !k.keepOpen {
		k.a.closePopup()
	}
	run()
}

func (k *picker) paint(g *gfx, c box) {
	p := &k.a.pal
	head, foot := k.head(), k.bottom()
	if k.pp != nil {
		k.pp.entryAt = box{c.x + 8, c.y + 8, c.w - 16, 36}
	}
	k.listTop, k.listH = c.y+head, c.h-head-foot
	if k.pp == nil {
		return
	}
	sc := &k.pp.pane.sc
	sc.view, sc.content = float64(k.listH), float64(k.rowH*float32(len(k.shown)))
	sc.off = sc.clamp(sc.off)

	first := int(math.Round(sc.off / float64(k.rowH)))
	for i := max(first, 0); i < len(k.shown); i++ {
		y := k.listTop + float32(i-first)*k.rowH
		if y+k.rowH > k.listTop+k.listH+1 {
			break
		}
		k.paintRow(g, i, c.x+6, y, c.w-12)
	}
	if len(k.shown) == 0 {
		s := k.empty
		if s == "" {
			s = "Nothing matches"
		}
		g.text(c.x+(c.w-textW(s, 13, styleUI))/2, k.listTop+20, 24, s, p.TextFaint, 13, styleUI)
	}
	sc.bar(g, k.a, c.x+c.w-12, k.listTop, 10, k.listH)

	// Head and foot are drawn over the rows, which hides rows that are half scrolled out.
	cover := func(y, h float32) {
		g.rect(c.x+1, y, c.w-2, h, p.BgRaised)
		g.regions = append(g.regions, region{box: box{c.x, y, c.w, h}, text: true, tap: func() {}})
	}
	cover(c.y+11, head-11)
	r := g.rrect(c.x+1, c.y+1, c.w-2, 22, 10, p.BgRaised, color.NRGBA{})
	r.BottomLeftCornerRadius, r.BottomRightCornerRadius = 0, 0
	if k.note != "" {
		g.text(c.x+16, c.y+pickerHead-4, 20, fitEnd(k.note, c.w-32, 11, styleUI), p.TextFaint, 11, styleUI)
	}
	cover(c.y+c.h-foot, foot-11+5)
	if foot > 11 {
		g.rrect(c.x+1, c.y+c.h-24, c.w-2, 23, 10, p.BgRaised, color.NRGBA{})
	}
	if k.foot != "" {
		g.rect(c.x+1, c.y+c.h-foot, c.w-2, 1, p.Border)
		k.a.button(g, c.x+6, c.y+c.h-foot+6, 32, "", k.foot, btnGhost, "", k.footRun)
	}
}

func (k *picker) paintRow(g *gfx, i int, x, y, w float32) {
	p := &k.a.pal
	it := k.shown[i]
	hot := g.hover(x, max(y, k.listTop), w, min(y+k.rowH, k.listTop+k.listH)-max(y, k.listTop))
	if i == k.hi {
		g.rrect(x, y+1, w, k.rowH-2, 8, p.BgSelected, color.NRGBA{})
	} else if hot {
		g.rrect(x, y+1, w, k.rowH-2, 8, p.BgHover, color.NRGBA{})
	}
	g.hit(x, y, w, k.rowH, "", func() { k.pick(i) })
	ic, ico := it.icon, p.TextFaint
	if it.on {
		ic, ico = "check", p.Accent
	}
	g.icon(x+11, y+(k.rowH-14)/2, 14, ic, ico)
	tx, right := x+36, x+w-14
	ty, th := y, k.rowH
	if it.sub != "" {
		ty, th = y+6, 20
		g.text(tx, y+25, 17, fitEnd(it.sub, right-tx, 11, styleUI), p.TextMuted, 11, styleUI)
	}
	if it.right != "" {
		right -= textW(it.right, 11, styleUI)
		g.text(right, ty, th, it.right, p.TextFaint, 11, styleUI)
		right -= 10
	}
	for j := len(it.badges) - 1; j >= 0; j-- {
		b := it.badges[j]
		if right-chipW(b.text) < tx+90 {
			break
		}
		right -= chipW(b.text)
		chip(g, p, right, ty+(th-16)/2, 16, b.text, b.col, soft(b.col))
		right -= 6
	}
	g.text(tx, ty, th, fitEnd(it.title, right-tx-4, 13, styleBold), p.Text, 13, styleBold)
}

// --- tooltips and toasts --------------------------------------------------------------------

type floating struct {
	text  string
	timer *time.Timer
	seq   int
}

func (a *App) offerTip(s string, at fyne.Position) {
	if s == a.tip.text {
		a.tipAt = at
		return
	}
	a.hideTip()
	a.tip.text, a.tipAt = s, at
	if s == "" {
		return
	}
	seq := a.tip.seq
	a.tip.timer = time.AfterFunc(550*time.Millisecond, func() {
		a.onUI(func() {
			if a.tip.seq == seq {
				a.showTip()
			}
		})
	})
}

func (a *App) hideTip() {
	a.tip.seq++
	if a.tip.timer != nil {
		a.tip.timer.Stop()
		a.tip.timer = nil
	}
	a.tip.text = ""
	if a.tipLayer != nil && len(a.tipLayer.Objects) > 0 {
		a.tipLayer.Objects = nil
		a.tipLayer.Refresh()
	}
}

func (a *App) showTip() {
	win := a.win.Canvas().Size()
	lines := wrapText(a.tip.text, min(420, win.Width-48), 12, styleUI)
	w := float32(0)
	for _, l := range lines {
		w = max(w, textW(l, 12, styleUI))
	}
	w, h := w+20, float32(len(lines))*17+11
	x := min(max(a.tipAt.X-w/2, 8), win.Width-w-8)
	y := a.tipAt.Y + 22
	if y+h > win.Height-8 {
		y = a.tipAt.Y - h - 12
	}
	a.tipLayer.Objects = a.bubble(x, y, w, h, 17, lines, a.pal.Text)
	a.tipLayer.Refresh()
}

func (a *App) bubble(x, y, w, h, lineH float32, lines []string, col color.NRGBA) []fyne.CanvasObject {
	var g gfx
	g.begin()
	r := g.rrect(x, y, w, h, 7, a.pal.BgRaised, a.pal.Border)
	r.Shadow = canvas.Shadow{Color: a.pal.Shadow, BlurRadius: 12, Offset: fyne.NewPos(0, 4)}
	top := y + (h-float32(len(lines))*lineH)/2
	for i, l := range lines {
		g.text(x+10, top+float32(i)*lineH, lineH, l, col, 12, styleUI)
	}
	return append([]fyne.CanvasObject(nil), g.objs...)
}

func (a *App) toast(s string) {
	if a.toastTimer.timer != nil {
		a.toastTimer.timer.Stop()
	}
	a.toastTimer.text = s
	a.toastTimer.seq++
	a.placeToast()
	seq := a.toastTimer.seq
	a.toastTimer.timer = time.AfterFunc(2200*time.Millisecond, func() {
		a.onUI(func() {
			if a.toastTimer.seq == seq {
				a.toastTimer.text = ""
				a.toastLayer.Objects = nil
				a.toastLayer.Refresh()
			}
		})
	})
}

func (a *App) placeToast() {
	win := a.win.Canvas().Size()
	s := fitEnd(a.toastTimer.text, win.Width-60, 12, styleUI)
	w := textW(s, 12, styleUI) + 20
	a.toastLayer.Objects = a.bubble((win.Width-w)/2, win.Height-60, w, 32, 18, []string{s}, a.pal.Text)
	a.toastLayer.Refresh()
}
