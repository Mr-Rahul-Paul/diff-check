package ui

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"diffdeck/internal/diff"
	"diffdeck/internal/review"
)

// The diff is flattened into one slice of small rows. Building it is pure and cheap (no text is
// copied), so it is simply rebuilt whenever something changes.

type rowKind uint8

const (
	rowHeader  rowKind = iota
	rowSep             // between hunks: expand controls, context name, copy button
	rowLine            // a line of the patch
	rowContext         // an unchanged line revealed by the user
	rowNotice          // one-line message in place of a diff
	rowSpace           // breathing room after a file
	rowImage           // the old and new versions of an image
)

type row struct {
	kind rowKind
	file int // index into view.files
	hunk int // rowSep: hunk below it, len(hunks) for the end of the file
	line int // rowLine: index in hunk; rowContext: new line number
	old  int // rowContext: old line number; rowSep: hidden line count
}

type noticeKind uint8

const (
	noticeText noticeKind = iota
	noticeLoading
	noticeLarge
)

const (
	headerH float32 = 40
	sepH    float32 = 30
	noticeH float32 = 44
	spaceH  float32 = 14
)

type rowInput struct {
	files     []*review.FileReview
	collapsed func(*review.FileReview) bool
	visible   func(*review.FileReview) bool
	revealed  map[string]map[int]int             // path -> hunk index -> lines revealed above that hunk
	text      func(path string) ([]string, bool) // the whole new file, once it is read
	lineH     float32
	tabWidth  int
}

type rowSet struct {
	rows    []row
	ys      []float64 // top of each row, plus the total height at the end
	headers []int     // files index -> row index, or -1 when filtered out
	maxCols int
}

func (s *rowSet) height() float64 {
	if len(s.ys) == 0 {
		return 0
	}
	return s.ys[len(s.ys)-1]
}

// at returns the index of the row that contains y.
func (s *rowSet) at(y float64) int {
	if len(s.rows) == 0 {
		return -1
	}
	i := sort.Search(len(s.rows), func(i int) bool { return s.ys[i+1] > y })
	return min(i, len(s.rows)-1)
}

func canExpand(f *diff.FileEntry) bool {
	return f.Status != diff.StatusDeleted && f.Status != diff.StatusAdded &&
		!f.Untracked && !f.Symlink && !f.Submodule && !f.Binary && !f.Conflicted
}

// firstLines returns the first old and new line a hunk covers. For an empty side git prints the
// line before the hunk instead.
func firstLines(h *diff.Hunk) (oldFirst, newFirst int) {
	oldFirst, newFirst = h.OldStart, h.NewStart
	if h.OldCount == 0 {
		oldFirst++
	}
	if h.NewCount == 0 {
		newFirst++
	}
	return
}

func buildRows(in rowInput) *rowSet {
	s := &rowSet{headers: make([]int, len(in.files))}
	y := 0.0
	add := func(r row, h float32) {
		s.rows = append(s.rows, r)
		s.ys = append(s.ys, y)
		y += float64(h)
	}
	wide := func(t string) { s.maxCols = max(s.maxCols, len(t)+strings.Count(t, "\t")*(in.tabWidth-1)) }
	widen := func(text []string, n int) {
		if n > 0 && n <= len(text) {
			wide(text[n-1])
		}
	}
	for fi, fr := range in.files {
		s.headers[fi] = -1
		if !in.visible(fr) {
			continue
		}
		f := fr.File
		s.headers[fi] = len(s.rows)
		add(row{kind: rowHeader, file: fi}, headerH)
		if in.collapsed(fr) {
			add(row{kind: rowSpace, file: fi}, 4)
			continue
		}
		if isPicture(f) {
			add(row{kind: rowImage, file: fi}, pictureH)
			add(row{kind: rowSpace, file: fi}, spaceH)
			continue
		}
		if len(f.Hunks) == 0 || (f.LargeDeferred && !f.PatchLoaded) {
			add(row{kind: rowNotice, file: fi}, noticeH)
			add(row{kind: rowSpace, file: fi}, spaceH)
			continue
		}

		expandable := canExpand(f)
		rev := in.revealed[f.Path]
		text, known := in.text(f.Path)
		nextOld, nextNew := 1, 1
		for hi := range f.Hunks {
			h := &f.Hunks[hi]
			oldFirst, newFirst := firstLines(h)
			gap := 0
			if expandable {
				gap = max(newFirst-nextNew, 0)
			}
			shown := min(rev[hi], gap)
			add(row{kind: rowSep, file: fi, hunk: hi, old: gap - shown}, sepH)
			for i := shown; i > 0; i-- {
				widen(text, newFirst-i)
				add(row{kind: rowContext, file: fi, hunk: hi, line: newFirst - i, old: oldFirst - i}, in.lineH)
			}
			for li := range h.Lines {
				wide(h.Lines[li].Text)
				add(row{kind: rowLine, file: fi, hunk: hi, line: li}, in.lineH)
			}
			nextOld, nextNew = oldFirst+h.OldCount, newFirst+h.NewCount
		}
		if total := len(text); known && expandable && total >= nextNew {
			hi := len(f.Hunks)
			gap := total - nextNew + 1
			shown := min(rev[hi], gap)
			for i := 0; i < shown; i++ {
				widen(text, nextNew+i)
				add(row{kind: rowContext, file: fi, hunk: hi, line: nextNew + i, old: nextOld + i}, in.lineH)
			}
			if gap > shown {
				add(row{kind: rowSep, file: fi, hunk: hi, old: gap - shown}, sepH)
			}
		}
		add(row{kind: rowSpace, file: fi}, spaceH)
	}
	s.ys = append(s.ys, y)
	return s
}

// noticeFor explains why a file has no diff lines.
func noticeFor(f *diff.FileEntry) (noticeKind, string) {
	switch {
	case f.LargeDeferred && !f.PatchLoaded:
		return noticeLarge, fmt.Sprintf("Large diff, %s changed lines", thousands(f.TotalChanged))
	case f.Binary:
		size := func(n int64, known bool) string {
			if !known {
				return "unknown size"
			}
			return formatBytes(n)
		}
		switch {
		case f.Status == diff.StatusAdded || f.Untracked:
			return noticeText, "Binary file, " + size(f.NewSize, f.BinaryNewKnown)
		case f.Status == diff.StatusDeleted:
			return noticeText, "Binary file, was " + size(f.OldSize, f.BinaryOldKnown)
		}
		return noticeText, "Binary file, " + size(f.OldSize, f.BinaryOldKnown) + " → " + size(f.NewSize, f.BinaryNewKnown)
	case f.Submodule:
		return noticeText, "Submodule " + shortSHA(f.OldSHA) + " → " + shortSHA(f.NewSHA)
	case !f.PatchLoaded:
		return noticeLoading, "Loading…"
	case f.OldPath != "" && f.OldPath != f.Path:
		return noticeText, "Renamed, contents unchanged"
	case f.OldMode != f.NewMode && f.OldMode != "" && f.NewMode != "" && f.Status == diff.StatusModeOnly:
		return noticeText, "File mode " + f.OldMode + " → " + f.NewMode
	case f.Status == diff.StatusAdded || f.Untracked:
		return noticeText, "New empty file"
	case f.Status == diff.StatusDeleted:
		return noticeText, "Deleted empty file"
	}
	return noticeText, "No content changes"
}

func formatBytes(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
}

func thousands(n int) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func shortSHA(s string) string {
	if len(s) > 7 {
		return s[:7]
	}
	return s
}

// hunkContext returns the function name git prints after the second "@@".
func hunkContext(h *diff.Hunk) string {
	if i := strings.Index(h.Header, "@@"); i >= 0 {
		rest := h.Header[i+2:]
		if j := strings.Index(rest, "@@"); j >= 0 {
			ctx := strings.TrimSpace(rest[j+2:])
			if ctx == "untracked" { // label the engine adds for files git does not know yet
				return ""
			}
			return ctx
		}
	}
	return ""
}

func hunkRange(h *diff.Hunk) (start, end int) {
	start, end = h.NewStart, h.NewStart+h.NewCount-1
	if h.NewCount == 0 {
		start, end = h.OldStart, h.OldStart+h.OldCount-1
	}
	return start, max(start, end)
}

// formatHunkForAgent is the text placed on the clipboard by "Copy for agent".
func formatHunkForAgent(path string, h *diff.Hunk) string {
	start, end := hunkRange(h)
	var body strings.Builder
	body.WriteString(h.Header + "\n")
	for _, ln := range h.Lines {
		body.WriteString(marker(ln.Kind) + ln.Text + "\n")
		if ln.NoNewline {
			body.WriteString("\\ No newline at end of file\n")
		}
	}
	// A diff of a Markdown file may itself contain fences, so use a longer one when needed.
	fence := "```"
	for strings.Contains(body.String(), fence) {
		fence += "`"
	}
	return fmt.Sprintf("%s:%d-%d\n%sdiff\n%s%s\n", path, start, end, fence, body.String(), fence)
}

func marker(k diff.LineKind) string {
	switch k {
	case diff.LineAdd:
		return "+"
	case diff.LineDel:
		return "-"
	}
	return " "
}

// --- keeping the reading position -----------------------------------------------------------

// anchor remembers what is at the top of the window in terms of content, not pixels.
type anchor struct {
	path  string
	valid bool
	delta float64 // offset from the first line, or from the file's header when there are no lines
	lines []anchorLine
}

// anchorLine is one of the lines near the top. Several are kept, because a single one may be
// blank, may occur more than once, or may itself have been edited.
type anchorLine struct {
	num  int // new line number, or old for a removed line
	del  bool
	text string
	dy   float64 // distance from the first line
}

func (s *rowSet) lineAt(files []*review.FileReview, r row) anchorLine {
	if r.kind == rowContext {
		return anchorLine{num: r.line}
	}
	ln := files[r.file].File.Hunks[r.hunk].Lines[r.line]
	if ln.Kind == diff.LineDel {
		return anchorLine{num: ln.OldNum, del: true, text: ln.Text}
	}
	return anchorLine{num: ln.NewNum, text: ln.Text}
}

func (s *rowSet) anchorAt(files []*review.FileReview, off float64) anchor {
	i := s.at(off)
	if i < 0 {
		return anchor{}
	}
	fi := s.rows[i].file
	head := s.headers[fi]
	a := anchor{path: files[fi].File.Path, valid: true, delta: off - s.ys[head]}
	if off > s.ys[head] { // the header is pinned and covers the first rows
		if k := s.at(off + float64(headerH)); s.rows[k].file == fi {
			i = k
		}
	}
	const keep, look = 8, 60
	first := -1
	for j := i; j < len(s.rows) && j < i+look && s.rows[j].file == fi && len(a.lines) < keep; j++ {
		if k := s.rows[j].kind; k != rowLine && k != rowContext {
			continue
		}
		l := s.lineAt(files, s.rows[j])
		if first < 0 {
			first = j
			a.delta = off - s.ys[j]
		} else if strings.TrimSpace(l.text) == "" {
			continue
		}
		l.dy = s.ys[j] - s.ys[first]
		a.lines = append(a.lines, l)
	}
	return a
}

// find returns the scroll offset that puts the anchor back where it was.
func (s *rowSet) find(files []*review.FileReview, a anchor) (float64, bool) {
	if !a.valid {
		return 0, false
	}
	fi := -1
	for i, fr := range files {
		if fr.File.Path == a.path && s.headers[i] >= 0 {
			fi = i
			break
		}
	}
	if fi < 0 {
		return 0, false
	}
	head := s.headers[fi]
	if len(a.lines) == 0 {
		return s.ys[head] + a.delta, true
	}
	// Each remembered line that is found again votes for how far the text has moved.
	type hit struct{ line, row int }
	votes := map[int]int{}
	hits := map[int]hit{} // the topmost remembered line for each distance
	near, nearDist := -1, 1<<30
	end := head + 1
	for ; end < len(s.rows) && s.rows[end].file == fi; end++ {
		r := s.rows[end]
		if r.kind != rowLine && r.kind != rowContext {
			continue
		}
		l := s.lineAt(files, r)
		for k := range a.lines {
			w := &a.lines[k]
			if l.text != w.text || l.del != w.del || strings.TrimSpace(w.text) == "" {
				continue
			}
			by := l.num - w.num
			votes[by]++
			if h, ok := hits[by]; !ok || k < h.line {
				hits[by] = hit{k, end}
			}
		}
		if d := max(l.num-a.lines[0].num, a.lines[0].num-l.num) * 2; d < nearDist || d+1 < nearDist && l.del == a.lines[0].del {
			near, nearDist = end, d
		}
	}
	best, bestVotes := 0, 0
	for by, n := range votes {
		if n > bestVotes || n == bestVotes && (max(by, -by) < max(best, -best) || by == -best && by > best) {
			best, bestVotes = by, n
		}
	}
	if bestVotes > 0 {
		h := hits[best]
		return s.ys[h.row] - a.lines[h.line].dy + a.delta, true
	}
	if near >= 0 {
		return s.ys[near] + a.delta, true
	}
	return s.ys[head], true
}

func runeLen(s string) int { return utf8.RuneCountInString(s) }
