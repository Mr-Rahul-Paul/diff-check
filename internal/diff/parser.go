package diff

import (
	"bytes"
	"strconv"
	"strings"
)

type rawRecord struct {
	OldMode    string
	NewMode    string
	OldSHA     string
	NewSHA     string
	StatusCode string
	Similarity int
	OldPath    string
	NewPath    string
}

type numstatRecord struct {
	Added   int
	Removed int
	Binary  bool
	OldPath string
	NewPath string
}

// ParseRawAndNumstat parses combined `git diff --raw --numstat -z` output.
func ParseRawAndNumstat(data []byte) ([]rawRecord, []numstatRecord) {
	var raws []rawRecord
	var nums []numstatRecord

	parts := bytes.Split(data, []byte{0})
	i := 0
	for i < len(parts) {
		p := parts[i]
		if len(p) == 0 {
			i++
			continue
		}
		if p[0] == ':' {
			// Format: ":<oldmode> <newmode> <oldsha> <newsha> <status>"
			fields := strings.Fields(string(p[1:]))
			if len(fields) < 5 {
				i++
				continue
			}
			st := fields[4]
			rec := rawRecord{
				OldMode:    fields[0],
				NewMode:    fields[1],
				OldSHA:     fields[2],
				NewSHA:     fields[3],
				StatusCode: st[:1],
			}
			if len(st) > 1 {
				rec.Similarity, _ = strconv.Atoi(st[1:])
			}
			if rec.StatusCode == "R" || rec.StatusCode == "C" {
				if i+2 < len(parts) {
					rec.OldPath = string(parts[i+1])
					rec.NewPath = string(parts[i+2])
					i += 3
				} else {
					i = len(parts)
				}
			} else {
				if i+1 < len(parts) {
					rec.NewPath = string(parts[i+1])
					i += 2
				} else {
					i = len(parts)
				}
			}
			raws = append(raws, rec)
			continue
		}

		// Numstat format: "<add>\t<del>\t<path>" or for rename "<add>\t<del>\t\0<old>\0<new>"
		s := string(p)
		t1 := strings.IndexByte(s, '\t')
		if t1 < 0 {
			i++
			continue
		}
		t2 := strings.IndexByte(s[t1+1:], '\t')
		if t2 < 0 {
			i++
			continue
		}
		t2 += t1 + 1
		addStr := s[:t1]
		delStr := s[t1+1 : t2]
		pathPart := s[t2+1:]

		nr := numstatRecord{}
		if addStr == "-" || delStr == "-" {
			nr.Binary = true
		} else {
			nr.Added, _ = strconv.Atoi(addStr)
			nr.Removed, _ = strconv.Atoi(delStr)
		}
		if pathPart == "" {
			if i+2 < len(parts) {
				nr.OldPath = string(parts[i+1])
				nr.NewPath = string(parts[i+2])
				i += 3
			} else {
				i = len(parts)
			}
		} else {
			nr.NewPath = pathPart
			i++
		}
		nums = append(nums, nr)
	}
	return raws, nums
}

// ParseNumstatOnly parses `git diff --numstat -z` output (used for -w whitespace-only check).
func ParseNumstatOnly(data []byte) map[string]numstatRecord {
	_, nums := ParseRawAndNumstat(data)
	m := make(map[string]numstatRecord, len(nums))
	for _, n := range nums {
		m[n.NewPath] = n
	}
	return m
}

// ParsedPatch holds hunks and metadata parsed from unified diff output for one file.
type ParsedPatch struct {
	OldPath  string
	NewPath  string
	Header   string // "diff --git ..." line
	Binary   bool
	RawPatch string
	Hunks    []Hunk
}

// ParsePatches parses unified diff patch output safely without ever panicking.
func ParsePatches(data []byte) []ParsedPatch {
	if len(data) == 0 {
		return nil
	}
	text := string(data)
	var patches []ParsedPatch
	var cur *ParsedPatch
	var curHunk *Hunk
	rawStart, pos := 0, 0
	oldLine, newLine := 0, 0
	inHunk := false

	flush := func(end int) {
		if cur != nil {
			if curHunk != nil {
				cur.Hunks = append(cur.Hunks, *curHunk)
				curHunk = nil
			}
			cur.RawPatch = text[rawStart:end]
			patches = append(patches, *cur)
			cur = nil
		}
		inHunk = false
	}

	for pos < len(text) {
		lineStart := pos
		rawLine := text[pos:]
		if nl := strings.IndexByte(rawLine, '\n'); nl >= 0 {
			rawLine = rawLine[:nl]
			pos += nl + 1
		} else {
			pos = len(text)
		}
		line, crlf := strings.CutSuffix(rawLine, "\r")

		if strings.HasPrefix(line, "diff --git ") {
			flush(lineStart)
			rawStart = lineStart
			cur = &ParsedPatch{Header: line}
			cur.OldPath, cur.NewPath = splitDiffGitLine(line)
			continue
		}
		if cur == nil {
			// Handle standalone patch input without a "diff --git" header (e.g. fuzz inputs).
			if strings.HasPrefix(line, "@@ ") {
				cur = &ParsedPatch{}
				rawStart = lineStart
			} else {
				continue
			}
		}

		if !inHunk {
			switch {
			case strings.HasPrefix(line, "rename from "):
				cur.OldPath = unquoteGitPath(strings.TrimPrefix(line, "rename from "))
			case strings.HasPrefix(line, "rename to "):
				cur.NewPath = unquoteGitPath(strings.TrimPrefix(line, "rename to "))
			case strings.HasPrefix(line, "copy from "):
				cur.OldPath = unquoteGitPath(strings.TrimPrefix(line, "copy from "))
			case strings.HasPrefix(line, "copy to "):
				cur.NewPath = unquoteGitPath(strings.TrimPrefix(line, "copy to "))
			case strings.HasPrefix(line, "Binary files ") || line == "GIT binary patch":
				cur.Binary = true
			case strings.HasPrefix(line, "@@ "):
				if h, ok := parseHunkHeader(line); ok {
					if curHunk != nil {
						cur.Hunks = append(cur.Hunks, *curHunk)
					}
					curHunk = &h
					oldLine = h.OldStart
					newLine = h.NewStart
					inHunk = true
				}
			}
			continue
		}

		if strings.HasPrefix(line, "@@ ") {
			if curHunk != nil {
				cur.Hunks = append(cur.Hunks, *curHunk)
			}
			if h, ok := parseHunkHeader(line); ok {
				curHunk = &h
				oldLine = h.OldStart
				newLine = h.NewStart
			} else {
				curHunk = nil
				inHunk = false
			}
			continue
		}

		if curHunk == nil {
			continue
		}

		if strings.HasPrefix(line, `\`) {
			if n := len(curHunk.Lines); n > 0 {
				curHunk.Lines[n-1].NoNewline = true
			}
			continue
		}

		if len(line) == 0 {
			// Empty line inside hunk is treated as empty context line.
			curHunk.Lines = append(curHunk.Lines, Line{
				Kind:   LineContext,
				OldNum: oldLine,
				NewNum: newLine,
				Text:   "",
				CRLF:   crlf,
			})
			oldLine++
			newLine++
			continue
		}

		switch line[0] {
		case '+':
			curHunk.Lines = append(curHunk.Lines, Line{
				Kind:   LineAdd,
				NewNum: newLine,
				Text:   line[1:],
				CRLF:   crlf,
			})
			newLine++
		case '-':
			curHunk.Lines = append(curHunk.Lines, Line{
				Kind:   LineDel,
				OldNum: oldLine,
				Text:   line[1:],
				CRLF:   crlf,
			})
			oldLine++
		case ' ':
			curHunk.Lines = append(curHunk.Lines, Line{
				Kind:   LineContext,
				OldNum: oldLine,
				NewNum: newLine,
				Text:   line[1:],
				CRLF:   crlf,
			})
			oldLine++
			newLine++
		default:
			// Unrecognized line exits hunk mode cleanly without losing state.
			inHunk = false
		}
	}
	flush(len(text))
	return patches
}

func splitDiffGitLine(line string) (string, string) {
	rest := strings.TrimPrefix(line, "diff --git ")
	// Without a rename both sides name the same path, so the line splits exactly in the middle
	// no matter what the name contains.
	if mid := len(rest) / 2; len(rest)%2 == 1 && rest[mid] == ' ' {
		a, okA := strings.CutPrefix(unquoteGitPath(rest[:mid]), "a/")
		b, okB := strings.CutPrefix(unquoteGitPath(rest[mid+1:]), "b/")
		if okA && okB && a == b {
			return a, b
		}
	}
	// Renames: the "rename from/to" lines that follow are exact, this is only a first guess.
	if strings.HasPrefix(rest, "a/") {
		if mid := strings.Index(rest, " b/"); mid > 2 {
			return rest[2:mid], rest[mid+3:]
		}
	}
	if strings.HasPrefix(rest, `"a/`) {
		if end := findClosingQuote(rest, 1); end > 0 {
			a := strings.TrimPrefix(unquoteGitPath(rest[:end+1]), "a/")
			tail := strings.TrimSpace(rest[end+1:])
			if strings.HasPrefix(tail, `"b/`) {
				return a, strings.TrimPrefix(unquoteGitPath(tail), "b/")
			}
		}
	}
	return "", ""
}

func findClosingQuote(s string, start int) int {
	esc := false
	for i := start; i < len(s); i++ {
		if esc {
			esc = false
			continue
		}
		if s[i] == '\\' {
			esc = true
			continue
		}
		if s[i] == '"' {
			return i
		}
	}
	return -1
}

// unquoteGitPath undoes git's C-style quoting byte for byte, so names that are not UTF-8 survive.
func unquoteGitPath(s string) string {
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return s
	}
	s = s[1 : len(s)-1]
	if !strings.Contains(s, `\`) {
		return s
	}
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			out = append(out, s[i])
			continue
		}
		i++
		if n := strings.IndexByte("abtnvfr", s[i]); n >= 0 {
			out = append(out, "\a\b\t\n\v\f\r"[n])
		} else if v, err := strconv.ParseUint(s[i:min(i+3, len(s))], 8, 8); err == nil && i+3 <= len(s) {
			out = append(out, byte(v))
			i += 2
		} else {
			out = append(out, s[i])
		}
	}
	return string(out)
}

func parseHunkHeader(line string) (Hunk, bool) {
	if !strings.HasPrefix(line, "@@ ") {
		return Hunk{}, false
	}
	end := strings.Index(line[3:], " @@")
	if end < 0 {
		return Hunk{}, false
	}
	rangePart := line[3 : 3+end]
	parts := strings.Fields(rangePart)
	if len(parts) < 2 {
		return Hunk{}, false
	}
	oldStart, oldCount, ok1 := parseRange(parts[0], '-')
	newStart, newCount, ok2 := parseRange(parts[1], '+')
	if !ok1 || !ok2 {
		return Hunk{}, false
	}
	return Hunk{
		OldStart: oldStart,
		OldCount: oldCount,
		NewStart: newStart,
		NewCount: newCount,
		Header:   line,
	}, true
}

func parseRange(token string, prefix byte) (start, count int, ok bool) {
	if len(token) < 2 || token[0] != prefix {
		return 0, 0, false
	}
	body := token[1:]
	if comma := strings.IndexByte(body, ','); comma >= 0 {
		s, err1 := strconv.Atoi(body[:comma])
		c, err2 := strconv.Atoi(body[comma+1:])
		if err1 != nil || err2 != nil || s < 0 || c < 0 {
			return 0, 0, false
		}
		return s, c, true
	}
	s, err := strconv.Atoi(body)
	if err != nil || s < 0 {
		return 0, 0, false
	}
	return s, 1, true
}
