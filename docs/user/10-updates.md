# Updates and Version Management

Use `dot upgrade --check-only` to compare your installed version with a GitHub
release. Use `dot config upgrade` separately to [migrate a configuration file](04-configuration.md#upgrading-configuration).

## Upgrade Command

```sh
dot --version
dot upgrade --check-only
dot --dry-run upgrade --yes
```

The check displays the installed version, the latest eligible release and its URL
when an update is available. A dry run can contact the release service to prepare
the plan. It never starts a package manager, even with `--yes`.

### Package Managers

Verify which package manager installed this copy of dot before running a command.
An available executable alone cannot establish which package owns it.
Package repositories may offer a different version from the GitHub release.

| `update.package_manager` | Command or action |
|---|---|
| `auto` (default) | Show the detected manager's command for manual review, or provide the release URL. |
| `manual` | Print the release URL for manual installation. |
| `brew` | `brew upgrade dot` |
| `apt` | `sudo apt-get install --only-upgrade -y dot` |
| `dnf` | `sudo dnf upgrade -y dot` |
| `yum` | `sudo yum upgrade -y dot` |
| `zypper` | `sudo zypper update -y dot` |
| `pacman` | Display `sudo pacman -Syu dot` for manual review only. |

**Pacman refreshes package databases and performs a full system upgrade.**
Dot never starts Pacman automatically. Other managers can update dependencies.
The commands beginning with `sudo` run with elevated privileges.

If Homebrew installed this copy, for example, configure it and preview the plan.

```sh
dot config set update.package_manager brew
dot config get update.package_manager --show-origin
dot --dry-run upgrade
```

For an explicitly selected package manager that supports installation,
`dot upgrade` shows the command and asks for confirmation. Answering no cancels
the installation. `--yes` skips dot's prompt. `--batch` requires `--yes` for
installation and leaves the child process without stdin. The package manager
may still require credentials or its own configuration.

```sh
dot upgrade
dot --version
```

A failed package manager returns an error. Check its diagnostics and verify
the installed version before retrying.

### Configuration

These are the update defaults in the [configuration reference](04-configuration.md#update).

```yaml
update:
  check_on_startup: true
  check_frequency: 24
  package_manager: auto
  repository: yaklabco/dot
  include_prerelease: false
```

Each field also accepts an environment override. For example, this command checks
for prereleases for one invocation.

```sh
env DOT_UPDATE_INCLUDE_PRERELEASE=true dot upgrade --check-only
```

Use `update.repository` in `owner/repo` form to select another GitHub release
source. The package manager still targets the package named `dot`. If you use
a fork, check that the package provides your intended build or choose `manual`.

## Startup Version Checking

Release builds can show a cached update notice on interactive stderr. A refresh
runs in the background when due. Local work can finish before a refresh completes.
A short command may exit before the result is saved. The first invocation with an
empty cache shows no notice. For an immediate answer, run `dot upgrade --check-only`.

Dot saves successful checks in `update-check.json` beside the user configuration.
The cache records the repository, prerelease preference, latest version and release
URL. A failed refresh leaves the last successful result in place.

Startup notices and refreshes are skipped for development builds, help, completions,
configuration commands, explicit upgrades, nonterminal diagnostics, JSON or YAML
queries, JSON logging, quiet mode, batch mode and dry runs.

### Check Frequency

| Value in `update.check_frequency` | Behavior |
|---|---|
| `24` | Refresh at most once per day after a successful check. |
| Positive integer | Wait that many hours between successful checks. |
| `0` | Attempt a refresh on every eligible invocation. |
| `-1` | Disable startup checks. |

Disable startup checks independently of manual checks.

```sh
dot config set update.check_on_startup false
dot upgrade --check-only
```

## Troubleshooting

- **Development build.** A build without a comparable release version cannot
  check for upgrades. Rebuild from source or install a published release.
- **No matching release.** Check `update.repository` and whether the repository
  publishes only prereleases. Inspect `update.include_prerelease`.
- **Offline or temporary service failure.** Check connectivity and proxy settings.
  Use `dot -v upgrade --check-only` for the underlying error. Configurable
  [network settings](04-configuration.md#network) include HTTP, connection and TLS timeouts.
- **Bad configuration or missing manager.** Use `dot config path` and
  `dot config get update.package_manager --show-origin` to identify the active
  value. Fix the invalid file or variable first. An unavailable explicitly
  selected manager produces an error and a manual download option.

## Navigation

**[Back to Main README](../../README.md)** | [User Guide Index](index.md) | [Documentation Index](../README.md)

