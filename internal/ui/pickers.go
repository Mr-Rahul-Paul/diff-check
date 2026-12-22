package ui

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"diffdeck/internal/gitx"
	"diffdeck/internal/repo"

	"fyne.io/fyne/v2"
)

func relativeAge(t time.Time) string {
	if t.IsZero() {
		return "no commits"
	}
	d := time.Since(t)
	unit := func(n int, s string) string {
		if n == 1 {
			return "1 " + s + " ago"
		}
		return thousands(n) + " " + s + "s ago"
	}
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return unit(int(d.Minutes()), "minute")
	case d < 24*time.Hour:
		return unit(int(d.Hours()), "hour")
	case d < 30*24*time.Hour:
		return unit(int(d.Hours()/24), "day")
	case t.Year() == time.Now().Year():
		return t.Format("2 Jan")
	}
	return t.Format("2 Jan 2006")
}

func shortDate(iso string) string {
	if t, err := time.Parse(time.RFC3339, iso); err == nil {
		return "(" + t.Format("2 Jan 2006") + ")"
	}
	return ""
}

// below places a dropdown under a control that lives inside a pane.
func (a *App) below(host fyne.CanvasObject, at func() box, w, h float32) func(ww, wh float32) box {
	return func(ww, wh float32) box {
		o := a.fy.Driver().AbsolutePositionForObject(host)
		b := at()
		cw := min(max(w, b.w), ww-16)
		y := o.Y + b.y + b.h + 6
		return box{o.X + b.x, y, cw, max(min(h, wh-y-16), 160)}
	}
}

func (a *App) openBranches() {
	s := a.snap
	if s == nil || a.popup != nil {
		return
	}
	p := &a.pal
	var items []pickItem
	for _, b := range s.rs.Branches {
		it := pickItem{
			icon: "branch", title: b.Name, sub: cleanPath(b.Subject), right: relativeAge(b.CommitTime),
			on:     b.FullRef == s.branch.FullRef && b.WorktreePath == s.branch.WorktreePath,
			search: strings.ToLower(b.Name), run: func() { a.selectBranch(b) },
		}
		if b.HasConflicts {
			it.badges = append(it.badges, badge{"conflicts", p.Danger})
		}
		if b.IsMainWorktree {
			it.badges = append(it.badges, badge{"current", p.Info})
		} else if b.WorktreePath != "" {
			it.badges = append(it.badges, badge{"worktree", p.TextMuted})
		}
		if b.HasUncommitted {
			it.badges = append(it.badges, badge{"uncommitted", p.Accent})
		}
		items = append(items, it)
	}
	h := min(pickerHead+48*float32(len(items))+8, 520)
	a.openPicker("branch", false, "Find a branch", &picker{items: items, empty: "No branch matches"},
		a.below(a.top, func() box { return a.branchBox }, 480, max(h, 160)))
}

func (a *App) openBases() {
	s := a.snap
	if s == nil || a.popup != nil {
		return
	}
	var items []pickItem
	for _, ref := range s.bases {
		short := strings.TrimPrefix(strings.TrimPrefix(ref, "refs/heads/"), "refs/remotes/")
		if ref == s.branch.FullRef || short == s.branch.Name {
			continue
		}
		items = append(items, pickItem{icon: "compare", title: short, on: ref == s.base.Ref || short == s.base.DisplayName,
			search: strings.ToLower(short), run: func() { a.setBase(ref) }})
	}
	k := &picker{items: items, rowH: 34, empty: "No branch matches"}
	k.note = "Compare " + s.branch.Name + " with"
	h := pickerHead + 24 + 34*float32(len(items)) + 8
	if s.base.IsManual {
		k.foot, k.footRun = "Reset to automatic", func() { a.closePopup(); a.setBase("") }
		h += 38
	}
	a.openPicker("base", false, "Find a branch", k,
		a.below(a.toolbar, func() box {
			if a.baseBox.w == 0 {
				return box{10, 8, 100, 30}
			}
			return a.baseBox
		}, 360, max(min(h, 440), 170)))
}

// --- adding folders -------------------------------------------------------------------------

var skipDirs = map[string]bool{"node_modules": true, "vendor": true, "target": true, "dist": true, "go": true, "snap": true}

// scanRepos looks for repositories near the user's home folder, nearest first.
func scanRepos(ctx context.Context, root string, depth int) []string {
	var found []string
	base := strings.Count(filepath.Clean(root), "/")
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || !d.IsDir() {
			if err != nil && d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if p != root {
			if strings.HasPrefix(d.Name(), ".") || skipDirs[d.Name()] || strings.Count(p, "/")-base > depth {
				return fs.SkipDir
			}
		}
		if _, err := os.Lstat(filepath.Join(p, ".git")); err == nil && p != root {
			found = append(found, p)
			return fs.SkipDir
		}
		return nil
	})
	sort.SliceStable(found, func(i, j int) bool {
		return strings.Count(found[i], "/") < strings.Count(found[j], "/")
	})
	return found
}

func tildify(p string) string {
	home, _ := os.UserHomeDir()
	if home != "" && (p == home || strings.HasPrefix(p, home+"/")) {
		return "~" + p[len(home):]
	}
	return p
}

func untildify(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return home + p[1:]
	}
	return p
}

// openAddFolder lists the repositories found on this machine. Typing filters them; typing a
// path (starting with / or ~) lists what is inside that path instead.
func (a *App) openAddFolder() {
	if a.popup != nil {
		return
	}
	k := &picker{rowH: 46, empty: "Looking for repositories…", keepOpen: true}
	k.note = "Repositories in your home folder. For any other place, type its path."
	ctx, cancel := context.WithCancel(context.Background())
	var all []string
	var scanned bool
	item := func(p string) pickItem {
		it := pickItem{icon: "repo", title: filepath.Base(p), sub: tildify(p), on: a.hasFolder(p)}
		it.run = func() {
			cancel()
			a.closePopup()
			a.addFolders([]string{p})
		}
		return it
	}
	list := func(items []pickItem, empty string) {
		k.items, k.empty = items, empty
		k.refilter()
	}
	seq := 0
	k.onQuery = func(q string) {
		seq++
		mine := seq
		if !strings.HasPrefix(q, "/") && !strings.HasPrefix(q, "~") {
			k.foot, k.stale, k.enter = "", false, false
			var items []pickItem
			for _, p := range all {
				if strings.Contains(strings.ToLower(tildify(p)), strings.ToLower(q)) {
					items = append(items, item(p))
				}
			}
			empty := "No repository matches. Type a path to look elsewhere."
			if !scanned {
				empty = "Looking for repositories…"
			}
			list(items, empty)
			return
		}
		k.stale, k.enter = true, false
		go func() {
			dirs, repos, err := browse(untildify(q))
			a.onUI(func() {
				if mine != seq || a.popup != k.pp {
					return
				}
				var items []pickItem
				for _, p := range repos {
					items = append(items, item(p))
				}
				for _, d := range dirs {
					items = append(items, pickItem{icon: "folder", title: filepath.Base(d) + "/", sub: tildify(d), run: func() {
						k.pp.entry.SetText(tildify(d) + "/")
						k.pp.entry.CursorColumn = len([]rune(k.pp.entry.Text))
						k.pp.entry.Refresh()
						a.win.Canvas().Focus(k.pp.entry)
					}})
				}
				k.foot = ""
				if len(repos) > 1 {
					k.foot = "Add all " + thousands(len(repos)) + " repositories"
					k.footRun = func() { cancel(); a.closePopup(); a.addFolders(repos) }
				}
				empty := "Nothing here"
				if err != nil {
					empty = "Cannot read this folder"
					if gitx.IsDubiousOwnership(err) {
						empty = "Git refuses this folder: it belongs to another user"
					}
				}
				k.stale = false
				list(items, empty)
				if k.enter {
					k.enter = false
					k.pick(k.hi)
				}
			})
		}()
	}
	k.tab = func() { // completes a typed path
		for _, it := range k.shown {
			if it.icon == "folder" && !k.stale {
				it.run()
				return
			}
		}
	}
	a.openPicker("add", true, "Find a repository, or type a path", k, func(w, h float32) box {
		cw, ch := min(w-24, 560), min(h-48, 480)
		return box{(w - cw) / 2, (h - ch) * 0.35, cw, ch}
	})
	go func() {
		home, err := os.UserHomeDir()
		if err != nil {
			return
		}
		found := scanRepos(ctx, home, 5)
		a.onUI(func() {
			if a.popup != k.pp {
				return
			}
			all, scanned = found, true
			if q := k.query; !strings.HasPrefix(q, "/") && !strings.HasPrefix(q, "~") {
				k.onQuery(q)
			}
		})
	}()
}

// browse returns the folders that match a typed path and the repositories at or below it.
func browse(q string) (dirs, repos []string, err error) {
	dir, prefix := q, ""
	if st, e := os.Stat(q); e != nil || !st.IsDir() || !strings.HasSuffix(q, "/") {
		dir, prefix = filepath.Split(q)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, err
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(strings.ToLower(name), strings.ToLower(prefix)) || name == ".git" ||
			(strings.HasPrefix(name, ".") && !strings.HasPrefix(prefix, ".")) {
			continue
		}
		full := filepath.Join(dir, name)
		if st, e := os.Stat(full); e == nil && st.IsDir() {
			dirs = append(dirs, full)
		}
	}
	if st, e := os.Stat(q); e == nil && st.IsDir() && q != "/" {
		found, _, derr := repo.DiscoverRepos(q)
		if derr != nil {
			err = derr
		}
		repos = found
	}
	return dirs, repos, err
}
