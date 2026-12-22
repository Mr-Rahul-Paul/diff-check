package review

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"diffdeck/internal/gitx"
)

// Fingerprint computes a change-detection digest for live refresh (section 6.5):
// local and remote-tracking branch tips, which branch every worktree has checked out, git status output,
// an operation in progress, plus size, mtime and ctime of each dirty/untracked file.
// It returns an error, never a digest of partial data, when git fails.
func Fingerprint(ctx context.Context, repoPath, worktreePath string) (string, error) {
	type result struct {
		out []byte
		err error
	}
	start := func(dir string, args ...string) <-chan result {
		ch := make(chan result, 1)
		go func() {
			out, err := gitx.Run(ctx, dir, args...)
			ch <- result{out, err}
		}()
		return ch
	}

	// Remote-tracking refs matter too: the comparison base usually is one.
	parts := []<-chan result{
		start(repoPath, "for-each-ref", "--format=%(refname) %(objectname) %(symref) %(upstream)", "refs/heads", "refs/remotes"),
		start(repoPath, "worktree", "list", "--porcelain", "-z"),
	}
	if worktreePath != "" {
		// Rename detection is irrelevant here and slow with many staged files.
		parts = append(parts, start(worktreePath, "-c", "core.fsmonitor=false", "status", "--porcelain=v2", "-z",
			"--branch", "--no-ahead-behind", "--no-renames", "--untracked-files=all"))
	}

	h := sha256.New()
	var status []byte
	var firstErr error
	for i, ch := range parts {
		r := <-ch
		if r.err != nil && firstErr == nil {
			firstErr = r.err
		}
		fmt.Fprintf(h, "%d:%d\n", i, len(r.out))
		h.Write(r.out)
		if i == 2 {
			status = r.out
		}
	}
	if firstErr != nil {
		return "", firstErr
	}
	if worktreePath == "" {
		return hex.EncodeToString(h.Sum(nil)), nil
	}

	fmt.Fprintf(h, "op:%s\n", operationMarkers(worktreePath))
	// Changes to .gitignore files show up in the status; this file is outside the worktree.
	exclude, _ := os.ReadFile(filepath.Join(commonDir(gitDirOf(worktreePath)), "info", "exclude"))
	fmt.Fprintf(h, "exclude:%d\n%s\n", len(exclude), exclude)

	// Include size and times for every dirty/untracked path so re-editing an already-modified file triggers refresh.
	recs := bytes.Split(status, []byte{0})
	for i := 0; i < len(recs); i++ {
		rec := string(recs[i])
		var relPath string
		submodule := false
		switch {
		case strings.HasPrefix(rec, "1 "):
			if fields := strings.SplitN(rec, " ", 9); len(fields) == 9 {
				relPath = fields[8]
				submodule = strings.HasPrefix(fields[2], "S")
			}
		case strings.HasPrefix(rec, "2 "):
			if fields := strings.SplitN(rec, " ", 10); len(fields) == 10 {
				relPath = fields[9]
				submodule = strings.HasPrefix(fields[2], "S")
			}
			i++ // skip orig path
		case strings.HasPrefix(rec, "u "):
			if fields := strings.SplitN(rec, " ", 11); len(fields) == 11 {
				relPath = fields[10]
			}
		case strings.HasPrefix(rec, "? "):
			if p := strings.TrimPrefix(rec, "? "); !strings.HasSuffix(p, "/") {
				relPath = p
			}
		}
		if relPath == "" {
			continue
		}
		full := filepath.Join(worktreePath, relPath)
		if submodule {
			// Status only says that the submodule differs, not which commit it is at.
			fmt.Fprintf(h, "%q:sub:%s\n", relPath, submoduleHead(ctx, full))
			continue
		}
		if info, err := os.Lstat(full); err == nil {
			fmt.Fprintf(h, "%q:%d:%d:%d\n", relPath, info.Size(), info.ModTime().UnixNano(), changeStamp(info))
		} else {
			fmt.Fprintf(h, "%q:missing\n", relPath)
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// operationMarkers lists the merge/rebase/etc. state files present in the worktree's git directory.
func operationMarkers(worktreePath string) string {
	gitDir := gitDirOf(worktreePath)
	var found []string
	for _, name := range []string{"rebase-merge", "rebase-apply", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "BISECT_LOG"} {
		if _, err := os.Lstat(filepath.Join(gitDir, name)); err == nil {
			found = append(found, name)
		}
	}
	return strings.Join(found, ",")
}

// commonDir is the git directory that linked worktrees share.
func commonDir(gitDir string) string {
	data, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return gitDir
	}
	dir := strings.TrimRight(string(data), "\r\n")
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(gitDir, dir)
	}
	return dir
}

func gitDirOf(worktreePath string) string {
	gitDir := filepath.Join(worktreePath, ".git")
	if data, err := os.ReadFile(gitDir); err == nil { // linked worktree or submodule: a "gitdir: <path>" file
		gitDir = strings.TrimRight(strings.TrimPrefix(string(data), "gitdir: "), "\r\n")
		if !filepath.IsAbs(gitDir) {
			gitDir = filepath.Join(worktreePath, gitDir)
		}
	}
	return gitDir
}
