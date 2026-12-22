package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func inspectRepo(t *testing.T) string {
	t.Helper()
	for k, v := range map[string]string{
		"GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "T", "GIT_AUTHOR_EMAIL": "t@example.com",
		"GIT_COMMITTER_NAME": "T", "GIT_COMMITTER_EMAIL": "t@example.com",
	} {
		t.Setenv(k, v)
	}
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"}, {"commit", "-q", "--allow-empty", "-m", "1"}, {"checkout", "-q", "-b", "feat"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

func runCaptured(t *testing.T, args ...string) (string, error) {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	old := os.Stdout
	os.Stdout = f
	defer func() { os.Stdout = old }()
	runErr := runInspect(args)
	data, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(data), runErr
}

func TestInspectFlagsLargeFiles(t *testing.T) {
	dir := inspectRepo(t)
	content := strings.Repeat("x\n", 2000) + "key = AK" + "IAIOSFODNN7EXAMPLE\n"
	if err := os.WriteFile(filepath.Join(dir, "big.txt"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runCaptured(t, dir, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got inspectJSON
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Files) != 1 || !got.Files[0].Collapsed || len(got.Files[0].Flags) != 1 ||
		got.Files[0].Flags[0].RuleID != "possible-secret" || got.Files[0].Flags[0].Line != 2001 {
		t.Errorf("got %+v", got.Files)
	}
}

func TestInspectTextOutputIsSafe(t *testing.T) {
	dir := inspectRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "a\x1b[2J\nb"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runCaptured(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "\x1b") || !strings.Contains(out, "a<0x1B>[2J␊b") {
		t.Errorf("unsafe output: %q", out)
	}
}

func TestInspectArguments(t *testing.T) {
	if _, err := runCaptured(t, "-h"); err != nil {
		t.Errorf("-h: %v", err)
	}
	if _, err := runCaptured(t, "one", "two"); err == nil {
		t.Error("two paths were accepted")
	}
}

// The operation shown belongs to the inspected branch, not to the worktree inspect was started in.
func TestInspectOperationOfSelectedBranch(t *testing.T) {
	dir := inspectRepo(t)
	if err := os.WriteFile(filepath.Join(dir, ".git", "BISECT_LOG"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for branch, want := range map[string]string{"feat": "Bisect in progress", "main": ""} {
		out, err := runCaptured(t, dir, "--json", "--branch", branch)
		if err != nil {
			t.Fatal(err)
		}
		var got inspectJSON
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatal(err)
		}
		if got.Operation != want {
			t.Errorf("%s: operation %q, want %q", branch, got.Operation, want)
		}
	}
}
