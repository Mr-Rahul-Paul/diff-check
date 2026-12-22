# Diffdeck

For those who care to read code anymore in this AI era.

See what changed in your git repos before you commit. It's a small desktop app for Linux that runs locally and never changes your code.

![Diffdeck showing uncommitted changes](image.png)

## Install

Install the [dependencies](#dependencies) first, then:

```bash
git clone https://github.com/Mr-Rahul-Paul/diff-check.git
cd diff-check
make install
```

This puts `diffdeck` in `~/.local/bin` and adds it to your app launcher. To open the repo you're in, run:

```bash
diffdeck .
```

Press `?` in the app to see the keyboard shortcuts.

## Dependencies

You need Go 1.27.4 or newer and git 2.36 or newer. On Arch Linux, this installs everything:

```bash
sudo pacman -S --needed go gcc make pkgconf git libglvnd wayland wayland-protocols \
  libxkbcommon libx11 libxcursor libxrandr libxinerama libxi libxxf86vm xdg-utils
```

To see a branch's pull request in the app, also install the [GitHub CLI](https://cli.github.com) and run `gh auth login`.
