package store

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func isolate(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(tmp, "state"))
	return tmp
}

// The UI clones on every change and saves each clone from its own goroutine.
func TestOlderSnapshotNeverOverwritesNewer(t *testing.T) {
	isolate(t)
	st := DefaultState()
	cfg := DefaultConfig()
	st.LastBranch, cfg.TabWidth = "old", 2
	oldState, oldCfg := st.Clone(), cfg.Clone()
	st.LastBranch, cfg.TabWidth = "new", 8
	newState, newCfg := st.Clone(), cfg.Clone()

	for _, err := range []error{SaveState(newState), SaveState(oldState), SaveConfig(newCfg), SaveConfig(oldCfg)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := LoadState(); got.LastBranch != "new" {
		t.Errorf("state: older snapshot won: %q", got.LastBranch)
	}
	if got, _ := LoadConfig(); got.TabWidth != 8 {
		t.Errorf("config: older snapshot won: %d", got.TabWidth)
	}

	// Saving the live value directly, as on shutdown, always counts as newest.
	pending := st.Clone()
	st.LastBranch = "at exit"
	if err := SaveState(st); err != nil {
		t.Fatal(err)
	}
	if err := SaveState(pending); err != nil {
		t.Fatal(err)
	}
	if got, _ := LoadState(); got.LastBranch != "at exit" {
		t.Errorf("late goroutine overwrote the state saved at exit: %q", got.LastBranch)
	}
}

func TestConcurrentSaves(t *testing.T) {
	isolate(t)
	st := DefaultState()
	var wg sync.WaitGroup
	const n = 100
	for i := 1; i <= n; i++ {
		st.SetViewed("/r", "b", fmt.Sprint(i), "h")
		snap := st.Clone()
		wg.Go(func() {
			if err := SaveState(snap); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	got, warn := LoadState()
	if files := got.Viewed[BranchKey("/r", "b")]; warn != "" || len(files) != n {
		t.Errorf("warn %q, %d viewed files, want %d", warn, len(files), n)
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(StatePath()), ".diffdeck-*"))
	if len(left) != 0 {
		t.Errorf("temp files left: %v", left)
	}
}

func TestSaveKeepsSymlink(t *testing.T) {
	tmp := isolate(t)
	real := filepath.Join(tmp, "dotfiles.json")
	if err := os.WriteFile(real, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Dir(ConfigPath()), 0o700)
	if err := os.Symlink(real, ConfigPath()); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.TabWidth = 7
	if err := SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(ConfigPath()); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("symlink was replaced (%v)", err)
	}
	if got, _ := LoadConfig(); got.TabWidth != 7 {
		t.Errorf("tab width %d", got.TabWidth)
	}
}

func TestNeverStoresInCurrentDirectory(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "relative")
	t.Setenv("XDG_STATE_HOME", "")
	if SaveConfig(DefaultConfig()) == nil || SaveState(DefaultState()) == nil {
		t.Error("expected errors without a home directory")
	}
	if ents, _ := os.ReadDir(cwd); len(ents) != 0 {
		t.Errorf("wrote %v into the current directory", ents)
	}
}

func TestViewedInvalidUTF8Names(t *testing.T) {
	isolate(t)
	st := DefaultState()
	st.SetViewed("/r", "b", "caf\xe9", "1")
	st.SetViewed("/r", "b", "caf\xe8", "2")
	if err := SaveState(st); err != nil {
		t.Fatal(err)
	}
	got, _ := LoadState()
	e1, _ := got.GetViewed("/r", "b", "caf\xe9")
	e2, _ := got.GetViewed("/r", "b", "caf\xe8")
	if e1.Hash != "1" || e2.Hash != "2" {
		t.Errorf("got %q and %q after reload", e1.Hash, e2.Hash)
	}
	got.SetViewed("/r", "b", "caf\xe9", "")
	if _, ok := got.GetViewed("/r", "b", "caf\xe9"); ok {
		t.Error("entry not removed")
	}
}
