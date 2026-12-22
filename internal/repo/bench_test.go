package repo

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"diffdeck/internal/diff"
)

// benchRepo builds a repo with a feature branch that has files changed files,
// linesPerFile changed lines each, plus extraBranches stale branches off main.
func benchRepo(b *testing.B, files, linesPerFile, extraBranches int) string {
	b.Helper()
	dir := newRepo(b)
	for i := range files {
		write(b, dir, fmt.Sprintf("d%d/f%d.txt", i%20, i), strings.Repeat("old line\n", linesPerFile/2))
	}
	commitAll(b, dir, "init")
	var refs strings.Builder
	sha := git(b, dir, "rev-parse", "HEAD")
	tree := git(b, dir, "rev-parse", "HEAD^{tree}")
	for i := range extraBranches {
		sha = git(b, dir, "commit-tree", tree, "-p", sha, "-m", fmt.Sprintf("c%d", i))
		fmt.Fprintf(&refs, "create refs/heads/topic/%03d %s\n", i, sha)
	}
	gitStdin(b, dir, refs.String(), "update-ref", "--stdin")
	git(b, dir, "checkout", "-q", "-b", "feat", sha)
	for i := range files {
		body := fmt.Sprintf("new line %d\n", i)
		write(b, dir, fmt.Sprintf("d%d/f%d.txt", i%20, i), strings.Repeat(body, linesPerFile-linesPerFile/2))
		if i == files/2 {
			commitAll(b, dir, "half committed")
		}
	}
	return dir
}

func benchOpen(b *testing.B, dir string) {
	ctx := context.Background()
	var tInspect, tBase, tIndex, tPatch float64
	b.ResetTimer()
	for b.Loop() {
		t0 := b.Elapsed()
		st, err := InspectRepo(ctx, dir)
		if err != nil {
			b.Fatal(err)
		}
		br := mustBranch(b, st, "feat")
		t1 := b.Elapsed()
		base, err := SelectBase(ctx, st.Root, br, st.Branches, "", "")
		if err != nil {
			b.Fatal(err)
		}
		t2 := b.Elapsed()
		res, err := diff.Compute(ctx, diff.DiffRequest{RepoPath: st.Root, WorktreePath: br.WorktreePath,
			BranchRef: br.FullRef, BranchTip: br.TipSHA, MergeBase: base.MergeBase, Scope: diff.ScopeAll, TabWidth: 4})
		if err != nil {
			b.Fatal(err)
		}
		t3 := b.Elapsed()
		if err := diff.LoadPatches(ctx, res, res.Files[:min(50, len(res.Files))], 4, false); err != nil {
			b.Fatal(err)
		}
		t4 := b.Elapsed()
		tInspect += (t1 - t0).Seconds()
		tBase += (t2 - t1).Seconds()
		tIndex += (t3 - t2).Seconds()
		tPatch += (t4 - t3).Seconds()
	}
	n := float64(b.N) / 1000
	b.ReportMetric(tInspect/n, "inspect-ms")
	b.ReportMetric(tBase/n, "base-ms")
	b.ReportMetric(tIndex/n, "index-ms")
	b.ReportMetric(tPatch/n, "patch-ms")
}

func BenchmarkOpen50Files5000Lines(b *testing.B) { benchOpen(b, benchRepo(b, 50, 100, 0)) }
func BenchmarkOpen2000Files(b *testing.B)        { benchOpen(b, benchRepo(b, 2000, 10, 0)) }
func BenchmarkOpen250Branches(b *testing.B)      { benchOpen(b, benchRepo(b, 50, 100, 250)) }

func BenchmarkInspect8Worktrees(b *testing.B) {
	dir := benchRepo(b, 2000, 10, 0)
	for i := range 8 {
		git(b, dir, "worktree", "add", "-q", fmt.Sprintf("%s-wt%d", dir, i), "-b", fmt.Sprintf("wt%d", i))
		b.Cleanup(func() { os.RemoveAll(fmt.Sprintf("%s-wt%d", dir, i)) })
	}
	b.ResetTimer()
	for b.Loop() {
		if _, err := InspectRepo(context.Background(), dir); err != nil {
			b.Fatal(err)
		}
	}
}
