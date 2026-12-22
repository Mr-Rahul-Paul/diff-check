// Package ui is the Diffdeck window. It is the only package that imports Fyne.
package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"diffdeck/internal/diff"
	"diffdeck/internal/gitx"
	"diffdeck/internal/pr"
	"diffdeck/internal/repo"
	"diffdeck/internal/review"
	"diffdeck/internal/store"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/driver/desktop"
)

// dockWidth is the window width below which the sidebar becomes a drawer over the diff.
const dockWidth float32 = 900

// App holds the window and its state. All fields belong to the UI goroutine.
type App struct {
	fy      fyne.App
	win     fyne.Window
	version string

	// onUI runs a function on the UI goroutine. Tests replace it to control the order of events.
	onUI, onUIWait func(func())
	cfg            store.Config
	st             store.State
	pal            Palette
	charW          float32
	lineH          float32

	// What the user asked for.
	repoPath string
	wantRef  string
	wantTree string
	scope    diff.Scope
	filter   string

	// What is on screen.
	snap          *snapshot
	msg           *message
	rows          *rowSet
	maxLineNo     int
	current       int // file marked in the list: the selected one, or the one being read
	sel           int // file chosen with the keyboard or the list, -1 after scrolling elsewhere
	collapsed     map[string]bool
	bigLoaded     map[string]bool
	revealed      map[string]map[int]int
	content       map[string]*fileContent
	fetching      map[string]bool
	endings       map[*diff.FileEntry]bool
	pictures      map[string]*picture // decoded images, by path
	banners       []banner
	hintClosed    map[string]bool
	notice        string
	side          []sideItem
	showGenerated bool
	showIgnored   bool
	dirty         map[string]bool
	missing       map[string]bool

	gen      uint64
	cancel   context.CancelFunc
	pending  bool
	loading  bool
	wake     chan struct{}
	prClient *pr.Client
	prInfo   *pr.PRInfo
	prReason string

	root                 *fyne.Container
	bg, scrim, frame     *canvas.Rectangle
	drawerScrim          *pane
	top, toolbar, sideHd *pane
	sideList             *scrollPane
	filterBox            *navEntry
	grip                 *grip
	view                 *diffView
	viewClip             *container.Clip
	popupLayer           *fyne.Container
	tipLayer, toastLayer *fyne.Container
	popup                *popup
	tip, toastTimer      floating
	tipAt                fyne.Position
	branchBox, prBox     box
	baseBox              box
	sidebarHidden        bool // docked sidebar switched off by the user
	drawerOpen           bool
	focused              bool
}

func newApp(fy fyne.App, version string) *App {
	return &App{
		fy: fy, version: version, onUI: fyne.Do, onUIWait: fyne.DoAndWait,
		sel: -1, scope: diff.ScopeAll, rows: &rowSet{ys: []float64{0}},
		collapsed: map[string]bool{}, bigLoaded: map[string]bool{}, revealed: map[string]map[int]int{},
		content: map[string]*fileContent{}, fetching: map[string]bool{}, endings: map[*diff.FileEntry]bool{}, pictures: map[string]*picture{}, hintClosed: map[string]bool{},
		dirty: map[string]bool{}, missing: map[string]bool{},
		wake: make(chan struct{}, 1), prClient: pr.NewClient(), focused: true,
	}
}

// Run opens the window and blocks until it is closed.
func Run(initialPath, version string) {
	a := newApp(app.NewWithID("diffdeck"), version)
	var w1, w2 string
	a.cfg, w1 = store.LoadConfig()
	a.st, w2 = store.LoadState()
	a.notice = strings.TrimSpace(w1 + " " + w2)
	a.pal = paletteForName(a.cfg.Theme)
	a.fy.SetIcon(AppIcon())
	a.fy.Settings().SetTheme(newAppTheme(a.pal))

	// Opening a window takes a few hundred milliseconds, nearly all of it spent in the display
	// and graphics libraries. Git and the fonts get ready meanwhile; results of git wait in the
	// queue of the event loop.
	resumed := a.chooseAtStart(initialPath)
	if resumed {
		a.reload(false)
	}
	fonts := make(chan struct{})
	go func() {
		defer close(fonts)
		for _, st := range []fyne.TextStyle{styleMono, styleUI, styleBold} {
			fyne.MeasureText("0", 13, st)
		}
	}()
	a.win = a.fy.NewWindow("Diffdeck")
	<-fonts // Fyne's text code must not run on two goroutines at once
	a.win.SetPadded(false)
	a.build()
	w, h := a.st.WindowWidth, a.st.WindowHeight
	if w < 700 || h < 400 {
		w, h = 1280, 820
	}
	a.win.Resize(fyne.NewSize(w, h))
	a.keys()

	a.win.SetCloseIntercept(func() {
		sz := a.win.Canvas().Size()
		a.st.WindowWidth, a.st.WindowHeight = sz.Width, sz.Height
		_ = store.SaveState(a.st)
		_ = store.SaveConfig(a.cfg)
		a.win.Close()
	})
	a.win.SetOnDropped(func(_ fyne.Position, uris []fyne.URI) {
		if len(uris) > 0 {
			a.openPath(uris[0].Path())
		}
	})
	lc := a.fy.Lifecycle()
	lc.SetOnEnteredForeground(func() { a.focused = true; a.poke() })
	lc.SetOnExitedForeground(func() { a.focused = false })
	lc.SetOnStarted(func() {
		go a.start(initialPath, resumed)
		go a.watch()
		go a.watchOthers()
	})
	a.win.ShowAndRun()
}

// scale is the number of screen pixels per layout unit. Canvas.Scale alone is not enough: on
// Wayland the display's scale is a separate factor.
func (a *App) scale() float32 {
	if a.win == nil {
		return 1
	}
	if x, _ := a.win.Canvas().PixelCoordinateForPosition(fyne.NewPos(10000, 0)); x > 0 {
		return float32(x) / 10000
	}
	return 1
}

func (a *App) files() []*review.FileReview {
	if a.snap == nil {
		return nil
	}
	return a.snap.files
}

func baseName(p string) string { return filepath.Base(p) }

// --- window layout --------------------------------------------------------------------------

func (a *App) metrics() {
	size := float32(a.cfg.FontSize)
	a.charW = fyne.MeasureText(strings.Repeat("0", 50), size, styleMono).Width / 50
	a.lineH = float32(int(size*1.55 + 0.5))
}

// build creates the widget tree. It runs again when the theme changes.
func (a *App) build() {
	p := &a.pal
	clear(measured)
	a.metrics()
	var off float64
	var x float32
	if a.view != nil {
		off, x = a.view.sc.off, a.view.x
		a.view.setLoading(false)
	}
	a.bg = canvas.NewRectangle(p.BgSidebar)
	a.frame = canvas.NewRectangle(p.BgMain)
	a.frame.StrokeColor, a.frame.StrokeWidth, a.frame.CornerRadius = p.Border, 1, 11
	a.top = newPane(a, a.paintTop)
	a.toolbar = newPane(a, a.paintToolbar)
	a.view = newDiffView(a)
	a.viewClip = container.NewClip(a.view) // images would otherwise spill over the toolbar
	a.view.x = x
	a.sideHd = newPane(a, a.paintSideHead)
	a.sideList = newScrollPane(a, a.paintSide)
	a.drawerScrim = newPane(a, func(g *gfx, w, h float32) {
		g.rect(0, 0, w, h, p.Scrim)
		g.regions = append(g.regions, region{box: box{0, 0, w, h}, text: true, tap: a.toggleSidebar})
	})
	a.filterBox = newNavEntry("Filter files", icon("search", p.TextFaint))
	a.filterBox.SetText(a.filter)
	a.filterBox.OnChanged = a.setFilter
	a.filterBox.toggle = a.toggleSidebar
	a.filterBox.skip = func() bool { return a.popup != nil }
	a.filterBox.onKey = func(k fyne.KeyName) bool {
		switch k {
		case fyne.KeyEscape:
			a.filterBox.SetText("")
			a.win.Canvas().Unfocus()
		case fyne.KeyReturn, fyne.KeyEnter:
			a.win.Canvas().Unfocus()
			for fi, fr := range a.files() {
				if a.matches(fr) {
					a.jumpToFile(fi, true)
					break
				}
			}
		default:
			return false
		}
		return true
	}
	a.grip = newGrip(func(dx float32) {
		a.cfg.SidebarWidth = min(max(a.cfg.SidebarWidth+dx, 190), 480)
		a.relayout()
	}, a.saveConfig)
	a.popupLayer = &fyne.Container{Layout: fillLayout{}}
	a.tipLayer, a.toastLayer = &fyne.Container{}, &fyne.Container{}
	a.root = &fyne.Container{Layout: (*rootLayout)(a), Objects: []fyne.CanvasObject{
		a.bg, a.frame, a.top, a.viewClip, a.toolbar, a.drawerScrim, a.sideHd, a.sideList, a.filterBox, a.grip,
		a.popupLayer, a.toastLayer, a.tipLayer,
	}}
	a.win.SetContent(a.root)
	a.rebuild(false)
	a.view.sc.jump(off)
	a.refreshSide()
}

type rootLayout App

func (r *rootLayout) MinSize([]fyne.CanvasObject) fyne.Size { return fyne.NewSize(420, 320) }

func (r *rootLayout) Layout(_ []fyne.CanvasObject, s fyne.Size) { (*App)(r).arrange(s) }

func (a *App) sidebarDocked() bool { return a.win.Canvas().Size().Width >= dockWidth }

func (a *App) relayout() {
	a.arrange(a.root.Size())
	a.refreshAll()
}

func (a *App) arrange(s fyne.Size) {
	put := func(o fyne.CanvasObject, x, y, w, h float32) {
		o.Move(fyne.NewPos(x, y))
		o.Resize(fyne.NewSize(max(w, 0), max(h, 0)))
	}
	w, h := s.Width, s.Height
	docked := w >= dockWidth
	if docked {
		a.drawerOpen = false
	}
	sw := min(a.cfg.SidebarWidth, w*0.4)
	showSide := docked && !a.sidebarHidden || a.drawerOpen
	if a.drawerOpen {
		sw = min(max(a.cfg.SidebarWidth, 280), w-60)
	}
	show(a.sideHd, showSide)
	show(a.sideList, showSide)
	show(a.filterBox, showSide)
	show(a.drawerScrim, a.drawerOpen)
	show(a.grip, showSide && docked)
	x := float32(0)
	if showSide && docked {
		x = sw
	}
	const headH, filterH = float32(56), float32(34)
	put(a.bg, 0, 0, w, h)
	put(a.drawerScrim, 0, 0, w, h)
	put(a.sideHd, 0, 0, sw, headH+filterH+8)
	put(a.filterBox, 10, headH, sw-20, filterH)
	put(a.sideList, 0, headH+filterH+8, sw, h-headH-filterH-8)
	put(a.grip, sw-4, 0, 8, h)

	pad := float32(10)
	if w < 620 {
		pad = 6
	}
	left := x + pad
	if x > 0 {
		left = x + 2
	}
	cw := w - left - pad
	put(a.top, left, 0, cw, topH)
	tb := a.toolbarHeight()
	put(a.frame, left, topH, cw, h-topH-pad)
	put(a.toolbar, left, topH, cw, tb)
	put(a.viewClip, left+1, topH+tb, cw-2, h-topH-pad-tb-7)
	put(a.popupLayer, 0, 0, w, h)
	put(a.tipLayer, 0, 0, w, h)
	put(a.toastLayer, 0, 0, w, h)
	a.popupLayer.Refresh()
	for _, o := range a.popupLayer.Objects {
		o.Resize(s)
	}
}

func show(o fyne.CanvasObject, on bool) {
	if on != o.Visible() {
		if on {
			o.Show()
		} else {
			o.Hide()
		}
	}
}

func (a *App) refreshAll() {
	want := a.toolbarHeight()
	if a.toolbar.Size().Height != want && a.root.Size().Width > 0 {
		a.arrange(a.root.Size())
	}
	a.top.redraw()
	a.toolbar.redraw()
	a.view.redraw()
	a.sideHd.redraw()
	a.refreshSide()
}

func (a *App) toggleSidebar() {
	if a.sidebarDocked() {
		a.sidebarHidden = !a.sidebarHidden
	} else {
		a.drawerOpen = !a.drawerOpen
	}
	a.hideTip()
	a.relayout()
}

// rebuild recreates the row list. With hold, the line at the top of the window stays put.
func (a *App) rebuild(hold bool) {
	var pos place
	if hold {
		pos = a.place()
	}
	a.side = a.buildSide() // painting the rows may repaint the list, so both must match the files
	a.rows = buildRows(rowInput{
		files: a.files(), collapsed: a.isCollapsed, visible: a.matches, revealed: a.revealed,
		text: func(p string) ([]string, bool) {
			c := a.content[p]
			if c == nil || !c.loaded {
				return nil, false
			}
			return c.lines, true
		},
		lineH: a.lineH, tabWidth: a.cfg.TabWidth,
	})
	a.maxLineNo = 0
	clear(a.endings)
	for _, fr := range a.files() {
		if n := len(fr.File.Hunks); n > 0 {
			h := &fr.File.Hunks[n-1]
			a.maxLineNo = max(a.maxLineNo, h.OldStart+h.OldCount, h.NewStart+h.NewCount)
		}
	}
	for path, rev := range a.revealed {
		if c := a.content[path]; c != nil && len(rev) > 0 {
			a.maxLineNo = max(a.maxLineNo, len(c.lines))
		}
	}
	if len(a.rows.rows) == 0 {
		a.current = 0
	}
	a.view.sc.content = a.rows.height() + a.view.sc.view*0.35
	if !hold || !a.moveTo(pos) {
		a.view.redraw()
	}
}

// place is the reading position, and where a running scroll animation is heading.
type place struct {
	at, to  anchor
	gliding bool
	top     bool // resting at the very top, which stays the top
}

func (a *App) place() place {
	sc := &a.view.sc
	p := place{at: a.rows.anchorAt(a.files(), sc.off), gliding: sc.anim != nil, top: sc.anim == nil && sc.off < 1}
	if p.gliding {
		p.to = a.rows.anchorAt(a.files(), sc.target)
	}
	return p
}

// moveTo returns to a place after the rows were rebuilt.
func (a *App) moveTo(p place) bool {
	if p.top {
		a.view.sc.jump(0)
		return true
	}
	y, ok := a.rows.find(a.files(), p.at)
	if p.gliding {
		if to, found := a.rows.find(a.files(), p.to); found {
			if !ok {
				y = to
			}
			a.view.sc.rebase(y, to)
			return true
		}
	}
	if ok {
		a.view.sc.jump(y)
	}
	return ok
}

// activeFile is the file that keys act on: the selected one, or the one under the pinned header.
func (a *App) activeFile() int {
	if a.msg != nil || len(a.rows.rows) == 0 {
		return -1
	}
	if a.sel >= 0 && a.sel < len(a.rows.headers) && a.rows.headers[a.sel] >= 0 {
		return a.sel
	}
	return a.rows.rows[a.rows.at(a.view.sc.target)].file
}

// --- startup and folders --------------------------------------------------------------------

func (a *App) start(path string, resumed bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	v, err := gitx.CheckVersion(ctx)
	need := fmt.Sprintf("Diffdeck needs git %d.%d or newer.", gitx.MinGitMajor, gitx.MinGitMinor)
	if err != nil {
		a.onUI(func() {
			a.stopLoading()
			a.showMessage(&message{icon: "alert", title: "Git was not found", body: need, detail: err.Error()})
		})
		return
	}
	if !v.Supported() {
		a.onUI(func() {
			a.stopLoading()
			a.showMessage(&message{icon: "alert", title: "Git is too old", body: fmt.Sprintf("Found git %s. %s", v, need)})
		})
		return
	}
	if resumed {
		return
	}
	a.onUIWait(func() {
		if path == "" && len(a.cfg.Folders) == 0 {
			// First run from a terminal: start with the repository the user is in.
			if wd, err := os.Getwd(); err == nil {
				if home, _ := os.UserHomeDir(); wd != home && wd != "/" {
					path = wd
				}
			}
			if path != "" {
				if _, inside, err := repo.DiscoverRepos(path); err != nil || !inside {
					path = ""
				}
			}
		}
	})
	if path != "" {
		roots, inside, err := repo.DiscoverRepos(path)
		if err == nil && (inside || len(roots) == 1) {
			a.onUI(func() { a.addFolders(roots[:1]) })
			return
		}
		a.onUI(func() {
			a.openLast()
			if err != nil {
				a.toast("Cannot open " + tildify(path))
				return
			}
			if len(roots) == 0 {
				a.toast("No git repository in " + tildify(path))
				return
			}
			a.openAddFolder()
			a.popup.entry.SetText(tildify(path) + "/")
		})
		return
	}
	a.onUI(a.openLast)
}

// openPath handles a folder dropped onto the window.
func (a *App) openPath(path string) {
	go func() {
		roots, inside, err := repo.DiscoverRepos(path)
		a.onUI(func() {
			switch {
			case err != nil || len(roots) == 0:
				a.toast("No git repository in " + tildify(path))
			case inside:
				a.addFolders(roots[:1])
			default:
				a.addFolders(roots)
			}
		})
	}()
}

// chooseAtStart picks the folder to open when that is clear without asking git.
func (a *App) chooseAtStart(path string) bool {
	if path == "" {
		return a.chooseLast()
	}
	full, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	if full, err = filepath.EvalSymlinks(full); err != nil || !a.hasFolder(full) {
		return false
	}
	a.repoPath = full
	return true
}

// chooseLast picks the folder that was open last, or the first one that exists.
func (a *App) chooseLast() bool {
	target := ""
	for _, f := range a.cfg.Folders {
		if _, err := os.Stat(f); err != nil {
			a.missing[f] = true
			continue
		}
		if target == "" || f == a.st.LastRepo {
			target = f
		}
	}
	if target == "" {
		return false
	}
	if target == a.st.LastRepo {
		a.wantRef = a.st.LastBranch
	}
	a.repoPath = target
	return true
}

func (a *App) openLast() {
	if !a.chooseLast() {
		a.showNoFolders()
		return
	}
	a.refreshSide()
	a.reload(false)
}

func (a *App) showNoFolders() {
	a.showMessage(&message{icon: "folder", title: "Add a folder to see its changes",
		body:    "Pick any git repository. You will see everything your branch changes, including work that is not committed yet.",
		actions: []msgAction{{"Add folder", btnPrimary, a.openAddFolder}}})
}

func (a *App) hasFolder(p string) bool {
	for _, f := range a.cfg.Folders {
		if f == p {
			return true
		}
	}
	return false
}

// addFolders adds repositories to the list and opens the first of them.
func (a *App) addFolders(paths []string) {
	for i := range paths {
		paths[i] = filepath.Clean(paths[i])
		if !a.hasFolder(paths[i]) {
			a.cfg.Folders = append(a.cfg.Folders, paths[i])
		}
	}
	a.saveConfig()
	a.selectRepo(paths[0])
}

func (a *App) removeFolder(folder string) {
	keep := a.cfg.Folders[:0:0]
	for _, f := range a.cfg.Folders {
		if f != folder {
			keep = append(keep, f)
		}
	}
	a.cfg.Folders = keep
	a.saveConfig()
	if folder != a.repoPath {
		a.refreshSide()
		return
	}
	if a.cancel != nil {
		a.cancel()
	}
	a.gen++
	a.repoPath, a.snap, a.prInfo, a.banners, a.pending = "", nil, nil, nil, false
	a.wantRef, a.wantTree = "", ""
	a.rebuild(false) // the rows of the removed folder must not be painted again
	a.openLast()
}

func (a *App) selectRepo(folder string) {
	if folder == a.repoPath && a.snap != nil && a.snap.repo == folder && a.msg == nil {
		return
	}
	a.repoPath = folder
	a.wantRef, a.wantTree = "", ""
	a.scope = diff.ScopeAll
	a.resetView()
	if a.filter != "" {
		a.filterBox.SetText("")
	}
	a.refreshSide()
	a.reload(false)
}

func (a *App) selectBranch(b repo.BranchInfo) {
	a.wantRef, a.wantTree = b.FullRef, b.WorktreePath
	a.resetView()
	a.reload(false)
}

func (a *App) resetView() {
	a.prInfo, a.prReason = nil, ""
	clear(a.collapsed)
	clear(a.bigLoaded)
	clear(a.revealed)
	clear(a.content)
	clear(a.pictures)
}

func (a *App) setBase(ref string) {
	if a.snap == nil {
		return
	}
	a.st.SetBaseOverride(a.snap.repo, branchKey(&a.snap.branch), ref)
	a.saveState()
	a.reload(false)
}

func (a *App) setScope(s diff.Scope) {
	if a.scope == s || a.snap == nil {
		return
	}
	if s == diff.ScopeUncommitted && a.snap.branch.WorktreePath == "" {
		a.toast("This branch is not checked out anywhere")
		return
	}
	a.scope = s
	clear(a.revealed)
	a.reload(false)
	a.toolbar.redraw()
}

func (a *App) setFilter(q string) {
	a.filter = strings.ToLower(strings.TrimSpace(q))
	a.sel = -1
	a.rebuild(false)
	a.view.sc.jump(0)
	a.refreshSide()
}

// --- files ----------------------------------------------------------------------------------

// viewKey is where the ticks of a scope are stored. Scopes are kept apart because the same file
// can have a different diff in each.
func (a *App) viewKey(s diff.Scope) string {
	if s == diff.ScopeAll {
		return branchKey(&a.snap.branch)
	}
	return branchKey(&a.snap.branch) + "\x00" + string(s)
}

var scopes = []diff.Scope{diff.ScopeAll, diff.ScopeCommitted, diff.ScopeUncommitted}

// isViewed is true when exactly this diff was ticked, in any scope.
func (a *App) isViewed(fr *review.FileReview) bool {
	for _, s := range scopes {
		if e, ok := a.st.GetViewed(a.snap.repo, a.viewKey(s), fr.File.Path); ok && e.Hash == fr.ContentHash {
			return true
		}
	}
	return false
}

// changedSinceViewed is true when the file was ticked and its diff is different now.
func (a *App) changedSinceViewed(fr *review.FileReview) bool {
	e, ok := a.st.GetViewed(a.snap.repo, a.viewKey(a.snap.scope), fr.File.Path)
	return ok && e.Hash != "" && !a.isViewed(fr)
}

func (a *App) isCollapsed(fr *review.FileReview) bool {
	if c, ok := a.collapsed[fr.File.Path]; ok {
		return c
	}
	return a.isViewed(fr) || (fr.CollapseDef && !a.bigLoaded[fr.File.Path])
}

func (a *App) toggleCollapsed(fi int) {
	fr := a.files()[fi]
	a.setCollapsed(fi, !a.isCollapsed(fr))
}

func (a *App) setCollapsed(fi int, c bool) {
	a.collapsed[a.files()[fi].File.Path] = c
	a.afterFold(fi)
}

// afterFold keeps the file's header in place when its body appears or disappears.
func (a *App) afterFold(fi int) {
	head := a.rows.headers[fi]
	var delta float64
	if head >= 0 {
		delta = max(a.view.sc.off-a.rows.ys[head], 0)
		delta = a.view.sc.off - a.rows.ys[head] - delta
	}
	a.rebuild(false)
	if h := a.rows.headers[fi]; h >= 0 {
		a.view.sc.jump(a.rows.ys[h] + delta)
	}
	a.toolbar.redraw()
	a.refreshSide()
}

func (a *App) toggleViewed(fi int) {
	fr := a.files()[fi]
	if a.isViewed(fr) {
		for _, s := range scopes {
			if e, ok := a.st.GetViewed(a.snap.repo, a.viewKey(s), fr.File.Path); ok && e.Hash == fr.ContentHash {
				a.st.SetViewed(a.snap.repo, a.viewKey(s), fr.File.Path, "")
			}
		}
	} else {
		a.st.SetViewed(a.snap.repo, a.viewKey(a.snap.scope), fr.File.Path, fr.ContentHash)
	}
	delete(a.collapsed, fr.File.Path)
	a.saveState()
	a.afterFold(fi)
}

func (a *App) jumpToFile(fi int, fromList bool) {
	if fi < 0 || fi >= len(a.rows.headers) || a.rows.headers[fi] < 0 {
		return
	}
	a.sel = fi
	a.view.scrollToRow(a.rows.headers[fi], 0)
	a.view.redraw()
	if fromList && a.drawerOpen {
		a.toggleSidebar()
	}
}

// stepFile moves to the next or previous file that passes the filter.
func (a *App) stepFile(d int) {
	best := -1
	if a.activeFile() == a.sel && a.sel >= 0 {
		// Files near the end cannot scroll to the top, so step from the selection.
		for fi := a.sel + d; fi >= 0 && fi < len(a.rows.headers); fi += d {
			if a.rows.headers[fi] >= 0 {
				best = fi
				break
			}
		}
		a.jumpToFile(best, false)
		return
	}
	target := a.view.sc.target
	for fi, h := range a.rows.headers {
		if h < 0 {
			continue
		}
		y := a.rows.ys[h]
		if d > 0 && y > target+1 {
			best = fi
			break
		}
		if d < 0 && y < target-1 {
			best = fi
		}
	}
	a.jumpToFile(best, false)
}

func (a *App) jumpToFlag(fi, k int) {
	fr := a.files()[fi]
	if k >= len(fr.Flags) {
		return
	}
	line := fr.Flags[k].Line
	if a.isCollapsed(fr) {
		a.setCollapsed(fi, false)
	}
	best := -1
	for i := a.rows.headers[fi]; i >= 0 && i < len(a.rows.rows) && a.rows.rows[i].file == fi; i++ {
		r := a.rows.rows[i]
		if r.kind != rowLine {
			continue
		}
		ln := fr.File.Hunks[r.hunk].Lines[r.line]
		if line > 0 && ln.Kind == diff.LineAdd && ln.NewNum == line {
			best = i
			break
		}
		if best < 0 && line > 0 && ln.Kind == diff.LineDel && ln.OldNum == line {
			best = i
		}
	}
	if best < 0 {
		a.jumpToFile(fi, false)
		return
	}
	a.sel = -1
	a.view.setFocus(fi, a.rows.rows[best].hunk)
	a.view.scrollToRow(best, headerH+a.lineH*4)
}

func (a *App) copyText(s, done string) {
	if c := a.fy.Clipboard(); c != nil {
		c.SetContent(s)
	}
	a.toast(done)
}

func (a *App) copyHunk(fi, hi int) {
	f := a.files()[fi].File
	if hi < len(f.Hunks) {
		start, end := hunkRange(&f.Hunks[hi])
		a.view.setFocus(fi, hi)
		a.copyText(formatHunkForAgent(f.Path, &f.Hunks[hi]), fmt.Sprintf("Copied %s:%d-%d", f.Path, start, end))
	}
}

// --- settings -------------------------------------------------------------------------------

func (a *App) setTheme(name string) {
	if a.cfg.Theme == name {
		return
	}
	a.cfg.Theme = name
	a.pal = paletteForName(name)
	a.fy.Settings().SetTheme(newAppTheme(a.pal))
	a.closePopup()
	a.build()
	a.relayout()
	a.openSettings()
	a.saveConfig()
}

func (a *App) setFontSize(n int) {
	if n < 9 || n > 24 {
		return
	}
	pos := a.place()
	a.cfg.FontSize = n
	a.metrics()
	a.rebuild(false)
	a.moveTo(pos)
	if a.popup != nil {
		a.popup.pane.redraw()
	}
	a.saveConfig()
}

func (a *App) setTabWidth(n int) {
	a.cfg.TabWidth = n
	a.popup.pane.redraw()
	a.saveConfig()
	a.reload(true) // word highlights are computed for a tab width
}

func (a *App) setPR(on bool) {
	a.cfg.PREnabled = on
	a.prInfo, a.prReason = nil, ""
	a.saveConfig()
	a.popup.pane.redraw()
	a.top.redraw()
	a.lookupPR()
}

// The store keeps writes in order, so a slow save never overwrites a newer one.
func (a *App) saveConfig() {
	c := a.cfg.Clone()
	go func() { _ = store.SaveConfig(c) }()
}

func (a *App) saveState() {
	s := a.st.Clone()
	go func() { _ = store.SaveState(s) }()
}

// --- pull request ---------------------------------------------------------------------------

func (a *App) lookupPR() {
	s := a.snap
	if !a.cfg.PREnabled || s == nil || s.branch.IsDetached {
		return
	}
	go func() {
		info, why := a.prClient.Lookup(context.Background(), s.rs.Root, s.branch.Name, s.branch.FullRef)
		a.onUI(func() {
			if a.snap == nil || a.snap.repo != s.repo || a.snap.branch.FullRef != s.branch.FullRef || !a.cfg.PREnabled {
				return
			}
			newBase := info != nil && (a.prInfo == nil || a.prInfo.BaseRefName != info.BaseRefName)
			a.prInfo, a.prReason = info, why
			a.top.redraw()
			// The PR may target another branch than the default one.
			if newBase && !a.snap.base.IsManual && a.snap.base.Source != "pr" && !strings.HasSuffix(a.snap.base.DisplayName, info.BaseRefName) {
				a.reload(true)
			}
		})
	}()
}

// --- live refresh ---------------------------------------------------------------------------

func (a *App) poke() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// watch polls the open repository and reloads the diff when something changed.
func (a *App) watch() {
	for {
		var repoRoot, tree, last string
		var focused, busy, failed bool
		a.onUIWait(func() {
			focused = a.focused
			busy = a.pending
			failed = a.msg != nil && a.msg.retry && a.repoPath != ""
			if a.snap != nil && a.snap.repo == a.repoPath {
				repoRoot, tree, last = a.snap.rs.Root, a.snap.branch.WorktreePath, a.snap.finger
			}
		})
		wait := 2 * time.Second
		if !focused {
			wait = 10 * time.Second
		}
		if failed && !busy {
			// The error on screen may be over: the agent was mid-operation, a disk came back.
			wait = max(wait, 5*time.Second)
			a.onUI(func() {
				if !a.pending && a.msg != nil && a.msg.retry {
					a.reload(true)
				}
			})
		} else if repoRoot != "" && !busy {
			t := time.Now()
			now, err := review.Fingerprint(context.Background(), repoRoot, tree)
			if took := time.Since(t); took > 200*time.Millisecond {
				wait = max(wait, 10*took)
			}
			if err != nil || now != last {
				a.onUI(func() {
					if a.snap != nil && a.snap.rs.Root == repoRoot && a.snap.finger == last && !a.pending {
						a.reload(true)
					}
				})
			}
		}
		select {
		case <-time.After(wait):
		case <-a.wake:
		}
	}
}

// watchOthers keeps the dots beside the other folders up to date, one folder at a time.
func (a *App) watchOthers() {
	for {
		var folders []string
		var active string
		a.onUIWait(func() {
			folders, active = append(folders, a.cfg.Folders...), a.repoPath
		})
		for _, f := range folders {
			_, serr := os.Stat(f)
			dirty := false
			if serr == nil && f != active {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				dirty, _ = repo.CheckHasUncommitted(ctx, f)
				cancel()
			}
			a.onUI(func() {
				gone := serr != nil
				if a.missing[f] == gone && (f == a.repoPath || a.dirty[f] == dirty) {
					return
				}
				a.missing[f] = gone
				if f != a.repoPath {
					a.dirty[f] = dirty
				}
				a.refreshSide()
			})
		}
		time.Sleep(30 * time.Second)
	}
}

// --- keyboard -------------------------------------------------------------------------------

func (a *App) typing() bool {
	_, ok := a.win.Canvas().Focused().(*navEntry)
	return ok
}

func (a *App) keys() {
	c := a.win.Canvas()
	c.AddShortcut(&desktop.CustomShortcut{KeyName: fyne.KeyB, Modifier: fyne.KeyModifierControl}, func(fyne.Shortcut) { a.toggleSidebar() })
	c.SetOnTypedRune(a.typedRune)
	c.SetOnTypedKey(a.typedKey)
}

func (a *App) typedKey(ev *fyne.KeyEvent) {
	if a.popup != nil {
		if a.popup.key != nil {
			a.popup.key(ev.Name)
		} else if ev.Name == fyne.KeyEscape {
			a.closePopup()
		}
		return
	}
	if a.typing() {
		return
	}
	sc := &a.view.sc
	page := sc.view - float64(headerH+a.lineH*2)
	const quick, slow = 90 * time.Millisecond, 160 * time.Millisecond
	switch ev.Name {
	case fyne.KeyDown, fyne.KeyUp, fyne.KeyPageDown, fyne.KeyPageUp, fyne.KeySpace, fyne.KeyHome, fyne.KeyEnd:
		a.sel = -1
	}
	switch ev.Name {
	case fyne.KeyDown:
		sc.glide(sc.target+float64(a.lineH)*3, quick)
	case fyne.KeyUp:
		sc.glide(sc.target-float64(a.lineH)*3, quick)
	case fyne.KeyRight:
		a.view.scrollX(a.charW * 8)
	case fyne.KeyLeft:
		a.view.scrollX(-a.charW * 8)
	case fyne.KeyPageDown:
		sc.glide(sc.target+page, slow)
	case fyne.KeyPageUp:
		sc.glide(sc.target-page, slow)
	case fyne.KeySpace:
		if d, ok := a.fy.Driver().(desktop.Driver); ok && d.CurrentKeyModifiers()&fyne.KeyModifierShift != 0 {
			page = -page
		}
		sc.glide(sc.target+page, slow)
	case fyne.KeyHome:
		sc.glide(0, slow)
	case fyne.KeyEnd:
		sc.glide(sc.max(), slow)
	case fyne.KeyEscape:
		if a.drawerOpen {
			a.toggleSidebar()
		} else if a.view.focus.on {
			a.view.focus.on = false
			a.view.redraw()
		}
	}
}

func (a *App) typedRune(r rune) {
	if a.popup != nil || a.typing() {
		return
	}
	active := a.activeFile()
	switch r {
	case 'n', 'p', 'g', 'G':
		a.sel = -1
	}
	switch r {
	case 'j':
		a.stepFile(1)
	case 'k':
		a.stepFile(-1)
	case 'n':
		a.view.stepHunk(1)
	case 'p':
		a.view.stepHunk(-1)
	case 'v':
		if fi := active; fi >= 0 {
			was := a.isViewed(a.files()[fi])
			a.toggleViewed(fi)
			if !was {
				for n := fi + 1; n < len(a.rows.headers); n++ {
					if a.rows.headers[n] >= 0 {
						a.jumpToFile(n, false)
						break
					}
				}
			}
		}
	case 'x':
		if active >= 0 {
			a.toggleCollapsed(active)
		}
	case 'c':
		if fi, hi, ok := a.view.currentHunk(); ok {
			a.copyHunk(fi, hi)
		}
	case 'b':
		a.openBranches()
	case '1':
		a.setScope(diff.ScopeAll)
	case '2':
		a.setScope(diff.ScopeCommitted)
	case '3':
		a.setScope(diff.ScopeUncommitted)
	case 'g':
		a.view.sc.glide(0, 160*time.Millisecond)
	case 'G':
		a.view.sc.glide(a.view.sc.max(), 160*time.Millisecond)
	case 'r':
		a.reload(true)
		a.toast("Refreshed")
	case '/':
		if a.sidebarDocked() && a.sidebarHidden || !a.sidebarDocked() && !a.drawerOpen {
			a.toggleSidebar()
		}
		a.win.Canvas().Focus(a.filterBox)
	case '?':
		a.openShortcuts()
	}
}
