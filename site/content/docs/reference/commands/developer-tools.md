---
title: "Developer tools"
description: "Reference for leapmux setup, completion, and skill commands."
type: docs
weight: 9
---

<!-- The command tree generates this page. Do not edit it by hand: change the command, then run
     go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden
     in backend/. -->

Use these commands on this computer or on a Worker you own. Local setup does not require a Hub login. For a walkthrough of destination selection, shell startup files, and recovery, see [Set up developer tools](/docs/using/cli-guide/#set-up-developer-tools). For output options, see [Shared CLI flags](/docs/reference/commands/#flags-of-every-command).

## Common arguments and flags

These selectors and flags repeat across commands on this page.

| Selector / Flag | Description |
|---|---|
| `--worker string` | select a Worker by ID, unique prefix, name:&lt;name&gt;, or ssh:&lt;target&gt;; repeat for multiple Workers (repeatable) |
| `--this-computer` | include this computer alongside selected Workers |
| `--all-destinations` | include this computer and all authorized online Workers |
| `[shell]` | shell family; defaults to the installed default shell |
| `--shell string` | select a shell family; repeat for multiple shells (repeatable) |
| `--target string` | skill root ID, auto to discover installed roots, or dir:&lt;path&gt; locally (repeat for multiple roots) (repeatable) |
| `--scope string` | local install scope: user (home directory) or project (current working directory) (one of: user, project; default: user) |

## `leapmux setup`

Select, review, and install developer tools on this computer or Workers.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux setup [flags]
```

| Flag | Description |
|---|---|
| `--all` | select all applicable tool groups |
| `--path` | include installation of leapmux and lmx in the selected CLI directories |
| `--no-path` | skip command installation in this run |
| `--completion` | include completion for the selected shells |
| `--no-completion` | skip shell completion in this run and keep installed scripts |
| `--skills` | include Agent Skills in this run |
| `--no-skills` | skip Agent Skills in this run and keep installed copies |
| `--auto-sync` | refresh selected skills at Worker startup |
| `--no-auto-sync` | stop refreshing skills at Worker startup and keep installed copies |
| `--cli-dir string` | select a CLI directory (user or system) (repeatable) |
| `--shell string` | select a shell family (repeatable) |
| `--all-shells` | select every detected shell |
| `--target string` | select a skill directory by its ID from setup status (repeatable) |
| `--startup-file string` | enable the startup-file edit for a shell (repeatable) |
| `--no-startup-file string` | disable the startup-file edit for a shell (repeatable) |
| `--yes` | confirm the reviewed changes |
| `--dry-run` | preview without writing |

_Common: `--worker`, `--this-computer`, `--all-destinations` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux setup
leapmux setup --worker name:build-box --path --dry-run --json
```

### `leapmux setup status`

Inspect installed tools and outstanding recovery actions.

```text
leapmux setup status [flags]
```

_Common: `--worker`, `--this-computer`, `--all-destinations` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux setup status
```

### `leapmux setup repair`

Review a protected resource or replace an interrupted setup unit.

Select the destination shown by setup history. Use `--all-destinations` only when a saved dispatch identifies one of the selected destinations.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux setup repair [flags]
```

| Flag | Description |
|---|---|
| `--yes` | confirm the reviewed changes |
| `--dry-run` | preview without writing |
| `--resource string` | resource ID from setup status; repeat for one interrupted skill unit (repeatable) |
| `--revision string` | exact inspected revision for the corresponding `--resource` (repeatable) |
| `--decision string` | keep or backup-and-replace for the corresponding `--resource` (repeatable) |
| `--operation string` | previous operation ID from setup history |
| `--unit string` | unit ID from the receipt when several units need a fresh review |
| `--keep` | keep this version of the edited file |
| `--force` | back up and replace this version |

_Common: `--worker`, `--this-computer`, `--all-destinations` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux setup repair --resource "$resource_id" --revision "$revision" --keep --dry-run
leapmux setup repair --operation "$operation_id" --unit "$unit_id" --dry-run
```

### `leapmux setup history`

List outgoing dispatches and admitted setup operations.

_Does not support `-q` / `--quiet`._

```text
leapmux setup history [flags]
```

_Common: `--worker`, `--this-computer`, `--all-destinations` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux setup history
```

### `leapmux setup result`

Read the receipt for one destination operation.

Select the destination shown by setup history. Use `--all-destinations` only when a saved dispatch identifies one of the selected destinations.

_Does not support `-q` / `--quiet`._

```text
leapmux setup result <operation-id> [flags]
```

_Common: `--worker`, `--this-computer`, `--all-destinations` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux setup result e51319ed-31b0-44ae-9475-314c39b02c47
```

### `leapmux setup resume`

Continue an interrupted, approved operation.

Select the destination shown by setup history. Use `--all-destinations` only when a saved dispatch identifies one of the selected destinations.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux setup resume <operation-id> [flags]
```

| Flag | Description |
|---|---|
| `--yes` | confirm this recovery operation |

_Common: `--worker`, `--this-computer`, `--all-destinations` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux setup resume e51319ed-31b0-44ae-9475-314c39b02c47 --yes
```

### `leapmux setup retire`

Recover the receipt or prevent an unstarted operation from running.

Select the destination shown by setup history. Use `--all-destinations` only when a saved dispatch identifies one of the selected destinations.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux setup retire <operation-id> [flags]
```

| Flag | Description |
|---|---|
| `--yes` | confirm this recovery operation |

_Common: `--worker`, `--this-computer`, `--all-destinations` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux setup retire e51319ed-31b0-44ae-9475-314c39b02c47 --yes
```

### `leapmux setup verify`

Verify the selected shell or manual command step.

Select the destination shown by setup history. Use `--all-destinations` only when a saved dispatch identifies one of the selected destinations.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux setup verify [flags]
```

| Flag | Description |
|---|---|
| `--resource string` | resource ID from setup status or an operation receipt |
| `--operation string` | parent operation ID from the receipt |

_Common: `--worker`, `--this-computer`, `--all-destinations` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux setup verify --resource "$resource_id"
```

### `leapmux setup resolve-profile`

Confirm a shell profile path in this OS account.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux setup resolve-profile [flags]
```

| Flag | Description |
|---|---|
| `--shell string` | shell family |
| `--profile-path string` | absolute path reported by the interactive shell |
| `--profile-id string` | profile ID from setup status for the selected executable and scope |
| `--yes` | confirm the reported profile binding |

```sh
leapmux setup resolve-profile --shell powershell --profile-path $PROFILE.CurrentUserAllHosts
```

### `leapmux setup reconcile-local`

Review and reconcile an orphaned skill operation for this OS account.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux setup reconcile-local [flags]
```

| Flag | Description |
|---|---|
| `--unit string` | local unit ID to review |
| `--revision string` | exact local review revision to confirm |
| `--yes` | confirm keep-current reconciliation |

```sh
leapmux setup reconcile-local
```

## `leapmux completion`

Print the completion script for Bash, zsh, fish, PowerShell, Elvish, or Nushell. It completes commands, flags, and the IDs of your tabs, agents, workspaces, and Workers.

_Does not support `-q` / `--quiet`._

```text
leapmux completion <shell> [flags]
```

```sh
# Load completion into the current zsh.
source <(leapmux completion zsh)

# Install Bash completion for both leapmux and lmx.
leapmux completion install bash

# Load completion into the current Elvish shell.
eval (leapmux completion elvish | slurp)

# Preview the script and startup-file changes for Nushell.
leapmux completion install nushell --dry-run
```

### `leapmux completion status`

Inspect completion scripts and startup files.

_Does not support `-q` / `--quiet`._

```text
leapmux completion status [shell] [flags]
```

| Flag | Description |
|---|---|
| `--all-shells` | select every detected shell |

_Common: `[shell]`, `--worker`, `--this-computer`, `--all-destinations`, `--shell` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux completion status zsh
```

### `leapmux completion install`

Review and install shell completion.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux completion install [shell] [flags]
```

| Flag | Description |
|---|---|
| `--all-shells` | select every detected shell |
| `--yes` | confirm the reviewed changes |
| `--dry-run` | preview without writing |
| `--startup-file string` | enable startup edits for a shell (repeatable) |
| `--no-startup-file string` | omit startup edits for a shell (repeatable) |

_Common: `[shell]`, `--worker`, `--this-computer`, `--all-destinations`, `--shell` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux completion install zsh
```

### `leapmux completion uninstall`

Review and remove owned completion files.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux completion uninstall [shell] [flags]
```

| Flag | Description |
|---|---|
| `--all-shells` | select every detected shell |
| `--yes` | confirm the reviewed changes |
| `--dry-run` | preview without writing |
| `--startup-file string` | enable startup edits for a shell (repeatable) |
| `--no-startup-file string` | omit startup edits for a shell (repeatable) |

_Common: `[shell]`, `--worker`, `--this-computer`, `--all-destinations`, `--shell` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux completion uninstall zsh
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

| Flag | Description |
|---|---|
| `--worker string` | the Worker to inspect or manage skills on: an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self"; omit for local machine |

_Common: `--target`, `--scope` (see [common arguments and flags](#common-arguments-and-flags))._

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

| Flag | Description |
|---|---|
| `--worker string` | the Worker to inspect or manage skills on: an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self"; omit for local machine |

_Common: `--target`, `--scope` (see [common arguments and flags](#common-arguments-and-flags))._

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
| `--worker string` | the Worker to inspect or manage skills on: an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self"; omit for local machine |
| `--all` | include every bundled skill, including uninstalled skills |

_Common: `--target`, `--scope` (see [common arguments and flags](#common-arguments-and-flags))._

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
| `--worker string` | the Worker to inspect or manage skills on: an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self"; omit for local machine |
| `--all` | select every bundled skill |
| `--dry-run` | preview changes without writing any files or settings |
| `--force` | overwrite locally modified or unmanaged skill files |
| `--auto-sync` | with `--worker`, keep enabled skills refreshed automatically on Worker startup |
| `--no-auto-sync` | with `--worker`, disable automatic skill refresh on Worker startup |

_Common: `--target`, `--scope` (see [common arguments and flags](#common-arguments-and-flags))._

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
| `--worker string` | the Worker to inspect or manage skills on: an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self"; omit for local machine |
| `--all` | select every bundled skill |
| `--dry-run` | preview changes without writing any files or settings |
| `--force` | also remove locally modified or unmanaged skill files |
| `--no-auto-sync` | with `--worker`, disable automatic skill refresh on Worker startup |

_Common: `--target`, `--scope` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux skill uninstall leapmux-council
leapmux skill uninstall --all --worker name:build-box

# Stop updating the Claude target and remove its enabled skill copies.
leapmux skill uninstall --worker name:build-box --target claude
```
