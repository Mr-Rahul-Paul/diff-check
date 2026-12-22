package ui

import (
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"fyne.io/fyne/v2"
)

func writeImage(t *testing.T, dir, name string, w, h int, c color.Color) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			if (x/20+y/20)%2 == 0 {
				img.Set(x, y, c)
			}
		}
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if filepath.Ext(name) == ".jpg" {
		err = jpeg.Encode(f, img, nil)
	} else {
		err = png.Encode(f, img)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestImageDiffs(t *testing.T) {
	dir := demoRepo(t)
	writeImage(t, dir, "changed.png", 600, 300, color.Black)
	writeImage(t, dir, "gone.jpg", 200, 200, color.Black)
	git(t, dir, "add", "changed.png", "gone.jpg")
	git(t, dir, "commit", "-qm", "images")
	writeImage(t, dir, "changed.png", 400, 400, color.RGBA{200, 40, 40, 255})
	os.Remove(filepath.Join(dir, "gone.jpg"))
	writeImage(t, dir, "new.png", 3400, 900, color.Black)
	write(t, dir, "broken.png", "\x00not an image")

	h := start(t, 1200, 900, "dark", dir)
	h.key('3')
	check := func(name string, before, after bool) *picture {
		t.Helper()
		h.jumpToFile(h.fileIndex(name), false)
		h.view.redraw()
		h.settle()
		h.view.redraw()
		p := h.pictures[name]
		if p == nil || (p.before != nil) != before || (p.after != nil) != after {
			t.Fatalf("%s: %+v", name, p)
		}
		return p
	}
	p := check("changed.png", true, true)
	if b := p.before.img.Bounds(); b.Dx() != 600 || p.after.img.Bounds().Dy() != 400 {
		t.Fatalf("sizes %v %v", b, p.after.img.Bounds())
	}
	h.shot("33-image-changed")
	check("gone.jpg", true, false)
	if w := check("new.png", false, true).after.img.Bounds().Dx(); w > maxSide {
		t.Fatalf("not shrunk: %d", w)
	}
	if s := check("broken.png", false, true).after; s.img != nil {
		t.Fatal("a broken file must not show a picture")
	}
	h.jumpToFile(h.fileIndex("changed.png"), false)
	h.view.redraw()
	for _, o := range h.view.g.regions {
		if o.tap != nil && o.w > 100 && o.h > 100 && o.h < pictureH {
			o.tap()
			break
		}
	}
	if h.popup == nil || h.popup.id != "preview" || h.popup.pane.g.np != 1 {
		t.Fatal("clicking an image must open the preview")
	}
	h.shot("35-image-preview")
	h.typedKey(&fyne.KeyEvent{Name: fyne.KeyEscape})
	if h.popup != nil {
		t.Fatal("Escape must close the preview")
	}
	h.jumpToFile(h.fileIndex("changed.png"), false)
	h.view.sc.jump(h.view.sc.off + 200) // half scrolled out, under the header
	h.shot("34-image-scrolled")
	h.win.Resize(h.win.Canvas().Size())
	for _, r := range "jjkkxxvv" {
		h.key(r)
	}
}
