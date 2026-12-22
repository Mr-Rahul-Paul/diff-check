package review

import (
	"fmt"
	"strings"
)

// IsHiddenRune reports whether r is a Unicode bidi control or a character that renders as nothing.
func IsHiddenRune(r rune) bool {
	if r < 0xAD {
		return false
	}
	// Tag characters and supplementary variation selectors can smuggle whole invisible messages.
	if (r >= 0xE0000 && r <= 0xE007F) || (r >= 0xE0100 && r <= 0xE01EF) {
		return true
	}
	switch r {
	case 0x061C, // Arabic Letter Mark
		0x200B,                         // ZWSP
		0x200C,                         // ZWNJ
		0x200D,                         // ZWJ
		0x200E,                         // LRM
		0x200F,                         // RLM
		0x202A,                         // LRE
		0x202B,                         // RLE
		0x202C,                         // PDF
		0x202D,                         // LRO
		0x202E,                         // RLO
		0x2060,                         // Word Joiner
		0x2066,                         // LRI
		0x2067,                         // RLI
		0x2068,                         // FSI
		0x2069,                         // PDI
		0xFEFF,                         // BOM / ZWNBSP
		0x00AD,                         // soft hyphen
		0x115F, 0x1160, 0x3164, 0xFFA0, // Hangul fillers (valid in identifiers, render blank)
		0x180E,                         // Mongolian vowel separator
		0x2061, 0x2062, 0x2063, 0x2064, // invisible math operators
		0x206A, 0x206B, 0x206C, 0x206D, 0x206E, 0x206F: // deprecated format controls
		return true
	default:
		return false
	}
}

// isControlRune reports C0/C1 controls (except tab) and the Unicode line separators.
func isControlRune(r rune) bool {
	return (r < 0x20 && r != '\t') || (r >= 0x7F && r <= 0x9F) || r == 0x2028 || r == 0x2029
}

func hiddenRuneLabel(r rune) string {
	switch r {
	case 0x200B:
		return "<ZWSP>"
	case 0x200C:
		return "<ZWNJ>"
	case 0x200D:
		return "<ZWJ>"
	case 0x200E:
		return "<LRM>"
	case 0x200F:
		return "<RLM>"
	case 0x202A:
		return "<LRE>"
	case 0x202B:
		return "<RLE>"
	case 0x202C:
		return "<PDF>"
	case 0x202D:
		return "<LRO>"
	case 0x202E:
		return "<RLO>"
	case 0x2060:
		return "<WJ>"
	case 0x2066:
		return "<LRI>"
	case 0x2067:
		return "<RLI>"
	case 0x2068:
		return "<FSI>"
	case 0x2069:
		return "<PDI>"
	case 0xFEFF:
		return "<BOM>"
	case 0x061C:
		return "<ALM>"
	default:
		return fmt.Sprintf("<U+%04X>", r)
	}
}

// SanitizeDisplay replaces control characters and hidden Unicode characters with visible tokens.
// Tabs are preserved so callers can expand them at the configured tab width.
func SanitizeDisplay(s string) string {
	needs := false
	for _, r := range s {
		if isControlRune(r) || IsHiddenRune(r) {
			needs = true
			break
		}
	}
	if !needs {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 16)
	for _, r := range s {
		switch {
		case r == '\t':
			b.WriteByte('\t')
		case r == 0x00:
			b.WriteString("␀")
		case r == 0x0D:
			b.WriteString("␍")
		case r == 0x0A:
			b.WriteString("␊")
		case r < 0x20, r >= 0x80 && r <= 0x9F:
			fmt.Fprintf(&b, "<0x%02X>", r)
		case r == 0x7F:
			b.WriteString("<DEL>")
		case r == 0x2028:
			b.WriteString("<LS>")
		case r == 0x2029:
			b.WriteString("<PS>")
		case IsHiddenRune(r):
			b.WriteString(hiddenRuneLabel(r))
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
