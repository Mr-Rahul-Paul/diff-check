package gitx

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func isolate(t *testing.T) {
	t.Helper()
	for k, v := range map[string]string{
		"GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "Test", "GIT_AUTHOR_EMAIL": "test@example.com",
		"GIT_COMMITTER_NAME": "Test", "GIT_COMMITTER_EMAIL": "test@example.com",
	} {
		t.Setenv(k, v)
	}
}

func rawGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func testRepo(t *testing.T) string {
	t.Helper()
	isolate(t)
	dir := t.TempDir()
	rawGit(t, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rawGit(t, dir, "add", ".")
	rawGit(t, dir, "commit", "-q", "-m", "init")
	return dir
}

// Every entry here either writes to disk, moves a ref, or runs a configured program.
func TestValidateArgsBypasses(t *testing.T) {
	denied := [][]string{
		{"rev-list", "--output=/tmp/x", "HEAD"},
		{"diff", "--output=/tmp/x", "HEAD"},
		{"diff", "--output", "/tmp/x", "HEAD"},
		{"rev-list", "--outpu=/tmp/x", "HEAD"},
		{"diff", "-S", "--", "--output=/tmp/x"},
		{"diff", "--ext-diff", "HEAD"},
		{"diff", "--textconv", "HEAD"},
		{"cat-file", "--textconv", "HEAD:a"},
		{"cat-file", "--filters", "HEAD:a"},
		{"symbolic-ref", "--", "HEAD", "refs/heads/evil"},
		{"symbolic-ref", "-qd", "refs/heads/x"},
		{"symbolic-ref", "--del", "refs/heads/x"},
		{"symbolic-ref", "-m", "why", "HEAD"},
		{"hash-object", "-t", "--", "-w", "a.txt"},
		{"hash-object", "--path", "--", "-w", "a.txt"},
		{"hash-object", "--pat", "--", "-w", "a.txt"},
	}
	for _, args := range denied {
		if err := ValidateArgs(args); !errors.Is(err, ErrDisallowed) {
			t.Errorf("expected ErrDisallowed for %v, got %v", args, err)
		}
	}
	allowed := [][]string{
		{"diff", "--no-ext-diff", "--no-textconv", "--text", "HEAD", "--", "--output=x", "--ext-diff"},
		{"diff", "-z", "--", "--output=x"},
		{"hash-object", "--", "-w", "--write"},
		{"hash-object", "--no-filters", "--stdin-paths"},
		{"symbolic-ref", "--short", "HEAD"},
		{"cat-file", "--batch-check", "-Z"},
	}
	for _, args := range allowed {
		if err := ValidateArgs(args); err != nil {
			t.Errorf("expected allowed %v, got %v", args, err)
		}
	}
}

// Launched from a git hook or alias, the app inherits variables that point git at another repository.
func TestRunIgnoresInheritedRepoEnv(t *testing.T) {
	other := testRepo(t)
	dir := testRepo(t)
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(other, ".git", "index"))
	t.Setenv("GIT_GLOB_PATHSPECS", "1")
	out, err := Run(context.Background(), dir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		t.Fatal(err)
	}
	want, _ := filepath.EvalSymlinks(filepath.Join(dir, ".git"))
	if got := strings.TrimSpace(string(out)); got != want {
		t.Fatalf("git dir = %q, want %q", got, want)
	}
	if _, err := Run(context.Background(), dir, "diff", "--no-color", "HEAD", "--", "a.txt"); err != nil {
		t.Fatalf("literal pathspecs broken by inherited env: %v", err)
	}
}

func TestRunNeverStartsFsmonitorHook(t *testing.T) {
	dir := testRepo(t)
	mark := filepath.Join(t.TempDir(), "ran")
	hook := filepath.Join(t.TempDir(), "hook")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntouch '"+mark+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	rawGit(t, dir, "config", "core.fsmonitor", hook)
	// The user's own GIT_CONFIG_COUNT entries must survive next to ours.
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.abbrev")
	t.Setenv("GIT_CONFIG_VALUE_0", "13")
	for _, args := range [][]string{
		{"ls-files", "--others", "-z"}, {"check-attr", "text", "a.txt"}, {"diff", "HEAD"}, {"status", "--porcelain=v2"},
	} {
		if _, err := Run(context.Background(), dir, args...); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(mark); err == nil {
			t.Fatalf("%v ran the configured fsmonitor hook", args)
		}
	}
	out, err := Run(context.Background(), dir, "rev-parse", "--short", "HEAD")
	if err != nil || len(strings.TrimSpace(string(out))) != 13 {
		t.Fatalf("user GIT_CONFIG_COUNT entry lost: %q %v", out, err)
	}
}

// A partial clone fetches missing blobs on demand, which writes objects and uses the network.
func TestRunNeverLazyFetches(t *testing.T) {
	src := testRepo(t)
	rawGit(t, src, "config", "uploadpack.allowFilter", "true")
	blob := rawGit(t, src, "rev-parse", "HEAD:a.txt")
	dst := filepath.Join(t.TempDir(), "partial")
	rawGit(t, src, "clone", "-q", "--no-checkout", "--filter=blob:none", "file://"+src, dst)
	v, err := CheckVersion(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if v.Major == 2 && v.Minor < 45 {
		t.Skip("git has no GIT_NO_LAZY_FETCH")
	}
	if _, err := Run(context.Background(), dst, "cat-file", "-p", blob); err == nil {
		t.Fatal("missing blob was fetched from the promisor remote")
	}
}

// slowRepo makes `git diff` run a clean filter that sleeps in a grandchild process holding git's pipes.
func slowRepo(t *testing.T) string {
	t.Helper()
	dir := testRepo(t)
	if err := os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("*.txt filter=slow\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rawGit(t, dir, "config", "filter.slow.clean", "sleep 5; cat")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestCancelReturnsPromptlyAndReportsContextError(t *testing.T) {
	dir := slowRepo(t)
	before := runtime.NumGoroutine()
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	start := time.Now()
	_, err := Run(ctx, dir, "diff", "HEAD")
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("cancelled git took %v to return", d)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("errors.Is(err, context.Canceled) = false for %v", err)
	}
	for range 50 {
		if runtime.NumGoroutine() <= before {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("goroutines leaked: %d before, %d after", before, runtime.NumGoroutine())
}

func TestTimeoutMessage(t *testing.T) {
	dir := slowRepo(t)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err := Run(ctx, dir, "diff", "HEAD")
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("want a timeout error, got %v", err)
	}
}

func TestMissingDirError(t *testing.T) {
	isolate(t)
	dir := filepath.Join(t.TempDir(), "gone")
	_, err := Run(context.Background(), dir, "rev-parse", "HEAD")
	if !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), dir) {
		t.Fatalf("error should name the missing folder, got %v", err)
	}
}

func TestStderrIsBounded(t *testing.T) {
	var w tailBuffer
	for range 10000 {
		w.Write([]byte("warning: something noisy happened\n"))
	}
	w.Write([]byte("fatal: the real reason\n"))
	if s := w.String(); len(s) > maxStderr || !strings.HasSuffix(s, "fatal: the real reason\n") {
		t.Fatalf("len %d, tail %q", len(s), s[max(0, len(s)-40):])
	}
}
