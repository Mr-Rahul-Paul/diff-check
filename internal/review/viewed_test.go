package review

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"diffdeck/internal/diff"
)

var oddNames = []string{"with space", "q\"uote", "\"lead", "tab\there", "new\nline", "ünï", "-dash", "*", "back\\slash"}

func TestContentHashSameBeforeAndAfterLoadAndCommit(t *testing.T) {
	base := map[string]string{"mod.go": "a\nb\n", "gone": "x\n", "old name": "1\n2\n3\n4\n5\n", "bin": "\x00\x01", "big": "x\n"}
	for _, n := range oddNames {
		base["odd/"+n] = "one\n"
	}
	dir := newRepo(t, base)
	write(t, dir, "mod.go", "a\nB\n")
	write(t, dir, "bin", "\x00\x02")
	write(t, dir, "big", strings.Repeat("line\n", 2000))
	write(t, dir, "new.txt", "fresh\n")
	write(t, dir, "new\nfile", "fresh\n")
	write(t, dir, "tool.sh", "#!/bin/sh\n")
	os.Chmod(filepath.Join(dir, "tool.sh"), 0o755)
	os.Symlink("mod.go", filepath.Join(dir, "link"))
	os.Remove(filepath.Join(dir, "gone"))
	os.Rename(filepath.Join(dir, "old name"), filepath.Join(dir, "new name"))
	for _, n := range oddNames {
		write(t, dir, "odd/"+n, "two\n")
	}

	want := map[string]string{}
	res, _, revs := analyze(t, dir, diff.ScopeAll)
	for _, r := range revs {
		want[r.File.Path] = r.ContentHash
		if r.newID != "" {
			t.Errorf("%q got no blob ID", r.File.Path)
		}
	}
	check := func(step string, revs []*FileReview) {
		t.Helper()
		if len(revs) != len(want) {
			t.Errorf("%s: %d files, want %d", step, len(revs), len(want))
		}
		for _, r := range revs {
			if r.ContentHash != want[r.File.Path] {
				t.Errorf("%s: hash of %q changed", step, r.File.Path)
			}
			if ContentHash(r.File) != r.ContentHash {
				t.Errorf("%s: ContentHash(%q) differs from the review", step, r.File.Path)
			}
		}
	}
	loadAll(t, res, revs)
	check("patches loaded", revs)

	for _, r := range revs { // context expanded in the viewer
		for i := range r.File.Hunks {
			h := &r.File.Hunks[i]
			h.Lines = append([]diff.Line{{Kind: diff.LineContext, Text: "ctx"}}, h.Lines...)
			h.Header = "@@ changed @@"
		}
		RecomputeFlags(r, revs)
	}
	check("context expanded", revs)

	_, _, revs = analyze(t, dir, diff.ScopeUncommitted)
	check("uncommitted scope", revs)
	git(t, dir, "add", "-A")
	_, _, revs = analyze(t, dir, diff.ScopeAll)
	check("staged", revs)
	commitAll(t, dir)
	_, _, revs = analyze(t, dir, diff.ScopeAll)
	check("committed", revs)
	_, _, revs = analyze(t, dir, diff.ScopeCommitted)
	check("committed scope", revs)
}

// Edits that keep every count and size the same must still change the hash, loaded or not.
func TestContentHashSeesEveryEdit(t *testing.T) {
	dir := newRepo(t, map[string]string{"bin": "\x00a", "big": "x\n"})
	hashes := func() [3]string {
		_, m, _ := analyze(t, dir, diff.ScopeAll)
		return [3]string{m["bin"].ContentHash, m["big"].ContentHash, m["newbin"].ContentHash}
	}
	write(t, dir, "bin", "\x00b")
	write(t, dir, "newbin", "\x00b")
	write(t, dir, "big", strings.Repeat("one\n", 2000))
	before := hashes()
	write(t, dir, "bin", "\x00c")
	write(t, dir, "newbin", "\x00c")
	write(t, dir, "big", strings.Repeat("two\n", 2000))
	after := hashes()
	for i, name := range []string{"changed binary", "large file", "untracked binary"} {
		if before[i] == after[i] {
			t.Errorf("%s: edit did not change the hash", name)
		}
	}
}

func TestContentHashUnhashableFiles(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can read everything")
	}
	dir := newRepo(t, map[string]string{"a": "a\n"})
	for i := range 5 {
		write(t, dir, fmt.Sprintf("n%d", i), "n\n")
	}
	os.Chmod(filepath.Join(dir, "n2"), 0)
	_, m, _ := analyze(t, dir, diff.ScopeAll)
	if m["n2"].newID == "" {
		t.Error("unreadable file has no substitute identity")
	}
	for _, p := range []string{"n0", "n1", "n3", "n4"} {
		if m[p].File.NewSHA == "" {
			t.Errorf("%s lost its blob ID because of an unreadable neighbour", p)
		}
	}
}

func TestSubmoduleHash(t *testing.T) {
	sub := newRepo(t, map[string]string{"s": "1\n"})
	dir := newRepo(t, map[string]string{"a": "a\n"})
	git(t, dir, "-c", "protocol.file.allow=always", "submodule", "add", "-q", sub, "sub")
	commitAll(t, dir)
	git(t, dir, "branch", "-f", "main")
	move := func() string {
		write(t, dir, "sub/s", t.Name()+fmt.Sprint(os.Getpid())+git(t, dir+"/sub", "rev-parse", "HEAD"))
		commitAll(t, filepath.Join(dir, "sub"))
		return git(t, dir+"/sub", "rev-parse", "HEAD")
	}
	head := move()
	res, m, revs := analyze(t, dir, diff.ScopeAll)
	h1 := m["sub"].ContentHash
	if m["sub"].File.NewSHA != head {
		t.Errorf("NewSHA = %q, want %q", m["sub"].File.NewSHA, head)
	}
	loadAll(t, res, revs)
	if m["sub"].ContentHash != h1 {
		t.Error("loading changed the hash")
	}
	f1, err := Fingerprint(context.Background(), dir, dir)
	if err != nil {
		t.Fatal(err)
	}
	move()
	_, m, _ = analyze(t, dir, diff.ScopeAll)
	if m["sub"].ContentHash == h1 {
		t.Error("second submodule commit did not change the hash")
	}
	if f2, _ := Fingerprint(context.Background(), dir, dir); f2 == f1 {
		t.Error("second submodule commit did not change the fingerprint")
	}
}

func TestReviewWritesNothingToTheRepo(t *testing.T) {
	dir := newRepo(t, map[string]string{"a": "a\n", "bin": "\x00", "package.json": "{}\n"})
	write(t, dir, "a", "b\n")
	write(t, dir, "bin", "\x00\x01")
	write(t, dir, "new", "n\n")
	write(t, dir, "package.json", "{\"a\":1}\n")
	snapshot := func() string {
		var s strings.Builder
		filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			info, err := d.Info()
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&s, "%s %d %d\n", p, info.Size(), info.ModTime().UnixNano())
			return nil
		})
		return s.String()
	}
	before := snapshot()
	res, _, revs := analyze(t, dir, diff.ScopeAll)
	loadAll(t, res, revs)
	if _, err := Fingerprint(context.Background(), dir, dir); err != nil {
		t.Fatal(err)
	}
	if after := snapshot(); after != before {
		t.Errorf("repo changed:\n%s\n%s", before, after)
	}
}

// With nothing but untracked files no object ID in the diff tells which hash the repo uses.
func TestContentHashOfUntrackedSymlinkInSHA256Repo(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main", "--object-format=sha256")
	commitAll(t, dir)
	git(t, dir, "checkout", "-q", "-b", "feat")
	if err := os.Symlink("nowhere", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	_, before, _ := analyze(t, dir, diff.ScopeAll)
	commitAll(t, dir)
	_, after, _ := analyze(t, dir, diff.ScopeCommitted)
	if before["link"].ContentHash != after["link"].ContentHash {
		t.Error("the hash changed when the symlink was committed")
	}
}
