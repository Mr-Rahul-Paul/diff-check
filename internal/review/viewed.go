package review

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"diffdeck/internal/diff"
)

// ContentHash returns a stable SHA-256 hex digest of a file's diff content for Viewed tracking.
//
// The digest identifies the change by its two sides (path, mode and blob ID), so it does not depend on
// whether the patch text was loaded yet, on context lines expanded in the viewer, on the selected scope,
// or on whether the same content is untracked, staged or committed. Analyze fills in the blob ID that
// git leaves out for files that differ on disk. Only when no blob ID is known does the digest fall back
// to the changed lines.
func ContentHash(f *diff.FileEntry) string {
	return contentHash(f, "")
}

// contentHash is ContentHash with an identity for the new side to use when f has no new blob ID.
func contentHash(f *diff.FileEntry, newID string) string {
	h := sha256.New()
	oldPath := f.OldPath
	if oldPath == f.Path {
		oldPath = ""
	}
	if id := nonZero(f.NewSHA); id != "" {
		newID = id
	}
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%s\x00%s\n",
		f.Path, oldPath, nonZero(f.OldMode), nonZero(f.NewMode), nonZero(f.OldSHA), newID)
	// Deleted symlinks and submodules keep their own status but have a zero new mode.
	gone := f.Status == diff.StatusDeleted || (nonZero(f.OldMode) != "" && nonZero(f.NewMode) == "")
	if newID == "" && !gone {
		fmt.Fprintf(h, "%s\x00%d\x00%d\x00%d\x00%d\x00%t\n",
			f.Status, f.Added, f.Removed, f.OldSize, f.NewSize, f.Binary)
		if len(f.Hunks) == 0 {
			h.Write([]byte(f.RawPatch))
		}
		for _, hk := range f.Hunks {
			for _, ln := range hk.Lines {
				if ln.Kind != diff.LineContext {
					fmt.Fprintf(h, "%d:%d:%d:%t:%s\n", ln.Kind, ln.OldNum, ln.NewNum, ln.NoNewline, ln.Text)
				}
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// nonZero maps git's all-zero object IDs and modes ("does not exist" or "not computed") to "".
func nonZero(s string) string {
	if strings.Trim(s, "0") == "" {
		return ""
	}
	return s
}
