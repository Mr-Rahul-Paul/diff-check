package review

import (
	"context"
	"strings"
	"testing"

	"diffdeck/internal/diff"
)

func hasFlag(fr *FileReview, ruleID string) bool {
	for _, fl := range fr.Flags {
		if fl.RuleID == ruleID {
			return true
		}
	}
	return false
}

func fileWithAdded(path string, status diff.FileStatus, added ...string) *diff.FileEntry {
	lines := make([]diff.Line, len(added))
	for i, s := range added {
		lines[i] = diff.Line{Kind: diff.LineAdd, NewNum: i + 1, Text: s}
	}
	return &diff.FileEntry{
		Path:   path,
		Status: status,
		Added:  len(added),
		Hunks:  []diff.Hunk{{NewStart: 1, NewCount: len(added), Lines: lines}},
	}
}

func TestEveryFlagRuleMatchAndNoMatch(t *testing.T) {
	cases := []struct {
		ruleID  string
		match   []*diff.FileEntry
		noMatch []*diff.FileEntry
	}{
		{
			ruleID:  "conflict-marker",
			match:   []*diff.FileEntry{fileWithAdded("a.go", diff.StatusModified, "<<<<<<< HEAD")},
			noMatch: []*diff.FileEntry{fileWithAdded("a.go", diff.StatusModified, "x := a << 2")},
		},
		{
			ruleID: "possible-secret",
			match: []*diff.FileEntry{
				fileWithAdded("cfg.py", diff.StatusModified, "KEY = 'AKIA"+"IOSFODNN7EXAMPLE'"),
				fileWithAdded(".env", diff.StatusUntracked, "FOO=bar"),
			},
			noMatch: []*diff.FileEntry{
				fileWithAdded(".env.example", diff.StatusAdded, "FOO=changeme"),
				fileWithAdded("cfg.py", diff.StatusModified, "KEY = os.getenv('API_KEY')"),
			},
		},
		{
			ruleID:  "hidden-chars",
			match:   []*diff.FileEntry{fileWithAdded("a.go", diff.StatusModified, "ok\u202Eevil")},
			noMatch: []*diff.FileEntry{fileWithAdded("a.go", diff.StatusModified, "plain ascii text")},
		},
		{
			ruleID: "tests-removed",
			match: []*diff.FileEntry{
				{Path: "pkg/foo_test.go", Status: diff.StatusDeleted},
				{
					Path: "pkg/bar_test.go", Status: diff.StatusModified,
					Hunks: []diff.Hunk{{Lines: []diff.Line{
						{Kind: diff.LineDel, OldNum: 5, Text: "func TestOne(t *testing.T) {"},
					}}},
				},
			},
			noMatch: []*diff.FileEntry{
				{
					Path: "pkg/bar_test.go", Status: diff.StatusModified,
					Hunks: []diff.Hunk{{Lines: []diff.Line{
						{Kind: diff.LineDel, OldNum: 5, Text: "func TestOne(t *testing.T) {"},
						{Kind: diff.LineAdd, NewNum: 5, Text: "func TestOneRenamed(t *testing.T) {"},
					}}},
				},
			},
		},
		{
			ruleID:  "test-skipped",
			match:   []*diff.FileEntry{fileWithAdded("a_test.go", diff.StatusModified, "    t.Skip(\"flaky\")")},
			noMatch: []*diff.FileEntry{fileWithAdded("a_test.go", diff.StatusModified, "    t.Log(\"running\")")},
		},
		{
			ruleID:  "check-silenced",
			match:   []*diff.FileEntry{fileWithAdded("a.py", diff.StatusModified, "x = 1  # noqa: F401")},
			noMatch: []*diff.FileEntry{fileWithAdded("a.py", diff.StatusModified, "x = 1  # normal comment")},
		},
		{
			ruleID:  "debug-leftover",
			match:   []*diff.FileEntry{fileWithAdded("a.js", diff.StatusModified, "console.log(data)")},
			noMatch: []*diff.FileEntry{fileWithAdded("a.js", diff.StatusModified, "logger.info(data)")},
		},
		{
			ruleID:  "infra-or-ci",
			match:   []*diff.FileEntry{fileWithAdded(".github/workflows/ci.yml", diff.StatusModified, "on: push")},
			noMatch: []*diff.FileEntry{fileWithAdded("src/app.go", diff.StatusModified, "package main")},
		},
		{
			ruleID: "deps-out-of-step",
			match:  []*diff.FileEntry{fileWithAdded("go.mod", diff.StatusModified, "require example.com/x v1.0.0")},
			noMatch: []*diff.FileEntry{
				fileWithAdded("go.mod", diff.StatusModified, "require example.com/x v1.0.0"),
				fileWithAdded("go.sum", diff.StatusModified, "example.com/x v1.0.0 h1:..."),
			},
		},
		{
			ruleID:  "whitespace-only",
			match:   []*diff.FileEntry{{Path: "ws.go", Status: diff.StatusModified, WhitespaceOnly: true, Added: 1, Removed: 1}},
			noMatch: []*diff.FileEntry{{Path: "ws.go", Status: diff.StatusModified, WhitespaceOnly: false, Added: 1, Removed: 1}},
		},
	}

	if len(cases) != len(FlagRules) {
		t.Fatalf("test cases (%d) do not cover all FlagRules (%d)", len(cases), len(FlagRules))
	}

	for _, tc := range cases {
		t.Run(tc.ruleID, func(t *testing.T) {
			if tc.ruleID == "deps-out-of-step" {
				// Match: only go.mod changed.
				r1 := Analyze(context.Background(), &diff.DiffResult{Files: tc.match}, false)
				if !hasFlag(r1[0], tc.ruleID) {
					t.Errorf("expected %s to match", tc.ruleID)
				}
				// NoMatch: go.mod + go.sum both changed.
				r2 := Analyze(context.Background(), &diff.DiffResult{Files: tc.noMatch}, false)
				for _, fr := range r2 {
					if hasFlag(fr, tc.ruleID) {
						t.Errorf("expected %s not to match when lockfile also changed", tc.ruleID)
					}
				}
				return
			}
			for _, f := range tc.match {
				revs := Analyze(context.Background(), &diff.DiffResult{Files: []*diff.FileEntry{f}}, false)
				if !hasFlag(revs[0], tc.ruleID) {
					t.Errorf("expected %s to match %+v", tc.ruleID, f.Path)
				}
			}
			for _, f := range tc.noMatch {
				revs := Analyze(context.Background(), &diff.DiffResult{Files: []*diff.FileEntry{f}}, false)
				if hasFlag(revs[0], tc.ruleID) {
					t.Errorf("expected %s NOT to match %+v", tc.ruleID, f.Path)
				}
			}
		})
	}
}

func TestSanitizeAndOrdering(t *testing.T) {
	got := SanitizeDisplay("a\u202Eb\u200Bc\x07d")
	if !strings.Contains(got, "<RLO>") || !strings.Contains(got, "<ZWSP>") || !strings.Contains(got, "<0x07>") {
		t.Fatalf("unexpected sanitize result: %q", got)
	}

	res := &diff.DiffResult{
		Files: []*diff.FileEntry{
			{Path: "go.sum", Status: diff.StatusModified},
			{Path: "README.md", Status: diff.StatusModified},
			{Path: "config.yaml", Status: diff.StatusModified},
			{Path: "app_test.go", Status: diff.StatusModified},
			{Path: "app.go", Status: diff.StatusModified},
			{Path: "conflict.go", Status: diff.StatusModified, Conflicted: true},
		},
	}
	revs := Analyze(context.Background(), res, false)
	want := []string{"conflict.go", "app.go", "app_test.go", "config.yaml", "README.md", "go.sum"}
	for i, w := range want {
		if revs[i].File.Path != w {
			t.Errorf("index %d: got %s, want %s", i, revs[i].File.Path, w)
		}
	}
	if !revs[5].CollapseDef {
		t.Errorf("expected go.sum collapsed by default")
	}
}
