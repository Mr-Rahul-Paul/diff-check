package ui

import (
	"image/color"
	"strings"
	"unicode"

	"diffdeck/internal/diff"
	"diffdeck/internal/review"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
)

const (
	maxHighlightLines = 5000
	maxHighlightLine  = 1000 // characters; longer lines are minified output, not reading matter
)

type tokKind uint8

const (
	tokPlain tokKind = iota
	tokKeyword
	tokString
	tokComment
	tokNumber
	tokType
	tokFunc
	tokPunct
	tokAttr
)

type tokSpan struct {
	text string
	kind tokKind
}

// fileSyntax holds the colours of a whole file, both sides, indexed by line number - 1.
// Whole files are lexed because a hunk may start inside a docstring or a block comment.
type fileSyntax struct {
	oldSide, newSide [][]tokSpan
}

// spans returns the tokens of a line, or one plain token when there is no match. The text is
// compared because the file on disk can be newer than the diff on screen.
func (s *fileSyntax) spans(raw string, num int, old bool) []tokSpan {
	if s != nil && num > 0 {
		side := s.newSide
		if old {
			side = s.oldSide
		}
		if num <= len(side) && sameText(side[num-1], raw) {
			return side[num-1]
		}
	}
	return []tokSpan{{text: raw}}
}

func sameText(toks []tokSpan, raw string) bool {
	for _, t := range toks {
		if !strings.HasPrefix(raw, t.text) {
			return false
		}
		raw = raw[len(t.text):]
	}
	return raw == "" && len(toks) > 0
}

func (p *Palette) token(k tokKind) color.NRGBA {
	switch k {
	case tokKeyword:
		return p.TokKeyword
	case tokString:
		return p.TokString
	case tokComment:
		return p.TokComment
	case tokNumber:
		return p.TokNumber
	case tokType:
		return p.TokType
	case tokFunc:
		return p.TokFunc
	case tokPunct:
		return p.TokPunct
	case tokAttr:
		return p.TokAttr
	}
	return p.Text
}

func classifyToken(tt chroma.TokenType) tokKind {
	switch {
	case tt == chroma.LiteralStringInterpol:
		return tokPlain
	case tt.InCategory(chroma.Comment):
		return tokComment
	case tt.InSubCategory(chroma.LiteralString):
		return tokString
	case tt.InSubCategory(chroma.LiteralNumber):
		return tokNumber
	case tt == chroma.KeywordType, tt == chroma.NameClass, tt == chroma.NameBuiltin:
		return tokType
	case tt.InCategory(chroma.Keyword), tt == chroma.OperatorWord:
		return tokKeyword
	case tt == chroma.NameFunction, tt == chroma.NameFunctionMagic:
		return tokFunc
	case tt == chroma.NameDecorator, tt == chroma.NameAttribute, tt == chroma.NameTag:
		return tokAttr
	case tt.InCategory(chroma.Punctuation), tt.InCategory(chroma.Operator):
		return tokPunct
	}
	return tokPlain
}

// highlight lexes a whole file and returns the tokens of each line.
func highlight(path string, lines []string) [][]tokSpan {
	if len(lines) == 0 || len(lines) > maxHighlightLines {
		return nil
	}
	for _, l := range lines {
		if len(l) > maxHighlightLine*20 {
			return nil
		}
	}
	lexer := lexers.Match(path)
	if lexer == nil {
		return nil
	}
	it, err := chroma.Coalesce(lexer).Tokenise(&chroma.TokeniseOptions{State: "root"}, strings.Join(lines, "\n")+"\n")
	if err != nil {
		return nil
	}
	out := make([][]tokSpan, 0, len(lines))
	var cur []tokSpan
	for tok := it(); tok != chroma.EOF; tok = it() {
		kind := classifyToken(tok.Type)
		rest := tok.Value
		for {
			part, after, more := strings.Cut(rest, "\n")
			if part != "" {
				if n := len(cur); n > 0 && cur[n-1].kind == kind {
					cur[n-1].text += part
				} else {
					cur = append(cur, tokSpan{part, kind})
				}
			}
			if !more {
				break
			}
			out = append(out, cur)
			cur, rest = nil, after
		}
	}
	return append(out, cur)
}

// --- placing a line on the character grid ---------------------------------------------------

// piece is a run of text drawn at a fixed column.
type piece struct {
	col  int
	cols int
	text string
	kind tokKind
}

// layoutLine turns raw tokens into drawable pieces: tabs expanded, control and hidden
// characters made visible, and wide characters given two columns each. colAt maps the engine's
// character columns (used by word highlights) to screen columns; nil means they are equal.
func layoutLine(toks []tokSpan, tabWidth int) (pieces []piece, cols int, colAt []int) {
	plain := true
	for _, t := range toks {
		for _, r := range t.text {
			if r != '\t' && (r < 0x20 || r > 0x7e) && runeCols(r) != 1 {
				plain = false
			}
		}
		if plain && review.SanitizeDisplay(t.text) != t.text {
			plain = false
		}
	}
	col, char := 0, 0 // screen column, and character column as the engine counts them
	step := func(chars, screen int) {
		if !plain {
			for range chars {
				colAt = append(colAt, col)
			}
		}
		char += chars
		col += screen
	}
	for _, t := range toks {
		var b strings.Builder
		start := col
		flush := func() {
			if b.Len() > 0 {
				pieces = append(pieces, piece{start, col - start, b.String(), t.kind})
				b.Reset()
			}
			start = col
		}
		for _, r := range t.text {
			if r == '\t' {
				n := tabWidth - char%tabWidth
				b.WriteString(strings.Repeat(" ", n))
				if plain {
					step(n, n)
				} else {
					for range n {
						step(1, 1)
					}
				}
				continue
			}
			if plain {
				b.WriteRune(r)
				step(1, 1)
				continue
			}
			shown := review.SanitizeDisplay(string(r))
			switch {
			case shown != string(r):
				b.WriteString(shown)
				step(1, runeLen(shown))
			case runeCols(r) == 2:
				// Drawn on its own, because the fallback font is not exactly two columns wide.
				flush()
				b.WriteRune(r)
				step(1, 2)
				flush()
			default:
				b.WriteRune(r)
				step(1, runeCols(r))
			}
		}
		flush()
	}
	if !plain {
		colAt = append(colAt, col)
	}
	return pieces, col, colAt
}

// runeCols is the number of columns a character takes: combining marks sit on the previous one.
func runeCols(r rune) int {
	switch {
	case isWide(r):
		return 2
	case unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r):
		return 0
	}
	return 1
}

func isWide(r rune) bool {
	if r >= 0x231A && r <= 0x2B55 { // symbols that are drawn as wide emoji or circled digits
		return unicode.Is(wideSymbols, r)
	}
	return r >= 0x1100 && (r <= 0x115F || (r >= 0x2E80 && r <= 0xA4CF) || (r >= 0xAC00 && r <= 0xD7A3) ||
		(r >= 0xF900 && r <= 0xFAFF) || (r >= 0xFE30 && r <= 0xFE6F) || (r >= 0xFF00 && r <= 0xFF60) ||
		(r >= 0x1F300 && r <= 0x1FAFF) || (r >= 0x20000 && r <= 0x3FFFD))
}

var wideSymbols = &unicode.RangeTable{R16: []unicode.Range16{
	{0x231A, 0x231B, 1}, {0x23E9, 0x23F3, 1}, {0x23F8, 0x23FA, 1}, {0x2460, 0x24FF, 1}, {0x25FD, 0x25FE, 1},
	{0x2614, 0x2615, 1}, {0x2648, 0x2653, 1}, {0x267F, 0x267F, 1}, {0x2693, 0x2693, 1}, {0x26A1, 0x26A1, 1},
	{0x26AA, 0x26AB, 1}, {0x26BD, 0x26BE, 1}, {0x26C4, 0x26C5, 1}, {0x26CE, 0x26CE, 1}, {0x26D4, 0x26D4, 1},
	{0x26EA, 0x26EA, 1}, {0x26F2, 0x26F3, 1}, {0x26F5, 0x26F5, 1}, {0x26FA, 0x26FA, 1}, {0x26FD, 0x26FD, 1},
	{0x2705, 0x2705, 1}, {0x270A, 0x270B, 1}, {0x2728, 0x2728, 1}, {0x274C, 0x274C, 1}, {0x274E, 0x274E, 1},
	{0x2753, 0x2755, 1}, {0x2757, 0x2757, 1}, {0x2795, 0x2797, 1}, {0x27B0, 0x27B0, 1}, {0x27BF, 0x27BF, 1},
	{0x2B1B, 0x2B1C, 1}, {0x2B50, 0x2B50, 1}, {0x2B55, 0x2B55, 1},
}}

func mapCols(sp diff.ColSpan, colAt []int) diff.ColSpan {
	if colAt == nil {
		return sp
	}
	last := len(colAt) - 1
	return diff.ColSpan{Start: colAt[min(sp.Start, last)], End: colAt[min(sp.End, last)]}
}
