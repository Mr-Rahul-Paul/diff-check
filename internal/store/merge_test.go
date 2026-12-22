package store

import (
	"slices"
	"testing"
	"time"
)

// Two windows share the files. The second one is simulated by swapping what this process
// believes it last read.
func TestTwoWindowsKeepEachOthersChanges(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	first := DefaultConfig()
	first.Folders = []string{"/a", "/b"}
	must(SaveConfig(first))
	fs := DefaultState()
	fs.SetViewed("/a", "main", "x.go", "h1")
	fs.SetViewed("/a", "main", "y.go", "h2")
	must(SaveState(fs))
	firstConfig, firstState := configBase, stateBase

	second, _ := LoadConfig()
	ss, _ := LoadState()
	second.Folders = []string{"/b", "/c"} // removes /a, adds /c
	second.Theme = "light"
	must(SaveConfig(second))
	ss.SetViewed("/c", "dev", "z.go", "h3")
	ss.SetViewed("/a", "main", "y.go", "")
	ss.SetBaseOverride("/c", "dev", "main")
	must(SaveState(ss))

	configBase, stateBase = firstConfig, firstState
	first.FontSize = 15
	first.Folders = append(first.Folders, "/d")
	must(SaveConfig(first))
	fs.SetViewed("/a", "main", "w.go", "h4")
	must(SaveState(fs))

	c, _ := LoadConfig()
	if !slices.Equal(c.Folders, []string{"/b", "/c", "/d"}) || c.Theme != "light" || c.FontSize != 15 {
		t.Fatalf("config: %+v", c)
	}
	s, _ := LoadState()
	for _, w := range []struct {
		repo, branch, file string
		want               bool
	}{{"/a", "main", "x.go", true}, {"/a", "main", "y.go", false}, {"/a", "main", "w.go", true}, {"/c", "dev", "z.go", true}} {
		if _, ok := s.GetViewed(w.repo, w.branch, w.file); ok != w.want {
			t.Errorf("%s: viewed %v, want %v", w.file, ok, w.want)
		}
	}
	if s.GetBaseOverride("/c", "dev") != "main" {
		t.Error("the base chosen in the other window is gone")
	}
}

func TestOldMarksAreRemovedFromDisk(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s := DefaultState()
	s.SetViewed("/a", "main", "old.go", "h")
	e := s.Viewed[BranchKey("/a", "main")]["old.go"]
	e.UpdatedAt = time.Now().Add(-2 * viewedMaxAge).Unix()
	s.Viewed[BranchKey("/a", "main")]["old.go"] = e
	if err := SaveState(s); err != nil {
		t.Fatal(err)
	}
	s, _ = LoadState()
	if err := SaveState(s); err != nil {
		t.Fatal(err)
	}
	var disk State
	if !readDisk(StatePath(), &disk) || len(disk.Viewed) != 0 {
		t.Fatalf("still on disk: %+v", disk.Viewed)
	}
}
