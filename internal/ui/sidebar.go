package ui

import (
	"fmt"
	"image/color"
	"path"
	"path/filepath"
	"strings"

	"diffdeck/internal/diff"
	"diffdeck/internal/review"

	"fyne.io/fyne/v2"
)

type sideKind uint8

const (
	sideFolder sideKind = iota
	sideGroup
	sideFile
	sideNote
	sideIgnored     // the heading of the ignored section
	sideIgnoredName // a name in it
)

// maxIgnored limits how many ignored names are listed.
const maxIgnored = 500

type sideItem struct {
	kind    sideKind
	idx     int // folder index or file index
	text    string
	missing bool
}

func (it sideItem) height() float32 {
	switch it.kind {
	case sideFolder:
		return 34
	case sideGroup, sideNote, sideIgnored:
		return 26
	}
	return 28
}

// buildSide lists the folders, with the changed files of the active one beneath it.
func (a *App) buildSide() []sideItem {
	var out []sideItem
	for i, folder := range a.cfg.Folders {
		out = append(out, sideItem{kind: sideFolder, idx: i, text: filepath.Base(folder), missing: a.missing[folder]})
		if folder != a.repoPath || a.snap == nil || a.snap.repo != folder || a.failed() {
			continue
		}
		groups := map[review.FileGroup]int{}
		var kept []sideItem // tracked files that match an ignore rule
		for fi, fr := range a.files() {
			if !a.matches(fr) {
				continue
			}
			if a.snap.trackedIgnored[fr.File.Path] {
				kept = append(kept, sideItem{kind: sideFile, idx: fi})
			} else {
				groups[fr.Group]++
			}
		}
		var names []string
		for _, n := range a.snap.ignored {
			if a.filter == "" || strings.Contains(strings.ToLower(n), a.filter) {
				names = append(names, n)
			}
		}
		last := review.FileGroup(-1)
		for fi, fr := range a.files() {
			if !a.matches(fr) || a.snap.trackedIgnored[fr.File.Path] {
				continue
			}
			gen := fr.Group == review.GroupGenerated
			if fr.Group != last {
				last = fr.Group
				if gen {
					out = append(out, sideItem{kind: sideGroup, idx: int(fr.Group), text: fmt.Sprintf("%d generated", groups[fr.Group])})
				} else if len(groups) > 1 {
					out = append(out, sideItem{kind: sideGroup, idx: int(fr.Group), text: fr.Group.Label()})
				}
			}
			if !gen || a.showGenerated || a.filter != "" {
				out = append(out, sideItem{kind: sideFile, idx: fi})
			}
		}
		total := len(kept) + len(names)
		if len(groups) == 0 && total == 0 && a.filter != "" && len(a.files()) > 0 {
			out = append(out, sideItem{kind: sideNote, text: "No matching files"})
		}
		if total == 0 {
			continue
		}
		out = append(out, sideItem{kind: sideIgnored, text: fmt.Sprintf("%s ignored", thousands(total))})
		if !a.showIgnored && a.filter == "" {
			continue
		}
		out = append(out, kept...)
		for _, n := range names[:min(len(names), maxIgnored)] {
			out = append(out, sideItem{kind: sideIgnoredName, text: n})
		}
		if more := len(names) - maxIgnored; more > 0 {
			out = append(out, sideItem{kind: sideNote, text: "and " + thousands(more) + " more"})
		}
	}
	return out
}

func (a *App) refreshSide() {
	a.side = a.buildSide()
	if a.sideList != nil {
		a.sideList.redraw()
	}
}

// followSide keeps the current file visible in the list while the diff scrolls.
func (a *App) followSide() {
	sc := &a.sideList.sc
	y := 0.0
	for _, it := range a.side {
		h := float64(it.height())
		if it.kind == sideFile && it.idx == a.current && !a.sideList.g.inside {
			if y < sc.off {
				sc.off = max(y-40, 0)
			} else if y+h > sc.off+sc.view {
				sc.off = y + h - sc.view + 40
			}
			sc.target = sc.off
			break
		}
		y += h
	}
	a.sideList.redraw()
}

func (a *App) paintSideHead(g *gfx, w, h float32) {
	p := &a.pal
	g.rect(0, 0, w, h, p.BgSidebar)
	g.text(16, 14, 32, "Folders", p.Text, 14, styleBold)
	x := w - 12 - 32
	if a.sidebarDocked() {
		a.button(g, x, 14, 32, "panel", "", btnGhost, "Hide the folder list (Ctrl+B)", a.toggleSidebar)
	} else {
		a.button(g, x, 14, 32, "x", "", btnGhost, "Close", a.toggleSidebar)
	}
	a.button(g, x-34, 14, 32, "plus", "", btnGhost, "Add a folder", a.openAddFolder)
}

func (a *App) paintSide(g *gfx, w, h float32) {
	p := &a.pal
	sc := &a.sideList.sc
	total := float32(12)
	for _, it := range a.side {
		total += it.height()
	}
	sc.view, sc.content = float64(h), float64(total)
	sc.off = sc.clamp(sc.off)
	g.rect(0, 0, w, h, p.BgSidebar)
	y := -float32(sc.off)
	for _, it := range a.side {
		ih := it.height()
		if y+ih > 0 && y < h {
			a.paintSideItem(g, it, y, w, ih)
		}
		y += ih
	}
	sc.bar(g, a, w-10, 0, 10, h)
}

func (a *App) paintSideItem(g *gfx, it sideItem, y, w, h float32) {
	p := &a.pal
	const pad = float32(8)
	row := func(on bool, tip string, tap func()) bool {
		hot := g.hover(pad, y, w-2*pad, h)
		if on {
			g.rrect(pad, y+1, w-2*pad, h-2, 7, p.BgSurface, color.NRGBA{})
		} else if hot {
			g.rrect(pad, y+1, w-2*pad, h-2, 7, p.BgHover, color.NRGBA{})
		}
		g.hit(pad, y, w-2*pad, h, tip, tap)
		return hot
	}
	fold := func(open bool, tip string, tap func()) {
		row(false, tip, tap)
		chev := "right"
		if open {
			chev = "down"
		}
		g.icon(pad+20, y+8, 10, chev, p.TextFaint)
		g.text(pad+36, y, h, it.text, p.TextFaint, 12, styleUI)
	}
	switch it.kind {
	case sideIgnored:
		fold(a.showIgnored || a.filter != "", "Files that match .gitignore. Those that git tracks anyway can be opened.", func() {
			a.showIgnored = !a.showIgnored
			a.refreshSide()
		})

	case sideIgnoredName:
		g.hit(pad, y, w-2*pad, h, cleanPath(it.text)+"  ·  Ignored by git", nil)
		right := w - pad - 10
		x := pad + 40
		base := path.Base(it.text)
		if strings.HasSuffix(it.text, "/") {
			base += "/"
		}
		x += g.text(x, y, h, fitEnd(cleanPath(base), right-x, 13, styleUI), p.TextFaint, 13, styleUI) + 7
		if d := path.Dir(strings.TrimSuffix(it.text, "/")); d != "." && right-x > 24 {
			g.text(x, y, h, fitStart(cleanPath(d), right-x, 11, styleUI), p.TextFaint, 11, styleUI)
		}

	case sideFolder:
		folder := a.cfg.Folders[it.idx]
		active := folder == a.repoPath
		tap := func() { a.selectRepo(folder) }
		if it.missing {
			tap = func() { a.toast("Folder not found: " + folder) }
		}
		hot := row(false, folder, tap)
		r := &g.regions[len(g.regions)-1]
		idx := it.idx
		r.alt = func(at fyne.Position) { a.openFolderMenu(idx, at) }
		chev, c, st := "right", p.TextMuted, styleUI
		if active {
			chev, c, st = "down", p.Text, styleBold
		}
		if it.missing {
			c = p.TextFaint
		}
		g.icon(pad+6, y+11, 12, chev, p.TextFaint)
		right := w - pad - 10
		if hot {
			right -= 20
			mc := p.TextFaint
			if g.hover(right-4, y, 28, h) {
				mc = p.Text
			}
			g.icon(right+2, y+9, 16, "more", mc)
			px, py := right, y+h
			g.hit(right-4, y, 28, h, "", func() {
				o := a.fy.Driver().AbsolutePositionForObject(a.sideList)
				a.openFolderMenu(idx, o.AddXY(px, py))
			})
		} else if a.dirty[folder] && !it.missing {
			g.rrect(right-7, y+14, 7, 7, 3.5, p.Accent, color.NRGBA{})
			g.hit(right-14, y, 24, h, "Has uncommitted changes", tap)
			right -= 14
		}
		tx := pad + 26
		if it.missing {
			note := "Folder not found"
			nw := textW(note, 11, styleUI)
			g.text(right-nw, y, h, note, p.Warning, 11, styleUI)
			right -= nw + 8
		}
		g.text(tx, y, h, fitEnd(cleanPath(it.text), right-tx, 13, st), c, 13, st)

	case sideGroup:
		if review.FileGroup(it.idx) == review.GroupGenerated {
			fold(a.showGenerated, "Lock files and generated code", func() {
				a.showGenerated = !a.showGenerated
				a.refreshSide()
			})
			return
		}
		g.text(pad+22, y+2, h, it.text, p.TextFaint, 11, styleUI)

	case sideNote:
		g.text(pad+22, y, h, it.text, p.TextFaint, 12, styleUI)

	case sideFile:
		fi := it.idx
		fr := a.files()[fi]
		f := fr.File
		tip := cleanPath(f.Path)
		for _, fl := range fr.Flags {
			tip += "  ·  " + fl.Label
		}
		row(fi == a.current, tip, func() { a.jumpToFile(fi, true) })
		letter, lc := fileLetter(p, f)
		viewed := a.isViewed(fr)
		if viewed {
			g.icon(pad+20, y+8, 12, "check", p.Success)
		} else {
			lw := textW(letter, 11, styleMono)
			g.text(pad+26-lw/2, y, h, letter, lc, 11, styleMono)
		}
		right := w - pad - 10
		if len(fr.Flags) > 0 {
			c := p.TextFaint
			for _, fl := range fr.Flags {
				if fl.Severity == review.SeverityHigh {
					c = p.Danger
				} else if fl.Severity == review.SeverityWarn && c != p.Danger {
					c = p.Warning
				}
			}
			right -= 6
			g.text(right, y, h, "!", c, 13, styleBold)
			right -= 6
		}
		if a.changedSinceViewed(fr) {
			right -= 6
			g.rrect(right, y+h/2-3, 6, 6, 3, p.Accent, color.NRGBA{})
			right -= 6
		}
		c := p.Text
		if viewed {
			c = p.TextFaint
		}
		x := pad + 40
		name := fitEnd(cleanPath(path.Base(f.Path)), right-x, 13, styleUI)
		x += g.text(x, y, h, name, c, 13, styleUI) + 7
		if d := path.Dir(f.Path); d != "." && right-x > 24 {
			g.text(x, y, h, fitStart(cleanPath(d), right-x, 11, styleUI), p.TextFaint, 11, styleUI)
		}
	}
}

func fileLetter(p *Palette, f *diff.FileEntry) (string, color.NRGBA) {
	switch {
	case f.Conflicted:
		return "!", p.Danger
	case f.Untracked, f.Status == diff.StatusAdded:
		return "A", p.Success
	case f.Status == diff.StatusDeleted:
		return "D", p.Danger
	case f.OldPath != "" && f.OldPath != f.Path:
		return "R", p.Info
	}
	return "M", p.Warning
}

func (a *App) matches(fr *review.FileReview) bool {
	return a.filter == "" || strings.Contains(strings.ToLower(fr.File.Path), a.filter) ||
		strings.Contains(strings.ToLower(fr.File.OldPath), a.filter)
}

func (a *App) openFolderMenu(idx int, at fyne.Position) {
	if idx >= len(a.cfg.Folders) {
		return
	}
	folder := a.cfg.Folders[idx]
	swap := func(j int) func() {
		return func() {
			f := a.cfg.Folders
			f[idx], f[j] = f[j], f[idx]
			a.saveConfig()
			a.refreshSide()
		}
	}
	items := []menuItem{{icon: "copy", label: "Copy path", run: func() { a.copyText(folder, "Path copied") }}}
	if idx > 0 {
		items = append(items, menuItem{icon: "up", label: "Move up", run: swap(idx - 1)})
	}
	if idx+1 < len(a.cfg.Folders) {
		items = append(items, menuItem{icon: "arrowdn", label: "Move down", run: swap(idx + 1)})
	}
	items = append(items, menuItem{icon: "x", label: "Remove from list", run: func() { a.removeFolder(folder) }})
	a.openMenu(at, items)
}
