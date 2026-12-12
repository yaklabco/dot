# Repository Configuration

Keep shared layout rules and ignore patterns with the packages they describe.
Keep paths that vary by machine in your user configuration.

## How It Works

Dot selects the package directory first. It looks under `.config/dot` in that directory
for exactly one of `config.yaml`, `config.yml`, `config.json` or `config.toml`.
The repository overrides individual user settings. An omitted setting keeps its user
value or built-in default.

The repository's own `directories.package` cannot choose a different root.
See [package directory precedence](04-configuration.md#package-directory) for the
complete lookup order. A `.dotbootstrap.yaml` marker also lets dot find the root
when you run commands from a child directory.

## Setup

Suppose the file `~/dotfiles/vim/.vimrc` should be linked at `~/.vimrc`.
Select the full-tree layout for this repository.

```sh
dot --dir ~/dotfiles config set --scope repo dotfile.package_name_mapping false
dot --dir ~/dotfiles config path --scope repo
dot --dir ~/dotfiles config list --scope repo --file-only
dot --dir ~/dotfiles --dry-run manage vim
```

The first command creates a missing repository file with only that setting.
The equivalent YAML in `~/dotfiles/.config/dot/config.yaml` is short.

```yaml
dotfile:
  package_name_mapping: false
```

Review the file before sharing it with the repository. Keeping it small lets each
machine choose a target, manifest directory and backup location.

A user who normally works in this repository can set it as the default locally.

```sh
dot config set --scope user directories.package ~/dotfiles
```

### Cloning on another machine

A fresh `dot clone` uses the directory named by `--dir` or derives a destination
from the repository name. During installation, the checkout can supply layout
and symlink mode. The target comes from your invocation or local settings,
including on `clone --resume`. Use `--save` to record the checkout as your default
package directory. Review other repository settings before using regular commands
from the checkout.

## Configuration Precedence

For a given setting, an explicit flag wins over an environment variable, followed
by repository settings, user settings and defaults. If the user file sets
`operations.dry_run: true` and the repository specifies only its layout,
operations still preview by default.

```sh
dot --dir ~/dotfiles config get operations.dry_run --show-origin
dot --dir ~/dotfiles config get dotfile.package_name_mapping --show-origin
dot --dir ~/dotfiles config list --format json --show-origin
```

`--scope` chooses the file for writes and file-only queries. It leaves the
normal resolution order intact. Editing a user setting that a repository overrides
produces a warning. To see what is actually saved, compare the two files.

```sh
dot --dir ~/dotfiles config list --scope user --file-only
dot --dir ~/dotfiles config list --scope repo --file-only
```

## Examples

### Name-mapped packages

With the default layout, `dot-vim/vimrc` becomes `~/.vim/vimrc`.
A custom prefix can translate `hidden-vim/vimrc` into the same target.

```yaml
dotfile:
  translate: true
  prefix: hidden-
  package_name_mapping: true
```

### Full-tree packages

In this layout, `vim/dot-vimrc` becomes `~/.vimrc`. Each package contains a tree
relative to the target. The package name groups files and adds no path component.

```yaml
dotfile:
  translate: true
  prefix: dot-
  package_name_mapping: false
symlinks:
  mode: relative
ignore:
  patterns:
    - "*.swp"
    - "*.tmp"
```

## Troubleshooting

- If the wrong repository is active, run `dot -v config path`. Check the selected
  package root, its source and any `DOT_PACKAGE_DIR` override. Use `--dir .`
  to select the working directory explicitly.
- If several files match, keep one repository configuration in `.config/dot`.
  `DOT_CONFIG` selects the user file only.
- If a setting has no effect, compare `config get KEY --show-origin` with
  `config get KEY --scope repo --file-only`. The text listing marks settings
  retained only for compatibility.
- If a write prints a preview, check `config get operations.dry_run --show-origin`.
  Pass `--dry-run=false` when you intend to apply the edit.

## See Also

- [Configuration Reference](04-configuration.md)
- [Command Reference](05-commands.md)
- [Ignore System Guide](ignore-system.md)

**[Back to Main README](../../README.md)** | [User Guide Index](index.md) | [Documentation Index](../README.md)

