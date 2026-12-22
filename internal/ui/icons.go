package ui

import (
	"fmt"
	"image/color"

	"fyne.io/fyne/v2"
)

// iconPaths holds the bodies of 24x24 stroke icons (Lucide style, ISC licence).
var iconPaths = map[string]string{
	"branch":   `<path d="M6 3v12"/><circle cx="18" cy="6" r="3"/><circle cx="6" cy="18" r="3"/><path d="M18 9a9 9 0 0 1-9 9"/>`,
	"compare":  `<circle cx="18" cy="18" r="3"/><circle cx="6" cy="6" r="3"/><path d="M13 6h3a2 2 0 0 1 2 2v7"/><path d="M11 18H8a2 2 0 0 1-2-2V9"/>`,
	"pr":       `<circle cx="18" cy="18" r="3"/><circle cx="6" cy="6" r="3"/><path d="M13 6h3a2 2 0 0 1 2 2v7"/><path d="M6 9v12"/>`,
	"down":     `<path d="M6 9l6 6 6-6"/>`,
	"right":    `<path d="M9 18l6-6-6-6"/>`,
	"plus":     `<path d="M5 12h14"/><path d="M12 5v14"/>`,
	"panel":    `<rect x="3" y="3" width="18" height="18" rx="2"/><path d="M9 3v18"/>`,
	"refresh":  `<path d="M3 12a9 9 0 0 1 15-6.7L21 8"/><path d="M21 3v5h-5"/><path d="M21 12a9 9 0 0 1-15 6.7L3 16"/><path d="M3 21v-5h5"/>`,
	"settings": `<path d="M4 21v-7"/><path d="M4 10V3"/><path d="M12 21v-9"/><path d="M12 8V3"/><path d="M20 21v-5"/><path d="M20 12V3"/><path d="M1 14h6"/><path d="M9 8h6"/><path d="M17 16h6"/>`,
	"keyboard": `<rect x="2" y="5" width="20" height="14" rx="2"/><path d="M6 9h.01"/><path d="M10 9h.01"/><path d="M14 9h.01"/><path d="M18 9h.01"/><path d="M7 15h10"/>`,
	"copy":     `<rect x="8" y="8" width="13" height="13" rx="2"/><path d="M4 16a2 2 0 0 1-1-2V5a2 2 0 0 1 2-2h9a2 2 0 0 1 2 1"/>`,
	"check":    `<path d="M20 6L9 17l-5-5"/>`,
	"x":        `<path d="M18 6L6 18"/><path d="M6 6l12 12"/>`,
	"alert":    `<path d="M12 3L2 20h20L12 3z"/><path d="M12 10v4"/><path d="M12 17h.01"/>`,
	"search":   `<circle cx="11" cy="11" r="7"/><path d="M21 21l-4.5-4.5"/>`,
	"folder":   `<path d="M3 6a2 2 0 0 1 2-2h4l2 3h8a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6z"/>`,
	"repo":     `<path d="M4 19V5a2 2 0 0 1 2-2h14v18H6a2 2 0 0 1 0-4h14"/>`,
	"unfold":   `<path d="M12 22v-6"/><path d="M12 8V2"/><path d="M4 12h16"/><path d="M15 19l-3 3-3-3"/><path d="M15 5l-3-3-3 3"/>`,
	"done":     `<circle cx="12" cy="12" r="9"/><path d="M8.500 12.500l2.500 2.500 5-5.500"/>`,
	"external": `<path d="M14 4h6v6"/><path d="M20 4l-9 9"/><path d="M18 14v5a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V7a1 1 0 0 1 1-1h5"/>`,
	"minus":    `<path d="M5 12h14"/>`,
	"more":     `<path d="M5 12h.01"/><path d="M12 12h.01"/><path d="M19 12h.01"/>`,
	"up":       `<path d="M12 19V5"/><path d="M6 11l6-6 6 6"/>`,
	"arrowdn":  `<path d="M12 5v14"/><path d="M6 13l6 6 6-6"/>`,
	"trash":    `<path d="M4 7h16"/><path d="M9 7V4h6v3"/><path d="M6 7l1 13h10l1-13"/>`,
	"rewind":   `<path d="M3 12a9 9 0 1 0 3-6.700L3 8"/><path d="M3 3v5h5"/>`,
}

type iconKey struct {
	name string
	col  color.NRGBA
}

var iconCache = map[iconKey]fyne.Resource{}

// icon returns the named icon stroked in one colour. UI goroutine only.
func icon(name string, col color.NRGBA) fyne.Resource {
	k := iconKey{name, col}
	if r, ok := iconCache[k]; ok {
		return r
	}
	width := "2"
	if name == "more" {
		width = "3"
	}
	svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="#%02x%02x%02x" stroke-width="%s" stroke-linecap="round" stroke-linejoin="round">%s</svg>`,
		col.R, col.G, col.B, width, iconPaths[name])
	r := fyne.NewStaticResource(fmt.Sprintf("%s-%02x%02x%02x.svg", name, col.R, col.G, col.B), []byte(svg))
	iconCache[k] = r
	return r
}
