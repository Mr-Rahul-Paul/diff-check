package pr

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// setup makes a repo with a GitHub remote and puts a fake gh with the given shell body first in PATH.
// It returns the repo and a function counting gh runs.
func setup(t *testing.T, body string) (string, func() int) {
	t.Helper()
	dir, bin := t.TempDir(), t.TempDir()
	git(t, dir, "init", "-q", "-b", "feat")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "1")
	git(t, dir, "remote", "add", "origin", "git@github.com:acme/x.git")
	log := filepath.Join(bin, "log")
	script := fmt.Sprintf("#!/bin/sh\necho \"$@\" >> '%s'\n%s\n", log, body)
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	return dir, func() int {
		data, _ := os.ReadFile(log)
		return strings.Count(string(data), "\n")
	}
}

func reply(head string) string {
	return fmt.Sprintf(`echo '[{"number":7,"state":"OPEN","headRefOid":"%s","headRepositoryOwner":{"login":"acme"}}]'`, head)
}

func lookup(c *Client, dir string) (*PRInfo, string) {
	return c.Lookup(context.Background(), dir, "feat", "refs/heads/feat")
}

func TestNotPushedFollowsLocalCommitsAndPushes(t *testing.T) {
	dir, runs := setup(t, `cat "$(dirname "$0")/reply"`)
	setReply := func(head string) {
		p := filepath.Join(strings.Split(os.Getenv("PATH"), ":")[0], "reply")
		body := strings.TrimSuffix(strings.TrimPrefix(reply(head), "echo '"), "'")
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	setReply(git(t, dir, "rev-parse", "HEAD"))
	c := NewClient()
	first, reason := lookup(c, dir)
	if first == nil || !first.HasNotPushed || first.NotPushed != 0 {
		t.Fatalf("got %+v, %q", first, reason)
	}
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "2")
	if info, _ := lookup(c, dir); info.NotPushed != 1 {
		t.Errorf("after a local commit: %d not pushed, want 1", info.NotPushed)
	}
	if first.NotPushed != 0 {
		t.Error("a result handed out earlier was modified")
	}
	if runs() != 1 {
		t.Errorf("gh ran %d times, want 1", runs())
	}
	head := git(t, dir, "rev-parse", "HEAD")
	setReply(head)
	git(t, dir, "update-ref", "refs/remotes/origin/feat", head) // what a push does locally
	if info, _ := lookup(c, dir); info.NotPushed != 0 {
		t.Errorf("after a push: %d not pushed, want 0", info.NotPushed)
	}
}

func TestLookupTimeoutWithChildHoldingPipes(t *testing.T) {
	old := ghTimeout
	ghTimeout = 200 * time.Millisecond
	defer func() { ghTimeout = old }()
	dir, _ := setup(t, "sleep 5 &\nwait")
	start := time.Now()
	_, reason := lookup(NewClient(), dir)
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("lookup took %v", d)
	}
	if reason != "gh timed out (offline?)" {
		t.Errorf("reason %q", reason)
	}
}

func TestCancelledLookupIsNotCached(t *testing.T) {
	dir, _ := setup(t, "[ -e slow ] && sleep 5\n"+reply("x"))
	if err := os.WriteFile(filepath.Join(dir, "slow"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	c := NewClient()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if info, _ := c.Lookup(ctx, dir, "feat", "refs/heads/feat"); info != nil {
		t.Fatal("expected no result")
	}
	os.Remove(filepath.Join(dir, "slow"))
	if info, reason := lookup(c, dir); info == nil {
		t.Errorf("cancelled result was cached: %q", reason)
	}
}

func TestFailuresAreCachedOnlyBriefly(t *testing.T) {
	dir, _ := setup(t, "echo 'error connecting to api.github.com' >&2; exit 1")
	c := NewClient()
	if _, reason := lookup(c, dir); reason != "gh offline" {
		t.Errorf("reason %q", reason)
	}
	for _, ent := range c.cache {
		if left := time.Until(ent.expiresAt); left > failureTTL {
			t.Errorf("failure cached for %v", left)
		}
	}
	if len(c.cache) != 1 {
		t.Errorf("%d cache entries, want 1", len(c.cache))
	}
}

func TestConcurrentLookupsShareOneRun(t *testing.T) {
	dir, runs := setup(t, "sleep 0.3\n"+reply("x"))
	c := NewClient()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if info, reason := lookup(c, dir); info == nil {
				t.Errorf("no result: %q", reason)
			}
		})
	}
	wg.Wait()
	if runs() != 1 {
		t.Errorf("gh ran %d times, want 1", runs())
	}
}

func TestInvalidateDuringLookup(t *testing.T) {
	dir, runs := setup(t, "sleep 0.3\n"+reply("x"))
	c := NewClient()
	var wg sync.WaitGroup
	wg.Go(func() { lookup(c, dir) })
	for runs() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	c.Invalidate(dir, "feat")
	wg.Wait()
	lookup(c, dir)
	if runs() != 2 {
		t.Errorf("gh ran %d times, want 2: the invalidated answer was cached", runs())
	}
}

func TestGhIgnoresHostAndColourSettings(t *testing.T) {
	t.Setenv("GH_FORCE_TTY", "100%")
	t.Setenv("CLICOLOR_FORCE", "1")
	dir, _ := setup(t, `[ -n "$GH_FORCE_TTY$CLICOLOR_FORCE" ] && { echo coloured; exit; }
[ "$4" = github.com/acme/x ] || { echo "wrong repo $4" >&2; exit 1; }
`+reply("x"))
	if info, reason := lookup(NewClient(), dir); info == nil {
		t.Errorf("reason %q", reason)
	}
}

func TestFailureReason(t *testing.T) {
	cases := []struct {
		code         int
		stderr, want string
	}{
		{1, "GraphQL: Could not resolve to a Repository with the name 'acme/oauth-login'. (repository)", "Repository not found on GitHub, or no access"},
		{1, "error connecting to api.github.com\ncheck your internet connection or https://githubstatus.com", "gh offline"},
		{1, `Post "https://api.github.com/graphql": dial tcp: lookup api.github.com: no such host`, "gh offline"},
		{4, "To get started with GitHub CLI, please run:  gh auth login", "gh not logged in"},
		{1, "HTTP 401: Bad credentials (https://api.github.com/graphql)", "gh not logged in"},
		{1, "GraphQL: author field broken\nmore", "gh unavailable: GraphQL: author field broken"},
	}
	for _, tc := range cases {
		if got := failureReason(tc.code, tc.stderr, nil); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.stderr, got, tc.want)
		}
	}
}

func TestParseGitHubRepoMoreForms(t *testing.T) {
	for in, want := range map[string]string{
		"https://user:tok@github.com/acme/x.git": "acme/x",
		"https://GitHub.com/acme/x":              "acme/x",
		"https://www.github.com/acme/x":          "acme/x",
		"ssh://git@github.com:22/acme/x.git":     "acme/x",
		"ssh://git@ssh.github.com:443/acme/x":    "acme/x",
		"github.com:acme/x.git":                  "acme/x",
		"git://github.com/acme/x.js.git":         "acme/x.js",
		"https://github.com.evil.io/acme/x":      "",
		"https://evil.io/github.com:acme/x":      "",
		"/srv/github.com:acme/x":                 "",
		"https://github.com/acme/x/y":            "",
		"file:///github.com/acme/x":              "",
	} {
		if got, ok := ParseGitHubRepo(in); got != want || ok != (want != "") {
			t.Errorf("%q: got %q, %v, want %q", in, got, ok, want)
		}
	}
}

func TestOpenURLReapsChild(t *testing.T) {
	bin := t.TempDir()
	pidFile := filepath.Join(bin, "pid")
	os.WriteFile(filepath.Join(bin, "xdg-open"), []byte("#!/bin/sh\necho $$ > '"+pidFile+"'\n"), 0o755)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	if err := OpenURL("https://example.com"); err != nil {
		t.Fatal(err)
	}
	for range 100 {
		time.Sleep(20 * time.Millisecond)
		pid, _ := os.ReadFile(pidFile)
		if p := strings.TrimSpace(string(pid)); p != "" {
			if _, err := os.Stat("/proc/" + p); os.IsNotExist(err) {
				return
			}
		}
	}
	t.Error("xdg-open stayed behind as a zombie")
}
