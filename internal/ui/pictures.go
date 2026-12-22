package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"path"
	"strings"
	"time"

	"diffdeck/internal/diff"
	"diffdeck/internal/review"
)

const (
	pictureH    float32 = 360      // row height of an image diff
	maxPicBytes         = 32 << 20 // per side
	maxPixels           = 50e6     // larger images are not decoded
	maxSide             = 1600     // decoded images are shrunk to this
	maxPictures         = 24       // decoded files kept in memory
)

// isPicture reports whether a binary file is shown as an image.
func isPicture(f *diff.FileEntry) bool {
	if !f.Binary || f.Submodule || f.Symlink {
		return false
	}
	switch strings.ToLower(path.Ext(f.Path)) {
	case ".png", ".jpg", ".jpeg", ".gif":
		return true
	}
	return false
}

type side struct {
	img  image.Image // nil when the image cannot be shown
	note string      // size and dimensions, or why not
}

type picture struct {
	hash          string
	before, after *side // nil when that version does not exist
}

func decodeSide(data []byte) *side {
	if data == nil {
		return nil
	}
	size := formatBytes(int64(len(data)))
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return &side{note: "Not a readable image, " + size}
	}
	note := fmt.Sprintf("%d × %d, %s", cfg.Width, cfg.Height, size)
	if float64(cfg.Width)*float64(cfg.Height) > maxPixels {
		return &side{note: "Too large to show, " + note}
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return &side{note: "Damaged image, " + size}
	}
	return &side{img: shrink(img, maxSide), note: note}
}

// shrink averages blocks of pixels until neither side is longer than limit.
func shrink(src image.Image, limit int) image.Image {
	b := src.Bounds()
	rgba := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(rgba, rgba.Bounds(), src, b.Min, draw.Src)
	n := (max(b.Dx(), b.Dy()) + limit - 1) / limit
	if n <= 1 {
		return rgba
	}
	out := image.NewRGBA(image.Rect(0, 0, max(b.Dx()/n, 1), max(b.Dy()/n, 1)))
	for y := range out.Rect.Dy() {
		for x := range out.Rect.Dx() {
			var sum [4]int
			count := 0
			for sy := y * n; sy < min((y+1)*n, b.Dy()); sy++ {
				for sx := x * n; sx < min((x+1)*n, b.Dx()); sx++ {
					p := rgba.Pix[rgba.PixOffset(sx, sy):]
					for i := range sum {
						sum[i] += int(p[i])
					}
					count++
				}
			}
			p := out.Pix[out.PixOffset(x, y):]
			for i := range sum {
				p[i] = uint8(sum[i] / count)
			}
		}
	}
	return out
}

// wantPicture reads and decodes the two versions of an image in the background.
func (a *App) wantPicture(fr *review.FileReview) {
	if a.snap == nil || a.snap.res == nil {
		return
	}
	path, hash := fr.File.Path, fr.ContentHash
	if p := a.pictures[path]; p != nil && p.hash == hash {
		return
	}
	key := "image:" + path + hash
	if a.fetching[key] {
		return
	}
	a.fetching[key] = true
	res, repoPath, f := a.snap.res, a.snap.repo, *fr.File
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		p := &picture{hash: hash}
		before, after, err := diff.LoadSides(ctx, res, &f, maxPicBytes)
		switch {
		case errors.Is(err, diff.ErrTooBig):
			p.after = &side{note: "Too large to show"}
		case err != nil:
			p.after = &side{note: "Git could not read this image"}
		default:
			p.before, p.after = decodeSide(before), decodeSide(after)
		}
		a.onUI(func() {
			delete(a.fetching, key)
			if a.snap == nil || a.snap.repo != repoPath {
				return
			}
			if len(a.pictures) >= maxPictures {
				clear(a.pictures) // those still in view are asked for again
			}
			a.pictures[path] = p
			a.view.redraw()
		})
	}()
}

func (v *diffView) paintPicture(g *gfx, r row, y, w float32) {
	a, p := v.a, &v.a.pal
	fr := a.files()[r.file]
	g.rect(0, y, w, pictureH, p.BgGap)
	a.wantPicture(fr)
	pic := a.pictures[fr.File.Path]
	if pic == nil {
		g.text(gutterPad+26, y, noticeH, "Loading…", p.TextMuted, 13, styleUI)
		return
	}
	type panel struct {
		label string
		s     *side
	}
	var panels []panel
	switch {
	case pic.before != nil && pic.after != nil:
		panels = []panel{{"Before", pic.before}, {"After", pic.after}}
	case pic.after != nil:
		panels = []panel{{"Added", pic.after}}
	case pic.before != nil:
		panels = []panel{{"Deleted", pic.before}}
	default:
		g.text(gutterPad+26, y, noticeH, "Empty file", p.TextMuted, 13, styleUI)
		return
	}
	const pad, labelH = float32(16), float32(22)
	colW := (w - pad*float32(len(panels)+1)) / float32(len(panels))
	if colW < 20 {
		return
	}
	for i, pn := range panels {
		x := pad + float32(i)*(colW+pad)
		g.text(x, y+6, labelH, pn.label, p.Text, 12, styleBold)
		g.text(x+textW(pn.label, 12, styleBold)+10, y+6, labelH, fitEnd(pn.s.note, colW-textW(pn.label, 12, styleBold)-10, 11, styleUI), p.TextFaint, 11, styleUI)
		if pn.s.img == nil {
			continue
		}
		boxY, boxH := y+6+labelH+4, pictureH-labelH-20
		b := pn.s.img.Bounds()
		// Fit inside the panel without enlarging small images.
		k := min(colW/float32(b.Dx()), boxH/float32(b.Dy()), 1)
		iw, ih := float32(b.Dx())*k, float32(b.Dy())*k
		// A light mat, so that dark drawings on a transparent background stay visible.
		g.rect(x, boxY, iw, ih, color.NRGBA{0xE6, 0xE6, 0xE6, 0xFF})
		g.picture(x, boxY, iw, ih, pn.s.img)
	}
}
