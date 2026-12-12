# Command Reference

Complete reference for all dot commands and options.

## Command Structure

```bash
dot [global-options] <command> [command-options] [arguments]
```

**Components**:
- `global-options`: Flags affecting all commands
- `command`: Operation to perform (manage, status, etc.)
- `command-options`: Flags specific to command
- `arguments`: Command-specific arguments (package names, files, etc.)

## Global Options

Available for all commands.

### Directory Options

#### `-d, --dir PATH`

Specify package directory (source directory containing packages).

**Default**: Current directory  
**Example**:
```bash
dot --dir ~/dotfiles manage dot-vim
dot -d /opt/configs status
```

#### `-t, --target PATH`

Specify target directory (destination for symlinks).

**Default**: `$HOME`  
**Example**:
```bash
dot --target ~ manage dot-vim
dot -t /home/user unmanage dot-zsh
```

### Execution Mode Options

#### `-n, --dry-run`

Preview operations without applying changes.

**Example**:
```bash
dot --dry-run manage dot-vim
dot -n unmanage dot-zsh
```

Shows planned operations with no filesystem modifications.

#### `-q, --quiet`

Suppress routine messages while preserving errors and requested data.

```bash
dot --quiet manage dot-vim
dot --quiet status --format json
```

Use `--batch` to disable prompts and the pager.
Supply required choices explicitly, such as file paths for adoption.

### Verbosity Options

#### `-v, --verbose`

Increase verbosity (repeatable).

**Levels**:
- No flag: Errors and warnings
- `-v`: Info messages
- `-vv`: Debug messages
- `-vvv`: Trace messages

**Example**:
```bash
dot -v manage dot-vim  # Info level
dot -vv status         # Debug level
dot -vvv remanage dot-zsh  # Trace level
```

### Output Format Options

#### `--log-json`

Write one JSON diagnostic per line to stderr. Command data stays on stdout.
Use `-v` for details about the selected directories and configuration.

```bash
dot -v --log-json status --format json 2>diagnostics.jsonl
jq -r '.msg' diagnostics.jsonl
```

#### `--no-color`

Disable color output globally.

**Example**:
```bash
dot --no-color manage dot-vim
```

`status`, `list`, and `doctor` additionally accept a per-command
`--color WHEN` flag (`auto`, `always`, `never`; default `auto`). `--color` is
not accepted by other commands.

### Ignore Options

#### `--ignore PATTERN`

Repeat `--ignore` to add glob patterns. Prefix a pattern with `!` to include a
file that an earlier pattern excluded. The last matching rule wins. Dot reads
defaults, configuration, command-line patterns and the package's `.dotignore`
in that order. Use `--no-dotignore` to enforce a one-time exclusion if the
package has a conflicting rule. Use `-nv` to preview the deciding pattern.

**Example**:
```bash
dot --ignore "*.log" manage dot-vim
dot --ignore "*.log" --ignore "!important.log" manage dot-zsh
dot -nv --no-dotignore --ignore "*.log" manage dot-zsh
```

### Other Global Options

- `--backup-dir PATH`: Directory for conflict backups; default `<target>/.dot-backup`
- `--batch` disables prompts, paging and routine success messages. Requested output remains visible.
- `--max-file-size SIZE`: Skip files larger than this (e.g. `100MB`); `0` or empty means no limit
- `--no-defaults`: Disable the built-in ignore patterns
- `--no-dotignore`: Ignore per-package `.dotignore` files
- `--cpu-profile FILE`, `--mem-profile FILE`, `--pprof ADDR`: Diagnostics

### Conflict Resolution

There is no conflict-resolution flag. The policy is read from the
configuration file:

```yaml
symlinks:
  overwrite: false  # replace conflicting files
  backup: false     # move conflicting files to the backup directory
```

Precedence is `overwrite`, then `backup`, then fail (the default). A clone
can also apply `on_conflict: skip` from its bootstrap configuration.

When the backup policy applies, the conflicting file is moved to
`<target>/.dot-backup` (override with `--backup-dir`) under the name
`<filename>.<hash>.<timestamp>.<suffix>`. The hash identifies the target path,
the timestamp uses UTC and the random suffix separates rapid backups. The backup
directory is created on demand. The `symlinks.backup_suffix` setting is not
used by the backup policy. Refresh preserves recorded backups. Preview an
uninstall with `dot -n unmanage PACKAGE` to see retained backup paths.
Uninstalling a managed package leaves those backups in place.

## Package Management Commands

### clone

Clone a dotfiles repository and install packages.

**Synopsis**:
```bash
dot clone [options] REPOSITORY_URL
```

**Arguments**:
- `REPOSITORY_URL`: Git repository URL (HTTPS or SSH format)

**Options**:
- `--profile NAME`: Installation profile from bootstrap config
- `--interactive`: Interactively select packages to install
- `--checkout-only` keeps the checkout for inspection without installing packages.
- `--resume` installs from the matching local origin and branch without fetching.
- `--force` on a populated directory also requires a matching checkout.
- `--save` records the destination in the user configuration.
- `--allow-overwrite` permits an overwrite policy to replace existing files.
- `--branch NAME`: Branch to clone (defaults to repository default)

All global options also apply.

**Description**:

The clone command provides single-command setup for new machines. It clones a dotfiles repository and installs packages based on optional bootstrap configuration.

Like `git clone`, the repository is cloned into a subdirectory named after the repository. For example, `dot clone https://github.com/user/my-dotfiles` creates a `my-dotfiles` directory in the current location. Use `--dir` to specify a different target directory.

**Workflow**:
1. Determines target directory (from repository name or `--dir` flag)
2. Validates an empty destination or a matching checkout for resume
3. Clones the repository unless resuming
4. Loads optional `.dotbootstrap.yaml` configuration
5. Selects packages (via profile, interactively, or all)
6. Filters packages by current platform
7. Installs selected packages via `manage` command
8. Updates manifest with repository tracking information

**Authentication**:

Authentication is automatically resolved in priority order:
1. `GITHUB_TOKEN` environment variable (GitHub repositories)
2. `GIT_TOKEN` environment variable (general git repositories)
3. SSH keys in `~/.ssh/` directory (for SSH URLs like `git@github.com:user/repo.git`)
4. GitHub CLI (`gh`) authenticated session (for HTTPS GitHub repositories)
5. No authentication (public repositories only)

If you've authenticated with `gh auth login`, dot will automatically use your GitHub CLI credentials when cloning private GitHub repositories via HTTPS. For SSH URLs, SSH keys are preferred as expected.

**Bootstrap Configuration**:

If `.dotbootstrap.yaml` exists in repository root, it defines:
- Available packages with platform requirements
- Named installation profiles
- Default profile and conflict resolution policies

Without bootstrap configuration, all discovered packages are offered for installation.

See [Bootstrap Configuration Specification](bootstrap-config-spec.md) for complete documentation.

**Examples**:

```bash
# Clone and install all packages (creates ./dotfiles directory)
dot clone https://github.com/user/dotfiles

# Clone creates ./my-dotfiles directory based on repo name
dot clone https://github.com/user/my-dotfiles

# Clone specific branch
dot clone https://github.com/user/dotfiles --branch develop

# Use named profile from bootstrap config
dot clone https://github.com/user/dotfiles --profile minimal

# Force interactive selection
dot clone https://github.com/user/dotfiles --interactive

# Clone to specific directory (overrides default behavior)
dot clone --dir ~/my-packages https://github.com/user/dotfiles

# Inspect a checkout before linking any files
dot clone --checkout-only https://github.com/user/dotfiles
dot clone --resume --dry-run https://github.com/user/dotfiles
dot clone --resume --save https://github.com/user/dotfiles

# Clone via SSH
dot clone git@github.com:user/dotfiles.git

# Preview the destination without fetching
dot --dry-run clone https://github.com/user/dotfiles
```

**Error Handling**:

Common errors and solutions:

- A populated directory requires `--resume` and a matching origin. Choose a different empty `--dir` for another checkout.
- **Authentication failed**: Set `GITHUB_TOKEN` or configure SSH keys
- **Clone failed**: Verify URL, network connection, and repository access
- **Bootstrap invalid**: Check `.dotbootstrap.yaml` syntax
- **Profile not found**: Verify profile exists in bootstrap config

Select a profile with `--profile` or choose interactively with
`--interactive`. The two flags are mutually exclusive. At the selector,
`q` cancels installation and `none` succeeds with zero packages. Both keep
the checkout. Without a profile or a terminal, all eligible packages are
selected. Preview plain repositories to catch directories such as `docs`.

**Platform Filtering**:

Packages in bootstrap configuration can specify target platforms:

```yaml
packages:
  - name: dot-vim           # All platforms
  - name: dot-linux-config  # Linux only
    platform: [linux]
  - name: dot-macos-config  # macOS only
    platform: [darwin]
```

Platform filtering is automatic based on current system.

**Related Commands**:
- `manage`: Manually install additional packages after cloning
- `status`: Check installation status and repository information
- `unmanage`: Remove installed packages
- `clone bootstrap`: Generate bootstrap configuration from installation

### clone bootstrap

Use `--layout auto|prefixed|full-tree` to choose how package names map to
the target. Both `-n` and `--dry-run` write just the proposed YAML to stdout.
Layout, example paths, exclusions and planned repository settings go to
stderr. Discovery ignores hidden folders, reserved names, `node_modules`
and `vendor`. Review the remaining names before committing. Existing
repository settings are kept. Use `--from-manifest` to export the packages
recorded for this source and target.

Generate bootstrap configuration from existing dotfiles installation.

**Synopsis**:
```bash
dot clone bootstrap [options]
```

**Options**:
- `-o, --output PATH`: Output file path (default: `.dotbootstrap.yaml` in package directory)
- `--dry-run`: Print configuration to stdout instead of writing file
- `--from-manifest`: Only include packages currently in manifest
- `--conflict-policy POLICY`: Default conflict policy (backup, fail, overwrite, skip)
- `--force`: Overwrite existing bootstrap file

All global options also apply.

**Description**:

The clone bootstrap subcommand generates a `.dotbootstrap.yaml` configuration file from your current dotfiles installation. This allows you to create a bootstrap configuration for an existing repository, enabling others to clone your dotfiles with predefined package selections and profiles.

The command discovers all packages in the package directory and creates a bootstrap configuration with sensible defaults. The generated file includes helpful comments and example structures that you should review and customize before committing.

**Generated Configuration**:

The output includes:
- All discovered packages marked as `required: false`
- Default conflict resolution policy
- Example profile structures with comments
- Helpful guidance for customization
- Timestamps and documentation links

**Examples**:

```bash
# Generate bootstrap config in package directory
dot clone bootstrap

# Specify custom output location
dot clone bootstrap --output ~/dotfiles/.dotbootstrap.yaml

# Preview without writing file
dot clone bootstrap --dry-run

# Only include packages from manifest
dot clone bootstrap --from-manifest

# Set default conflict policy
dot clone bootstrap --conflict-policy backup

# Overwrite existing file
dot clone bootstrap --force
```

**Workflow**:

1. Run command in dotfiles repository
2. Review generated `.dotbootstrap.yaml`
3. Customize package requirements and platform restrictions
4. Define installation profiles for different use cases
5. Commit configuration to repository
6. Others can clone with `--profile` flag

**Error Handling**:

Common errors and solutions:

- **No packages found**: Ensure package directory contains subdirectories
- **Bootstrap file exists**: Use `--force` to overwrite
- **Invalid conflict policy**: Use backup, fail, overwrite, or skip
- **Package directory not found**: Check global `--dir` flag

**Customization After Generation**:

After generating the configuration, customize it by:

1. **Mark required packages**: Set `required: true` for essential packages
2. **Add platform restrictions**: Specify `platform: [linux, darwin]` as needed
3. **Create profiles**: Define named sets like `minimal`, `work`, `full`
4. **Set conflict policies**: Override default per-package if needed
5. **Add descriptions**: Document profiles for other users

Example customization:

```yaml
version: "1.0"

defaults:
  on_conflict: backup
  profile: minimal

packages:
  - name: vim
    required: true  # Essential package
  - name: zsh
    required: true
  - name: macos-config
    required: false
    platform: [darwin]  # macOS only

profiles:
  minimal:
    description: Basic shell and editor
    packages:
      - vim
      - zsh
  full:
    description: Complete development environment
    packages:
      - vim
      - zsh
      - git
      - tmux
```

**Related Commands**:
- `clone`: Clone repository using bootstrap configuration
- `status`: View currently installed packages
- `list`: List all installed packages

See [Bootstrap Configuration Specification](bootstrap-config-spec.md) for complete configuration reference.

### manage

Install packages by creating symlinks.

**Synopsis**:
```bash
dot manage [options] PACKAGE [PACKAGE...]
```

**Arguments**:
- `PACKAGE`: One or more package names to install

**Options**: All global options

**Path Mapping**:

The package name becomes a subdirectory of the target. A name beginning with
`dot-` is translated to a leading dot; a plain name is kept verbatim.

| Package | Target |
|---------|--------|
| `dot-ssh/config` | `~/.ssh/config` |
| `vim/dot-vimrc` | `~/vim/.vimrc` |
| `dot-vim/dot-vimrc` | `~/.vim/.vimrc` |
| `scripts/hello.sh` | `~/scripts/hello.sh` |

To place files directly in the target root (the pre-0.4 layout), set
`dotfile.package_name_mapping: false` in the configuration file. Package name
mapping is enabled by default.

Symlinks are relative by default. Set `symlinks.mode: absolute` to store
absolute destinations. Adopted packages retain their original target paths.

The target root must exist. Create a new target with `mkdir -p ~/test-home`
before using `--target ~/test-home`. Dot creates missing subdirectories.
The manifest tracks each package and target directory pair independently.
Use the same `--dir` and `--target` values for subsequent commands.

**Examples**:
```bash
# Single package
dot manage dot-vim

# Multiple packages
dot manage dot-vim dot-zsh dot-tmux dot-git

# Preview
dot --dry-run manage test-package

# Different directories
dot --dir ~/dotfiles --target ~ manage dot-vim
```

**Behavior**:
1. Scans package directories
2. Computes desired symlink state
3. Detects conflicts
4. Resolves conflicts per policy
5. Creates symlinks with dependency ordering
6. Updates manifest

**Example Output**:
```
✓ Managed 2 packages
```

In `--dry-run` mode the plan is rendered instead of executed:

```
Dry run mode - no changes will be applied

Plan:
  + Create directory: /home/user/.vim
  + Create directory: /home/user/.vim/colors
  + Create symlink: /home/user/.vim/colors/theme.vim -> /home/user/dotfiles/dot-vim/colors/theme.vim
  + Create symlink: /home/user/.vim/.vimrc -> /home/user/dotfiles/dot-vim/dot-vimrc

Summary:
  Directories: 2
  Symlinks: 2
  Conflicts: 0
```

A blocked plan fails in both preview and execution. Dot identifies the
obstruction before applying changes across the selected packages. Duplicate
package arguments count once. Reserved package names are reported separately.
An unchanged or fully filtered package exits successfully. The summary
distinguishes empty packages, ignored paths, unsupported symlinks, oversized
files and correct links. The default scan excludes `.env`, `.env.*` and their
`dot-` equivalents. Check the included and excluded warnings before proceeding.

**Exit Codes**:
- `0`: Success
- `1`: Error during operation

### unmanage

Remove packages by deleting symlinks, with optional restoration or cleanup.

**Synopsis**:
```bash
dot unmanage [options] PACKAGE [PACKAGE...]
dot unmanage --all [options]
```

**Arguments**:
- `PACKAGE`: One or more package names to remove

**Options**:
- All global options
- `--all`: Remove all managed packages
- `--yes`, `-y` and `--force` confirm `--all` or `--purge`. Scripts must supply confirmation.
- `--purge` deletes the package source and removes links without restoring copies.
- `--no-restore` leaves adopted files in the package and removes their links.
- `--cleanup` removes orphaned records from the manifest and skips healthy packages.
- `--forget` drops ownership records and leaves all files and links untouched.

Choose at most one of `--purge`, `--no-restore`, `--cleanup` and `--forget`.
Preview a purge first. Dot lists the source paths to be deleted and refuses to
purge a package installed in another target using the same manifest.

**Examples**:
```bash
# Remove managed package (removes links only)
dot unmanage dot-vim

# Remove adopted package (restores files to target, keeps in package)
dot unmanage dot-ssh

# Preview deletion of the package directory
dot -n unmanage --purge dot-vim

# Remove without restoring (for adopted packages)
dot unmanage --no-restore dot-ssh

# Clean up orphaned packages
dot unmanage --cleanup dot-old-package

# Remove all packages (with confirmation prompt)
dot unmanage --all

# Remove all packages without confirmation
dot unmanage --all --yes

# Preview removing all packages
dot --dry-run unmanage --all
```

**Behavior**:

For **managed packages** (created with `dot manage`):
1. Removes symlinks
2. Cleans up empty directories
3. Removes from manifest
4. Package directory preserved (unless `--purge`)

For **adopted packages** (created with `dot adopt`):
1. Removes symlinks
2. **Copies files back to target** unless `--no-restore` or `--purge` is set
3. Removes from manifest  
4. Package directory preserved (unless `--purge`)

**Restoration for Adopted Packages**:

By default, `unmanage` **restores** adopted files to their original locations:

```bash
# Before unmanage:
~/.ssh -> ~/dotfiles/dot-ssh  # Symlink
~/dotfiles/dot-ssh/config     # Files in package

# After: dot unmanage dot-ssh
~/.ssh/config                 # Files restored (copied back)
~/dotfiles/dot-ssh/config     # Package preserved as backup
```

Files are **copied** (not moved), so they remain in the package as a backup.

**Remove All Packages**:

Use `--all` to remove all managed packages at once:

```bash
# With confirmation prompt
dot unmanage --all

# Skip confirmation
dot unmanage --all --yes
```

When using `--all`:
1. Shows summary of all packages to be removed
2. Displays operation type for each (remove, restore, purge)
3. Requires confirmation unless `--yes`, `--force`, or `--dry-run` specified
4. Applies same behavior as individual unmanage (restore adopted by default)

The preview groups actions and lists package counts in name order. Add `-v`
to show every path. A dry run does not change files or the manifest.

**Cleanup Mode**:

Use `--cleanup` to remove orphaned packages (missing links or directories):

```bash
dot unmanage --cleanup old-package
```

Cleanup updates only the manifest. For a symlink you intentionally redirected
elsewhere, use `dot -n unmanage --forget PACKAGE` to preview dropping the
record. Omit `-n` to apply. Normal removal checks the recorded destination
before unlinking each path and stops on a mismatch.

**Example Output**:
```
Unmanaged 1 package
Restored 1 path
Unlinked 1 link
```

**Safety Guarantees**:
- Only removes links pointing to package directory
- Preserves non-managed files
- Refuses to remove a regular file or a link now pointing elsewhere
- If a rollback cannot restore a path, the failure is reported rather than
  silently ignored
- Adopted packages restored by default (preserves your data)
- Confirmation required for `--all` and `--purge` operations

**Exit Codes**:
- `0`: Success
- `1`: Error during operation

### remanage

Update packages efficiently using incremental detection and restore missing symlinks.

**Synopsis**:
```bash
dot remanage [options] PACKAGE [PACKAGE...]
```

**Arguments**:
- `PACKAGE`: One or more package names to update

**Options**: All global options

**Examples**:
```bash
# Single package
dot remanage dot-vim

# Multiple packages
dot remanage dot-vim dot-zsh dot-tmux

# Preview changes
dot --dry-run remanage dot-vim

# Verbose output to see detection details
dot -vv remanage dot-zsh
```

**Behavior**:
1. Loads manifest with previous state
2. Computes content hashes for package directories
3. Verifies all symlinks still exist
4. Compares with stored hashes and link states
5. Processes changed or broken packages
6. Updates manifest while preserving package source type

**Incremental Detection**:
- **Unchanged packages with valid links**: Skipped entirely (no-op)
- **Changed packages** keep working links. Dot adds new ones and retires links for removed or ignored paths.
- **Packages with missing links**: Recreates missing symlinks
- **New packages**: Managed
- **Adopted packages** retain their recorded file and directory locations.

**Missing Link Detection**:

If symlinks were accidentally deleted, `remanage` automatically recreates them:

```bash
# Symlink accidentally deleted
rm ~/.vim/.vimrc

# Check status
dot doctor
# ✗ Errors detected

# Recreate missing link
dot remanage dot-vim
# ✓ Remanaged 1 package

# Link restored
ls -la ~/.vim/.vimrc
# /home/user/.vim/.vimrc -> /home/user/dotfiles/dot-vim/dot-vimrc
```

Use `dot -nv remanage dot-vim` to see additions, repairs, retired links,
unchanged links and content hash updates. Editing a linked file updates its
content immediately. Refresh records the changed hash without replacing the
link. All selected packages are planned before any links change.

**Package Source Preservation**:

`remanage` preserves the original package type:
- **Adopted packages** retain a single link for a directory or the exact targets of individual files.
- **Managed packages**: Maintains individual file symlinks

This ensures adopted directories aren't converted to managed packages.

**Exit Codes**:
- `0`: Success, changes applied or no changes needed
- `1`: Error during operation

### sync

Reconcile this machine with the dotfiles repository.

**Synopsis**:
```bash
dot sync [options]
```

**Arguments**: None. `sync` always operates on every package recorded in the
manifest.

**Options**:
- `--push` commits the whole working tree, including untracked files, and pushes all pending commits.
- `--push --staged` commits only the index before pulling to preserve partial staging.
- `--require-healthy` exits with an error before publication if packages are missing or unhealthy.

All global options also apply.

**Description**:

`sync` is the single verb for multi-machine work. It replaces the manual
`git pull` plus `dot remanage` sequence, and it covers the direction that
sequence misses: edits made through a symlink land in the package directory
and leave the repository dirty, with nothing to surface them.

The package directory must be a git repository. `sync` runs the system `git`
executable, so it uses your existing remotes, credentials, and hooks.

**Workflow**:
1. Runs `git pull --rebase --autostash` in the package directory and reports
   the commits gained
2. Remanages every manifest package that still exists in the package
   directory, so files added or removed upstream are linked or unlinked on
   this machine. A package deleted upstream is reported, not remanaged, and
   does not stop the rest of the run
3. Prints a health summary: how many packages are healthy out of the total
4. Lists uncommitted local changes grouped by package, or prints nothing extra
   when the tree is clean
5. With `--push`, publishes pending commits even on a clean tree. Unless
   `--staged` was used, it commits all remaining changes first.

**Commit Message Format**:

`--push` stages all changes and commits them with:

```
sync: <short-hostname> local edits (<packages>)
```

For example, `sync: zeus local edits (dot-vim, dot-zsh)`. Commit hooks run
normally; `sync` never passes `--no-verify`.

**Examples**:

```bash
# Pull, relink, and report local state
dot sync

# Same, then commit and push local edits
dot sync --push

# Preview without touching git
dot --dry-run sync

# Sync a repository that is not the current directory
dot --dir ~/dotfiles sync
```

**Sample Output**:

```text
✓ Pulled 2 commits
  • 86de286 feat(vim): add solarized colors
  • 1c4b9f2 fix(zsh): correct PATH order
✓ Remanaged 3 packages
ℹ Packages: 3/3 healthy
⚠ Uncommitted changes in /home/user/dotfiles
  dot-vim
     M dot-vim/dot-vimrc
  Run 'dot sync --push' to commit and push, or commit manually.
```

**Rebase Conflicts**:

Inspect `git status` and resolve the listed paths. Stage each resolution
and run `git rebase --continue` until the rebase finishes, or cancel with
`git rebase --abort`. If Git stopped while restoring local edits after a
completed rebase, inspect the retained stash and resolve any unmerged
paths. Retry sync only when Git has finished.

**Error Handling**:

Common errors and solutions:

- **Package directory is not a git repository**: Point `--dir` at your
  dotfiles clone, or initialize one with `git init`
- **git executable not found**: Install git; `sync` shells out to the system
  binary
- For a rejected push, address the cause reported by Git and repeat the
  same push command. A pending commit can be pushed without another edit.
- **Package in the manifest missing from the package directory**: Another
  machine deleted the package. Run `dot unmanage PACKAGE` to remove its
  leftover links

**Exit Codes**:
- `0`: Success
- `1`: Error, including a rebase stopped by conflicts

**Related Commands**:
- `remanage`: Relink a specific package without touching git
- `status`: Inspect installation state without pulling
- `clone`: First-time setup on a new machine

### adopt

Move existing files or directories into a package and create symlinks.

**Synopsis**:
```bash
# Interactive mode (no arguments; requires a terminal)
dot adopt [options]

# Auto-naming mode (exactly one file or directory)
dot adopt [options] FILE|DIRECTORY

# Explicit package mode (two or more arguments)
dot adopt [options] PACKAGE FILE|DIRECTORY [FILE|DIRECTORY...]
```

**Arguments**:
- `FILE|DIRECTORY`: Path to file or directory to adopt
- `PACKAGE`: Package name, required whenever more than one path is given

**Options**:
- `--scan-dirs DIR,...`: Additional directories to scan (interactive mode only)
- `--exclude-dirs DIR,...`: Directories to skip during discovery (interactive mode only)
- `--max-size SIZE`: Largest file to offer for adoption (interactive mode only); default `10M`
- All global options

**Interactive Mode**: run `dot adopt` with no arguments to discover and select
dotfiles interactively. This requires a terminal; in a pipe or script it exits
with an error directing you to the argument forms.

**Modes**:

#### Auto-Naming Mode
Exactly one argument; the package name is derived from the path:
```bash
dot adopt .vimrc      # Creates package: dot-vimrc
dot adopt .vim        # Creates package: dot-vim
dot adopt .config     # Creates config-files
dot adopt .dot        # Creates dot-files
```

Dot reserves `dot`, `.dot` and `dot-config`. Automatic naming also uses
`config-files` for a path named `dot-config` and `dot-files` for `dot`.
Interactive suggestions are editable and may be shorter than the automatic
name for a single path. For example, the picker suggests `vim` for `.vimrc`.

#### Multiple Files

With two or more arguments, the first is the package name and the rest
are paths. Name files explicitly to avoid including credentials or history.

```bash
dot adopt dot-git .gitconfig .gitignore
dot adopt dot-zsh .zshrc .zprofile
```

Without a leading package name, `dot adopt .git*` treats the first expanded
file as the package name. There is no common-prefix derivation.

#### Explicit Package Mode
Specify package name explicitly:
```bash
dot adopt dot-vim .vimrc .vim/      # Package: dot-vim
dot adopt configs .config/ .local/  # Package: configs
```

#### Path Resolution

File paths are resolved based on the following rules:

1. **Absolute paths** (`/etc/config`, `~/file`): Used as-is
2. **Explicit relative paths** (`./file`, `../dir`): Resolved from current working directory
3. **Bare paths** (`file`, `.config/nvim`): Resolved from target directory (default: `$HOME`)

**Examples:**

```bash
# From ~/.config directory:
cd ~/.config
dot adopt ado-cli ./ado-cli        # Adopts ~/.config/ado-cli (from pwd)
dot adopt fish .config/fish        # Adopts $HOME/.config/fish (from target)

# Using explicit pwd paths:
cd ~/.config
dot adopt nvim ./nvim              # Adopts ~/.config/nvim
dot adopt configs ./fish ./nvim    # Adopts multiple from pwd

# Backward compatible - bare paths from target:
cd /tmp
dot adopt .vimrc                   # Adopts $HOME/.vimrc (not /tmp/.vimrc)
```

All selected files must resolve inside the target. Dot rejects overlapping
selections, paths through symlinked parents and standalone relative symlinks
whose destination would change after moving them. Adopt the referenced file
instead. Choose a separate package if the destination already contains
ordinary files. Adding adoption metadata would change their placement on
other machines.
Dot validates all selected groups before moving files.

#### Layout and portability

When you adopt one directory, its contents become the package root. The
original directory becomes a single link. Its children keep their exact
names, including hidden entries, and their permission bits. Adopting
individual files encodes a leading dot as `dot-` in each path component and
keeps the original target path for each file.

| Command | Package path | Original target |
|---------|--------------|-----------------|
| `dot adopt .vimrc` | `dot-vimrc/dot-vimrc` | `~/.vimrc` |
| `dot adopt editor .config/nvim/init.vim` | `editor/dot-config/nvim/init.vim` | `~/.config/nvim/init.vim` |
| `dot adopt nvim .config/nvim` | `nvim/` | `~/.config/nvim` |

**Commit the layout file with the package.** Dot stores relative paths in
`PACKAGE/.dot-adopt.json`. A directory linked as a whole uses a sibling file
named `.dot-adopt-PACKAGE.json`, such as `.dot-adopt-nvim.json`, so the file
stays outside the live directory. A fresh install reads this mapping without
needing the first machine's manifest.

After a normal `unmanage`, adopting an identical restored file again reuses
the package copy. If the contents or permissions differ, dot keeps both
copies and asks you to compare them or choose another package.

**Exit Codes**:
- `0`: Success
- `1`: Error during operation

## Query Commands

Use `dot list` for an inventory, `dot status` for individual links and
`dot doctor` to investigate a problem. All three inspect the installation
selected by `--dir` and `--target`.

| Option | Values | Default setting |
| --- | --- | --- |
| `-f, --format` | `text`, `table`, `json`, `yaml` | `output.format`, initially `text` |
| `--color` | `auto`, `always`, `never` | `output.color`, initially `auto` |

Explicit flags override saved settings. Either `--no-color` or a nonempty
`NO_COLOR` disables color even with `--color always`. JSON and YAML contain
no terminal styling or onboarding advice.

Use `--quiet` to suppress healthy text and table reports. Problems and
structured reports remain visible. Use `--batch` to avoid prompts and paging.
In an empty installation the regular text report names the source directory
and suggests a preview command.

### status

```bash
dot status [options] [PACKAGE...]
dot status
dot status 'dev box' vim
dot status --format json vim missing
```

With no names, status reports every installed package. With names, it
preserves the first occurrence of each request. If a name is missing,
status still reports the installed packages and exits with code `1`.
Human output lists the missing names once. JSON and YAML include a
`not_found` array when needed.

The paths are relative to the target directory. Text includes the first five
paths from each sorted file list and any additional paths with problems.
For example, removing the first link from a two-file installation produces
this report.

```text
dev box
  Links: 2
  Installed: just now
  Files:
    dev box/a  [broken_link] Link does not exist
    dev box/b
```

A successful query exits with code `0` even if a recorded link is broken.
Use `dot doctor` when a script needs an exit code based on health.

### doctor

```bash
dot doctor [options]
dot doctor --scan-mode off
dot doctor --mode deep --scan-mode deep --max-depth 5 --detailed
dot doctor --format json
```

`--mode` selects the diagnostic checks. The default `fast` checks manifest
consistency and managed links. `deep` also checks platform compatibility.
The settings `doctor.check_manifest` and `doctor.check_broken_links` can
disable the corresponding checks.

`--scan-mode` independently controls the search for unmanaged symlinks,
also called orphans. An unmanaged link can be valid, for example when
another tool created it. An unmanaged link with a missing destination is
an error.

| Scan mode | Coverage |
| --- | --- |
| `off` | Skip the orphan search. Managed link checks can still run. |
| `scoped` | With tracked links, check the target root and the directories leading to those links, up to three levels deep. This is the default. |
| `deep` | Start from the target directory. Use this to find links even when the manifest has no packages. |

`doctor.check_orphaned: false` turns off the default search. An explicit
`--scan-mode` overrides that setting. Only a deep orphan scan uses
`--max-depth`. Zero selects the default depth of 10. Negative values are
invalid. Both searches skip common cache and dependency directories.
Single names such as `node_modules` apply at any depth. Paths such as
`.local/share` apply relative to the selected target.
`--detailed` shows the checks, coverage, skipped directories and individual
suggestions. For doctor, `--format table` is an alias for text.

A normal report for a healthy package with two links looks like this.

```text
✓ Healthy
  • 2 total links (2 managed, 0 broken, 0 orphaned)
  No issues found
Orphan scan: scoped (target root and parents of tracked links, depth 3)
```

#### Repairing a link

Review the suggested command before running it. A missing managed link
can be restored with `dot remanage` after confirming its source exists.
If a different link or a regular file occupies the path, inspect it and
move it aside first. When a link already points into the source repository,
doctor checks the management plan before suggesting `dot manage` to
register it. The suggestions quote names containing spaces and retain
the inspected source and target.

```bash
dot remanage 'dev box' --dir /home/user/packages --target /home/user
```

#### Acknowledging links owned by other tools

```bash
dot doctor ignore .nix-profile --reason 'managed by nix'
dot doctor ignore --pattern 'Code/*'
dot doctor ignores
dot doctor unignore .nix-profile
dot doctor unignore --pattern 'Code/*'
dot doctor unignore --pattern 'target:*/.cargo/bin/*'
```

Pass exactly one symlink path or `--pattern`. A link path can be relative
to the target or absolute within it. An explicit ignore records the link's
current destination and optional reason. If the link changes, doctor shows
the old destination and reason so you can review it again.

Ordinary patterns match target-relative link names. Category rules use a
`target:` prefix and match the resolved destination. Copy the complete
quoted pattern from `dot doctor ignores` when removing a rule.
`--dry-run` previews either change without saving it.

#### Reviewing orphans together

```bash
dot doctor --format text --scan-mode deep --triage
dot --dry-run --batch doctor --format text --scan-mode deep --triage --auto-ignore
```

Triage requires text output and a scoped or deep scan. Choose `c` for
category review, `l` for one link at a time, `a` to propose rules for
high-confidence categories, or `q` to discard your decisions. In a
category, choose `i` to ignore the group, `r` to review its links, or
`s` to skip it. For an uncategorized group, `i` asks for a pattern.

In a link review, uppercase and lowercase actions differ.

| Key | Action |
| --- | --- |
| `i` | Ignore this link at its current destination. |
| `p` | Enter a custom pattern. |
| `P` | Use the suggested destination pattern for a recognized link. |
| `c` | Propose every rule in the recognized category. |
| `a` | Choose a package for adoption. |
| `A` | Choose whether to ignore, adopt or skip the remaining links in this review. |
| `s` | Leave this link outstanding. |
| `q` | Cancel the review. |

Enter accepts the displayed default. At the final save prompt, Enter
accepts the proposed changes. Declining or losing input before approval
discards them, including pending adoptions. `--auto-ignore` requires
`--triage` and still asks before saving. A dry run shows the proposed
changes and skips the save prompt. For batch triage, supply both
`--dry-run` and `--auto-ignore`.

After a save, doctor scans again to report how many links are now ignored
and how many remain outstanding. A preview, cancellation or skip leaves
the unresolved findings in the health result.

| Exit code | Health result |
| --- | --- |
| `0` | No warnings or errors in the checks performed. |
| `1` | Warnings remain, such as unmanaged links. |
| `2` | Errors remain, such as missing or misdirected links. |

### list

```bash
dot list [options]
dot list --show-target
dot list --sort links --format table
dot list --sort date
dot list --format json | jq -r '.packages[].name'
```

`--sort` accepts `name` for alphabetical order, `links` for the greatest
link count first, or `date` for the newest installations first. The
default comes from `packages.sort_by`, initially `name`. Use
`--show-target` to include the target directory in plain text. The
table view includes the source, target and manifest paths. Set
`output.table_style` to `simple` for a borderless table.

```text
Packages: 1 package in /home/user/packages

✓  dev box  (2 links)  installed just now

1 healthy
```

A check mark means the managed links passed validation. A cross identifies
a problem such as a missing link, a broken destination or an unexpected
file. For links with a recorded source path, redirecting a link to another
file in the same package also counts as a wrong target. The report shows
the expected and actual destinations.

Both `list` and `status` return a `packages` array inside a JSON or YAML
object. Each entry includes `name`, `source`, `installed_at`, `link_count`,
`links` and `is_healthy`. For a recovered installation with an unknown
original date, check `recovered` before using the timestamp. Text labels
the date as unknown. Unhealthy packages include an `issue_type` summary
and `link_issues` with individual paths and messages. Redirected links
include `expected` and `actual` when the source path is known.

```bash
dot list --format json | jq '.packages[] | .link_issues[]?'
```

Listing packages exits with `0` on success and `1` on a query error.

## Utility Commands

### version

Version information is available through the root flag only; there is no
`version` subcommand.

**Synopsis**:
```bash
dot --version
```

**Example Output**:
```
dot version 0.6.5 (commit: a1b2c3d4, built: 2026-07-27)
```

Source builds without release metadata report
`dot version unknown (built from source)`.

### help

Display help information.

**Synopsis**:
```bash
dot help [COMMAND]
```

**Arguments**:
- `COMMAND` (optional): Show help for specific command

**Examples**:
```bash
# General help
dot help

# Command-specific help
dot help manage
dot help status

# Alternative using flag
dot --help
dot manage --help
```

### completion

Generate shell completion script.

**Synopsis**:
```bash
dot completion SHELL
```

**Arguments**:
- `SHELL`: Shell type (`bash`, `zsh`, `fish`, `powershell`)

**Examples**:
```bash
# Bash
dot completion bash > /etc/bash_completion.d/dot

# Zsh
dot completion zsh > "${fpath[1]}/_dot"

# Fish
dot completion fish > ~/.config/fish/completions/dot.fish

# PowerShell
dot completion powershell > dot.ps1
```

## Exit Codes

| Code | Meaning | Description |
|------|---------|-------------|
| 0 | Success | Operation completed successfully |
| 1 | Error | Any failure: invalid arguments, conflicts, permissions, missing package |
| 2 | Doctor errors | `dot doctor` only: errors detected |
| 130 | Interrupted | Ctrl+C canceled the command |

`dot doctor` returns 0 for a healthy installation, 1 for warnings and 2 for
errors. Other commands return 0 on success or 1 on failure and report
the reason on stderr. A single interrupt cancels a waiting prompt and
returns 130. During an operation, allow cleanup to finish. A second
interrupt can force exit before rollback completes.

**Usage in Scripts**:
```bash
#!/bin/bash

if ! dot manage dot-vim; then
    echo "manage failed; see stderr for the reason" >&2
    exit 1
fi

dot doctor
case $? in
    0) echo "healthy" ;;
    1) echo "warnings" ;;
    2) echo "errors" ;;
esac
```

## Command Patterns

### Dry Run Pattern

Preview before applying:

```bash
# Always preview first
dot --dry-run manage dot-vim

# Review output, then apply
dot manage dot-vim
```

### Verbose Debugging Pattern

Debug issues with verbose output:

```bash
# Increase verbosity to see details
dot -vvv manage dot-vim

# Or use with doctor
dot -vv doctor
```

### Scripting Pattern

Keep routine messages quiet and extract errors from the diagnostic stream.

```bash
#!/bin/bash

if dot --batch --quiet --log-json manage dot-vim 2>diagnostics.jsonl; then
    echo "Success"
else
    jq -r 'select(.level == "ERROR") | .msg' diagnostics.jsonl >&2
    exit 1
fi
```

### Batch Operations Pattern

Manage multiple packages from list:

```bash
# From file
# Bash 4 or later, one package name per line
mapfile -t packages < packages.txt
dot manage -- "${packages[@]}"

# From array
packages=(dot-vim dot-zsh dot-tmux dot-git)
dot manage "${packages[@]}"

# With error checking
for pkg in dot-vim dot-zsh dot-tmux; do
    if ! dot manage "$pkg"; then
        echo "Failed to manage: $pkg"
    fi
done
```

## Command Aliases

The only built-in aliases are `cfg` for `config` and `show`/`ls` for
`config list`. Shell aliases are otherwise recommended:

```bash
# Common aliases
alias dot-manage='dot manage'
alias dot-unmanage='dot unmanage'
alias dot-remanage='dot remanage'
alias dot-status='dot status'
alias dot-list='dot list'
alias dot-doctor='dot doctor'

# With default options
alias dot-dry='dot --dry-run'
alias dot-verbose='dot -vv'
```

Add to `~/.bashrc`, `~/.zshrc`, or equivalent.

## Next Steps

- [Common Workflows](06-workflows.md): See commands in real-world scenarios
- [Advanced Features](07-advanced.md): Deep dive into options and features
- [Troubleshooting Guide](08-troubleshooting.md): Solve common issues

## Navigation

**[↑ Back to Main README](../../README.md)** | [User Guide Index](index.md) | [Documentation Index](../README.md)
