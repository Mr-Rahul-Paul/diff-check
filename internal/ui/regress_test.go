package ui

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"diffdeck/internal/pr"
	"diffdeck/internal/repo"
	"diffdeck/internal/review"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/desktop"
)

// animDriver lets a test run an animation step by step; Fyne's test driver finishes them at once.
type animDriver struct {
	fyne.Driver
	cur *fyne.Animation
}

func (d *animDriver) StartAnimation(a *fyne.Animation) { d.cur = a }
func (d *animDriver) StopAnimation(a *fyne.Animation) {
	if d.cur == a {
		d.cur = nil
	}
}

type animApp struct {
	fyne.App
	d *animDriver
}

func (a *animApp) Driver() fyne.Driver { return a.d }

func (d *animDriver) tick(p float32) bool {
	if d.cur == nil {
		return false
	}
	d.cur.Tick(d.cur.Curve(p))
	return true
}

func manualAnimations(t *testing.T, h *harness) *animDriver {
	d := &animDriver{Driver: h.fy.Driver()}
	fyne.SetCurrentApp(&animApp{h.fy, d})
	t.Cleanup(func() { fyne.SetCurrentApp(h.fy) })
	return d
}

func manyFiles(t *testing.T) string {
	dir := filepath.Join(t.TempDir(), "many")
	os.MkdirAll(dir, 0o755)
	git(t, dir, "init", "-q", "-b", "main")
	for i := range 30 {
		write(t, dir, fmt.Sprintf("src/f%02d.py", i), numbered("v", 60))
	}
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-qm", "x")
	for i := range 30 {
		write(t, dir, fmt.Sprintf("src/f%02d.py", i), strings.Replace(numbered("v", 60), "v_30 = compute(30)", "v_30 = compute(7)", 1))
	}
	return dir
}

func (h *harness) refresh() {
	h.reload(true)
	h.settle()
}

func (h *harness) viewedMarks() string {
	s := ""
	for _, fr := range h.files() {
		if h.isViewed(fr) {
			s += "x"
		} else {
			s += "."
		}
	}
	return s
}

func TestFewerFilesThanBefore(t *testing.T) {
	t.Run("scope", func(t *testing.T) {
		h := start(t, 1200, 500, "dark", demoRepo(t))
		h.key('G')
		h.key('2')
		if len(h.files()) != 1 {
			t.Fatalf("%d files", len(h.files()))
		}
	})
	t.Run("live", func(t *testing.T) {
		dir := demoRepo(t)
		h := start(t, 1200, 500, "dark", dir)
		h.key('G')
		git(t, dir, "stash", "-qu")
		h.refresh()
		h.view.redraw()
	})
	t.Run("loading bar", func(t *testing.T) {
		h := start(t, 1200, 700, "dark", demoRepo(t))
		h.setScope("committed")
		h.view.setLoading(true) // what the timer in reload does when git is slow
		h.settle()
		if h.loading {
			t.Fatal("the loading bar must go away")
		}
	})
	t.Run("removed folder", func(t *testing.T) {
		a, b := demoRepo(t), demoRepo(t)
		h := start(t, 1200, 700, "dark", a, b)
		h.selectRepo(a)
		h.settle()
		h.removeFolder(a)
		h.view.setLoading(true)
		h.view.redraw()
		h.settle()
		if h.snap == nil || h.snap.repo != b {
			t.Fatal("the next folder must open")
		}
	})
}

func TestFollowsTheCheckout(t *testing.T) {
	dir := demoRepo(t)
	h := start(t, 1200, 700, "dark", dir)
	n := len(h.files())
	git(t, dir, "switch", "-qc", "feature/new-name")
	h.refresh()
	if h.snap.branch.Name != "feature/new-name" || len(h.files()) != n {
		t.Fatalf("branch %q, %d of %d files", h.snap.branch.Name, len(h.files()), n)
	}

	// A branch that is only looked at stays put.
	var main repo.BranchInfo
	for _, b := range h.snap.rs.Branches {
		if b.Name == "main" {
			main = b
		}
	}
	h.selectBranch(main)
	h.settle()
	git(t, dir, "switch", "-qc", "feature/third")
	h.refresh()
	if h.snap.branch.Name != "main" {
		t.Fatalf("a chosen branch must stay, got %q", h.snap.branch.Name)
	}
}

func TestRebaseIsShown(t *testing.T) {
	dir := demoRepo(t)
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "all")
	git(t, dir, "switch", "-q", "main")
	write(t, dir, "README.md", "# Demo\n\nMain text.\n")
	git(t, dir, "commit", "-qam", "conflict")
	git(t, dir, "switch", "-q", "feature/chatbot")
	h := start(t, 1200, 700, "dark", dir)
	c := exec.Command("git", "rebase", "main") // stops with a conflict
	c.Dir = dir
	c.Env = append(os.Environ(), "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_EDITOR=true")
	if out, err := c.CombinedOutput(); err == nil {
		t.Fatalf("the rebase must stop: %s", out)
	}
	h.refresh()
	if len(h.banners) == 0 || !strings.Contains(h.banners[0].text, "Rebase") {
		t.Fatalf("branch %q banners %+v", h.snap.branch.Name, h.banners)
	}
}

func TestDetachedWorktrees(t *testing.T) {
	dir := demoRepo(t)
	one, two := filepath.Join(t.TempDir(), "agent1"), filepath.Join(t.TempDir(), "agent2")
	git(t, dir, "worktree", "add", "-q", "--detach", one, "main")
	git(t, dir, "worktree", "add", "-q", "--detach", two, "main")
	write(t, one, "one.txt", numbered("n", 100))
	write(t, one, "two.txt", numbered("n", 100))
	write(t, two, "other.txt", "x\n")
	h := start(t, 1200, 400, "dark", dir)
	for _, b := range h.snap.rs.Branches {
		if strings.HasSuffix(b.WorktreePath, "agent1") {
			h.selectBranch(b)
		}
	}
	h.settle()
	h.toggleViewed(1)
	h.view.sc.jump(300)
	git(t, one, "add", "-A")
	git(t, one, "commit", "-qm", "one")
	h.refresh()
	if !strings.HasSuffix(h.snap.branch.WorktreePath, "agent1") {
		t.Fatalf("jumped to %s", h.snap.branch.WorktreePath)
	}
	if h.viewedMarks() != ".x" || h.view.sc.off != 300 {
		t.Fatalf("a commit must keep ticks and position: %s, %v", h.viewedMarks(), h.view.sc.off)
	}
}

func TestErrorKeepsReadingPosition(t *testing.T) {
	dir := demoRepo(t)
	h := start(t, 1200, 400, "dark", dir)
	h.view.sc.jump(400)
	line := h.topLine()
	head, _ := os.ReadFile(filepath.Join(dir, ".git/HEAD"))
	write(t, dir, ".git/HEAD", "garbage\n")
	h.refresh()
	if h.msg == nil {
		t.Fatal("no error shown")
	}
	write(t, dir, ".git/HEAD", string(head))
	h.refresh()
	if h.msg != nil || h.topLine() != line {
		t.Fatalf("msg %v, line %q, want %q", h.msg, h.topLine(), line)
	}
}

func TestErrorOfAnotherFolder(t *testing.T) {
	a, b := demoRepo(t), demoRepo(t)
	h := start(t, 1200, 700, "dark", a, b)
	h.selectRepo(a)
	h.settle()
	write(t, b, ".git/HEAD", "garbage\n")
	h.selectRepo(b)
	h.settle()
	if h.msg == nil || h.snap != nil {
		t.Fatal("the header of the previous folder must not stay above the error")
	}
	h.relayout()
	h.openBranches()
	for _, r := range "vxnpcgG123jk" {
		h.typedRune(r)
	}
}

func TestLargeDiffSurvivesRefresh(t *testing.T) {
	dir := demoRepo(t)
	write(t, dir, "big.py", numbered("n", 1600))
	h := start(t, 1200, 700, "dark", dir)
	fi := h.fileIndex("big.py")
	h.loadLarge(fi)
	(<-h.queue)()
	h.settle()
	h.view.sc.jump(h.rows.ys[h.rows.headers[fi]] + 20000)
	line := h.topLine()
	write(t, dir, "a_first.txt", "hello\n")
	h.refresh()
	if !h.files()[h.fileIndex("big.py")].File.PatchLoaded || h.topLine() != line {
		t.Fatalf("top line %q, want %q", h.topLine(), line)
	}
}

func TestGlideSurvivesRebuild(t *testing.T) {
	for _, at := range []float32{0.05, 0.3, 0.7} {
		h := start(t, 1200, 800, "dark", manyFiles(t))
		d := manualAnimations(t, h)
		const want = 20
		h.jumpToFile(want, true)
		d.tick(at)
		h.settle() // the text of files on the way arrives and adds rows
		for _, p := range []float32{0.75, 0.9, 1} {
			d.tick(p)
			h.settle()
		}
		top := h.rows.rows[h.rows.at(h.view.sc.off)].file
		if head := h.rows.ys[h.rows.headers[want]]; top != want || h.view.sc.off != head {
			t.Fatalf("from %v: ended on file %d at %v, want %d at %v", at, top, h.view.sc.off, want, head)
		}
	}
}

func TestViewedKey(t *testing.T) {
	h := start(t, 1200, 700, "dark", demoRepo(t))
	for i := 1; i <= len(h.files()); i++ {
		h.key('v')
		if want := strings.Repeat("x", i) + strings.Repeat(".", len(h.files())-i); h.viewedMarks() != want {
			t.Fatalf("after %d presses: %s, want %s", i, h.viewedMarks(), want)
		}
	}
	h.shot("29-all-viewed")

	h = start(t, 1200, 700, "dark", demoRepo(t))
	h.setFilter("zzz")
	h.key('v')
	h.key('x')
	if strings.Contains(h.viewedMarks(), "x") {
		t.Fatal("a hidden file was ticked")
	}

	h = start(t, 1200, 800, "dark", manyFiles(t))
	d := manualAnimations(t, h)
	for _, r := range "vjv" { // faster than the animation
		h.typedRune(r)
		d.tick(0.3)
	}
	if m := h.viewedMarks(); !strings.HasPrefix(m, "x.x.") {
		t.Fatalf("v j v ticked %s", m)
	}
	// Scrolling by hand gives the keys back to the file being read.
	h.view.sc.wheel(-37)
	if h.sel != -1 {
		t.Fatal("scrolling must clear the selection")
	}
}

func TestAnchorFindsTheText(t *testing.T) {
	for _, c := range []struct {
		name     string
		ins, off int
	}{{"blank line on top", 3, -1}, {"many lines inserted", 250, 0}} {
		dir := demoRepo(t)
		var b strings.Builder
		for i := range 60 {
			fmt.Fprintf(&b, "def f%d():\n    a = %d\n    b = a + %d\n    return b\n\n", i, i, i)
		}
		write(t, dir, "chatbot/cache.py", b.String())
		h := start(t, 1200, 500, "dark", dir)
		const line = "def f30():"
		h.view.sc.jump(h.screenY(line) + h.view.sc.off + float64(c.off)*float64(h.lineH) - float64(headerH))
		before := h.screenY(line)
		write(t, dir, "chatbot/cache.py", strings.Repeat("import os\n", c.ins)+b.String())
		h.refresh()
		if after := h.screenY(line); after != before {
			t.Errorf("%s: moved from %v to %v", c.name, before, after)
		}
	}
}

// git switch finishes while the repository is still being inspected.
func TestSwitchDuringLoadIsNoticed(t *testing.T) {
	dir := demoRepo(t)
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "all")
	git(t, dir, "branch", "other", "main")
	h := start(t, 1200, 700, "dark", dir)
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip(err)
	}
	bin := t.TempDir()
	flag := filepath.Join(bin, "done")
	script := "#!/bin/sh\n" + real + " \"$@\"\nrc=$?\ncase \"$*\" in *'worktree list'*) if [ ! -e " + flag + " ]; then touch " + flag + "; " +
		real + " -C " + dir + " switch -q other; fi;; esac\nexit $rc\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	old := os.Getenv("PATH")
	t.Setenv("PATH", bin+":"+old)
	h.refresh()
	t.Setenv("PATH", old)
	now, err := review.Fingerprint(t.Context(), h.snap.rs.Root, h.snap.branch.WorktreePath)
	if err != nil {
		t.Fatal(err)
	}
	if h.snap.branch.Name != "other" && now == h.snap.finger {
		t.Fatal("the watcher would never notice the switch")
	}
}

func TestTopStaysTop(t *testing.T) {
	dir := demoRepo(t)
	h := start(t, 1200, 500, "dark", dir)
	src, _ := os.ReadFile(filepath.Join(dir, "chatbot/ai.py"))
	write(t, dir, "chatbot/ai.py", "import sys\n"+string(src))
	h.refresh()
	if h.view.sc.off != 0 {
		t.Fatalf("scrolled to %v", h.view.sc.off)
	}
}

func TestMarkedChangeFollowsItsText(t *testing.T) {
	dir := demoRepo(t)
	h := start(t, 1200, 1400, "dark", dir)
	fi := h.fileIndex("chatbot/ai.py")
	last := len(h.files()[fi].File.Hunks) - 1
	h.view.setFocus(fi, last)
	want := h.markFocus().line.Text
	src, _ := os.ReadFile(filepath.Join(dir, "chatbot/ai.py"))
	write(t, dir, "chatbot/ai.py", strings.Replace(string(src), "value_30 = compute(30)", "value_30 = compute(31)", 1))
	h.refresh()
	if m := h.markFocus(); !m.ok || m.line.Text != want || h.view.focus.hunk != last+1 {
		t.Fatalf("mark %+v in hunk %d, want %q", m, h.view.focus.hunk, want)
	}
}

func TestLatePullRequestAnswer(t *testing.T) {
	dir := demoRepo(t)
	h := start(t, 1200, 700, "dark", dir)
	h.prInfo = &pr.PRInfo{Number: 7, URL: "https://github.com/x/y/pull/7", State: "OPEN"}
	h.openPRMenu(fyne.NewPos(400, 40))
	h.prInfo = nil // a refresh found nothing
	items := h.popup.pane.g.regions
	items[len(items)-1].tap()
	if got := h.fy.Clipboard().Content(); got != "https://github.com/x/y/pull/7" {
		t.Fatalf("copied %q", got)
	}
	h.selectBranch(repo.BranchInfo{FullRef: "refs/heads/main"})
	h.prInfo = &pr.PRInfo{Number: 7} // the answer for the previous branch comes late
	h.settle()
	if h.prInfo != nil {
		t.Fatal("the pull request of another branch is shown")
	}
}

func TestPopupKeepsKeyboard(t *testing.T) {
	h := start(t, 1200, 700, "dark", demoRepo(t))
	c := h.win.Canvas()
	h.openSettings()
	c.FocusNext()
	if c.Focused() != nil {
		t.Fatalf("Tab moved the focus behind the dialog: %T", c.Focused())
	}
	h.closePopup()

	base := t.TempDir()
	os.MkdirAll(filepath.Join(base, "projects", "inner"), 0o755)
	h.openAddFolder()
	h.popup.entry.SetText(base + "/pro")
	h.popup.entry.TypedKey(&fyne.KeyEvent{Name: fyne.KeyEnter}) // before the answer: nothing to pick yet
	if h.popup == nil || len(h.cfg.Folders) != 1 {
		t.Fatal("Enter picked an entry of an older list")
	}
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end) && h.popup.entry.Text == base+"/pro"; {
		select {
		case f := <-h.queue:
			f()
		case <-time.After(10 * time.Millisecond):
		}
	}
	if want := base + "/projects/"; h.popup.entry.Text != want {
		t.Fatalf("Enter must open the folder once it is known: %q", h.popup.entry.Text)
	}
	h.closePopup()
	h.settle()

	c.Focus(h.filterBox)
	was := h.sidebarHidden
	h.filterBox.TypedShortcut(&desktop.CustomShortcut{KeyName: fyne.KeyB, Modifier: fyne.KeyModifierControl})
	if h.sidebarHidden == was {
		t.Fatal("Ctrl+B must work while a field has the focus")
	}
}

func TestPickerStaysInItsCard(t *testing.T) {
	dir := demoRepo(t)
	for i := range 23 {
		git(t, dir, "branch", fmt.Sprintf("b%02d", i))
	}
	h := start(t, 1200, 700, "dark", dir)
	h.openBranches()
	for _, off := range []float64{0, 20, 77, 1e6} {
		h.popup.pane.sc.jump(off)
		c := h.popup.card
		for _, o := range h.popup.pane.g.texts {
			if o.Visible() && o.Text != "" && o.Position().Y+o.Size().Height > c.y+c.h+1 {
				t.Fatalf("offset %v: %q is drawn below the card", off, o.Text)
			}
		}
	}
	h.shot("30-many-branches")
}

func TestRevealedLongLine(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "long")
	os.MkdirAll(dir, 0o755)
	git(t, dir, "init", "-q", "-b", "main")
	text := "x = '" + strings.Repeat("y", 400) + "'\n" + numbered("v", 40)
	write(t, dir, "a.py", text)
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-qm", "x")
	write(t, dir, "a.py", text+"z = 1\n")
	h := start(t, 1000, 700, "dark", dir)
	h.reveal(0, 0, 100)
	if h.view.maxX() <= 0 {
		t.Fatal("the revealed line cannot be scrolled into view")
	}
}
