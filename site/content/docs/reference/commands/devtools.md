---
title: "Developer tools"
description: "Reference for leapmux setup, completion, and skill commands."
type: docs
weight: 9
---

<!-- The command tree generates this page. Do not edit it by hand: change the command, then run
     go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden
     in backend/. -->

Use these commands on this computer or on a Worker you own. Local setup does not require a Hub login. For a walkthrough of setting up CLI commands, shell completion, and Agent Skills, see [Set up developer tools](/docs/using/cli-guide/#set-up-developer-tools). For output options, see [Shared CLI flags](/docs/reference/commands/#flags-of-every-command).

## Common arguments and flags

These selectors and flags repeat across commands on this page.

| Selector / Flag | Description |
|---|---|
| `--dry-run` | preview changes without writing any files or settings |
| `--target string` | skill root ID, auto to discover installed roots, or dir:&lt;path&gt; locally (repeat for multiple roots) (repeatable) |
| `--scope string` | local install scope: user (home directory) or project (current working directory) (one of: user, project; default: user) |
| `--worker string` | the Worker to inspect or manage skills on: an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self"; omit for local machine |

## `leapmux setup`

Set up LeapMux developer tools (CLI commands, shell completion, and Agent Skills) on this computer or on Workers you own.

Omit the capability argument to configure both Terminal (CLI + shell completion) and Coding agents (Agent Skills), or pass "terminal" or "agents" to configure one capability.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux setup [capability] [flags]
```

| Argument | Description |
|---|---|
| `[capability]` | optional capability to configure: "terminal" or "agents" (omit for both) |

| Flag | Description |
|---|---|
| `--worker string` | target a Worker by ID, unique prefix, "name:&lt;name&gt;", or "self"; repeat for multiple Workers (repeatable) |
| `--all-workers` | target all online Workers owned by this account |
| `--off` | turn off the selected developer tools and remove LeapMux-managed files |
| `--yes` | apply changes without prompting |
| `--force` | back up and replace conflicting CLI links or edited skills, re-add removed shell lines, or force-remove edited skills with `--off` |

_Common: `--dry-run` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# Interactively set up CLI commands, shell completion, and Agent Skills on this computer.
leapmux setup

# Install the CLI and shell completion without prompting.
leapmux setup terminal --yes

# Turn off Agent Skills on this computer.
leapmux setup agents --off --yes

# Preview developer tools setup on a remote Worker.
leapmux setup --worker name:build-box --dry-run
```

### `leapmux setup status`

Show developer tools status on this computer or Workers.

_Does not support `-q` / `--quiet`._

```text
leapmux setup status [flags]
```

| Flag | Description |
|---|---|
| `--worker string` | target a Worker by ID, unique prefix, "name:&lt;name&gt;", or "self"; repeat for multiple Workers (repeatable) |
| `--all-workers` | inspect all Workers owned by this account |

```sh
leapmux setup status

# Inspect developer tools across all Workers owned by this account.
leapmux setup status --all-workers
```

## `leapmux completion`

{{< tip-of-the-day >}}
Enable Terminal in Preferences → Developer tools (or run `leapmux completion <shell>`) to autocomplete commands and live tab IDs.
{{< /tip-of-the-day >}}

Print the completion script for Bash, zsh, fish, PowerShell, Elvish, or Nushell. It completes commands, flags, and the IDs of your tabs, agents, workspaces, and Workers.

_Does not support `-q` / `--quiet`._

```text
leapmux completion <shell> [flags]
```

```sh
# Load completion into the current zsh.
source <(leapmux completion zsh)

# Print the Bash completion script.
leapmux completion bash

# Load completion into the current Elvish shell.
eval (leapmux completion elvish | slurp)

# Print the Nushell completion script.
leapmux completion nushell
```

## `leapmux skill`

Inspect and install LeapMux agent skills locally or on a Worker.

Aliases: `skills`.

### `leapmux skill list`

List bundled LeapMux agent skills and their install state.

_Aliases: `ls`._

```text
leapmux skill list [flags]
```

_Common: `--target`, `--scope`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux skill list

# Check installed skill state on a remote Worker.
leapmux skill list --worker name:build-box

# Inspect project-scoped skills in the current repository.
leapmux skill list --scope project
```

### `leapmux skill show`

Print SKILL.md or companion reference documents for a bundled skill.

```text
leapmux skill show <skill> [flags]
```

| Argument | Description |
|---|---|
| `<skill>` | bundled skill name (see `leapmux skill list`) |

| Flag | Description |
|---|---|
| `--references` | list companion reference names bundled with this skill |
| `--reference string` | print one companion reference document instead of SKILL.md |

```sh
leapmux skill show leapmux
leapmux skill show leapmux-review

# List companion reference documents for a skill.
leapmux skill show leapmux-review --references

# Print one companion reference document.
leapmux skill show leapmux-review --reference review-schemas
```

### `leapmux skill status`

Show installed vs. bundled skill state and Worker auto-sync status.

```text
leapmux skill status [flags]
```

_Common: `--target`, `--scope`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux skill status
leapmux skill status --worker name:build-box --json
```

### `leapmux skill diff`

Show unified diffs between installed skills and the bundled catalog.

```text
leapmux skill diff [skill]... [flags]
```

| Argument | Description |
|---|---|
| `[skill]...` | bundled skill names to diff (omit to diff installed skills) |

| Flag | Description |
|---|---|
| `--all` | include every bundled skill, including uninstalled skills |

_Common: `--target`, `--scope`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# Show local edits or outdated files for installed skills.
leapmux skill diff

# Diff one bundled skill across auto-detected targets.
leapmux skill diff leapmux

# Diff every bundled skill in the current repository.
leapmux skill diff --all --scope project
```

### `leapmux skill install`

Install bundled LeapMux SKILL.md playbooks (plus companion references and Codex metadata) into standard coding-agent skill directories so agents (Claude Code, Codex, OpenCode, Gemini CLI, Antigravity, Cursor, and others) can invoke them directly.

For a user install, `--target` auto always includes ~/.agents/skills. It detects Claude's configuration directory (an absolute CLAUDE_CONFIG_DIR or ~/.claude) and installs under its skills subdirectory. It also detects existing Codex, Cursor, Gemini and Antigravity skill directories. Antigravity uses ~/.gemini/config/skills. Pass `--target` auto|agents|claude|codex|cursor|gemini|antigravity|dir:&lt;path&gt; or `--scope` project to target another location. A custom dir:&lt;path&gt; applies only to local installation. Pass `--worker` &lt;worker&gt; to enable and sync skills on a remote Worker over E2EE (with optional `--auto-sync` to keep them updated on Worker startup).

On standalone SSH, use `--dry-run` to preview. To write on a remote machine, select a persistently registered Worker.

Installing via the leapmux CLI always matches the installed binary offline; installing via "npx skills add leapmux/leapmux" tracks the main branch.

Locally edited or unmanaged skill files are never overwritten unless `--force` is passed.

_Aliases: `add` · Mutates state._

```text
leapmux skill install [skill]... [flags]
```

| Argument | Description |
|---|---|
| `[skill]...` | bundled skill names to install (or pass `--all`) |

| Flag | Description |
|---|---|
| `--all` | select every bundled skill |
| `--force` | overwrite locally modified or unmanaged skill files |
| `--auto-sync` | with `--worker`, keep enabled skills refreshed automatically on Worker startup |
| `--no-auto-sync` | with `--worker`, disable automatic skill refresh on Worker startup |

_Common: `--target`, `--scope`, `--worker`, `--dry-run` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# Install all bundled skills into auto-detected targets.
leapmux skill install --all

# Install specific skills into the current repo.
leapmux skill install leapmux leapmux-review --scope project

# Enable and auto-sync all skills on a remote Worker.
leapmux skill install --all --worker name:build-box --auto-sync
```

### `leapmux skill uninstall`

Remove LeapMux-managed agent skills locally or from a Worker.

On a Worker, specify skill names or `--all` to remove skills from its selected targets. To remove a target from startup updates and uninstall its enabled skill copies, specify `--target` alone. Other targets keep their selection.

On standalone SSH, use `--dry-run` to preview. To write on a remote machine, select a persistently registered Worker.

_Aliases: `rm`, `remove` · Mutates state._

```text
leapmux skill uninstall [skill]... [flags]
```

| Argument | Description |
|---|---|
| `[skill]...` | bundled skill names to remove (or pass `--all`) |

| Flag | Description |
|---|---|
| `--all` | select every bundled skill |
| `--force` | also remove locally modified or unmanaged skill files |
| `--no-auto-sync` | with `--worker`, disable automatic skill refresh on Worker startup |

_Common: `--target`, `--scope`, `--worker`, `--dry-run` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux skill uninstall leapmux-council
leapmux skill uninstall --all --worker name:build-box

# Stop updating the Claude target and remove its enabled skill copies.
leapmux skill uninstall --worker name:build-box --target claude
```
