package review

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"diffdeck/internal/diff"
	"diffdeck/internal/gitx"
)

const (
	// Files larger than this are identified by size and mtime instead of being read again.
	maxHashBytes = 8 * 1024 * 1024
	// Limits for reading committed blobs just to look for a generated-code header.
	maxHeadBlobBytes  = 256 * 1024
	maxHeadTotalBytes = 32 * 1024 * 1024
	headBytes         = 4096
)

// fillWorktreeIDs sets NewSHA (and NewMode for untracked files) on entries whose new side is on disk and
// for which git reported no blob ID. All regular files are hashed by one read-only `git hash-object`
// process, so the ID equals the one the file gets when it is staged or committed.
// It returns substitute identities for files that could not be given a blob ID.
func fillWorktreeIDs(ctx context.Context, res *diff.DiffResult) map[*diff.FileEntry]string {
	if res.RunDir == "" || res.Target != "" {
		return nil
	}
	idLen := 0 // length of this repo's object IDs, once known
	var todo []*diff.FileEntry
	for _, f := range res.Files {
		idLen = max(idLen, len(f.OldSHA), len(f.NewSHA))
		if f.Status != diff.StatusDeleted && nonZero(f.NewSHA) == "" && (f.Untracked || nonZero(f.NewMode) != "") {
			todo = append(todo, f)
		}
	}

	other := make(map[*diff.FileEntry]string)
	var regular []*diff.FileEntry
	var stdin bytes.Buffer
	for _, f := range todo {
		full := filepath.Join(res.RunDir, f.Path)
		info, err := os.Lstat(full)
		if err != nil {
			other[f] = "missing"
			continue
		}
		mode := info.Mode()
		switch {
		case mode.IsDir():
			if head := submoduleHead(ctx, full); head != "" {
				f.NewSHA = head
			}
		case mode&os.ModeSymlink != 0:
			if f.Untracked {
				f.NewMode = "120000"
			}
			if idLen == 0 { // nothing but untracked files
				idLen = objectIDLen(ctx, res.RunDir)
			}
			if target, err := os.Readlink(full); err == nil {
				f.NewSHA = blobID([]byte(target), idLen == 64)
			}
		case mode.IsRegular():
			if f.Untracked {
				f.NewMode = "100644"
				if mode&0o100 != 0 {
					f.NewMode = "100755"
				}
			}
			other[f] = fmt.Sprintf("stat:%d:%d", info.Size(), info.ModTime().UnixNano())
			if info.Size() > maxHashBytes || !readable(full) {
				continue
			}
			regular = append(regular, f)
			stdin.WriteString(quoteStdinPath(f.Path))
			stdin.WriteByte('\n')
		}
	}
	if len(regular) == 0 {
		return other
	}

	// On failure git stops at the offending path, having printed the IDs of all paths before it.
	out, _ := gitx.RunStdin(ctx, res.RunDir, stdin.Bytes(), "hash-object", "--stdin-paths")
	ids := strings.Fields(string(out))
	for i, f := range regular {
		if i < len(ids) && (len(ids[i]) == 40 || len(ids[i]) == 64) {
			f.NewSHA = ids[i]
			delete(other, f)
		} else if ctx.Err() == nil {
			if data, err := os.ReadFile(filepath.Join(res.RunDir, f.Path)); err == nil {
				sum := sha256.Sum256(data)
				other[f] = "raw:" + hex.EncodeToString(sum[:])
			}
		}
	}
	return other
}

func readable(path string) bool {
	fh, err := os.Open(path)
	if err != nil {
		return false
	}
	_ = fh.Close()
	return true
}

func objectIDLen(ctx context.Context, dir string) int {
	out, err := gitx.Run(ctx, dir, "rev-parse", "--show-object-format")
	if err == nil && strings.TrimSpace(string(out)) == "sha256" {
		return 64
	}
	return 40
}

// blobID computes the git blob object ID of data.
func blobID(data []byte, sha256Repo bool) string {
	buf := append([]byte("blob "+strconv.Itoa(len(data))+"\x00"), data...)
	if sha256Repo {
		sum := sha256.Sum256(buf)
		return hex.EncodeToString(sum[:])
	}
	sum := sha1.Sum(buf)
	return hex.EncodeToString(sum[:])
}

// quoteStdinPath encodes p for `--stdin-paths`, which is line based and C-unquotes lines that start with
// a double quote.
func quoteStdinPath(p string) string {
	if !strings.ContainsAny(p, "\n\r") && !strings.HasPrefix(p, `"`) {
		return p
	}
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(p); i++ {
		if c := p[i]; c < 0x20 || c >= 0x7F || c == '"' || c == '\\' {
			fmt.Fprintf(&b, "\\%03o", c)
		} else {
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// submoduleHead returns the commit checked out in the submodule at dir, or "" when it is not populated.
func submoduleHead(ctx context.Context, dir string) string {
	// Without this check git would answer for the enclosing repository.
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
		return ""
	}
	out, err := gitx.Run(ctx, dir, "rev-parse", "--verify", "-q", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// findGeneratedHeaders returns the files whose first lines on the new side carry a generated-code marker.
// Hunks alone are not enough: patches load later, and a hunk seldom includes the top of the file.
func findGeneratedHeaders(ctx context.Context, res *diff.DiffResult) map[*diff.FileEntry]bool {
	out := make(map[*diff.FileEntry]bool)
	if res.RunDir == "" {
		return out
	}
	bySHA := make(map[string][]*diff.FileEntry)
	var check bytes.Buffer
	for _, f := range res.Files {
		if f.Status == diff.StatusDeleted || f.Binary || f.Submodule || f.Symlink || isLockOrGeneratedPath(f.Path) {
			continue
		}
		if res.Target == "" {
			if isGeneratedHead(readHead(filepath.Join(res.RunDir, f.Path))) {
				out[f] = true
			}
			continue
		}
		if sha := nonZero(f.NewSHA); sha != "" {
			if bySHA[sha] == nil {
				check.WriteString(sha + "\n")
			}
			bySHA[sha] = append(bySHA[sha], f)
		}
	}
	if len(bySHA) == 0 {
		return out
	}

	sizes, err := gitx.RunStdin(ctx, res.RunDir, check.Bytes(), "cat-file", "--batch-check=%(objectname) %(objecttype) %(objectsize)")
	if err != nil {
		return out
	}
	var want bytes.Buffer
	total := int64(0)
	for _, line := range strings.Split(string(sizes), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[1] != "blob" {
			continue
		}
		size, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil || size > maxHeadBlobBytes || total+size > maxHeadTotalBytes {
			continue
		}
		total += size
		want.WriteString(fields[0] + "\n")
	}
	if want.Len() == 0 {
		return out
	}
	blobs, err := gitx.RunStdin(ctx, res.RunDir, want.Bytes(), "cat-file", "--batch")
	if err != nil {
		return out
	}
	r := bufio.NewReader(bytes.NewReader(blobs))
	for {
		header, err := r.ReadString('\n')
		if err != nil {
			return out
		}
		fields := strings.Fields(header)
		if len(fields) != 3 {
			continue // "<id> missing"
		}
		size, err := strconv.Atoi(fields[2])
		if err != nil {
			return out
		}
		head := make([]byte, min(size, headBytes))
		if _, err := io.ReadFull(r, head); err != nil {
			return out
		}
		if _, err := r.Discard(size - len(head) + 1); err != nil {
			return out
		}
		if isGeneratedHead(head) {
			for _, f := range bySHA[fields[0]] {
				out[f] = true
			}
		}
	}
}

func readHead(path string) []byte {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	fh, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer fh.Close()
	buf := make([]byte, headBytes)
	n, _ := io.ReadFull(fh, buf)
	return buf[:n]
}

func isGeneratedHead(head []byte) bool {
	for i, line := range bytes.SplitN(head, []byte{'\n'}, 6) {
		if i < 5 && isGeneratedLine(string(line)) {
			return true
		}
	}
	return false
}
