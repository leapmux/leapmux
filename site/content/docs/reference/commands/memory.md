---
title: "Shared Memory"
description: "Reference for the leapmux memory and leapmux role commands: read, save, and review what your agents share, and give them roles."
type: docs
weight: 13
---

<!-- The command tree generates this page. Do not edit it by hand: change the command, then run
     go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden
     in backend/. -->

These commands take the output flags of the [flags of every command](/docs/reference/commands/#flags-of-every-command), but not `--hub`, `--ssh`, or `--via-worker`. In a tab, they act as this tab, so the rules for an agent hold.

## `leapmux memory`

Read and change the memory that your agents share.

### `leapmux memory list`

List the entries of the shared memory. For an agent, the list has the entries that this agent gets, unless `--level` asks for another level.

With `--agent`, the column AGENT HAS says which version the agent has: "yes" for the present one, "older" for an earlier one, "with its next input" for an entry that the agent does not have yet, and "no longer" for one that it does not get any more.

_Aliases: `ls`._

```text
leapmux memory list [flags]
```

| Flag | Description |
|---|---|
| `--level string` | list only this level; repeat it for several: "user", "repository", "workspace", or "role" for the ones of the calling tab, "repository:&lt;path or key&gt;", "workspace:&lt;workspace&gt;", or "role:&lt;role&gt;" (repeatable) |
| `--agent string` | list only what this agent has |
| `--search string` | list only the entries with this text in the title or in the text |
| `--deleted` | also list the deleted entries that you can restore |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory list

# List what every agent in a repository gets.
leapmux memory list --level repository:github.com/acme/app
leapmux memory list --search "test database"
```

### `leapmux memory search`

Search shared memory entries, role definitions, and level instructions with multilingual matching.

```text
leapmux memory search <query> [flags]
```

| Flag | Description |
|---|---|
| `--level string` | search only this level; repeat for several: "user", "repository", "workspace", or "role" for the ones of the calling tab, "repository:&lt;path or key&gt;", "workspace:&lt;workspace&gt;", or "role:&lt;role&gt;" (repeatable) |
| `--agent string` | search only what this agent has |
| `--deleted` | also search deleted entries that you can restore |
| `--include-roles` | include role definitions in search results (default: true) |
| `--include-instructions` | include level instructions in search results (default: true) |
| `-n, --limit int` | maximum number of hits to return (default: 50) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory search "test database"
leapmux memory search "retry" --include-roles --include-instructions
```

### `leapmux memory get`

Show one entry of the shared memory.

```text
leapmux memory get <entry> [flags]
```

| Flag | Description |
|---|---|
| `--history` | also show the earlier versions of the last 30 days |

_Common: `<entry>`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory get 8f2k

# Show the earlier versions, and what changed in each one.
leapmux memory get 8f2k --history
```

### `leapmux memory create`

Save a new entry in the shared memory. An agent must state `--level`: "repository" for later work in this repository, "workspace" for the present task only, or "user" for every repository of the user. Without `--level`, a user saves the entry for every agent.

The title should have the fact itself, because other agents often see only the title.

High-impact agent changes (such as "user" or "role" entries) apply at once and appear in Needs Attention for review and restore.

_Aliases: `new` · Mutates state._

```text
leapmux memory create [text] [flags]
```

| Flag | Description |
|---|---|
| `--title string` | the title of the entry (required) |
| `--level string` | where the entry belongs: "user", "repository", "workspace", or "role" for the ones of the calling tab, "repository:&lt;path or key&gt;", "workspace:&lt;workspace&gt;", or "role:&lt;role&gt;" |
| `--file string` | read the text from this file, or from stdin with "-" |

_Common: `[text]`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory create "Port 5432 belongs to the main one." --title "The test database needs port 5433" --level repository
leapmux memory create --file note.md --title "Release steps" --level repository
```

### `leapmux memory edit`

Change the text or the title of an entry.

A new text for the whole entry needs the revision that you read, such as 8f2k@3, so that no change of somebody else gets lost. To change a part, give the old and the new passage with `--replace` and `--with`. The old passage must occur exactly once in the text. Change the title with `--title`.

Without a text, the command opens your editor.

_Mutates state._

```text
leapmux memory edit <entry> [text] [flags]
```

| Flag | Description |
|---|---|
| `--title string` | the new title |
| `--file string` | read the new text from this file, or from stdin with "-" |
| `--replace string` | the passage to replace; it needs `--with` |
| `--with string` | the passage that replaces the one of `--replace` |
| `--append string` | add this text at the end |

_Common: `<entry>`, `[text]`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory edit 8f2k --replace "port 5432" --with "port 5433"
leapmux memory edit 8f2k@3 "The test database needs port 5433."
leapmux memory edit 8f2k --append "The container has the name test-db."
```

### `leapmux memory move`

Move entries to another level.

_Aliases: `mv` · Mutates state._

```text
leapmux memory move <entry>... [flags]
```

| Flag | Description |
|---|---|
| `--to string` | the new level: "user", "repository", "workspace", or "role" for the ones of the calling tab, "repository:&lt;path or key&gt;", "workspace:&lt;workspace&gt;", or "role:&lt;role&gt;" (required) |

_Common: `<entry>...`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory move 8f2k q7r2 --to repository
```

### `leapmux memory delete`

Delete entries, and keep them for 30 days.

_Aliases: `rm` · Mutates state._

```text
leapmux memory delete <entry>... [flags]
```

_Common: `<entry>...`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory delete 8f2k
```

### `leapmux memory undo`

Undo the latest change of entries.

_Mutates state._

```text
leapmux memory undo <entry>... [flags]
```

_Common: `<entry>...`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory undo 8f2k
```

### `leapmux memory restore`

Bring back a deleted entry or an earlier version.

_Mutates state._

```text
leapmux memory restore <entry> [flags]
```

| Flag | Description |
|---|---|
| `--revision string` | the version to bring back: its number or its change id, as `memory get --history` prints them |
| `--to string` | bring the entry back on this level: "user", "repository", "workspace", or "role" for the ones of the calling tab, "repository:&lt;path or key&gt;", "workspace:&lt;workspace&gt;", or "role:&lt;role&gt;" |

_Common: `<entry>`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory restore 8f2k
leapmux memory restore 8f2k --revision 2
```

### `leapmux memory notices`

List active notices for changes that agents made to roles, instructions, memory settings, launch defaults, or high-impact memory entries. Give one notice id to see its cumulative changes since version 1 and its earlier versions.

```text
leapmux memory notices [notice] [flags]
```

_Common: `[notice]`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory notices
leapmux memory notices r-8f2k
```

### `leapmux memory dismiss`

Dismiss a post-change notice from Needs Attention. An agent cannot use this command.

_Mutates state._

```text
leapmux memory dismiss <notice> [flags]
```

_Common: `<notice>`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory dismiss r-8f2k
```

### `leapmux memory revert`

Restore the target of a notice (a role, instructions, memory settings, launch defaults, or a memory entry) to version 1 or to a specific earlier version with `--version`.

For a deleted role, this also brings back the entries deleted with it.

_Mutates state._

```text
leapmux memory revert <notice> [flags]
```

| Flag | Description |
|---|---|
| `--version int` | the version number to restore, as "memory notices &lt;notice&gt;" prints it (default: 1) |

_Common: `<notice>`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory revert r-8f2k
leapmux memory revert r-8f2k --version 2
```

### `leapmux memory requests`

List the questions that wait for your decision, or show one.

```text
leapmux memory requests [change] [flags]
```

| Flag | Description |
|---|---|
| `--all` | also list the questions of the last 30 days that do not wait any more |

_Common: `[change]`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory requests

# Show one question, also after its decision.
leapmux memory requests 8f2k
```

### `leapmux memory approve`

Accept a waiting question from LeapMux, such as linking a repository whose remote URL changed or deleting an entry whose fact arrived in AGENTS.md. An agent cannot use this command.

_Mutates state._

```text
leapmux memory approve <change> [flags]
```

| Flag | Description |
|---|---|
| `--reason string` | record why you accepted the question |

_Common: `<change>`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory approve 8f2k
```

### `leapmux memory deny`

Decline a waiting question from LeapMux. An agent cannot use this command.

_Mutates state._

```text
leapmux memory deny <change> [flags]
```

| Flag | Description |
|---|---|
| `--reason string` | record why you declined the question |

_Common: `<change>`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory deny 8f2k
```

### `leapmux memory snooze`

Hide a waiting question or an active post-change notice from Needs Attention. It returns after the time. An agent cannot use this command.

_Mutates state._

```text
leapmux memory snooze <id> [flags]
```

| Argument | Description |
|---|---|
| `<id>` | The id of a waiting question or an active notice, or a unique prefix of at least 4 characters. |

| Flag | Description |
|---|---|
| `--duration duration` | how long to hide the item (default: 30m0s) |
| `--off` | show the item again now |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory snooze 8f2k --duration 2h
leapmux memory snooze r-8f2k --off
```

### `leapmux memory instructions`

Read and change what every agent of a level must follow.

#### `leapmux memory instructions get`

Show the instructions of a level.

```text
leapmux memory instructions get <level> [flags]
```

| Argument | Description |
|---|---|
| `<level>` | The level: "user", "repository", "workspace", or "role" for the ones of the calling tab, "repository:&lt;path or key&gt;", "workspace:&lt;workspace&gt;", or "role:&lt;role&gt;". |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory instructions get user
leapmux memory instructions get repository
```

#### `leapmux memory instructions edit`

Change the instructions of a level. Without a text, the command opens your editor. When an agent runs this command, the change applies at once and appears in Needs Attention for review and restore.

_Mutates state._

```text
leapmux memory instructions edit <level> [text] [flags]
```

| Argument | Description |
|---|---|
| `<level>` | The level: "user", "repository", "workspace", or "role" for the ones of the calling tab, "repository:&lt;path or key&gt;", "workspace:&lt;workspace&gt;", or "role:&lt;role&gt;". |

| Flag | Description |
|---|---|
| `--file string` | read the text from this file, or from stdin with "-" |
| `--clear` | remove the instructions |

_Common: `[text]`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory instructions edit user "Answer in English."
leapmux memory instructions edit repository --clear
```

### `leapmux memory set-file`

Report the passage of an AGENTS.md or a CLAUDE.md that holds the fact of an entry now. When the passage arrives on the default branch, LeapMux deletes the entry or asks the user, because the file then holds the fact.

_Mutates state._

```text
leapmux memory set-file <entry> [flags]
```

| Flag | Description |
|---|---|
| `--path string` | the file, absolute or relative to the present folder (required) |
| `--passage string` | the whole sentence or list item that holds the fact (required) |
| `--branch string` | the branch that holds the passage (default: the present branch of the checkout) |
| `--task string` | the task, as the prompt of the task gives it |

_Common: `<entry>`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory set-file 8f2k --path AGENTS.md --passage "- The test database needs port 5433, because 5432 belongs to the main one."
```

### `leapmux memory link`

Let the agents of two repositories read the entries of both, such as a repository that moved to another host. New entries stay with the repository where the agent works. An agent cannot use this command.

_Mutates state._

```text
leapmux memory link <repository-a> <repository-b> [flags]
```

| Argument | Description |
|---|---|
| `<repository-a>` | The path or the key of the first repository. |
| `<repository-b>` | The path or the key of the second repository. |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory link github.com/acme/app git.example.com/acme/app
```

### `leapmux memory unlink`

Separate a repository from the ones that it is linked with. An agent cannot use this command.

_Mutates state._

```text
leapmux memory unlink <repository> [flags]
```

| Argument | Description |
|---|---|
| `<repository>` | The path or the key of the repository. |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory unlink github.com/acme/app
```

### `leapmux memory status`

Show the settings of the shared memory, and which machines have it.

_Does not support `-q` / `--quiet`._

```text
leapmux memory status [flags]
```

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory status
```

### `leapmux memory enable`

Agents that LeapMux starts share one memory. While it is on, Claude Code, Codex, and Muse Code start without their own memories in LeapMux. Outside LeapMux, nothing changes. For an agent that already runs, its own memory changes at its next start. High-impact changes by agents appear in Tabs That Need You, and every change stays recoverable for 30 days.

When an agent runs this command, the change applies at once and appears in Needs Attention for review and restore.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux memory enable [flags]
```

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory enable
```

### `leapmux memory disable`

Turn the shared memory off. The entries stay, and "memory enable" brings them back to the agents. A role still gives its instructions, and an agent can still read the roles. Agents that LeapMux starts then use their own memories again. When an agent runs this command, the change applies at once and appears in Needs Attention for review and restore.

_Mutates state · Does not support `-q` / `--quiet`._

```text
leapmux memory disable [flags]
```

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory disable
```

### `leapmux memory export`

Write the shared memory as Markdown: the entries, the instructions, the roles, and the linked repositories. Without `--level`, the file has all of it. "memory import" reads the file back.

_Does not support `-q` / `--quiet`._

```text
leapmux memory export [flags]
```

| Flag | Description |
|---|---|
| `--level string` | export only this level; repeat it for several: "user", "repository", "workspace", or "role" for the ones of the calling tab, "repository:&lt;path or key&gt;", "workspace:&lt;workspace&gt;", or "role:&lt;role&gt;" (repeatable) |
| `--output string` | write the file here (default: standard output) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory export --output memory.md
leapmux memory export --level repository:github.com/acme/app
```

### `leapmux memory import`

Import the notes that an agent program keeps on a machine, or a file of "memory export".

Without a source, the command lists the programs that have notes. With a source alone, it lists what you can import, and it saves nothing. `--select` saves single items, and `--all` saves everything of a file that is new and has a level.

A second import finds what the first one saved, so it saves nothing twice. An agent cannot use this command.

_Mutates state._

```text
leapmux memory import [source] [flags]
```

| Argument | Description |
|---|---|
| `[source]` | The CLI name of an agent program, such as "codex", or a file of "memory export", or "-" to read that file from standard input. Write "./codex" for a file with the name of a program. |

| Flag | Description |
|---|---|
| `--dry-run` | list what the command would save, and save nothing |
| `--select string` | save this item, as "&lt;id&gt;" or "&lt;id&gt;=&lt;level&gt;"; repeat it for several (repeatable) |
| `--all` | save everything that is new and has a level; only for a file |
| `--repository string` | take only the notes of the repository with this folder |
| `--level string` | the level for each selected item without one of its own: "user", "repository", "workspace", or "role" for the ones of the calling tab, "repository:&lt;path or key&gt;", "workspace:&lt;workspace&gt;", or "role:&lt;role&gt;" |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory import
leapmux memory import codex --repository .
leapmux memory import claude --select port-of-the-test-database.md=repository
leapmux memory import memory.md --all
```

### `leapmux memory incorporate`

Give an agent the task to write entries of a repository into its AGENTS.md. Without an entry, the task has every entry of the repository.

The command opens a new agent in a new git worktree, so that its changes stay on a branch. With `--agent`, it sends the task to an agent that runs already.

LeapMux deletes an entry of the task when its passage is on the default branch of the repository, also a confirmed one. Bring it back with `leapmux memory restore`. When an agent starts the task itself, you still decide about each confirmed entry.

_Mutates state._

```text
leapmux memory incorporate [entry]... [flags]
```

**Agent**

| Flag | Description |
|---|---|
| `--agent string` | send the task to this agent, and open no new one |
| `--provider string` | provider of the new agent. When unset, uses account launch defaults (`leapmux agent defaults`), $LEAPMUX_CONTROL_AGENT_PROVIDER, or the sole provider on the Worker (default: $LEAPMUX_CONTROL_AGENT_PROVIDER) |

**Git &amp; Directory**

| Flag | Description |
|---|---|
| `--dir string` | a directory of the repository: an absolute path, or a path that starts with "~/", in quotes so that the Worker expands it (default: $LEAPMUX_CONTROL_WORKING_DIR) |

**Placement**

| Flag | Description |
|---|---|
| `--workspace string` | workspace of the new tab (default: the workspace of this tab); the tab lands on its first tile unless `--tile` says otherwise |
| `--tile string` | tile of the new tab (default: the tile of this tab) |
| `--worker string` | Worker: an id, a unique id prefix, "name:&lt;name&gt;", "ssh:&lt;target&gt;", or "self" (default: $LEAPMUX_CONTROL_WORKER_ID) |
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

_Common: `[entry]...` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory incorporate
leapmux memory incorporate 8f2k q7r2 --agent 3b9c
```

### `leapmux memory tidy`

Create an Automation that tidies up the shared memory on a schedule.

Its agent can change the entries of every level except the workspaces, when the run looks at them. It can read the committed files of your repositories on this machine.

With `--dry-run`, nothing is created and the YAML file is printed instead.

_Mutates state._

```text
leapmux memory tidy [flags]
```

| Flag | Description |
|---|---|
| `--time string` | schedule for the tidying run (default: "mon 09:00" in the machine's time zone) |
| `--provider string` | provider of the agent (default: claude) |
| `--dry-run` | print the Automation file and present numbers without creating it |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory tidy
leapmux memory tidy --time "sun 08:00" --provider claude
leapmux memory tidy --dry-run
```

### `leapmux memory tidy-next`

Print the next page of changed entries during an active memory tidying run. Only the agent of an active tidying run can call this command. Pass `--done` &lt;page&gt; after finishing the previous page to record what the run saw and advance to the next page.

```text
leapmux memory tidy-next [flags]
```

| Flag | Description |
|---|---|
| `--done int` | the page number that you just finished (0 to read the current page) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory tidy-next
leapmux memory tidy-next --done 1
```

### `leapmux memory check`

Read a committed file or search committed code in the repository version that belongs to a shared memory entry. Only the user or the agent of an active tidying run for a printed entry can call this command.

```text
leapmux memory check <entry> [flags]
```

| Flag | Description |
|---|---|
| `--path string` | path of the committed file inside the repository |
| `--search string` | search committed files for this text |

_Common: `<entry>`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux memory check 8f2k --path night.conf
leapmux memory check 8f2k --search "retryDelay"
```

## `leapmux role`

Give agents a role with its own instructions and memory.

### `leapmux role list`

List your roles, including roles from .leapmux/conf/roles.yaml in the repository of `--dir` (or the working folder). A role works also while the shared memory is off: its agents get its instructions, but not its entries. An agent can also read the roles then.

Pass `--deleted` to include deleted user roles from the last 30 days that you can restore with `leapmux role restore`.

_Aliases: `ls`._

```text
leapmux role list [flags]
```

| Flag | Description |
|---|---|
| `--deleted` | also list deleted roles from the last 30 days that you can restore |
| `--dir string` | also read roles from .leapmux/conf/roles.yaml in this directory's repository: an absolute path, or a path that starts with "~/", in quotes so that the Worker expands it (default: $LEAPMUX_CONTROL_WORKING_DIR) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux role list
leapmux role list --dir /path/to/repo
leapmux role list --deleted
```

### `leapmux role get`

Show a role with its instructions.

```text
leapmux role get <role> [flags]
```

| Flag | Description |
|---|---|
| `--agents` | print only the agent list in YAML |
| `--dir string` | also read roles from .leapmux/conf/roles.yaml in this directory's repository: an absolute path, or a path that starts with "~/", in quotes so that the Worker expands it (default: $LEAPMUX_CONTROL_WORKING_DIR) |

_Common: `<role>`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux role get Reviewer
leapmux role get Reviewer --agents
```

### `leapmux role create`

Create a role. The provider, model, effort, permissions, and agent list are optional. They count at the start of an agent, and only when the start does not state them. Pass `--agents` to give an ordered list of agents in YAML or JSON. When an agent runs this command, the role is created at once and appears in Needs Attention for review and restore.

_Aliases: `new` · Mutates state._

```text
leapmux role create <name> [flags]
```

| Argument | Description |
|---|---|
| `<name>` | The name of the role. |

| Flag | Description |
|---|---|
| `--when string` | when an agent should choose this role |
| `--instructions string` | what an agent with this role must do |
| `--file string` | read the instructions from this file, or from stdin with "-" |

**Agent**

| Flag | Description |
|---|---|
| `--agents string` | read the agent list from this YAML or JSON file, or from stdin with "-" |
| `--provider string` | the agent provider. Run `leapmux agent providers` to list providers |
| `--model string` | the model |
| `--effort string` | the reasoning effort |
| `--permission-mode string` | the permission mode; it needs a provider |
| `--permissions string` | a standard permission preset, which the Worker turns into the settings of the agent's provider (one of: smart, bypass) |

_Common: `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux role create Reviewer --when "Second opinion on a diff." --instructions "Look for race conditions first." --provider codex
leapmux role create Tester --file tester.md --permissions smart
leapmux role create Reviewer --agents reviewers.yaml
```

### `leapmux role edit`

Change a role. Without a flag, the command opens your editor with the instructions.

A running agent with this role gets the new instructions with its next input. The other parts of a role count only at the start of an agent. For a role with more than one agent, use `--agents` to replace the list or `--unset` agents to clear it. When an agent runs this command, the change applies at once and appears in Needs Attention for review and restore.

_Mutates state._

```text
leapmux role edit <role> [flags]
```

| Flag | Description |
|---|---|
| `--when string` | when an agent should choose this role |
| `--instructions string` | what an agent with this role must do |
| `--file string` | read the instructions from this file, or from stdin with "-" |
| `--name string` | the new name |
| `--unset string` | clear this part of the role; repeat it for several (one of: when, instructions, agents, provider, model, effort, permissions; repeatable) |

**Agent**

| Flag | Description |
|---|---|
| `--agents string` | read the agent list from this YAML or JSON file, or from stdin with "-" |
| `--provider string` | the agent provider. Run `leapmux agent providers` to list providers |
| `--model string` | the model |
| `--effort string` | the reasoning effort |
| `--permission-mode string` | the permission mode; it needs a provider |
| `--permissions string` | a standard permission preset, which the Worker turns into the settings of the agent's provider (one of: smart, bypass) |

_Common: `<role>`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux role edit Reviewer
leapmux role edit Reviewer --name "Code reviewer" --unset model
leapmux role edit Reviewer --agents reviewers.yaml
```

### `leapmux role delete`

Delete a role with its entries. LeapMux keeps the role and its entries for 30 days, and `leapmux role restore` brings both back. A running agent with this role loses its memory with its next input. When an agent runs this command, the change applies at once and appears in Needs Attention for review and restore.

_Aliases: `rm` · Mutates state._

```text
leapmux role delete <role> [flags]
```

_Common: `<role>`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux role delete Tester
```

### `leapmux role restore`

Bring back a deleted role (along with the entries deleted with it) or restore an earlier version of a role from the last 30 days. Pass `--version` to pick a specific version shown by `leapmux memory notices <notice>`.

_Mutates state._

```text
leapmux role restore <role> [flags]
```

| Flag | Description |
|---|---|
| `--version int` | the version number to restore, as `leapmux memory notices <notice>` prints it |

_Common: `<role>`, `--worker` (see [common arguments and flags](#common-arguments-and-flags))._

```sh
leapmux role restore Tester
leapmux role restore Reviewer --version 2
```

## Common arguments and flags

Several commands on this page take these arguments and flags. The section of each command lists the ones that it takes.

| Argument or flag | Description |
|---|---|
| `--worker string` | the Worker that answers (id, unique prefix, or name:&lt;name&gt;; default: the Worker of the tab, else the first online one) |
| `<entry>` | The entry's id, as "memory list" prints it, or a unique prefix of at least 4 characters. "&lt;entry&gt;@&lt;revision&gt;" states the version that you read. |
| `[text]` | The text, or "-" to read it from standard input. |
| `<notice>` | The id of the notice, as "memory notices" prints it, or a unique prefix of at least 4 characters. |
| `<change>` | The id of the question that waits, as "memory requests" prints it, or a unique prefix of at least 4 characters. |
| `<role>` | The name of the role, its id, or a unique prefix of its id with at least 4 characters. Write "id:&lt;id&gt;" for a role whose name looks like an id. |
