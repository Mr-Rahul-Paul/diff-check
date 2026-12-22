package pr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"diffdeck/internal/gitx"
	"diffdeck/internal/repo"
)

const (
	cacheTTL   = 5 * time.Minute
	failureTTL = 30 * time.Second // offline, not logged in and the like can end at any moment
)

// Variables only so tests can shorten them.
var (
	ghTimeout = 5 * time.Second
	// ghPipeGrace bounds the wait for processes gh left behind that still hold its output open.
	ghPipeGrace = 500 * time.Millisecond
)

// PRInfo describes a GitHub pull request associated with a branch.
type PRInfo struct {
	Number         int
	Title          string
	State          string // OPEN, CLOSED, MERGED
	IsDraft        bool
	URL            string
	BaseRefName    string
	HeadRefOid     string
	HeadOwner      string
	ReviewDecision string
	ChecksSummary  string
	UpdatedAt      time.Time
	NotPushed      int
	HasNotPushed   bool
}

// Label formats the PR chip label.
func (p *PRInfo) Label() string {
	state := titleCaseState(p.State, p.IsDraft)
	if p.HasNotPushed && p.NotPushed > 0 {
		noun := "commits"
		if p.NotPushed == 1 {
			noun = "commit"
		}
		return fmt.Sprintf("PR #%d · %s · %d %s not pushed", p.Number, state, p.NotPushed, noun)
	}
	return fmt.Sprintf("PR #%d · %s", p.Number, state)
}

func titleCaseState(state string, draft bool) string {
	if draft && strings.EqualFold(state, "OPEN") {
		return "Draft"
	}
	switch strings.ToUpper(state) {
	case "OPEN":
		return "Open"
	case "MERGED":
		return "Merged"
	case "CLOSED":
		return "Closed"
	default:
		return state
	}
}

type ghPRRaw struct {
	Number              int    `json:"number"`
	Title               string `json:"title"`
	State               string `json:"state"`
	IsDraft             bool   `json:"isDraft"`
	URL                 string `json:"url"`
	BaseRefName         string `json:"baseRefName"`
	HeadRefOid          string `json:"headRefOid"`
	HeadRepositoryOwner struct {
		Login string `json:"login"`
	} `json:"headRepositoryOwner"`
	ReviewDecision    string `json:"reviewDecision"`
	StatusCheckRollup []struct {
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
		State      string `json:"state"`
	} `json:"statusCheckRollup"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type cacheEntry struct {
	info      *PRInfo
	reason    string
	pushed    string // remote-tracking tips of the branch when the entry was made
	expiresAt time.Time
}

// call is a lookup in progress that other callers for the same key wait for.
type call struct {
	done  chan struct{}
	stale bool // Invalidate was called meanwhile
}

// Client caches `gh pr list` results for 5 minutes with a 5 second timeout.
type Client struct {
	mu       sync.Mutex
	cache    map[string]cacheEntry
	inflight map[string]*call
}

// NewClient creates a PR lookup client.
func NewClient() *Client {
	return &Client{cache: make(map[string]cacheEntry), inflight: make(map[string]*call)}
}

// Lookup returns the PR matching branch in repoPath, or (nil, reason) if unavailable/none.
// The returned PRInfo belongs to the caller.
func (c *Client) Lookup(ctx context.Context, repoPath, branchName, branchRef string) (*PRInfo, string) {
	if repoPath == "" || branchName == "" || strings.HasPrefix(branchName, "detached @") {
		return nil, ""
	}
	if ctx == nil {
		ctx = context.Background()
	}
	key := repoPath + "\x00" + branchName
	// A push moves the remote-tracking ref, and then the cached head commit is out of date.
	pushed := pushedTips(ctx, repoPath, branchName)

	var ent cacheEntry
	for {
		c.mu.Lock()
		cached, ok := c.cache[key]
		if ok && cached.pushed == pushed && time.Now().Before(cached.expiresAt) {
			c.mu.Unlock()
			ent = cached
			break
		}
		if other := c.inflight[key]; other != nil {
			c.mu.Unlock()
			select {
			case <-other.done:
				continue
			case <-ctx.Done():
				return nil, ""
			}
		}
		own := &call{done: make(chan struct{})}
		c.inflight[key] = own
		c.mu.Unlock()

		info, reason, failed := c.fetch(ctx, repoPath, branchName)
		ttl := cacheTTL
		if failed {
			ttl = failureTTL
		}
		ent = cacheEntry{info: info, reason: reason, pushed: pushed, expiresAt: time.Now().Add(ttl)}

		c.mu.Lock()
		// An abandoned lookup says nothing about the PR.
		if ctx.Err() == nil && !own.stale {
			c.cache[key] = ent
		}
		if c.inflight[key] == own {
			delete(c.inflight, key)
		}
		c.mu.Unlock()
		close(own.done)
		break
	}

	if ent.info == nil {
		return nil, ent.reason
	}
	info := *ent.info
	// Counted on every call: local commits change it without any change on GitHub.
	countNotPushed(ctx, repoPath, branchRef, &info)
	return &info, ent.reason
}

// Invalidate drops the cached result, also that of a lookup still running.
func (c *Client) Invalidate(repoPath, branchName string) {
	key := repoPath + "\x00" + branchName
	c.mu.Lock()
	delete(c.cache, key)
	if running := c.inflight[key]; running != nil {
		running.stale = true
		delete(c.inflight, key)
	}
	c.mu.Unlock()
}

func pushedTips(ctx context.Context, repoPath, branchName string) string {
	out, err := gitx.Run(ctx, repoPath, "for-each-ref", "--format=%(refname) %(objectname)",
		"refs/remotes/origin/"+branchName, "refs/remotes/upstream/"+branchName)
	if err != nil {
		return ""
	}
	return string(out)
}

func countNotPushed(ctx context.Context, repoPath, branchRef string, info *PRInfo) {
	if !reObjectID.MatchString(info.HeadRefOid) || branchRef == "" {
		return
	}
	out, err := gitx.Run(ctx, repoPath, "rev-list", "--count", info.HeadRefOid+".."+branchRef)
	if err != nil {
		return // the PR head was not fetched
	}
	if n, err := strconv.Atoi(strings.TrimSpace(string(out))); err == nil {
		info.NotPushed = n
		info.HasNotPushed = true
	}
}

var reObjectID = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

// ghEnv is the environment without variables that make gh prompt, page, or colour its JSON.
func ghEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		switch k, _, _ := strings.Cut(kv, "="); k {
		case "GH_FORCE_TTY", "CLICOLOR_FORCE", "GH_PROMPT_DISABLED", "GH_NO_UPDATE_NOTIFIER", "NO_COLOR":
		default:
			env = append(env, kv)
		}
	}
	return append(env, "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1")
}

// failureReason turns a failed gh run into a short message.
func failureReason(exitCode int, stderr string, err error) string {
	txt := strings.TrimSpace(stderr)
	lower := strings.ToLower(txt)
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(lower, s) {
				return true
			}
		}
		return false
	}
	switch {
	case has("could not resolve to a repository"):
		return "Repository not found on GitHub, or no access"
	case exitCode == 4, has("gh auth login", "gh auth refresh", "http 401", "bad credentials", "not logged in"):
		return "gh not logged in"
	case has("error connecting to", "could not resolve host", "no such host", "dial tcp", "network is unreachable",
		"i/o timeout", "tls handshake timeout", "connection refused", "connection reset"):
		return "gh offline"
	}
	if txt == "" {
		txt = err.Error()
	}
	txt, _, _ = strings.Cut(txt, "\n")
	return "gh unavailable: " + txt
}

// fetch asks gh. failed is true when the answer is an error that may go away by itself.
func (c *Client) fetch(ctx context.Context, repoPath, branchName string) (info *PRInfo, reason string, failed bool) {
	if _, err := exec.LookPath("gh"); err != nil {
		return nil, "gh CLI not installed", true
	}
	upstreamURL := repo.RemoteURL(ctx, repoPath, "upstream")
	originURL := repo.RemoteURL(ctx, repoPath, "origin")

	targetURL := upstreamURL
	if targetURL == "" {
		targetURL = originURL
	}
	if targetURL == "" {
		return nil, "No GitHub remote configured", true
	}
	targetSlug, ok := ParseGitHubRepo(targetURL)
	if !ok {
		return nil, "Remote is not GitHub", true
	}
	originOwner := ""
	if oSlug, ok := ParseGitHubRepo(originURL); ok {
		originOwner, _, _ = strings.Cut(oSlug, "/")
	} else {
		originOwner, _, _ = strings.Cut(targetSlug, "/")
	}

	gctx, cancel := context.WithTimeout(ctx, ghTimeout)
	defer cancel()

	cmd := exec.CommandContext(gctx, "gh", "pr", "list",
		"--repo", "github.com/"+targetSlug, // explicit host: GH_HOST may name another one
		"--head", branchName,
		"--state", "all",
		"--limit", "20",
		"--json", "number,title,state,isDraft,url,baseRefName,headRefOid,headRepositoryOwner,reviewDecision,statusCheckRollup,updatedAt",
	)
	cmd.Dir = repoPath
	cmd.Env = ghEnv()
	cmd.WaitDelay = ghPipeGrace

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	// ErrWaitDelay means gh itself succeeded and only a leftover child kept the pipes open.
	if err := cmd.Run(); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		if errors.Is(gctx.Err(), context.DeadlineExceeded) {
			return nil, "gh timed out (offline?)", true
		}
		return nil, failureReason(cmd.ProcessState.ExitCode(), stderr.String(), err), true
	}

	var raws []ghPRRaw
	if err := json.Unmarshal(stdout.Bytes(), &raws); err != nil {
		return nil, "invalid gh response", true
	}

	var matches []ghPRRaw
	for _, r := range raws {
		if originOwner == "" || strings.EqualFold(r.HeadRepositoryOwner.Login, originOwner) {
			matches = append(matches, r)
		}
	}
	if len(matches) == 0 {
		return nil, "", false
	}

	// Prefer an open PR, then the most recently updated.
	best := matches[0]
	for _, m := range matches[1:] {
		bOpen := strings.EqualFold(best.State, "OPEN")
		mOpen := strings.EqualFold(m.State, "OPEN")
		if mOpen && !bOpen {
			best = m
			continue
		}
		if mOpen == bOpen && m.UpdatedAt.After(best.UpdatedAt) {
			best = m
		}
	}

	info = &PRInfo{
		Number:         best.Number,
		Title:          best.Title,
		State:          best.State,
		IsDraft:        best.IsDraft,
		URL:            best.URL,
		BaseRefName:    best.BaseRefName,
		HeadRefOid:     best.HeadRefOid,
		HeadOwner:      best.HeadRepositoryOwner.Login,
		ReviewDecision: best.ReviewDecision,
		ChecksSummary:  summarizeChecks(best),
		UpdatedAt:      best.UpdatedAt,
	}

	return info, "", false
}

func summarizeChecks(r ghPRRaw) string {
	if len(r.StatusCheckRollup) == 0 {
		return "No checks"
	}
	pass, fail, pending := 0, 0, 0
	for _, c := range r.StatusCheckRollup {
		concl := strings.ToUpper(c.Conclusion)
		st := strings.ToUpper(c.State)
		stat := strings.ToUpper(c.Status)
		switch {
		case concl == "SUCCESS" || concl == "NEUTRAL" || concl == "SKIPPED" || st == "SUCCESS":
			pass++
		case concl == "FAILURE" || concl == "TIMED_OUT" || concl == "CANCELLED" || concl == "ACTION_REQUIRED" || concl == "STARTUP_FAILURE" || st == "FAILURE" || st == "ERROR":
			fail++
		case stat == "IN_PROGRESS" || stat == "QUEUED" || st == "PENDING":
			pending++
		default:
			pending++
		}
	}
	var parts []string
	if pass > 0 {
		parts = append(parts, fmt.Sprintf("%d passed", pass))
	}
	if fail > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", fail))
	}
	if pending > 0 {
		parts = append(parts, fmt.Sprintf("%d pending", pending))
	}
	if len(parts) == 0 {
		return "No checks"
	}
	return strings.Join(parts, ", ")
}

// ParseGitHubRepo extracts "owner/name" from GitHub HTTPS or SSH remote URLs.
func ParseGitHubRepo(remoteURL string) (string, bool) {
	u := strings.TrimSpace(remoteURL)
	var host, path string
	if scheme, rest, ok := strings.Cut(u, "://"); ok {
		switch strings.ToLower(scheme) {
		case "https", "http", "ssh", "git", "git+ssh":
		default:
			return "", false
		}
		host, path, _ = strings.Cut(rest, "/")
	} else {
		// scp-like: [user@]host:path
		host, path, _ = strings.Cut(u, ":")
		if strings.Contains(host, "/") {
			return "", false
		}
		path = strings.TrimPrefix(path, "/")
	}
	if at := strings.LastIndexByte(host, '@'); at >= 0 {
		host = host[at+1:]
	}
	host, _, _ = strings.Cut(host, ":")
	switch strings.ToLower(host) {
	case "github.com", "www.github.com", "ssh.github.com":
	default:
		return "", false
	}
	path = strings.TrimSuffix(strings.TrimRight(path, "/"), ".git")
	if !reSlug.MatchString(path) {
		return "", false
	}
	return path, true
}

var reSlug = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]*/[A-Za-z0-9._-]+$`)

// OpenURL opens url in the user's browser via xdg-open. Only https:// URLs are allowed.
func OpenURL(url string) error {
	if !strings.HasPrefix(url, "https://") {
		return fmt.Errorf("refusing to open non-HTTPS URL: %q", url)
	}
	cmd := exec.Command("xdg-open", url)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }() // reap it, or every click leaves a zombie
	return nil
}
