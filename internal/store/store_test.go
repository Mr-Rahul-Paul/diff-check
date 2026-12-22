package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStoreAtomicModeBadAndPrune(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(tmp, "state"))

	cfg := DefaultConfig()
	cfg.Folders = []string{"/a/b"}
	if err := SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("expected 0600 permissions, got %o", mode)
	}
	loaded, warn := LoadConfig()
	if warn != "" || len(loaded.Folders) != 1 || loaded.Folders[0] != "/a/b" {
		t.Fatalf("unexpected load result: %+v warn=%q", loaded, warn)
	}

	// Corrupt config should be renamed to *.bad.
	if err := os.WriteFile(ConfigPath(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, warn = LoadConfig()
	if warn == "" {
		t.Fatalf("expected warning for corrupt config")
	}
	if _, err := os.Stat(ConfigPath() + ".bad"); err != nil {
		t.Fatalf("expected .bad backup file: %v", err)
	}

	// Prune viewed hashes older than 90 days.
	st := DefaultState()
	st.Viewed[BranchKey("/repo", "main")] = map[string]ViewedEntry{
		"old.go": {Hash: "111", UpdatedAt: time.Now().Add(-91 * 24 * time.Hour).Unix()},
		"new.go": {Hash: "222", UpdatedAt: time.Now().Add(-10 * 24 * time.Hour).Unix()},
	}
	st.PruneViewed(time.Now())
	if _, ok := st.GetViewed("/repo", "main", "old.go"); ok {
		t.Fatalf("expected old viewed hash pruned")
	}
	if _, ok := st.GetViewed("/repo", "main", "new.go"); !ok {
		t.Fatalf("expected recent viewed hash kept")
	}
}
