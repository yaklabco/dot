# Configuration Reference

Use `dot config list` to see each setting, its value and where it came from.
To check one value, ask for its origin.

```sh
dot config get directories.package --show-origin
dot config get directories.target --show-origin
dot config path
```

## Configuration Sources

### Precedence Order (Highest to Lowest)

For each key, dot uses the first applicable value in this list.

1. An explicit command-line flag, including `--dry-run=false` and `--target "$HOME"`.
2. A nonempty `DOT_` environment variable for the key.
3. [Repository configuration](repository-config.md) under `<packageDir>/.config/dot/`.
4. The user configuration selected by `DOT_CONFIG` or the user config directory.
5. The built-in default.

A repository file can change just one key. The remaining keys still inherit user settings.
The repeatable `--ignore` option appends patterns to the configured list.

### Package directory

The package root must be selected before dot can read a repository file. The first match wins.

| Priority | Source |
|---|---|
| 1 | `--dir` or `-d`, including a literal `.` |
| 2 | `DOT_PACKAGE_DIR` |
| 3 | The nearest `.dotbootstrap.yaml` in the working directory or its ancestors. Discovery stops at the home directory or filesystem root. |
| 4 | `DOT_DIRECTORIES_PACKAGE` |
| 5 | `directories.package` in the user file |
| 6 | The current working directory |

The repository cannot redirect its own package root. To check the choice while previewing
an operation, run `dot -v --dry-run manage dot-vim`. The diagnostic output includes the
source, target and configuration paths.

## Configuration File Locations

The user directory on Linux and macOS is `$XDG_CONFIG_HOME/dot`, usually `~/.config/dot`.
On Windows the default is `%AppData%\dot`. Set `DOT_CONFIG` to select a specific user file.
The repository file lives under `.config/dot` in the selected package directory.

## Supported Formats

Each directory can contain one of `config.yaml`, `config.yml`, `config.json` or `config.toml`.
When several files match, dot asks you to select one. Use `DOT_CONFIG` to disambiguate
user files and keep one configuration file in the repository.

## Configuration Management

### Creating Configuration

```sh
dot config init
dot --dry-run config init --scope repo --format toml
```

A new configuration defaults to YAML with comments. Use `--format json` or `--format toml`
when creating a new file. Later commands continue using that format. Replacing an existing
file with defaults requires `--force` or `--yes`.

### Viewing Configuration

```sh
dot --dir ~/dotfiles config path --scope repo
dot --dir ~/dotfiles config list --format json --show-origin
dot --dir ~/dotfiles config get dotfile.package_name_mapping --show-origin
dot --dir ~/dotfiles config list --scope repo --file-only
dot config get directories.package --scope user --file-only
```

`config path` lists active files and the writable destination separately.
By default, `get` and `list` show the resolved values for this invocation, including global
options. The text listing labels each source and flags unsupported options. For JSON or
YAML, `--show-origin` adds a `sources` map beside `values`.

Use `--file-only` to inspect just the selected file before defaults, path expansion or
overrides. An unset key fails a file-only lookup. The default scope is `user`.
Choose `--scope repo` for the selected repository.

### Modifying Configuration

```sh
dot config set directories.package ~/dotfiles
dot --dir ~/dotfiles config set --scope repo dotfile.package_name_mapping false
dot --dry-run config set output.width 100
```

`config set` creates a missing file with just the requested setting. When editing an
existing file, it keeps unrelated settings, comments and unexpanded paths. Formatting can
change. If another source still wins, dot warns you and identifies that source.
All keys shown in the reference are available to `get`, `set` and shell completion.
Unsupported keys remain readable for compatibility.

### Upgrading Configuration

```sh
dot --dry-run config upgrade
dot config upgrade
dot --batch config upgrade --yes
```

An upgrade rewrites the selected file with the current defaults and existing known values.
It converts deprecated `ignore.overrides` entries into negated patterns in `ignore.patterns`.
Comments and unrecognized fields may be removed. Use `config set` for individual edits.

Before upgrading, dot saves the original bytes in `$XDG_CONFIG_HOME/dot/backups`,
usually `~/.config/dot/backups`. Each backup has a UTC timestamp and a unique suffix.
An upgrade validates the replacement with the normal configuration reader, then
replaces the file atomically. YAML and TOML include a comment header. JSON stays valid JSON.
After a successful upgrade, dot keeps the five newest backups.

To restore a version, copy the backup named in the upgrade output over the corresponding
writable file shown by `config path`. Check the result with `config list --file-only`.
Use the same `--scope` throughout.

## Configuration Options

Use `section.field` for the CLI. In a file, nest each field under its section.
Unknown fields in a file are ignored by the configuration reader.

### directories

| Key | Type | Default |
|-----|------|---------|
| `directories.package` | string | `.` |
| `directories.target` | string | the user's home directory |
| `directories.manifest` | string | `<XDG_DATA_HOME>/dot/manifest`, usually `$HOME/.local/share/dot/manifest` |

**Path values are expanded when the configuration is loaded.** A leading `~` or `~/` resolves
to your home directory. Dot expands `$VAR` and `${VAR}` references and names any missing
variable in an error. These rules apply to `directories.package`, `directories.target`,
`directories.manifest`, `symlinks.backup_dir` and `logging.file`. Pattern and prefix values
such as `ignore.patterns` and `dotfile.prefix` are matched verbatim.

In YAML, an unquoted `target: ~` is null and leaves the key unset. Write `target: "~"`
for the home directory. A named user path such as `~alice/.dotfiles` stays literal.

Relative paths in `directories.package` are resolved from the working directory. The manifest is a
single JSON file, `.dot-manifest.json`, inside `directories.manifest`. It defaults to
`$HOME/.local/share/dot/manifest/.dot-manifest.json`. It tracks installed packages, their links,
and content hashes for incremental updates.

### logging

| Key | Type | Default | Valid values |
|-----|------|---------|--------------|
| `logging.level` | string | `INFO` | `DEBUG`, `INFO`, `WARN`, `ERROR` |
| `logging.format` | string | `text` | `text`, `json` |
| `logging.destination` | string | `stderr` | `stderr`, `stdout`, `file` |
| `logging.file` | string | `~/.local/state/dot/dot.log` | any path |

Use `logging.format: json` or `--log-json` for one JSON diagnostic per line on stderr.
Requested data stays on stdout. Use `-v` for resolution details and `-vv` for debug output.
`logging.level`, `logging.destination` and `logging.file` are stored for compatibility
and have no runtime effect.

### symlinks

| Key | Type | Default | Valid values |
|-----|------|---------|--------------|
| `symlinks.mode` | string | `relative` | `relative`, `absolute` |
| `symlinks.folding` | bool | `false` | Deprecated and unsupported |
| `symlinks.overwrite` | bool | `false` | |
| `symlinks.backup` | bool | `false` | |
| `symlinks.backup_suffix` | string | `.bak` | |
| `symlinks.backup_dir` | string | unset | any path |

By default, a new link points to its source relative to the link's parent directory.
Choose `absolute` to store the full source path. Directory folding is deprecated and
unsupported. Dot creates individual file links. Upgrades preserve an explicit
`folding: true` in existing files for compatibility.

By default, dot stops at a conflict. Set `symlinks.backup` to move a conflicting file
aside first. Backups go into `symlinks.backup_dir` or `<target>/.dot-backup`.
`symlinks.backup_suffix` is unsupported. Enabling `symlinks.overwrite` takes precedence
over backup and replaces conflicting files. Preview the plan before applying it.

### ignore

| Key | Type | Default |
|-----|------|---------|
| `ignore.use_defaults` | bool | `true` |
| `ignore.patterns` | []string | `[]` |
| `ignore.overrides` | []string | `[]` (deprecated and inert) |
| `ignore.per_package_ignore` | bool | `true` |
| `ignore.max_file_size` | int (bytes) | `0` (no limit) |
| `ignore.interactive_large_files` | bool | `true` |

Example:

```yaml
ignore:
  use_defaults: true
  patterns:
    - "*.log"
    - "*.tmp"
    - "!important.log"
  per_package_ignore: true
  max_file_size: 104857600  # 100 MB
  interactive_large_files: true
```

**Pattern Types**:
- Glob patterns only: `*` (any sequence of characters, including `/`) and `?` (any single
  character). Bracket expressions and regex metacharacters are escaped and matched literally, so a
  regex such as `/^test.*\.go$/` is treated as a literal string and never matches.
- Negation: a leading `!` un-ignores a previously matched path.

Patterns are anchored and are tested against the full absolute path and, separately, against the
basename. **Patterns containing `/` never match anything.** A pattern such as `.cache/`,
`logs/*.log`, or `.ssh/id_*` matches neither the absolute path nor the basename, so it is silently
inert. Use bare directory names (`.cache`, `node_modules`) and basename patterns (`*.log`).

`ignore.overrides` is deprecated and inert: entries in it are never consulted during matching. Use
negation entries in `ignore.patterns` instead.

```yaml
ignore:
  patterns:
    - ".*"           # Ignore all dotfiles
    - "!.gitignore"  # Except .gitignore
    - "!.gitconfig"  # And .gitconfig
```

`ignore.per_package_ignore` enables reading a `.dotignore` file from the root of each package
directory. Dot reads only that file. The last matching pattern wins. Dot checks the built-in
defaults first, then `ignore.patterns`, then `--ignore`, and finally the package's `.dotignore`.
A negation in the package can therefore include a file excluded on the command line. Preview the
deciding rule with `dot -nv manage mypackage`. Use `dot --no-dotignore --ignore '*.tmp' manage mypackage`
to exclude temporary files for one run regardless of the package rules.

`ignore.max_file_size` filters by size in bytes; `0` disables size filtering. Files exceeding the
limit are prompted for in interactive mode and skipped in batch mode. Command-line flags accept
human-readable sizes:

```bash
dot manage mypackage --max-file-size 100MB
```

`ignore.interactive_large_files` controls prompting. When `true` and running in a TTY, dot asks
whether to include each oversized file. When `false`, or under `--batch`, or when not attached to a
TTY, dot skips oversized files and reports their count. Use `-v` to see the paths and sizes.

**Built-in Default Patterns** (`ignore.use_defaults: true`):

```
.git
.svn
.hg
.DS_Store
Thumbs.db
desktop.ini
.Trash
.Spotlight-V100
.TemporaryItems
.dotignore
.dotbootstrap.yaml
.env
.env.*
dot-env
dot-env.*
.gnupg
.ssh/*.pem
.ssh/id_*
.ssh/*_rsa
.ssh/*_ecdsa
.ssh/*_ed25519
.password-store
```

Of these, `.gnupg` and `.password-store` are effective. **The five `.ssh/*` entries contain a path
separator and therefore do not match; SSH keys inside a package are not excluded and will be
symlinked.** Add basename patterns to exclude them:

```yaml
ignore:
  patterns:
    - "id_*"
    - "*_rsa"
    - "*_ecdsa"
    - "*_ed25519"
    - "*.pem"
```

Editor swap and backup files (`*.swp`, `*~`, `.#*`) are not ignored by default; add them to
`ignore.patterns` if you want them excluded.

**See also**: [Ignore System Guide](ignore-system.md) for complete documentation on ignore patterns,
negation, and size filtering.

### dotfile

| Key | Type | Default |
|-----|------|---------|
| `dotfile.translate` | bool | `true` |
| `dotfile.prefix` | string | `dot-` |
| `dotfile.package_name_mapping` | bool | `true` |

When `dotfile.translate` is enabled, dot replaces the leading `dotfile.prefix` with a
period. For example, `prefix: hidden-` turns `hidden-settings` into `.settings`.
`dotfile.package_name_mapping` selects the layout.

**Name-mapped layout** (`package_name_mapping: true`, the default). The package name determines the
target directory.

- Package `dot-vim` installs into `~/.vim/`
- Package `dot-gnupg` installs into `~/.gnupg/`
- Package `config` installs into `~/config/`

For example, `dot-gnupg/gpg.conf` links to `~/.gnupg/gpg.conf`.

```yaml
dotfile:
  translate: true
  prefix: "dot-"
  package_name_mapping: true
```

**Full-tree layout** (`package_name_mapping: false`). The package name identifies the package only,
and the directory tree inside the package mirrors the target directory, which is how GNU Stow
works.

- `gnupg/dot-gnupg/gpg.conf` links to `~/.gnupg/gpg.conf`
- `vim/dot-vimrc` links to `~/.vimrc`

Choose this layout when you are migrating an existing Stow repository or when a single package
needs to place files in several different directories under the target.

```yaml
dotfile:
  translate: true
  prefix: "dot-"
  package_name_mapping: false
```

### output

| Key | Type | Default | Valid values |
|-----|------|---------|--------------|
| `output.format` | string | `text` | `text`, `json`, `yaml`, `table` |
| `output.color` | string | `auto` | `auto`, `always`, `never` |
| `output.table_style` | string | `default` | `default`, `simple` |
| `output.progress` | bool | `true` | |
| `output.verbosity` | int | `1` | `0` to `3` |
| `output.width` | int | `0` (auto-detect) | |

`list`, `status` and `doctor` use the configured output format and color unless you
pass `--format` or `--color`. Table styles are `default` and `simple`. Use a positive
width to limit the output width, or zero for terminal detection.

Verbosity levels are 0 for quiet, 1 for normal, 2 for verbose and 3 for debug. Explicit
`-v` flags select the diagnostic level for this invocation. `--quiet` suppresses routine
messages while keeping requested data and errors. `--batch` also disables prompting
and paging. `output.progress` is unsupported.

### operations

| Key | Type | Default |
|-----|------|---------|
| `operations.dry_run` | bool | `false` |
| `operations.atomic` | bool | `true` |
| `operations.max_parallel` | int | `0` |

Set `operations.dry_run` to `true` for previews by default. To apply a single operation,
pass `--dry-run=false`. That includes editing the setting itself.

```sh
dot --dry-run=false config set operations.dry_run false
```

The `operations.atomic` and `operations.max_parallel` settings have no runtime effect.

### packages

| Key | Type | Default | Valid values |
|-----|------|---------|--------------|
| `packages.sort_by` | string | `name` | `name`, `links`, `date` |
| `packages.auto_discover` | bool | `true` | |
| `packages.validate_names` | bool | `true` | |

`packages.sort_by` supplies the default order for `list`. An explicit `--sort` wins.
`packages.auto_discover` and `packages.validate_names` are unsupported.

### doctor

| Key | Type | Default |
|-----|------|---------|
| `doctor.auto_fix` | bool | `false` |
| `doctor.check_manifest` | bool | `true` |
| `doctor.check_broken_links` | bool | `true` |
| `doctor.check_orphaned` | bool | `true` |
| `doctor.check_permissions` | bool | `true` |

Use `doctor.check_manifest`, `doctor.check_broken_links` and `doctor.check_orphaned`
to select checks. An explicit `--scan-mode` selects the orphan scan for one invocation.
Use `--max-depth` to limit traversal. `doctor.auto_fix` and `doctor.check_permissions`
are unsupported.

### update

| Key | Type | Default | Valid values |
|-----|------|---------|--------------|
| `update.check_on_startup` | bool | `true` | |
| `update.check_frequency` | int (hours) | `24` | |
| `update.package_manager` | string | `auto` | `auto`, `brew`, `apt`, `yum`, `pacman`, `dnf`, `zypper`, `manual` |
| `update.repository` | string | `yaklabco/dot` | must be `owner/repo` |
| `update.include_prerelease` | bool | `false` | |

See [Updates and Version Management](10-updates.md) for the command each package
manager uses and when dot displays a cached notice.

### network

| Key | Type | Default |
|-----|------|---------|
| `network.http_proxy` | string | unset |
| `network.https_proxy` | string | unset |
| `network.no_proxy` | string | unset |
| `network.timeout` | int (seconds) | `10` |
| `network.connect_timeout` | int (seconds) | `5` |
| `network.tls_timeout` | int (seconds) | `5` |

These settings apply to release checks. `network.no_proxy` is currently unsupported.

### experimental

| Key | Type | Default |
|-----|------|---------|
| `experimental.parallel` | bool | `false` |
| `experimental.profiling` | bool | `false` |

Both fields are unsupported. Request profiling with `--cpu-profile`, `--mem-profile`
or `--pprof` on the command line.

## Environment Variables

Prefix a key with `DOT_`, uppercase it and replace periods with underscores.
For example, `symlinks.backup_dir` becomes `DOT_SYMLINKS_BACKUP_DIR`.
Set booleans to `true` or `false`, integers to decimal numbers and lists to comma-separated
values. Invalid input names the variable and stops the command before any operation.
An empty variable leaves the previous value in place.

```sh
env DOT_OPERATIONS_DRY_RUN=true dot manage dot-vim
env DOT_OUTPUT_FORMAT=json dot status
env DOT_IGNORE_PATTERNS='*.log,*.tmp' dot --dry-run manage dot-vim
```

`DOT_CONFIG` selects the user file. `DOT_PACKAGE_DIR` selects the repository root.
See [Package directory](#package-directory) for their precedence.

## Configuration Examples

### YAML Example

This user file keeps paths portable and saves conflicting files before replacement.

```yaml
directories:
  package: ~/dotfiles
  target: "~"
symlinks:
  mode: relative
  backup: true
ignore:
  patterns:
    - "*.log"
    - "*.tmp"
output:
  format: text
  color: auto
operations:
  dry_run: false
```

### JSON Example

Save as `~/.config/dot/config.json`.

```json
{
  "directories": {
    "package": "~/dotfiles",
    "target": "~"
  },
  "symlinks": {
    "mode": "relative",
    "backup": true
  },
  "ignore": {
    "use_defaults": true,
    "patterns": ["*.log", "*.tmp"]
  }
}
```

### TOML Example

Save as `~/.config/dot/config.toml`.

```toml
[directories]
package = "~/dotfiles"
target = "~"

[symlinks]
mode = "relative"
backup = true

[ignore]
use_defaults = true
patterns = ["*.log", "*.tmp"]
```

## Troubleshooting Configuration

### Configuration Not Loading

Use `dot config path` to check the active files and `dot config get directories.package
--show-origin` to verify the selected repository. Pass `--dir` explicitly to inspect
a different repository.

### Configuration Errors

Fix syntax errors and invalid values in the file or environment variable named by the
diagnostic. Negative sizes, widths and concurrency limits are invalid.
The CLI rejects unknown keys passed to `config get` or `config set`. A misspelled key
in a file can appear in `config list --file-only` while the resolved view shows a default.

### Unexpected Values

Compare the same key in all three views.

```sh
dot config get output.format --show-origin
dot config get output.format --file-only --scope user
dot config get output.format --file-only --scope repo
```

Check [repository configuration](repository-config.md) for an example of splitting
portable and machine-specific settings.

## Next Steps

- [Command Reference](05-commands.md)
- [Common Workflows](06-workflows.md)
- [Advanced Features](07-advanced.md)

## Navigation

**[Back to Main README](../../README.md)** | [User Guide Index](index.md) | [Documentation Index](../README.md)
