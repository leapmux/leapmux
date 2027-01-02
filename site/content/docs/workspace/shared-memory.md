---
title: "Shared Memory and Roles"
description: "Give the agents of every vendor one memory: save facts, review what agents change, give an agent a role, and import the notes that you have already."
type: docs
weight: 5
---

The shared memory holds facts and instructions that every agent in LeapMux reads, whatever its vendor. This page shows how to turn it on, how to work with its entries, and where LeapMux keeps them.

An **entry** is one fact, such as "The test database needs port 5433". Agents save most entries, and you can add your own. The **instructions** are the rules that you approve or write, such as "Never push to main".

## Turn the shared memory on

The shared memory is off for a new account.

1. Open **Preferences → Memory**.
2. Turn on **Shared memory**.

The switch says what changes:

> Agents that LeapMux starts share one memory. While it is on, Claude Code, Codex, and Muse Code start without their own memories in LeapMux. Outside LeapMux, nothing changes. For an agent that already runs, its own memory changes at its next start. High-impact changes by agents appear in Tabs That Need You, and every change stays recoverable for 30 days.

Every other agent keeps its settings. If you turned on the memory of Grok Build or Oh My Pi, for example, it stays on in LeapMux too.

If you turn the shared memory off later, LeapMux keeps the entries.

{{< screenshot src="memory-preferences" alt="The Memory section with the switch Shared memory, the import, and the machines that keep the memory" caption="Preferences → Memory." >}}

## Read and change the entries

{{< tip-of-the-day >}}
Find an entry of the shared memory from any tab: open the command palette with [[cmd:app.commandPalette]], and type a word of it.
{{< /tip-of-the-day >}}

Open the **`⋯`** menu beside **Workspaces**, and choose **Memory…**. You can also choose **Open Memory** in the [command palette](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette).

{{< screenshot src="memory" alt="The levels of the memory at the left, and the instructions and the entries of one repository at the right" caption="The entries of one repository." >}}

LeapMux opens **Memory** in a tab. Put it beside a chat or a file to compare the instructions with the work. You can read the history of an entry, edit a role, or review an import there. Each workspace can show a different entry of the same shared memory. If LeapMux cannot open a tab, it opens a dialog.

The list at the left shows the levels. A **level** decides which agents get an entry:

| Level | Which agents get it |
| --- | --- |
| **You** | Every agent on every machine |
| A repository | Every agent that works in this repository, on each of your machines |
| A workspace | Every agent in this workspace |
| A role | Every agent with this [role](#give-an-agent-a-role) |

When two entries contradict each other, LeapMux tells the agent to follow the more specific one: first the workspace, then the role, the repository, and **You**. `AGENTS.md` counts more than an entry without the mark **Confirmed**.

The levels keep the memory in order. They do not protect an entry from your other agents: an agent that can run commands can also read and change the entries of another repository. You can undo each change for {{< duration account-store-retention >}}.

- **Add Entry** adds an entry to the level that you see.
- **Edit** changes an entry. The mark **Confirmed** then says that you approved its text. The text field works as the composer of the chat, but `Enter` always starts a new line there. Press `⌘Enter` / `Ctrl+Enter` to save.
- **Move To** gives an entry to another level. Select several entries to move them together.
- **Undo** takes back the last change of an entry with the mark **New**. An agent made this change after you last viewed the memory.
- **History…** shows the earlier versions, and who wrote each one.
- **Deleted**, at the end of the list, holds the entries that you can restore.

LeapMux keeps deleted entries and earlier versions for {{< duration account-store-retention >}}. A level holds at most 500 entries, and an entry holds at most 4,096 bytes of text.

Other agents often see only the title and the first sentence of a long entry, so put the fact into both. They also see the day when somebody last wrote or confirmed the entry, and the branch on which an agent wrote it, until that branch is merged. An imported note keeps the day on which its program wrote it.

A running agent gets a change with its next input. The row **Memory** of its [**Agent Info**](/docs/agents/chat/#change-the-settings-during-a-session) shows what it has now.

## Review what agents change

Agent changes to shared memory, roles, instructions, memory settings, and launch defaults apply right away, and earlier versions stay recoverable for {{< duration account-store-retention >}}. LeapMux always refuses a text with a password, a token, or a key that it recognizes, and strips invisible characters so you and your agents read the same text.

Routine unconfirmed entries at the **Repository** or **Workspace** level show a **New** mark and a one-click **Undo** button in **Memory…**. High-impact changes post a review card in [Tabs That Need You](/docs/workspace/attention/):

- **Roles, instructions, memory settings, and launch defaults:** every agent create, edit, or delete posts a card, even while the shared memory is off.
- **High-impact entries:** every agent change to a **You** entry, a **Role** entry, a **Confirmed** entry, a move into **You** or a **Role**, a gone-branch tidying deletion or move, or any follow-up change on an entry that already has a live card.

{{< screenshot src="memory-question" alt="A New Entry: Token rotation review card in Tabs That Need You with Review…, Snooze, Dismiss, and Delete buttons" caption="High-impact agent changes post a review card in Tabs That Need You." >}}

Each card in [Tabs That Need You](/docs/workspace/attention/) lets you act without interrupting the agent:

- **Review…** opens a dialog showing the current state, cumulative changes since version 1, and every earlier version with its own **Restore** button. Use **Show Source** to inspect the Markdown behind instructions. Click **Acknowledge** to keep the current state and clear the card.
- **Restore** (or **Restore…** when more than one earlier version exists) reverts the target to an earlier version. Restoring a **Deleted Role** brings back both the role and every entry deleted with it (skipping entries you already restored or moved elsewhere).
- **Delete** removes a newly created entry or role. For a new role that already has entries or follow-up edits, **Delete** opens the review dialog first so nothing is lost silently.
- **Snooze** hides the card for 30 minutes, 2 hours, or until tomorrow at 9:00, and **×** (Dismiss) clears the card while keeping the current state. Only you can dismiss or snooze a card, link repositories, or import notes.

{{< screenshot src="role-approval-dialog" alt="The review dialog for a changed Reviewer role, showing the Bypass warning, current role fields, Changes since version 1, Earlier versions with per-version Restore buttons, and Acknowledge." caption="A changed role in Review… shows the Bypass warning, cumulative diffs, and per-version Restore." >}}

On the command line, run `leapmux memory notices` to list active review cards, `leapmux memory notices <notice>` to inspect diffs and earlier versions, `leapmux memory revert <notice>` or `leapmux role restore <role>` to restore an earlier version, `leapmux role list --deleted` to see recoverable deleted roles, and `leapmux memory dismiss <notice>` or `leapmux memory snooze <notice>` to dismiss or snooze a card.

## Give an agent a role

A role is a job that you define once, such as "Reviewer". It holds instructions, an optional **When to use it** description, and an ordered list of agents under **Starts with**. Its instructions and its entries reach every agent with this role.

1. Open the memory, and choose **New Role…** in the list at the left.
2. Enter **Name**, an optional **When to use it** description, and **Instructions**.
3. Under **Starts with**, choose a program, model, effort, and permissions, or leave a choice on **Not set** so the launcher uses your [launch defaults](/docs/agents/permissions/#launch-defaults) or its own last choice.
4. In the launcher, click **No Role** above the message box, and choose the role.

{{< screenshot src="role-dialog" alt="The Edit Role form with Name, When to use it, Instructions, and agents under Starts with" caption="Edit Role: name, when to use it, instructions, and the ordered list of agents under Starts with." >}}

The launcher fills in the choices of the role. To give another role to a running agent, right-click its tab, and choose **Role**. The agent gets the new instructions with its next input, but it keeps its program and its model.

A role works also while the shared memory is off. Its agents then get the instructions, but not the entries. With a command, every agent can still read all roles and their instructions, and change roles, instructions, memory settings, or launch defaults; each change posts a review card in [Tabs That Need You](/docs/workspace/attention/).

A new agent can also [start without the memory of the workspace](/docs/agents/start-an-agent/#set-the-title-or-open-the-agent-under-another-tab), for an independent opinion.

### Give a role several agents

A role can list up to 10 agents under **Starts with**, in priority order.

- Click **Add Agent** to add another row, and reorder rows with the drag handle or **Move Up** and **Move Down** in the **`⋯`** menu.
- Open the **`⋯`** menu on a row to set **More Agent Options**, limit which **Machines** can run it (exact names or patterns with `*` and `?`), or limit **Systems** to macOS, Linux, or Windows.
- When you open one agent with the role, LeapMux picks the first agent in the list that is installed and allowed on that machine. In the launcher, open the role menu and choose an entry under **Agents of** `<role>` to pick another agent of the role.
- For an account role, if every agent of the role allows only one exact machine, the launcher selects that machine automatically. Repository roles do not change the selected machine.
- Agent skills such as [`/leapmux-review` and `/leapmux-council`](/docs/cli/agent-skills/) read **When to use it** and can open several ready agents from the same role in order.

### Share roles in a repository

Put `.leapmux/conf/roles.yaml` at the top of a Git checkout to share roles with your team:

```yaml
roles:
  - name: Reviewer
    when: A second opinion on a plan or a large diff.
    instructions: |
      Report only defects that you can prove in the code.
    agents:                         # The preferred one first.
      - provider: codex
        model: gpt-6.2
        effort: xhigh
        permissions: smart          # Or permission_mode.
        options:
          service_tier: fast
        workers: ["gpu-*"]          # Without it: each machine.
        systems: [linux]            # macos, linux, or windows. Without it: each system.
      - provider: claude
        model: opus
        effort: high
```

- **Which folder counts:** LeapMux reads `.leapmux/conf/roles.yaml` from the working folder of the agent before creating a new worktree or branch. Folders outside Git and scratch folders have no repository roles.
- **Same name in both places:** If you also have a role in your account with the same name (ignoring letter case), your role wins when you refer to the role by name. Both appear in the list, and the full ID `id:repository:<name>` selects the repository role.
- **No memory of its own:** A repository role has no role-level shared memory. Save facts for the project at `--level repository` instead.
- **Changes apply to new agents:** A running agent keeps the instructions it started with. Editing `.leapmux/conf/roles.yaml` applies to new agents and to agents that receive the role again.
- **File limits and errors:** The file must be a regular file of at most 256 KB. A syntax or schema error shows its line without hiding your account roles.

Repository roles can set **Bypass permissions** without extra confirmation. See [Content that you did not write](/docs/security/trust-model/#content-that-you-did-not-write) before using roles from an untrusted repository.

## Import the notes that you have

Many agent programs keep notes of their own. Other agents see them only after you import them.

1. Click **Import Memories…** in **Memory** or in **Preferences → Memory**.
2. Choose the machine and the program.
3. Select the notes, choose a level for each one, and click **Import**.

LeapMux never changes or deletes a file of the program. A second import recognizes the notes that you imported before.

| Program | Where it keeps its notes |
| --- | --- |
| Claude Code | `~/.claude/projects/<project>/memory/` |
| Codex | `~/.codex/memories/MEMORY.md` |
| ZCode | `~/.zcode/cli/memories/projects/<project>/memory/` |
| Qoder CLI | `~/.qoder/memory/` and `~/.qoder/projects/<project>/memory/` |
| Muse Code | `~/.local/share/muse/memory/`, and `.agents/memory/` in the repository |
| Grok Build | `~/.grok/memory-v2/` |
| Oh My Pi | `learned.md` in its folder `memories` |
| Command Code | `~/.commandcode/taste/`, and `.commandcode/taste/` in the repository |
| Hermes | `~/.hermes/memories/` |
| Antigravity CLI | `~/.gemini/antigravity/memory/` |

LeapMux has no import for the notes of GitHub Copilot, because this program keeps them on GitHub.

## Tidy up regularly

As your shared memory grows, you can set up an Automation that reviews entries, merges duplicates, checks stale facts against your repositories, and flags outdated entries.

1. Open the memory (**`⋯`** beside **Workspaces** → **Memory…**).
2. Click **Tidy Up Regularly…** in the sidebar of **Memory**. The **New Automation** form opens pre-filled with the tidying schedule, instruction, and rights.
3. Choose the machine, agent, and schedule, and click **Create Automation**.

To create the Automation from the command line, run `leapmux memory tidy` (`--dry-run` to preview).

How a memory-tidying Automation works:

- **Runs only when enough changed:** Before a scheduled run, LeapMux checks whether at least 10 entries changed since the last tidying. With fewer than 10 changed entries, no run starts.
- **What posts a review card:** The tidying agent edits or deletes unconfirmed entries directly, and changes to confirmed entries, user-level entries, role-level entries, or gone-branch entries apply right away and post a review card in [Tabs That Need You](/docs/workspace/attention/) so you can review or restore them for {{< duration account-store-retention >}}.
- **Cost:** Each run starts a coding agent session with your subscription or API key and reads across your repositories to verify facts.
- **Cross-repository visibility:** One tidying agent sees the memory of all your repositories on that machine, so it can carry a fact from one repository into another.
- **Pause or run on demand:** Open the **`⋯`** menu of the Automation's workspace in the sidebar to choose **Pause** or **Run Now**, or run `leapmux automation pause <automation>` or `leapmux automation run <automation>` from the command line.

## Write entries into AGENTS.md

Move a fact into `AGENTS.md` when your team and the agents outside LeapMux need it too.

1. Open the repository in the memory, and click **Incorporate into AGENTS.md…**. The launcher opens with this task and with a new worktree.
2. Choose the agent, and click **Send**. The agent writes the entries that are still true into the file, on a branch of its own.
3. Review the branch, and merge it.

LeapMux deletes an entry when the default branch holds its text. When an agent, and not you, started the task, LeapMux asks you first about each entry with the mark **Confirmed**. You can still find a deleted entry under **Deleted** for {{< duration account-store-retention >}}.

## Where LeapMux keeps the memory and the titles

Each of your machines keeps the complete shared memory and the titles of all your workspaces, as readable text in the file `worker.db` of its Worker. The Hub only passes changes from one machine to the others, in a form that it cannot read. [Trust Model](/docs/security/trust-model/#how-leapmux-protects-workspace-titles) says what this protects.

- **One machine must be online.** Otherwise, the app shows the last titles and entries that it knows, and you cannot change them.
- **A new machine** gets its copy from another one that is online. Until then, it can save only new entries and the titles of new workspaces. If your other machines do not exist any more, [remove them](/docs/machines/workers/#remove-a-machine). The new machine then continues with what it has.
- **A machine that was offline** gets the changes when it is back. After more than {{< duration account-store-retention >}}, it gets a complete copy.
- **A machine that you remove** keeps its copy on its disk and gets no more changes. If it was your only machine, you lose the memory and the titles, unless you [register the same machine again](/docs/self-hosting/managing-workers/#remove-a-worker).

**Preferences → Memory → Where LeapMux keeps it** lists the machines, and says which ones are up to date.

### Keep a backup

A second machine is a backup of everything. If you have only one, do one of these from time to time:

- **Save the memory to a file.** Choose **Export All…** in the **`⋯`** menu of any level. The file holds the entries, the instructions, the roles, and the linked repositories. It does not hold earlier versions, deleted entries, or titles. To read it back, click **Import Memories…**, and choose **Exported File…** in the list of programs.
- **[Back up the Worker](/docs/self-hosting/upgrade-backup-remove/).** Only a copy of `worker.db` also holds the titles of your workspaces.

## Limits of single agents

- **Command Code** gets the memory, but it can save an entry only with **Bypass permissions**. In its other mode, it refuses each command that needs a permission.
- **Codex and Muse Code** must run `leapmux` outside their sandbox while its network is off, so they ask for permission. LeapMux itself [allows a plain `leapmux memory` command](/docs/agents/permissions/#answer-an-approval-prompt), except on a Windows machine. You see all other prompts.
- **The subagents of a program** get no memory by themselves, except in Codex, Antigravity CLI, and DeepSeek Harness. They can read it with `leapmux memory list`.

## Use the command line

```sh
leapmux memory list --search "test database"
leapmux memory create "Port 5432 belongs to the main database." --title "The test database needs port 5433" --level repository
leapmux memory tidy --dry-run
leapmux memory export --output memory.md
leapmux agent open --role Reviewer
```

[Memory and role commands](/docs/reference/commands/memory/) lists all commands.

## If something goes wrong

### Two repositories should share their entries

LeapMux recognizes a repository by its remote. When you change the remote of a checkout, LeapMux asks you whether to keep the entries. For a fork or a mirror, choose **Same Repository As…** in the **`⋯`** menu of the repository. The agents of both repositories then read the entries of both.

### An entry shows "Not sent yet"

This machine does not reach the Hub, or it still waits for its copy of the memory from another machine. Therefore, no other machine and no agent has the entry yet. LeapMux sends the entry when the connection is back, or when the copy has arrived.

## Related

- [Tabs That Need You](/docs/workspace/attention/): review what agents changed and answer their questions.
- [Start an Agent](/docs/agents/start-an-agent/): choose the program, the model, and the role.
- [Archive or Delete a Workspace](/docs/workspace/archive-and-delete/): decide what happens with the entries of a workspace.
