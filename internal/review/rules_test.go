package review

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"diffdeck/internal/diff"
)

func flagsOf(files ...*diff.FileEntry) map[string]map[string]int {
	out := map[string]map[string]int{}
	for _, fr := range Analyze(context.Background(), &diff.DiffResult{Files: files}, false) {
		m := map[string]int{}
		for _, fl := range fr.Flags {
			m[fl.RuleID] = fl.Line
		}
		out[fr.File.Path] = m
	}
	return out
}

func TestLineRules(t *testing.T) {
	tok := strings.Repeat("aB3", 12)
	cases := []struct {
		rule, path, line string
		want             bool
	}{
		{"possible-secret", "a.py", "k = 'gh" + "p_" + tok + "'", true},
		{"possible-secret", "a.py", "k = 'gh" + "s_" + tok + "'", true},
		{"possible-secret", "a.py", "k = 'github" + "_pat_" + tok + "'", true},
		{"possible-secret", "a.py", "k = 'xox" + "b-1234567890-abc'", true},
		{"possible-secret", "a.py", "AS" + "IAIOSFODNN7EXAMPLE", true},
		{"possible-secret", "a.asc", "-----BEGIN PGP PRIVATE KEY" + " BLOCK-----", true},
		{"possible-secret", "a.py", `re.compile("ghp_[A-Za-z0-9]+")`, false},
		{"possible-secret", "a.py", "if t.startswith('xoxb-'):", false},
		{"possible-secret", "yarn.lock", "sha512-xAK" + "IAIOSFODNN7EXAMPLEabc", false},

		{"hidden-chars", "a.js", "const x\u3164 = 1", true},
		{"hidden-chars", "a.md", "hi\U000E0041\U000E0042", true},
		{"hidden-chars", "a.js", "a\u200Db", true},
		{"hidden-chars", "a.cs", "\uFEFFusing System;", false},
		{"hidden-chars", "a.cs", "using\uFEFF System;", true},
		{"hidden-chars", "a.md", "family 👨\u200D👩\u200D👧 and ❤\uFE0F\u200D🔥", false},
		{"hidden-chars", "a.txt", "می\u200Cخواهم", false},

		{"test-skipped", "models.py", `qs = User.objects.only("id")`, false},
		{"test-skipped", "Page.cs", "var p = list.Skip(10);", false},
		{"test-skipped", "Page.cs", "var p = t.Skip(10);", false},
		{"test-skipped", "ml.py", "model.fit(X)", false},
		{"test-skipped", "a_test.go", "\tt.Skipf(\"x\")", true},
		{"test-skipped", "a_test.go", "\tt.SkipNow()", true},
		{"test-skipped", "a.test.ts", "describe.only('x', () => {", true},
		{"test-skipped", "a.test.ts", "  xit('x', () => {", true},
		{"test-skipped", "test_a.py", "    pytest.skip('x')", true},

		{"check-silenced", "a.py", "import x  #noqa", true},
		{"check-silenced", "a.py", "x = y  # type:ignore[attr]", true},
		{"check-silenced", "a.go", "x() // nolint:errcheck", true},
		{"check-silenced", "a.ts", "// @ts-expect-error", true},
		{"check-silenced", "a.py", "# noqamole", false},

		{"debug-leftover", "a.js", "  if (x) debugger;", true},
		{"debug-leftover", "a.js", "debugger", true},
		{"debug-leftover", "a.go", "// attach a debugger", false},
		{"debug-leftover", "a.js", "const debuggerPort = 9229", false},
		{"debug-leftover", "README.md", "console.log(result)", false},
		{"debug-leftover", "a.c", "gdb_set_breakpoint()", false},
	}
	for _, tc := range cases {
		line, got := flagsOf(fileWithAdded(tc.path, diff.StatusModified, tc.line))[tc.path][tc.rule]
		if got != tc.want || (got && line != 1) {
			t.Errorf("%s on %s %q: got %v line %d, want %v", tc.rule, tc.path, tc.line, got, line, tc.want)
		}
	}
}

func del(path string, lines ...string) *diff.FileEntry {
	f := &diff.FileEntry{Path: path, Status: diff.StatusModified, Hunks: []diff.Hunk{{}}}
	for i, s := range lines {
		f.Hunks[0].Lines = append(f.Hunks[0].Lines, diff.Line{Kind: diff.LineDel, OldNum: i + 1, Text: s})
	}
	return f
}

func changed(path, before, after string) *diff.FileEntry {
	f := del(path, before)
	f.Hunks[0].Lines = append(f.Hunks[0].Lines, diff.Line{Kind: diff.LineAdd, NewNum: 1, Text: after})
	return f
}

func TestFileRules(t *testing.T) {
	cases := []struct {
		name, rule string
		want       bool
		file       *diff.FileEntry
		others     []*diff.FileEntry
	}{
		{"env.local.example", "possible-secret", false, fileWithAdded(".env.local.example", diff.StatusAdded, "A=b"), nil},
		{"env.local", "possible-secret", true, fileWithAdded(".env.local", diff.StatusAdded, "A=b"), nil},
		{"template renamed to env", "possible-secret", true, &diff.FileEntry{Path: ".env", OldPath: ".env.example", Status: diff.StatusRenamed}, nil},
		{"bidi file name", "hidden-chars", true, &diff.FileEntry{Path: "a\u202Egnp.js", Status: diff.StatusAdded}, nil},

		{"fixture deleted", "tests-removed", false, &diff.FileEntry{Path: "tests/data/a.json", Status: diff.StatusDeleted}, nil},
		{"rust inline test", "tests-removed", true, del("src/lib.rs", "    #[test]"), nil},
		{"tokio test", "tests-removed", true, del("src/lib.rs", "    #[tokio::test]"), nil},
		{"java test", "tests-removed", true, del("src/FooTest.java", "  @Test"), nil},
		{"js test skipped, not removed", "tests-removed", false, changed("a.test.js", "it('x', () => {", "it.skip('x', () => {"), nil},
		{"js each", "tests-removed", true, del("a.test.js", "it.each([1])('x', () => {"), nil},

		{"workflow moved away", "infra-or-ci", true, &diff.FileEntry{Path: "old/ci.yml", OldPath: ".github/workflows/ci.yml", Status: diff.StatusRenamed}, nil},
		{"parser is no Dockerfile", "infra-or-ci", false, fileWithAdded("DockerfileParser.go", diff.StatusModified, "x"), nil},
		{"suffix Dockerfile", "infra-or-ci", true, fileWithAdded("api.Dockerfile", diff.StatusModified, "x"), nil},

		{"npm dependency", "deps-out-of-step", true, changed("package.json", `"a": "^1.0.0",`, `"a": "^2.0.0",`), nil},
		{"npm script", "deps-out-of-step", false, changed("package.json", `"test": "jest",`, `"test": "vitest",`), nil},
		{"npm version", "deps-out-of-step", false, changed("package.json", `"version": "1.0.0",`, `"version": "1.0.1",`), nil},
		{"npm trailing comma", "deps-out-of-step", false, changed("package.json", `"a": "^1.0.0"`, `"a": "^1.0.0",`), nil},
		{"workspace lock at the root", "deps-out-of-step", false, changed("packages/a/package.json", `"a": "1.0.0"`, `"a": "2.0.0"`),
			[]*diff.FileEntry{{Path: "pnpm-lock.yaml", Status: diff.StatusModified}}},
		{"lock of a sibling", "deps-out-of-step", true, changed("ab/package.json", `"a": "1.0.0"`, `"a": "2.0.0"`),
			[]*diff.FileEntry{{Path: "a/yarn.lock", Status: diff.StatusModified}}},
		{"bun", "deps-out-of-step", false, changed("package.json", `"a": "1.0.0"`, `"a": "2.0.0"`),
			[]*diff.FileEntry{{Path: "bun.lock", Status: diff.StatusModified}}},
		{"go version", "deps-out-of-step", false, changed("go.mod", "go 1.22", "go 1.23"), nil},
		{"go indirect comment", "deps-out-of-step", false, changed("go.mod", "\tex.com/a v1.0.0 // indirect", "require ex.com/a v1.0.0"), nil},
		{"go nested module", "deps-out-of-step", true, changed("tools/go.mod", "\tex.com/a v1.0.0", "\tex.com/a v1.1.0"),
			[]*diff.FileEntry{{Path: "go.sum", Status: diff.StatusModified}}},
		{"manifest deleted", "deps-out-of-step", false, &diff.FileEntry{Path: "package.json", Status: diff.StatusDeleted}, nil},
		{"pyproject tool config", "deps-out-of-step", false, changed("pyproject.toml", "line-length = 88", "line-length = 100"), nil},
		{"pyproject dependency", "deps-out-of-step", true, changed("pyproject.toml", `  "requests>=2.0",`, `  "requests>=2.1",`), nil},
		{"cargo dependency", "deps-out-of-step", true, changed("Cargo.toml", `serde = "1.0"`, `serde = { version = "1.1" }`), nil},
	}
	for _, tc := range cases {
		_, got := flagsOf(append([]*diff.FileEntry{tc.file}, tc.others...)...)[tc.file.Path][tc.rule]
		if got != tc.want {
			t.Errorf("%s: %s = %v, want %v", tc.name, tc.rule, got, tc.want)
		}
	}
}

func TestDependencyRuleNeedsALockFile(t *testing.T) {
	dir := newRepo(t, map[string]string{
		"lib/package.json": "{\n\"a\": \"1.0.0\"\n}\n",
		"ws/yarn.lock":     "x\n", "ws/p/package.json": "{\n\"a\": \"1.0.0\"\n}\n",
	})
	write(t, dir, "lib/package.json", "{\n\"a\": \"2.0.0\"\n}\n")
	write(t, dir, "ws/p/package.json", "{\n\"a\": \"2.0.0\"\n}\n")
	check := func(scope diff.Scope) {
		t.Helper()
		res, m, revs := analyze(t, dir, scope)
		loadAll(t, res, revs)
		if hasFlag(m["lib/package.json"], "deps-out-of-step") {
			t.Errorf("%s: flagged a project without a lock file", scope)
		}
		if !hasFlag(m["ws/p/package.json"], "deps-out-of-step") {
			t.Errorf("%s: missed a stale workspace lock", scope)
		}
	}
	check(diff.ScopeAll)
	commitAll(t, dir)
	check(diff.ScopeCommitted)
}

func TestGeneratedDetection(t *testing.T) {
	body := strings.Repeat("line\n", 50)
	gen := "// Code generated by x. DO NOT EDIT.\n" + body
	dir := newRepo(t, map[string]string{
		"gen.go": gen + "end\n", "src.go": body + "// @generated\n", "vendor/own.go": "a\n", "marked.go": "a\n",
		".gitattributes": "vendor/own.go -linguist-generated\nmarked.go linguist-generated\n",
	})
	write(t, dir, "gen.go", gen+"END\n") // hunk far away from the header
	write(t, dir, "src.go", body+"// @generated!\n")
	write(t, dir, "vendor/own.go", "b\n")
	write(t, dir, "marked.go", "b\n")
	want := map[string]bool{"gen.go": true, "src.go": false, "vendor/own.go": false, "marked.go": true}
	check := func(scope diff.Scope) {
		t.Helper()
		res, m, revs := analyze(t, dir, scope)
		for step := range 2 {
			for p, g := range want {
				if m[p].Generated != g || m[p].CollapseDef != g || (m[p].Group == GroupGenerated) != g {
					t.Errorf("%s step %d: %s generated=%v group=%s, want generated=%v", scope, step, p, m[p].Generated, m[p].Group.Label(), g)
				}
			}
			loadAll(t, res, revs)
		}
	}
	check(diff.ScopeAll)
	commitAll(t, dir)
	check(diff.ScopeCommitted)
}

func TestGroups(t *testing.T) {
	want := map[string]FileGroup{
		"requirements-dev.txt": GroupConfig, "CMakeLists.txt": GroupConfig, "notes.txt": GroupDocs,
		"dockerfile_parser.go": GroupSource, "Dockerfile.dev": GroupConfig, "bun.lock": GroupGenerated,
		"Tests/AppTests/Foo.swift": GroupTests, "src/FooTest.java": GroupTests, "app/a_spec.rb": GroupTests,
		"src/Contest.java": GroupSource,
	}
	var files []*diff.FileEntry
	for p := range want {
		files = append(files, &diff.FileEntry{Path: p, Status: diff.StatusModified})
	}
	for _, fr := range Analyze(context.Background(), &diff.DiffResult{Files: files}, false) {
		if fr.Group != want[fr.File.Path] {
			t.Errorf("%s: group %s, want %s", fr.File.Path, fr.Group.Label(), want[fr.File.Path].Label())
		}
	}
}

func TestSanitizeInvisibles(t *testing.T) {
	got := SanitizeDisplay("a\tb\u0085\u2028\u2029\u3164\U000E0041\x1b[31m")
	want := "a\tb<0x85><LS><PS><U+3164><U+E0041><0x1B>[31m"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func syntheticRepo(b *testing.B, n, lines int) string {
	files := map[string]string{}
	for i := range n {
		files[fmt.Sprintf("pkg%d/file%d.go", i%40, i)] = strings.Repeat("\tif v := load(ctx, item); v != nil { // x\n", lines)
	}
	dir := newRepo(b, files)
	for i := range n {
		write(b, dir, fmt.Sprintf("pkg%d/file%d.go", i%40, i), strings.Repeat("\tif w := fetch(ctx, item); w != nil { // y\n", lines))
	}
	return dir
}

func benchReview(b *testing.B, n, lines int) {
	dir := syntheticRepo(b, n, lines)
	var idx, ana, load, rec, fpr float64
	for b.Loop() {
		t0 := b.Elapsed()
		res := compute(b, dir, diff.ScopeAll)
		t1 := b.Elapsed()
		revs := Analyze(context.Background(), res, true)
		t2 := b.Elapsed()
		if err := diff.LoadPatches(context.Background(), res, res.Files, 4, false); err != nil {
			b.Fatal(err)
		}
		t3 := b.Elapsed()
		for _, r := range revs {
			RecomputeFlags(r, revs)
		}
		t4 := b.Elapsed()
		fp(b, dir, dir)
		t5 := b.Elapsed()
		idx += (t1 - t0).Seconds()
		ana += (t2 - t1).Seconds()
		load += (t3 - t2).Seconds()
		rec += (t4 - t3).Seconds()
		fpr += (t5 - t4).Seconds()
	}
	for name, v := range map[string]float64{"index-ms": idx, "analyze-ms": ana, "patches-ms": load, "reflag-ms": rec, "fingerprint-ms": fpr} {
		b.ReportMetric(v*1000/float64(b.N), name)
	}
}

func BenchmarkReview50Files5000Lines(b *testing.B) { benchReview(b, 50, 50) }
func BenchmarkReview2000Files(b *testing.B)        { benchReview(b, 2000, 4) }
