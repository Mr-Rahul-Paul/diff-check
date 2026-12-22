package review

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"diffdeck/internal/diff"
)

// TestMain isolates both the fixtures and the code under test from the user's git config.
func TestMain(m *testing.M) {
	for k, v := range map[string]string{
		"GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "Test", "GIT_AUTHOR_EMAIL": "test@example.com",
		"GIT_COMMITTER_NAME": "Test", "GIT_COMMITTER_EMAIL": "test@example.com",
	} {
		os.Setenv(k, v)
	}
	os.Exit(m.Run())
}

func git(t testing.TB, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t testing.TB, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func commitAll(t testing.TB, dir string) {
	t.Helper()
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "c")
}

// newRepo returns a repo with the given files committed on main and branch feat checked out.
func newRepo(t testing.TB, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	for p, c := range files {
		write(t, dir, p, c)
	}
	commitAll(t, dir)
	git(t, dir, "checkout", "-q", "-b", "feat")
	return dir
}

func compute(t testing.TB, dir string, scope diff.Scope) *diff.DiffResult {
	t.Helper()
	res, err := diff.Compute(context.Background(), diff.DiffRequest{
		RepoPath: dir, WorktreePath: dir, BranchRef: "refs/heads/feat", BranchTip: git(t, dir, "rev-parse", "feat"),
		BaseRef: "refs/heads/main", MergeBase: git(t, dir, "merge-base", "main", "feat"), Scope: scope, TabWidth: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func analyze(t testing.TB, dir string, scope diff.Scope) (*diff.DiffResult, map[string]*FileReview, []*FileReview) {
	t.Helper()
	res := compute(t, dir, scope)
	revs := Analyze(context.Background(), res, true)
	m := make(map[string]*FileReview)
	for _, r := range revs {
		m[r.File.Path] = r
	}
	return res, m, revs
}

func loadAll(t testing.TB, res *diff.DiffResult, revs []*FileReview) {
	t.Helper()
	if err := diff.LoadPatches(context.Background(), res, res.Files, 4, true); err != nil {
		t.Fatal(err)
	}
	for _, r := range revs {
		RecomputeFlags(r, revs)
	}
}
