package ui

import (
	"fmt"
	"image/color"

	"diffdeck/internal/diff"
	"diffdeck/internal/pr"

	"fyne.io/fyne/v2"
)

const (
	topH     float32 = 64 // branch button and PR box
	toolbarH float32 = 46 // scope, base and totals, inside the diff panel
	bannerH  float32 = 38
)

// paintTop draws the row above the diff panel: branch button on the left, PR box beside it.
func (a *App) paintTop(g *gfx, w, _ float32) {
	p := &a.pal
	const y, bh = float32(10), float32(46)
	x := float32(0)
	if !a.sidebarDocked() || a.sidebarHidden {
		a.button(g, x, y+7, 32, "panel", "", btnGhost, "Folders (Ctrl+B)", a.toggleSidebar)
		x += 38
	}

	// Right: small actions.
	right := w
	for _, b := range []struct {
		ic, tip string
		tap     func()
	}{
		{"settings", "Settings", a.openSettings},
		{"keyboard", "Keyboard shortcuts (?)", a.openShortcuts},
		{"refresh", "Refresh now (r)", func() { a.reload(true) }},
	} {
		right -= 32
		a.button(g, right, y+7, 32, b.ic, "", btnGhost, b.tip, b.tap)
		right -= 2
	}
	right -= 8

	s := a.snap
	if s == nil {
		return
	}
	// Branch button.
	room := right - x
	bw := min(max(room*0.42, 230), 440, room)
	hot := g.hover(x, y, bw, bh)
	bg := p.BgSurface
	if hot || a.popup != nil && a.popup.id == "branch" {
		bg = p.BgRaised
	}
	g.rrect(x, y, bw, bh, 10, bg, p.Border)
	g.icon(x+14, y+15, 16, "branch", p.Accent)
	g.icon(x+bw-28, y+16, 14, "down", p.TextMuted)
	tw := bw - 40 - 36
	name := fitEnd(s.branch.Name, tw, 14, styleBold)
	sub := relativeAge(s.branch.CommitTime)
	if s.branch.Subject != "" {
		sub += "  ·  " + cleanPath(s.branch.Subject)
	}
	g.text(x+40, y+5, 20, name, p.Text, 14, styleBold)
	g.text(x+40, y+24, 16, fitEnd(sub, tw, 11, styleUI), p.TextMuted, 11, styleUI)
	tip := "Choose the branch to look at. This never checks anything out. (b)"
	g.hit(x, y, bw, bh, tip, func() { a.openBranches() })
	a.branchBox = box{x, y, bw, bh}
	x += bw + 10

	// PR box.
	a.prBox = box{}
	if a.prInfo == nil || right-x < 130 {
		return
	}
	info := a.prInfo
	pw := min(right-x, 560)
	head := fmt.Sprintf("PR #%d", info.Number)
	state, sc := prState(p, info)
	hot = g.hover(x, y, pw, bh)
	bg = p.BgSidebar
	if hot {
		bg = p.BgSurface
	}
	g.rrect(x, y, pw, bh, 10, bg, p.Border)
	g.icon(x+14, y+15, 16, "pr", sc)
	tx := x + 40
	avail := pw - 40 - 40
	hx := tx + g.text(tx, y+5, 20, fitEnd(head, avail, 13, styleBold), p.Text, 13, styleBold) + 8
	if hx+chipW(state) < x+pw-34 {
		hx += chip(g, p, hx, y+7, 16, state, sc, soft(sc)) + 8
	}
	if info.HasNotPushed && info.NotPushed > 0 {
		note := fmt.Sprintf("%d commits not pushed", info.NotPushed)
		if info.NotPushed == 1 {
			note = "1 commit not pushed"
		}
		g.text(hx, y+5, 20, fitEnd(note, x+pw-34-hx, 12, styleUI), p.Warning, 12, styleUI)
	}
	g.text(tx, y+24, 16, fitEnd(cleanPath(info.Title), avail, 11, styleUI), p.TextMuted, 11, styleUI)
	g.icon(x+pw-28, y+17, 13, "external", p.TextFaint)
	review := prReview(info)
	tip = "Open in the browser. " + review
	if info.ChecksSummary != "" {
		tip += ". Checks: " + info.ChecksSummary
	}
	g.regions = append(g.regions, region{box: box{x, y, pw, bh}, tip: tip,
		tap: func() { a.openPR() },
		alt: func(at fyne.Position) { a.openPRMenu(at) }})
	a.prBox = box{x, y, pw, bh}
}

func prState(p *Palette, i *pr.PRInfo) (string, color.NRGBA) {
	switch {
	case i.State == "MERGED":
		return "Merged", p.TokFunc
	case i.State == "CLOSED":
		return "Closed", p.Danger
	case i.IsDraft:
		return "Draft", p.TextMuted
	}
	return "Open", p.Success
}

func prReview(i *pr.PRInfo) string {
	switch i.ReviewDecision {
	case "APPROVED":
		return "Approved"
	case "CHANGES_REQUESTED":
		return "Changes requested"
	case "REVIEW_REQUIRED":
		return "Review required"
	}
	return "No review yet"
}

// paintToolbar draws the strip at the top of the diff panel, plus any banners below it.
func (a *App) paintToolbar(g *gfx, w, _ float32) {
	p := &a.pal
	s := a.snap
	if s == nil {
		return
	}
	const y, bh = float32(8), float32(30)
	notOut := s.branch.WorktreePath == ""
	unTip := "Changes since the last commit (3)"
	if notOut {
		unTip = "Not checked out anywhere"
	}
	all := "All changes"
	if w < 600 {
		all = "All"
	}
	x := float32(10)
	x += a.segments(g, x, y, bh, []segment{
		{all, a.scope == diff.ScopeAll, false, "Everything this branch changes, committed or not (1)", func() { a.setScope(diff.ScopeAll) }},
		{"Committed", a.scope == diff.ScopeCommitted, false, "Only what is committed (2)", func() { a.setScope(diff.ScopeCommitted) }},
		{"Uncommitted", a.scope == diff.ScopeUncommitted, notOut, unTip, func() { a.setScope(diff.ScopeUncommitted) }},
	}) + 12

	// Totals from the right edge.
	right := w - 18
	if n := len(s.files); n > 0 && !a.failed() {
		viewed := 0
		for _, f := range s.files {
			if a.isViewed(f) {
				viewed++
			}
		}
		if w >= 520 {
			label := fmt.Sprintf("%d / %d viewed", viewed, n)
			if w < 760 {
				label = fmt.Sprintf("%d/%d", viewed, n)
			}
			c := p.TextMuted
			if viewed == n {
				c = p.Success
			}
			right -= textW(label, 12, styleUI)
			g.text(right, y, bh, label, c, 12, styleUI)
			if w >= 760 {
				right -= 60 + 10
				g.rrect(right, y+13, 60, 4, 2, p.Border, color.NRGBA{})
				if viewed > 0 {
					g.rrect(right, y+13, 60*float32(viewed)/float32(n), 4, 2, c, color.NRGBA{})
				}
			}
			g.hit(right, y, w-18-right, bh, "Files marked as viewed", nil)
			right -= 18
		}
		del, add := "−"+thousands(s.removed), "+"+thousands(s.added)
		right -= textW(del, 12, styleMono)
		g.text(right, y, bh, del, p.DelMarker, 12, styleMono)
		right -= textW(add, 12, styleMono) + 8
		g.text(right, y, bh, add, p.AddMarker, 12, styleMono)
		if w >= 700 {
			noun := " files"
			if n == 1 {
				noun = " file"
			}
			label := thousands(n) + noun
			right -= textW(label, 12, styleUI) + 12
			g.text(right, y, bh, label, p.TextMuted, 12, styleUI)
		}
		right -= 12
	}

	// Base label.
	a.baseBox = box{}
	if a.scope != diff.ScopeUncommitted && right-x > 70 {
		label := "vs " + s.base.DisplayName
		bw := min(textW(label, 13, styleUI)+38, right-x)
		hot := g.hover(x, y, bw, bh)
		if hot || a.popup != nil && a.popup.id == "base" {
			g.rrect(x, y, bw, bh, 7, p.BgSurface, p.Border)
		}
		g.text(x+10, y, bh, fitEnd(label, bw-38, 13, styleUI), p.TextMuted, 13, styleUI)
		g.icon(x+bw-22, y+9, 12, "down", p.TextFaint)
		tip := "Compared with " + s.base.Ref
		if s.base.IsManual {
			tip += " (chosen by you)"
		}
		if s.base.MergeBase != "" && !s.base.EmptyRepo {
			tip += ", from " + shortSHA(s.base.MergeBase) + " " + shortDate(s.base.MergeBaseDate)
		}
		g.hit(x, y, bw, bh, tip, func() { a.openBases() })
		a.baseBox = box{x, y, bw, bh}
	}
	g.rect(1, toolbarH-1, w-2, 1, p.Border)

	by := toolbarH
	for _, b := range a.banners {
		g.rect(1, by, w-2, bannerH, p.BgBanner)
		g.rect(1, by+bannerH-1, w-2, 1, p.Border)
		c := p.Accent
		if b.warn {
			c = p.Warning
		}
		g.icon(16, by+12, 14, "alert", c)
		r := w - 12
		if b.close != nil {
			r -= 26
			a.button(g, r, by+6, 26, "x", "", btnGhost, "Dismiss", b.close)
			r -= 8
		}
		if b.action != "" {
			r -= textW(b.action, 12, styleUI)
			c := p.Accent
			if g.hover(r-6, by, textW(b.action, 12, styleUI)+12, bannerH) {
				c = p.Text
			}
			g.text(r, by, bannerH, b.action, c, 12, styleUI)
			g.hit(r-6, by, textW(b.action, 12, styleUI)+12, bannerH, "", b.run)
			r -= 14
		}
		g.text(40, by, bannerH, fitEnd(b.text, r-40, 13, styleUI), p.Text, 13, styleUI)
		by += bannerH
	}
}

type banner struct {
	text   string
	warn   bool
	action string
	run    func()
	close  func()
}

func (a *App) toolbarHeight() float32 { return toolbarH + bannerH*float32(len(a.banners)) }
