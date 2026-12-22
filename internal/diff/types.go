package diff

// Scope chooses which changes are included in a branch diff.
type Scope string

const (
	ScopeAll         Scope = "all"
	ScopeCommitted   Scope = "committed"
	ScopeUncommitted Scope = "uncommitted"
)

// FileStatus classifies a changed file.
type FileStatus string

const (
	StatusModified  FileStatus = "modified"
	StatusAdded     FileStatus = "new"
	StatusDeleted   FileStatus = "deleted"
	StatusRenamed   FileStatus = "renamed"
	StatusModeOnly  FileStatus = "mode changed"
	StatusUntracked FileStatus = "untracked"
	StatusSymlink   FileStatus = "symlink"
	StatusSubmodule FileStatus = "submodule"
)

// LineKind classifies a single diff line.
type LineKind uint8

const (
	LineContext LineKind = iota
	LineAdd
	LineDel
)

// ColSpan identifies a highlighted column range within a tab-expanded line.
type ColSpan struct {
	Start int
	End   int
}

// Line represents a single code line inside a hunk.
type Line struct {
	Kind      LineKind
	OldNum    int // 0 if absent
	NewNum    int // 0 if absent
	Text      string
	NoNewline bool // "\ No newline at end of file"
	CRLF      bool // the line ended in "\r\n"; Text never includes the "\r"
	WordDiff  []ColSpan
}

// Hunk represents a unified diff hunk.
type Hunk struct {
	OldStart int
	OldCount int
	NewStart int
	NewCount int
	Header   string // raw "@@ ... @@ ..." line
	Lines    []Line
}

// FileEntry holds metadata and lazily loaded patch content for one changed file.
type FileEntry struct {
	Path           string
	OldPath        string // set for renames/copies
	Status         FileStatus
	OldMode        string
	NewMode        string
	OldSHA         string
	NewSHA         string
	Added          int
	Removed        int
	Binary         bool
	OldSize        int64
	NewSize        int64
	Untracked      bool
	Conflicted     bool
	WhitespaceOnly bool
	Symlink        bool
	Submodule      bool
	UnstagedRename bool
	Similarity     int
	Hunks          []Hunk
	RawPatch       string
	PatchLoaded    bool
	LargeDeferred  bool
	TotalChanged   int
	BinaryOldKnown bool
	BinaryNewKnown bool

	onDisk   bool // deleted from git's index, but the path still exists on disk
	fromBlob bool // compare OldSHA with the file on disk, for a path that is not in git's index
}

// DisplayPath returns "old -> new" for renames, otherwise Path.
func (f *FileEntry) DisplayPath() string {
	if f.OldPath != "" && f.OldPath != f.Path {
		return f.OldPath + " -> " + f.Path
	}
	return f.Path
}

// DiffRequest describes what diff to compute.
type DiffRequest struct {
	RepoPath     string
	WorktreePath string // empty when branch is not checked out
	BranchRef    string // refs/heads/... or commit SHA
	BranchTip    string
	BaseRef      string
	MergeBase    string
	EmptyRepo    bool
	Scope        Scope
	TabWidth     int
}

// DiffResult holds the indexed files and totals for a branch diff.
type DiffResult struct {
	Scope               Scope
	MergeBase           string
	Target              string // "" for working tree, otherwise branch tip ref
	RunDir              string
	Files               []*FileEntry
	TotalAdded          int
	TotalRemoved        int
	UncommittedDisabled bool
	DisabledReason      string
}
