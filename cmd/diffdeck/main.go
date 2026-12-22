package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"diffdeck/internal/diff"
	"diffdeck/internal/gitx"
	"diffdeck/internal/repo"
	"diffdeck/internal/review"
	"diffdeck/internal/ui"
)

const version = "0.2.0"

// Files beyond these limits are listed by inspect but not read for flags.
const (
	maxInspectLines = 200_000
	maxInspectBytes = 16 << 20
)

func main() {
	if len(os.Args) >= 2 {
		switch os.Args[1] {
		case "--version", "-version", "version":
			fmt.Println("diffdeck " + version)
			return
		case "inspect":
			if err := runInspect(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "diffdeck inspect: %v\n", err)
				os.Exit(1)
			}
			return
		}
	}

	initialPath := ""
	if len(os.Args) >= 2 {
		abs, err := filepath.Abs(os.Args[1])
		if err == nil {
			initialPath = abs
		} else {
			initialPath = os.Args[1]
		}
	}
	ui.Run(initialPath, version)
}

type inspectJSON struct {
	Repo            string            `json:"repo"`
	Branch          string            `json:"branch"`
	Worktree        string            `json:"worktree,omitempty"`
	BaseRef         string            `json:"base_ref"`
	BaseName        string            `json:"base_name"`
	MergeBase       string            `json:"merge_base"`
	MergeBaseDate   string            `json:"merge_base_date,omitempty"`
	Scope           string            `json:"scope"`
	Operation       string            `json:"operation,omitempty"`
	EmptyRepo       bool              `json:"empty_repo,omitempty"`
	NoSharedHistory bool              `json:"no_shared_history,omitempty"`
	FullyMerged     bool              `json:"fully_merged,omitempty"`
	StackedOn       string            `json:"stacked_on,omitempty"`
	TotalAdded      int               `json:"total_added"`
	TotalRemoved    int               `json:"total_removed"`
	Disabled        bool              `json:"disabled,omitempty"`
	DisabledReason  string            `json:"disabled_reason,omitempty"`
	Files           []inspectFileJSON `json:"files"`
}

type inspectFileJSON struct {
	Path      string        `json:"path"`
	OldPath   string        `json:"old_path,omitempty"`
	Status    string        `json:"status"`
	Group     string        `json:"group"`
	Added     int           `json:"added"`
	Removed   int           `json:"removed"`
	Binary    bool          `json:"binary,omitempty"`
	Collapsed bool          `json:"collapsed,omitempty"`
	Flags     []review.Flag `json:"flags,omitempty"`
}

func runInspect(args []string) error {
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	branchFlag := fs.String("branch", "", "branch name to inspect")
	baseFlag := fs.String("base", "", "base ref override")
	scopeFlag := fs.String("scope", "all", "scope: all|committed|uncommitted")
	jsonFlag := fs.Bool("json", false, "output JSON")

	// Allow flags either before or after positional <path>.
	var reordered []string
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if len(a) > 1 && a[0] == '-' {
			reordered = append(reordered, a)
			if a == "--branch" || a == "-branch" || a == "--base" || a == "-base" || a == "--scope" || a == "-scope" {
				if i+1 < len(args) {
					i++
					reordered = append(reordered, args[i])
				}
			}
		} else {
			pos = append(pos, a)
		}
	}
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil // usage was printed
		}
		return err
	}
	if len(pos) > 1 {
		return fmt.Errorf("expected one path, got %q", pos)
	}
	targetPath := "."
	if len(pos) > 0 {
		targetPath = pos[0]
	}
	abs, err := filepath.Abs(targetPath)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	gv, err := gitx.CheckVersion(ctx)
	if err != nil {
		return fmt.Errorf("git not available: %w", err)
	}
	if !gv.Supported() {
		return fmt.Errorf("git %s is too old (minimum 2.36 required)", gv)
	}

	st, err := repo.InspectRepo(ctx, abs)
	if err != nil {
		return err
	}
	if len(st.Branches) == 0 {
		return fmt.Errorf("no branches found in %s", st.Root)
	}

	var br repo.BranchInfo
	if *branchFlag != "" {
		found := false
		for _, b := range st.Branches {
			if b.Name == *branchFlag || b.FullRef == *branchFlag {
				br = b
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("branch %q not found", *branchFlag)
		}
	} else {
		br = st.Branches[0]
		for _, b := range st.Branches {
			if b.IsMainWorktree {
				br = b
				break
			}
		}
	}

	scope := diff.Scope(*scopeFlag)
	if scope != diff.ScopeAll && scope != diff.ScopeCommitted && scope != diff.ScopeUncommitted {
		return fmt.Errorf("invalid scope %q (expected all, committed, or uncommitted)", *scopeFlag)
	}

	base, err := repo.SelectBase(ctx, st.Root, br, st.Branches, *baseFlag, "")
	if err != nil {
		return err
	}

	out := inspectJSON{
		Repo:            st.Root,
		Branch:          br.Name,
		Worktree:        br.WorktreePath,
		BaseRef:         base.Ref,
		BaseName:        base.DisplayName,
		MergeBase:       base.MergeBase,
		MergeBaseDate:   base.MergeBaseDate,
		Scope:           string(scope),
		Operation:       br.Operation,
		EmptyRepo:       base.EmptyRepo,
		NoSharedHistory: base.NoSharedHistory,
		FullyMerged:     base.FullyMerged,
		Files:           []inspectFileJSON{},
	}
	if base.StackedOn != nil {
		out.StackedOn = base.StackedOn.Name
	}

	if !base.NoSharedHistory {
		res, err := diff.Compute(ctx, diff.DiffRequest{
			RepoPath:     st.Root,
			WorktreePath: br.WorktreePath,
			BranchRef:    br.FullRef,
			BranchTip:    br.TipSHA,
			BaseRef:      base.Ref,
			MergeBase:    base.MergeBase,
			EmptyRepo:    base.EmptyRepo,
			Scope:        scope,
			TabWidth:     4,
		})
		if err != nil {
			return err
		}
		out.Disabled = res.UncommittedDisabled
		out.DisabledReason = res.DisabledReason
		out.TotalAdded = res.TotalAdded
		out.TotalRemoved = res.TotalRemoved
		if !res.UncommittedDisabled {
			// The viewer loads large files on request. Here nobody can ask, and an unread file would
			// look free of flags, so read them all, except huge ones.
			var files []*diff.FileEntry
			for _, f := range res.Files {
				if !f.LargeDeferred || (f.TotalChanged <= maxInspectLines && f.NewSize <= maxInspectBytes) {
					files = append(files, f)
				}
			}
			if err := diff.LoadPatches(ctx, res, files, 4, true); err != nil {
				fmt.Fprintf(os.Stderr, "diffdeck inspect: some patches could not be read, flags may be missing: %v\n", err)
			}
			reviews := review.Analyze(ctx, res, true)
			for _, fr := range reviews {
				out.Files = append(out.Files, inspectFileJSON{
					Path:      fr.File.Path,
					OldPath:   fr.File.OldPath,
					Status:    string(fr.File.Status),
					Group:     fr.Group.Label(),
					Added:     fr.File.Added,
					Removed:   fr.File.Removed,
					Binary:    fr.File.Binary,
					Collapsed: fr.CollapseDef,
					Flags:     fr.Flags,
				})
			}
		}
	}

	if *jsonFlag {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}

	fmt.Printf("Repo:       %s\n", out.Repo)
	fmt.Printf("Branch:     %s", out.Branch)
	if out.Worktree != "" {
		fmt.Printf(" (worktree: %s)", out.Worktree)
	}
	fmt.Println()
	fmt.Printf("Base:       %s (%s)\n", out.BaseName, out.BaseRef)
	if out.MergeBase != "" {
		fmt.Printf("Merge-base: %s %s\n", out.MergeBase, out.MergeBaseDate)
	}
	fmt.Printf("Scope:      %s\n", out.Scope)
	if out.Operation != "" {
		fmt.Printf("Operation:  %s\n", out.Operation)
	}
	if out.StackedOn != "" {
		fmt.Printf("Hint:       Built on %s\n", out.StackedOn)
	}
	if out.NoSharedHistory {
		fmt.Println("Status:     No shared history with base")
		return nil
	}
	if out.Disabled {
		fmt.Printf("Status:     Disabled (%s)\n", out.DisabledReason)
		return nil
	}
	if out.FullyMerged && len(out.Files) == 0 {
		fmt.Printf("Status:     Everything on this branch is already in %s\n", out.BaseName)
		return nil
	}
	fmt.Printf("Totals:     %d files, +%d -%d\n", len(out.Files), out.TotalAdded, out.TotalRemoved)
	for _, f := range out.Files {
		name := f.Path
		if f.OldPath != "" && f.OldPath != f.Path {
			name = f.OldPath + " -> " + f.Path
		}
		name = review.SanitizeDisplay(name) // file names may hold newlines or terminal escapes
		fmt.Printf("  [%-10s] %-42s +%d -%d", f.Status, name, f.Added, f.Removed)
		if f.Collapsed {
			fmt.Print("  (collapsed)")
		}
		for _, fl := range f.Flags {
			fmt.Printf("  !%s", fl.Label)
		}
		fmt.Println()
	}
	return nil
}
