package repo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"diffdeck/internal/gitx"
)

// Worktree represents an entry from `git worktree list --porcelain -z`.
type Worktree struct {
	Path      string
	HEAD      string
	BranchRef string // e.g. refs/heads/main; empty when detached or bare
	Detached  bool
	Bare      bool
	Prunable  bool // the worktree folder is missing or cannot be located
}

// BranchInfo describes a local branch or detached worktree shown in the branch selector.
type BranchInfo struct {
	Name           string // short name or "detached @ abc1234"
	FullRef        string // refs/heads/<name> or commit SHA when detached
	TipSHA         string
	CommitTime     time.Time
	UpstreamRef    string
	Subject        string
	WorktreePath   string // non-empty when checked out in a non-prunable worktree
	IsMainWorktree bool
	IsDetached     bool
	HasUncommitted bool
	HasConflicts   bool
	Operation      string // git operation in progress in WorktreePath, e.g. "Merge in progress"
}

// BaseInfo holds the resolved base ref and merge-base details for a branch.
type BaseInfo struct {
	DisplayName     string // e.g. "main" or "origin/main"
	Ref             string // full ref, e.g. refs/remotes/origin/main
	Source          string // "manual", "pr", "upstream-head", "origin-head", "default", "upstream", "self"
	MergeBase       string // commit SHA or empty tree SHA when repo has no commits
	MergeBaseDate   string // ISO-8601 date of merge-base commit
	EmptyRepo       bool
	NoSharedHistory bool
	FullyMerged     bool
	StackedOn       *BranchInfo
	IsManual        bool
}

// RepoState summarizes worktrees, branches, and dirty status for a repository.
type RepoState struct {
	Root           string
	Branches       []BranchInfo
	Worktrees      []Worktree
	HasUncommitted bool // true if any worktree has uncommitted changes
	Operation      string
}

// ListWorktrees parses `git worktree list --porcelain -z`.
func ListWorktrees(ctx context.Context, repoPath string) ([]Worktree, error) {
	out, err := gitx.Run(ctx, repoPath, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	wts := parseWorktrees(out)
	for i := range wts {
		wt := &wts[i]
		if wt.Bare || wt.Prunable || exists(filepath.Join(wt.Path, ".git")) {
			continue
		}
		if i == 0 {
			if p := mainWorktreePath(ctx, repoPath, wt.Path); p != "" {
				wt.Path = p
				continue
			}
		}
		// Git does not mark a locked worktree as prunable when its folder is gone.
		wt.Prunable = true
	}
	return wts, nil
}

// mainWorktreePath locates the main worktree when git lists its git directory instead,
// which happens for submodules and repos created with --separate-git-dir.
func mainWorktreePath(ctx context.Context, repoPath, listed string) string {
	if !exists(listed) {
		return ""
	}
	// A submodule's git directory records its worktree in core.worktree.
	if out, err := gitx.Run(ctx, listed, "rev-parse", "--show-toplevel"); err == nil {
		return trimNewline(out)
	}
	out, err := gitx.Run(ctx, repoPath, "rev-parse", "--path-format=absolute", "--git-common-dir", "--absolute-git-dir")
	if err != nil {
		return ""
	}
	common, gitDir, _ := strings.Cut(trimNewline(out), "\n")
	if common != gitDir {
		return "" // repoPath is a linked worktree, which does not know where the main one is
	}
	if out, err = gitx.Run(ctx, repoPath, "rev-parse", "--show-toplevel"); err != nil {
		return ""
	}
	return trimNewline(out)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// trimNewline removes only the terminator git adds: folder names may end in whitespace.
func trimNewline(out []byte) string {
	return strings.TrimSuffix(string(out), "\n")
}

// repoRoot returns the worktree containing path, the main worktree when path is inside a .git
// directory, or the repository folder itself when it is bare.
func repoRoot(ctx context.Context, path string) (string, error) {
	out, err := gitx.Run(ctx, path, "rev-parse", "--show-toplevel")
	if err == nil {
		return trimNewline(out), nil
	}
	if ctx.Err() != nil || gitx.IsDubiousOwnership(err) {
		return "", err
	}
	wts, wtErr := ListWorktrees(ctx, path)
	if wtErr != nil || len(wts) == 0 || wts[0].Prunable {
		return "", err
	}
	if wts[0].Bare {
		// Prefer the folder whose .git file points at a hidden bare repo over that repo.
		if abs, absErr := filepath.Abs(path); absErr == nil && exists(filepath.Join(abs, ".git")) {
			return abs, nil
		}
	}
	return wts[0].Path, nil
}

func parseWorktrees(data []byte) []Worktree {
	var list []Worktree
	var cur *Worktree
	fields := bytes.Split(data, []byte{0})
	for _, raw := range fields {
		line := string(raw)
		if line == "" {
			if cur != nil {
				list = append(list, *cur)
				cur = nil
			}
			continue
		}
		if cur == nil {
			cur = &Worktree{}
		}
		switch {
		case strings.HasPrefix(line, "worktree "):
			cur.Path = strings.TrimPrefix(line, "worktree ")
		case strings.HasPrefix(line, "HEAD "):
			cur.HEAD = strings.TrimPrefix(line, "HEAD ")
		case strings.HasPrefix(line, "branch "):
			cur.BranchRef = strings.TrimPrefix(line, "branch ")
		case line == "detached":
			cur.Detached = true
		case line == "bare":
			cur.Bare = true
		case line == "prunable" || strings.HasPrefix(line, "prunable "):
			cur.Prunable = true
		}
	}
	if cur != nil {
		list = append(list, *cur)
	}
	return list
}

// WorktreeStatus reports dirty and conflict flags from `git status --porcelain=v2 -z`.
type WorktreeStatus struct {
	Dirty     bool
	Conflicts bool
	Raw       []byte
}

// Status runs porcelain v2 status inside wtPath, ignoring untracked nested repos/worktrees ending in `/`.
func Status(ctx context.Context, wtPath string) (WorktreeStatus, error) {
	out, err := gitx.Run(ctx, wtPath, "-c", "core.fsmonitor=false", "status", "--porcelain=v2", "-z", "--untracked-files=all")
	if err != nil {
		return WorktreeStatus{}, err
	}
	return parseStatus(out), nil
}

func parseStatus(out []byte) WorktreeStatus {
	st := WorktreeStatus{Raw: out}
	parts := bytes.Split(out, []byte{0})
	for i := 0; i < len(parts); i++ {
		rec := string(parts[i])
		if rec == "" {
			continue
		}
		switch {
		case strings.HasPrefix(rec, "u "):
			st.Dirty = true
			st.Conflicts = true
		case strings.HasPrefix(rec, "2 "):
			st.Dirty = true
			i++ // rename/copy has an extra NUL-terminated orig path
		case strings.HasPrefix(rec, "1 "):
			st.Dirty = true
		case strings.HasPrefix(rec, "? "):
			p := strings.TrimPrefix(rec, "? ")
			if !strings.HasSuffix(p, "/") {
				st.Dirty = true
			}
		}
	}
	return st
}

// DetectOperation checks for an in-progress git operation inside wtPath's gitdir.
func DetectOperation(ctx context.Context, wtPath string) string {
	out, err := gitx.Run(ctx, wtPath, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return ""
	}
	gitDir := trimNewline(out)
	checks := []struct {
		file string
		name string
	}{
		{"rebase-merge", "Rebase in progress"},
		{"rebase-apply", "Rebase in progress"},
		{"MERGE_HEAD", "Merge in progress"},
		{"CHERRY_PICK_HEAD", "Cherry-pick in progress"},
		{"REVERT_HEAD", "Revert in progress"},
		{"BISECT_LOG", "Bisect in progress"},
	}
	for _, c := range checks {
		if _, err := os.Stat(filepath.Join(gitDir, c.file)); err == nil {
			return c.name
		}
	}
	return ""
}

// InspectRepo collects worktrees, local branches, detached worktrees, and uncommitted status.
func InspectRepo(ctx context.Context, repoPath string) (*RepoState, error) {
	root, err := repoRoot(ctx, repoPath)
	if err != nil {
		return nil, err
	}
	wts, err := ListWorktrees(ctx, root)
	if err != nil {
		return nil, err
	}

	// Status walks every worktree on disk, so run them side by side.
	statuses := make([]WorktreeStatus, len(wts))
	operations := make([]string, len(wts))
	limit := make(chan struct{}, maxParallelStatus)
	var wg sync.WaitGroup
	for i, wt := range wts {
		if wt.Bare || wt.Prunable {
			continue
		}
		wg.Go(func() {
			limit <- struct{}{}
			defer func() { <-limit }()
			// A failing worktree must not hide the others: it is listed as clean.
			statuses[i], _ = Status(ctx, wt.Path)
			operations[i] = DetectOperation(ctx, wt.Path)
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	wtByBranch := make(map[string]int)
	anyDirty := false
	rootOperation := ""
	var detachedSHAs []string
	for i, wt := range wts {
		if wt.Bare || wt.Prunable {
			continue
		}
		if sameDir(wt.Path, root) {
			rootOperation = operations[i]
		}
		if wt.BranchRef != "" {
			// A branch forced into several worktrees is shown from the opened one.
			if _, dup := wtByBranch[wt.BranchRef]; !dup || sameDir(wt.Path, root) {
				wtByBranch[wt.BranchRef] = i
			}
		}
		if wt.Detached {
			detachedSHAs = append(detachedSHAs, wt.HEAD)
		}
		anyDirty = anyDirty || statuses[i].Dirty
	}
	checkedOut := func(bi *BranchInfo, i int) {
		bi.WorktreePath = wts[i].Path
		bi.IsMainWorktree = sameDir(wts[i].Path, root)
		bi.HasUncommitted = statuses[i].Dirty
		bi.HasConflicts = statuses[i].Conflicts
		bi.Operation = operations[i]
	}

	out, err := gitx.Run(ctx, root, "for-each-ref",
		"--sort=-committerdate",
		"--format=%(refname)%00%(objectname)%00%(committerdate:unix)%00%(upstream)%00%(contents:subject)%00",
		"refs/heads",
	)
	if err != nil {
		return nil, err
	}

	var branches []BranchInfo
	seenRef := make(map[string]bool)
	fields := bytes.Split(out, []byte{0})
	for i := 0; i+4 < len(fields); i += 5 {
		ref := strings.TrimLeft(string(fields[i]), "\r\n")
		if ref == "" {
			continue
		}
		sha := string(fields[i+1])
		unixSec, _ := strconv.ParseInt(strings.TrimSpace(string(fields[i+2])), 10, 64)
		upstream := string(fields[i+3])
		subject := strings.TrimRight(string(fields[i+4]), "\r\n")
		short := strings.TrimPrefix(ref, "refs/heads/")

		bi := BranchInfo{
			Name:        short,
			FullRef:     ref,
			TipSHA:      sha,
			CommitTime:  time.Unix(unixSec, 0),
			UpstreamRef: upstream,
			Subject:     subject,
		}
		if i, ok := wtByBranch[ref]; ok {
			checkedOut(&bi, i)
		}
		branches = append(branches, bi)
		seenRef[ref] = true
	}

	// Include unborn branch when a repo has no commits yet, and detached worktrees.
	detachedNames := detachedLabels(wts)
	detachedCommits := commitSummaries(ctx, root, detachedSHAs)
	for i, wt := range wts {
		if wt.Bare || wt.Prunable {
			continue
		}
		if wt.BranchRef != "" && !seenRef[wt.BranchRef] {
			bi := BranchInfo{
				Name:    strings.TrimPrefix(wt.BranchRef, "refs/heads/"),
				FullRef: wt.BranchRef,
				TipSHA:  wt.HEAD,
			}
			checkedOut(&bi, i)
			branches = append(branches, bi)
			seenRef[wt.BranchRef] = true
		}
		if wt.Detached {
			bi := BranchInfo{
				Name:       detachedNames[i],
				FullRef:    wt.HEAD,
				TipSHA:     wt.HEAD,
				IsDetached: true,
				Subject:    "(detached HEAD)",
			}
			if c, ok := detachedCommits[wt.HEAD]; ok {
				bi.CommitTime, bi.Subject = c.time, c.subject
			}
			checkedOut(&bi, i)
			branches = append(branches, bi)
		}
	}

	// Sort: branches checked out in a worktree with uncommitted changes first, then most recent commit.
	sort.SliceStable(branches, func(i, j int) bool {
		di := branches[i].WorktreePath != "" && branches[i].HasUncommitted
		dj := branches[j].WorktreePath != "" && branches[j].HasUncommitted
		if di != dj {
			return di
		}
		return branches[i].CommitTime.After(branches[j].CommitTime)
	})

	return &RepoState{
		Root:           root,
		Branches:       branches,
		Worktrees:      wts,
		HasUncommitted: anyDirty,
		Operation:      rootOperation,
	}, nil
}

const maxParallelStatus = 8

// sameDir reports whether two paths name the same folder, also when one goes through a symlink.
func sameDir(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ai, errA := os.Stat(a)
	bi, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(ai, bi)
}

// detachedLabels names each detached worktree by index. Worktrees at the same commit get as much
// of their folder path as needed to tell them apart, because branches are looked up by name.
func detachedLabels(wts []Worktree) map[int]string {
	groups := make(map[string][]int)
	for i, wt := range wts {
		if wt.Detached && !wt.Bare && !wt.Prunable {
			name := "detached @ " + wt.HEAD[:min(7, len(wt.HEAD))]
			groups[name] = append(groups[name], i)
		}
	}
	labels := make(map[int]string)
	for name, members := range groups {
		if len(members) == 1 {
			labels[members[0]] = name
			continue
		}
		for depth := 1; ; depth++ {
			seen := make(map[string]bool)
			full := true
			for _, i := range members {
				parts := strings.Split(filepath.ToSlash(wts[i].Path), "/")
				full = full && depth >= len(parts)
				labels[i] = name + " (" + strings.Join(parts[max(0, len(parts)-depth):], "/") + ")"
				seen[labels[i]] = true
			}
			if len(seen) == len(members) || full {
				break
			}
		}
	}
	return labels
}

type commitSummary struct {
	time    time.Time
	subject string
}

func commitSummaries(ctx context.Context, repoPath string, shas []string) map[string]commitSummary {
	if len(shas) == 0 {
		return nil
	}
	args := append([]string{"rev-list", "--no-walk=unsorted", "--format=%H%x00%ct%x00%s"}, shas...)
	out, err := gitx.Run(ctx, repoPath, args...)
	if err != nil {
		return nil
	}
	res := make(map[string]commitSummary)
	for line := range strings.SplitSeq(string(out), "\n") {
		f := strings.SplitN(line, "\x00", 3)
		if len(f) != 3 {
			continue // "commit <sha>" separator
		}
		sec, _ := strconv.ParseInt(f[1], 10, 64)
		res[f[0]] = commitSummary{time.Unix(sec, 0), f[2]}
	}
	return res
}

// CheckHasUncommitted does a lightweight dirty check across all non-prunable worktrees of repoPath.
func CheckHasUncommitted(ctx context.Context, repoPath string) (bool, error) {
	wts, err := ListWorktrees(ctx, repoPath)
	if err != nil {
		return false, err
	}
	for _, wt := range wts {
		if wt.Bare || wt.Prunable {
			continue
		}
		st, err := Status(ctx, wt.Path)
		if err != nil {
			continue
		}
		if st.Dirty {
			return true, nil
		}
	}
	return false, nil
}

// EmptyTreeHash computes the empty tree SHA for repoPath (supports SHA-1 and SHA-256 repos).
func EmptyTreeHash(ctx context.Context, repoPath string) (string, error) {
	out, err := gitx.Run(ctx, repoPath, "hash-object", "-t", "tree", "/dev/null")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// IsEmptyRepo reports whether HEAD points to no commits yet.
func IsEmptyRepo(ctx context.Context, repoPath string) bool {
	return isUnborn(ctx, repoPath, "HEAD")
}

func isUnborn(ctx context.Context, repoPath, ref string) bool {
	_, err := gitx.Run(ctx, repoPath, "rev-parse", "--verify", "-q", ref)
	return gitx.ExitCodeOf(err) == 1
}

// SelectBase resolves the comparison base and merge-base according to spec section 5.
func SelectBase(ctx context.Context, repoPath string, branch BranchInfo, branches []BranchInfo, manualBase, prBase string) (BaseInfo, error) {
	wtPath := branch.WorktreePath
	if wtPath == "" {
		wtPath = repoPath
	}

	// Ask about the selected branch, not HEAD: another worktree may sit on an unborn branch.
	hasTip := strings.Trim(branch.TipSHA, "0") != ""
	if !hasTip && isUnborn(ctx, wtPath, branch.FullRef) {
		emptyTree, err := EmptyTreeHash(ctx, wtPath)
		if err != nil {
			return BaseInfo{}, err
		}
		return BaseInfo{
			DisplayName: "empty tree",
			Ref:         emptyTree,
			Source:      "empty-repo",
			MergeBase:   emptyTree,
			EmptyRepo:   true,
		}, nil
	}

	var baseName, baseRef, source string
	isManual := false

	// Step 1: manual override.
	if manualBase != "" {
		resolved, ok := resolveRef(ctx, repoPath, manualBase)
		if ok {
			baseRef = resolved
			baseName = shortRefName(resolved)
			source = "manual"
			isManual = true
		}
	}

	// Step 2: open PR base branch.
	if baseRef == "" && prBase != "" {
		if ref, disp, ok := chooseBestCopy(ctx, repoPath, prBase, branch, true); ok {
			baseRef, baseName, source = ref, disp, "pr"
		}
	}

	// Step 3 & 4: automatic default branch name. A source whose branch no longer exists
	// (for example a dangling origin/HEAD after a rename) gives way to the next one.
	if baseRef == "" {
		type candidate struct{ name, source string }
		cands := make([]candidate, 0, 6)
		for _, remote := range []string{"upstream", "origin"} {
			if n := remoteHeadName(ctx, repoPath, remote); n != "" {
				cands = append(cands, candidate{n, remote + "-head"})
			}
		}
		for _, n := range []string{"main", "master", "develop", "trunk"} {
			cands = append(cands, candidate{n, "default"})
		}
		for _, c := range cands {
			// Step 6 (section 4): if selected branch is the default branch itself,
			// compare with its upstream if it has one, otherwise HEAD.
			if !branch.IsDetached && branch.Name == c.name {
				if branch.UpstreamRef != "" {
					if ref, ok := resolveRef(ctx, repoPath, branch.UpstreamRef); ok {
						baseRef, baseName, source = ref, shortRefName(ref), "upstream"
					}
				}
				break
			}
			if ref, disp, ok := chooseBestCopy(ctx, repoPath, c.name, branch, false); ok {
				baseRef, baseName, source = ref, disp, c.source
				break
			}
		}
	}
	// Lookups above treat a failed command as "no such ref"; do not turn a cancelled one into an answer.
	if err := ctx.Err(); err != nil {
		return BaseInfo{}, fmt.Errorf("select base: %w", err)
	}

	if baseRef == "" {
		baseRef = branch.FullRef
		baseName = "HEAD"
		source = "self"
	}

	info := BaseInfo{
		DisplayName: baseName,
		Ref:         baseRef,
		Source:      source,
		IsManual:    isManual,
	}

	if source == "self" {
		info.MergeBase = branch.TipSHA
		if branch.TipSHA == "" {
			if sha, err := gitx.Run(ctx, wtPath, "rev-parse", "HEAD"); err == nil {
				info.MergeBase = strings.TrimSpace(string(sha))
			}
		}
		info.MergeBaseDate = commitDateISO(ctx, repoPath, info.MergeBase)
		return info, nil
	}

	mbOut, err := gitx.Run(ctx, repoPath, "merge-base", baseRef, branch.FullRef)
	if err != nil {
		if gitx.ExitCodeOf(err) == 1 {
			info.NoSharedHistory = true
			return info, nil
		}
		return info, err
	}
	info.MergeBase = strings.TrimSpace(string(mbOut))
	info.MergeBaseDate = commitDateISO(ctx, repoPath, info.MergeBase)

	tipSHA := branch.TipSHA
	if tipSHA == "" {
		if sha, err := gitx.Run(ctx, wtPath, "rev-parse", branch.FullRef); err == nil {
			tipSHA = strings.TrimSpace(string(sha))
		}
	}
	if tipSHA != "" && info.MergeBase == tipSHA && shortRefName(baseRef) != branch.Name {
		info.FullyMerged = true
	}

	if !branch.IsDetached && info.MergeBase != "" {
		info.StackedOn = findStackedBranch(ctx, repoPath, branch, baseRef, info.MergeBase, branches)
	}
	if err := ctx.Err(); err != nil {
		return BaseInfo{}, fmt.Errorf("select base: %w", err)
	}
	return info, nil
}

func remoteHeadName(ctx context.Context, repoPath, remote string) string {
	out, err := gitx.Run(ctx, repoPath, "symbolic-ref", "-q", "refs/remotes/"+remote+"/HEAD")
	if err != nil {
		return ""
	}
	ref := strings.TrimSpace(string(out))
	prefix := "refs/remotes/" + remote + "/"
	if !strings.HasPrefix(ref, prefix) {
		return ""
	}
	return strings.TrimPrefix(ref, prefix)
}

// refSHAs returns the object names of those refs that exist, using one git process.
func refSHAs(ctx context.Context, repoPath string, refs ...string) map[string]string {
	found := make(map[string]string, len(refs))
	args := append([]string{"for-each-ref", "--format=%(refname) %(objectname)"}, refs...)
	out, err := gitx.Run(ctx, repoPath, args...)
	if err != nil {
		return found
	}
	// Patterns also match everything below a folder, so keep exact names only.
	for line := range strings.SplitSeq(string(out), "\n") {
		if ref, sha, ok := strings.Cut(line, " "); ok && slices.Contains(refs, ref) {
			found[ref] = sha
		}
	}
	return found
}

func resolveRef(ctx context.Context, repoPath, ref string) (string, bool) {
	if ref == "" || ref[0] == '-' || ref[0] == '^' {
		return "", false
	}
	// The picker offers short branch names; git itself would prefer a tag with the same name.
	branchCopies := []string{"refs/heads/" + ref, "refs/remotes/" + ref}
	if strings.HasPrefix(ref, "refs/") {
		branchCopies = []string{ref}
	}
	remoteCopies := []string{"refs/remotes/upstream/" + ref, "refs/remotes/origin/" + ref}
	found := refSHAs(ctx, repoPath, append(slices.Clone(branchCopies), remoteCopies...)...)
	for _, cand := range branchCopies {
		// Remote HEAD goes through rev-parse below, which names the branch it points to.
		if found[cand] != "" && !strings.HasSuffix(cand, "/HEAD") {
			return cand, true
		}
	}
	if _, err := gitx.Run(ctx, repoPath, "rev-parse", "--verify", "-q", ref+"^{commit}"); err == nil {
		if full, err := gitx.Run(ctx, repoPath, "rev-parse", "--symbolic-full-name", ref); err == nil {
			s := strings.TrimSpace(string(full))
			if s != "" {
				return s, true
			}
		}
		return ref, true
	}
	for _, cand := range remoteCopies {
		if found[cand] != "" {
			return cand, true
		}
	}
	return "", false
}

// chooseBestCopy compares upstream/<name>, origin/<name>, and refs/heads/<name>,
// returning the copy with the lowest `rev-list --count <copy>..<branch>`.
// On a tie, upstream wins, then origin, then local.
// For a PR base, copies of the selected branch itself are skipped: a fork's main
// proposed into upstream's main must not be compared with itself.
func chooseBestCopy(ctx context.Context, repoPath, name string, branch BranchInfo, isPR bool) (ref, display string, ok bool) {
	candidates := []struct{ ref, display string }{
		{"refs/remotes/upstream/" + name, "upstream/" + name},
		{"refs/remotes/origin/" + name, "origin/" + name},
		{"refs/heads/" + name, name},
	}
	shas := refSHAs(ctx, repoPath, candidates[0].ref, candidates[1].ref, candidates[2].ref)
	if isPR && !branch.IsDetached {
		delete(shas, branch.FullRef)
		if branch.Name == name {
			delete(shas, branch.UpstreamRef)
		}
	}
	distinct := make(map[string]bool)
	for _, sha := range shas {
		distinct[sha] = true
	}
	bestCount := -1
	for _, c := range candidates {
		sha := shas[c.ref]
		if sha == "" {
			continue
		}
		if len(distinct) == 1 {
			return c.ref, c.display, true // nothing to compare: priority order decides
		}
		cntOut, err := gitx.Run(ctx, repoPath, "rev-list", "--count", sha+".."+branch.FullRef)
		cnt := -1
		if err == nil {
			cnt, err = strconv.Atoi(strings.TrimSpace(string(cntOut)))
		}
		if err != nil {
			if !ok { // usable only if no other copy can be measured
				ref, display, ok = c.ref, c.display, true
			}
			continue
		}
		if !ok || bestCount < 0 || cnt < bestCount {
			bestCount, ref, display, ok = cnt, c.ref, c.display, true
		}
	}
	return ref, display, ok
}

func shortRefName(ref string) string {
	switch {
	case strings.HasPrefix(ref, "refs/heads/"):
		return strings.TrimPrefix(ref, "refs/heads/")
	case strings.HasPrefix(ref, "refs/remotes/"):
		return strings.TrimPrefix(ref, "refs/remotes/")
	default:
		return ref
	}
}

func commitDateISO(ctx context.Context, repoPath, sha string) string {
	if sha == "" {
		return ""
	}
	out, err := gitx.Run(ctx, repoPath, "rev-list", "-n", "1", "--format=%cI", sha)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) >= 2 {
		return strings.TrimSpace(lines[1])
	}
	return ""
}

// findStackedBranch returns the branch the selected one is built on: a strict ancestor of selected
// that is not part of the base, with the most commits ahead of it.
func findStackedBranch(ctx context.Context, repoPath string, selected BranchInfo, baseRef, mb string, branches []BranchInfo) *BranchInfo {
	baseShort := shortRefName(baseRef)
	if idx := strings.IndexByte(baseShort, '/'); idx >= 0 && (strings.HasPrefix(baseRef, "refs/remotes/origin/") || strings.HasPrefix(baseRef, "refs/remotes/upstream/")) {
		baseShort = baseShort[idx+1:]
	}
	if len(branches) < 2 || selected.TipSHA == mb {
		return nil
	}
	// One walk of base..selected answers both questions for every branch at once.
	out, err := gitx.Run(ctx, repoPath, "rev-list", "--parents", selected.FullRef, "^"+baseRef)
	if err != nil {
		return nil
	}
	index := make(map[string]int)
	var parents [][]string
	for line := range strings.SplitSeq(string(out), "\n") {
		if f := strings.Fields(line); len(f) > 0 {
			index[f[0]] = len(parents)
			parents = append(parents, f[1:])
		}
	}
	visited := make([]int, len(parents)) // number of the last walk that reached the commit
	walk := 0
	countAhead := func(start int) int {
		walk++
		visited[start] = walk
		queue := []int{start}
		for n := 0; n < len(queue); n++ {
			for _, p := range parents[queue[n]] {
				if i, ok := index[p]; ok && visited[i] != walk {
					visited[i] = walk
					queue = append(queue, i)
				}
			}
		}
		return len(queue)
	}

	var best *BranchInfo
	bestAhead := 0
	for _, cand := range branches {
		if cand.IsDetached || cand.FullRef == selected.FullRef || cand.TipSHA == selected.TipSHA || cand.Name == baseShort {
			continue
		}
		start, ok := index[cand.TipSHA]
		if !ok {
			continue
		}
		if ahead := countAhead(start); ahead > bestAhead {
			best, bestAhead = &cand, ahead
		}
	}
	return best
}

// ListCandidateBases returns all local and remote-tracking branch refs for the base picker.
func ListCandidateBases(ctx context.Context, repoPath string) ([]string, error) {
	out, err := gitx.Run(ctx, repoPath, "for-each-ref", "--sort=-committerdate", "--format=%(refname)", "refs/heads", "refs/remotes")
	if err != nil {
		return nil, err
	}
	var refs []string
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasSuffix(line, "/HEAD") {
			continue
		}
		refs = append(refs, shortRefName(line))
	}
	return refs, nil
}

// RemoteURL returns the configured URL for remoteName, or "" if unset.
func RemoteURL(ctx context.Context, repoPath, remoteName string) string {
	out, err := gitx.Run(ctx, repoPath, "remote", "get-url", remoteName)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// DiscoverRepos returns the repo root if path is inside a repo, otherwise scans up to 3 levels down.
func DiscoverRepos(path string) ([]string, bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, false, err
	}
	if !info.IsDir() {
		path = filepath.Dir(path)
	}
	if root, err := repoRoot(context.Background(), path); err == nil {
		return []string{root}, true, nil
	} else if gitx.IsDubiousOwnership(err) {
		return nil, false, err
	}

	// WalkDir does not enter a root that is a symlink, and depth needs an absolute path.
	if path, err = filepath.Abs(path); err != nil {
		return nil, false, err
	}
	if path, err = filepath.EvalSymlinks(path); err != nil {
		return nil, false, err
	}

	skip := map[string]bool{
		"node_modules": true,
		".venv":        true,
		"vendor":       true,
		".git":         true,
	}
	baseDepth := strings.Count(filepath.Clean(path), string(os.PathSeparator))
	var found []string
	walkErr := filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrPermission) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if p != path {
			if skip[d.Name()] {
				return fs.SkipDir
			}
			depth := strings.Count(filepath.Clean(p), string(os.PathSeparator)) - baseDepth
			if depth > 3 {
				return fs.SkipDir
			}
		}
		if _, err := os.Lstat(filepath.Join(p, ".git")); err == nil || looksBare(p) {
			found = append(found, p)
			return fs.SkipDir
		}
		return nil
	})
	sort.Strings(found)
	return found, false, walkErr
}

// looksBare applies git's own test for a repository directory.
func looksBare(dir string) bool {
	return exists(filepath.Join(dir, "HEAD")) && exists(filepath.Join(dir, "objects")) && exists(filepath.Join(dir, "refs"))
}
