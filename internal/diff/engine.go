package diff

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"diffdeck/internal/gitx"
)

const (
	binarySniffBytes = 8000
	patchBatchSize   = 100
	LargeDiffLimit   = 1500
	zeroSHA          = "0000000000000000000000000000000000000000"
	zeroSHA256       = "0000000000000000000000000000000000000000000000000000000000000000"

	gitWorkers = 4 // concurrent git processes while loading patches

	maxEagerUntracked      = 1 << 20   // untracked files above this size load on request
	maxEagerUntrackedTotal = 64 << 20  // text kept in memory for all untracked files together
	maxTextUntracked       = 512 << 20 // larger files count as binary, like git's core.bigFileThreshold
	maxBlindHash           = 16 << 20  // larger files are hashed only if their size matches a deleted file
)

// parallel calls fn(0..n-1) from at most workers goroutines and waits for all of them.
func parallel(n, workers int, fn func(i int)) {
	if workers > n {
		workers = n
	}
	if workers <= 1 {
		for i := 0; i < n; i++ {
			fn(i)
		}
		return
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Go(func() {
			for i := int(next.Add(1)) - 1; i < n; i = int(next.Add(1)) - 1 {
				fn(i)
			}
		})
	}
	wg.Wait()
}

func isZeroSHA(s string) bool {
	return s == "" || s == zeroSHA || s == zeroSHA256 || strings.Trim(s, "0") == ""
}

func commonDiffArgs() []string {
	return []string{
		"-c", "core.fsmonitor=false",
		"-c", "core.quotepath=false",
		"diff",
		"--no-color",
		"--no-ext-diff",
		"--no-textconv",
		"--src-prefix=a/",
		"--dst-prefix=b/",
		"--full-index",
		"--no-abbrev",
		"--find-renames",
		"--diff-algorithm=histogram",
		"--submodule=short",
	}
}

// Compute builds the file index and totals for req without loading full patches for all files.
func Compute(ctx context.Context, req DiffRequest) (*DiffResult, error) {
	if req.TabWidth <= 0 {
		req.TabWidth = 4
	}
	res := &DiffResult{
		Scope:  req.Scope,
		RunDir: req.RepoPath,
	}

	isCheckedOut := req.WorktreePath != ""
	var from, to string
	includeUntracked := false

	switch req.Scope {
	case ScopeAll:
		from = req.MergeBase
		if isCheckedOut {
			res.RunDir = req.WorktreePath
			to = ""
			includeUntracked = true
		} else {
			to = req.BranchRef
		}
	case ScopeCommitted:
		from = req.MergeBase
		if req.EmptyRepo {
			res.Target = ""
			return res, nil
		}
		to = req.BranchRef
	case ScopeUncommitted:
		if !isCheckedOut {
			res.UncommittedDisabled = true
			res.DisabledReason = "Not checked out anywhere"
			return res, nil
		}
		res.RunDir = req.WorktreePath
		if req.EmptyRepo {
			from = req.MergeBase // empty tree hash
		} else {
			from = "HEAD"
		}
		to = ""
		includeUntracked = true
	default:
		return nil, fmt.Errorf("unknown diff scope %q", req.Scope)
	}

	res.MergeBase = from
	res.Target = to

	// The index, the whitespace-insensitive counts, the conflicted paths and the untracked paths
	// are independent git commands, so run them side by side.
	diffArgs := func(extra ...string) []string {
		args := append(append(commonDiffArgs(), extra...), from)
		if to != "" {
			args = append(args, to)
		}
		return append(args, "--") // keeps a file named like the revision from being ambiguous
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg                            sync.WaitGroup
		out                           []byte
		wsNums                        map[string]numstatRecord
		conflicted                    map[string]bool
		untracked                     []string
		indexErr, conflictErr, untErr error
	)
	wg.Go(func() {
		if out, indexErr = gitx.Run(runCtx, res.RunDir, diffArgs("--raw", "--numstat", "-z")...); indexErr != nil {
			cancel()
		}
	})
	wg.Go(func() {
		// Best effort: only feeds the whitespace-only label.
		if wsOut, err := gitx.Run(runCtx, res.RunDir, diffArgs("--numstat", "-w", "-z")...); err == nil {
			wsNums = ParseNumstatOnly(wsOut)
		}
	})
	if includeUntracked {
		wg.Go(func() { conflicted, conflictErr = listConflicted(runCtx, res.RunDir) })
		wg.Go(func() { untracked, untErr = listUntracked(runCtx, res.RunDir) })
	}
	wg.Wait()
	for _, err := range []error{ctx.Err(), indexErr, conflictErr, untErr} {
		if err != nil {
			return nil, err
		}
	}
	raws, nums := ParseRawAndNumstat(out)

	numByPath := make(map[string]numstatRecord, len(nums))
	for _, n := range nums {
		numByPath[n.NewPath] = n
	}

	files := make([]*FileEntry, 0, len(raws))
	deletedBySHA := make(map[string][]*FileEntry)
	deletedByPath := make(map[string]*FileEntry)
	var binaries []*FileEntry

	for _, r := range raws {
		fe := &FileEntry{
			Path:       r.NewPath,
			OldPath:    r.OldPath,
			OldMode:    r.OldMode,
			NewMode:    r.NewMode,
			OldSHA:     r.OldSHA,
			NewSHA:     r.NewSHA,
			Similarity: r.Similarity,
			// The old name of a rename can still be unmerged while the new one is not.
			Conflicted: conflicted[r.NewPath] || (r.OldPath != "" && conflicted[r.OldPath]),
		}
		switch r.StatusCode {
		case "A":
			fe.Status = StatusAdded
		case "D":
			fe.Status = StatusDeleted
		case "R":
			fe.Status = StatusRenamed
		case "C":
			fe.Status = StatusAdded
		case "T":
			fe.Status = StatusModified
			if r.NewMode == "120000" || r.OldMode == "120000" {
				fe.Symlink = true
				fe.Status = StatusSymlink
			}
		default:
			if r.OldMode != r.NewMode && r.OldSHA == r.NewSHA {
				fe.Status = StatusModeOnly
			} else {
				fe.Status = StatusModified
			}
		}
		if r.OldMode == "160000" || r.NewMode == "160000" {
			fe.Submodule = true
			fe.Status = StatusSubmodule
		}
		if r.OldMode == "120000" || r.NewMode == "120000" {
			fe.Symlink = true
			if fe.Status == StatusModified || fe.Status == StatusAdded || fe.Status == StatusDeleted {
				fe.Status = StatusSymlink
			}
		}

		if n, ok := numByPath[r.NewPath]; ok {
			fe.Added = n.Added
			fe.Removed = n.Removed
			fe.Binary = n.Binary
		}
		fe.TotalChanged = fe.Added + fe.Removed

		if fe.Status == StatusModified && r.OldMode != r.NewMode && !fe.Binary && fe.Added == 0 && fe.Removed == 0 && (r.OldSHA == r.NewSHA || isZeroSHA(r.NewSHA)) {
			fe.Status = StatusModeOnly
		}

		if r.StatusCode == "M" && r.OldMode == r.NewMode && isZeroSHA(r.NewSHA) &&
			fe.TotalChanged == 0 && !fe.Binary && !fe.Submodule && !fe.Conflicted {
			continue // only the timestamp differs (listed because gitx turns diff.autoRefreshIndex off)
		}

		if fe.Binary {
			binaries = append(binaries, fe)
		} else if fe.Status == StatusModified && fe.TotalChanged > 0 && wsNums != nil {
			if wn, ok := wsNums[fe.Path]; !ok || (wn.Added == 0 && wn.Removed == 0 && !wn.Binary) {
				fe.WhitespaceOnly = true
			}
		}
		if fe.TotalChanged > LargeDiffLimit {
			fe.LargeDeferred = true
		}

		if fe.Status == StatusDeleted && !isZeroSHA(fe.OldSHA) {
			deletedBySHA[fe.OldSHA] = append(deletedBySHA[fe.OldSHA], fe)
		}
		if r.StatusCode == "D" && !fe.Submodule {
			deletedByPath[fe.Path] = fe
		}
		files = append(files, fe)
	}

	if touched := populateBinarySizes(ctx, res.RunDir, binaries, to == ""); len(touched) > 0 {
		files = slices.DeleteFunc(files, func(fe *FileEntry) bool { return touched[fe] })
	}

	// Untracked files & unstaged exact renames (spec section 4 rules 3, 5, 8).
	if len(untracked) > 0 {
		infos := make([]os.FileInfo, len(untracked))
		var regular []int
		for i, p := range untracked {
			info, err := os.Lstat(filepath.Join(res.RunDir, p))
			if err != nil || info.IsDir() {
				continue
			}
			infos[i] = info
			if info.Mode().IsRegular() {
				regular = append(regular, i)
			}
		}
		var hashes map[string]string
		if len(deletedBySHA) > 0 {
			hashes = hashObjectsNoWrite(ctx, res.RunDir, renameCandidates(ctx, res.RunDir, untracked, infos, regular, deletedBySHA))
		}

		// Paths that left git's index but are still on disk: compare the old blob with the disk. If
		// nothing differs, the deletion entry stays, because the index does drop the file.
		for i, p := range untracked {
			del := deletedByPath[p]
			if infos[i] == nil || del == nil {
				continue
			}
			if hashes[p] == del.OldSHA || compareWithDisk(ctx, res.RunDir, del) {
				infos[i] = nil
				del.onDisk = true
			}
		}

		var fresh []int
		for i, p := range untracked {
			if infos[i] == nil {
				continue
			}
			// Rule 8: unstaged exact rename detection.
			if h, ok := hashes[p]; ok {
				if del := takeDeleted(deletedBySHA, h, p); del != nil {
					del.OldPath = del.Path
					del.Path = p
					del.Status = StatusRenamed
					del.NewSHA = h
					del.NewMode = del.OldMode
					del.NewSize = infos[i].Size()
					del.BinaryNewKnown = true
					del.UnstagedRename = true
					del.Similarity = 100
					del.Added = 0
					del.Removed = 0
					del.TotalChanged = 0
					del.LargeDeferred = false
					del.PatchLoaded = true
					del.Hunks = nil
					del.RawPatch = fmt.Sprintf("diff --git a/%s b/%s\nsimilarity index 100%%\nrename from %s\nrename to %s\n", del.OldPath, del.Path, del.OldPath, del.Path)
					continue
				}
			}
			fresh = append(fresh, i)
		}

		built := make([]*FileEntry, len(fresh))
		var kept atomic.Int64
		parallel(len(fresh), runtime.GOMAXPROCS(0), func(n int) {
			p := untracked[fresh[n]]
			built[n] = buildUntrackedEntry(ctx, filepath.Join(res.RunDir, p), p, infos[fresh[n]], &kept)
		})
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for _, fe := range built {
			if fe != nil {
				files = append(files, fe)
			}
		}
	}

	var totalAdd, totalDel int
	for _, f := range files {
		totalAdd += f.Added
		totalDel += f.Removed
	}
	res.Files = files
	res.TotalAdded = totalAdd
	res.TotalRemoved = totalDel
	return res, nil
}

// takeDeleted removes and returns a deleted entry with the given blob, preferring the same base name.
func takeDeleted(bySHA map[string][]*FileEntry, sha, newPath string) *FileEntry {
	best := -1
	for i, c := range bySHA[sha] {
		if c.onDisk {
			continue // still there, so it was not renamed
		}
		if path.Base(c.Path) == path.Base(newPath) {
			best = i
			break
		}
		if best < 0 {
			best = i
		}
	}
	if best < 0 {
		return nil
	}
	cands := bySHA[sha]
	fe := cands[best]
	bySHA[sha] = append(cands[:best:best], cands[best+1:]...)
	return fe
}

// renameCandidates picks the untracked files worth hashing for exact rename detection. Very large
// files are included only when their size equals that of a deleted file.
func renameCandidates(ctx context.Context, runDir string, paths []string, infos []os.FileInfo, regular []int, bySHA map[string][]*FileEntry) []string {
	var out []string
	var sizes map[int64]bool
	for _, i := range regular {
		if infos[i].Size() > maxBlindHash {
			if sizes == nil {
				shas := make([]string, 0, len(bySHA))
				for sha := range bySHA {
					shas = append(shas, sha)
				}
				sizes = make(map[int64]bool, len(shas))
				for _, sz := range blobSizes(ctx, runDir, shas) {
					sizes[sz] = true
				}
			}
			if !sizes[infos[i].Size()] {
				continue
			}
		}
		out = append(out, paths[i])
	}
	return out
}

// compareWithDisk turns a deleted entry into the change from its old blob to the file on disk. The
// entry stays as it is if there is no change. It returns false if git could not compare them.
func compareWithDisk(ctx context.Context, runDir string, fe *FileEntry) bool {
	out, err := gitx.Run(ctx, runDir, append(commonDiffArgs(), "--raw", "--numstat", "-z", fe.OldSHA, "--", fe.Path)...)
	if err != nil {
		return false
	}
	raws, nums := ParseRawAndNumstat(out)
	if len(raws) == 0 || (len(raws) == 1 && len(nums) == 0) {
		return true // git omits the counts when only the timestamp could differ
	}
	if len(raws) != 1 || len(nums) != 1 {
		return false
	}
	fe.Status = StatusModified
	fe.NewMode = raws[0].NewMode
	if fe.OldMode == "120000" || fe.NewMode == "120000" {
		fe.Status = StatusSymlink
		fe.Symlink = true
	}
	fe.NewSHA = raws[0].NewSHA
	fe.Added, fe.Removed, fe.Binary = nums[0].Added, nums[0].Removed, nums[0].Binary
	fe.TotalChanged = fe.Added + fe.Removed
	fe.LargeDeferred = fe.TotalChanged > LargeDiffLimit
	fe.fromBlob = true
	if fe.Binary {
		populateBinarySizes(ctx, runDir, []*FileEntry{fe}, true)
	}
	return true
}

// blobSizes looks up object sizes in one git process. Unknown objects are left out.
func blobSizes(ctx context.Context, runDir string, shas []string) map[string]int64 {
	sizes := make(map[string]int64, len(shas))
	if len(shas) == 0 {
		return sizes
	}
	out, err := gitx.RunStdin(ctx, runDir, []byte(strings.Join(shas, "\n")+"\n"), "cat-file", "--batch-check=%(objectname) %(objectsize)")
	if err != nil {
		return sizes
	}
	for _, line := range strings.Split(string(out), "\n") {
		sha, size, _ := strings.Cut(line, " ")
		if n, err := strconv.ParseInt(size, 10, 64); err == nil {
			sizes[sha] = n
		}
	}
	return sizes
}

// populateBinarySizes fills in the sizes of binary files. It returns the entries that do not differ
// at all: git lists a binary file whose timestamp changed, because we do not let it refresh the index.
func populateBinarySizes(ctx context.Context, runDir string, files []*FileEntry, worktree bool) (touched map[*FileEntry]bool) {
	if len(files) == 0 {
		return nil
	}
	var shas, check []string
	for _, fe := range files {
		for _, sha := range []string{fe.OldSHA, fe.NewSHA} {
			if !isZeroSHA(sha) {
				shas = append(shas, sha)
			}
		}
	}
	sizes := blobSizes(ctx, runDir, shas)
	for _, fe := range files {
		if fe.Status != StatusAdded {
			fe.OldSize, fe.BinaryOldKnown = sizes[fe.OldSHA]
		}
		if fe.Status == StatusDeleted {
			continue
		}
		fe.NewSize, fe.BinaryNewKnown = sizes[fe.NewSHA]
		if worktree {
			if info, err := os.Lstat(filepath.Join(runDir, fe.Path)); err == nil && info.Mode().IsRegular() {
				fe.NewSize, fe.BinaryNewKnown = info.Size(), true
			}
		}
		// Sizes prove nothing here: a clean filter may change them.
		if fe.Status == StatusModified && !fe.Conflicted && isZeroSHA(fe.NewSHA) {
			check = append(check, fe.Path)
		}
	}
	// git reports "-" counts for a binary file even if only its mode or its timestamp changed.
	if len(check) > 0 {
		hashes := hashObjectsNoWrite(ctx, runDir, check)
		for _, fe := range files {
			if h := hashes[fe.Path]; h == "" || h != fe.OldSHA {
				continue
			}
			if fe.OldMode != fe.NewMode {
				fe.Status = StatusModeOnly
				continue
			}
			if touched == nil {
				touched = make(map[*FileEntry]bool)
			}
			touched[fe] = true
		}
	}
	for _, fe := range files {
		if fe.Status == StatusModeOnly {
			fe.Binary = false // nothing but the mode to show
		}
	}
	return touched
}

// listConflicted returns the unmerged paths of the worktree.
func listConflicted(ctx context.Context, wtPath string) (map[string]bool, error) {
	out, err := gitx.Run(ctx, wtPath, "ls-files", "--unmerged", "-z")
	if err != nil {
		return nil, err
	}
	paths := make(map[string]bool)
	for _, rec := range strings.Split(string(out), "\x00") {
		if _, p, ok := strings.Cut(rec, "\t"); ok {
			paths[p] = true
		}
	}
	return paths, nil
}

func listUntracked(ctx context.Context, wtPath string) ([]string, error) {
	out, err := gitx.Run(ctx, wtPath, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, raw := range bytes.Split(out, []byte{0}) {
		if len(raw) == 0 {
			continue
		}
		p := string(raw)
		// Rule 5: skip nested worktrees and nested git repositories.
		if strings.HasSuffix(p, "/") {
			continue
		}
		paths = append(paths, p)
	}
	return paths, nil
}

// ListIgnored returns the names that the ignore rules leave out of a worktree. A folder that is
// ignored as a whole is one entry with a slash at the end. No file is opened.
func ListIgnored(ctx context.Context, wtPath string) ([]string, error) {
	out, err := gitx.Run(ctx, wtPath, "ls-files", "--others", "--ignored", "--exclude-standard", "--directory", "--no-empty-directory", "-z")
	if err != nil {
		return nil, err
	}
	names := strings.FieldsFunc(string(out), func(r rune) bool { return r == 0 })
	slices.Sort(names)
	// git also lists files inside an ignored folder when they match a rule of their own.
	var list []string
	dirs := make(map[string]bool)
	for _, n := range names {
		inside := false
		for i := 0; i < len(n)-1 && !inside; i++ {
			inside = n[i] == '/' && dirs[n[:i+1]]
		}
		if inside {
			continue
		}
		if strings.HasSuffix(n, "/") {
			dirs[n] = true
		}
		list = append(list, n)
	}
	return list, nil
}

// ListTrackedIgnored returns files that match an ignore rule but are in git's index. git
// commits changes to them like to any other file.
func ListTrackedIgnored(ctx context.Context, wtPath string) (map[string]bool, error) {
	out, err := gitx.Run(ctx, wtPath, "ls-files", "--cached", "--ignored", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	set := make(map[string]bool)
	for _, n := range strings.Split(string(out), "\x00") {
		if n != "" {
			set[n] = true
		}
	}
	return set, nil
}

func hashObjectsNoWrite(ctx context.Context, runDir string, paths []string) map[string]string {
	const batch = 200
	outMap := make(map[string]string, len(paths))
	var mu sync.Mutex
	parallel((len(paths)+batch-1)/batch, gitWorkers, func(n int) {
		chunk := paths[n*batch : min((n+1)*batch, len(paths))]
		for len(chunk) > 0 && ctx.Err() == nil {
			out, err := gitx.Run(ctx, runDir, append([]string{"hash-object", "--"}, chunk...)...)
			lines := strings.Fields(string(out))
			if len(lines) > len(chunk) {
				return
			}
			mu.Lock()
			for i, h := range lines {
				outMap[chunk[i]] = h
			}
			mu.Unlock()
			if err == nil || len(lines) == len(chunk) {
				return
			}
			// git stops at the first file it cannot read: skip that one and go on.
			chunk = chunk[len(lines)+1:]
		}
	})
	return outMap
}

// buildUntrackedEntry indexes one untracked file. It returns nil if the file is gone. kept counts
// the bytes of text that stay in memory across all files.
func buildUntrackedEntry(ctx context.Context, fullPath, relPath string, info os.FileInfo, kept *atomic.Int64) *FileEntry {
	fe := &FileEntry{
		Path:      relPath,
		Status:    StatusUntracked,
		Untracked: true,
		NewSize:   info.Size(),
	}

	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(fullPath)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			target = "<unreadable symlink>"
		}
		fe.Symlink = true
		fe.Status = StatusSymlink
		fe.Added = 1
		fe.TotalChanged = 1
		fe.PatchLoaded = true
		fe.Hunks = []Hunk{{
			NewStart: 1,
			NewCount: 1,
			Header:   "@@ -0,0 +1,1 @@ symlink target",
			Lines:    []Line{{Kind: LineAdd, NewNum: 1, Text: target, NoNewline: true}},
		}}
		fe.RawPatch = fmt.Sprintf("diff --git a/%s b/%s\nnew file mode 120000\n--- /dev/null\n+++ b/%s\n@@ -0,0 +1,1 @@\n+%s\n\\ No newline at end of file\n", relPath, relPath, relPath, target)
		return fe
	}

	asBinary := func() *FileEntry {
		fe.Binary = true
		fe.BinaryNewKnown = true
		fe.PatchLoaded = true
		return fe
	}
	if !info.Mode().IsRegular() || info.Size() > maxTextUntracked {
		return asBinary()
	}

	f, err := os.Open(fullPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return asBinary()
	}
	defer f.Close()

	if info.Size() > maxEagerUntracked {
		lines, binary, err := countLines(ctx, f)
		if err != nil || binary {
			return asBinary()
		}
		fe.Added = lines
		fe.TotalChanged = lines
		fe.LargeDeferred = true
		return fe
	}

	text, err := readText(f, info.Size(), maxEagerUntracked)
	if err != nil || isBinary(text) {
		return asBinary()
	}
	fe.Added = countTextLines(text)
	fe.TotalChanged = fe.Added
	if fe.TotalChanged > LargeDiffLimit || kept.Add(int64(len(text))) > maxEagerUntrackedTotal {
		fe.LargeDeferred = true
		return fe
	}
	fe.PatchLoaded = true
	if fe.Added == 0 {
		fe.RawPatch = fmt.Sprintf("diff --git a/%s b/%s\nnew file mode 100644\n", relPath, relPath)
		return fe
	}

	fe.Hunks = []Hunk{addedHunk(text, fe.Added)}
	var raw strings.Builder
	raw.Grow(len(text) + fe.Added + 3*len(relPath) + 120)
	fmt.Fprintf(&raw, "diff --git a/%s b/%s\nnew file mode 100644\n--- /dev/null\n+++ b/%s\n@@ -0,0 +1,%d @@\n", relPath, relPath, relPath, fe.Added)
	for line := range strings.Lines(text) {
		raw.WriteByte('+')
		raw.WriteString(line)
	}
	if !strings.HasSuffix(text, "\n") {
		raw.WriteString("\n\\ No newline at end of file\n")
	}
	fe.RawPatch = raw.String()
	return fe
}

// isBinary applies git's rule: a NUL byte near the start of the file.
func isBinary(text string) bool {
	return strings.IndexByte(text[:min(len(text), binarySniffBytes)], 0) >= 0
}

// readText reads up to limit bytes of f into one string without an intermediate copy.
func readText(f *os.File, size, limit int64) (string, error) {
	var b strings.Builder
	b.Grow(int(min(size, limit)) + 1)
	_, err := io.Copy(&b, io.LimitReader(f, limit))
	return b.String(), err
}

func countTextLines(text string) int {
	n := strings.Count(text, "\n")
	if text != "" && !strings.HasSuffix(text, "\n") {
		n++
	}
	return n
}

// countLines counts the lines of f in constant memory and reports whether it is binary.
func countLines(ctx context.Context, f *os.File) (lines int, binary bool, err error) {
	buf := make([]byte, 256<<10)
	last := byte('\n')
	r := io.LimitReader(f, maxTextUntracked)
	for first := true; ; first = false {
		n, err := io.ReadFull(r, buf)
		if first && bytes.IndexByte(buf[:min(n, binarySniffBytes)], 0) >= 0 {
			return 0, true, nil
		}
		if n > 0 {
			lines += bytes.Count(buf[:n], []byte{'\n'})
			last = buf[n-1]
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			if last != '\n' {
				lines++
			}
			return lines, false, nil
		}
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			return 0, false, err
		}
	}
}

// addedHunk shows the whole text as added. n is its line count.
func addedHunk(text string, n int) Hunk {
	lines := make([]Line, 0, n)
	for raw := range strings.Lines(text) {
		body, hasNL := strings.CutSuffix(raw, "\n")
		body, cr := strings.CutSuffix(body, "\r")
		lines = append(lines, Line{Kind: LineAdd, NewNum: len(lines) + 1, Text: body, NoNewline: !hasNL, CRLF: cr})
	}
	return Hunk{
		NewStart: 1,
		NewCount: len(lines),
		Header:   fmt.Sprintf("@@ -0,0 +1,%d @@ untracked", len(lines)),
		Lines:    lines,
	}
}

func splitFileLines(text string) []string {
	if text == "" {
		return nil
	}
	parts := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	for i := range parts {
		parts[i] = strings.TrimSuffix(parts[i], "\r")
	}
	return parts
}

// LoadPatches loads unified patches for the given files in batches of up to 100.
// Deferred large files are skipped unless forceLarge is true.
// A file that cannot be loaded does not stop the others: the first error is returned at the end
// and that file keeps PatchLoaded == false.
func LoadPatches(ctx context.Context, res *DiffResult, files []*FileEntry, tabWidth int, forceLarge bool) error {
	if tabWidth <= 0 {
		tabWidth = 4
	}
	// Renames need git's rename detection. For all others it must stay off: within a small batch
	// git could pair files that the index lists as separate changes.
	var plain, renamed, single []*FileEntry
	var firstErr error
	seen := make(map[*FileEntry]bool, len(files))
	for _, f := range files {
		if f.PatchLoaded || seen[f] || (f.LargeDeferred && !forceLarge) {
			continue
		}
		seen[f] = true
		switch {
		case f.Untracked:
			if err := loadLargeUntracked(res.RunDir, f); err != nil && firstErr == nil {
				firstErr = err
			}
		case f.Binary:
			f.PatchLoaded = true
		case f.fromBlob:
			single = append(single, f)
		case f.OldPath != "" && f.OldPath != f.Path:
			renamed = append(renamed, f)
		default:
			plain = append(plain, f)
		}
	}

	var batches [][]*FileEntry
	for _, group := range [][]*FileEntry{plain, renamed} {
		for start := 0; start < len(group); start += patchBatchSize {
			batches = append(batches, group[start:min(start+patchBatchSize, len(group))])
		}
	}
	for _, f := range single {
		batches = append(batches, []*FileEntry{f})
	}
	errs := make([]error, len(batches))
	parallel(len(batches), gitWorkers, func(i int) {
		errs[i] = loadPatchBatch(ctx, res, batches[i], tabWidth)
	})
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, err := range errs {
		if firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func loadLargeUntracked(runDir string, fe *FileEntry) error {
	full := filepath.Join(runDir, fe.Path)
	info, err := os.Lstat(full)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is no longer a regular file", fe.Path)
	}
	f, err := os.Open(full)
	if err != nil {
		return err
	}
	defer f.Close()
	text, err := readText(f, info.Size(), maxTextUntracked)
	if err != nil {
		return err
	}
	fe.LargeDeferred = false
	fe.PatchLoaded = true
	if isBinary(text) {
		fe.Binary, fe.BinaryNewKnown, fe.NewSize = true, true, info.Size()
		fe.Added, fe.TotalChanged = 0, 0
		return nil
	}
	fe.Added = countTextLines(text)
	fe.TotalChanged = fe.Added
	if fe.Added > 0 {
		fe.Hunks = []Hunk{addedHunk(text, fe.Added)}
	}
	return nil
}

// loadPatchBatch fetches the patches of chunk with one git process. All files of a chunk are of
// the same kind: plain changes, renames, or a single file compared from its old blob.
func loadPatchBatch(ctx context.Context, res *DiffResult, chunk []*FileEntry, tabWidth int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	isRename := chunk[0].OldPath != "" && chunk[0].OldPath != chunk[0].Path
	args := append(commonDiffArgs(), "--patch", "-U3")
	if !isRename {
		args = append(args, "--no-renames")
	}
	if chunk[0].fromBlob {
		args = append(args, chunk[0].OldSHA)
	} else {
		args = append(args, res.MergeBase)
		if res.Target != "" {
			args = append(args, res.Target)
		}
	}
	args = append(args, "--")
	for _, f := range chunk {
		if isRename {
			args = append(args, f.OldPath)
		}
		args = append(args, f.Path)
	}

	out, err := gitx.Run(ctx, res.RunDir, args...)
	if err != nil {
		if len(chunk) == 1 || ctx.Err() != nil {
			return err
		}
		return loadEach(ctx, res, chunk, tabWidth) // one unreadable file fails the whole command
	}
	byNew := make(map[string]*ParsedPatch, len(chunk))
	parsed := ParsePatches(out)
	for i := range parsed {
		pp := &parsed[i]
		if first := byNew[pp.NewPath]; first != nil {
			// A type change (file to symlink) is printed as a deletion followed by an addition.
			first.Hunks = append(first.Hunks, pp.Hunks...)
			first.RawPatch += pp.RawPatch
			first.Binary = first.Binary || pp.Binary
			continue
		}
		byNew[pp.NewPath] = pp
	}

	var retry []*FileEntry
	for _, f := range chunk {
		pp := byNew[f.Path]
		if isRename && len(chunk) > 1 && (pp == nil || pp.OldPath != f.OldPath) {
			retry = append(retry, f) // paired differently within this batch
			continue
		}
		if pp == nil {
			pp = &ParsedPatch{} // no longer differs
		}
		applyParsedPatch(f, pp, tabWidth)
	}
	return loadEach(ctx, res, retry, tabWidth)
}

func loadEach(ctx context.Context, res *DiffResult, files []*FileEntry, tabWidth int) error {
	var firstErr error
	for _, f := range files {
		if err := loadPatchBatch(ctx, res, []*FileEntry{f}, tabWidth); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func applyParsedPatch(f *FileEntry, pp *ParsedPatch, tabWidth int) {
	f.RawPatch = pp.RawPatch
	if pp.Binary {
		f.Binary = true
	}
	f.Hunks = pp.Hunks
	for i := range f.Hunks {
		AnnotateHunkWordDiffs(&f.Hunks[i], tabWidth)
	}
	f.PatchLoaded = true
	f.LargeDeferred = false
}

// LoadNewSideLines reads the full new-side file lines for expandable context gaps.
func LoadNewSideLines(ctx context.Context, res *DiffResult, f *FileEntry) ([]string, error) {
	if f.Status == StatusDeleted || f.NewMode == "000000" || f.Binary || f.Submodule {
		return nil, nil
	}
	if res.Target == "" {
		full := filepath.Join(res.RunDir, f.Path)
		info, err := os.Lstat(full)
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(full)
			if err != nil {
				return nil, err
			}
			return []string{target}, nil
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is not a regular file", f.Path)
		}
		data, err := os.ReadFile(full)
		if err != nil {
			return nil, err
		}
		return splitFileLines(string(data)), nil
	}
	// The blob from the index matches the loaded hunks even if the branch has moved since.
	object := f.NewSHA
	if isZeroSHA(object) {
		object = res.Target + ":" + f.Path
	}
	out, err := gitx.Run(ctx, res.RunDir, "cat-file", "blob", object)
	if err != nil {
		return nil, err
	}
	return splitFileLines(string(out)), nil
}
