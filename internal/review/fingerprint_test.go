package review

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func fp(t testing.TB, dir, wt string) string {
	t.Helper()
	s, err := Fingerprint(context.Background(), dir, wt)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestFingerprintNoticesChanges(t *testing.T) {
	dir := newRepo(t, map[string]string{"a": "a\n", "b": "b\n"})
	linked := filepath.Join(t.TempDir(), "wt")
	keepTimes := func(rel, content string) {
		full := filepath.Join(dir, rel)
		info, err := os.Stat(full)
		if err != nil {
			t.Fatal(err)
		}
		write(t, dir, rel, content)
		if err := os.Chtimes(full, info.ModTime(), info.ModTime()); err != nil {
			t.Fatal(err)
		}
	}
	steps := []struct {
		name string
		do   func()
	}{
		{"first edit", func() { write(t, dir, "a", "a1\n") }},
		{"second edit, same size", func() { write(t, dir, "a", "a2\n") }},
		{"third edit, same size and mtime", func() { time.Sleep(10 * time.Millisecond); keepTimes("a", "a3\n") }},
		{"stage", func() { git(t, dir, "add", "a") }},
		{"edit after staging", func() { write(t, dir, "a", "a4\n") }},
		{"unstage", func() { git(t, dir, "reset", "-q") }},
		{"untracked file", func() { write(t, dir, "u\nx", "1") }},
		{"untracked edit", func() { write(t, dir, "u\nx", "2") }},
		{"delete", func() { os.Remove(filepath.Join(dir, "b")) }},
		{"commit", func() { commitAll(t, dir) }},
		{"new branch", func() { git(t, dir, "branch", "other") }},
		{"switch to a branch at the same commit", func() { git(t, dir, "checkout", "-q", "other") }},
		{"base fetched", func() { git(t, dir, "update-ref", "refs/remotes/origin/main", "main") }},
		{"merge in progress", func() {
			git(t, dir, "checkout", "-q", "-b", "side", "main")
			git(t, dir, "commit", "-q", "--allow-empty", "-m", "s")
			git(t, dir, "checkout", "-q", "other")
			fpBefore := fp(t, dir, dir)
			git(t, dir, "merge", "-q", "--no-commit", "--no-ff", "side")
			if fp(t, dir, dir) == fpBefore {
				t.Error("merge without changes in progress went unnoticed")
			}
		}},
	}
	last := fp(t, dir, dir)
	for _, s := range steps {
		s.do()
		now := fp(t, dir, dir)
		if now == last {
			t.Errorf("%s: fingerprint did not change", s.name)
		}
		if again := fp(t, dir, dir); again != now {
			t.Errorf("%s: fingerprint is not stable", s.name)
		}
		last = now
	}

	// A branch that is not checked out can become checked out in another worktree.
	last = fp(t, dir, "")
	git(t, dir, "worktree", "add", "-q", linked, "feat")
	if fp(t, dir, "") == last {
		t.Error("new worktree went unnoticed")
	}
}

func TestFingerprintReportsErrors(t *testing.T) {
	dir := newRepo(t, map[string]string{"a": "a\n"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if s, err := Fingerprint(ctx, dir, ""); err == nil || s != "" {
		t.Errorf("cancelled: got %q, %v", s, err)
	}
	if s, err := Fingerprint(context.Background(), filepath.Join(dir, "missing"), ""); err == nil || s != "" {
		t.Errorf("missing repo: got %q, %v", s, err)
	}
	unborn := t.TempDir()
	git(t, unborn, "init", "-q")
	if _, err := Fingerprint(context.Background(), unborn, unborn); err != nil {
		t.Errorf("repo without commits: %v", err)
	}
}
