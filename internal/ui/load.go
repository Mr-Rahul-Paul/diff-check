package ui

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"diffdeck/internal/diff"
	"diffdeck/internal/gitx"
	"diffdeck/internal/repo"
	"diffdeck/internal/review"
	"diffdeck/internal/store"
)

// snapshot is everything on screen for one repo, branch and scope. A snapshot is never changed
// after it reaches the UI goroutine: a background load works on its own copies of the files and
// publishes a new snapshot.
type snapshot struct {
	repo           string
	rs             *repo.RepoState
	branch         repo.BranchInfo
	base           repo.BaseInfo
	bases          []string
	scope          diff.Scope
	res            *diff.DiffResult
	files          []*review.FileReview
	added, removed int
	finger         string
	incomplete     bool            // git failed on some files
	ignored        []string        // names git ignores, not part of the diff
	ignoredKnown   bool            // false until that list is read
	trackedIgnored map[string]bool // changed files that match an ignore rule but are in git
	absent         bool            // because a partial clone lacks their contents
}

// fileContent is the full text of a file near the viewport, for colours and hidden lines.
type fileContent struct {
	hash   string
	lines  []string
	loaded bool
	syntax *fileSyntax
}

func copyFiles(in []*review.FileReview) []*review.FileReview {
	out := make([]*review.FileReview, len(in))
	for i, fr := range in {
		c, f := *fr, *fr.File
		c.File = &f
		out[i] = &c
	}
	return out
}

type loadRequest struct {
	gen       uint64
	repo      string
	branch    string // full ref or name; empty picks the checked-out branch
	worktree  string
	scope     diff.Scope
	overrides store.State
	prBase    string
	prBranch  string
	tabWidth  int
	keep      bool
	big       map[string]bool // large files the user has opened
	root      string          // what the last snapshot looked at, to take the fingerprint early
}

// reload recomputes the diff in the background. With keep, the old diff stays on screen until
// the new one is complete and the reading position is preserved.
func (a *App) reload(keep bool) {
	if a.repoPath == "" {
		return
	}
	if a.cancel != nil {
		a.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	a.gen++
	rq := loadRequest{
		gen: a.gen, repo: a.repoPath, branch: a.wantRef, worktree: a.wantTree, scope: a.scope,
		overrides: store.State{BaseOverrides: a.st.Clone().BaseOverrides},
		tabWidth:  a.cfg.TabWidth, keep: keep, big: maps.Clone(a.bigLoaded), root: a.repoPath,
	}
	if a.snap != nil && a.snap.repo == a.repoPath {
		rq.root = a.snap.rs.Root
	}
	if a.prInfo != nil && a.snap != nil {
		rq.prBase, rq.prBranch = a.prInfo.BaseRefName, a.snap.branch.FullRef
	}
	gen := a.gen
	time.AfterFunc(150*time.Millisecond, func() {
		a.onUI(func() {
			if a.gen == gen && a.pending && !keep {
				a.view.setLoading(true)
			}
		})
	})
	a.pending = true
	go a.load(ctx, rq)
}

// stopLoading drops the load in progress and whatever it would still publish.
func (a *App) stopLoading() {
	if a.cancel != nil {
		a.cancel()
	}
	a.gen++
	a.pending = false
}

// publish runs f on the UI goroutine unless a newer load has started.
func (a *App) publish(gen uint64, f func()) {
	a.onUI(func() {
		if a.gen == gen {
			f()
		}
	})
}

// pickBranch finds the entry to show. A checked-out worktree is followed when its branch changes
// (git switch, a new commit on a detached HEAD, a rebase): the work to review is in that folder.
func pickBranch(rs *repo.RepoState, want, tree string) (repo.BranchInfo, bool) {
	tests := []func(b *repo.BranchInfo) bool{
		func(b *repo.BranchInfo) bool { return tree != "" && b.WorktreePath == tree },
		func(b *repo.BranchInfo) bool { return want != "" && (b.FullRef == want || b.Name == want) },
		func(b *repo.BranchInfo) bool { return b.IsMainWorktree },
		func(b *repo.BranchInfo) bool { return true },
	}
	for _, ok := range tests {
		for i := range rs.Branches {
			if ok(&rs.Branches[i]) {
				return rs.Branches[i], true
			}
		}
	}
	return repo.BranchInfo{}, false
}

// branchKey names a branch in the saved state. The name of a detached worktree contains its
// commit and changes with every commit, so its folder is used instead.
func branchKey(b *repo.BranchInfo) string {
	if b.IsDetached && b.WorktreePath != "" {
		return "detached @ " + b.WorktreePath
	}
	return b.Name
}

func (a *App) load(ctx context.Context, rq loadRequest) {
	fail := func(what string, err error) {
		if ctx.Err() == nil {
			a.publish(rq.gen, func() { a.showError(what, err) })
		}
	}
	var rs *repo.RepoState
	var br repo.BranchInfo
	var finger string
	root, tree := rq.root, rq.worktree
	if tree == "" {
		tree = rq.repo
	}
	for try := 0; ; try++ {
		// The fingerprint comes first, so that anything that changes from here on is noticed by
		// the watcher. That needs a guess of what will be shown; a wrong guess costs one more try.
		finger, _ = review.Fingerprint(ctx, root, tree)
		var err error
		if rs, err = repo.InspectRepo(ctx, rq.repo); err != nil {
			if _, serr := os.Stat(rq.repo); serr != nil {
				err = serr
			}
			fail("Could not read this repository", err)
			return
		}
		var ok bool
		if br, ok = pickBranch(rs, rq.branch, rq.worktree); !ok {
			a.publish(rq.gen, func() {
				a.showMessage(&message{icon: "branch", title: "No commits yet", body: "This repository has no branch to look at."})
			})
			return
		}
		if rs.Root == root && br.WorktreePath == tree || try == 2 {
			break
		}
		root, tree = rs.Root, br.WorktreePath
	}

	prBase := ""
	if rq.prBranch == br.FullRef {
		prBase = rq.prBase
	}
	base, err := repo.SelectBase(ctx, rs.Root, br, rs.Branches, rq.overrides.GetBaseOverride(rq.repo, branchKey(&br)), prBase)
	if err != nil {
		fail("Could not work out what to compare with", err)
		return
	}
	s := &snapshot{repo: rq.repo, rs: rs, branch: br, base: base, scope: rq.scope, finger: finger}
	s.bases, _ = repo.ListCandidateBases(ctx, rs.Root)
	if s.scope == diff.ScopeUncommitted && br.WorktreePath == "" {
		s.scope = diff.ScopeAll
	}
	if base.NoSharedHistory && s.scope != diff.ScopeUncommitted {
		a.publish(rq.gen, func() { a.show(s, rq, true) })
		return
	}
	// Neither list may hold up or break the diff: without them the section is just missing.
	tracked, ignored := make(chan map[string]bool, 1), make(chan []string, 1)
	if br.WorktreePath == "" {
		tracked <- nil
		ignored <- nil
	} else {
		go func() {
			m, _ := diff.ListTrackedIgnored(ctx, br.WorktreePath)
			tracked <- m
		}()
		go func() {
			l, _ := diff.ListIgnored(ctx, br.WorktreePath)
			ignored <- l
		}()
	}
	res, err := diff.Compute(ctx, diff.DiffRequest{
		RepoPath: rs.Root, WorktreePath: br.WorktreePath, BranchRef: br.FullRef, BranchTip: br.TipSHA,
		BaseRef: base.Ref, MergeBase: base.MergeBase, EmptyRepo: base.EmptyRepo, Scope: s.scope, TabWidth: rq.tabWidth,
	})
	if err != nil {
		fail("Could not compute the diff", err)
		return
	}
	s.res = res
	work := review.Analyze(ctx, res, true)
	s.trackedIgnored = <-tracked
	if ctx.Err() != nil {
		return
	}
	if len(s.trackedIgnored) > 0 {
		last := func(fr *review.FileReview) int {
			if s.trackedIgnored[fr.File.Path] {
				return 1
			}
			return 0
		}
		slices.SortStableFunc(work, func(x, y *review.FileReview) int { return last(x) - last(y) })
		for _, fr := range work {
			if last(fr) == 1 {
				fr.CollapseDef = true
			}
		}
	}

	// snap copies the working set, so later batches never touch what is on screen.
	snap := func() *snapshot {
		if !s.ignoredKnown {
			select {
			case s.ignored = <-ignored:
				s.ignoredKnown = true
			default:
			}
		}
		c := *s
		c.files = copyFiles(work)
		for _, f := range c.files {
			c.added += f.File.Added
			c.removed += f.File.Removed
		}
		return &c
	}
	var first, rest, big []*diff.FileEntry
	for _, fr := range work {
		if fr.Large && !fr.File.PatchLoaded && rq.big[fr.File.Path] {
			big = append(big, fr.File)
		}
		if fr.File.PatchLoaded || fr.Large {
			continue
		}
		if fr.CollapseDef || len(first) >= 40 {
			rest = append(rest, fr.File)
		} else {
			first = append(first, fr.File)
		}
	}
	recheck := func(files []*diff.FileEntry) {
		set := make(map[*diff.FileEntry]bool, len(files))
		for _, f := range files {
			set[f] = true
		}
		for _, fr := range work {
			if set[fr.File] {
				review.RecomputeFlags(fr, work)
			}
		}
	}

	// Show the file list straight away if the first patches turn out to be slow.
	done := make(chan error, 1)
	early := snap()
	go func() {
		err := diff.LoadPatches(ctx, res, first, rq.tabWidth, false)
		if len(big) > 0 {
			err = errors.Join(err, diff.LoadPatches(ctx, res, big, rq.tabWidth, true))
		}
		done <- err
	}()
	select {
	case err = <-done:
	case <-time.After(120 * time.Millisecond):
		if !rq.keep {
			a.publish(rq.gen, func() { a.show(early, rq, false) })
		}
		err = <-done
	}
	if ctx.Err() != nil {
		return
	}
	s.absent = missingObjects(err)
	s.incomplete = err != nil // files that did load are still worth showing
	recheck(append(first, big...))
	if !rq.keep || len(rest) == 0 {
		c := snap()
		a.publish(rq.gen, func() { a.show(c, rq, len(rest) == 0) })
	}
	if len(rest) > 0 {
		err := diff.LoadPatches(ctx, res, rest, rq.tabWidth, false)
		if ctx.Err() != nil {
			return
		}
		s.absent = s.absent || missingObjects(err)
		s.incomplete = s.incomplete || err != nil
		recheck(rest)
		c := snap()
		a.publish(rq.gen, func() { a.show(c, rq, true) })
	}
	if !s.ignoredKnown {
		list := <-ignored
		a.publish(rq.gen, func() {
			n := *a.snap
			n.ignored, n.ignoredKnown = list, true
			a.snap = &n
			a.refreshSide()
		})
	}
	a.flagLarge(ctx, rq, res, work)
}

// flagLarge checks the files that are too large to load by default. They still get their flags,
// so that a secret in a huge file is not missed.
func (a *App) flagLarge(ctx context.Context, rq loadRequest, res *diff.DiffResult, work []*review.FileReview) {
	const maxLines, maxBytes = 100_000, 16 << 20
	for _, fr := range work {
		f := fr.File
		if !f.LargeDeferred || f.PatchLoaded || f.Binary || f.TotalChanged > maxLines || f.NewSize > maxBytes {
			continue
		}
		cp := copyFiles([]*review.FileReview{fr})[0]
		if diff.LoadPatches(ctx, res, []*diff.FileEntry{cp.File}, rq.tabWidth, true) != nil || ctx.Err() != nil {
			continue
		}
		review.RecomputeFlags(cp, work)
		if len(cp.Flags) == 0 {
			continue
		}
		flags, path := cp.Flags, f.Path
		a.publish(rq.gen, func() {
			for i, now := range a.files() {
				if now.File.Path == path && !now.File.PatchLoaded {
					n := *a.snap
					n.files = slices.Clone(n.files)
					c := *now
					c.Flags = flags
					n.files[i] = &c
					a.snap = &n
					a.refreshAll()
				}
			}
		})
	}
}

// show puts a snapshot on screen. final is false while more patches are on their way.
func (a *App) show(s *snapshot, rq loadRequest, final bool) {
	old := a.snap
	sameTree := old != nil && old.repo == s.repo && old.branch.WorktreePath != "" && old.branch.WorktreePath == s.branch.WorktreePath
	sameBranch := old != nil && old.repo == s.repo && branchKey(&old.branch) == branchKey(&s.branch)
	fresh := !sameTree && !sameBranch || old.scope != s.scope || old.base.Ref != s.base.Ref || a.msg != nil && !a.msg.retry
	if !sameBranch {
		a.prInfo, a.prReason = nil, "" // an answer for the previous branch may have arrived late
		if sameTree && rq.keep {
			a.toast("Now on " + s.branch.Name)
		}
	}
	var pos place
	var mark hunkMark
	selected := ""
	if !fresh {
		pos = a.place()
		mark = a.markFocus()
		if a.sel >= 0 && a.sel < len(a.files()) {
			selected = a.files()[a.sel].File.Path
		}
	}
	if sameTree && !s.ignoredKnown {
		s.ignored = old.ignored // the new list is on its way
	}
	// Nothing may be painted from here until rebuild: the rows still belong to the old files.
	a.snap = s
	a.scope = s.scope
	a.msg = nil
	if final {
		a.pending = false
	}
	a.dirty[s.repo] = s.rs.HasUncommitted
	a.wantRef, a.wantTree = s.branch.FullRef, s.branch.WorktreePath
	a.restoreFocus(mark)
	a.sel = -1
	for i, fr := range s.files {
		if selected != "" && fr.File.Path == selected {
			a.sel = i
		}
		if c := a.content[fr.File.Path]; c != nil && c.hash != fr.ContentHash {
			delete(a.revealed, fr.File.Path) // hidden-line numbers have moved
		}
	}
	a.updateBanners()

	switch {
	case s.base.NoSharedHistory && s.scope != diff.ScopeUncommitted:
		a.msg = &message{icon: "compare", title: "No shared history with " + s.base.DisplayName,
			body:    "These two branches have no commit in common, so there is nothing sensible to compare.",
			actions: []msgAction{{"Choose another base", btnPrimary, a.openBases}}}
	case len(s.files) == 0:
		a.msg = a.emptyMessage(s)
	}
	a.rebuild(false)
	a.view.setLoading(false)
	if fresh {
		a.view.sc.jump(0)
		a.view.x = 0
	} else {
		a.moveTo(pos)
	}
	a.refreshAll()
	a.win.SetTitle(fmt.Sprintf("%s · %s · Diffdeck", baseName(s.repo), s.branch.Name))
	if final {
		a.st.LastRepo, a.st.LastBranch = s.repo, s.branch.FullRef
		if def, ok := pickBranch(s.rs, "", ""); ok && def.FullRef == s.branch.FullRef && def.WorktreePath == s.branch.WorktreePath {
			a.st.LastBranch = "" // open whatever is checked out next time
		}
		if fresh {
			a.saveState()
		}
		a.lookupPR()
	}
}

// hunkMark identifies a change by its first changed line, because its index moves with edits.
type hunkMark struct {
	path string
	line diff.Line
	ok   bool
}

func (a *App) markFocus() (m hunkMark) {
	f := a.view.focus
	if !f.on || f.file >= len(a.files()) || f.hunk >= len(a.files()[f.file].File.Hunks) {
		return
	}
	file := a.files()[f.file].File
	for _, l := range file.Hunks[f.hunk].Lines {
		if l.Kind != diff.LineContext {
			return hunkMark{file.Path, l, true}
		}
	}
	return
}

func (a *App) restoreFocus(m hunkMark) {
	a.view.focus.on = false
	if !m.ok {
		return
	}
	num := func(l *diff.Line) int { return max(l.NewNum, l.OldNum) }
	best := 1 << 30
	for fi, fr := range a.files() {
		if fr.File.Path != m.path {
			continue
		}
		for hi := range fr.File.Hunks {
			for li := range fr.File.Hunks[hi].Lines {
				l := &fr.File.Hunks[hi].Lines[li]
				if l.Kind != m.line.Kind || l.Text != m.line.Text {
					continue
				}
				if d := max(num(l)-num(&m.line), num(&m.line)-num(l)); d < best {
					best = d
					a.view.focus.on, a.view.focus.file, a.view.focus.hunk = true, fi, hi
				}
			}
		}
	}
}

func (a *App) emptyMessage(s *snapshot) *message {
	m := &message{icon: "done"}
	switch {
	case s.scope == diff.ScopeUncommitted:
		m.title, m.body = "Nothing uncommitted", "New edits show up here by themselves."
		if s.base.MergeBase != "" && !s.base.FullyMerged {
			m.actions = []msgAction{{"Show all changes", btnPlain, func() { a.setScope(diff.ScopeAll) }}}
		}
	case s.base.FullyMerged && s.base.Source != "self":
		m.title = "Everything on this branch is already in " + s.base.DisplayName
		m.body = "New edits show up here by themselves."
	default:
		m.title, m.body = "No changes compared with "+s.base.DisplayName, "New edits show up here by themselves."
	}
	return m
}

func (a *App) updateBanners() {
	a.banners = nil
	s := a.snap
	if s.branch.Operation != "" {
		a.banners = append(a.banners, banner{warn: true, text: s.branch.Operation + ". Conflicted files are listed first."})
	}
	if s.incomplete {
		text := "Git could not read some of the files."
		if s.absent {
			text = "This partial clone lacks some file contents. Run git diff in a terminal to fetch them."
		}
		a.banners = append(a.banners, banner{warn: true, text: text, action: "Try again", run: func() { a.reload(true) }})
	}
	key := s.repo + "\x00" + s.branch.FullRef
	if on := s.base.StackedOn; on != nil && !a.hintClosed[key] && s.scope != diff.ScopeUncommitted {
		a.banners = append(a.banners, banner{
			text: "Built on " + on.Name + ".", action: "Compare with that instead", run: func() { a.setBase(on.FullRef) },
			close: func() { a.hintClosed[key] = true; a.updateBanners(); a.relayout() },
		})
	}
	if a.notice != "" {
		a.banners = append(a.banners, banner{warn: true, text: a.notice, close: func() { a.notice = ""; a.updateBanners(); a.relayout() }})
	}
}

// failed is true while an error is on screen; the last good diff is then out of date.
func (a *App) failed() bool { return a.msg != nil && a.msg.retry }

func (a *App) showMessage(m *message) {
	a.pending = false
	a.msg = m
	a.view.setLoading(false)
	a.rebuild(false)
	a.refreshAll()
}

// missingObjects recognises a partial clone that would need a download to show the diff.
func missingObjects(err error) bool {
	return err != nil && strings.Contains(err.Error(), "promisor remote")
}

func (a *App) showError(what string, err error) {
	if a.snap != nil && a.snap.repo != a.repoPath {
		a.snap, a.banners = nil, nil // it belongs to the previous folder
	}
	m := &message{icon: "alert", title: what, detail: err.Error(), retry: true}
	var ge *gitx.GitError
	if errors.As(err, &ge) {
		m.detail = "$ " + ge.CommandLine() + "\n" + strings.TrimSpace(ge.Stderr)
	}
	switch {
	case errors.Is(err, os.ErrNotExist):
		m.title, m.body, m.detail = "Folder not found", tildify(a.repoPath)+" was moved or deleted.", ""
	case gitx.IsDubiousOwnership(err):
		m.title = "Git refuses to read this repository"
		m.body = "The folder belongs to another user. Diffdeck never changes git's safety settings; if you trust the folder, add it to safe.directory yourself."
	case missingObjects(err):
		m.title = "Some file contents are not on this computer"
		m.body = "This is a partial clone. Diffdeck never downloads anything, so run git diff in a terminal once to fetch what is missing, then try again."
	}
	if a.msg != nil && a.msg.title == m.title {
		m.open = a.msg.open
	}
	m.actions = []msgAction{{"Try again", btnPrimary, func() { a.reload(false) }}}
	a.showMessage(m)
}

// --- file content near the viewport ---------------------------------------------------------

// wantContent loads the text of the files in view, for syntax colours and hidden lines.
func (a *App) wantContent(first, last int) {
	if a.snap == nil || a.snap.res == nil {
		return
	}
	last = min(last+80, len(a.rows.rows)-1)
	var todo []*review.FileReview
	for i := first; i <= last; {
		fi := a.rows.rows[i].file
		fr := a.files()[fi]
		f := fr.File
		c := a.content[f.Path]
		if len(f.Hunks) > 0 && !a.isCollapsed(fr) && !f.Binary && (c == nil || c.hash != fr.ContentHash) && !a.fetching[f.Path+fr.ContentHash] {
			a.fetching[f.Path+fr.ContentHash] = true
			todo = append(todo, fr)
		}
		// Skip to the next file.
		next := last + 1
		for j := fi + 1; j < len(a.rows.headers); j++ {
			if h := a.rows.headers[j]; h >= 0 {
				next = h
				break
			}
		}
		i = max(next, i+1)
	}
	if len(todo) == 0 {
		return
	}
	res, repoPath := a.snap.res, a.snap.repo
	go func() {
		for _, fr := range todo {
			c := readContent(res, fr)
			a.onUI(func() {
				delete(a.fetching, fr.File.Path+fr.ContentHash)
				if a.snap == nil || a.snap.repo != repoPath {
					return
				}
				for _, now := range a.files() {
					if now.File.Path == fr.File.Path && now.ContentHash == fr.ContentHash {
						a.content[fr.File.Path] = c
						a.rebuild(true) // the end of the file is now known
						return
					}
				}
			})
		}
	}()
}

func readContent(res *diff.DiffResult, fr *review.FileReview) *fileContent {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	f := fr.File
	c := &fileContent{hash: fr.ContentHash, syntax: &fileSyntax{}}
	oldPath := f.Path
	if f.OldPath != "" {
		oldPath = f.OldPath
	}
	var oldLines []string
	switch {
	case f.Submodule || f.Symlink:
		return c
	case f.Untracked || f.Status == diff.StatusAdded || f.Status == diff.StatusDeleted:
		// The patch already holds the whole file.
		for _, h := range f.Hunks {
			for _, l := range h.Lines {
				if l.Kind == diff.LineDel {
					oldLines = append(oldLines, l.Text)
				} else {
					c.lines = append(c.lines, l.Text)
				}
			}
		}
	default:
		lines, err := diff.LoadNewSideLines(ctx, res, f)
		if err == nil {
			c.lines, c.loaded = lines, true
		}
		if f.Removed > 0 && strings.Trim(f.OldSHA, "0") != "" {
			if out, err := gitx.Run(ctx, res.RunDir, "cat-file", "blob", f.OldSHA); err == nil {
				oldLines = strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n")
			}
		}
	}
	c.syntax.newSide = highlight(f.Path, c.lines)
	c.syntax.oldSide = highlight(oldPath, oldLines)
	return c
}

func (a *App) reveal(fi, hunk, n int) {
	fr := a.files()[fi]
	path := fr.File.Path
	if c := a.content[path]; c == nil || !c.loaded || c.hash != fr.ContentHash {
		a.toast("Still reading the file, try again in a moment")
		return
	}
	if a.revealed[path] == nil {
		a.revealed[path] = map[int]int{}
	}
	a.revealed[path][hunk] += n
	a.rebuild(false)
	a.view.redraw()
}

func (a *App) loadLarge(fi int) {
	s := a.snap
	cp := copyFiles(s.files[fi : fi+1])[0]
	gen := a.gen
	tab := a.cfg.TabWidth
	a.bigLoaded[cp.File.Path] = true // a refresh that starts before this is done loads it too
	a.view.setLoading(true)
	go func() {
		err := diff.LoadPatches(context.Background(), s.res, []*diff.FileEntry{cp.File}, tab, true)
		if err == nil {
			all := slices.Clone(s.files)
			all[fi] = cp
			review.RecomputeFlags(cp, all)
		}
		a.onUI(func() {
			a.view.setLoading(false)
			if a.gen != gen || a.snap == nil || fi >= len(a.files()) || a.files()[fi].File.Path != cp.File.Path {
				return
			}
			if err != nil {
				delete(a.bigLoaded, cp.File.Path)
				a.toast("Could not load this file")
				return
			}
			n := *a.snap
			n.files = slices.Clone(n.files)
			n.files[fi] = cp
			a.snap = &n
			a.collapsed[cp.File.Path] = false
			a.rebuild(true)
			a.refreshAll()
		})
	}()
}
