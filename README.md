<div align="center">

# Git Workspace Manager

**Your local Git repositories, in one terminal.**

Check branches and uncommitted changes, fetch updates, and manage worktrees across your projects.

Built with **Go** and **Bubble Tea** · **CLI + TUI** · **MIT license**

[Quick start](#quick-start) · [Dashboard](#dashboard) · [Repository commands](#repository-commands) · [Worktrees](#worktrees) · [Configuration](#configuration)

</div>

---

`gwm` gives you a shared view of the repositories you work on. Open the keyboard dashboard for an interactive session, or use plain tables and JSON output in your scripts.

| Workflow | What you can do |
| --- | --- |
| **Find repositories** | Discover projects recursively, including linked worktrees and submodules. |
| **Review changes** | See the active branch, staged and modified files, conflicts, untracked files, and stash counts. |
| **Check tracking status** | Compare local commits with the last fetched upstream tracking ref. |
| **Navigate your workspace** | Search by name, path, or branch; filter changed or unavailable repositories. |
| **Fetch updates** | Fetch one repository or the whole registered workspace without merging or checking out branches. |
| **Manage worktrees** | List, create, register, and remove worktrees through explicit commands. |
| **Use scripts** | Export discovery, repository status, fetch results, and worktree lists as JSON. |

## Quick start

You need **Go 1.26 or later** and **Git** available on your `PATH`. Run these commands from the project directory:

```sh
# Build the application.
go build -buildvcs=false -trimpath -o bin/gwm ./cmd/gwm

# Replace ~/Projects with the folder containing your repositories.
./bin/gwm add ~/Projects --recursive

# Open the dashboard.
./bin/gwm
```

<details>
<summary><strong>Windows PowerShell</strong></summary>

```powershell
go build -buildvcs=false -trimpath -o bin/gwm.exe ./cmd/gwm
.\bin\gwm.exe add "$HOME\Projects" --recursive
.\bin\gwm.exe
```

Replace `$HOME\Projects` with your repository folder.

</details>

To make `gwm` available outside the project directory, install it from source:

```sh
go install -buildvcs=false ./cmd/gwm
```

Ensure your Go binary directory is on `PATH`. The examples below use the installed `gwm` command; you can also use `./bin/gwm`, or `.\bin\gwm.exe` on Windows.

With no subcommand, `gwm` opens the dashboard when both input and output are interactive terminals. When output is redirected to a file or pipe, it prints a status table instead. Run `gwm --help` for the command list.

## Dashboard

The dashboard combines a repository table with a selected-repository summary. Open full details to inspect a path, commit, upstream, change counts, or error message.

| Key | Action |
| --- | --- |
| `↑` / `↓` or `k` / `j` | Select a repository. |
| `Tab` / `Shift+Tab` | Select the next or previous repository. |
| `Home` / `End` | Jump to the first or last repository. |
| `Page Up` / `Page Down` | Move one page. |
| `/` | Search by repository name, path, or branch. |
| `Enter` while searching | Apply the search. |
| `d` | Toggle the changed-or-unavailable repository filter. |
| `r` | Refresh local status. |
| `f` | Fetch the selected repository, then refresh its status. |
| `Enter` | Open or close full repository details. |
| `?` | Open keyboard help. |
| `Esc` | Close help or details, or clear the search. |
| `q` / `Ctrl+C` | Quit. Use `Ctrl+C` while typing a search. |

Arrow keys and Page Up/Down scroll the details and help views. Narrow terminals show fewer table columns; full paths remain available in the detail view.

The interface follows your terminal colors and marks the selected repository with `>`. Set `NO_COLOR=1` to disable additional styling.

Status is read locally. Refresh and fetch run when requested, with loading and error feedback. There is no automatic fetch or background polling; refresh and fetch actions are disabled while a fetch is running.

## Repository commands

Register individual repositories or discover a whole project folder:

```sh
# Register specific repositories.
gwm add ~/Projects/backend ~/Projects/frontend

# Discover and register repositories up to four levels deep.
gwm add ~/Projects --recursive --depth 4

# Discover repositories without changing the registry.
gwm scan ~/Projects --depth 4

# List registered repository paths.
gwm list

# Unregister a repository while keeping its files on disk.
gwm remove backend
```

Commands that accept `REPO` can use a path or a unique registered folder name. If two registered repositories share the same folder name, use the full path.

Discovery counts the starting directory as depth `0`. It skips dependency and metadata directories such as `node_modules`, `vendor`, `.venv`, and `.git`, recognizes `.git` files in linked worktrees and submodules, and does not follow directory symlinks inside the search tree.

### Read repository status

```sh
gwm status
gwm status backend --dirty
gwm status --filter api --sort state
gwm status --json > workspace.json
```

`--dirty` includes changed, conflicted, and unavailable repositories. `--filter` searches names, paths, and branches without case sensitivity. Sort by `name`, `path`, or `state` with `--sort`.

| Column | Meaning |
| --- | --- |
| `BRANCH` | Active branch. `(new)` means no commits yet; `detached@…` identifies a detached HEAD. |
| `STATE` | `clean`, `changed`, `conflict`, or `error`. |
| `AHEAD/BEHIND` | `+N/-N` against the upstream tracking ref. `-` means no upstream; `gone` means its tracking ref is missing. |
| `CHANGES` | `S`: staged · `M`: modified · `?`: untracked · `!`: conflicted paths. |
| `STASH` | Number of stash entries, including the stash shared by linked worktrees. |

Change counts describe paths, not lines. A file can count as both staged and modified; conflicts are counted separately.

**Ahead/behind uses local remote-tracking refs.** Fetch to update those refs before checking the latest remote state.

### Fetch updates

```sh
# Fetch one repository.
gwm fetch backend

# Fetch every registered repository.
gwm fetch --all

# Limit concurrency and export per-repository results.
gwm --jobs 4 --timeout 30s fetch --all --json
```

Fetch runs `git fetch --all --no-recurse-submodules`. It updates remote-tracking refs without merging or checking out branches. Repository and global Git configuration still apply, including any configured pruning behavior.

<details>
<summary><strong>Authentication and Git environment</strong></summary>

Use credentials already available through Git credential helpers or an SSH agent. Credential and SSH prompts are disabled, and SSH hosts must already be present in `known_hosts`.

Inherited `GIT_*` environment variables are ignored so they cannot redirect the repository, working tree, or index. Repository and machine Git configuration still apply.

</details>

### JSON output and exit codes

```sh
gwm scan ~/Projects --json
gwm list --json
gwm status --json
gwm fetch --all --json
gwm worktree list backend --json
```

JSON output goes to stdout; diagnostic messages go to stderr. Status and fetch output retain per-repository errors, so scripts can inspect partial results even when the command exits unsuccessfully.

| Exit code | Meaning |
| --- | --- |
| `0` | Command completed successfully. |
| `1` | An operation failed, including status or fetch failures for individual repositories. |
| `2` | Invalid global options. |

Repository names, paths, and Git messages are escaped for terminal display. JSON preserves the original values using JSON escaping.

## Worktrees

Use a separate working directory to review or develop another branch alongside your current checkout:

```sh
# Inspect the repository's worktrees.
gwm worktree list backend

# Create a branch and add its worktree to the workspace dashboard.
gwm worktree add backend ~/Projects/backend-fix fix/login --new --register

# Create a worktree for an existing local branch.
gwm worktree add backend ~/Projects/backend-review review

# Remove a worktree directory and unregister it if it was registered.
gwm worktree remove backend ~/Projects/backend-review
```

Removing a worktree keeps its branch. Worktrees created without `--register` can be added to the dashboard later with `gwm add PATH`.

<details>
<summary><strong>Worktree removal checks</strong></summary>

Removal is refused for:

- The main worktree or a locked worktree.
- Worktrees with local changes or untracked files.
- Worktrees containing ignored files or directories, such as `.env`.
- Worktrees with `assume-unchanged` or `skip-worktree` index flags, including sparse checkouts, where Git may overlook local edits.

Move ignored files you want to keep outside the worktree. Clear index flags or disable sparse checkout, then inspect local changes before retrying. There is no force-removal option.

If creation succeeds but registration fails, the error reports that the worktree already exists. Register it with `gwm add PATH` after resolving the registry issue.

</details>

## Configuration

Each workspace is a JSON registry of repository paths. Use separate config files to keep different project groups:

```sh
gwm --config ./work.json add ~/Projects/work --recursive
gwm --config ./work.json status
```

Alternatively, set `GWM_CONFIG` for subsequent commands:

```sh
export GWM_CONFIG="$HOME/workspace.json"
gwm list
```

Config selection follows this order: **`--config` → `GWM_CONFIG` → platform default**.

| Platform | Default location |
| --- | --- |
| Linux | `$XDG_CONFIG_HOME/git-workspace-manager/config.json`, or `~/.config/git-workspace-manager/config.json` when unset. |
| macOS | `~/Library/Application Support/git-workspace-manager/config.json` |
| Windows | `%AppData%\git-workspace-manager\config.json` |

### Global options

Place global options **before** the subcommand. Subcommand options may appear after repository paths.

```sh
gwm --config ./work.json --jobs 4 --timeout 30s status --dirty
```

| Option | Default | Purpose |
| --- | --- | --- |
| `--config FILE` | Platform default, or `GWM_CONFIG` | Select a workspace registry. |
| `--jobs N` | `8` | Run operations for up to `N` repositories concurrently; accepts `1` through `64`. |
| `--timeout DURATION` | `15s` | Set the time limit for each repository operation or discovery root. |

Each Git subprocess also has a 30-second limit. A longer operation timeout can cover multiple subprocesses; it does not extend that individual limit. Discovery timeouts return any results already found alongside an error.

<details>
<summary><strong>Registry format and storage behavior</strong></summary>

```json
{
  "version": 1,
  "repositories": []
}
```

Paths are stored as absolute paths, sorted, and deduplicated. Repositories that have moved or been deleted remain registered and appear as errors until removed with `gwm remove`.

Writes use a temporary file, rename, and a lock to coordinate concurrent updates. Valid config symlinks update their target and share the target's lock. Restore a dangling symlink's target before writing.

If a process exits while holding the lock, confirm that no `gwm` process is writing before manually removing the corresponding `.lock` file. File replacement is atomic on Unix; rename guarantees depend on the platform and filesystem.

</details>

## Development

```sh
go test ./...
go test -race ./...
go vet ./...
make build
```

Tests create temporary Git repositories and local bare remotes. Once Go dependencies are available, they need no GitHub account or network access.

```text
cmd/gwm/             Application entry point
internal/app/        CLI commands and multi-repository operations
internal/dashboard/  Terminal model, rendering, and keyboard input
internal/gitexec/    Git execution, discovery, status, and worktrees
internal/present/    Status formatting and terminal text escaping
internal/workspace/  JSON registry and coordinated writes
```

### Platform checks

| Platform | Verification |
| --- | --- |
| Linux | Built and exercised locally with Go 1.26.8 and Git 2.56.1, including interactive terminal checks. |
| Windows amd64 | Cross-compiled; runtime tests are configured in CI. |
| macOS arm64 | Cross-compiled; runtime tests are configured in CI. |

The [CI workflow](.github/workflows/ci.yml) is configured to run vet, race tests, and a build on Linux, macOS, and Windows.

## License

Released under the [MIT License](LICENSE).
