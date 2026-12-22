package diff

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxWordDiffLineLen = 500
	minWordDiffMatch   = 0.30
)

// ExpandTabs replaces tab characters with spaces aligned to tabWidth columns.
func ExpandTabs(s string, tabWidth int) string {
	if tabWidth <= 0 {
		tabWidth = 4
	}
	if !strings.ContainsRune(s, '\t') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	col := 0
	for _, r := range s {
		if r == '\t' {
			spaces := tabWidth - (col % tabWidth)
			for i := 0; i < spaces; i++ {
				b.WriteByte(' ')
			}
			col += spaces
		} else {
			b.WriteRune(r)
			col++
		}
	}
	return b.String()
}

type wordTok struct {
	text  string
	space bool
	start int // rune/column index in expanded line
	end   int
}

// isWordRune includes combining marks so an accent is never split from its letter.
func isWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)
}

func tokenizeWords(s string) []wordTok {
	toks := make([]wordTok, 0, len(s)/3+4)
	col := 0
	i := 0
	for i < len(s) {
		r, size := utf8.DecodeRuneInString(s[i:])
		start := i
		startCol := col
		i += size
		col++
		space := unicode.IsSpace(r)
		if isWordRune(r) {
			for i < len(s) {
				nr, nsz := utf8.DecodeRuneInString(s[i:])
				if !isWordRune(nr) {
					break
				}
				i += nsz
				col++
			}
		} else if space {
			for i < len(s) {
				nr, nsz := utf8.DecodeRuneInString(s[i:])
				if !unicode.IsSpace(nr) {
					break
				}
				i += nsz
				col++
			}
		}
		toks = append(toks, wordTok{text: s[start:i], space: space, start: startCol, end: col})
	}
	return toks
}

func tooLongForWordDiff(s string) bool {
	return len(s) > maxWordDiffLineLen && utf8.RuneCountInString(s) > maxWordDiffLineLen
}

// ComputeWordDiff computes highlighted changed column spans for a del/add line pair.
// Returns (nil, nil) when either line exceeds 500 chars or similarity is below 30%.
func ComputeWordDiff(oldLine, newLine string, tabWidth int) ([]ColSpan, []ColSpan) {
	if tooLongForWordDiff(oldLine) || tooLongForWordDiff(newLine) {
		return nil, nil
	}
	oldExp := ExpandTabs(oldLine, tabWidth)
	newExp := ExpandTabs(newLine, tabWidth)
	if oldExp == newExp {
		return nil, nil
	}

	a := tokenizeWords(oldExp)
	b := tokenizeWords(newExp)
	if len(a) == 0 || len(b) == 0 {
		return nil, nil
	}

	// Trim common prefix and suffix to keep LCS table small and fast.
	pref := 0
	for pref < len(a) && pref < len(b) && a[pref].text == b[pref].text {
		pref++
	}
	suf := 0
	for suf < len(a)-pref && suf < len(b)-pref && a[len(a)-1-suf].text == b[len(b)-1-suf].text {
		suf++
	}

	aMid := a[pref : len(a)-suf]
	bMid := b[pref : len(b)-suf]

	matched := make([]bool, len(a))
	matchedB := make([]bool, len(b))
	for i := 0; i < pref; i++ {
		matched[i] = true
		matchedB[i] = true
	}
	for i := 0; i < suf; i++ {
		matched[len(a)-1-i] = true
		matchedB[len(b)-1-i] = true
	}

	// Cap DP size defensively for pathological tokenized lines.
	if len(aMid) > 0 && len(bMid) > 0 && len(aMid)*len(bMid) <= 40000 {
		m, n := len(aMid), len(bMid)
		w := n + 1
		dp := make([]uint16, (m+1)*w)
		for i := m - 1; i >= 0; i-- {
			for j := n - 1; j >= 0; j-- {
				if aMid[i].text == bMid[j].text {
					dp[i*w+j] = dp[(i+1)*w+j+1] + 1
				} else if dp[(i+1)*w+j] >= dp[i*w+j+1] {
					dp[i*w+j] = dp[(i+1)*w+j]
				} else {
					dp[i*w+j] = dp[i*w+j+1]
				}
			}
		}
		i, j := 0, 0
		for i < m && j < n {
			if aMid[i].text == bMid[j].text {
				matched[pref+i] = true
				matchedB[pref+j] = true
				i++
				j++
			} else if dp[(i+1)*w+j] >= dp[i*w+j+1] {
				i++
			} else {
				j++
			}
		}
	}

	// Compute character-weighted similarity. Whitespace does not count: two unrelated lines often
	// share deep indentation.
	matchChars, oldChars, newChars := 0, 0, 0
	for i, tok := range a {
		if tok.space {
			continue
		}
		oldChars += tok.end - tok.start
		if matched[i] {
			matchChars += tok.end - tok.start
		}
	}
	for _, tok := range b {
		if !tok.space {
			newChars += tok.end - tok.start
		}
	}
	maxChars := max(oldChars, newChars)
	if maxChars == 0 || float64(matchChars)/float64(maxChars) < minWordDiffMatch {
		return nil, nil
	}

	return collectSpans(a, matched), collectSpans(b, matchedB)
}

func collectSpans(toks []wordTok, matched []bool) []ColSpan {
	var spans []ColSpan
	for i, tok := range toks {
		if matched[i] {
			continue
		}
		if n := len(spans); n > 0 && spans[n-1].End == tok.start {
			spans[n-1].End = tok.end
		} else {
			spans = append(spans, ColSpan{Start: tok.start, End: tok.end})
		}
	}
	return spans
}

// AnnotateHunkWordDiffs pairs adjacent del/add blocks inside a hunk and fills WordDiff spans.
func AnnotateHunkWordDiffs(h *Hunk, tabWidth int) {
	i := 0
	for i < len(h.Lines) {
		if h.Lines[i].Kind != LineDel {
			i++
			continue
		}
		delStart := i
		for i < len(h.Lines) && h.Lines[i].Kind == LineDel {
			i++
		}
		delEnd := i
		addStart := i
		for i < len(h.Lines) && h.Lines[i].Kind == LineAdd {
			i++
		}
		addEnd := i
		pairs := delEnd - delStart
		if addCount := addEnd - addStart; addCount < pairs {
			pairs = addCount
		}
		for p := 0; p < pairs; p++ {
			oldSpans, newSpans := ComputeWordDiff(h.Lines[delStart+p].Text, h.Lines[addStart+p].Text, tabWidth)
			h.Lines[delStart+p].WordDiff = oldSpans
			h.Lines[addStart+p].WordDiff = newSpans
		}
	}
}
