package ui

import (
	"strings"
	"testing"
)

func (h *harness) sideTexts() string {
	var out []string
	for _, it := range h.buildSide() {
		switch it.kind {
		case sideFile:
			out = append(out, "file:"+h.files()[it.idx].File.Path)
		case sideIgnored, sideIgnoredName, sideNote:
			out = append(out, it.text)
		}
	}
	return strings.Join(out, "|")
}

func TestIgnoredSection(t *testing.T) {
	const secret = "TOP=hunter2hunter2"
	dir := demoRepo(t)
	write(t, dir, ".gitignore", ".env\n.venv/\n*.pyc\nforced.txt\n")
	write(t, dir, "forced.txt", "one\n")
	git(t, dir, "add", ".gitignore")
	git(t, dir, "add", "-f", "forced.txt")
	write(t, dir, ".env", secret+"\n")
	write(t, dir, ".venv/lib/a.py", "x = 1\n")
	write(t, dir, ".venv/lib/b.pyc", "x\n")
	h := start(t, 1200, 900, "dark", dir)
	h.settle()

	n := len(h.files())
	if s := h.sideTexts(); !strings.HasSuffix(s, "|3 ignored") || strings.Contains(s, "forced") {
		t.Fatalf("collapsed: %s", s)
	}
	h.showIgnored = true
	h.refreshSide()
	if s := h.sideTexts(); !strings.HasSuffix(s, "|3 ignored|file:forced.txt|.env|.venv/") {
		t.Fatalf("open: %s", s)
	}
	h.sideList.sc.jump(1e6)
	h.shot("32-ignored")

	// A tracked file is still part of the review, folded and last.
	fi := h.fileIndex("forced.txt")
	if fi != n-1 || !h.isCollapsed(h.files()[fi]) {
		t.Fatalf("forced.txt at %d of %d", fi, n)
	}
	h.jumpToFile(fi, true)
	h.toggleCollapsed(fi)
	if h.screenY("one") < 0 {
		t.Fatal("a tracked file must open")
	}
	for _, fr := range h.files() {
		if strings.Contains(fr.File.Path, ".env") || strings.Contains(fr.File.RawPatch, secret) {
			t.Fatal("an ignored file is in the diff")
		}
	}
	for _, g := range []*gfx{&h.view.g, &h.sideList.g} {
		for _, o := range g.texts {
			if strings.Contains(o.Text, "hunter2") {
				t.Fatal("the contents of an ignored file are on screen")
			}
		}
	}

	h.setFilter("venv")
	if s := h.sideTexts(); s != "1 ignored|.venv/" {
		t.Fatalf("filter: %s", s)
	}
	h.setFilter("")

	// Editing the rules moves files.
	old := h.snap.finger
	write(t, dir, ".gitignore", ".env\n.venv/\n*.pyc\nforced.txt\ncache.py\n")
	h.refresh()
	if h.snap.finger == old || !strings.Contains(h.sideTexts(), "ignored|file:forced.txt|.env|.venv/|chatbot/cache.py") {
		t.Fatalf("after an edit: %s", h.sideTexts())
	}
	old = h.snap.finger
	write(t, dir, ".git/info/exclude", "nothing\n")
	h.refresh()
	if h.snap.finger == old {
		t.Fatal("a change of .git/info/exclude must be noticed")
	}

	for _, b := range h.snap.rs.Branches {
		if b.Name == "main" {
			h.selectBranch(b)
		}
	}
	h.settle()
	if strings.Contains(h.sideTexts(), "ignored") {
		t.Fatal("a branch that is not checked out has no ignored files")
	}
}
