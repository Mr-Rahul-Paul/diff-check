package ui

import (
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"diffdeck/internal/diff"
	"diffdeck/internal/store"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/software"
	"fyne.io/fyne/v2/test"
)

// harness drives the real window contents through Fyne's test driver. Work that the app sends
// to the UI goroutine is queued and run by the test itself.
type harness struct {
	*App
	t     *testing.T
	queue chan func()
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func write(t *testing.T, dir, name, text string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func numbered(prefix string, n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "%s_%d = compute(%d)\n", prefix, i, i)
	}
	return b.String()
}

// demoRepo has a branch with a commit, staged, unstaged and untracked work.
func demoRepo(t *testing.T) string {
	dir := filepath.Join(t.TempDir(), "demo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "init", "-q", "-b", "main")
	write(t, dir, "chatbot/ai.py", "\"\"\"Answers questions.\n\nThe docstring spans lines.\n\"\"\"\nfrom typing import Optional\n\n\ndef normalize(query: str) -> str:\n    return query.strip().lower()\n\n"+numbered("value", 60)+"\n\ndef answer(q: str, ctx: Optional[dict] = None) -> str:\n    prompt = normalize(q)\n    return call_model(prompt)\n")
	write(t, dir, "chatbot/old_name.py", numbered("keep", 30))
	write(t, dir, "chatbot/dead.py", "x = 1\ny = 2\n")
	write(t, dir, "tests/test_ai.py", "def test_answer():\n    assert answer('hi')\n")
	write(t, dir, "package-lock.json", "{\n  \"lockfileVersion\": 2\n}\n")
	write(t, dir, "README.md", "# Demo\n\nOld text.\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-qm", "Initial import")
	git(t, dir, "switch", "-qc", "feature/chatbot")
	src, _ := os.ReadFile(filepath.Join(dir, "chatbot/ai.py"))
	s := strings.Replace(string(src), "return query.strip().lower()", "return \" \".join(query.strip().lower().split())", 1)
	write(t, dir, "chatbot/ai.py", s)
	git(t, dir, "commit", "-qam", "Collapse whitespace in queries")
	s = strings.Replace(s, "    return call_model(prompt)", "    result = call_model(prompt)  # noqa: E501\n    if not result:\n        return \"fallback\"\n    return result", 1)
	write(t, dir, "chatbot/ai.py", s)
	git(t, dir, "mv", "chatbot/old_name.py", "chatbot/new_name.py")
	write(t, dir, "chatbot/new_name.py", numbered("keep", 30)+"extra = True\n")
	git(t, dir, "rm", "-q", "chatbot/dead.py")
	write(t, dir, "chatbot/cache.py", "class ResponseCache:\n    \"\"\"Tiny in-memory cache.\"\"\"\n\n    def __init__(self, max_items: int = 128) -> None:\n        self.max_items = max_items\n        self._data: dict[str, str] = {}\n")
	write(t, dir, "tests/test_ai.py", "import pytest\n\n\n@pytest.mark.skip\ndef test_answer():\n    assert answer('hi')\n")
	write(t, dir, "package-lock.json", "{\n  \"lockfileVersion\": 3\n}\n")
	write(t, dir, "README.md", "# Demo\n\nNew text.\n")
	return dir
}

func start(t *testing.T, w, h float32, theme string, folders ...string) *harness {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	hn := &harness{t: t, queue: make(chan func(), 1000)}

	fy := test.NewTempApp(t)
	a := newApp(fy, "test")
	hn.App = a
	a.onUI = func(f func()) { hn.queue <- f }
	a.onUIWait = func(f func()) {
		done := make(chan struct{})
		hn.queue <- func() { f(); close(done) }
		<-done
	}
	a.cfg, a.st = store.DefaultConfig(), store.DefaultState()
	a.cfg.PREnabled = false
	a.cfg.Theme = theme
	a.pal = paletteForName(theme)
	fy.Settings().SetTheme(newAppTheme(a.pal))
	a.win = test.NewTempWindow(t, nil)
	a.win.SetPadded(false)
	if c, ok := a.win.Canvas().(software.WindowlessCanvas); ok {
		c.SetScale(1.6)
	}
	a.build()
	a.win.Resize(fyne.NewSize(w, h))
	a.keys()
	if len(folders) > 0 {
		a.addFolders(folders)
		hn.settle()
	} else {
		a.openLast()
	}
	return hn
}

// settle runs queued UI work until no load is in progress.
func (h *harness) settle() {
	h.t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		select {
		case f := <-h.queue:
			f()
		case <-time.After(5 * time.Millisecond):
			// Both are set on the UI goroutine before any work starts, so this is not a guess.
			if !h.pending && len(h.fetching) == 0 {
				return
			}
		case <-deadline:
			h.t.Fatal("the app did not settle")
		}
	}
}

// shot saves what is on screen when DIFFDECK_SHOTS names a folder.
func (h *harness) shot(name string) {
	dir := os.Getenv("DIFFDECK_SHOTS")
	if dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		h.t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, h.win.Canvas().Capture()); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) key(r rune) { h.typedRune(r); h.settle() }

func (h *harness) fileIndex(path string) int {
	h.t.Helper()
	for i, f := range h.files() {
		if f.File.Path == path {
			return i
		}
	}
	h.t.Fatalf("%s is not in the diff", path)
	return -1
}

// TestScreens writes screenshots for looking at: DIFFDECK_SHOTS=/some/folder go test ./internal/ui
func TestScreens(t *testing.T) {
	if os.Getenv("DIFFDECK_SHOTS") == "" {
		t.Skip("DIFFDECK_SHOTS is not set")
	}
	repo := demoRepo(t)
	h := start(t, 1600, 874, "dark", repo)
	h.shot("01-dark-full")
	h.openBranches()
	h.shot("02-branches")
	h.closePopup()
	h.openBases()
	h.shot("03-bases")
	h.closePopup()
	h.openSettings()
	h.shot("04-settings")
	h.closePopup()
	h.openShortcuts()
	h.shot("05-shortcuts")
	h.closePopup()
	h.view.sc.jump(300)
	h.shot("06-scrolled")
	h.win.Resize(fyne.NewSize(800, 874))
	h.settle()
	h.shot("07-half")
	h.toggleSidebar()
	h.shot("08-half-drawer")
	h.toggleSidebar()
	h.win.Resize(fyne.NewSize(700, 500))
	h.shot("09-small")
	h.setScope(diff.ScopeCommitted)
	h.settle()
	h.shot("10-committed")

	l := start(t, 1200, 874, "light", repo)
	l.shot("11-light")

	e := start(t, 1200, 800, "dark")
	e.shot("12-empty")
	e.openAddFolder()
	(<-e.queue)() // the list of repositories arrives
	e.shot("13-add")
}
