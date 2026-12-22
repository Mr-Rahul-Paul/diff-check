package ui

import (
	"fmt"
	"image/color"
	"math"
	"path"
	"strings"
	"time"

	"diffdeck/internal/diff"
	"diffdeck/internal/review"

	"fyne.io/fyne/v2"
)

// diffView is the scrolling diff: all files in one column with the current file's header pinned.
type diffView struct {
	*scrollPane
	a     *App
	x     float32 // horizontal scroll of the code
	focus struct {
		on         bool
		file, hunk int
	}
	sweep     float32 // position of the loading bar, 0..1
	sweepAnim *fyne.Animation
}

func newDiffView(a *App) *diffView {
	v := &diffView{a: a}
	v.scrollPane = newScrollPane(a, v.paint)
	v.sc.user = func() { a.sel = -1 }
	v.onScroll = func(ev *fyne.ScrollEvent) {
		// A touchpad reports both axes; follow the dominant one so reading does not drift sideways.
		dx, dy := ev.Scrolled.DX, ev.Scrolled.DY
		if abs32(dx) > abs32(dy) {
			v.scrollX(-dx)
		} else {
			v.sc.wheel(dy)
		}
	}
	return v
}

func abs32(f float32) float32 { return float32(math.Abs(float64(f))) }

func (v *diffView) scrollX(dx float32) {
	x := min(max(v.x+dx, 0), v.maxX())
	if x != v.x {
		v.x = x
		v.redraw()
	}
}

const (
	codePad   float32 = 10
	gutterPad float32 = 12
	markerW   float32 = 22
)

func (v *diffView) numW() float32 {
	d := max(3, len(fmt.Sprint(v.a.maxLineNo)))
	return float32(d)*v.a.charW*0.93 + 10
}

func (v *diffView) gutterW() float32 { return gutterPad + 2*v.numW() + markerW }

func (v *diffView) maxX() float32 {
	need := float32(v.a.rows.maxCols)*v.a.charW + v.gutterW() + codePad + 40
	return max(need-v.Size().Width, 0)
}

func (v *diffView) paint(g *gfx, w, h float32) {
	a, p := v.a, &v.a.pal
	v.sc.view = float64(h)
	v.sc.content = a.rows.height() + float64(h)*0.35 // let the last file scroll up to eye level
	if a.rows.height() <= float64(h) {
		v.sc.content = a.rows.height()
	}
	v.sc.off = v.sc.clamp(v.sc.off)
	if m := v.maxX(); v.x > m {
		v.x = m
	}
	g.rect(0, 0, w, h, p.BgMain)

	if a.msg != nil {
		v.paintMessage(g, w, h)
	} else if len(a.rows.rows) > 0 {
		v.paintRows(g, w, h)
	}
	if a.loading {
		g.rect(0, 0, w, h, p.DimOverlay)
		bw := w * 0.28
		g.rrect(-bw+(w+bw)*v.sweep, 0, bw, 2, 1, p.Accent, color.NRGBA{})
	}
}

func (v *diffView) setLoading(on bool) {
	if v.a.loading == on {
		return
	}
	v.a.loading = on
	if v.sweepAnim != nil {
		v.sweepAnim.Stop()
		v.sweepAnim = nil
	}
	if on {
		v.sweepAnim = fyne.NewAnimation(1100*time.Millisecond, func(p float32) {
			v.sweep = p
			v.redraw()
		})
		v.sweepAnim.RepeatCount = fyne.AnimationRepeatForever
		v.sweepAnim.Start()
	}
	v.redraw()
}

// snap aligns y with the pixel grid, so rows touch without hairline seams.
func (v *diffView) snap(y float64) float32 {
	s := float64(v.a.scale())
	return float32(math.Round(y*s) / s)
}

// mixedEndings reports whether a file's changes touch its line endings. Without a label, such
// a change would look like identical removed and added lines.
func (a *App) mixedEndings(f *diff.FileEntry) bool {
	if v, ok := a.endings[f]; ok {
		return v
	}
	var lf, crlf bool
	for i := range f.Hunks {
		for j := range f.Hunks[i].Lines {
			if l := &f.Hunks[i].Lines[j]; l.Kind != diff.LineContext {
				lf, crlf = lf || !l.CRLF, crlf || l.CRLF
			}
		}
	}
	a.endings[f] = lf && crlf
	return lf && crlf
}

type band struct {
	y0, y1 float32
	kind   diff.LineKind
}

func (v *diffView) paintRows(g *gfx, w, h float32) {
	a, p := v.a, &v.a.pal
	rs := a.rows
	size := float32(a.cfg.FontSize)
	gw := v.gutterW()
	first := rs.at(v.sc.off)
	last := rs.at(v.sc.off + float64(h))

	// Only the columns near the window are drawn. The window moves in steps of 64 columns, so
	// that scrolling sideways reuses the same text.
	const step = 64
	c0 := (int(v.x/a.charW) / step) * step
	c1 := c0 + (int(w/a.charW)/step+2)*step

	type visible struct {
		r      row
		y      float32
		ln     diff.Line
		pieces []piece
		cols   int
	}
	var lines []visible
	var bands []band
	for i := first; i <= last; i++ {
		r := rs.rows[i]
		if r.kind != rowLine && r.kind != rowContext {
			continue
		}
		y, y1 := v.snap(rs.ys[i]-v.sc.off), v.snap(rs.ys[i+1]-v.sc.off)
		fr := a.files()[r.file]
		content := a.content[fr.File.Path]
		vis := visible{r: r, y: y}
		if r.kind == rowContext {
			vis.ln = diff.Line{OldNum: r.old, NewNum: r.line}
			if content != nil && r.line <= len(content.lines) {
				vis.ln.Text = content.lines[r.line-1]
			}
		} else {
			vis.ln = fr.File.Hunks[r.hunk].Lines[r.line]
		}
		var toks []tokSpan
		if len(vis.ln.Text) > maxHighlightLine || content == nil {
			toks = []tokSpan{{text: vis.ln.Text}}
		} else if vis.ln.Kind == diff.LineDel {
			toks = content.syntax.spans(vis.ln.Text, vis.ln.OldNum, true)
		} else {
			toks = content.syntax.spans(vis.ln.Text, vis.ln.NewNum, false)
		}
		vis.pieces, vis.cols, _ = layoutLine(toks, a.cfg.TabWidth)
		if n := len(bands); n > 0 && bands[n-1].kind == vis.ln.Kind && bands[n-1].y1 == y {
			bands[n-1].y1 = y1
		} else {
			bands = append(bands, band{y, y1, vis.ln.Kind})
		}
		lines = append(lines, vis)
	}
	for _, b := range bands {
		if b.kind != diff.LineContext {
			g.rect(gw, b.y0, w-gw, b.y1-b.y0, map[diff.LineKind]color.NRGBA{diff.LineAdd: p.AddLine, diff.LineDel: p.DelLine}[b.kind])
		}
	}
	x0 := gw + codePad - v.x
	for _, l := range lines {
		if l.r.kind == rowLine {
			v.paintWords(g, l.r, l.y, x0)
		}
	}
	for _, l := range lines {
		for _, pc := range l.pieces {
			if pc.col >= c1 || pc.col+pc.cols <= c0 {
				continue
			}
			s, col := pc.text, pc.col
			if pc.cols > 2*step {
				rs := []rune(s)
				from, to := max(c0-pc.col, 0), min(c1-pc.col, len(rs))
				if from >= to {
					continue
				}
				s, col = string(rs[from:to]), pc.col+from
			}
			// Leading blanks carry no ink; skipping them keeps textures small.
			trimmed := strings.TrimLeft(s, " ")
			if trimmed == "" {
				continue
			}
			col += len(s) - len(trimmed)
			g.text(x0+float32(col)*a.charW, l.y, a.lineH, trimmed, p.token(pc.kind), size, styleMono)
		}
		nx := x0 + float32(l.cols)*a.charW + 10
		if l.ln.NoNewline {
			nx += chip(g, p, nx, l.y+(a.lineH-16)/2, 16, "No newline at end of file", p.TextMuted, p.BgSurface) + 6
		}
		if l.ln.Kind != diff.LineContext && a.mixedEndings(a.files()[l.r.file].File) {
			end := "LF"
			if l.ln.CRLF {
				end = "CRLF"
			}
			chip(g, p, nx, l.y+(a.lineH-16)/2, 16, end, p.TextMuted, p.BgSurface)
		}
	}

	// Gutter, drawn over the code so that scrolled text disappears beneath it.
	for _, b := range bands {
		c := p.BgMain
		switch b.kind {
		case diff.LineAdd:
			c = p.AddGutter
		case diff.LineDel:
			c = p.DelGutter
		}
		g.rect(0, b.y0, gw, b.y1-b.y0, c)
	}
	nw, ns := v.numW(), size-1
	for _, l := range lines {
		num := func(n int, right float32) {
			if n > 0 {
				s := fmt.Sprint(n)
				g.text(right-textW(s, ns, styleMono), l.y, a.lineH, s, p.TextFaint, ns, styleMono)
			}
		}
		num(l.ln.OldNum, gutterPad+nw-10)
		num(l.ln.NewNum, gutterPad+2*nw-10)
		switch l.ln.Kind {
		case diff.LineAdd:
			g.text(gw-markerW+6, l.y, a.lineH, "+", p.AddMarker, size, styleMono)
		case diff.LineDel:
			g.text(gw-markerW+6, l.y, a.lineH, "-", p.DelMarker, size, styleMono)
		}
		fr := a.files()[l.r.file]
		if l.r.kind == rowLine {
			for _, fl := range fr.Flags {
				if fl.Line > 0 && l.ln.Kind == diff.LineAdd && fl.Line == l.ln.NewNum {
					g.rect(0, l.y, 3, a.lineH, flagColor(p, fl))
					g.regions = append(g.regions, region{box: box{0, l.y, gw, a.lineH}, tip: fl.Label, text: true, tap: func() {}})
					break
				}
			}
			if v.focus.on && v.focus.file == l.r.file && v.focus.hunk == l.r.hunk {
				g.rect(0, l.y, 2, a.lineH+1, p.Accent)
			}
			file, hunk := l.r.file, l.r.hunk
			g.regions = append(g.regions, region{box: box{gw, l.y, w - gw, a.lineH}, text: true, tap: func() { v.setFocus(file, hunk) }})
		}
	}

	for i := first; i <= last; i++ {
		r := rs.rows[i]
		y := v.snap(rs.ys[i] - v.sc.off)
		switch r.kind {
		case rowSep:
			v.paintSep(g, r, y, w)
		case rowNotice:
			v.paintNotice(g, r, y, w)
		case rowHeader:
			v.paintHeader(g, r.file, y, w)
		case rowImage:
			v.paintPicture(g, r, y, w)
		}
	}

	// The pinned header. The next file pushes it out of the way.
	cur := rs.rows[first].file
	if hr := rs.headers[cur]; hr >= 0 && rs.ys[hr] < v.sc.off {
		y := float32(0)
		for i := hr + 1; i <= last; i++ {
			if rs.rows[i].kind == rowHeader {
				y = min(0, v.snap(rs.ys[i]-v.sc.off)-headerH)
				break
			}
		}
		v.paintHeader(g, cur, y, w)
	}
	if a.sel >= 0 && a.sel < len(rs.headers) && rs.headers[a.sel] >= 0 {
		cur = a.sel
	}
	if cur != a.current {
		a.current = cur
		a.followSide()
	}
	a.wantContent(first, last)

	v.sc.bar(g, a, w-12, headerH, 12, h-headerH)
	if m := v.maxX(); m > 0 {
		v.paintXBar(g, w, h, m)
	}
}

func (v *diffView) paintXBar(g *gfx, w, h, m float32) {
	x, tw := v.gutterW(), w-v.gutterW()-14
	if tw < 60 {
		return
	}
	thumb := max(tw*(w/(w+m)), 40)
	tx := x + v.x/m*(tw-thumb)
	hot := g.hover(x, h-12, tw, 12)
	c, th := v.a.pal.ScrollBar, float32(5)
	if hot {
		c.A, th = 0xB0, 7
	}
	g.rrect(tx, h-th-3, thumb, th, th/2, c, color.NRGBA{})
	g.regions = append(g.regions, region{box: box{x, h - 12, tw, 12}, tap: func() {}, drag: func(dx, _ float32) {
		v.scrollX(dx / (tw - thumb) * m)
	}})
}

// paintWords marks the words that changed within a line.
func (v *diffView) paintWords(g *gfx, r row, y, x0 float32) {
	a, p := v.a, &v.a.pal
	ln := &a.files()[r.file].File.Hunks[r.hunk].Lines[r.line]
	if len(ln.WordDiff) == 0 {
		return
	}
	c := p.AddWord
	if ln.Kind == diff.LineDel {
		c = p.DelWord
	}
	_, _, colAt := layoutLine([]tokSpan{{text: ln.Text}}, a.cfg.TabWidth)
	for _, sp := range ln.WordDiff {
		sp = mapCols(sp, colAt)
		g.rrect(x0+float32(sp.Start)*a.charW-1, y+1, float32(sp.End-sp.Start)*a.charW+2, a.lineH-2, 3, c, color.NRGBA{})
	}
}

// --- separators, notices and headers --------------------------------------------------------

func (v *diffView) paintSep(g *gfx, r row, y, w float32) {
	a, p := v.a, &v.a.pal
	f := a.files()[r.file].File
	g.rect(0, y, w, sepH, p.BgGap)
	x := gutterPad
	if r.old > 0 {
		g.icon(gutterPad+4, y+8, 14, "unfold", p.TextFaint)
		x = v.gutterW() + codePad
		noun := "unchanged lines"
		if r.old == 1 {
			noun = "unchanged line"
		}
		x += g.text(x, y, sepH, thousands(r.old)+" "+noun, p.TextMuted, 12, styleUI) + 14
		fi, hi := r.file, r.hunk
		if r.old > 20 {
			x += v.link(g, x, y, sepH, "Show 20 more", func() { a.reveal(fi, hi, 20) }) + 14
		}
		all := "Show all"
		if r.old <= 20 {
			all = "Show"
		}
		x += v.link(g, x, y, sepH, all, func() { a.reveal(fi, hi, r.old) }) + 18
	} else {
		x = v.gutterW() + codePad
	}
	if r.hunk >= len(f.Hunks) {
		return
	}
	hk := &f.Hunks[r.hunk]
	label := "Copy for agent"
	bw := textW(label, 12, styleUI) + 34
	if w < 620 {
		label, bw = "", 28
	}
	bx := w - bw - 16
	if g.hover(bx, y+3, bw, sepH-6) {
		g.rrect(bx, y+3, bw, sepH-6, 6, p.BgRaised, p.Border)
	}
	g.icon(bx+8, y+9, 12, "copy", p.TextMuted)
	g.text(bx+26, y, sepH, label, p.TextMuted, 12, styleUI)
	fi, hi := r.file, r.hunk
	g.hit(bx, y, bw, sepH, "Copy this change with its location, ready to paste (c)", func() { a.copyHunk(fi, hi) })

	ctx := hunkContext(hk)
	if ctx == "" && r.old == 0 {
		s, e := hunkRange(hk)
		ctx = fmt.Sprintf("Lines %d–%d", s, e)
		g.text(x, y, sepH, ctx, p.TextFaint, 12, styleUI)
		return
	}
	ctx = review.SanitizeDisplay(strings.ReplaceAll(ctx, "\t", " "))
	g.text(x, y, sepH, fitEnd(ctx, bx-x-10, 12, styleMono), p.TextFaint, 12, styleMono)
}

func (v *diffView) link(g *gfx, x, y, h float32, s string, tap func()) float32 {
	p := &v.a.pal
	w := textW(s, 12, styleUI)
	c := p.Accent
	if g.hover(x-4, y, w+8, h) {
		c = p.Text
	}
	g.text(x, y, h, s, c, 12, styleUI)
	g.hit(x-4, y, w+8, h, "", tap)
	return w
}

func (v *diffView) paintNotice(g *gfx, r row, y, w float32) {
	a, p := v.a, &v.a.pal
	kind, s := noticeFor(a.files()[r.file].File)
	if kind == noticeLoading && a.snap.incomplete && !a.pending {
		s = "Git could not read this file"
	}
	g.rect(0, y, w, noticeH, p.BgGap)
	x := gutterPad + 26
	x += g.text(x, y, noticeH, fitEnd(s, w-x-120, 13, styleUI), p.TextMuted, 13, styleUI) + 14
	if kind == noticeLarge {
		fi := r.file
		a.button(g, x, y+8, 28, "", "Load diff", btnPlain, "", func() { a.loadLarge(fi) })
	}
}

func flagColor(p *Palette, f review.Flag) color.NRGBA {
	switch f.Severity {
	case review.SeverityHigh:
		return p.Danger
	case review.SeverityWarn:
		return p.Warning
	}
	return p.Info
}

func soft(c color.NRGBA) color.NRGBA { c.A = 0x26; return c }

func statusChip(p *Palette, fr *review.FileReview) (string, color.NRGBA) {
	f := fr.File
	switch {
	case f.Conflicted:
		return "Conflict", p.Danger
	case f.Untracked:
		return "Untracked", p.Success
	case f.Status == diff.StatusAdded:
		return "New", p.Success
	case f.Status == diff.StatusDeleted:
		return "Deleted", p.Danger
	case f.OldPath != "" && f.OldPath != f.Path:
		return "Renamed", p.Info
	case f.Status == diff.StatusModeOnly:
		return "Mode", p.Info
	case f.Submodule:
		return "Submodule", p.Info
	}
	return "", color.NRGBA{}
}

func (v *diffView) paintHeader(g *gfx, fi int, y, w float32) {
	a, p := v.a, &v.a.pal
	fr := a.files()[fi]
	f := fr.File
	bg := p.BgSurface
	if g.hover(0, y, w, headerH) {
		bg = p.BgRaised
	}
	g.rect(0, y, w, headerH, bg)
	g.rect(0, y, w, 1, p.Border)
	g.rect(0, y+headerH-1, w, 1, p.Border)
	if fi == a.sel && y > 0 { // selected, but too close to the end to scroll up
		g.rect(0, y+1, 3, headerH-2, p.Accent)
	}
	headRegion := len(g.regions)
	g.hit(0, y, w, headerH, "", func() { a.toggleCollapsed(fi) })

	chev := "down"
	if a.isCollapsed(fr) {
		chev = "right"
	}
	g.icon(12, y+13, 14, chev, p.TextMuted)

	// Right side first: the path takes whatever is left.
	right := w - 18
	{
		label := "Viewed"
		if w < 560 {
			label = ""
		}
		bw := float32(16)
		if label != "" {
			bw += 8 + textW(label, 13, styleUI)
		}
		x := right - bw
		on := a.isViewed(fr)
		hot := g.hover(x-8, y+5, bw+16, headerH-10)
		if hot {
			g.rrect(x-8, y+6, bw+16, headerH-12, 6, p.BgHover, color.NRGBA{})
		}
		if on {
			g.rrect(x, y+12, 16, 16, 4, p.Accent, color.NRGBA{})
			g.icon(x+2, y+14, 12, "check", p.OnAccent)
		} else {
			g.rrect(x, y+12, 16, 16, 4, color.NRGBA{}, p.TextFaint)
		}
		tc := p.TextMuted
		if on || hot {
			tc = p.Text
		}
		g.text(x+24, y, headerH, label, tc, 13, styleUI)
		g.hit(x-8, y, bw+16, headerH, "Mark as viewed (v)", func() { a.toggleViewed(fi) })
		right = x - 20
	}
	if !f.Binary && f.Added+f.Removed > 0 {
		del := "−" + thousands(f.Removed)
		add := "+" + thousands(f.Added)
		right -= textW(del, 12, styleMono)
		g.text(right, y, headerH, del, p.DelMarker, 12, styleMono)
		right -= textW(add, 12, styleMono) + 7
		g.text(right, y, headerH, add, p.AddMarker, 12, styleMono)
		right -= 14
	}

	// Flags: as many as fit while the path keeps a useful width, the rest behind a counter.
	if a.changedSinceViewed(fr) {
		s := "Changed since you viewed it"
		if w < 900 {
			s = "Changed"
		}
		right -= chipW(s)
		chip(g, p, right, y+10, 20, s, p.Accent, soft(p.Accent))
		g.regions = append(g.regions, region{box: box{right, y, chipW(s), headerH}, tip: "This file changed since you marked it as viewed", tap: func() { a.toggleCollapsed(fi) }})
		right -= 6
	}
	if n := len(fr.Flags); n > 0 {
		pathMin := min(textW(f.Path, 13, styleBold)+130, w*0.45)
		shown, used := 0, float32(0)
		for _, fl := range fr.Flags {
			cw := chipW(fl.Label) + 6
			if right-used-cw < pathMin+40 {
				break
			}
			used += cw
			shown++
		}
		var tips []string
		for _, fl := range fr.Flags[shown:] {
			tips = append(tips, fl.Label)
		}
		if shown < n {
			s := fmt.Sprintf("+%d", n-shown)
			if shown == 0 {
				s = fmt.Sprintf("! %d", n)
			}
			right -= chipW(s)
			k := shown
			chip(g, p, right, y+10, 20, s, flagColor(p, fr.Flags[k]), soft(flagColor(p, fr.Flags[k])))
			g.hit(right, y, chipW(s), headerH, strings.Join(tips, ", "), func() { a.jumpToFlag(fi, k) })
			right -= 6
		}
		for k := shown - 1; k >= 0; k-- {
			fl := fr.Flags[k]
			right -= chipW(fl.Label)
			c := flagColor(p, fl)
			chip(g, p, right, y+10, 20, fl.Label, c, soft(c))
			g.hit(right, y, chipW(fl.Label), headerH, "Jump to the line", func() { a.jumpToFlag(fi, k) })
			right -= 6
		}
		right -= 8
	}

	x := float32(36)
	st, sc := statusChip(p, fr)
	avail := right - x
	if st != "" && avail > chipW(st)+120 {
		avail -= chipW(st) + 10
	} else {
		st = ""
	}
	avail -= 24 // copy-path button
	name := cleanPath(path.Base(f.Path))
	dir := ""
	if d := path.Dir(f.Path); d != "." {
		dir = cleanPath(d) + "/"
	}
	if f.OldPath != "" && f.OldPath != f.Path {
		old := cleanPath(f.OldPath)
		if path.Dir(f.OldPath) == path.Dir(f.Path) {
			old = cleanPath(path.Base(f.OldPath))
		}
		old = fitStart(old, avail*0.45, 13, styleUI)
		n := g.text(x, y, headerH, old, p.TextMuted, 13, styleUI)
		n += g.text(x+n, y, headerH, "  →  ", p.TextFaint, 13, styleUI)
		x, avail = x+n, avail-n
	}
	nameW := textW(name, 13, styleBold)
	if nameW > avail {
		name = fitEnd(name, avail, 13, styleBold)
		dir = ""
	} else {
		dir = fitStart(dir, avail-nameW, 13, styleUI)
	}
	if !strings.HasPrefix(cleanPath(f.Path), dir) || dir == "" {
		g.regions[headRegion].tip = cleanPath(f.DisplayPath()) // shortened, so offer the full path
	}
	x += g.text(x, y, headerH, dir, p.TextMuted, 13, styleUI)
	x += g.text(x, y, headerH, name, p.Text, 13, styleBold)
	if g.hover(0, y, w, headerH) && avail > 60 {
		c := p.TextFaint
		if g.hover(x+4, y, 22, headerH) {
			c = p.Text
		}
		g.icon(x+8, y+14, 12, "copy", c)
		g.hit(x+4, y, 22, headerH, "Copy path", func() { a.copyText(f.Path, "Path copied") })
	}
	x += 28
	if st != "" {
		chip(g, p, x, y+11, 18, st, sc, soft(sc))
	}
}

// cleanPath makes unusual file names safe to draw on one line.
func cleanPath(s string) string {
	return review.SanitizeDisplay(strings.ReplaceAll(s, "\t", "␉"))
}

// --- full-pane messages ---------------------------------------------------------------------

type msgAction struct {
	label string
	style btnStyle
	run   func()
}

type message struct {
	icon    string
	title   string
	body    string
	actions []msgAction
	detail  string // command and stderr, folded away by default
	open    bool
	retry   bool // keep trying in the background
}

func (v *diffView) paintMessage(g *gfx, w, h float32) {
	a, p, m := v.a, &v.a.pal, v.a.msg
	cw := min(w-48, 460)
	if m.open {
		cw = min(w-48, 720)
	}
	title := wrapText(m.title, cw, 17, styleBold)
	body := wrapText(m.body, cw, 13, styleUI)
	if m.body == "" {
		body = nil
	}
	var detail []string
	if m.open {
		detail = wrapText(m.detail, cw-28, 12, styleMono)
		if limit := int((h - 260) / 18); limit > 0 && len(detail) > limit {
			detail = append(detail[:limit], "…")
		}
	}
	total := 48 + 16 + float32(len(title))*24 + 8 + float32(len(body))*20
	if len(m.actions) > 0 || m.detail != "" {
		total += 20 + 34
	}
	if m.open {
		total += 14 + float32(len(detail))*18 + 24
	}
	y := max((h-total)*0.42, 16)
	g.rrect(w/2-24, y, 48, 48, 24, p.BgSurface, p.Border)
	g.icon(w/2-11, y+13, 22, m.icon, p.Accent)
	y += 48 + 16
	for _, l := range title {
		g.text((w-textW(l, 17, styleBold))/2, y, 24, l, p.Text, 17, styleBold)
		y += 24
	}
	y += 8
	for _, l := range body {
		g.text((w-textW(l, 13, styleUI))/2, y, 20, l, p.TextMuted, 13, styleUI)
		y += 20
	}
	actions := m.actions
	if m.detail != "" {
		label := "Show details"
		if m.open {
			label = "Hide details"
		}
		actions = append(actions[:len(actions):len(actions)], msgAction{label, btnPlain, func() { m.open = !m.open; v.redraw() }})
		if m.open {
			actions = append(actions, msgAction{"Copy details", btnPlain, func() { a.copyText(m.detail, "Details copied") }})
		}
	}
	if len(actions) > 0 {
		y += 20
		aw := float32(-8)
		for _, act := range actions {
			aw += buttonW("", act.label, 34) + 8
		}
		x := (w - aw) / 2
		for _, act := range actions {
			x += a.button(g, x, y, 34, "", act.label, act.style, "", act.run) + 8
		}
		y += 34
	}
	if m.open {
		y += 14
		g.rrect((w-cw)/2, y, cw, float32(len(detail))*18+24, 8, p.BgSidebar, p.Border)
		for i, l := range detail {
			g.text((w-cw)/2+14, y+12+float32(i)*18, 18, l, p.TextMuted, 12, styleMono)
		}
	}
}

// --- navigation -----------------------------------------------------------------------------

func (v *diffView) setFocus(file, hunk int) {
	v.focus.on, v.focus.file, v.focus.hunk = true, file, hunk
	v.redraw()
}

// rowOfHunk returns the first row that belongs to a hunk.
func (v *diffView) rowOfHunk(file, hunk int) int {
	rs := v.a.rows
	if file >= len(rs.headers) || rs.headers[file] < 0 {
		return -1
	}
	for i := rs.headers[file]; i < len(rs.rows) && rs.rows[i].file == file; i++ {
		if rs.rows[i].hunk == hunk && rs.rows[i].kind == rowSep {
			return i
		}
	}
	return -1
}

// currentHunk is the focused hunk while it is on screen, otherwise the first one in view.
func (v *diffView) currentHunk() (file, hunk int, ok bool) {
	rs := v.a.rows
	if len(rs.rows) == 0 {
		return 0, 0, false
	}
	first := rs.at(v.sc.off + float64(headerH))
	last := rs.at(v.sc.off + v.sc.view)
	fallback := -1
	for i := first; i <= last; i++ {
		r := rs.rows[i]
		if r.kind != rowLine {
			continue
		}
		if fallback < 0 {
			fallback = i
		}
		if v.focus.on && r.file == v.focus.file && r.hunk == v.focus.hunk {
			return r.file, r.hunk, true
		}
	}
	if fallback < 0 {
		return 0, 0, false
	}
	return rs.rows[fallback].file, rs.rows[fallback].hunk, true
}

// stepHunk moves to the next or previous change and marks it.
func (v *diffView) stepHunk(dir int) {
	rs := v.a.rows
	from := v.sc.target + float64(headerH)
	if dir > 0 {
		from -= 2 // without a marked change, the one right below the header comes first
	}
	if v.focus.on {
		if i := v.rowOfHunk(v.focus.file, v.focus.hunk); i >= 0 {
			y := rs.ys[i]
			if y >= v.sc.target-1 && y < v.sc.target+v.sc.view {
				from = y
			}
		}
	}
	best := -1
	for i, r := range rs.rows {
		if r.kind != rowSep || r.hunk >= len(v.a.files()[r.file].File.Hunks) {
			continue
		}
		if dir > 0 && rs.ys[i] > from+1 {
			best = i
			break
		}
		if dir < 0 && rs.ys[i] < from-1 {
			best = i
		}
	}
	if best < 0 {
		return
	}
	r := rs.rows[best]
	v.focus.on, v.focus.file, v.focus.hunk = true, r.file, r.hunk
	v.sc.glide(rs.ys[best]-float64(headerH), 160*time.Millisecond)
	v.redraw()
}

func (v *diffView) scrollToRow(i int, above float32) {
	if i >= 0 {
		v.sc.glide(v.a.rows.ys[i]-float64(above), 180*time.Millisecond)
	}
}
