package review

import (
	"bytes"
	"context"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"diffdeck/internal/diff"
	"diffdeck/internal/gitx"
)

// FileGroup defines reading order priority (section 6.1).
type FileGroup int

const (
	GroupConflicted FileGroup = iota
	GroupSource
	GroupTests
	GroupConfig
	GroupDocs
	GroupGenerated
)

func (g FileGroup) Label() string {
	switch g {
	case GroupConflicted:
		return "Conflicted"
	case GroupSource:
		return "Source"
	case GroupTests:
		return "Tests"
	case GroupConfig:
		return "Config & CI"
	case GroupDocs:
		return "Docs"
	case GroupGenerated:
		return "Generated & lock"
	default:
		return "Other"
	}
}

// Severity classifies a review flag.
type Severity int

const (
	SeverityInfo Severity = iota
	SeverityWarn
	SeverityHigh
)

// Flag represents one triggered heuristic on a file.
// Note: never store matched secret content inside Flag.
type Flag struct {
	RuleID   string   `json:"rule_id"`
	Label    string   `json:"label"`
	Severity Severity `json:"severity"`
	Line     int      `json:"line,omitempty"` // 1-based new line (or old line for deletions)
}

// FileReview holds classification, noise state, and flags for one FileEntry.
type FileReview struct {
	File        *diff.FileEntry
	Group       FileGroup
	Generated   bool
	CollapseDef bool // collapsed by default (generated/lock/large)
	Large       bool
	ContentHash string
	Flags       []Flag

	newID   string // identity of the new side when it has no blob ID
	attrSet bool   // .gitattributes decides whether the file is generated
	attrGen bool
	noLock  bool // manifest of a project without a lock file
}

// FlagRule is one entry in the declarative rule table (section 6.3).
type FlagRule struct {
	ID       string
	Label    string
	Severity Severity
	Match    func(ctx *flagContext) (matched bool, line int)
}

type flagContext struct {
	file         *diff.FileEntry
	changedLocks []string // changed lock files, only filled in when file is a manifest
	noLock       bool     // no lock file exists for this manifest
}

var (
	// Token rules need a plausible token, not only the prefix, and must not start inside a longer word.
	reAWSKey     = regexp.MustCompile(`(?:^|[^A-Za-z0-9])(?:AKIA|ASIA)[0-9A-Z]{16}(?:[^A-Za-z0-9]|$)`)
	reGitHubKey  = regexp.MustCompile(`(?:^|[^A-Za-z0-9])(?:gh[pousr]_[A-Za-z0-9]{16,}|github_pat_[A-Za-z0-9_]{16,})`)
	reSlackKey   = regexp.MustCompile(`(?:^|[^A-Za-z0-9])xox[abeprs]-[A-Za-z0-9-]{10,}`)
	rePrivateKey = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----`)

	reTestFuncGo   = regexp.MustCompile(`^\s*func\s+(Test|Benchmark|Fuzz)([^a-z]|$)`)
	reTestFuncPy   = regexp.MustCompile(`^\s*(async\s+)?def\s+test_`)
	reTestFuncJS   = regexp.MustCompile(`^\s*(it|test)(\.(each|only|skip|todo|concurrent|failing|fails|fixme))*\s*(\(|\x60)`)
	reTestFuncRust = regexp.MustCompile(`^\s*#\[(\w+::)*test\b`)
	reTestFuncJava = regexp.MustCompile(`^\s*@(Test|ParameterizedTest)\b`)

	reTestSkipped = regexp.MustCompile(`@pytest\.mark\.skip|\bpytest\.skip\(|@unittest\.skip|\.skipTest\(` +
		`|\b(it|test|describe|context|suite)\.(skip|only)\(|(^|\s)(xit|xdescribe|fdescribe)\(`)
	reTestSkippedGo = regexp.MustCompile(`\b(t|b|tb|f)\.Skip(f|Now)?\(`)

	reCheckSilenced = regexp.MustCompile(`#\s*(noqa|NOQA)\b|#\s*type:\s*ignore|#\s*pyright:\s*ignore|#\s*pylint:\s*disable` +
		`|eslint-disable|@ts-(ignore|nocheck|expect-error)|//\s*nolint\b|#\s*nosec\b|NOSONAR`)

	reDebugLeftover = regexp.MustCompile(`\bconsole\.log\(|(^|[;{})])\s*debugger\s*(;|\}|//|/\*|$)` +
		`|(^|[^.\w])breakpoint\(\)|pdb\.set_trace|\bdbg!\(`)

	// Lines that declare a dependency, per manifest.
	reDepGoMod = regexp.MustCompile(`\sv\d`)
	reDepNPM   = regexp.MustCompile(`^"([^"]+)"\s*:\s*"(?:[~^<>=v\s]*\d|\*|latest|next|(?:workspace|npm|git|git\+\w+|github|file|link|portal|catalog|https?):)`)
	reDepTOML  = regexp.MustCompile(`^([\w."-]+)\s*=\s*(?:\{|["'][~^<>=!\s]*[\d*])`)
	reDepPEP   = regexp.MustCompile(`["'][A-Za-z0-9][\w.-]*(?:\[[^\]]*\])?\s*(?:[=~!<>]=|[<>@])`)
)

// FlagRules is the single declarative table of all review flag rules (section 6.3).
var FlagRules = []FlagRule{
	{
		ID:       "conflict-marker",
		Label:    "Conflict marker",
		Severity: SeverityHigh,
		Match: func(fc *flagContext) (bool, int) {
			return findAddedLine(fc.file, func(t string) bool {
				return strings.HasPrefix(t, "<<<<<<< ") || strings.HasPrefix(t, ">>>>>>> ")
			})
		},
	},
	{
		ID:       "possible-secret",
		Label:    "Possible secret",
		Severity: SeverityHigh,
		Match: func(fc *flagContext) (bool, int) {
			base := filepath.Base(fc.file.Path)
			if isEnvFile(base) && (fc.file.Status == diff.StatusAdded || fc.file.Status == diff.StatusUntracked ||
				(fc.file.Status == diff.StatusRenamed && !isEnvFile(filepath.Base(fc.file.OldPath)))) {
				return true, 1
			}
			// Never capture or log the matched secret text.
			return findAddedLine(fc.file, func(t string) bool {
				return (strings.Contains(t, "AKIA") || strings.Contains(t, "ASIA")) && reAWSKey.MatchString(t) ||
					(strings.Contains(t, "gh") || strings.Contains(t, "github_pat_")) && reGitHubKey.MatchString(t) ||
					strings.Contains(t, "xox") && reSlackKey.MatchString(t) ||
					strings.Contains(t, "PRIVATE KEY") && rePrivateKey.MatchString(t)
			})
		},
	},
	{
		ID:       "hidden-chars",
		Label:    "Hidden characters",
		Severity: SeverityHigh,
		Match: func(fc *flagContext) (bool, int) {
			if fc.file.Status != diff.StatusDeleted && strings.ContainsFunc(fc.file.Path, IsHiddenRune) {
				return true, 1
			}
			for _, h := range fc.file.Hunks {
				for _, ln := range h.Lines {
					if ln.Kind == diff.LineAdd && hasSuspiciousHidden(ln.Text, ln.NewNum == 1) {
						return true, ln.NewNum
					}
				}
			}
			return false, 0
		},
	},
	{
		ID:       "tests-removed",
		Label:    "Tests removed",
		Severity: SeverityWarn,
		Match: func(fc *flagContext) (bool, int) {
			p := fc.file.Path
			// Rust keeps unit tests next to the code they test.
			if !isTestPath(p) && !strings.HasSuffix(p, ".rs") {
				return false, 0
			}
			if isTestPath(p) && fc.file.Status == diff.StatusDeleted {
				// Removing a fixture or a README from a test directory removes no test.
				if fc.file.Binary || isConfigPath(p) || isDocsPath(p) {
					return false, 0
				}
				return true, 1
			}
			added, removed, firstRemovedLine := 0, 0, 0
			for _, h := range fc.file.Hunks {
				for _, ln := range h.Lines {
					if !isTestFuncLine(ln.Text) {
						continue
					}
					switch ln.Kind {
					case diff.LineAdd:
						added++
					case diff.LineDel:
						removed++
						if firstRemovedLine == 0 {
							firstRemovedLine = ln.OldNum
						}
					}
				}
			}
			if removed > added {
				return true, firstRemovedLine
			}
			return false, 0
		},
	},
	{
		ID:       "test-skipped",
		Label:    "Test skipped",
		Severity: SeverityWarn,
		Match: func(fc *flagContext) (bool, int) {
			isGo := strings.HasSuffix(fc.file.Path, ".go")
			return findAddedLine(fc.file, func(t string) bool {
				if isGo {
					// Elsewhere x.Skip( is mostly LINQ and the like.
					return strings.Contains(t, ".Skip") && reTestSkippedGo.MatchString(t)
				}
				return containsAny(t, "skip", "only(", "xit(", "describe(") && reTestSkipped.MatchString(t)
			})
		},
	},
	{
		ID:       "check-silenced",
		Label:    "Check silenced",
		Severity: SeverityWarn,
		Match: func(fc *flagContext) (bool, int) {
			return findAddedLine(fc.file, func(t string) bool {
				return containsAny(t, "noqa", "NOQA", "ignore", "disable", "@ts-", "nolint", "nosec", "NOSONAR") && reCheckSilenced.MatchString(t)
			})
		},
	},
	{
		ID:       "debug-leftover",
		Label:    "Debug leftover",
		Severity: SeverityWarn,
		Match: func(fc *flagContext) (bool, int) {
			if isDocsPath(fc.file.Path) {
				return false, 0 // code samples and prose
			}
			return findAddedLine(fc.file, func(t string) bool {
				return containsAny(t, "console.log(", "debugger", "breakpoint()", "pdb.set_trace", "dbg!(") && reDebugLeftover.MatchString(t)
			})
		},
	},
	{
		ID:       "infra-or-ci",
		Label:    "Infra or CI",
		Severity: SeverityInfo,
		Match: func(fc *flagContext) (bool, int) {
			// The old path counts as well: moving a workflow away disables it.
			if isInfraPath(fc.file.Path) || (fc.file.OldPath != "" && isInfraPath(fc.file.OldPath)) {
				return true, 1
			}
			return false, 0
		},
	},
	{
		ID:       "deps-out-of-step",
		Label:    "Dependencies out of step",
		Severity: SeverityWarn,
		Match: func(fc *flagContext) (bool, int) {
			base := filepath.Base(fc.file.Path)
			locks := manifestToLocks[base]
			if len(locks) == 0 || fc.file.Status == diff.StatusDeleted {
				return false, 0
			}
			if fc.noLock && base != "go.mod" {
				return false, 0
			}
			dir := filepath.Dir(fc.file.Path)
			for _, changed := range fc.changedLocks {
				lockDir := filepath.Dir(changed)
				if !contains(locks, filepath.Base(changed)) {
					continue
				}
				// Workspaces keep one lock file at their root; Go modules never share one.
				if lockDir == dir || (base != "go.mod" && (lockDir == "." || strings.HasPrefix(dir, lockDir+"/"))) {
					return false, 0
				}
			}
			return changedDependency(fc.file, base)
		},
	},
	{
		ID:       "whitespace-only",
		Label:    "Whitespace only",
		Severity: SeverityInfo,
		Match: func(fc *flagContext) (bool, int) {
			return fc.file.WhitespaceOnly, 1
		},
	},
}

func findAddedLine(f *diff.FileEntry, pred func(string) bool) (bool, int) {
	for _, h := range f.Hunks {
		for _, ln := range h.Lines {
			if ln.Kind == diff.LineAdd && pred(ln.Text) {
				return true, ln.NewNum
			}
		}
	}
	return false, 0
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// isEnvFile reports whether base names a dotenv file with real values, not a checked-in template.
func isEnvFile(base string) bool {
	if base != ".env" && !strings.HasPrefix(base, ".env.") {
		return false
	}
	switch filepath.Ext(base) {
	case ".example", ".sample", ".template", ".dist":
		return false
	}
	return true
}

// hasSuspiciousHidden reports hidden characters in s, except where they are ordinary text:
// a byte order mark at the start of the file, and joiners inside emoji or in scripts that need them.
func hasSuspiciousHidden(s string, firstLine bool) bool {
	if firstLine {
		s = strings.TrimPrefix(s, "\uFEFF")
	}
	prev := rune(0)
	for i, r := range s {
		if IsHiddenRune(r) {
			if r != 0x200C && r != 0x200D {
				return true
			}
			next, _ := utf8.DecodeRuneInString(s[i+utf8.RuneLen(r):])
			emoji := r == 0x200D && isEmojiPart(prev) && isEmojiPart(next)
			script := unicode.In(prev, joinerScripts...) && !IsHiddenRune(next)
			if !emoji && !script {
				return true
			}
		}
		prev = r
	}
	return false
}

func isEmojiPart(r rune) bool {
	return r == 0xFE0F || (r >= 0x1F3FB && r <= 0x1F3FF) || (r > 0x2000 && unicode.Is(unicode.So, r))
}

// joinerScripts lists the scripts whose normal spelling uses ZWJ and ZWNJ.
var joinerScripts = []*unicode.RangeTable{
	unicode.Arabic, unicode.Syriac, unicode.Devanagari, unicode.Bengali, unicode.Gurmukhi, unicode.Gujarati,
	unicode.Oriya, unicode.Tamil, unicode.Telugu, unicode.Kannada, unicode.Malayalam, unicode.Sinhala,
	unicode.Khmer, unicode.Myanmar, unicode.Mongolian,
}

func isDockerfile(base string) bool {
	lower := strings.ToLower(base)
	return lower == "dockerfile" || strings.HasPrefix(lower, "dockerfile.") || strings.HasSuffix(lower, ".dockerfile")
}

func isInfraPath(p string) bool {
	slash := "/" + filepath.ToSlash(p)
	base := filepath.Base(slash)
	return containsAny(slash, "/.github/workflows/", "/.github/actions/", "/.circleci/", "/migrations/") ||
		strings.HasSuffix(slash, ".tf") || strings.HasSuffix(slash, ".tfvars") ||
		base == ".gitlab-ci.yml" || base == "Jenkinsfile" || isDockerfile(base)
}

// changedDependency reports whether the loaded patch of a manifest adds, removes or changes a dependency.
// Reordering, moving between sections and edits to scripts or tool settings do not count.
func changedDependency(f *diff.FileEntry, base string) (bool, int) {
	count := make(map[string]int)
	lineOf := make(map[string]int)
	for _, h := range f.Hunks {
		for _, ln := range h.Lines {
			if ln.Kind == diff.LineContext {
				continue
			}
			tok := dependencyToken(ln.Text, base)
			if tok == "" {
				continue
			}
			if ln.Kind == diff.LineAdd {
				count[tok]++
				lineOf[tok] = ln.NewNum
			} else {
				count[tok]--
				if lineOf[tok] == 0 {
					lineOf[tok] = ln.OldNum
				}
			}
		}
	}
	first := 0
	for tok, n := range count {
		if n != 0 && (first == 0 || lineOf[tok] < first) {
			first = max(lineOf[tok], 1)
		}
	}
	return first > 0, first
}

// dependencyToken returns the normalized dependency declared on a manifest line, or "".
func dependencyToken(line, base string) string {
	line = strings.TrimSpace(line)
	switch base {
	case "go.mod":
		line, _, _ = strings.Cut(line, "//")
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "require "))
		if !reDepGoMod.MatchString(line) || strings.HasPrefix(line, "retract ") {
			return ""
		}
		return line
	case "package.json":
		m := reDepNPM.FindStringSubmatch(line)
		if m == nil {
			return ""
		}
		switch m[1] {
		case "version", "name", "description", "homepage", "url", "license", "node", "npm", "port":
			return ""
		}
		return strings.TrimSuffix(line, ",")
	default:
		if reDepPEP.MatchString(line) {
			return strings.TrimSuffix(line, ",")
		}
		m := reDepTOML.FindStringSubmatch(line)
		if m == nil {
			return ""
		}
		switch m[1] {
		case "version", "edition", "rust-version", "resolver", "readme", "license", "python_version", "target-version", "opt-level":
			return ""
		}
		return line
	}
}

func isTestFuncLine(s string) bool {
	return reTestFuncGo.MatchString(s) ||
		reTestFuncPy.MatchString(s) ||
		reTestFuncJS.MatchString(s) ||
		reTestFuncRust.MatchString(s) ||
		reTestFuncJava.MatchString(s)
}

var lockFileNames = map[string]bool{
	"package-lock.json":   true,
	"pnpm-lock.yaml":      true,
	"yarn.lock":           true,
	"poetry.lock":         true,
	"uv.lock":             true,
	"Cargo.lock":          true,
	"go.sum":              true,
	".terraform.lock.hcl": true,
	"bun.lock":            true,
	"bun.lockb":           true,
	"npm-shrinkwrap.json": true,
	"deno.lock":           true,
	"Pipfile.lock":        true,
	"pdm.lock":            true,
	"go.work.sum":         true,
	"composer.lock":       true,
	"Gemfile.lock":        true,
	"flake.lock":          true,
	"mix.lock":            true,
	"pubspec.lock":        true,
	"Podfile.lock":        true,
	"packages.lock.json":  true,
}

var manifestToLocks = map[string][]string{
	"package.json":   {"package-lock.json", "pnpm-lock.yaml", "yarn.lock", "bun.lock", "bun.lockb", "npm-shrinkwrap.json"},
	"pyproject.toml": {"poetry.lock", "uv.lock", "pdm.lock"},
	"Cargo.toml":     {"Cargo.lock"},
	"go.mod":         {"go.sum"},
}

func isLockOrGeneratedPath(p string) bool {
	slash := filepath.ToSlash(p)
	base := filepath.Base(slash)
	if lockFileNames[base] {
		return true
	}
	lower := strings.ToLower(slash)
	for _, suffix := range []string{".min.js", ".min.css", ".map", ".snap"} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	parts := strings.Split(slash, "/")
	for _, part := range parts[:len(parts)-1] {
		switch part {
		case "dist", "build", "vendor", "__generated__":
			return true
		}
	}
	return false
}

func isGeneratedLine(s string) bool {
	return strings.Contains(s, "Code generated") || strings.Contains(s, "@generated")
}

func hasGeneratedHeader(f *diff.FileEntry) bool {
	for _, h := range f.Hunks {
		for _, ln := range h.Lines {
			if ln.Kind == diff.LineDel {
				continue
			}
			if ln.NewNum > 5 {
				return false
			}
			if ln.NewNum > 0 && isGeneratedLine(ln.Text) {
				return true
			}
		}
	}
	return false
}

func isTestPath(p string) bool {
	slash := filepath.ToSlash(p)
	name := filepath.Base(slash)
	slash = strings.ToLower(slash)
	base := filepath.Base(slash)
	if strings.HasPrefix(slash, "tests/") || strings.Contains(slash, "/tests/") ||
		strings.HasPrefix(slash, "test/") || strings.Contains(slash, "/test/") ||
		strings.Contains(slash, "/__tests__/") || strings.HasPrefix(slash, "__tests__/") {
		return true
	}
	stem, ext, _ := strings.Cut(name, ".")
	switch strings.ToLower(ext) {
	case "java", "kt", "cs", "swift", "scala", "groovy", "php":
		if strings.HasSuffix(stem, "Test") || strings.HasSuffix(stem, "Tests") {
			return true
		}
	case "rb", "exs", "dart", "cc", "cpp", "rs":
		if strings.HasSuffix(stem, "_test") || strings.HasSuffix(stem, "_spec") {
			return true
		}
	}
	return strings.HasSuffix(base, "_test.go") ||
		strings.HasPrefix(base, "test_") ||
		strings.HasSuffix(base, "_test.py") ||
		strings.Contains(base, ".test.") ||
		strings.Contains(base, ".spec.")
}

func isDocsPath(p string) bool {
	slash := filepath.ToSlash(p)
	lower := strings.ToLower(slash)
	base := filepath.Base(lower)
	if strings.HasPrefix(lower, "docs/") || strings.Contains(lower, "/docs/") {
		return true
	}
	for _, ext := range []string{".md", ".mdx", ".rst", ".txt", ".adoc"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return base == "license" || base == "changelog" || base == "readme"
}

func isConfigPath(p string) bool {
	slash := filepath.ToSlash(p)
	lower := strings.ToLower(slash)
	base := filepath.Base(lower)
	if strings.HasPrefix(lower, ".github/") || strings.Contains(lower, "/.github/") ||
		strings.HasPrefix(lower, "migrations/") || strings.Contains(lower, "/migrations/") ||
		isDockerfile(base) || base == "cmakelists.txt" ||
		(strings.HasPrefix(base, "requirements") && strings.HasSuffix(base, ".txt")) || strings.HasPrefix(base, ".env") ||
		base == "makefile" || base == "justfile" || base == "go.mod" ||
		base == "package.json" || base == "pyproject.toml" || base == "cargo.toml" {
		return true
	}
	for _, ext := range []string{".yaml", ".yml", ".toml", ".json", ".ini", ".cfg", ".tf", ".tfvars", ".hcl", ".nix", ".conf", ".service", ".desktop"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

// CheckLinguistGenerated runs `git check-attr linguist-generated -z --stdin` in one batch.
// The result holds true for files marked generated and false for files explicitly marked not generated.
func CheckLinguistGenerated(ctx context.Context, runDir string, files []*diff.FileEntry) map[string]bool {
	out := make(map[string]bool)
	if runDir == "" || len(files) == 0 {
		return out
	}
	var stdin bytes.Buffer
	for _, f := range files {
		stdin.WriteString(f.Path)
		stdin.WriteByte(0)
	}
	res, err := gitx.RunStdin(ctx, runDir, stdin.Bytes(), "check-attr", "linguist-generated", "-z", "--stdin")
	if err != nil {
		return out
	}
	parts := bytes.Split(res, []byte{0})
	// Triplets: <path>\0<attr>\0<value>\0
	for i := 0; i+2 < len(parts); i += 3 {
		p := string(parts[i])
		val := string(parts[i+2])
		switch val {
		case "set", "true":
			out[p] = true
		case "unset", "false":
			out[p] = false
		}
	}
	return out
}

// Analyze classifies, sorts in reading order, detects noise, computes viewed hashes, and runs flag rules.
func Analyze(ctx context.Context, res *diff.DiffResult, checkGitAttrs bool) []*FileReview {
	if res == nil || len(res.Files) == 0 {
		return nil
	}
	changedLocks := make([]string, 0, 4)
	for _, f := range res.Files {
		if lockFileNames[filepath.Base(f.Path)] {
			changedLocks = append(changedLocks, f.Path)
		}
	}

	// These each run at most a few git processes for all files together.
	var attrGen, noLock map[string]bool
	var headGen map[*diff.FileEntry]bool
	var newIDs map[*diff.FileEntry]string
	var wg sync.WaitGroup
	if checkGitAttrs {
		wg.Go(func() { attrGen = CheckLinguistGenerated(ctx, res.RunDir, res.Files) })
	}
	wg.Go(func() { headGen = findGeneratedHeaders(ctx, res) })
	wg.Go(func() { noLock = findManifestsWithoutLock(ctx, res) })
	// Writes NewSHA and NewMode, but only for a working tree diff, where the functions above do not read them.
	wg.Go(func() { newIDs = fillWorktreeIDs(ctx, res) })
	wg.Wait()

	reviews := make([]*FileReview, 0, len(res.Files))
	for _, f := range res.Files {
		fr := &FileReview{
			File:    f,
			Large:   f.TotalChanged > diff.LargeDiffLimit,
			attrGen: attrGen[f.Path],
			newID:   newIDs[f],
			noLock:  noLock[f.Path],
		}
		_, fr.attrSet = attrGen[f.Path]
		fr.ContentHash = contentHash(f, fr.newID)
		fr.Generated = isLockOrGeneratedPath(f.Path) || headGen[f] || hasGeneratedHeader(f)
		if fr.attrSet {
			fr.Generated = fr.attrGen // .gitattributes has the last word
		}
		switch {
		case f.Conflicted:
			fr.Group = GroupConflicted
		case fr.Generated:
			fr.Group = GroupGenerated
		case isTestPath(f.Path):
			fr.Group = GroupTests
		case isConfigPath(f.Path):
			fr.Group = GroupConfig
		case isDocsPath(f.Path):
			fr.Group = GroupDocs
		default:
			fr.Group = GroupSource
		}
		fr.CollapseDef = fr.Generated || fr.Large
		fr.Flags = runFlagRules(fr, changedLocks)
		reviews = append(reviews, fr)
	}

	sort.SliceStable(reviews, func(i, j int) bool {
		if reviews[i].Group != reviews[j].Group {
			return reviews[i].Group < reviews[j].Group
		}
		return reviews[i].File.Path < reviews[j].File.Path
	})
	return reviews
}

// RecomputeFlags refreshes flags and generated header status for one file after lazy patch load.
// It is called once per file, so it must not do work proportional to allFiles for ordinary files.
func RecomputeFlags(fr *FileReview, allFiles []*FileReview) {
	if !fr.Generated && !fr.attrSet && hasGeneratedHeader(fr.File) {
		fr.Generated = true
		fr.CollapseDef = true
	}
	fr.ContentHash = contentHash(fr.File, fr.newID)
	var changedLocks []string
	if _, ok := manifestToLocks[filepath.Base(fr.File.Path)]; ok {
		for _, other := range allFiles {
			if lockFileNames[filepath.Base(other.File.Path)] {
				changedLocks = append(changedLocks, other.File.Path)
			}
		}
	}
	fr.Flags = runFlagRules(fr, changedLocks)
}

func runFlagRules(fr *FileReview, changedLocks []string) []Flag {
	fc := &flagContext{file: fr.File, changedLocks: changedLocks, noLock: fr.noLock}
	var flags []Flag
	for _, rule := range FlagRules {
		if ok, line := rule.Match(fc); ok {
			flags = append(flags, Flag{
				RuleID:   rule.ID,
				Label:    rule.Label,
				Severity: rule.Severity,
				Line:     line,
			})
		}
	}
	return flags
}

// findManifestsWithoutLock returns the changed manifests for which no lock file exists in the same
// directory or, for workspaces, above it. Such projects do not commit a lock file at all.
func findManifestsWithoutLock(ctx context.Context, res *diff.DiffResult) map[string]bool {
	if res.RunDir == "" {
		return nil
	}
	candidates := make(map[string][]string) // manifest -> possible lock paths
	var all []string
	seen := make(map[string]bool)
	for _, f := range res.Files {
		base := filepath.Base(f.Path)
		locks := manifestToLocks[base]
		if len(locks) == 0 || base == "go.mod" {
			continue
		}
		for dir := filepath.Dir(f.Path); ; dir = filepath.Dir(dir) {
			for _, lock := range locks {
				p := filepath.Join(dir, lock)
				candidates[f.Path] = append(candidates[f.Path], p)
				if !seen[p] {
					seen[p] = true
					all = append(all, p)
				}
			}
			if dir == "." || dir == "/" {
				break
			}
		}
	}
	if len(all) == 0 {
		return nil
	}

	exists := make(map[string]bool)
	if res.Target == "" {
		// Not a plain stat: an ignored lock file can never show up as changed.
		const batch = 1000
		for start := 0; start < len(all); start += batch {
			args := append([]string{"ls-files", "-z", "--cached", "--others", "--exclude-standard", "--"}, all[start:min(start+batch, len(all))]...)
			out, err := gitx.Run(ctx, res.RunDir, args...)
			if err != nil {
				return nil
			}
			for _, p := range strings.Split(string(out), "\x00") {
				exists[p] = true
			}
		}
	} else {
		var stdin bytes.Buffer
		var asked []string
		for _, p := range all {
			if !strings.Contains(p, "\n") {
				asked = append(asked, p)
				stdin.WriteString(res.Target + ":" + p + "\n")
			}
		}
		out, err := gitx.RunStdin(ctx, res.RunDir, stdin.Bytes(), "cat-file", "--batch-check=%(objecttype)")
		if err != nil {
			return nil
		}
		lines := strings.Split(string(out), "\n")
		for i, p := range asked {
			exists[p] = i < len(lines) && lines[i] == "blob"
		}
	}

	none := make(map[string]bool)
	for manifest, locks := range candidates {
		found := false
		for _, p := range locks {
			found = found || exists[p]
		}
		none[manifest] = !found
	}
	return none
}
