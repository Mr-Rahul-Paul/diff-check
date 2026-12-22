package repo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var bg = context.Background()

func inspect(t *testing.T, path string) *RepoState {
	t.Helper()
	st, err := InspectRepo(bg, path)
	if err != nil {
		t.Fatalf("InspectRepo(%s): %v", path, err)
	}
	return st
}

func selectBase(t *testing.T, st *RepoState, branch, manual, pr string) BaseInfo {
	t.Helper()
	b, err := SelectBase(bg, st.Root, mustBranch(t, st, branch), st.Branches, manual, pr)
	if err != nil {
		t.Fatalf("SelectBase(%s): %v", branch, err)
	}
	return b
}

func setRef(t *testing.T, dir, ref, target string) {
	t.Helper()
	git(t, dir, "update-ref", ref, target)
}

func setRemoteHead(t *testing.T, dir, remote, name string) {
	t.Helper()
	git(t, dir, "symbolic-ref", "refs/remotes/"+remote+"/HEAD", "refs/remotes/"+remote+"/"+name)
}

func TestInspectFromSubdirAndGitDir(t *testing.T) {
	dir := newRepo(t)
	write(t, dir, "sub/deep/a.txt", "a\n")
	commitAll(t, dir, "subject line")
	write(t, dir, "sub/new.txt", "x\n")
	for _, p := range []string{dir, filepath.Join(dir, "sub", "deep"), filepath.Join(dir, ".git")} {
		st := inspect(t, p)
		b := mustBranch(t, st, "main")
		if st.Root != dir || !b.IsMainWorktree || !b.HasUncommitted || !st.HasUncommitted || b.WorktreePath != dir || b.Subject != "subject line" {
			t.Errorf("from %s: root %q branch %+v", p, st.Root, b)
		}
	}
}

func TestInspectFromLinkedWorktree(t *testing.T) {
	dir := newRepo(t)
	write(t, dir, "a.txt", "a\n")
	commitAll(t, dir, "init")
	wt := filepath.Join(filepath.Dir(dir), "wt with space ")
	git(t, dir, "worktree", "add", "-q", wt, "-b", "feat")
	write(t, wt, "b.txt", "b\n")
	st := inspect(t, wt)
	feat, main := mustBranch(t, st, "feat"), mustBranch(t, st, "main")
	if st.Root != wt || feat.WorktreePath != wt || !feat.HasUncommitted || main.WorktreePath != dir || main.HasUncommitted {
		t.Fatalf("root %q feat %+v main %+v", st.Root, feat, main)
	}
	if roots, single, err := DiscoverRepos(wt); err != nil || !single || !slices.Equal(roots, []string{wt}) {
		t.Fatalf("DiscoverRepos = %q %v %v", roots, single, err)
	}
}

func TestInspectBareRepo(t *testing.T) {
	src := newRepo(t)
	write(t, src, "a.txt", "a\n")
	commitAll(t, src, "init")
	git(t, src, "checkout", "-q", "-b", "feat")
	write(t, src, "b.txt", "b\n")
	commitAll(t, src, "feat")
	parent := filepath.Dir(src)

	bare := filepath.Join(parent, "bare.git")
	git(t, parent, "clone", "-q", "--bare", src, bare)
	st := inspect(t, bare)
	if st.Root != bare || len(st.Branches) != 2 {
		t.Fatalf("bare: root %q branches %+v", st.Root, st.Branches)
	}
	if b := selectBase(t, st, "feat", "", ""); b.DisplayName != "main" || b.EmptyRepo {
		t.Fatalf("bare base = %+v", b)
	}

	// Common agent layout: project/.bare, project/.git pointing to it, worktrees beside them.
	proj := filepath.Join(parent, "proj")
	write(t, proj, ".git", "gitdir: ./.bare\n")
	git(t, parent, "clone", "-q", "--bare", src, filepath.Join(proj, ".bare"))
	wt := filepath.Join(proj, "feat")
	git(t, proj, "worktree", "add", "-q", wt, "feat")
	write(t, wt, "c.txt", "c\n")
	st = inspect(t, proj)
	if b := mustBranch(t, st, "feat"); st.Root != proj || b.WorktreePath != wt || !b.HasUncommitted {
		t.Fatalf("container: root %q feat %+v", st.Root, b)
	}
	if roots, single, err := DiscoverRepos(proj); err != nil || !single || !slices.Equal(roots, []string{proj}) {
		t.Fatalf("DiscoverRepos(container) = %q %v %v", roots, single, err)
	}
}

// git reports the git directory instead of the worktree for submodules and --separate-git-dir repos.
func TestMainWorktreePathForSubmoduleAndSeparateGitDir(t *testing.T) {
	src := newRepo(t)
	write(t, src, "a.txt", "a\n")
	commitAll(t, src, "init")
	parent := filepath.Dir(src)

	super := filepath.Join(parent, "super")
	git(t, parent, "init", "-q", "-b", "main", super)
	git(t, super, "-c", "protocol.file.allow=always", "submodule", "add", "-q", src, "sub")
	sep := filepath.Join(parent, "sep")
	git(t, parent, "init", "-q", "-b", "main", "--separate-git-dir="+filepath.Join(parent, "sepgit"), sep)
	write(t, sep, "a.txt", "a\n")
	commitAll(t, sep, "init")

	for _, dir := range []string{filepath.Join(super, "sub"), sep} {
		write(t, dir, "new.txt", "n\n")
		st := inspect(t, dir)
		b := mustBranch(t, st, "main")
		if b.WorktreePath != dir || !b.IsMainWorktree || !b.HasUncommitted {
			t.Errorf("%s: %+v", dir, b)
		}
		if dirty, err := CheckHasUncommitted(bg, dir); err != nil || !dirty {
			t.Errorf("%s: CheckHasUncommitted = %v %v", dir, dirty, err)
		}
	}

	// From a linked worktree the main worktree of a separate-git-dir repo cannot be located:
	// its branch must not claim the git directory as a checkout.
	linked := filepath.Join(parent, "seplinked")
	git(t, sep, "worktree", "add", "-q", linked, "-b", "feat")
	if b := mustBranch(t, inspect(t, linked), "main"); b.WorktreePath != "" {
		t.Errorf("main claims worktree %q", b.WorktreePath)
	}
}

func TestMissingWorktreeDirIsNotCheckedOut(t *testing.T) {
	dir := newRepo(t)
	write(t, dir, "a.txt", "a\n")
	commitAll(t, dir, "init")
	for _, lock := range []bool{false, true} {
		name := fmt.Sprintf("gone-%v", lock)
		wt := filepath.Join(filepath.Dir(dir), name)
		git(t, dir, "worktree", "add", "-q", wt, "-b", name)
		if lock {
			git(t, dir, "worktree", "lock", wt)
		}
		if err := os.RemoveAll(wt); err != nil {
			t.Fatal(err)
		}
		if b := mustBranch(t, inspect(t, dir), name); b.WorktreePath != "" {
			t.Errorf("%s: deleted folder still reported as checkout %q", name, b.WorktreePath)
		}
	}
}

// Several agents often start detached at the same commit; each must be selectable by name.
func TestDetachedWorktrees(t *testing.T) {
	dir := newRepo(t)
	write(t, dir, "a.txt", "a\n")
	commitAll(t, dir, "first")
	sha := commitAll(t, dir, "détaché subject")
	var paths []string
	for _, p := range []string{"one/repo", "two/repo"} {
		wt := filepath.Join(filepath.Dir(dir), p)
		git(t, dir, "worktree", "add", "-q", "--detach", wt, sha)
		paths = append(paths, wt)
	}
	st := inspect(t, dir)
	names := map[string]bool{}
	for _, b := range st.Branches {
		if !b.IsDetached {
			continue
		}
		names[b.Name] = true
		if !strings.HasPrefix(b.Name, "detached @ "+sha[:7]) || b.Subject != "détaché subject" || time.Since(b.CommitTime) > time.Hour || !slices.Contains(paths, b.WorktreePath) {
			t.Errorf("detached entry %+v", b)
		}
	}
	if len(names) != 2 {
		t.Fatalf("detached names not unique: %v", names)
	}

	git(t, paths[1], "checkout", "-q", "HEAD~1")
	if _, ok := branchNamed(inspect(t, dir), "detached @ "+sha[:7]); !ok {
		t.Error("a unique detached worktree should keep the plain name")
	}
}

func TestBranchForcedIntoTwoWorktreesPrefersOpenedOne(t *testing.T) {
	dir := newRepo(t)
	commitAll(t, dir, "init")
	git(t, dir, "worktree", "add", "-q", "-f", filepath.Join(filepath.Dir(dir), "copy"), "main")
	if b := mustBranch(t, inspect(t, dir), "main"); b.WorktreePath != dir || !b.IsMainWorktree {
		t.Fatalf("main = %+v", b)
	}
}

func TestOperationPerWorktree(t *testing.T) {
	dir := newRepo(t)
	write(t, dir, "a.txt", "a\n")
	commitAll(t, dir, "init")
	wt := filepath.Join(filepath.Dir(dir), "wt")
	git(t, dir, "worktree", "add", "-q", wt, "-b", "feat")
	write(t, wt, "a.txt", "feat\n")
	commitAll(t, wt, "feat")
	write(t, dir, "a.txt", "main\n")
	commitAll(t, dir, "main")
	if out, err := runLoose(wt, "merge", "main"); err == nil {
		t.Fatalf("expected conflict, got %s", out)
	}
	st := inspect(t, dir)
	feat := mustBranch(t, st, "feat")
	if st.Operation != "" || !feat.HasConflicts || DetectOperation(bg, wt) != "Merge in progress" {
		t.Fatalf("root op %q, feat %+v", st.Operation, feat)
	}
	if feat.Operation != "Merge in progress" || mustBranch(t, st, "main").Operation != "" {
		t.Fatalf("feat op %q", feat.Operation)
	}
}

func TestUnbornAndOrphan(t *testing.T) {
	dir := newRepo(t)
	write(t, dir, "a.txt", "a\n")
	st := inspect(t, dir)
	b := selectBase(t, st, "main", "", "")
	if !b.EmptyRepo || b.MergeBase != "4b825dc642cb6eb9a060e54bf8d69288fbee4904" {
		t.Fatalf("empty repo base = %+v", b)
	}

	// An orphan checkout in the opened worktree must not make every other branch look empty.
	commitAll(t, dir, "init")
	git(t, dir, "checkout", "-q", "-b", "feat")
	write(t, dir, "b.txt", "b\n")
	commitAll(t, dir, "feat")
	git(t, dir, "checkout", "-q", "--orphan", "fresh")
	st = inspect(t, dir)
	if b := selectBase(t, st, "feat", "", ""); b.EmptyRepo || b.Ref != "refs/heads/main" {
		t.Errorf("feat base = %+v", b)
	}
	if b := selectBase(t, st, "fresh", "", ""); !b.EmptyRepo {
		t.Errorf("fresh base = %+v", b)
	}
}

// baseFixture: main has commits c0..c3; feat branches from c2 with one commit.
func baseFixture(t *testing.T) (dir string, c [4]string) {
	dir = newRepo(t)
	for i := range c {
		write(t, dir, "a.txt", fmt.Sprintf("%d\n", i))
		c[i] = commitAll(t, dir, fmt.Sprintf("c%d", i))
	}
	git(t, dir, "checkout", "-q", "-b", "feat", c[2])
	write(t, dir, "f.txt", "f\n")
	commitAll(t, dir, "feat")
	return dir, c
}

func TestSelectBaseCopies(t *testing.T) {
	tests := []struct {
		name                    string
		local, origin, upstream int // commit index, -1 absent
		wantRef                 string
		wantMB                  int
	}{
		{"origin newest", 0, 2, 1, "refs/remotes/origin/main", 2},
		{"upstream newest", 0, 1, 2, "refs/remotes/upstream/main", 2},
		{"local newest", 2, 0, 1, "refs/heads/main", 2},
		{"tie all", 2, 2, 2, "refs/remotes/upstream/main", 2},
		{"tie past fork point", 2, 3, -1, "refs/remotes/origin/main", 2},
		{"tie origin local", 1, 1, 0, "refs/remotes/origin/main", 1},
		{"local only", 3, -1, -1, "refs/heads/main", 2},
		{"remote only", -1, 1, -1, "refs/remotes/origin/main", 1},
	}
	dir, c := baseFixture(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for ref, i := range map[string]int{"refs/heads/main": tt.local, "refs/remotes/origin/main": tt.origin, "refs/remotes/upstream/main": tt.upstream} {
				if i < 0 {
					git(t, dir, "update-ref", "-d", ref)
				} else {
					setRef(t, dir, ref, c[i])
				}
			}
			b := selectBase(t, inspect(t, dir), "feat", "", "")
			if b.Ref != tt.wantRef || b.MergeBase != c[tt.wantMB] || b.Source != "default" || b.MergeBaseDate == "" {
				t.Errorf("got %+v, want ref %s mb c%d", b, tt.wantRef, tt.wantMB)
			}
		})
	}
}

func TestSelectBaseSourceOrder(t *testing.T) {
	dir, c := baseFixture(t)
	setRef(t, dir, "refs/remotes/origin/dev", c[1])
	setRef(t, dir, "refs/remotes/upstream/next", c[0])
	want := func(source, ref, manual, pr string) {
		t.Helper()
		if b := selectBase(t, inspect(t, dir), "feat", manual, pr); b.Source != source || b.Ref != ref || b.IsManual != (source == "manual") {
			t.Errorf("want %s %s, got %+v", source, ref, b)
		}
	}
	want("default", "refs/heads/main", "", "")
	setRemoteHead(t, dir, "origin", "dev")
	want("origin-head", "refs/remotes/origin/dev", "", "")
	setRemoteHead(t, dir, "upstream", "next")
	want("upstream-head", "refs/remotes/upstream/next", "", "")
	want("pr", "refs/heads/main", "", "main")
	want("manual", "refs/remotes/origin/dev", "origin/dev", "main")
	want("manual", "refs/remotes/origin/dev", "dev", "")
	want("manual", c[1], c[1], "")
	want("upstream-head", "refs/remotes/upstream/next", "no-such-ref", "")
	want("upstream-head", "refs/remotes/upstream/next", "--all", "")
	want("upstream-head", "refs/remotes/upstream/next", "^main", "")

	// The remote's default branch was renamed and pruned: its HEAD dangles, so try the next source.
	git(t, dir, "update-ref", "-d", "refs/remotes/upstream/next")
	want("origin-head", "refs/remotes/origin/dev", "", "")
	git(t, dir, "update-ref", "-d", "refs/remotes/origin/dev")
	want("default", "refs/heads/main", "", "")
}

func TestManualBasePrefersBranchOverTag(t *testing.T) {
	dir, c := baseFixture(t)
	git(t, dir, "tag", "main", c[0])
	setRef(t, dir, "refs/heads/release", c[1])
	git(t, dir, "tag", "release", c[0])
	git(t, dir, "tag", "v1", c[0])
	st := inspect(t, dir)
	if b := selectBase(t, st, "feat", "main", ""); b.MergeBase != c[2] || b.DisplayName != "main" {
		t.Errorf("main: %+v", b)
	}
	if b := selectBase(t, st, "feat", "release", ""); b.MergeBase != c[1] {
		t.Errorf("release: %+v", b)
	}
	if b := selectBase(t, st, "feat", "v1", ""); b.MergeBase != c[0] || !b.IsManual {
		t.Errorf("v1: %+v", b)
	}
}

func TestSelectedDefaultBranch(t *testing.T) {
	dir, c := baseFixture(t)
	st := inspect(t, dir)
	if b := selectBase(t, st, "main", "", ""); b.Source != "self" || b.DisplayName != "HEAD" || b.MergeBase != c[3] {
		t.Errorf("no upstream: %+v", b)
	}
	git(t, dir, "remote", "add", "origin", "https://example.invalid/x.git")
	setRef(t, dir, "refs/remotes/origin/main", c[1])
	git(t, dir, "config", "branch.main.remote", "origin")
	git(t, dir, "config", "branch.main.merge", "refs/heads/main")
	st = inspect(t, dir)
	if b := selectBase(t, st, "main", "", ""); b.Source != "upstream" || b.Ref != "refs/remotes/origin/main" || b.MergeBase != c[1] {
		t.Errorf("with upstream: %+v", b)
	}
	// Fork's main with a PR into upstream's main: never compare the branch with itself or its own pushed copy.
	setRef(t, dir, "refs/remotes/origin/main", c[3])
	setRef(t, dir, "refs/remotes/upstream/main", c[0])
	if b := selectBase(t, st, "main", "", "main"); b.Source != "pr" || b.Ref != "refs/remotes/upstream/main" || b.MergeBase != c[0] {
		t.Errorf("fork PR: %+v", b)
	}
}

func TestMergedAndUnrelated(t *testing.T) {
	dir, c := baseFixture(t)
	setRef(t, dir, "refs/heads/old", c[1])
	git(t, dir, "checkout", "-q", "--orphan", "alien")
	commitAll(t, dir, "alien")
	st := inspect(t, dir)
	if b := selectBase(t, st, "old", "", ""); !b.FullyMerged || b.MergeBase != c[1] {
		t.Errorf("merged: %+v", b)
	}
	if b := selectBase(t, st, "alien", "", ""); !b.NoSharedHistory || b.MergeBase != "" || b.EmptyRepo {
		t.Errorf("unrelated: %+v", b)
	}
}

func TestStackedOn(t *testing.T) {
	dir, _ := baseFixture(t) // feat: +1 on main
	git(t, dir, "checkout", "-q", "-b", "mid")
	commitAll(t, dir, "mid")
	git(t, dir, "branch", "side")
	git(t, dir, "checkout", "-q", "side")
	commitAll(t, dir, "side only")
	git(t, dir, "checkout", "-q", "-b", "top", "mid")
	git(t, dir, "branch", "same-tip")
	commitAll(t, dir, "top")
	git(t, dir, "branch", "alias")
	st := inspect(t, dir)
	for branch, want := range map[string]string{"top": "mid|same-tip", "side": "mid|same-tip", "mid": "feat", "feat": "", "main": ""} {
		got := ""
		if s := selectBase(t, st, branch, "", "").StackedOn; s != nil {
			got = s.Name
		}
		if !slices.Contains(strings.Split(want, "|"), got) {
			t.Errorf("%s stacked on %q, want %q", branch, got, want)
		}
	}
	// A merge brings in a branch with more commits ahead than the nearest parent.
	git(t, dir, "checkout", "-q", "-b", "long", "main")
	for i := range 5 {
		commitAll(t, dir, fmt.Sprint("long", i))
	}
	git(t, dir, "checkout", "-q", "top")
	git(t, dir, "merge", "-q", "-m", "merge long", "long")
	if s := selectBase(t, inspect(t, dir), "top", "", "").StackedOn; s == nil || s.Name != "long" {
		t.Errorf("after merge stacked on %+v, want long", s)
	}
}

func TestSelectBaseCancelled(t *testing.T) {
	dir, _ := baseFixture(t)
	st := inspect(t, dir)
	ctx, cancel := context.WithCancel(bg)
	cancel()
	for _, name := range []string{"feat", "main"} {
		if b, err := SelectBase(ctx, st.Root, mustBranch(t, st, name), st.Branches, "", ""); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: cancelled SelectBase returned %+v, %v", name, b, err)
		}
	}
	if _, err := InspectRepo(ctx, dir); !errors.Is(err, context.Canceled) {
		t.Errorf("InspectRepo: %v", err)
	}
}

func TestStatusNestedRepoAndOddNames(t *testing.T) {
	dir := newRepo(t)
	write(t, dir, "a.txt", "a\n")
	commitAll(t, dir, "init")
	git(t, dir, "init", "-q", "nested")
	write(t, dir, "nested/x", "x\n")
	if st, err := Status(bg, dir); err != nil || st.Dirty {
		t.Errorf("nested repo made worktree dirty: %+v %v", st, err)
	}
	write(t, dir, "u odd\n\"name\t*", "x\n") // must not read as an unmerged "u " record
	if st, err := Status(bg, dir); err != nil || !st.Dirty || st.Conflicts {
		t.Errorf("odd name: %+v %v", st, err)
	}
	git(t, dir, "add", "--", "a.txt", "u odd\n\"name\t*")
	git(t, dir, "commit", "-q", "-m", "odd")
	git(t, dir, "mv", "u odd\n\"name\t*", "u other")
	if st, err := Status(bg, dir); err != nil || !st.Dirty || st.Conflicts {
		t.Errorf("rename: %+v %v", st, err)
	}
}

func TestReadOnly(t *testing.T) {
	dir, _ := baseFixture(t)
	os.Chtimes(filepath.Join(dir, "a.txt"), time.Now(), time.Now().Add(-time.Hour)) // stat-dirty: git would like to refresh the index
	snap := func() string {
		var sb strings.Builder
		filepath.Walk(filepath.Join(dir, ".git"), func(p string, fi os.FileInfo, err error) error {
			fmt.Fprintln(&sb, p, fi.Size(), fi.ModTime().UnixNano())
			return nil
		})
		return sb.String()
	}
	before := snap()
	st := inspect(t, dir)
	selectBase(t, st, "feat", "", "")
	if snap() != before {
		t.Error("inspection changed files under .git")
	}
}

func TestDiscoverRepos(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"a", "x/y/three", "x/y/z/four", "node_modules/skip", "trailing "} {
		git(t, root, "init", "-q", filepath.Join(root, p))
	}
	git(t, root, "init", "-q", "--bare", filepath.Join(root, "b.git"))
	want := []string{filepath.Join(root, "a"), filepath.Join(root, "b.git"), filepath.Join(root, "trailing "), filepath.Join(root, "x/y/three")}
	got, single, err := DiscoverRepos(root)
	if err != nil || single || !slices.Equal(got, want) {
		t.Errorf("got %q %v %v\nwant %q", got, single, err, want)
	}

	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := DiscoverRepos(link); len(got) != len(want) {
		t.Errorf("through symlink: %q", got)
	}
	t.Chdir(root)
	if got, _, _ := DiscoverRepos("."); !slices.Equal(got, want) {
		t.Errorf("relative path: %q", got)
	}
	if got, single, _ := DiscoverRepos(filepath.Join(root, "trailing ")); !single || got[0] != filepath.Join(root, "trailing ") {
		t.Errorf("trailing space lost: %q", got)
	}
}
