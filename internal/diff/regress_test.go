package diff_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"diffdeck/internal/diff"
)

const plainMode = "100644"

// startFeat commits files on main and checks out branch feat, isolated from the user's git config.
func startFeat(t testing.TB, files map[string]string) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	gitTB(t, dir, "init", "-q", "-b", "main")
	gitTB(t, dir, "commit", "-q", "--allow-empty", "-m", "root")
	for p, c := range files {
		putFile(t, dir, p, c)
	}
	gitTB(t, dir, "add", "-A")
	gitTB(t, dir, "commit", "-q", "--allow-empty", "-m", "base")
	gitTB(t, dir, "checkout", "-q", "-b", "feat")
	return dir
}

func gitTB(t testing.TB, dir string, args ...string) string {
	t.Helper()
	out, err := gitCmd(dir, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func putFile(t testing.TB, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func request(t testing.TB, dir string, scope diff.Scope) diff.DiffRequest {
	t.Helper()
	return diff.DiffRequest{
		RepoPath: dir, WorktreePath: dir, BranchRef: "refs/heads/feat",
		MergeBase: gitTB(t, dir, "merge-base", "main", "feat"), Scope: scope, TabWidth: 4,
	}
}

func index(t testing.TB, dir string, scope diff.Scope) *diff.DiffResult {
	t.Helper()
	res, err := diff.Compute(context.Background(), request(t, dir, scope))
	if err != nil {
		t.Fatalf("Compute: %v", err)
	}
	return res
}

func load(t testing.TB, dir string, scope diff.Scope) *diff.DiffResult {
	t.Helper()
	res := index(t, dir, scope)
	if err := diff.LoadPatches(context.Background(), res, res.Files, 4, true); err != nil {
		t.Fatalf("LoadPatches: %v", err)
	}
	return res
}

func mustFind(t testing.TB, res *diff.DiffResult, path string) *diff.FileEntry {
	t.Helper()
	var found *diff.FileEntry
	for _, f := range res.Files {
		if f.Path == path {
			if found != nil {
				t.Fatalf("%q listed twice: %s and %s", path, found.Status, f.Status)
			}
			found = f
		}
	}
	if found == nil {
		t.Fatalf("%q missing from result", path)
	}
	return found
}

func countKinds(f *diff.FileEntry) (add, del int) {
	for _, h := range f.Hunks {
		for _, l := range h.Lines {
			switch l.Kind {
			case diff.LineAdd:
				add++
			case diff.LineDel:
				del++
			}
		}
	}
	return
}

// checkCounts verifies that loaded hunks agree with the index counts and their own headers.
func checkCounts(t testing.TB, res *diff.DiffResult) {
	t.Helper()
	for _, f := range res.Files {
		if f.Binary {
			continue
		}
		if a, d := countKinds(f); a != f.Added || d != f.Removed {
			t.Errorf("%q (%s): patch has +%d -%d, index says +%d -%d", f.Path, f.Status, a, d, f.Added, f.Removed)
		}
		for _, h := range f.Hunks {
			o, n := h.OldStart, h.NewStart
			for _, l := range h.Lines {
				if l.OldNum != 0 {
					if l.OldNum != o {
						t.Errorf("%q: old line %d, want %d", f.Path, l.OldNum, o)
					}
					o++
				}
				if l.NewNum != 0 {
					if l.NewNum != n {
						t.Errorf("%q: new line %d, want %d", f.Path, l.NewNum, n)
					}
					n++
				}
			}
			if o-h.OldStart != h.OldCount || n-h.NewStart != h.NewCount {
				t.Errorf("%q: hunk %q does not match its lines", f.Path, h.Header)
			}
		}
	}
}

func numbered(prefix string, n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "%s line %d\n", prefix, i)
	}
	return b.String()
}

func TestTypeChangeShowsBothSides(t *testing.T) {
	dir := startFeat(t, map[string]string{"ty": "l1\nl2\n", "other": "x\n"})
	os.Remove(filepath.Join(dir, "ty"))
	if err := os.Symlink("other", filepath.Join(dir, "ty")); err != nil {
		t.Fatal(err)
	}
	res := load(t, dir, diff.ScopeAll)
	f := mustFind(t, res, "ty")
	if !f.Symlink || f.Removed != 2 || f.Added != 1 {
		t.Fatalf("unexpected entry %+v", f)
	}
	checkCounts(t, res)
	if strings.Count(f.RawPatch, "diff --git ") != 2 {
		t.Fatalf("raw patch lost one side:\n%s", f.RawPatch)
	}
}

func TestConflictedOddFileName(t *testing.T) {
	names := []string{"two  spaces.txt", "tab\there.txt", " lead", "plain"}
	files := map[string]string{}
	for _, n := range names {
		files[n] = "a\nb\nc\n"
	}
	dir := startFeat(t, files)
	for _, n := range names {
		putFile(t, dir, n, "a\nfeat\nc\n")
	}
	gitTB(t, dir, "commit", "-qam", "f")
	gitTB(t, dir, "checkout", "-q", "main")
	for _, n := range names {
		putFile(t, dir, n, "a\nmain\nc\n")
	}
	gitTB(t, dir, "commit", "-qam", "m")
	gitTB(t, dir, "checkout", "-q", "feat")
	_ = gitCmd(dir, "merge", "main").Run()
	for _, sc := range []diff.Scope{diff.ScopeAll, diff.ScopeUncommitted} {
		res := load(t, dir, sc)
		checkCounts(t, res)
		for _, n := range names {
			if f := mustFind(t, res, n); !f.Conflicted {
				t.Errorf("%s: %q not marked conflicted", sc, n)
			}
		}
	}
}

func TestFileNamedLikeRevision(t *testing.T) {
	dir := startFeat(t, map[string]string{"HEAD": "a\n"})
	putFile(t, dir, "HEAD", "b\n")
	checkCounts(t, load(t, dir, diff.ScopeUncommitted))
}

// The index sees deletes and adds as unrelated when git's rename limit is exceeded. Patches are
// fetched for few paths at a time, so git would pair them there and show a different diff.
func TestPatchesAgreeWithIndexPastRenameLimit(t *testing.T) {
	files := map[string]string{}
	const n = 130
	for i := 0; i < n; i++ {
		files[fmt.Sprintf("f%d.old", i)] = numbered(fmt.Sprint("f", i), 30)
	}
	dir := startFeat(t, files)
	gitTB(t, dir, "config", "diff.renameLimit", "110")
	for i := 0; i < n; i++ {
		os.Remove(filepath.Join(dir, fmt.Sprintf("f%d.old", i)))
		putFile(t, dir, fmt.Sprintf("f%d.new", i), numbered(fmt.Sprint("f", i), 30)+"tail\n")
	}
	gitTB(t, dir, "add", "-A")
	res := load(t, dir, diff.ScopeAll)
	if len(res.Files) != 2*n {
		t.Fatalf("setup: expected deletes and adds, got %d files", len(res.Files))
	}
	checkCounts(t, res)
}

func TestManyRenamesWithEditsKeepTheirPairs(t *testing.T) {
	files := map[string]string{}
	for i := 0; i < 130; i++ {
		files[fmt.Sprintf("old/%03d", i)] = numbered(fmt.Sprint("f", i), 12)
	}
	dir := startFeat(t, files)
	for i := 0; i < 130; i++ {
		os.Remove(filepath.Join(dir, fmt.Sprintf("old/%03d", i)))
		putFile(t, dir, fmt.Sprintf("new b/\"%03d\"\t", i), numbered(fmt.Sprint("f", i), 12)+"tail\n")
	}
	gitTB(t, dir, "add", "-A")
	res := load(t, dir, diff.ScopeAll)
	checkCounts(t, res)
	for i := 0; i < 130; i++ {
		f := mustFind(t, res, fmt.Sprintf("new b/\"%03d\"\t", i))
		if f.Status != diff.StatusRenamed || f.OldPath != fmt.Sprintf("old/%03d", i) || f.Added != 1 {
			t.Fatalf("bad rename %+v", f)
		}
	}
}

func TestOddNamesSurviveBatching(t *testing.T) {
	names := []string{
		"back\\slash", "ctl\x01x", "del\x7f", "tab\tx", "nl\nx", "cr\r", "quo\"te", "a b/c b/d", "x b/x",
		"-dash", "*", "sp ", "ünï", "bad\xff", "bad\xff\ttab", "日本.txt", "[a]", ":(top)x",
	}
	files := map[string]string{}
	for _, n := range names {
		files[n] = "one\ntwo\n"
	}
	dir := startFeat(t, files)
	for _, n := range names {
		putFile(t, dir, n, "one\n"+"changed "+n[:1]+"\n")
		putFile(t, dir, "new/"+n, "u\n")
	}
	res := load(t, dir, diff.ScopeAll)
	checkCounts(t, res)
	for _, n := range names {
		if f := mustFind(t, res, n); f.Added != 1 || f.Removed != 1 {
			t.Errorf("%q: +%d -%d", n, f.Added, f.Removed)
		}
		mustFind(t, res, "new/"+n)
	}
}

func TestHostileUserConfig(t *testing.T) {
	body := numbered("x", 40)
	dir := startFeat(t, map[string]string{"a.txt": body, "same.txt": "same\n", "ren.txt": numbered("r", 20), "blank": "a\n\nb\n"})
	for _, kv := range [][2]string{
		{"diff.noprefix", "true"}, {"diff.mnemonicPrefix", "true"}, {"color.ui", "always"}, {"color.diff", "always"},
		{"diff.external", "false"}, {"diff.renames", "copies"}, {"diff.relative", "true"}, {"diff.suppressBlankEmpty", "true"},
		{"diff.context", "0"}, {"diff.interHunkContext", "9"}, {"diff.submodule", "log"}, {"diff.algorithm", "patience"},
		{"status.showUntrackedFiles", "no"}, {"diff.autoRefreshIndex", "false"}, {"diff.wsErrorHighlight", "all"},
		{"core.quotepath", "true"}, {"diff.colorMoved", "zebra"}, {"diff.dirstat", "lines"}, {"status.short", "true"},
	} {
		gitTB(t, dir, "config", kv[0], kv[1])
	}
	putFile(t, dir, "a.txt", strings.Replace(strings.Replace(body, "x line 5\n", "X\n", 1), "x line 30\n", "Y\n", 1))
	putFile(t, dir, "copy.txt", numbered("r", 20))
	putFile(t, dir, "blank", "a\n\nc\n")
	gitTB(t, dir, "add", "copy.txt")
	putFile(t, dir, "ünt", "u\n")
	future := time.Now().Add(3 * time.Second)
	if err := os.Chtimes(filepath.Join(dir, "same.txt"), future, future); err != nil {
		t.Fatal(err)
	}
	res := load(t, dir, diff.ScopeAll)
	checkCounts(t, res)
	if findFile(res, "same.txt") != nil {
		t.Error("a file that was only touched is listed as changed")
	}
	mustFind(t, res, "ünt")
	if f := mustFind(t, res, "copy.txt"); f.Status != diff.StatusAdded || f.Added != 20 {
		t.Errorf("copy.txt: %s +%d", f.Status, f.Added)
	}
}

func TestLineEndings(t *testing.T) {
	dir := startFeat(t, map[string]string{"crlf": "a\r\nb\r\nc\r\n", "conv": "a\nb\n", "eof": "a\nb"})
	putFile(t, dir, "crlf", "a\r\nB\r\nc\r\n")
	putFile(t, dir, "conv", "a\r\nb\r\n")
	putFile(t, dir, "eof", "a\nb\n")
	putFile(t, dir, "new", "x\r\ny")
	res := load(t, dir, diff.ScopeAll)
	checkCounts(t, res)

	conv := mustFind(t, res, "conv")
	if !conv.WhitespaceOnly {
		t.Error("CRLF conversion should be whitespace-only")
	}
	if !strings.Contains(conv.RawPatch, "+a\r\n") {
		t.Errorf("raw patch hides the line ending change: %q", conv.RawPatch)
	}
	for _, l := range conv.Hunks[0].Lines {
		if strings.Contains(l.Text, "\r") || l.CRLF != (l.Kind == diff.LineAdd) {
			t.Errorf("bad line %+v", l)
		}
	}
	ls := mustFind(t, res, "eof").Hunks[0].Lines
	if len(ls) != 3 || !ls[1].NoNewline || ls[2].NoNewline {
		t.Errorf("bad no-newline markers %+v", ls)
	}
	nl := mustFind(t, res, "new").Hunks[0].Lines
	if !nl[0].CRLF || nl[0].Text != "x" || nl[1].CRLF || !nl[1].NoNewline {
		t.Errorf("bad untracked lines %+v", nl)
	}
}

func TestModeChanges(t *testing.T) {
	dir := startFeat(t, map[string]string{"both.sh": "a\n", "only.sh": "a\n", "only.bin": "a\x00b", "both.bin": "a\x00b"})
	putFile(t, dir, "both.sh", "b\n")
	putFile(t, dir, "both.bin", "a\x00c")
	for _, n := range []string{"both.sh", "only.sh", "only.bin", "both.bin"} {
		if err := os.Chmod(filepath.Join(dir, n), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	res := load(t, dir, diff.ScopeAll)
	for name, want := range map[string]diff.FileStatus{
		"both.sh": diff.StatusModified, "only.sh": diff.StatusModeOnly,
		"both.bin": diff.StatusModified, "only.bin": diff.StatusModeOnly,
	} {
		f := mustFind(t, res, name)
		if f.Status != want || f.OldMode != plainMode || f.NewMode != "100755" {
			t.Errorf("%s: %s %s->%s, want %s", name, f.Status, f.OldMode, f.NewMode, want)
		}
	}
	if f := mustFind(t, res, "only.bin"); f.Binary {
		t.Error("only.bin: mode-only change must not be reported as a binary content change")
	}
	checkCounts(t, res)
}

func TestBinarySizesInEveryScope(t *testing.T) {
	dir := startFeat(t, map[string]string{"mod": "a\x00", "del": "abc\x00"})
	putFile(t, dir, "mod", "abcdef\x00")
	putFile(t, dir, "add", "ab\x00")
	os.Remove(filepath.Join(dir, "del"))
	gitTB(t, dir, "add", "-A")
	gitTB(t, dir, "commit", "-qm", "c")
	for _, sc := range []diff.Scope{diff.ScopeAll, diff.ScopeCommitted} {
		res := index(t, dir, sc)
		for name, want := range map[string][2]int64{"mod": {2, 7}, "add": {0, 3}, "del": {4, 0}} {
			if f := mustFind(t, res, name); !f.Binary || f.OldSize != want[0] || f.NewSize != want[1] {
				t.Errorf("%s %s: %d -> %d, want %v", sc, name, f.OldSize, f.NewSize, want)
			}
		}
	}
}

// A path can be gone from the index and still be on disk, for example after "git rm --cached".
func TestPathRemovedFromIndexButOnDisk(t *testing.T) {
	dir := startFeat(t, map[string]string{"edited": "a\nb\n", "same": "s\n", "tolink": "t\n"})
	os.Symlink("nowhere", filepath.Join(dir, "samelink"))
	gitTB(t, dir, "add", "samelink")
	gitTB(t, dir, "commit", "-q", "--amend", "--no-edit")
	gitTB(t, dir, "branch", "-f", "main")
	gitTB(t, dir, "rm", "-q", "--cached", "edited", "same", "tolink", "samelink")
	putFile(t, dir, "a-copy", "s\n") // same content as a file that is still there: not a rename
	os.Remove(filepath.Join(dir, "tolink"))
	os.Symlink("same", filepath.Join(dir, "tolink"))
	putFile(t, dir, "edited", "a\nb\nc\n")
	res := load(t, dir, diff.ScopeAll)
	f := mustFind(t, res, "edited")
	if f.Status != diff.StatusModified || f.Untracked || f.Added != 1 || f.Removed != 0 {
		t.Errorf("edited: %s +%d -%d", f.Status, f.Added, f.Removed)
	}
	if f := mustFind(t, res, "same"); f.Status != diff.StatusDeleted || f.OldPath != "" {
		t.Errorf("same: %s from %q", f.Status, f.OldPath)
	}
	checkCounts(t, res)
	if f := mustFind(t, res, "a-copy"); !f.Untracked {
		t.Errorf("a-copy: %s from %q", f.Status, f.OldPath)
	}
	if f := mustFind(t, res, "tolink"); f.Status != diff.StatusSymlink || len(f.Hunks) != 1 {
		t.Errorf("tolink: %s with %d hunks", f.Status, len(f.Hunks))
	}
	mustFind(t, res, "samelink") // fails if it is listed twice
	if res.TotalAdded != 3 || res.TotalRemoved != 3 {
		t.Errorf("totals +%d -%d", res.TotalAdded, res.TotalRemoved)
	}
}

func TestUnstagedRenames(t *testing.T) {
	big := numbered("big", 2000)
	dir := startFeat(t, map[string]string{"a.txt": "move me\n", "big.txt": big, "p/__init__.py": "", "q/conf.py": ""})
	for _, p := range []string{"a.txt", "big.txt", "p/__init__.py", "q/conf.py"} {
		os.Remove(filepath.Join(dir, p))
	}
	putFile(t, dir, "z.txt", "move me\n")
	putFile(t, dir, "zbig.txt", big)
	putFile(t, dir, "n/__init__.py", "")
	putFile(t, dir, "a/conf.py", "")
	putFile(t, dir, "locked", "secret\n")
	if err := os.Chmod(filepath.Join(dir, "locked"), 0); err != nil {
		t.Fatal(err)
	}
	res := load(t, dir, diff.ScopeAll)
	for to, from := range map[string]string{"z.txt": "a.txt", "zbig.txt": "big.txt", "n/__init__.py": "p/__init__.py", "a/conf.py": "q/conf.py"} {
		f := mustFind(t, res, to)
		if !f.UnstagedRename || f.OldPath != from || f.LargeDeferred || f.TotalChanged != 0 {
			t.Errorf("%s: %s from %q deferred=%v", to, f.Status, f.OldPath, f.LargeDeferred)
		}
	}
}

func TestHugeUntracked(t *testing.T) {
	dir := startFeat(t, nil)
	const lines = 900_000
	putFile(t, dir, "huge.log", strings.Repeat("0123456789\n", lines)+"tail")
	putFile(t, dir, "min.js", strings.Repeat("x", 3<<20))
	sparse := filepath.Join(dir, "sparse.txt")
	putFile(t, dir, "sparse.txt", strings.Repeat("a\n", 8000))
	if err := os.Truncate(sparse, 1<<40); err != nil {
		t.Skip("no sparse files here")
	}
	res := index(t, dir, diff.ScopeAll)
	f := mustFind(t, res, "huge.log")
	if f.Added != lines+1 || !f.LargeDeferred || f.PatchLoaded {
		t.Fatalf("huge.log: +%d deferred=%v loaded=%v", f.Added, f.LargeDeferred, f.PatchLoaded)
	}
	if f := mustFind(t, res, "min.js"); !f.LargeDeferred || f.Added != 1 {
		t.Errorf("min.js: deferred=%v +%d", f.LargeDeferred, f.Added)
	}
	if f := mustFind(t, res, "sparse.txt"); !f.Binary {
		t.Error("a 1 TB file must not be read as text")
	}
	if err := diff.LoadPatches(context.Background(), res, []*diff.FileEntry{f}, 4, true); err != nil {
		t.Fatal(err)
	}
	if a, _ := countKinds(f); a != lines+1 || !f.PatchLoaded || f.LargeDeferred {
		t.Fatalf("after load: %d lines loaded=%v", a, f.PatchLoaded)
	}
}

func TestManyUntrackedStayWithinMemoryBudget(t *testing.T) {
	dir := startFeat(t, nil)
	const n, size = 80, 1 << 20
	for i := 0; i < n; i++ {
		putFile(t, dir, fmt.Sprint("f", i), strings.Repeat("x", size-1)+"\n")
	}
	res := index(t, dir, diff.ScopeAll)
	kept := 0
	for _, f := range res.Files {
		if f.Added != 1 || f.PatchLoaded == f.LargeDeferred {
			t.Fatalf("%s: +%d loaded=%v deferred=%v", f.Path, f.Added, f.PatchLoaded, f.LargeDeferred)
		}
		kept += len(f.RawPatch)
	}
	if len(res.Files) != n || kept == 0 || kept > 65<<20 {
		t.Fatalf("%d files, %d bytes kept", len(res.Files), kept)
	}
	if err := diff.LoadPatches(context.Background(), res, res.Files, 4, true); err != nil {
		t.Fatal(err)
	}
	checkCounts(t, res)
}

func TestLargeUntrackedVanishedIsAnError(t *testing.T) {
	dir := startFeat(t, map[string]string{"t": "a\n"})
	putFile(t, dir, "big", numbered("b", 2000))
	putFile(t, dir, "t", "b\n")
	res := index(t, dir, diff.ScopeAll)
	os.Remove(filepath.Join(dir, "big"))
	if err := diff.LoadPatches(context.Background(), res, res.Files, 4, true); err == nil {
		t.Error("expected an error for the vanished file")
	}
	if f := mustFind(t, res, "big"); f.PatchLoaded {
		t.Error("vanished file reported as loaded with no changes")
	}
	if f := mustFind(t, res, "t"); len(f.Hunks) != 1 {
		t.Error("other files must still load")
	}
}

func TestSubmoduleChange(t *testing.T) {
	sub := startFeat(t, map[string]string{"s": "1\n"})
	dir := startFeat(t, map[string]string{"a": "1\n"})
	gitTB(t, dir, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", sub, "sub")
	gitTB(t, dir, "commit", "-qm", "sub")
	gitTB(t, filepath.Join(dir, "sub"), "commit", "-q", "--allow-empty", "-m", "bump")
	res := load(t, dir, diff.ScopeUncommitted)
	f := mustFind(t, res, "sub")
	if !f.Submodule || f.Status != diff.StatusSubmodule || f.Added != 1 || f.Removed != 1 {
		t.Fatalf("%+v", f)
	}
	checkCounts(t, res)
	for _, sc := range []diff.Scope{diff.ScopeAll, diff.ScopeCommitted} {
		res := load(t, dir, sc)
		checkCounts(t, res)
		if ls, err := diff.LoadNewSideLines(context.Background(), res, mustFind(t, res, "sub")); err != nil || ls != nil {
			t.Errorf("%s: new side of a submodule: %q, %v", sc, ls, err)
		}
	}
}

func TestNewSideLines(t *testing.T) {
	dir := startFeat(t, map[string]string{"f": "1\n2\n", "r": numbered("r", 9), "target": "TARGET\n"})
	putFile(t, dir, "f", "1\r\ncommitted\r\n")
	gitTB(t, dir, "mv", "r", "r2")
	os.Symlink("target", filepath.Join(dir, "ln"))
	gitTB(t, dir, "add", "-A")
	gitTB(t, dir, "commit", "-qm", "c")
	committed := index(t, dir, diff.ScopeCommitted)
	putFile(t, dir, "f", "1\ndisk\n")
	gitTB(t, dir, "commit", "-qam", "the branch moves after the index was built")
	all := index(t, dir, diff.ScopeAll)

	ctx := context.Background()
	want := func(res *diff.DiffResult, path string, lines ...string) {
		t.Helper()
		got, err := diff.LoadNewSideLines(ctx, res, mustFind(t, res, path))
		if err != nil || !reflect.DeepEqual(got, lines) {
			t.Errorf("%s %s: got %q, %v; want %q", res.Scope, path, got, err, lines)
		}
	}
	want(committed, "f", "1", "committed")
	want(all, "f", "1", "disk")
	want(committed, "ln", "target")
	want(all, "ln", "target")
	want(all, "r2", strings.Split(strings.TrimSpace(numbered("r", 9)), "\n")...)

	os.Remove(filepath.Join(dir, "f"))
	if err := syscall.Mkfifo(filepath.Join(dir, "f"), 0o644); err != nil {
		t.Skip(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := diff.LoadNewSideLines(ctx, all, mustFind(t, all, "f"))
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("reading a pipe should be an error")
		}
	case <-time.After(3 * time.Second):
		t.Error("LoadNewSideLines hangs on a pipe")
	}
}

func TestUnreadableTrackedFileDoesNotBlockOthers(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	dir := startFeat(t, map[string]string{"a": "1\n", "b": "1\n", "c": "1\n"})
	for _, n := range []string{"a", "b", "c"} {
		putFile(t, dir, n, "2\n")
	}
	res := index(t, dir, diff.ScopeAll)
	if err := os.Chmod(filepath.Join(dir, "b"), 0); err != nil {
		t.Fatal(err)
	}
	if err := diff.LoadPatches(context.Background(), res, res.Files, 4, false); err == nil {
		t.Error("expected an error for b")
	}
	for _, n := range []string{"a", "c"} {
		if f := mustFind(t, res, n); len(f.Hunks) != 1 {
			t.Errorf("%s was not loaded", n)
		}
	}
}

func TestCancelledContext(t *testing.T) {
	dir := startFeat(t, map[string]string{"a": "1\n"})
	putFile(t, dir, "a", "2\n")
	req := request(t, dir, diff.ScopeAll)
	res := index(t, dir, diff.ScopeAll)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := diff.Compute(ctx, req); err == nil {
		t.Error("Compute ignored cancellation")
	}
	if err := diff.LoadPatches(ctx, res, res.Files, 4, false); err != context.Canceled {
		t.Errorf("LoadPatches: %v", err)
	}
}

func TestWordDiffQuality(t *testing.T) {
	spans := func(o, n string) string {
		a, b := diff.ComputeWordDiff(o, n, 4)
		return fmt.Sprint(a, b)
	}
	// Decomposed accents stay one word.
	if got := spans("open cafe\u0301 y", "open cafe y"); got != "[{5 10}] [{5 9}]" {
		t.Errorf("combining mark: %s", got)
	}
	// Columns count runes after tab expansion.
	if got := spans("a\té old end", "a\té new end"); got != "[{6 9}] [{6 9}]" {
		t.Errorf("columns: %s", got)
	}
	// The limit is 500 characters, not bytes.
	wide := strings.Repeat("日 ", 150)
	if got := spans(wide+"old", wide+"new"); got != "[{300 303}] [{300 303}]" {
		t.Errorf("wide text: %s", got)
	}
	// Shared indentation does not make two lines similar.
	ind := strings.Repeat("\t", 6)
	if got := spans(ind+"return nil", ind+"wg.Wait()"); got != "[] []" {
		t.Errorf("indentation: %s", got)
	}
}

// git diff refreshes the index behind the user's back, also with GIT_OPTIONAL_LOCKS=0, as soon as a
// tracked file was touched without a change.
func TestTouchedFilesDoNotRewriteTheIndex(t *testing.T) {
	bin := "\x00\x01\x02"
	dir := startFeat(t, map[string]string{"same.txt": "s\n", "same.bin": bin, "edit.bin": bin, "mode.bin": bin, "edit.txt": "a\n"})
	putFile(t, dir, "edit.txt", "b\n")
	putFile(t, dir, "edit.bin", "\x00\x01\x03")
	if err := os.Chmod(filepath.Join(dir, "mode.bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	for _, p := range []string{"same.txt", "same.bin"} {
		if err := os.Chtimes(filepath.Join(dir, p), past, past); err != nil {
			t.Fatal(err)
		}
	}
	indexFile := filepath.Join(dir, ".git", "index")
	before, err := os.ReadFile(indexFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, scope := range []diff.Scope{diff.ScopeAll, diff.ScopeUncommitted, diff.ScopeCommitted} {
		res := load(t, dir, scope)
		if after, err := os.ReadFile(indexFile); err != nil || !bytes.Equal(before, after) {
			t.Fatalf("%s: the diff rewrote .git/index (%v)", scope, err)
		}
		if scope == diff.ScopeCommitted {
			continue
		}
		if len(res.Files) != 3 {
			t.Errorf("%s: want 3 files, got %d", scope, len(res.Files))
		}
		mustFind(t, res, "edit.txt")
		if f := mustFind(t, res, "edit.bin"); !f.Binary || f.Status != diff.StatusModified {
			t.Errorf("%s: edit.bin %+v", scope, f)
		}
		if f := mustFind(t, res, "mode.bin"); f.Status != diff.StatusModeOnly {
			t.Errorf("%s: mode.bin %s", scope, f.Status)
		}
	}
}

func TestRenameOfUnmergedPathStaysConflicted(t *testing.T) {
	body := numbered("x", 20)
	dir := startFeat(t, map[string]string{"old.txt": body})
	putFile(t, dir, "old.txt", strings.Replace(body, "x line 5\n", "feat\n", 1))
	gitTB(t, dir, "commit", "-qam", "feat")
	gitTB(t, dir, "checkout", "-q", "-b", "other", "main")
	putFile(t, dir, "old.txt", strings.Replace(body, "x line 5\n", "other\n", 1))
	gitTB(t, dir, "commit", "-qam", "other")
	gitTB(t, dir, "checkout", "-q", "feat")
	if gitCmd(dir, "merge", "other").Run() == nil {
		t.Fatal("expected a conflict")
	}
	if err := os.Rename(filepath.Join(dir, "old.txt"), filepath.Join(dir, "new.txt")); err != nil {
		t.Fatal(err)
	}
	gitTB(t, dir, "add", "-N", "new.txt")
	f := mustFind(t, load(t, dir, diff.ScopeAll), "new.txt")
	if f.OldPath != "old.txt" || !f.Conflicted {
		t.Errorf("new.txt: from %q, conflicted=%v", f.OldPath, f.Conflicted)
	}
}
