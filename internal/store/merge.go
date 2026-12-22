package store

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
)

// Several windows may be open at once. Each keeps the whole file in memory, so writing that back
// as it is would undo what the other windows saved. Instead, a save applies only what this process
// changed since its last load or save (base) to what is on disk now.

// keep returns mine if this process changed the value, and the value on disk otherwise.
func keep[T any](base, mine, disk T) T {
	if reflect.DeepEqual(base, mine) {
		return disk
	}
	return mine
}

func mergeMap[V any](base, mine, disk map[string]V, merge func(base, mine, disk V) V) map[string]V {
	out := make(map[string]V, len(mine))
	for k, d := range disk {
		m, inMine := mine[k]
		b, inBase := base[k]
		switch {
		case inMine:
			out[k] = merge(b, m, d)
		case !inBase:
			out[k] = d // added by another window
		}
	}
	for k, m := range mine {
		if _, onDisk := disk[k]; onDisk {
			continue
		}
		if b, inBase := base[k]; !inBase || !reflect.DeepEqual(b, m) {
			out[k] = m // new here; an unchanged entry was removed by another window
		}
	}
	return out
}

func mergeConfig(base, mine, disk Config) Config {
	out := mine
	out.Theme = keep(base.Theme, mine.Theme, disk.Theme)
	out.FontSize = keep(base.FontSize, mine.FontSize, disk.FontSize)
	out.TabWidth = keep(base.TabWidth, mine.TabWidth, disk.TabWidth)
	out.PREnabled = keep(base.PREnabled, mine.PREnabled, disk.PREnabled)
	out.SidebarWidth = keep(base.SidebarWidth, mine.SidebarWidth, disk.SidebarWidth)
	if slices.Equal(base.Folders, disk.Folders) {
		return out // nobody else changed the list, so keep this window's order
	}
	out.Folders = nil
	for _, f := range disk.Folders {
		if slices.Contains(mine.Folders, f) || !slices.Contains(base.Folders, f) {
			out.Folders = append(out.Folders, f)
		}
	}
	for _, f := range mine.Folders {
		if !slices.Contains(base.Folders, f) && !slices.Contains(out.Folders, f) {
			out.Folders = append(out.Folders, f)
		}
	}
	return out
}

func mergeState(base, mine, disk State) State {
	out := mine
	out.WindowWidth = keep(base.WindowWidth, mine.WindowWidth, disk.WindowWidth)
	out.WindowHeight = keep(base.WindowHeight, mine.WindowHeight, disk.WindowHeight)
	if base.LastRepo == mine.LastRepo && base.LastBranch == mine.LastBranch {
		out.LastRepo, out.LastBranch = disk.LastRepo, disk.LastBranch
	}
	out.BaseOverrides = mergeMap(base.BaseOverrides, mine.BaseOverrides, disk.BaseOverrides, keep[string])
	out.Viewed = mergeMap(base.Viewed, mine.Viewed, disk.Viewed, func(b, m, d map[string]ViewedEntry) map[string]ViewedEntry {
		return mergeMap(b, m, d, keep[ViewedEntry])
	})
	return out
}

// readDisk returns the current file, or false when there is nothing usable to merge with.
func readDisk(path string, dst any) bool {
	data, err := os.ReadFile(path)
	return err == nil && json.Unmarshal(data, dst) == nil
}
