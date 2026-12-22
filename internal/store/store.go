package store

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const viewedMaxAge = 90 * 24 * time.Hour

// Config stores user preferences in ~/.config/diffdeck/config.json.
type Config struct {
	Folders      []string `json:"folders"`
	Theme        string   `json:"theme"`      // "dark" or "light"
	FontSize     int      `json:"font_size"`  // default 13
	TabWidth     int      `json:"tab_width"`  // default 4
	PREnabled    bool     `json:"pr_enabled"` // default true
	SidebarWidth float32  `json:"sidebar_width"`

	seq uint64 // set by Clone; see jsonFile
}

// ViewedEntry records a viewed diff content hash and timestamp.
type ViewedEntry struct {
	Hash      string `json:"hash"`
	UpdatedAt int64  `json:"updated_at"`
}

// State stores ephemeral UI state in ~/.local/state/diffdeck/state.json.
type State struct {
	WindowWidth   float32                           `json:"window_width,omitempty"`
	WindowHeight  float32                           `json:"window_height,omitempty"`
	LastRepo      string                            `json:"last_repo,omitempty"`
	LastBranch    string                            `json:"last_branch,omitempty"`
	BaseOverrides map[string]string                 `json:"base_overrides,omitempty"` // "<repo>\x00<branch>" -> ref
	Viewed        map[string]map[string]ViewedEntry `json:"viewed,omitempty"`         // "<repo>\x00<branch>" -> path -> entry

	seq uint64 // set by Clone; see jsonFile
}

// jsonFile orders writes to one file. Callers snapshot with Clone and save from a goroutine per change, and
// goroutines may run in any order, so a snapshot older than the one already written must not replace it.
type jsonFile struct {
	mu      sync.Mutex
	written uint64
}

var (
	configFile, stateFile jsonFile
	lastSeq               atomic.Uint64
)

// save writes a snapshot unless a newer one was written before. seq 0 means "current as of this call".
func (f *jsonFile) save(path string, seq uint64, write func() error) error {
	if seq == 0 {
		seq = lastSeq.Add(1)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if seq < f.written {
		return nil
	}
	unlock := lockFile(path)
	defer unlock()
	if err := write(); err != nil {
		return err
	}
	f.written = seq
	return nil
}

// configBase and stateBase are what this process last loaded or saved, and from where. They are
// guarded by the mutex of the file they belong to.
var (
	configBase struct {
		path string
		v    Config
	}
	stateBase struct {
		path string
		v    State
	}
)

// DefaultConfig returns fresh default configuration values.
func DefaultConfig() Config {
	return Config{
		Theme:        "dark",
		FontSize:     13,
		TabWidth:     4,
		PREnabled:    true,
		SidebarWidth: 260,
	}
}

// DefaultState returns fresh default state values.
func DefaultState() State {
	return State{
		BaseOverrides: make(map[string]string),
		Viewed:        make(map[string]map[string]ViewedEntry),
	}
}

// ConfigPath returns the XDG config file path.
func ConfigPath() string {
	base := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(base) { // the XDG spec says to ignore relative paths
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "diffdeck", "config.json")
}

// StatePath returns the XDG state file path.
func StatePath() string {
	base := os.Getenv("XDG_STATE_HOME")
	if !filepath.IsAbs(base) {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, "diffdeck", "state.json")
}

// LoadConfig reads config.json; corrupt files are renamed to *.bad and a warning is returned.
func LoadConfig() (Config, string) {
	cfg := DefaultConfig()
	warn := loadJSON(ConfigPath(), &cfg)
	if cfg.Theme != "light" && cfg.Theme != "dark" {
		cfg.Theme = "dark"
	}
	if cfg.FontSize < 9 || cfg.FontSize > 28 {
		cfg.FontSize = 13
	}
	if cfg.TabWidth < 1 || cfg.TabWidth > 16 {
		cfg.TabWidth = 4
	}
	if cfg.SidebarWidth < 160 || cfg.SidebarWidth > 600 {
		cfg.SidebarWidth = 260
	}
	configFile.mu.Lock()
	configBase.path, configBase.v = ConfigPath(), cfg.Clone()
	configFile.mu.Unlock()
	return cfg, warn
}

// Clone returns a deep copy safe to write from a background goroutine.
// Saving clones out of order is safe: an older clone never overwrites a newer one.
func (c Config) Clone() Config {
	cp := c
	cp.seq = lastSeq.Add(1)
	if c.Folders != nil {
		cp.Folders = append([]string(nil), c.Folders...)
	}
	return cp
}

// Clone returns a deep copy safe to write from a background goroutine.
// Saving clones out of order is safe: an older clone never overwrites a newer one.
func (s State) Clone() State {
	cp := s
	cp.seq = lastSeq.Add(1)
	if s.BaseOverrides != nil {
		cp.BaseOverrides = make(map[string]string, len(s.BaseOverrides))
		for k, v := range s.BaseOverrides {
			cp.BaseOverrides[k] = v
		}
	}
	if s.Viewed != nil {
		cp.Viewed = make(map[string]map[string]ViewedEntry, len(s.Viewed))
		for k, m := range s.Viewed {
			cm := make(map[string]ViewedEntry, len(m))
			for p, v := range m {
				cm[p] = v
			}
			cp.Viewed[k] = cm
		}
	}
	return cp
}

// SaveConfig writes config.json atomically with mode 0600.
func SaveConfig(cfg Config) error {
	path := ConfigPath()
	return configFile.save(path, cfg.seq, func() error {
		out := cfg
		if disk := (Config{}); configBase.path == path && readDisk(path, &disk) {
			out = mergeConfig(configBase.v, cfg, disk)
		}
		if err := saveJSONAtomic(path, out); err != nil {
			return err
		}
		configBase.path, configBase.v = path, cfg.Clone()
		return nil
	})
}

// LoadState reads state.json, prunes viewed hashes older than 90 days, and handles corrupt files.
func LoadState() (State, string) {
	st := DefaultState()
	warn := loadJSON(StatePath(), &st)
	if st.BaseOverrides == nil {
		st.BaseOverrides = make(map[string]string)
	}
	if st.Viewed == nil {
		st.Viewed = make(map[string]map[string]ViewedEntry)
	}
	stateFile.mu.Lock()
	stateBase.path, stateBase.v = StatePath(), st.Clone() // before pruning, so that a save removes old entries
	stateFile.mu.Unlock()
	st.PruneViewed(time.Now())
	return st, warn
}

// SaveState writes state.json atomically with mode 0600.
func SaveState(st State) error {
	path := StatePath()
	return stateFile.save(path, st.seq, func() error {
		out := st
		if disk := (State{}); stateBase.path == path && readDisk(path, &disk) {
			out = mergeState(stateBase.v, st, disk)
		}
		if err := saveJSONAtomic(path, out); err != nil {
			return err
		}
		stateBase.path, stateBase.v = path, st.Clone()
		return nil
	})
}

// PruneViewed removes viewed hashes older than 90 days.
func (s *State) PruneViewed(now time.Time) {
	cutoff := now.Add(-viewedMaxAge).Unix()
	for k, files := range s.Viewed {
		for p, ent := range files {
			if ent.UpdatedAt < cutoff {
				delete(files, p)
			}
		}
		if len(files) == 0 {
			delete(s.Viewed, k)
		}
	}
}

func BranchKey(repoPath, branch string) string {
	return jsonKey(repoPath + "\x00" + branch)
}

// jsonKey keeps file names that are not valid UTF-8 distinct: encoding/json would replace their bytes
// with U+FFFD, so the key read back would not match any more.
func jsonKey(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	return "\x00hex:" + hex.EncodeToString([]byte(s))
}

func (s *State) GetBaseOverride(repoPath, branch string) string {
	return s.BaseOverrides[BranchKey(repoPath, branch)]
}

func (s *State) SetBaseOverride(repoPath, branch, ref string) {
	if s.BaseOverrides == nil {
		s.BaseOverrides = make(map[string]string)
	}
	k := BranchKey(repoPath, branch)
	if ref == "" {
		delete(s.BaseOverrides, k)
	} else {
		s.BaseOverrides[k] = ref
	}
}

func (s *State) GetViewed(repoPath, branch, filePath string) (ViewedEntry, bool) {
	files := s.Viewed[BranchKey(repoPath, branch)]
	if files == nil {
		return ViewedEntry{}, false
	}
	ent, ok := files[jsonKey(filePath)]
	return ent, ok
}

func (s *State) SetViewed(repoPath, branch, filePath, hash string) {
	k := BranchKey(repoPath, branch)
	if hash == "" {
		if files := s.Viewed[k]; files != nil {
			delete(files, jsonKey(filePath))
			if len(files) == 0 {
				delete(s.Viewed, k)
			}
		}
		return
	}
	if s.Viewed == nil {
		s.Viewed = make(map[string]map[string]ViewedEntry)
	}
	if s.Viewed[k] == nil {
		s.Viewed[k] = make(map[string]ViewedEntry)
	}
	s.Viewed[k][jsonKey(filePath)] = ViewedEntry{Hash: hash, UpdatedAt: time.Now().Unix()}
}

func loadJSON(path string, dst any) string {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ""
		}
		return fmt.Sprintf("Could not read %s: %v", path, err)
	}
	if err := json.Unmarshal(data, dst); err != nil {
		badPath := path + ".bad"
		if _, statErr := os.Stat(badPath); statErr == nil {
			badPath = fmt.Sprintf("%s.%d.bad", path, time.Now().Unix())
		}
		if renameErr := os.Rename(path, badPath); renameErr != nil {
			return fmt.Sprintf("Could not read %s (%v) or move it aside: %v", path, err, renameErr)
		}
		return fmt.Sprintf("Corrupt config moved to %s; starting with defaults.", filepath.Base(badPath))
	}
	return ""
}

func saveJSONAtomic(path string, src any) error {
	if !filepath.IsAbs(path) {
		// Without a home directory the path would land in the current directory, possibly a repository.
		return fmt.Errorf("no home directory to store %s in", path)
	}
	// Write through a symlink (dotfile managers use them) instead of replacing it.
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(src, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".diffdeck-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	ok = true
	return nil
}
