# Quick start

The goal is to link a Vim configuration, teach Zsh to use Vim, and move an
existing Git configuration into a package and back. Use Bash with `dot`, Git,
Vim and Zsh on your path. Paste the blocks in order into one Bash session.
The opening and closing parentheses run the exercise in a subshell. You can
also copy the blocks into a script.

## 1. Start with an empty home

Use this exercise with default settings. The separate home keeps the samples
away from your personal files. The exercises use the same repository
throughout and leave the temporary directory available for inspection.

```bash
(
set -eu
demo="$(mktemp -d)"
printf 'Tutorial directory %s\n' "$demo"
export HOME="$demo/home"
export XDG_CONFIG_HOME="$HOME/.config" XDG_DATA_HOME="$HOME/.local/share"
export XDG_STATE_HOME="$HOME/.local/state" XDG_CACHE_HOME="$HOME/.cache"
unset DOT_CONFIG DOT_PACKAGE_DIR DOT_DIRECTORIES_PACKAGE DOT_DIRECTORIES_TARGET
unset DOT_DIRECTORIES_MANIFEST VIMINIT EXINIT ZDOTDIR GIT_CONFIG_GLOBAL
mkdir -p "$HOME/dotfiles/dot-vim" "$HOME/dotfiles/zsh"
cd "$HOME/dotfiles"
```

## 2. Put startup files where the applications look

We will use the full-tree layout. Each package contains paths relative to
the home directory. The dot in `.zshrc` matters. Zsh normally looks for
`~/.zshrc` on interactive startup. Vim can load `~/.vim/vimrc`.

```bash
dot --dir . config set --scope repo dotfile.package_name_mapping false
mkdir -p dot-vim/.vim
printf '%s\n' 'set number' 'set tabstop=4' > dot-vim/.vim/vimrc
printf '%s\n' 'export EDITOR=vim' > zsh/.zshrc
dot --dir . -n manage dot-vim zsh
dot --dir . manage dot-vim zsh
dot --dir . status
dot --dir . list --sort links
dot --dir . doctor
```

## 3. Verify the links and what the applications read

Doctor checks the links. The next commands check the options in a fresh shell
and in Vim after normal startup. Expect `vim`, `1` and `4`. Run Vim from a
terminal so it uses its normal startup sequence.

```bash
test -L "$HOME/.zshrc"
test -L "$HOME/.vim/vimrc"
env -u EDITOR zsh -ic 'printenv EDITOR' > "$demo/editor"
grep -Fx vim "$demo/editor"
vim -i NONE '+call writefile([string(&number),string(&tabstop)], $HOME."/vim-options")' '+qa!'
cat "$HOME/vim-options"
printf '1\n4\n' | cmp - "$HOME/vim-options"
```

## 4. Adopt a file once

This is a regular file in the temporary home. Save an independent copy
before adopting it. Editing the file through its link afterwards changes
the repository copy as well.

```bash
printf '[user]\n    name = Dot Tutorial\n' > "$HOME/.gitconfig"
cp "$HOME/.gitconfig" "$demo/original"
dot --dir . -n adopt git-settings "$HOME/.gitconfig"
dot --dir . adopt git-settings "$HOME/.gitconfig"
test -L "$HOME/.gitconfig"
git config --global user.name
dot --dir . status git-settings
cmp "$demo/original" "$HOME/.gitconfig"
```

## 5. Refresh and check ignore rules

Add a new file to the package and exclude a cache. Preview the change and
confirm which files appeared in the home directory.

```bash
mkdir -p dot-vim/.vim/after
printf '%s\n' 'set expandtab' > dot-vim/.vim/after/settings.vim
printf '%s\n' '*.cache' > dot-vim/.dotignore
printf 'cache\n' > dot-vim/.vim/temp.cache
dot --dir . -n remanage dot-vim
dot --dir . remanage dot-vim
test -L "$HOME/.vim/after/settings.vim"
test ! -e "$HOME/.vim/temp.cache"
dot --dir . doctor
```

## 6. Restore the original

Removal restores the adopted file. The other two packages started as
repository files, so removing them only removes their links. The closing
parenthesis restores your shell environment.

```bash
dot --dir . -n unmanage git-settings
dot --dir . unmanage git-settings
test -f "$HOME/.gitconfig"
test ! -L "$HOME/.gitconfig"
cmp "$demo/original" "$HOME/.gitconfig"
dot --dir . unmanage dot-vim zsh
test ! -L "$HOME/.vim/vimrc"
test ! -L "$HOME/.zshrc"
dot --dir . list
)
```

## Next steps

The [single-package example](../../examples/basic/simple-package/README.md)
uses default name mapping. For selection profiles and a second machine, see
[workflows](06-workflows.md) and the [command reference](05-commands.md).

[Installation](02-installation.md) | [Configuration](04-configuration.md) | [User guide](index.md)
