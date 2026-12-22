package diff_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"diffdeck/internal/diff"
	"diffdeck/internal/repo"
)

func isolatedGitEnv(extra ...string) []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.TempDir(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
		"GIT_TERMINAL_PROMPT=0",
		"LC_ALL=C",
	}
	return append(env, extra...)
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = isolatedGitEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func writeFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func initRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.name", "Test")
	runGit(t, dir, "config", "user.email", "test@example.com")
	return dir
}

func findFile(res *diff.DiffResult, path string) *diff.FileEntry {
	for _, f := range res.Files {
		if f.Path == path {
			return f
		}
	}
	return nil
}

func findBranch(st *repo.RepoState, name string) repo.BranchInfo {
	for _, b := range st.Branches {
		if b.Name == name {
			return b
		}
	}
	return repo.BranchInfo{}
}

func computeBranchDiff(t *testing.T, dir, branchName string, scope diff.Scope, manualBase string) (*repo.RepoState, repo.BaseInfo, *diff.DiffResult) {
	t.Helper()
	ctx := context.Background()
	st, err := repo.InspectRepo(ctx, dir)
	if err != nil {
		t.Fatalf("InspectRepo: %v", err)
	}
	br := findBranch(st, branchName)
	if br.FullRef == "" {
		t.Fatalf("branch %q not found in %+v", branchName, st.Branches)
	}
	base, err := repo.SelectBase(ctx, dir, br, st.Branches, manualBase, "")
	if err != nil {
		t.Fatalf("SelectBase: %v", err)
	}
	res, err := diff.Compute(ctx, diff.DiffRequest{
		RepoPath:     dir,
		WorktreePath: br.WorktreePath,
		BranchRef:    br.FullRef,
		BranchTip:    br.TipSHA,
		BaseRef:      base.Ref,
		MergeBase:    base.MergeBase,
		EmptyRepo:    base.EmptyRepo,
		Scope:        scope,
		TabWidth:     4,
	})
	if err != nil {
		t.Fatalf("diff.Compute: %v", err)
	}
	if !res.UncommittedDisabled {
		if err := diff.LoadPatches(ctx, res, res.Files, 4, true); err != nil {
			t.Fatalf("diff.LoadPatches: %v", err)
		}
	}
	return st, base, res
}

// 1. main moves ahead after branching: its new commits do NOT appear in branch's diff.
func TestMainMovesAhead(t *testing.T) {
	dir := initRepo(t)
	writeFile(t, dir, "shared.txt", "line1\nline2\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "initial")

	runGit(t, dir, "checkout", "-b", "feat")
	writeFile(t, dir, "feat.txt", "feature\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "feat commit")

	runGit(t, dir, "checkout", "main")
	writeFile(t, dir, "main_only.txt", "from main\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "main moves ahead")

	_, _, res := computeBranchDiff(t, dir, "feat", diff.ScopeAll, "")
	if findFile(res, "main_only.txt") != nil {
		t.Fatalf("main_only.txt must NOT appear in feat diff")
	}
	if findFile(res, "feat.txt") == nil {
		t.Fatalf("feat.txt must appear in feat diff")
	}
}

// 2. One file with committed, staged and unstaged edits: all three appear in one diff.
func TestCommittedStagedUnstagedTogether(t *testing.T) {
	dir := initRepo(t)
	writeFile(t, dir, "a.txt", "1\n2\n3\n4\n5\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "base")

	runGit(t, dir, "checkout", "-b", "feat")
	writeFile(t, dir, "a.txt", "1-committed\n2\n3\n4\n5\n")
	runGit(t, dir, "add", "a.txt")
	runGit(t, dir, "commit", "-m", "committed edit")

	writeFile(t, dir, "a.txt", "1-committed\n2\n3-staged\n4\n5\n")
	runGit(t, dir, "add", "a.txt")

	writeFile(t, dir, "a.txt", "1-committed\n2\n3-staged\n4\n5-unstaged\n")

	_, _, res := computeBranchDiff(t, dir, "feat", diff.ScopeAll, "")
	fe := findFile(res, "a.txt")
	if fe == nil {
		t.Fatalf("expected a.txt in diff")
	}
	joined := fe.RawPatch
	for _, want := range []string{"+1-committed", "+3-staged", "+5-unstaged"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in patch:\n%s", want, joined)
		}
	}

	// Verify Uncommitted only contains staged + unstaged.
	_, _, un := computeBranchDiff(t, dir, "feat", diff.ScopeUncommitted, "")
	ufe := findFile(un, "a.txt")
	if ufe == nil {
		t.Fatalf("expected a.txt in uncommitted")
	}
	if strings.Contains(ufe.RawPatch, "+1-committed") {
		t.Errorf("committed edit must not be in Uncommitted scope")
	}
	if !strings.Contains(ufe.RawPatch, "+3-staged") || !strings.Contains(ufe.RawPatch, "+5-unstaged") {
		t.Errorf("staged and unstaged edits must be in Uncommitted scope:\n%s", ufe.RawPatch)
	}
}

// 3. Untracked file appears; ignored file does not.
func TestUntrackedAndIgnored(t *testing.T) {
	dir := initRepo(t)
	writeFile(t, dir, ".gitignore", "ignored.log\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "init")
	runGit(t, dir, "checkout", "-b", "feat")

	writeFile(t, dir, "new_agent_file.py", "def hi():\n    return 1\n")
	writeFile(t, dir, "ignored.log", "noise\n")

	_, _, res := computeBranchDiff(t, dir, "feat", diff.ScopeAll, "")
	nf := findFile(res, "new_agent_file.py")
	if nf == nil || !nf.Untracked || nf.Status != diff.StatusUntracked || nf.Added != 2 {
		t.Fatalf("expected untracked new_agent_file.py (+2), got %+v", nf)
	}
	if findFile(res, "ignored.log") != nil {
		t.Fatalf("ignored.log must not appear")
	}
}

// 4. Branch checked out in another worktree: that worktree's uncommitted changes appear.
func TestOtherWorktreeUncommittedChanges(t *testing.T) {
	dir := initRepo(t)
	writeFile(t, dir, "base.txt", "base\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "init")

	wtDir := filepath.Join(t.TempDir(), "wt-feat")
	runGit(t, dir, "worktree", "add", "-b", "wt-feat", wtDir)
	writeFile(t, wtDir, "base.txt", "edited-in-wt\n")
	writeFile(t, wtDir, "wt_untracked.txt", "hello\n")

	st, _, res := computeBranchDiff(t, dir, "wt-feat", diff.ScopeAll, "")
	if !st.HasUncommitted {
		t.Fatalf("expected repo HasUncommitted=true because of worktree")
	}
	if findFile(res, "base.txt") == nil || findFile(res, "wt_untracked.txt") == nil {
		t.Fatalf("expected worktree changes in diff, got %+v", res.Files)
	}
}

// 5. Worktree at .claude/worktrees/x does not appear as a change in parent repo.
func TestNestedClaudeWorktreeIgnoredInParent(t *testing.T) {
	dir := initRepo(t)
	writeFile(t, dir, "root.txt", "root\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "init")

	nestedWT := filepath.Join(dir, ".claude", "worktrees", "x")
	if err := os.MkdirAll(filepath.Dir(nestedWT), 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "worktree", "add", "-b", "agent-x", nestedWT)
	writeFile(t, nestedWT, "agent.txt", "change\n")

	_, _, res := computeBranchDiff(t, dir, "main", diff.ScopeAll, "")
	for _, f := range res.Files {
		if strings.Contains(f.Path, ".claude") {
			t.Fatalf("nested worktree appeared in parent diff: %s", f.Path)
		}
	}
}

// 6. Branch not checked out: committed changes appear and Uncommitted is disabled.
func TestBranchNotCheckedOut(t *testing.T) {
	dir := initRepo(t)
	writeFile(t, dir, "a.txt", "a\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "init")

	runGit(t, dir, "checkout", "-b", "side")
	writeFile(t, dir, "side.txt", "side\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "side work")
	runGit(t, dir, "checkout", "main")

	_, _, allRes := computeBranchDiff(t, dir, "side", diff.ScopeAll, "")
	if findFile(allRes, "side.txt") == nil {
		t.Fatalf("expected committed side.txt in All scope")
	}
	_, _, unRes := computeBranchDiff(t, dir, "side", diff.ScopeUncommitted, "")
	if !unRes.UncommittedDisabled {
		t.Fatalf("expected UncommittedDisabled=true for branch not checked out")
	}
}

// 7. Stale local main with a newer origin/main: newer one is chosen.
func TestStaleLocalMainVsOriginMain(t *testing.T) {
	bare := t.TempDir()
	runGit(t, bare, "init", "--bare", "-b", "main")
	dir := initRepo(t)
	runGit(t, dir, "remote", "add", "origin", bare)
	writeFile(t, dir, "f.txt", "v1\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "c1")
	runGit(t, dir, "push", "-u", "origin", "main")

	// Advance origin/main via a second clone while leaving local main stale.
	other := t.TempDir()
	runGit(t, other, "clone", bare, "repo")
	otherRepo := filepath.Join(other, "repo")
	runGit(t, otherRepo, "config", "user.name", "Test")
	runGit(t, otherRepo, "config", "user.email", "test@example.com")
	writeFile(t, otherRepo, "upstream_new.txt", "new\n")
	runGit(t, otherRepo, "add", ".")
	runGit(t, otherRepo, "commit", "-m", "c2")
	runGit(t, otherRepo, "push", "origin", "main")

	runGit(t, dir, "fetch", "origin")
	runGit(t, dir, "checkout", "-b", "feat", "origin/main")
	writeFile(t, dir, "feat.txt", "mine\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "feat")

	_, base, res := computeBranchDiff(t, dir, "feat", diff.ScopeAll, "")
	if base.Ref != "refs/remotes/origin/main" {
		t.Fatalf("expected origin/main, got %s (%s)", base.Ref, base.DisplayName)
	}
	if findFile(res, "upstream_new.txt") != nil {
		t.Fatalf("stale local main leaked upstream_new.txt into diff")
	}
}

// 8. No origin/HEAD: base still resolves.
func TestNoOriginHeadResolvesBase(t *testing.T) {
	dir := initRepo(t)
	writeFile(t, dir, "a.txt", "1\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "init")
	runGit(t, dir, "checkout", "-b", "topic")
	writeFile(t, dir, "b.txt", "2\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "topic")

	_, base, _ := computeBranchDiff(t, dir, "topic", diff.ScopeAll, "")
	if base.Ref != "refs/heads/main" {
		t.Fatalf("expected refs/heads/main fallback, got %+v", base)
	}
}

// 9. Fork with upstream and origin: upstream is preferred on a tie.
func TestForkPrefersUpstreamOnTie(t *testing.T) {
	bare := t.TempDir()
	runGit(t, bare, "init", "--bare", "-b", "main")
	dir := initRepo(t)
	runGit(t, dir, "remote", "add", "origin", bare)
	runGit(t, dir, "remote", "add", "upstream", bare)
	writeFile(t, dir, "a.txt", "1\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "init")
	runGit(t, dir, "push", "origin", "main")
	runGit(t, dir, "fetch", "origin")
	runGit(t, dir, "fetch", "upstream")
	runGit(t, dir, "checkout", "-b", "feat")
	writeFile(t, dir, "b.txt", "2\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "feat")

	_, base, _ := computeBranchDiff(t, dir, "feat", diff.ScopeAll, "")
	if base.Ref != "refs/remotes/upstream/main" {
		t.Fatalf("expected refs/remotes/upstream/main on tie, got %+v", base)
	}
}

// 10. Rename with edits, unstaged exact rename, deletion, mode-only change, symlink, binary, submodule.
func TestRichFileTypes(t *testing.T) {
	sub := initRepo(t)
	writeFile(t, sub, "sub.txt", "sub1\n")
	runGit(t, sub, "add", ".")
	runGit(t, sub, "commit", "-m", "sub1")
	subSHA1 := runGit(t, sub, "rev-parse", "HEAD")

	dir := initRepo(t)
	writeFile(t, dir, "ren_edit.txt", "line1\nline2\nline3\nline4\nline5\n")
	writeFile(t, dir, "ren_unstaged.txt", "exact content here\nline two\n")
	writeFile(t, dir, "del_me.txt", "bye\n")
	writeFile(t, dir, "mode_only.sh", "#!/bin/sh\necho hi\n")
	writeFile(t, dir, "bin.dat", "abc\x00def\x00123456")
	runGit(t, dir, "-c", "protocol.file.allow=always", "submodule", "add", sub, "deps/sub")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "init")

	runGit(t, dir, "checkout", "-b", "feat")
	// Rename with edits (committed).
	runGit(t, dir, "mv", "ren_edit.txt", "ren_edited.txt")
	writeFile(t, dir, "ren_edited.txt", "line1\nline2-mod\nline3\nline4\nline5\n")
	// Deletion.
	runGit(t, dir, "rm", "del_me.txt")
	// Mode-only change.
	if err := os.Chmod(filepath.Join(dir, "mode_only.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Symlink (untracked).
	if err := os.Symlink("ren_edited.txt", filepath.Join(dir, "my_link")); err != nil {
		t.Fatal(err)
	}
	// Binary change.
	writeFile(t, dir, "bin.dat", "abc\x00def\x001234567890extra")
	// Submodule advance.
	writeFile(t, sub, "sub.txt", "sub2\n")
	runGit(t, sub, "add", ".")
	runGit(t, sub, "commit", "-m", "sub2")
	runGit(t, filepath.Join(dir, "deps/sub"), "fetch", sub)
	runGit(t, filepath.Join(dir, "deps/sub"), "checkout", "--detach", runGit(t, sub, "rev-parse", "HEAD"))
	_ = subSHA1
	// Unstaged exact rename.
	if err := os.Remove(filepath.Join(dir, "ren_unstaged.txt")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "ren_unstaged_new.txt", "exact content here\nline two\n")

	runGit(t, dir, "add", "ren_edited.txt", "deps/sub")
	runGit(t, dir, "commit", "-m", "rename+sub")

	_, _, res := computeBranchDiff(t, dir, "feat", diff.ScopeAll, "")
	if f := findFile(res, "ren_edited.txt"); f == nil || f.Status != diff.StatusRenamed || f.OldPath != "ren_edit.txt" {
		t.Errorf("expected renamed ren_edit.txt -> ren_edited.txt, got %+v", f)
	}
	if f := findFile(res, "ren_unstaged_new.txt"); f == nil || f.Status != diff.StatusRenamed || !f.UnstagedRename || f.OldPath != "ren_unstaged.txt" {
		t.Errorf("expected unstaged exact rename ren_unstaged.txt -> ren_unstaged_new.txt, got %+v", f)
	}
	if f := findFile(res, "del_me.txt"); f == nil || f.Status != diff.StatusDeleted {
		t.Errorf("expected deleted del_me.txt, got %+v", f)
	}
	if f := findFile(res, "mode_only.sh"); f == nil || f.Status != diff.StatusModeOnly {
		t.Errorf("expected mode-only mode_only.sh, got %+v", f)
	}
	if f := findFile(res, "my_link"); f == nil || !f.Symlink || f.Hunks[0].Lines[0].Text != "ren_edited.txt" {
		t.Errorf("expected symlink my_link -> ren_edited.txt, got %+v", f)
	}
	if f := findFile(res, "bin.dat"); f == nil || !f.Binary || !f.BinaryOldKnown || !f.BinaryNewKnown || f.NewSize <= f.OldSize {
		t.Errorf("expected binary bin.dat with sizes, got %+v", f)
	}
	if f := findFile(res, "deps/sub"); f == nil || !f.Submodule {
		t.Errorf("expected submodule change deps/sub, got %+v", f)
	}
}

// 11. File names with spaces, quotes, tabs, newlines, Unicode, leading -, and *.
func TestSpecialFilenames(t *testing.T) {
	dir := initRepo(t)
	writeFile(t, dir, "base.txt", "ok\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "init")
	runGit(t, dir, "checkout", "-b", "feat")

	names := []string{
		"file with spaces.txt",
		`has"quote.txt`,
		"has\ttab.txt",
		"has\nnewline.txt",
		"ünïcödé-文件.txt",
		"-leading-dash.txt",
		"glob*star.txt",
	}
	for _, name := range names {
		writeFile(t, dir, name, "hello "+name+"\n")
	}
	runGit(t, dir, "add", "--", names[0], names[1], names[2], names[3], names[4], names[5], names[6])
	runGit(t, dir, "commit", "-m", "special names")

	_, _, res := computeBranchDiff(t, dir, "feat", diff.ScopeCommitted, "")
	for _, name := range names {
		fe := findFile(res, name)
		if fe == nil {
			t.Errorf("missing special filename %q; got %v", name, func() []string {
				var out []string
				for _, f := range res.Files {
					out = append(out, f.Path)
				}
				return out
			}())
			continue
		}
		if len(fe.Hunks) == 0 {
			t.Errorf("no patch hunks loaded for special filename %q", name)
		}
	}
}

// 12. User config sets diff.noprefix, diff.mnemonicPrefix, diff.external, and color.ui=always.
func TestHostileGitConfigIgnored(t *testing.T) {
	dir := initRepo(t)
	writeFile(t, dir, "x.txt", "one\ntwo\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "init")
	runGit(t, dir, "checkout", "-b", "feat")
	writeFile(t, dir, "x.txt", "one\nTWO\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "change")

	runGit(t, dir, "config", "diff.noprefix", "true")
	runGit(t, dir, "config", "diff.mnemonicPrefix", "true")
	runGit(t, dir, "config", "diff.external", "/bin/false")
	runGit(t, dir, "config", "color.ui", "always")

	_, _, res := computeBranchDiff(t, dir, "feat", diff.ScopeAll, "")
	fe := findFile(res, "x.txt")
	if fe == nil || fe.Added != 1 || fe.Removed != 1 || len(fe.Hunks) == 0 {
		t.Fatalf("hostile git config broke diff parsing: %+v", fe)
	}
	if strings.Contains(fe.RawPatch, "\x1b[") {
		t.Fatalf("ANSI escape codes leaked into patch")
	}
}

// 13. Repo with no commits; branch with no shared history; repo in middle of rebase.
func TestEmptyOrphanAndRebase(t *testing.T) {
	// Empty repo.
	emptyDir := initRepo(t)
	writeFile(t, emptyDir, "staged.txt", "s\n")
	runGit(t, emptyDir, "add", "staged.txt")
	writeFile(t, emptyDir, "untracked.txt", "u\n")
	_, base, res := computeBranchDiff(t, emptyDir, "main", diff.ScopeAll, "")
	if !base.EmptyRepo {
		t.Fatalf("expected EmptyRepo=true")
	}
	if findFile(res, "staged.txt") == nil || findFile(res, "untracked.txt") == nil {
		t.Fatalf("expected staged & untracked files in empty repo, got %+v", res.Files)
	}

	// Orphan branch (no shared history).
	orphanDir := initRepo(t)
	writeFile(t, orphanDir, "m.txt", "main\n")
	runGit(t, orphanDir, "add", ".")
	runGit(t, orphanDir, "commit", "-m", "main")
	runGit(t, orphanDir, "checkout", "--orphan", "orphan")
	runGit(t, orphanDir, "rm", "-rf", ".")
	writeFile(t, orphanDir, "o.txt", "orphan\n")
	runGit(t, orphanDir, "add", ".")
	runGit(t, orphanDir, "commit", "-m", "orphan")

	ctx := context.Background()
	st, err := repo.InspectRepo(ctx, orphanDir)
	if err != nil {
		t.Fatal(err)
	}
	base, err = repo.SelectBase(ctx, orphanDir, findBranch(st, "orphan"), st.Branches, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !base.NoSharedHistory {
		t.Fatalf("expected NoSharedHistory=true for orphan branch, got %+v", base)
	}

	// Rebase in progress.
	rebDir := initRepo(t)
	writeFile(t, rebDir, "c.txt", "base\n")
	runGit(t, rebDir, "add", ".")
	runGit(t, rebDir, "commit", "-m", "base")
	runGit(t, rebDir, "checkout", "-b", "feat")
	writeFile(t, rebDir, "c.txt", "feat\n")
	runGit(t, rebDir, "add", ".")
	runGit(t, rebDir, "commit", "-m", "feat")
	runGit(t, rebDir, "checkout", "main")
	writeFile(t, rebDir, "c.txt", "main\n")
	runGit(t, rebDir, "add", ".")
	runGit(t, rebDir, "commit", "-m", "main")
	runGit(t, rebDir, "checkout", "feat")
	cmd := exec.Command("git", "rebase", "main")
	cmd.Dir = rebDir
	cmd.Env = isolatedGitEnv()
	_ = cmd.Run() // expected conflict

	op := repo.DetectOperation(ctx, rebDir)
	if !strings.Contains(strings.ToLower(op), "rebase") {
		t.Fatalf("expected rebase in progress, got %q", op)
	}
}

// 14. CRLF files and files with no trailing newline.
func TestCRLFAndNoTrailingNewline(t *testing.T) {
	dir := initRepo(t)
	writeFile(t, dir, "crlf.txt", "a\r\nb\r\n")
	writeFile(t, dir, "nonl.txt", "hello")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "init")
	runGit(t, dir, "checkout", "-b", "feat")
	writeFile(t, dir, "crlf.txt", "a\r\nB\r\n")
	writeFile(t, dir, "nonl.txt", "hello world")
	writeFile(t, dir, "untracked_nonl.txt", "no newline")

	_, _, res := computeBranchDiff(t, dir, "feat", diff.ScopeAll, "")
	crlf := findFile(res, "crlf.txt")
	if crlf == nil || len(crlf.Hunks) == 0 {
		t.Fatalf("missing crlf.txt")
	}
	for _, ln := range crlf.Hunks[0].Lines {
		if strings.HasSuffix(ln.Text, "\r") {
			t.Errorf("trailing CR leaked into line %q", ln.Text)
		}
	}
	nonl := findFile(res, "nonl.txt")
	if nonl == nil || len(nonl.Hunks) == 0 {
		t.Fatalf("missing nonl.txt")
	}
	sawNoNL := false
	for _, ln := range nonl.Hunks[0].Lines {
		if ln.NoNewline {
			sawNoNL = true
		}
	}
	if !sawNoNL {
		t.Errorf("expected NoNewline=true on nonl.txt")
	}
	un := findFile(res, "untracked_nonl.txt")
	if un == nil || !un.Hunks[0].Lines[0].NoNewline {
		t.Errorf("expected NoNewline=true on untracked_nonl.txt")
	}
}

func snapshotDirHashes(t *testing.T, root string) map[string]string {
	t.Helper()
	hashes := make(map[string]string)
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			hashes[rel] = "dir"
			return nil
		}
		if info.Mode()&os.ModeSymlink != 0 {
			tgt, _ := os.Readlink(p)
			hashes[rel] = "sym:" + tgt
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		hashes[rel] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return hashes
}

// 15. Read-only proof: hash every file including .git before and after running every scope.
func TestReadOnlyProof(t *testing.T) {
	dir := initRepo(t)
	writeFile(t, dir, "a.go", "package main\nfunc main() {}\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "init")
	runGit(t, dir, "checkout", "-b", "feat")
	writeFile(t, dir, "a.go", "package main\nfunc main() { println(1) }\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "c1")
	writeFile(t, dir, "a.go", "package main\nfunc main() { println(2) }\n")
	writeFile(t, dir, "new.go", "package main\n")

	before := snapshotDirHashes(t, dir)

	for _, sc := range []diff.Scope{diff.ScopeAll, diff.ScopeCommitted, diff.ScopeUncommitted} {
		computeBranchDiff(t, dir, "feat", sc, "")
	}

	after := snapshotDirHashes(t, dir)

	if len(before) != len(after) {
		var keysBefore, keysAfter []string
		for k := range before {
			keysBefore = append(keysBefore, k)
		}
		for k := range after {
			keysAfter = append(keysAfter, k)
		}
		slices.Sort(keysBefore)
		slices.Sort(keysAfter)
		t.Fatalf("repo file set changed!\nbefore: %v\nafter:  %v", keysBefore, keysAfter)
	}
	for k, v := range before {
		if after[k] != v {
			t.Fatalf("file %s modified by read-only operations: before=%s after=%s", k, v, after[k])
		}
	}
}
