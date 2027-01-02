---
title: "Workspaces & Tabs"
description: "Reference for leapmux workspace, section, tab, and tree commands."
type: docs
weight: 4
---

<!-- The command tree generates this page. Do not edit it by hand: change the command, then run
     go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden
     in backend/. -->

The commands on this page also take the [flags of every command](/docs/reference/commands/#flags-of-every-command). [Use the Command Line](/docs/cli/cli-guide/) explains how to sign in, select a target, and read the output.

## `leapmux workspace`

List, create, organize, export, apply, and delete workspaces.

Aliases: `ws`.

### `leapmux workspace list`

List your workspaces.

_Aliases: `ls`._

```text
leapmux workspace list [flags]
```

| Flag | Description |
|---|---|
| `--archived` | include archived workspaces |
| `--by-repository` | group the workspaces by the repositories of their tabs and of their pinned folders, which each online Worker reports |

```sh
leapmux workspace list

# Include archived workspaces.
leapmux workspace list --archived

# Print the groups that the sidebar shows for each repository.
leapmux workspace list --by-repository

# Print only the ids.
leapmux workspace list -q
```

### `leapmux workspace get`

Show one workspace (default: the workspace of this tab).

```text
leapmux workspace get [workspace] [flags]
```

_Common: `[workspace]` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux workspace get
leapmux workspace get "title:Release 1.4"
```

### `leapmux workspace create`

Create a workspace.

_Aliases: `new` · Mutates state._

```text
leapmux workspace create <title> [flags]
```

```sh
# Create a workspace and keep its id.
W=$(leapmux workspace create "Release 1.4" -q)
```

### `leapmux workspace rename`

Rename a workspace.

_Mutates state._

```text
leapmux workspace rename <workspace> <title> [flags]
```

_Common: `<workspace>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux workspace rename 9f3kQ2aB "Release 1.5"
```

### `leapmux workspace pin`

Pin a workspace, so the sidebar shows it first.

_Mutates state._

```text
leapmux workspace pin <workspace> [flags]
```

_Common: `<workspace>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux workspace pin 9f3kQ2aB
```

### `leapmux workspace unpin`

Unpin a workspace.

_Mutates state._

```text
leapmux workspace unpin <workspace> [flags]
```

_Common: `<workspace>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux workspace unpin 9f3kQ2aB
```

### `leapmux workspace archive`

Archive a workspace (moves it to the Archived section and pauses its tabs).

_Mutates state._

```text
leapmux workspace archive <workspace> [flags]
```

_Common: `<workspace>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux workspace archive 9f3kQ2aB
```

### `leapmux workspace unarchive`

Restore an archived workspace back to an active section.

_Mutates state._

```text
leapmux workspace unarchive <workspace> [flags]
```

| Flag | Description |
|---|---|
| `--section string` | destination active section (default: "Workspaces") |

_Common: `<workspace>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux workspace unarchive 9f3kQ2aB
leapmux workspace unarchive 9f3kQ2aB --section "Workspaces"
```

### `leapmux workspace move`

Move a workspace to another sidebar section or reorder it within a section.

_Aliases: `mv` · Mutates state._

```text
leapmux workspace move <workspace> [flags]
```

| Flag | Description |
|---|---|
| `--section string` | destination sidebar section (id, prefix, or name; default: current section) |
| `--first` | put the workspace first in the section |
| `--last` | put the workspace last in the section |
| `--before string` | put the workspace before this workspace in the section |
| `--after string` | put the workspace after this workspace in the section |

_Common: `<workspace>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux workspace move 9f3kQ2aB --section "Workspaces" --last
leapmux workspace move 9f3kQ2aB --first
```

### `leapmux workspace delete`

Delete the workspace and retire every tab it owns at deletion time, including tabs that arrive after the safety checks. Hub retirement and Worker teardown may still be pending after the workspace is deleted. The entries of the shared memory that belong to the workspace go to the deleted ones, where LeapMux keeps them for 30 days. To keep an entry, move it first with `leapmux memory move <entry> --to repository`. The workspace of an Automation goes with the Automation, which its Worker deletes. While this Worker is offline, the command needs `--force`, and the Automation then pauses there.

_Aliases: `rm` · Mutates state._

```text
leapmux workspace delete <workspace> [flags]
```

| Flag | Description |
|---|---|
| `--delete-scratch` | also delete the scratch folders of its tabs, or of the runs of its Automation, with every file in them |
| `--force` | delete the workspace of an Automation also while its Worker is offline |
| `--allow-busy` | close even if work is in progress or the Worker cannot verify the tab's activity |
| `--allow-self` | delete the workspace even when this tab lives in it, which ends this tab's process too |

_Common: `<workspace>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux workspace delete 9f3kQ2aB

# Also delete the scratch folders that its tabs used.
leapmux workspace delete 9f3kQ2aB --delete-scratch
```

### `leapmux workspace move-checkout`

Create a workspace, and move the tabs of one checkout to it. The new workspace has the branch as its title, or the folder of the repository when the checkout is on the default branch or has a detached HEAD. A tab moves together with the tabs that belong to it.

`--archive` also archives the new workspace after every tab moved, which stops its agents and terminals. When a tab does not move or the Hub does not confirm a move or parent change, the command archives nothing. Check both workspaces before trying again if the outcome is unknown.

_Mutates state._

```text
leapmux workspace move-checkout <workspace> <path> [flags]
```

| Argument | Description |
|---|---|
| `<path>` | The checkout, or a file or a folder in it: an absolute path on the Worker. |

| Flag | Description |
|---|---|
| `--archive` | archive the new workspace after every tab moved, which stops its agents and terminals |
| `--worker string` | the Worker of the checkout, when more than one Worker has the path: an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self" |

_Common: `<workspace>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux workspace move-checkout 9f3kQ2aB ~/src/app-worktrees/pkce

# Put finished work away.
leapmux workspace move-checkout 9f3kQ2aB ~/src/app-worktrees/pkce --archive
```

### `leapmux workspace export`

Export a workspace's main tile tree, floating windows, and live tab definitions (agents with role/provider/model/options/working_dir, terminals, and file viewers) into a declarative YAML or JSON template that "workspace apply" can reproduce.

A Scratch tab exports the intent to create a fresh folder. The private Scratch ID, path and files stay on the Worker. Templates omit pinned checkouts, location order and local drafts. The tabs follow the manual order across tiles, with pinned tabs first. Each device applies its own sort choices.

_Does not support `-q` / `--quiet`._

```text
leapmux workspace export [workspace] [flags]
```

| Flag | Description |
|---|---|
| `-o, --output string` | write the exported template to this file instead of stdout |
| `--style string` | text serialization format when `--json` is not set (one of: yaml, json; default: yaml) |

_Common: `[workspace]` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux workspace export self > workspace.yaml
leapmux workspace export 9f3kQ2aB --output team-dev.yaml
leapmux workspace export 9f3kQ2aB --style json
```

### `leapmux workspace apply`

Apply a declarative workspace template produced by "workspace export" (or written by hand). Reads YAML or JSON from &lt;file&gt; ("-" reads stdin).

Creates a new workspace unless `--workspace` targets an existing one, applies the main tile layout and any floating windows, and opens each declared agent, terminal, and file tab in its mapped tile.

For an agent or a terminal tab, choose scratch or working_dir. Each application of scratch creates a different retained folder. An agent tab also accepts an ordered additional_dirs list, which requires working_dir. Use distinct, nonblank paths on the selected Worker. A Worker override changes where the paths must exist. A later launch failure can leave the workspace and earlier tabs in place. Inspect the partial result before applying the template again.

An agent tab takes the choices of "agent open":

- role: the name of a role, its id, or a unique prefix of its id. "none" means no role. The role fills each choice that the tab leaves out.
- provider, model, effort, permission_mode, and options. options holds every other option by its id.
- permissions: smart or bypass
- working_dir and additional_dirs, or scratch
- One of worktree and new_branch with the name of a new branch, checkout with an existing branch, or use_worktree with a path, path:&lt;path&gt;, or branch:&lt;branch&gt;. base_branch is the start of the new branch.
- workspace_memory: false starts the agent without the instructions and the entries of the workspace.
- initial_message

A terminal tab takes working_dir or scratch, the same Git keys, shell, and initial_command. A file tab takes path, working_dir, display_mode, view_mode, and diff_base.

Every tab also takes tile_ref, title, worker_id, and pinned. A tab with pinned: true gets its pin after all tabs are open. Each entry in floating_windows uses fractions of the parent workspace (width and height &gt; 0, opacity from 0.0 to 1.0).

The file holds one document. An unknown key, a key that a tab of this type does not use, or a choice that contradicts another one stops the command before it changes something, and the message gives the line.

_Mutates state._

```text
leapmux workspace apply <file> [flags]
```

| Flag | Description |
|---|---|
| `--workspace string` | apply the template onto this existing workspace instead of creating a new one |
| `--title string` | override the workspace title from the template |
| `--dry-run` | validate the template and print the planned layout and tabs without mutating anything |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux workspace apply workspace.yaml
leapmux workspace apply workspace.yaml --title "Feature Sprint" --worker name:build-box
leapmux workspace apply workspace.yaml --dry-run

# Apply a YAML template with a new Scratch folder.
printf '%s\n' 'tabs: [{type: agent, scratch: true}]' | leapmux workspace apply -

# Open a reviewer on a new worktree.
printf '%s\n' 'tabs: [{type: agent, role: reviewer, working_dir: /src/api, worktree: review/api, base_branch: main}]' | leapmux workspace apply -

# Apply a JSON template with two working folders.
printf '%s\n' '{"tabs":[{"type":"agent","provider":"claude","working_dir":"/src/api","additional_dirs":["/src/ui"]}]}' | leapmux workspace apply -
```

### `leapmux workspace scratch`

List and delete the scratch folders of a Worker.

#### `leapmux workspace scratch list`

List the scratch folders of a Worker. A scratch folder stays on the Worker after its tabs close, until you delete it.

_Aliases: `ls`._

```text
leapmux workspace scratch list [flags]
```

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux workspace scratch list
leapmux workspace scratch list --worker "name:build-box"
```

#### `leapmux workspace scratch delete`

Delete a scratch folder with every file in it. You cannot undo it. The Worker refuses a folder that a tab uses, also a tab of an archived workspace.

_Aliases: `rm` · Mutates state._

```text
leapmux workspace scratch delete <scratch> [flags]
```

| Argument | Description |
|---|---|
| `<scratch>` | The id of a scratch folder, or a unique prefix of it, as `leapmux workspace scratch list` prints it. |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux workspace scratch delete 7Hq2mX4d
```

## `leapmux section`

List and move built-in sidebar sections.

### `leapmux section list`

List your sidebar sections and how many workspaces each holds.

_Aliases: `ls`._

```text
leapmux section list [flags]
```

```sh
leapmux section list
leapmux section list --json
```

### `leapmux section move`

Move a section to another sidebar or reorder it.

_Aliases: `mv` · Mutates state._

```text
leapmux section move <section> [flags]
```

| Flag | Description |
|---|---|
| `--sidebar string` | destination sidebar (default: keep current sidebar) (one of: left, right) |
| `--first` | put the section first in the sidebar |
| `--last` | put the section last in the sidebar |
| `--before string` | put the section before this section (id, prefix, or name) |
| `--after string` | put the section after this section (id, prefix, or name) |

```sh
leapmux section move "Workspaces" --first
leapmux section move "Workspaces" --sidebar right --last
```

## `leapmux tab`

List, close, pin, rename, move, reveal and snooze tabs of every type, and set their status.

### `leapmux tab list`

List tabs in manual order within each tile. The sidebar and tab bar also apply the groups and sort choices on this device.

_Aliases: `ls`._

```text
leapmux tab list [flags]
```

| Flag | Description |
|---|---|
| `--workspace string` | list only the tabs of this workspace (an id, a prefix, "title:&lt;title&gt;" or "self") |
| `--worker string` | list only the tabs hosted by this Worker (an id, a prefix, "name:&lt;name&gt;" or "self") |
| `--type string` | list only the tabs of this type (one of: agent, terminal, file, image, artifact, artifacts, browser, usage, artifact-group, side-chats, memory, automation, previous-attempt, overview, search, computer) |
| `--state string` | list only the tabs in this state (such as idle, working, waiting_for_user, ready, exited) |
| `--attention` | list only tabs that need user attention (pending requests, errors, exited, completed, activity) |

```sh
leapmux tab list

# List the agent tabs of the workspace that this tab lives in.
leapmux tab list --workspace self --type agent

# List only tabs waiting for user attention (pending requests, errors, exited, completed, activity). A snoozed tab does not wait.
leapmux tab list --attention
```

### `leapmux tab get`

Show one tab (default: this tab).

```text
leapmux tab get [tab] [flags]
```

_Common: `[tab]`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux tab get
leapmux tab get 87a19d5f
```

### `leapmux tab close`

Close one or more tabs and stop what runs in them. A close of a parent also closes every tab below it. The command refuses the whole close when one of the tabs to close is pinned. Unpin that tab first with `leapmux tab unpin`.

The last tab of a worktree, or of a branch with work that exists nowhere else, needs a decision about the checkout. Without `--worktree`, the command refuses to close it.

- keep: leave the files and the branch as they are. The close of a parent needs this value, and the close of several tabs takes no other one.
- push: push the commits of the branch, and leave the files as they are. It does not commit your changes. To push them too, commit them first.
- discard: delete the worktree and its branch. The command refuses a branch with commits that no other local branch, no tag, and no remote-tracking ref holds. It also refuses a worktree with uncommitted changes, an initialized submodule, a nested checkout, or a Git filter that the Worker could not inspect. `--force` deletes both also in these cases, and this work is lost. The result gives the commit ID that the branch had, and the command that restores the branch.

`--layout-only` removes a tab whose Worker is deregistered, and detaches its direct children.

_Aliases: `rm` · Mutates state._

```text
leapmux tab close <tab>... [flags]
```

| Flag | Description |
|---|---|
| `--worktree string` | what happens to the checkout when this is its last tab; a close that also closes child tabs needs keep; discard deletes the worktree and its branch (one of: keep, push, discard) |
| `--force` | with `--worktree` discard, delete the worktree and its branch also when this loses uncommitted changes, or commits that no other ref holds |
| `--layout-only` | remove one stale tab from the layout after its Worker is deregistered |
| `--allow-busy` | close even if work is in progress or the Worker cannot verify the tab's activity |
| `--allow-self` | close the tab even when it is this tab, which ends this command's own process |

_Common: `<tab>...`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux tab close 87a19d5f

# Close the last tab of a worktree and keep the worktree.
leapmux tab close 87a19d5f --worktree keep
```

### `leapmux tab pin`

Pin a tab so it stays first and cannot be closed.

_Mutates state._

```text
leapmux tab pin <tab> [flags]
```

_Common: `<tab>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux tab pin self
leapmux tab pin 87a19d5f
```

### `leapmux tab unpin`

Unpin a pinned tab.

_Mutates state._

```text
leapmux tab unpin <tab> [flags]
```

_Common: `<tab>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux tab unpin self
leapmux tab unpin 87a19d5f
```

### `leapmux tab set-parent`

Attach a tab to another tab in its workspace, or move it to the top level.

_Mutates state._

```text
leapmux tab set-parent <tab> [parent-tab] [flags]
```

| Argument | Description |
|---|---|
| `[parent-tab]` | A tab id, a unique prefix of 4 or more characters of one, "id:&lt;id&gt;" for an id or id prefix, "title:&lt;title&gt;" or a bare case-insensitive title, "parent" for the calling agent's parent, or "self" for the tab that runs this command. |

| Flag | Description |
|---|---|
| `--top-level` | clear the tab's parent |

_Common: `<tab>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux tab set-parent id:5df1 id:039f
leapmux tab set-parent id:5df1 --top-level
```

### `leapmux tab set-attention`

Set how a tab notifies you (normal, delegated, or muted).

_Mutates state._

```text
leapmux tab set-attention <tab> <mode> [flags]
```

| Argument | Description |
|---|---|
| `<mode>` | Attention mode: normal, delegated (requires an ordinary child tab with a parent), or muted. |

_Common: `<tab>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux tab set-attention id:5df1 muted
leapmux tab set-attention id:5df1 normal
leapmux tab set-attention id:5df1 delegated
```

### `leapmux tab rename`

Rename an agent or terminal tab.

_Mutates state._

```text
leapmux tab rename <tab> <title> [flags]
```

_Common: `<tab>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux tab rename self "Release notes"
```

### `leapmux tab move`

Use `--first`, `--last`, `--before` or `--after` to set the manual order in the workspace. A reference can be in another tile of the destination workspace. The tab keeps its own tile unless you specify `--tile` or `--workspace`. A move within a workspace keeps the manual position by default. A move to another workspace puts the tab last by default. Groups, pinned tabs and automatic sorting can separate two tabs that are adjacent in manual order.

_Aliases: `mv` · Mutates state._

```text
leapmux tab move <tab> [flags]
```

| Flag | Description |
|---|---|
| `--tile string` | destination tile |
| `--workspace string` | destination workspace; without `--tile`, the tab lands on its first tile |
| `--first` | put the tab first in manual workspace order. Pinned tabs stay first |
| `--last` | put the tab last in manual workspace order. Pinned tabs stay first |
| `--before string` | put the tab before this tab in manual workspace order. Pinned tabs stay first |
| `--after string` | put the tab after this tab in manual workspace order. Pinned tabs stay first |

_Common: `<tab>` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
# Move a tab to the first tile of another workspace.
leapmux tab move 87a19d5f --workspace "title:Release 1.4"

# Put a tab before another tab in manual order and keep its tile.
leapmux tab move 87a19d5f --before 4cbb3f34
```

### `leapmux tab reveal`

Show a tab in every LeapMux window that you have open: each window switches to the tab's workspace, and the tab becomes the active tab of its tile, as a click on the tab in the sidebar does.

Nothing stores the reveal. Which tab a window shows stays the window's own state, so a window that you open later shows what it showed before. A window that does not know the tab yet waits about 5 seconds for it, and then ignores the command.

_Mutates state._

```text
leapmux tab reveal <tab> [flags]
```

_Common: `<tab>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux tab reveal 87a19d5f

# Bring the tab that runs this command into view.
leapmux tab reveal self
```

### `leapmux tab open-image`

Open an image from an agent message in its own tab.

_Mutates state._

```text
leapmux tab open-image <agent> <seq> [flags]
```

| Argument | Description |
|---|---|
| `<agent>` | An agent id, a unique prefix of 4 or more characters of one, "id:&lt;id&gt;" for an id or id prefix, "title:&lt;title&gt;" or a bare case-insensitive title, "parent" for the calling agent's parent, or "self" for the agent tab that runs this command. |
| `<seq>` | Positive message sequence number in the agent's transcript. |

**Image**

| Flag | Description |
|---|---|
| `--index int` | 0-based image index within the message |
| `--title string` | tab title (default: Image #&lt;seq&gt;) |

**Placement**

| Flag | Description |
|---|---|
| `--workspace string` | workspace of the new tab (default: the workspace of this tab); the tab lands on its first tile unless `--tile` says otherwise |
| `--tile string` | tile of the new tab (default: the tile of this tab) |
| `--first` | put the new tab first in manual workspace order. Pinned tabs stay first |
| `--last` | put the new tab last in manual workspace order. Pinned tabs stay first |
| `--before string` | put the new tab before this tab in manual workspace order. Pinned tabs stay first |
| `--after string` | put the new tab after this tab in manual workspace order. Pinned tabs stay first |
| `--child` | open under the tab that ran the command |
| `--parent string` | open under this tab |
| `--top-level` | open without a parent tab |
| `--attention string` | notification policy for the new tab (default: delegated with `--child` or `--parent`, normal otherwise) (one of: normal, delegated, muted) |
| `--focus` | show the new tab in the open LeapMux windows (default: on in an interactive terminal, off in an agent tab, in CI, and in a script; $LEAPMUX_FOCUS_NEW overrides this) |
| `--no-focus` | keep the new tab in the background |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux tab open-image 87a19d5f 42
leapmux tab open-image 87a19d5f 42 --index 1 --title "Homepage screenshot"
```

### `leapmux tab status`

Report and inspect status entries on a tab.

#### `leapmux tab status set`

Show a short status beside a tab's title, in the tab bar and in the sidebar of every LeapMux window that you have open. A window that you open later shows it too. The most recently set status is visible.

Give each reporter a `--key` to keep its status separate. Setting a key again replaces its previous status. Without `--key`, the command uses "default".

`--progress` sets a percentage from 0 to 100. Omit it to remove the percentage from this entry. `--tone` selects neutral (the default), success, warning or error.

The status stays until "tab status clear" removes its key, the tab closes, or the tab's Worker stops. Use "tab status list" to see all keys. The Worker reports its limits on the status text and keys when it refuses a request.

Run `leapmux guide tab-status` for milestones, nested skills and outcomes.

_Mutates state._

```text
leapmux tab status set <tab> <text> [flags]
```

| Argument | Description |
|---|---|
| `<text>` | A short text, such as "Running the tests", or "-" to read it from standard input. |

| Flag | Description |
|---|---|
| `--key string` | which status entry to change (default: default) |
| `--progress int` | how far the work is, from 0 to 100 (default: no progress) |
| `--tone string` | the color of the status (one of: neutral, success, warning, error; default: neutral) |

_Common: `<tab>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux tab status set self "Running the tests"

# Report progress for a separate task.
leapmux tab status set 87a19d5f "Migrating rows" --key migration --progress 40

# Mark the tab when the work fails.
leapmux tab status set self "Tests failed" --tone error
```

#### `leapmux tab status clear`

Remove one or more status entries from a tab.

_Mutates state._

```text
leapmux tab status clear <tab> [key]... [flags]
```

| Argument | Description |
|---|---|
| `[key]...` | One or more status keys to clear (default: the default key, or `--all` for every key). |

| Flag | Description |
|---|---|
| `--key string` | which status entry to change (default: default) |
| `--all` | remove every status entry on the tab |

_Common: `<tab>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux tab status clear self
leapmux tab status clear 87a19d5f --key migration

# Remove every status entry on the tab.
leapmux tab status clear self --all
```

#### `leapmux tab status list`

List a tab's status entries, with the visible one first (default: this tab).

_Aliases: `ls`._

```text
leapmux tab status list [tab] [flags]
```

_Common: `[tab]`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux tab status list
leapmux tab status list 87a19d5f
```

### `leapmux tab snooze`

Hide a tab from the list of tabs that need attention, in the app and in `leapmux tab list --attention`. The tab returns after the time, or earlier when something new happens in it. The agent or the terminal does not notice the snooze.

_Mutates state._

```text
leapmux tab snooze <tab> [flags]
```

| Flag | Description |
|---|---|
| `--duration duration` | how long to hide the tab, at most 7 days (default: 30m0s) |

_Common: `<tab>`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux tab snooze 87a19d5f
leapmux tab snooze 87a19d5f --duration 2h
```

### `leapmux tab dismiss`

Remove tabs from the list of tabs that need attention, as the dismiss button of the app does. A tab returns to the list when something new happens in it. A tab that waits for an answer cannot be dismissed.

_Mutates state._

```text
leapmux tab dismiss <tab>... [flags]
```

_Common: `<tab>...`, `--workspace` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux tab dismiss 87a19d5f 4cbb3f34
```

## `leapmux tree`

Show a hierarchical overview of sections, workspaces, tiles, agents, terminals and files.

_Aliases: `overview`, `ps`._

```text
leapmux tree [flags]
```

| Flag | Description |
|---|---|
| `--workspace string` | show only this workspace (an id, a prefix, "title:&lt;title&gt;" or "self") |
| `--worker string` | show only tabs hosted by this Worker (an id, a prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self") |
| `--all` | include finished unopened subagents |
| `--archived` | include archived workspaces |
| `--flat` | print a flat table of tabs instead of a hierarchy |
| `--attention` | show only tabs that need user attention (pending requests, errors, exited, completed, activity) |

```sh
leapmux tree

# Show only one workspace.
leapmux tree --workspace self

# Include finished unopened subagents.
leapmux tree --all

# Include archived workspaces.
leapmux tree --archived

# Print a flat table of every tab.
leapmux tree --flat

# Show only tabs needing user attention.
leapmux tree --attention
```

## `leapmux digest`

Summarize recent agent work from online Workers.

```text
leapmux digest [flags]
```

| Flag | Description |
|---|---|
| `--since string` | positive duration or RFC3339 timestamp (default: 24h) |
| `--workspace string` | include only activity of this workspace |
| `--worker string` | include only activity of this Worker |

```sh
leapmux digest --since 24h
leapmux digest --workspace self
```

## `leapmux show`

Resolve a leapmux:&lt;kind&gt;/&lt;id&gt;[,k=v] mention URI and print its structured details (kind, title or name, ID, state, Worker, and suggested read-only commands). Quote addresses containing commas in PowerShell.

```text
leapmux show <address> [flags]
```

| Argument | Description |
|---|---|
| `<address>` | A leapmux:&lt;kind&gt;/&lt;id&gt;[,k=v] mention URI (quote commas in PowerShell). |

```sh
leapmux show "leapmux:agent/ag_01HXYZ,worker=wk_1"
leapmux show "leapmux:file/src/app.ts,dir=/repo"
leapmux show "leapmux:artifact/art_123,rev=rev_7" --json
```

## Common arguments and flags

Several commands on this page take these arguments and flags. The section of each command lists the ones that it takes.

| Argument or flag | Description |
|---|---|
| `<workspace>` | A workspace id, a unique prefix of 4 or more characters of one, "id:&lt;id&gt;" for an id or id prefix, "title:&lt;title&gt;" or a bare case-insensitive title, or "self" for the workspace of the tab that runs this command. |
| `--worker string` | Worker: an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self" (default: $LEAPMUX_CONTROL_WORKER_ID) |
| `<tab>` | A tab id, a unique prefix of 4 or more characters of one, "id:&lt;id&gt;" for an id or id prefix, "title:&lt;title&gt;" or a bare case-insensitive title, "parent" for the calling agent's parent, or "self" for the tab that runs this command. |
| `--workspace string` | narrow target lookup to this workspace (an id, a prefix, "title:&lt;title&gt;" or "self") |
