---
title: "Shared Memory and Roles"
description: "Give the agents of every vendor one memory: save facts, decide what agents may add, give an agent a role, and import the notes that you have already."
type: docs
weight: 5
---

The shared memory holds facts and instructions that every agent in LeapMux reads, whatever its vendor. This page shows how to turn it on, how to work with its entries, and where LeapMux keeps them.

An **entry** is one fact, such as "The test database needs port 5433". Agents save most entries, and you can add your own. The **instructions** are the rules that only you write, such as "Never push to main".

## Turn the shared memory on

The shared memory is off for a new account.

1. Open **Preferences → Memory**.
2. Turn on **Shared memory**.

The switch says what changes:

> Agents that LeapMux starts share one memory. While it is on, Claude Code, Codex, GitHub Copilot, and Muse Code start without their own memories in LeapMux. Outside LeapMux, nothing changes. For an agent that already runs, its own memory changes at its next start.

Every other agent keeps its settings. If you turned on the memory of Grok Build or Oh My Pi, for example, it stays on in LeapMux too.

If you turn the shared memory off later, LeapMux keeps the entries.

{{< screenshot src="memory-preferences" alt="The Memory section with the switch Shared memory, the choice between Smart and Bypass, the import, and the machines that keep the memory" caption="Preferences → Memory." >}}

## Read and change the entries

{{< tip-of-the-day >}}
Find an entry of the shared memory from any tab: open the command palette with [[cmd:app.commandPalette]], and type a word of it.
{{< /tip-of-the-day >}}

Open the **`⋯`** menu beside **Workspaces**, and choose **Memory…**. You can also choose **Open Memory** in the [command palette](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette).

{{< screenshot src="memory" alt="The levels of the memory at the left, and the instructions and the entries of one repository at the right" caption="The entries of one repository." >}}

The list at the left shows the levels. A **level** decides which agents get an entry:

| Level | Which agents get it |
| --- | --- |
| **You** | Every agent on every machine |
| A repository | Every agent that works in this repository, on each of your machines |
| A workspace | Every agent in this workspace |
| A role | Every agent with this [role](#give-an-agent-a-role) |

When two entries contradict each other, LeapMux tells the agent to follow the more specific one: first the workspace, then the role, the repository, and **You**. `AGENTS.md` counts more than an entry without the mark **Confirmed**.

- **Add Entry** adds an entry to the level that you see.
- **Edit** changes an entry. The mark **Confirmed** then says that you approved its text. The text field works as the composer of the chat, but `Enter` always starts a new line there. Press `⌘Enter` / `Ctrl+Enter` to save.
- **Move to** gives an entry to another level. Select several entries to move them together.
- **Undo** takes back the last change of an entry with the mark **New**. An agent made this change after you last viewed the memory.
- **History…** shows the earlier versions, and who wrote each one.
- **Deleted**, at the end of the list, holds the entries that you can restore.

LeapMux keeps deleted entries and earlier versions for {{< duration account-store-retention >}}. A level holds at most 500 entries, and an entry holds at most 4,096 bytes of text.

A running agent gets a change with its next input. The row **Memory** of its [**Agent Info**](/docs/agents/chat/#change-the-settings-during-a-session) shows what it has now.

## Decide what agents may change

**Preferences → Memory → When an agent changes the memory** has two modes:

- **Smart** is the default. An agent saves facts about a repository or a workspace without a question. It asks you before an entry reaches every agent or a role, and before it changes a confirmed entry.
- **Bypass** lets agents save, change, and delete entries without asking.

The mode changes nothing about what an agent may run. For that, see [Permissions and Approvals](/docs/agents/permissions/). In both modes, LeapMux refuses a text with a password, a token, or a key that it recognizes. Agents can never change the instructions, the roles, or these settings.

{{< screenshot src="memory-question" alt="The question of an agent that wants to add an entry, with the buttons Deny and Allow, and the menu beside Allow" caption="An agent asks before it adds an entry for every agent." >}}

A question appears in the [list of the tabs that need you](/docs/workspace/attention/). The agent does not wait for your answer. It continues to work, and it gets your answer with its next input.

- **Allow** saves the entry and confirms it.
- **Allow for This Workspace Only**, in the menu beside **Allow**, saves the text as an entry of this workspace. When the agent wants to change an entry, that entry stays as it is for every agent outside this workspace. A message tells you that the old entry stays, and its **Undo** button deletes the new one.
- **Edit Before Allowing…**, in the same menu, lets you change the text first. To save the entry on another level, answer with `leapmux memory approve <change> --level <level>` instead. The command `leapmux memory requests` lists the changes that wait for you.
- **Deny** saves nothing. To tell the agent why, click the question itself, and write the reason in the dialog.

## Give an agent a role

A role is a job that you define once, such as "Reviewer". It can select the program, the model, the effort, and the permissions of a new agent. Its instructions and its entries reach every agent with this role.

1. Open the memory, and choose **New Role…** in the list at the left.
2. Enter the name and the instructions. Each choice under **Starts with** can stay **Not set**. The launcher then keeps its own last choice.
3. In the launcher, click **No Role** above the message box, and choose the role.

The launcher fills in the choices of the role. To give another role to a running agent, right-click its tab, and choose **Role**. The agent gets the new instructions with its next input, but it keeps its program and its model.

A role works also while the shared memory is off. Its agents then get the instructions, but not the entries. With a command, every agent can then still read all roles and their instructions, but nothing else of the memory.

A new agent can also [start without the memory of the workspace](/docs/agents/start-an-agent/#set-the-title-or-open-the-agent-under-another-tab), for an independent opinion.

## Import the notes that you have

Many agent programs keep notes of their own. Other agents see them only after you import them.

1. Open **Preferences → Memory**, and click **Import Their Memories…**.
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

## Write entries into AGENTS.md

Move a fact into `AGENTS.md` when your team and the agents outside LeapMux need it too.

1. Open the repository in the memory, and click **Incorporate into AGENTS.md…**. The launcher opens with this task and with a new worktree.
2. Choose the agent, and click **Send**. The agent writes the entries that are still true into the file, on a branch of its own.
3. Review the branch, and merge it.

LeapMux deletes an entry when the default branch holds its text. When an agent, and not you, started the task, LeapMux asks you first about each entry with the mark **Confirmed**, except in the mode **Bypass**. You can still find a deleted entry under **Deleted** for {{< duration account-store-retention >}}.

## Where LeapMux keeps the memory and the titles

Each of your machines keeps the complete shared memory and the titles of all your workspaces, as readable text in the file `worker.db` of its Worker. The Hub only passes changes from one machine to the others, in a form that it cannot read. [Trust Model](/docs/security/trust-model/#how-leapmux-protects-workspace-titles) says what this protects.

- **One machine must be online.** Otherwise, the app shows the last titles and entries that it knows, and you cannot change them.
- **A new machine** gets its copy from another one that is online. Until then, it can save only new entries and the titles of new workspaces. If your other machines do not exist any more, [remove them](/docs/machines/workers/#remove-a-machine). The new machine then continues with what it has.
- **A machine that was offline** gets the changes when it is back. After more than {{< duration account-store-retention >}}, it gets a complete copy.
- **A machine that you remove** keeps its copy on its disk and gets no more changes. If it was your only machine, you lose the memory and the titles, unless you [register the same machine again](/docs/self-hosting/managing-workers/#remove-a-worker).

**Preferences → Memory → Where LeapMux keeps it** lists the machines, and says which ones are up to date.

### Keep a backup

A second machine is a backup of everything. If you have only one, do one of these from time to time:

- **Save the memory to a file.** Choose **Export All…** in the **`⋯`** menu of any level. The file holds the entries, the instructions, the roles, and the linked repositories. It does not hold earlier versions, deleted entries, or titles. To read it back, click **Import Their Memories…**, and choose **Exported File…** in the list of programs.
- **[Back up the Worker](/docs/self-hosting/upgrade-backup-remove/).** Only a copy of `worker.db` also holds the titles of your workspaces.

## Limits of single agents

- **Command Code** gets the memory, but it can save an entry only with **Bypass permissions**. In its other mode, it refuses each command that needs a permission.
- **Codex and Muse Code** must run `leapmux` outside their sandbox while its network is off, so they ask for permission. LeapMux itself [allows a plain `leapmux memory` command](/docs/agents/permissions/#answer-an-approval-prompt), except on a Windows machine. You see all other prompts.
- **The subagents of a program** get no memory by themselves, except in Codex, Antigravity CLI, and DeepSeek Harness. They can read it with `leapmux memory list`.

## Use the command line

```sh
leapmux memory list --search "test database"
leapmux memory create "The test database needs port 5433." --title "Port of the test database"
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

- [Tabs That Need You](/docs/workspace/attention/): answer the questions of your agents.
- [Start an Agent](/docs/agents/start-an-agent/): choose the program, the model, and the role.
- [Archive or Delete a Workspace](/docs/workspace/archive-and-delete/): decide what happens with the entries of a workspace.
