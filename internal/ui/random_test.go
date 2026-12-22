package ui

import (
	"fmt"
	"math/rand/v2"
	"os"
	"strconv"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/desktop"
)

// TestRandomInput presses keys, clicks, scrolls, resizes and edits files in random order. It
// only looks for crashes. DIFFDECK_RANDOM=<seconds> makes it run longer.
func TestRandomInput(t *testing.T) {
	budget := 3 * time.Second
	if s, err := strconv.Atoi(os.Getenv("DIFFDECK_RANDOM")); err == nil {
		budget = time.Duration(s) * time.Second
	}
	// Opening links and running for real must not happen from a test.
	t.Setenv("BROWSER", "true")
	end := time.Now().Add(budget)
	for seed := uint64(1); time.Now().Before(end); seed++ {
		dir, other := demoRepo(t), demoRepo(t)
		h := start(t, 1200, 700, "dark", dir, other)
		r := rand.New(rand.NewPCG(seed, 1))
		var trail []string
		func() {
			defer func() {
				if p := recover(); p != nil {
					t.Fatalf("seed %d: %v\nlast steps: %v", seed, p, trail[max(0, len(trail)-12):])
				}
			}()
			for step := 0; step < 150 && time.Now().Before(end); step++ {
				what := ""
				switch k := r.IntN(20); {
				case k < 7:
					c := []rune("jjjkknnpvvxcb1123gGr/?")
					x := c[r.IntN(len(c))]
					what = "key " + string(x)
					h.typedRune(x)
				case k < 9:
					names := []fyne.KeyName{fyne.KeyEscape, fyne.KeyEscape, fyne.KeyDown, fyne.KeyPageDown, fyne.KeyEnd, fyne.KeyHome, fyne.KeyUp, fyne.KeyReturn}
					n := names[r.IntN(len(names))]
					what = "key " + string(n)
					if f := h.win.Canvas().Focused(); f != nil {
						f.TypedKey(&fyne.KeyEvent{Name: n})
					} else {
						h.typedKey(&fyne.KeyEvent{Name: n})
					}
				case k < 13:
					panes := []*pane{h.top, h.toolbar, h.sideHd, &h.sideList.pane, &h.view.pane, &h.view.pane}
					if h.popup != nil {
						panes = []*pane{&h.popup.pane.pane}
					}
					p := panes[r.IntN(len(panes))]
					at := fyne.NewPos(r.Float32()*p.Size().Width, r.Float32()*p.Size().Height)
					what = fmt.Sprintf("click %v", at)
					p.MouseMoved(&desktop.MouseEvent{PointEvent: fyne.PointEvent{Position: at}})
					if r.IntN(5) == 0 {
						p.TappedSecondary(&fyne.PointEvent{Position: at, AbsolutePosition: at})
					} else {
						p.Tapped(&fyne.PointEvent{Position: at, AbsolutePosition: at})
					}
				case k < 15:
					dy := float32(r.IntN(600) - 300)
					what = fmt.Sprintf("scroll %v", dy)
					h.view.Scrolled(&fyne.ScrollEvent{Scrolled: fyne.NewDelta(0, dy)})
				case k == 15:
					what = "edit"
					write(t, dir, fmt.Sprintf("chatbot/r%d.py", r.IntN(4)), numbered("r", r.IntN(300)))
				case k == 16:
					what = "git"
					switch r.IntN(3) {
					case 0:
						git(t, dir, "add", "-A")
					case 1:
						git(t, dir, "commit", "-q", "--allow-empty", "-am", "c")
					case 2:
						git(t, dir, "clean", "-fdq")
					}
				case k == 17:
					what = "resize"
					h.win.Resize(fyne.NewSize(float32(420+r.IntN(1600)), float32(320+r.IntN(900))))
				case k == 18:
					what = "loading"
					h.view.setLoading(true)
				default:
					what = "refresh"
					h.reload(r.IntN(2) == 0)
				}
				trail = append(trail, what)
				if r.IntN(3) > 0 {
					h.settle()
				}
				h.view.redraw()
			}
		}()
	}
}
