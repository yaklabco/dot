# Vim package

From this directory, use a temporary home so your usual Vim configuration
stays untouched. These Bash commands run inside a subshell.

```bash
(
  set -eu
  demo="$(mktemp -d)"
  export HOME="$demo"
  export XDG_CONFIG_HOME="$HOME/.config" XDG_DATA_HOME="$HOME/.local/share"
  export XDG_STATE_HOME="$HOME/.local/state" XDG_CACHE_HOME="$HOME/.cache"
  unset DOT_CONFIG DOT_PACKAGE_DIR DOT_DIRECTORIES_PACKAGE DOT_DIRECTORIES_TARGET
  unset DOT_DIRECTORIES_MANIFEST VIMINIT EXINIT
  dot --dir . --target "$HOME" --dry-run manage dot-vim
  dot --dir . --target "$HOME" manage dot-vim
  readlink "$HOME/.vim/vimrc"
  vim -i NONE '+call writefile([&number ? "number" : "nonumber", "tabstop=" . &tabstop], $HOME."/vim-options")' '+qa!'
  cat "$HOME/vim-options"
  printf 'number\ntabstop=4\n' | cmp - "$HOME/vim-options"
  dot --dir . --target "$HOME" unmanage dot-vim
  test ! -L "$HOME/.vim/vimrc"
)
```

The default layout maps `dot-vim/vimrc` to `~/.vim/vimrc`. Vim reads this
file on normal startup and reports `number` and `tabstop=4`. A separate
`~/.vimrc` can take precedence in a real home. A healthy link tells you the
file exists at the intended destination. Checking the options in Vim tells
you whether the application loaded it.

[Examples](../../README.md) | [Project](../../../README.md)
