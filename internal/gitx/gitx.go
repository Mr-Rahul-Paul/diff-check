package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const (
	MinGitMajor    = 2
	MinGitMinor    = 36
	defaultTimeout = 30 * time.Second
	// pipeGrace bounds how long Run waits for git's descendants to close its output pipes once git is gone.
	pipeGrace = 2 * time.Second
	maxStderr = 64 << 10
)

// ErrDisallowed indicates a caller attempted to run a git subcommand or flag outside the read-only allowlist.
var ErrDisallowed = errors.New("git command not allowed")

// GitError wraps a failed git invocation with its exact arguments and stderr for display.
type GitError struct {
	Dir      string
	Args     []string
	Stderr   string
	ExitCode int
	Err      error
}

func (e *GitError) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	switch {
	case errors.Is(e.Err, context.DeadlineExceeded):
		msg = "timed out"
	case errors.Is(e.Err, context.Canceled):
		msg = "cancelled"
	}
	if msg == "" && e.Err != nil {
		msg = e.Err.Error()
	}
	if msg == "" {
		msg = fmt.Sprintf("exit code %d", e.ExitCode)
	}
	return fmt.Sprintf("git %s: %s", strings.Join(e.Args, " "), msg)
}

func (e *GitError) Unwrap() error { return e.Err }

// CommandLine returns a readable representation of the command for error details.
func (e *GitError) CommandLine() string {
	return "git " + strings.Join(e.Args, " ")
}

// IsDubiousOwnership reports whether err is git's safe.directory ownership refusal.
func IsDubiousOwnership(err error) bool {
	var ge *GitError
	if errors.As(err, &ge) {
		return strings.Contains(ge.Stderr, "dubious ownership")
	}
	return err != nil && strings.Contains(err.Error(), "dubious ownership")
}

// ExitCodeOf returns the exit code from a GitError, or -1 if err is not a GitError.
func ExitCodeOf(err error) int {
	var ge *GitError
	if errors.As(err, &ge) {
		return ge.ExitCode
	}
	return -1
}

// Version holds a parsed git version.
type Version struct {
	Major int
	Minor int
	Patch int
	Raw   string
}

func (v Version) Supported() bool {
	if v.Major > MinGitMajor {
		return true
	}
	return v.Major == MinGitMajor && v.Minor >= MinGitMinor
}

func (v Version) String() string {
	if v.Raw != "" {
		return v.Raw
	}
	return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
}

// CheckVersion invokes `git version` and verifies git >= 2.36.
func CheckVersion(ctx context.Context) (Version, error) {
	out, err := Run(ctx, "", "version")
	if err != nil {
		return Version{}, err
	}
	return ParseVersion(string(out))
}

// ParseVersion parses output of `git version`.
func ParseVersion(raw string) (Version, error) {
	s := strings.TrimSpace(raw)
	fields := strings.Fields(s)
	if len(fields) < 3 {
		return Version{Raw: s}, fmt.Errorf("unexpected git version output: %q", s)
	}
	parts := strings.Split(fields[2], ".")
	if len(parts) < 2 {
		return Version{Raw: s}, fmt.Errorf("unexpected git version number: %q", fields[2])
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return Version{Raw: s}, fmt.Errorf("parse git major version %q: %w", parts[0], err)
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil {
		return Version{Raw: s}, fmt.Errorf("parse git minor version %q: %w", parts[1], err)
	}
	patch := 0
	if len(parts) >= 3 {
		p := parts[2]
		for i, ch := range p {
			if ch < '0' || ch > '9' {
				p = p[:i]
				break
			}
		}
		if p != "" {
			patch, _ = strconv.Atoi(p)
		}
	}
	return Version{Major: major, Minor: minor, Patch: patch, Raw: fields[2]}, nil
}

// ValidateArgs enforces the read-only git subcommand allowlist from spec section 9.
func ValidateArgs(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("%w: empty arguments", ErrDisallowed)
	}
	i := 0
	for i < len(args) && args[i] == "-c" {
		if i+1 >= len(args) {
			return fmt.Errorf("%w: incomplete -c flag", ErrDisallowed)
		}
		pair := args[i+1]
		if pair != "core.fsmonitor=false" && pair != "core.quotepath=false" {
			return fmt.Errorf("%w: config override %q", ErrDisallowed, pair)
		}
		i += 2
	}
	if i >= len(args) {
		return fmt.Errorf("%w: missing subcommand", ErrDisallowed)
	}
	sub := args[i]
	rest := args[i+1:]

	if err := rejectUnsafeFlags(rest); err != nil {
		return err
	}

	switch sub {
	case "version", "rev-parse", "for-each-ref", "merge-base", "rev-list",
		"diff", "status", "ls-files", "cat-file", "check-attr":
		return nil
	case "symbolic-ref":
		// Read form only: known query flags and a single ref. "--" does not hide a second positional.
		pos := 0
		for _, a := range rest {
			switch a {
			case "-q", "--quiet", "--short", "--recurse", "--no-recurse", "--":
				continue
			}
			if strings.HasPrefix(a, "-") {
				return fmt.Errorf("%w: symbolic-ref flag %q", ErrDisallowed, a)
			}
			pos++
		}
		if pos > 1 {
			return fmt.Errorf("%w: symbolic-ref write form not allowed", ErrDisallowed)
		}
		return nil
	case "worktree":
		if len(rest) == 0 || rest[0] != "list" {
			return fmt.Errorf("%w: only 'worktree list' is allowed", ErrDisallowed)
		}
		return nil
	case "remote":
		if len(rest) == 0 || rest[0] != "get-url" {
			return fmt.Errorf("%w: only 'remote get-url' is allowed", ErrDisallowed)
		}
		return nil
	case "hash-object":
		for i := 0; i < len(rest); i++ {
			a := rest[i]
			if a == "--" {
				break
			}
			if a == "-t" || (len(a) > 2 && strings.HasPrefix("--path", a)) { // git accepts abbreviations
				i++ // the next argument is this flag's value, even when it is "--"
				continue
			}
			if a == "-w" || a == "--write" || (strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsRune(a[1:], 'w')) {
				return fmt.Errorf("%w: hash-object -w is forbidden", ErrDisallowed)
			}
		}
		return nil
	default:
		return fmt.Errorf("%w: subcommand %q", ErrDisallowed, sub)
	}
}

// unsafeFlags write files or run programs named in the user's config, whatever the subcommand.
var unsafeFlags = []string{"--output", "--ext-diff", "--textconv", "--filters"}

// takesValue lists flags whose separate value could be a literal "--", which then does not end the options.
var takesValue = map[string]bool{
	"-S": true, "-G": true, "-O": true, "-I": true,
	"--anchored": true, "--diff-filter": true, "--skip-to": true, "--rotate-to": true,
	"--src-prefix": true, "--dst-prefix": true, "--line-prefix": true, "--find-object": true,
	"--ignore-matching-lines": true, "--word-diff-regex": true, "--ws-error-highlight": true,
	"--output-indicator-new": true, "--output-indicator-old": true, "--output-indicator-context": true,
}

func rejectUnsafeFlags(rest []string) error {
	for i, a := range rest {
		if a == "--" && (i == 0 || !takesValue[rest[i-1]]) {
			return nil // only paths follow
		}
		name, _, _ := strings.Cut(a, "=")
		if len(name) < 5 || name == "--text" || name == "--filter" {
			continue
		}
		for _, bad := range unsafeFlags {
			// git accepts unambiguous abbreviations of long options.
			if strings.HasPrefix(bad, name) {
				return fmt.Errorf("%w: flag %q", ErrDisallowed, a)
			}
		}
	}
	return nil
}

// droppedEnv holds inherited variables that redirect git to another repository, change how pathspecs
// are read, or replace the diff program. They are set when the app starts from a git hook or alias.
var droppedEnv = map[string]bool{
	"GIT_DIR": true, "GIT_WORK_TREE": true, "GIT_INDEX_FILE": true, "GIT_COMMON_DIR": true,
	"GIT_PREFIX": true, "GIT_NAMESPACE": true, "GIT_OBJECT_DIRECTORY": true,
	"GIT_ALTERNATE_OBJECT_DIRECTORIES": true, "GIT_SHALLOW_FILE": true, "GIT_GRAFT_FILE": true,
	"GIT_IMPLICIT_WORK_TREE": true, "GIT_INTERNAL_SUPER_PREFIX": true,
	"GIT_GLOB_PATHSPECS": true, "GIT_NOGLOB_PATHSPECS": true, "GIT_ICASE_PATHSPECS": true,
	"GIT_EXTERNAL_DIFF": true, "GIT_DIFF_OPTS": true,
}

func buildEnv() []string {
	overrides := map[string]string{
		"GIT_OPTIONAL_LOCKS":    "0",
		"GIT_LITERAL_PATHSPECS": "1",
		"GIT_TERMINAL_PROMPT":   "0",
		"LC_ALL":                "C",
		// In a partial clone git would otherwise download missing objects into the repo.
		"GIT_NO_LAZY_FETCH": "1",
	}
	// Config passed by environment applies to every command: a configured fsmonitor hook or daemon
	// must never be started, also by commands such as ls-files that callers run without -c.
	n, err := strconv.Atoi(os.Getenv("GIT_CONFIG_COUNT"))
	if err != nil || n < 0 {
		n = 0
	}
	// `git diff` ignores GIT_OPTIONAL_LOCKS: it would lock and rewrite the index when a file was touched.
	for _, key := range []string{"core.fsmonitor", "diff.autoRefreshIndex"} {
		overrides[fmt.Sprintf("GIT_CONFIG_KEY_%d", n)] = key
		overrides[fmt.Sprintf("GIT_CONFIG_VALUE_%d", n)] = "false"
		n++
	}
	overrides["GIT_CONFIG_COUNT"] = strconv.Itoa(n)

	base := os.Environ()
	env := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if _, drop := overrides[k]; drop || droppedEnv[k] {
			continue
		}
		env = append(env, kv)
	}
	for k, v := range overrides {
		env = append(env, k+"="+v)
	}
	return env
}

// Run executes an allowlisted read-only git command in dir and returns raw stdout.
func Run(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return RunStdin(ctx, dir, nil, args...)
}

// RunStdin executes an allowlisted read-only git command with optional stdin data.
func RunStdin(ctx context.Context, dir string, stdin []byte, args ...string) ([]byte, error) {
	if err := ValidateArgs(args); err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultTimeout)
		defer cancel()
	}

	cmd := exec.CommandContext(ctx, "git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = buildEnv()
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}

	killTreeOnCancel(cmd)
	cmd.WaitDelay = pipeGrace

	var stdout bytes.Buffer
	var stderr tailBuffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) && ctx.Err() == nil {
		err = nil // git itself succeeded; a descendant merely kept the pipes open
	}
	if err != nil {
		exitCode := -1
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else if dir != "" {
			// Start failures do not say whether git or the folder is missing.
			if _, statErr := os.Stat(dir); statErr != nil {
				err = statErr
			}
		}
		if ctxErr := ctx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
			err = fmt.Errorf("%w: %w", ctxErr, err)
		}
		return stdout.Bytes(), &GitError{
			Dir:      dir,
			Args:     append([]string(nil), args...),
			Stderr:   stderr.String(),
			ExitCode: exitCode,
			Err:      err,
		}
	}
	return stdout.Bytes(), nil
}

// tailBuffer keeps the last maxStderr bytes written; git prints the fatal reason last.
type tailBuffer struct{ buf []byte }

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > 2*maxStderr {
		t.buf = append(t.buf[:0], t.buf[len(t.buf)-maxStderr:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	return string(t.buf[max(0, len(t.buf)-maxStderr):])
}
