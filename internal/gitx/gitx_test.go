package gitx

import (
	"context"
	"errors"
	"testing"
)

func TestValidateArgsAllowlist(t *testing.T) {
	allowed := [][]string{
		{"version"},
		{"rev-parse", "--show-toplevel"},
		{"symbolic-ref", "-q", "refs/remotes/origin/HEAD"},
		{"for-each-ref", "refs/heads"},
		{"worktree", "list", "--porcelain", "-z"},
		{"merge-base", "main", "HEAD"},
		{"rev-list", "--count", "main..HEAD"},
		{"-c", "core.fsmonitor=false", "-c", "core.quotepath=false", "diff", "--no-color"},
		{"status", "--porcelain=v2", "-z"},
		{"ls-files", "--others", "--exclude-standard", "-z"},
		{"cat-file", "-s", "abc123"},
		{"hash-object", "-t", "tree", "/dev/null"},
		{"hash-object", "--", "a.txt"},
		{"check-attr", "linguist-generated", "-z", "--stdin"},
		{"remote", "get-url", "origin"},
	}
	for _, args := range allowed {
		if err := ValidateArgs(args); err != nil {
			t.Errorf("expected allowed %v, got error: %v", args, err)
		}
	}

	denied := [][]string{
		{},
		{"checkout", "main"},
		{"switch", "main"},
		{"commit", "-m", "hi"},
		{"add", "."},
		{"push"},
		{"fetch"},
		{"reset", "--hard"},
		{"config", "safe.directory", "*"},
		{"symbolic-ref", "HEAD", "refs/heads/main"},
		{"symbolic-ref", "-d", "refs/remotes/origin/HEAD"},
		{"worktree", "add", "/tmp/x"},
		{"worktree", "remove", "/tmp/x"},
		{"remote", "add", "evil", "https://example.com"},
		{"hash-object", "-w", "a.txt"},
		{"hash-object", "-tw", "blob", "a.txt"},
		{"-c", "core.pager=sh", "diff"},
	}
	for _, args := range denied {
		err := ValidateArgs(args)
		if !errors.Is(err, ErrDisallowed) {
			t.Errorf("expected ErrDisallowed for %v, got %v", args, err)
		}
	}
}

func TestParseVersion(t *testing.T) {
	v, err := ParseVersion("git version 2.56.0\n")
	if err != nil {
		t.Fatal(err)
	}
	if v.Major != 2 || v.Minor != 56 || v.Patch != 0 || !v.Supported() {
		t.Fatalf("unexpected version: %+v", v)
	}
	old, err := ParseVersion("git version 2.35.9.windows.1")
	if err != nil {
		t.Fatal(err)
	}
	if old.Supported() {
		t.Fatalf("expected 2.35.9 unsupported")
	}
	min, err := ParseVersion("git version 2.36.0")
	if err != nil {
		t.Fatal(err)
	}
	if !min.Supported() {
		t.Fatalf("expected 2.36.0 supported")
	}
}

func TestCheckVersionLive(t *testing.T) {
	v, err := CheckVersion(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !v.Supported() {
		t.Fatalf("installed git %s < 2.36", v)
	}
}
