# Diffdeck

A local, read-only desktop app for reviewing what an AI coding agent changed across repos, branches, and worktrees — before anything is committed or pushed.

- **Single Go binary** (`fyne.io/fyne/v2` + `github.com/alecthomas/chroma/v2`)
- **Native Wayland window** (`app_id: diffdeck`, sharp at fractional scaling, responsive down to 700 px)
- **Strictly read-only** — allowlisted `git` CLI subcommands only (`GIT_OPTIONAL_LOCKS=0`), never competes for `index.lock`
- **Offline by default** — optional GitHub PR chip reuses your existing `gh` login

## Requirements (Arch Linux / Omarchy)

```bash
sudo pacman -S --needed go gcc pkgconf git libglvnd wayland wayland-protocols \
  libxkbcommon libx11 libxcursor libxrandr libxinerama libxi libxxf86vm xdg-utils
# Optional (for PR chip):
sudo pacman -S --needed github-cli
```

Minimum `git` version: **2.36**.

## Build, Test, Install

```bash
make test       # go vet ./... && go test -race ./...
make build      # builds ./diffdeck
make install    # installs to ~/.local/bin/diffdeck + .desktop + icon
```

Once installed, **Diffdeck** appears in the Omarchy app launcher.

## CLI

```bash
diffdeck                                             # open window
diffdeck .                                           # open with current repo active (adds if new)
diffdeck inspect <path> [--branch B] [--base R] [--scope all|committed|uncommitted] [--json]
diffdeck --version
```

## Using it

- **Folders** (left): your repositories. `+` lists the repositories found in your home folder; type a path for any other place, or drop a folder on the window. Right-click a folder to move or remove it.
- **Branch button** (top): choose any local branch or worktree. This only changes what is shown; it never checks anything out. When the branch of the folder you are viewing changes (`git switch`, a rebase), the view follows it.
- **PR box** (beside it): the pull request made from this branch, if there is one. Click to open it, right-click to copy its link.
- **Diff panel**: *All changes* is everything the branch changes, committed or not. *Uncommitted* is what you would commit now. New files are included. `vs main` picks another base.
- Edits appear by themselves, within about 2 seconds while the window is focused and 10 seconds otherwise, and the line you are reading stays where it is.
- **Ignored** (end of the file list): what `.gitignore` leaves out, by name only; the contents are never read. Tracked files that match an ignore rule are listed there too, but can still be opened, because git commits them.
- Below 900 px the folder list becomes a drawer (`Ctrl+B`).

## Shortcuts

| Key | Action |
|---|---|
| `j` / `k` | Next / previous file |
| `n` / `p` | Next / previous change |
| `v` | Mark viewed, go to the next file |
| `x` | Collapse or expand the file |
| `c` | Copy the current change for the agent |
| `b` | Choose a branch |
| `1` / `2` / `3` | All changes / Committed / Uncommitted |
| `/` | Filter files by name |
| `r` | Refresh now |
| `Space`, arrows, `PgUp` / `PgDn`, `g` / `G` | Scroll |
| `Ctrl+B` | Show or hide the folders |
| `Shift` + wheel | Scroll long lines sideways |
| `?` | Show shortcuts |

## Development

`DIFFDECK_SHOTS=/some/folder go test ./internal/ui` writes screenshots of every screen without opening a window.
The embedded fonts are Inter and JetBrains Mono (SIL Open Font License, see `internal/ui/assets/fonts`).

## Configuration & State

Files respect `XDG_CONFIG_HOME` / `XDG_STATE_HOME` and are written atomically with mode `0600`:

- `~/.config/diffdeck/config.json` — folders, theme (`dark`/`light`), font size, tab width, PR chip toggle, sidebar width
- `~/.local/state/diffdeck/state.json` — window size, last repo & branch, per-branch base overrides, viewed content hashes (pruned after 90 days)
