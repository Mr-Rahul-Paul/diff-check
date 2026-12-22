package ui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"diffdeck/internal/diff"
	"diffdeck/internal/pr"
	"diffdeck/internal/review"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/test"
)

// topLine describes the first code line below the pinned header.
func (h *harness) topLine() string {
	rs := h.rows
	for i := rs.at(h.view.sc.off + float64(headerH)); i < len(rs.rows); i++ {
		if k := rs.rows[i].kind; k == rowLine || k == rowContext {
			text := rs.lineAt(h.files(), rs.rows[i]).text
			return text
		}
	}
	return ""
}

func (h *harness) screenY(text string) float64 {
	for i, r := range h.rows.rows {
		if r.kind == rowLine {
			if h.rows.lineAt(h.files(), r).text == text {
				return h.rows.ys[i] - h.view.sc.off
			}
		}
	}
	h.t.Fatalf("line %q is not in the diff", text)
	return 0
}

func TestLiveEditKeepsReadingPosition(t *testing.T) {
	dir := demoRepo(t)
	h := start(t, 1200, 500, "dark", dir)
	const line = "    if not result:"
	h.view.sc.jump(h.screenY(line) + h.view.sc.off - 100)
	before := h.screenY(line)

	// The agent adds lines above the reading position, in the same file and in an earlier one.
	src, _ := os.ReadFile(filepath.Join(dir, "chatbot/ai.py"))
	write(t, dir, "chatbot/ai.py", strings.Replace(string(src), "from typing import Optional\n", "from typing import Optional\nimport os\nimport re\nimport sys\n", 1))
	write(t, dir, "chatbot/aaa.py", numbered("a", 40))
	h.reload(true)
	h.settle()
	if h.fileIndex("chatbot/aaa.py") > h.fileIndex("chatbot/ai.py") {
		t.Fatal("test setup: the new file should sort first")
	}
	if after := h.screenY(line); after != before {
		t.Fatalf("the line moved from y=%v to y=%v", before, after)
	}
}

func TestViewedIsClearedByAnEdit(t *testing.T) {
	dir := demoRepo(t)
	h := start(t, 1200, 700, "dark", dir)
	fi := h.fileIndex("chatbot/cache.py")
	h.toggleViewed(fi)
	fr := h.files()[fi]
	if !h.isViewed(fr) || !h.isCollapsed(fr) {
		t.Fatal("a viewed file must be ticked and collapsed")
	}
	h.reload(true)
	h.settle()
	if fr = h.files()[h.fileIndex("chatbot/cache.py")]; !h.isViewed(fr) {
		t.Fatal("a reload without changes must keep the tick")
	}
	write(t, dir, "chatbot/cache.py", "changed = True\n")
	for range 2 { // the note must survive later refreshes
		h.reload(true)
		h.settle()
		fr = h.files()[h.fileIndex("chatbot/cache.py")]
		if h.isViewed(fr) || h.isCollapsed(fr) || !h.changedSinceViewed(fr) {
			t.Fatal("an edited file must be unticked, open and marked as changed")
		}
	}
	// Ticks belong to a scope: another scope is not "changed since you viewed it".
	h.key('3')
	if h.changedSinceViewed(h.files()[h.fileIndex("chatbot/cache.py")]) {
		t.Fatal("switching scope must not claim the file changed")
	}
}

func TestScopesAndBranches(t *testing.T) {
	dir := demoRepo(t)
	h := start(t, 1200, 700, "dark", dir)
	if n := len(h.files()); n != 7 {
		t.Fatalf("all changes: %d files", n)
	}
	h.key('2')
	if n := len(h.files()); n != 1 {
		t.Fatalf("committed: %d files", n)
	}
	h.key('3')
	if n := len(h.files()); n != 7 {
		t.Fatalf("uncommitted: %d files", n)
	}
	for _, b := range h.snap.rs.Branches {
		if b.Name == "main" {
			h.selectBranch(b)
		}
	}
	h.settle()
	if h.snap.branch.Name != "main" || h.scope != diff.ScopeAll || h.msg == nil {
		t.Fatalf("main: branch %q scope %q msg %v", h.snap.branch.Name, h.scope, h.msg)
	}
	h.key('3')
	if h.scope != diff.ScopeAll {
		t.Fatal("uncommitted must stay disabled for a branch that is not checked out")
	}
	out, _ := exec.Command("git", "-C", dir, "branch", "--show-current").Output()
	if strings.TrimSpace(string(out)) != "feature/chatbot" {
		t.Fatalf("the checked-out branch changed to %s", out)
	}
}

func TestRevealShowsTheRealLines(t *testing.T) {
	dir := demoRepo(t)
	h := start(t, 1200, 700, "dark", dir)
	fi := h.fileIndex("chatbot/ai.py")
	f := h.files()[fi].File
	h.reveal(fi, 1, 20)
	src, _ := os.ReadFile(filepath.Join(dir, "chatbot/ai.py"))
	lines := strings.Split(string(src), "\n")
	old, err := exec.Command("git", "-C", dir, "show", "main:chatbot/ai.py").Output()
	if err != nil {
		t.Fatal(err)
	}
	oldLines := strings.Split(string(old), "\n")
	n := 0
	for _, r := range h.rows.rows {
		if r.kind != rowContext {
			continue
		}
		n++
		if lines[r.line-1] != oldLines[r.old-1] {
			t.Fatalf("revealed line %d/%d differs between the sides", r.old, r.line)
		}
		if h.content[f.Path].lines[r.line-1] != lines[r.line-1] {
			t.Fatalf("revealed line %d has the wrong text", r.line)
		}
	}
	if n != 20 {
		t.Fatalf("revealed %d lines, want 20", n)
	}
	h.reveal(fi, 1, 1000)
	for _, r := range h.rows.rows {
		if r.kind == rowSep && r.file == fi && r.hunk == 1 && r.old != 0 {
			t.Fatalf("%d lines still hidden", r.old)
		}
	}
	h.shot("20-revealed")
}

func (h *harness) tapAt(o fyne.CanvasObject, x, y float32) {
	p := h.fy.Driver().AbsolutePositionForObject(o)
	test.TapCanvas(h.win.Canvas(), p.AddXY(x, y))
	h.settle()
}

func TestMouse(t *testing.T) {
	h := start(t, 1200, 700, "dark", demoRepo(t))
	w := h.view.Size().Width
	h.tapAt(h.view, 200, 20) // first file header
	if !h.isCollapsed(h.files()[0]) {
		t.Fatal("a click on the header must collapse the file")
	}
	h.tapAt(h.view, 200, 20)
	h.tapAt(h.view, w-30, 20)
	if !h.isViewed(h.files()[0]) {
		t.Fatal("a click on the checkbox must mark the file as viewed")
	}
	h.tapAt(h.top, 100, 30)
	if h.popup == nil || h.popup.id != "branch" {
		t.Fatal("the branch button must open the list")
	}
	test.Type(h.popup.entry, "main")
	h.popup.entry.TypedKey(&fyne.KeyEvent{Name: fyne.KeyReturn})
	h.settle()
	if h.popup != nil || h.snap.branch.Name != "main" {
		t.Fatalf("typing a name and Enter must select it, got %q", h.snap.branch.Name)
	}
	h.tapAt(h.top, 100, 30)
	h.tapAt(h.popupLayer, 1190, 690)
	if h.popup != nil {
		t.Fatal("a click outside must close the list")
	}
}

func TestTypingDoesNotTriggerShortcuts(t *testing.T) {
	h := start(t, 1200, 700, "dark", demoRepo(t))
	h.key('/')
	if !h.typing() {
		t.Fatal("/ must focus the filter")
	}
	h.typedRune('2')
	if h.scope != diff.ScopeAll {
		t.Fatal("a shortcut fired while typing")
	}
	h.filterBox.SetText("cache")
	h.settle()
	n := 0
	for _, r := range h.rows.rows {
		if r.kind == rowHeader {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("the filter shows %d files, want 1", n)
	}
}

func TestStepping(t *testing.T) {
	h := start(t, 1200, 500, "dark", demoRepo(t))
	seen := []string{h.files()[h.current].File.Path}
	for range len(h.files()) - 1 {
		h.key('j')
		seen = append(seen, h.files()[h.current].File.Path)
	}
	for i := 1; i < len(seen); i++ {
		if seen[i] == seen[i-1] && i < 5 {
			t.Fatalf("j did not move: %v", seen)
		}
	}
	for range 20 {
		h.key('k')
	}
	if h.current != 0 || h.view.sc.off != 0 {
		t.Fatal("k must return to the top")
	}
	h.key('n')
	h.key('n')
	if fi, hi, ok := h.view.currentHunk(); !ok || fi != 0 || hi != 1 {
		t.Fatalf("second change: file %d hunk %d %v", fi, hi, ok)
	}
	h.key('p')
	if _, hi, _ := h.view.currentHunk(); hi != 0 {
		t.Fatal("p must go back to the first change")
	}
}

// TestNoOverlap draws the window at many widths and checks that no two texts in the fixed bars
// and file headers run into each other, and that nothing leaves its pane.
func TestNoOverlap(t *testing.T) {
	dir := demoRepo(t)
	long := "a/very/long/path/that/keeps/going/and/going/component_with_a_long_name.test.tsx"
	write(t, dir, long, "it.only('x', () => { console.log(1); debugger })\n// eslint-disable-next-line\n// AKIAABCDEFGHIJKLMNOP\n")
	h := start(t, 1200, 700, "dark", dir)
	h.jumpToFile(h.fileIndex(long), false)
	check := func(name string, g *gfx, maxY, width float32) {
		type span struct {
			s          string
			x0, x1, y0 float32
			y1         float32
		}
		var spans []span
		for _, o := range g.objs {
			tx, ok := o.(*canvas.Text)
			if !ok || tx.Position().Y > maxY {
				continue
			}
			p, s := tx.Position(), tx.Size()
			if p.X < -0.5 || p.X+s.Width > width+0.5 {
				t.Errorf("%s at %v: %q leaves the pane (%v..%v)", name, width, tx.Text, p.X, p.X+s.Width)
			}
			spans = append(spans, span{tx.Text, p.X, p.X + s.Width, p.Y + 3, p.Y + s.Height - 3})
		}
		for i, a := range spans {
			for _, b := range spans[i+1:] {
				if a.x0 < b.x1-0.5 && b.x0 < a.x1-0.5 && a.y0 < b.y1 && b.y0 < a.y1 {
					t.Errorf("%s at %v: %q overlaps %q", name, width, a.s, b.s)
				}
			}
		}
	}
	for w := float32(420); w <= 1900; w += 37 {
		h.win.Resize(fyne.NewSize(w, 700))
		h.relayout()
		h.jumpToFile(h.fileIndex(long), false)
		check("top bar", &h.top.g, 999, h.top.Size().Width)
		check("toolbar", &h.toolbar.g, 999, h.toolbar.Size().Width)
		var g gfx
		g.begin()
		vw := h.view.Size().Width
		h.view.paintHeader(&g, h.fileIndex(long), 0, vw)
		check("header", &g, 999, vw)
		for _, r := range h.rows.rows {
			if r.kind == rowSep {
				g.begin()
				h.view.paintSep(&g, r, 0, vw)
				check("separator", &g, 999, vw)
			}
		}
	}
	h.win.Resize(fyne.NewSize(800, 700))
	h.relayout()
	h.shot("21-long-path")
}

func TestPullRequestBox(t *testing.T) {
	dir := demoRepo(t)
	git(t, dir, "branch", "feature/base", "main")
	h := start(t, 1400, 700, "dark", dir)
	h.cfg.PREnabled = true
	h.prInfo = &pr.PRInfo{Number: 123, Title: "Make answers survive an empty model response", State: "OPEN",
		URL: "https://github.com/x/y/pull/123", BaseRefName: "main", HasNotPushed: true, NotPushed: 2, ChecksSummary: "3 passed"}
	parent := h.snap.branch
	parent.Name, parent.FullRef = "feature/parser", "refs/heads/feature/parser"
	h.snap.base.StackedOn = &parent
	h.updateBanners()
	h.relayout()
	h.shot("30-pr")
	if h.prBox.w == 0 || h.prBox.x < h.branchBox.x+h.branchBox.w {
		t.Fatalf("the PR box must sit to the right of the branch button: %+v %+v", h.branchBox, h.prBox)
	}
	h.win.Resize(fyne.NewSize(700, 700))
	h.relayout()
	h.shot("31-pr-narrow")
	if h.prBox.w > 0 && h.prBox.x+h.prBox.w > h.top.Size().Width {
		t.Fatal("the PR box leaves the window")
	}
}

func TestLayoutLine(t *testing.T) {
	text := func(p []piece) (s string) {
		for _, x := range p {
			s += x.text
		}
		return
	}
	p, cols, _ := layoutLine([]tokSpan{{text: "a\tb"}, {text: "\tc"}}, 4)
	if text(p) != "a   b   c" || cols != 9 {
		t.Fatalf("tabs: %q %d", text(p), cols)
	}
	p, cols, at := layoutLine([]tokSpan{{text: "x漢y"}}, 4)
	if cols != 4 || len(p) != 3 || p[2].col != 3 || at[2] != 3 {
		t.Fatalf("wide: %v %d %v", p, cols, at)
	}
	if p, _, _ = layoutLine([]tokSpan{{text: "a\u202eb"}}, 4); !strings.Contains(text(p), "RLO") {
		t.Fatalf("hidden characters must be visible: %q", text(p))
	}
}

func TestHighlightSpansMultilineStrings(t *testing.T) {
	lines := []string{"def f():", `    """Doc`, "    more doc", `    """`, "    return 1"}
	toks := highlight("x.py", lines)
	if len(toks) < len(lines) || toks[2][0].kind != tokString {
		t.Fatalf("a docstring line must be a string: %v", toks)
	}
	for i, l := range lines {
		if !sameText(toks[i], l) {
			t.Fatalf("line %d: %v does not spell %q", i, toks[i], l)
		}
	}
}

func TestCopyForAgent(t *testing.T) {
	h := &diff.Hunk{NewStart: 41, NewCount: 2, OldStart: 41, OldCount: 2, Header: "@@ -41,2 +41,2 @@", Lines: []diff.Line{
		{Kind: diff.LineDel, Text: "a"}, {Kind: diff.LineAdd, Text: "```b"}, {Text: "c", NoNewline: true}}}
	got := formatHunkForAgent("x.md", h)
	want := "x.md:41-42\n````diff\n@@ -41,2 +41,2 @@\n-a\n+```b\n c\n\\ No newline at end of file\n````\n"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func bigDiff(files, lines int) []*review.FileReview {
	var out []*review.FileReview
	for i := range files {
		h := diff.Hunk{NewStart: 1, NewCount: lines, Header: "@@ -0,0 +1 @@"}
		for j := range lines {
			h.Lines = append(h.Lines, diff.Line{Kind: diff.LineKind(j % 3), NewNum: j + 1, OldNum: j + 1, Text: "\tif value := compute(ctx, input); value != nil { return value }"})
		}
		out = append(out, &review.FileReview{ContentHash: "x", File: &diff.FileEntry{Path: "pkg/file" + thousands(i) + ".go", Status: diff.StatusModified, PatchLoaded: true, Hunks: []diff.Hunk{h}}})
	}
	return out
}

func BenchmarkScroll50kRows(b *testing.B) {
	a := newApp(test.NewTempApp(b), "bench")
	a.pal = DarkPalette
	a.cfg.FontSize, a.cfg.TabWidth, a.cfg.SidebarWidth = 13, 4, 260
	a.fy.Settings().SetTheme(newAppTheme(a.pal))
	a.win = test.NewTempWindow(b, nil)
	a.build()
	a.win.Resize(fyne.NewSize(1600, 900))
	a.snap = &snapshot{files: bigDiff(50, 1000), rs: nil}
	a.st.Viewed = nil
	a.rebuild(false)
	b.ResetTimer()
	for i := range b.N {
		a.view.sc.jump(float64(i*37) / 1)
		if a.view.sc.off >= a.view.sc.max() {
			a.view.sc.jump(0)
		}
	}
}

func TestErrorsAreShownAndRecover(t *testing.T) {
	dir := demoRepo(t)
	h := start(t, 1200, 700, "dark", dir)
	if err := os.Rename(dir, dir+"-away"); err != nil {
		t.Fatal(err)
	}
	h.reload(true)
	h.settle()
	if h.msg == nil || h.msg.title != "Folder not found" {
		t.Fatalf("message: %+v", h.msg)
	}
	h.shot("22-missing")
	if err := os.Rename(dir+"-away", dir); err != nil {
		t.Fatal(err)
	}
	h.reload(true)
	h.settle()
	if h.msg != nil || len(h.files()) != 7 {
		t.Fatal("the diff must come back")
	}
	write(t, dir, ".git/HEAD", "garbage\n")
	h.reload(true)
	h.settle()
	if h.msg == nil {
		t.Fatal("a broken repository must show an error")
	}
	h.msg.open = true
	h.view.redraw()
	h.shot("23-error")
}

func TestLargeFilesStillGetFlags(t *testing.T) {
	dir := demoRepo(t)
	write(t, dir, "big.py", numbered("n", 1600)+"key = 'AKIAABCDEFGHIJKLMNOP'\n")
	h := start(t, 1200, 700, "dark", dir)
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); {
		h.settle()
		if len(h.files()[h.fileIndex("big.py")].Flags) > 0 {
			break
		}
	}
	fi := h.fileIndex("big.py")
	fr := h.files()[fi]
	if len(fr.Flags) == 0 || !h.isCollapsed(fr) {
		t.Fatalf("flags %v collapsed %v", fr.Flags, h.isCollapsed(fr))
	}
	h.loadLarge(fi)
	(<-h.queue)()
	h.settle()
	if fr = h.files()[fi]; !fr.File.PatchLoaded || h.isCollapsed(fr) {
		t.Fatal("the large diff must open")
	}
	h.jumpToFlag(fi, 0)
	h.shot("24-large-flag")
	if y := h.screenY("key = 'AKIAABCDEFGHIJKLMNOP'"); y < 0 || y > float64(h.view.Size().Height) {
		t.Fatalf("the flagged line is not on screen: y=%v", y)
	}
}

func TestLineEndingsAndHiddenCharacters(t *testing.T) {
	dir := demoRepo(t)
	write(t, dir, "tests/test_ai.py", "def test_answer():\r\n    assert answer('hi')\n")
	write(t, dir, "chatbot/cache.py", "a = 'x\u202ey'\nname = '漢字' + \"é\"\n\tindented = 1\n")
	h := start(t, 1200, 900, "dark", dir)
	fi := h.fileIndex("tests/test_ai.py")
	if !h.mixedEndings(h.files()[fi].File) {
		t.Fatal("a line-ending change must be labelled")
	}
	h.jumpToFile(fi, false)
	h.shot("25-crlf")
	h.jumpToFile(h.fileIndex("chatbot/cache.py"), false)
	h.shot("26-unicode")
}

func TestOddRepositories(t *testing.T) {
	empty := filepath.Join(t.TempDir(), "empty")
	os.MkdirAll(empty, 0o755)
	git(t, empty, "init", "-q", "-b", "main")
	write(t, empty, "a.txt", "one\n")
	h := start(t, 1000, 600, "dark", empty)
	if h.msg != nil || len(h.files()) != 1 {
		t.Fatalf("a repository without commits must show its files, got %+v", h.msg)
	}

	dir := demoRepo(t)
	git(t, dir, "stash", "-qu")
	git(t, dir, "switch", "-q", "--orphan", "island")
	write(t, dir, "x.txt", "x\n")
	git(t, dir, "add", "x.txt")
	git(t, dir, "commit", "-qm", "alone")
	o := start(t, 1000, 600, "dark", dir)
	if o.msg == nil || !strings.Contains(o.msg.title, "No shared history") {
		t.Fatalf("message: %+v", o.msg)
	}
	o.shot("27-orphan")
	o.key('3')
	if o.msg == nil || o.msg.title != "Nothing uncommitted" {
		t.Fatalf("message: %+v", o.msg)
	}
}

func TestPartialCloneIsExplained(t *testing.T) {
	src := demoRepo(t)
	git(t, src, "stash", "-qu")
	git(t, src, "config", "uploadpack.allowFilter", "true")
	dst := filepath.Join(t.TempDir(), "partial")
	git(t, src, "clone", "-q", "--filter=blob:none", "file://"+src, dst)
	h := start(t, 1200, 700, "dark", dst)
	h.st.SetBaseOverride(h.repoPath, h.snap.branch.Name, "origin/main") // its files were never fetched
	h.reload(false)
	h.settle()
	h.shot("28-partial")
	explained := h.msg != nil && strings.Contains(h.msg.body, "partial clone")
	for _, b := range h.banners {
		explained = explained || strings.Contains(b.text, "partial clone")
	}
	if !explained {
		t.Fatalf("message %+v, banners %+v, incomplete %v", h.msg, h.banners, h.snap != nil && h.snap.incomplete)
	}
}
