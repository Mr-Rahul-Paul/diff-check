package diff

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"diffdeck/internal/gitx"
)

// ErrTooBig means a version of a file is larger than the caller is prepared to hold in memory.
var ErrTooBig = errors.New("file is too large to show")

// LoadSides returns the raw contents of a file before and after the change, for files that are
// shown as something other than text. A side that does not exist is nil. Neither git nor the
// worktree is written to, and symlinks are not followed.
func LoadSides(ctx context.Context, res *DiffResult, f *FileEntry, limit int64) (before, after []byte, err error) {
	if f.Submodule || f.Symlink {
		return nil, nil, nil
	}
	blob := func(object string) ([]byte, error) {
		out, err := gitx.Run(ctx, res.RunDir, "cat-file", "-s", object)
		if err != nil {
			return nil, err
		}
		var size int64
		if _, err := fmt.Sscan(string(out), &size); err != nil {
			return nil, err
		}
		if size > limit {
			return nil, ErrTooBig
		}
		return gitx.Run(ctx, res.RunDir, "cat-file", "blob", object)
	}
	if !f.Untracked && f.Status != StatusAdded && !isZeroSHA(f.OldSHA) && f.OldSHA != "" {
		if before, err = blob(f.OldSHA); err != nil {
			return nil, nil, err
		}
	}
	if f.Status == StatusDeleted || f.NewMode == "000000" {
		return before, nil, nil
	}
	// In a worktree the file on disk is what gets committed, and it may not be in git yet.
	if res.Target != "" {
		object := f.NewSHA
		if object == "" || isZeroSHA(object) {
			object = res.Target + ":" + f.Path
		}
		after, err = blob(object)
		return before, after, err
	}
	full := filepath.Join(res.RunDir, f.Path)
	info, err := os.Lstat(full)
	if err != nil {
		return before, nil, err
	}
	if !info.Mode().IsRegular() {
		return before, nil, fmt.Errorf("%s is not a regular file", f.Path)
	}
	file, err := os.Open(full)
	if err != nil {
		return before, nil, err
	}
	defer file.Close()
	after, err = io.ReadAll(io.LimitReader(file, limit+1))
	if int64(len(after)) > limit {
		return before, nil, ErrTooBig
	}
	return before, after, err
}
