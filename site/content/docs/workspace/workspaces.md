---
title: "Workspaces"
description: "Create a workspace, find a tab in the sidebar, pin work and folders, archive or delete old work, and use one workspace on several devices."
type: docs
weight: 1
---

A **workspace** holds the tabs of one piece of work, such as a feature or a bug fix. Its tabs can use any folder on any of your machines. This page shows how to create a workspace, how to find a tab in it, and how to put old work away.

You look at one workspace at a time. The agents and terminals of your other workspaces continue to run. A workspace belongs to your account, and you cannot share it with another person. Only your devices and your Workers have the key of its title. [Trust Model](/docs/security/trust-model/#how-leapmux-protects-workspace-titles) states what this protects.

## Create a workspace

{{< tip-of-the-day >}}
Start a workspace in a repository that you already use: open the `⋯` menu of Workspaces and choose the repository under New Workspace In.
{{< /tip-of-the-day >}}

You start a workspace with its first tab. LeapMux creates the workspace when that tab opens.

1. Click **New Workspace** (**+**) beside **In Progress** in the left sidebar, or press `⌥⌘N` / `Ctrl+Alt+N`. The launcher opens under the heading **Start Working**. The launcher is the form that opens a tab.
2. Choose the machine and the folder, and [open the first tab](/docs/workspace/open-a-tab/).

{{< screenshot src="workspace-launcher" alt="The launcher under the heading Start Working, with the buttons for the machine, the folder, and Scratch, a message for the agent, and a note that the first tab opens in a new workspace" caption="The first tab opens in a new workspace." >}}

The new workspace opens, and the sidebar shows its title. LeapMux takes the title from the first of these that exists:

1. The start of your message to the agent.
2. The first command of a terminal.
3. The branch of a new worktree.
4. The name of the folder.

To change the title, double-click it. If you go to another workspace before you open the tab, LeapMux creates no workspace. It keeps the text that you typed in the launcher.

The **`⋯`** menu beside **Workspaces** has more ways to start:

- **In a repository:** Choose a repository under **New Workspace In**. The launcher then starts in that folder, with the [Git mode](/docs/workspace/worktrees-and-branches/#the-five-git-modes) that you used there last. The menu lists up to eight repositories that your open tabs use.
- **Without a project:** Choose **New Scratch Agent** or **New Scratch Terminal**. The launcher then uses a [scratch folder](/docs/agents/start-an-agent/#work-without-a-project). The button with a box beside **In Progress** does the same as **New Scratch Agent**. In a wide sidebar, as on a phone, this button shows **+ Scratch**.

{{< screenshot src="workspace-section-menu" alt="Menu of the Workspaces section with New Workspace, New Scratch Agent, New Scratch Terminal, four repositories under New Workspace In, Filter Workspaces, Sort By, Collapse All, Expand All, and Locate Active Tab" caption="The menu beside Workspaces." >}}

## Find your way in the sidebar

{{< tip-of-the-day >}}
Click the crosshair beside Workspaces to show the current tab in the sidebar, even when its group is closed.
{{< /tip-of-the-day >}}

The sidebar shows your pinned workspaces under **Pinned**, and the others under **In Progress**. Below each workspace, it groups the tabs by location:

- A **checkout** is one working copy of a repository. Its row shows the repository and the branch, such as `payments-api · main`.
- A **folder** without Git shows its path.
- A **scratch folder** shows `Scratch` and the name of its machine.
- **Viewers** holds the tabs that belong to no folder, such as an image.

Many workspaces have only one location. The row of the workspace then shows the location also, such as `Fix the login · fix-login`, and the tabs follow directly below. When the location has the same text as the title, the row shows it once.

{{< screenshot src="sidebar-workspaces" alt="Left sidebar with three workspaces, one of them open with three checkouts and their tabs, the Archived section, two Workers, and the Usage section" caption="Each workspace lists its tabs below the repository and the branch that they use." >}}

A check mark shows the tab that you look at. The number at the end of a workspace row counts its open tabs.

| To | Do this |
| --- | --- |
| Go to a workspace | Click its title |
| Go to a tab in any workspace | Click the tab |
| Find a workspace or a tab by its name | Open the [command palette](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) with `⇧⌘P` / `Ctrl+Shift+P` |
| Show the current tab in the sidebar | Click the crosshair beside **Workspaces** |
| Show another tab of the tab bar in the sidebar | Right-click the tab, and choose **Locate in Sidebar** |
| Rename a workspace | Double-click its title |
| Keep a workspace at the top | Choose **Pin Workspace** in its menu |
| Open the menu of a row | Click **`⋯`**, or right-click the row |
| Hide the workspaces that you do not need now | Choose **Filter Workspaces** in the menu of **Workspaces**, and type a part of the title |
| Change the order | Choose **Sort By** in the menu of **Workspaces** |

The list below the **Workspaces** heading holds the [tabs that need you](/docs/workspace/attention/), from every workspace.

To put the workspaces in your own order, keep **Sort By → Manual** and drag a row. You cannot drag a row to another position while a filter or another sort order is active. A pinned workspace stays above the others.

## Pin a repository or a folder

{{< tip-of-the-day >}}
Pin a checkout in the sidebar to keep its row after you close its last tab. Click + on the row to open a new tab there.
{{< /tip-of-the-day >}}

The sidebar shows a checkout only while a tab uses it. Pin the checkout to keep its row after you close the last tab.

1. Open the **`⋯`** menu of the checkout or the folder in the sidebar.
2. Choose **Pin Checkout** or **Pin Folder**. The row shows a pin.

{{< screenshot src="checkout-pins" alt="Sidebar menu of a pinned checkout with New Tab Here, Inspect Changes, Unpin, and the branch and worktree commands" caption="The menu of a pinned checkout." >}}

The menu of a pinned checkout has these commands:

- **New Tab Here** opens the launcher for this location. Every row has this command.
- **Inspect Changes** shows the changed files of the checkout in the **Files** section. You need no open tab for this.
- **Unpin** removes the pin. It changes no file and closes no tab.

A pinned checkout stays pinned when you switch its branch. A pin does not give your agents access to the folder.

## Move a checkout to its own workspace

Give a checkout its own workspace when one workspace holds two pieces of work. Open the **`⋯`** menu of the checkout in the sidebar, and choose one of these:

- **Move Checkout to New Workspace** moves all tabs of the checkout to a new workspace and opens it. The title is the branch, or the name of the repository folder when the checkout is on the default branch or on no branch.
- **Archive Checkout Tabs…** moves the tabs too, and then archives the new workspace. The agents and terminals in these tabs stop.

The menu has these commands only when the workspace has tabs in another location also. If LeapMux cannot move a tab, a message says how many tabs did not move. The new workspace then opens, and LeapMux does not archive it.

On the command line, `leapmux workspace move-checkout <workspace> <path>` moves the tabs of a checkout. Add `--archive` to archive the new workspace.

## Archive or delete a workspace

{{< tip-of-the-day >}}
Archive a workspace to stop its agents and terminals and still read their transcripts. Unarchive it later to continue.
{{< /tip-of-the-day >}}

Archive a workspace when you want to keep its transcripts. Delete it when you do not need them.

| | **Archive** | **Delete** |
| --- | --- | --- |
| Running agents and terminals | Stop | Stop |
| Tabs, transcripts, and layout | Stay, read-only | Gone |
| Files, branches, and worktrees | Stay on disk | Stay on disk, except a scratch folder that you choose to delete |
| Way back | **Unarchive** | None |

{{< callout type="warning" >}}
You cannot undo the deletion of a workspace.
{{< /callout >}}

1. Open the **`⋯`** menu of the workspace.
2. Choose **Archive** or **Delete**.
3. Confirm the dialog.

When you delete a workspace that uses a [scratch folder](/docs/agents/start-an-agent/#work-without-a-project), the dialog has a checkbox that deletes the folder also. This deletes every file in the folder, and you cannot undo it. The checkbox is not there while the machine is offline.

You can also drag the workspace onto the **Archived** section. The same dialog then opens.

If a machine is offline at that moment, its agents and terminals stop when it connects again.

An archived workspace moves to the **Archived** section. You can read its transcripts, but you cannot send a message, open a tab, or change a branch.

To continue the work, choose **Unarchive** in the menu of the workspace. LeapMux starts its agents again and resumes their queues. The turn that the archive stopped does not continue, so tell the agent to go on. To start a new shell in a terminal, press `Enter` in it.

The **`⋯`** menu beside **Archived** has two more commands. **Unarchive All** restores every archived workspace. **Empty Archive…** deletes every archived workspace.

A deleted workspace leaves its worktrees on disk. To remove them, see [Clean up old worktrees](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees). For the other events that stop an agent, see [What Stops and What Keeps Running](/docs/machines/keep-agents-running/).

## Use a workspace on several devices

{{< tip-of-the-day >}}
Open the same workspace on a second device: the tabs and the layout follow you.
{{< /tip-of-the-day >}}

You see the same workspaces in every browser and every LeapMux Desktop that signs in to the same Hub with your account. A change on one device shows on the others at once. If two devices change the same thing at the same moment, the later change stays.

| Same on all devices | Separate on each device |
| --- | --- |
| Workspaces, their titles, their order, and their pins | The workspace, the tile, and the tab that you look at |
| Tabs and their titles | Text that you typed but did not send |
| Tiles, their sizes, and floating windows | [Drafts](/docs/workspace/open-a-tab/#drafts), and the list of closed tabs |
| Agents, terminals, and their output | The sort order, the filters, and the closed groups of the sidebar |

To open the workspaces of your computer on a phone or on another computer, see [Use a Phone or Another Computer](/docs/machines/phone-and-other-devices/).

Only the window that you used last [plays the turn-end sound](/docs/workspace/attention/#hear-when-a-turn-ends).

## If something goes wrong

### LeapMux did not confirm the new workspace

The connection to the Hub can fail while LeapMux creates a workspace. The launcher then shows the error and keeps your text. Start the tab again. When the workspace exists already, LeapMux uses it, so you do not get a second one.

If the workspace opens without a layout, click **Retry Load**.

### A row shows "Locked workspace"

This device does not have the key that opens the title. You can still open the workspace and use its tabs. [A device cannot read the titles](/docs/preferences/account/#a-device-cannot-read-the-titles) shows how to get the key.

### A pinned location shows a warning

Point at the row to see the saved path and the reason. Then use the menu of the row.

| Label | Meaning | What to do |
| --- | --- | --- |
| **Missing** | The folder is not at the saved path. | Put the folder back, and choose **Retry**. |
| **Inaccessible** | LeapMux cannot read the folder. | Correct the permissions, and choose **Retry**. |
| **Replaced** | The path holds another folder or repository. | Open a tab there, pin the new row, and unpin the old row. |

You can unpin a row also while its machine is offline. If a workspace shows the button **Retry Pin Change**, the Hub did not confirm your last pin or unpin. Click the button to send it again.

### A second device does not show a change

1. Check that both devices use the same Hub and the same account.
2. Check that both devices show the same workspace.
3. Reload the page, or restart LeapMux Desktop, on the device that shows the old state.

## Related

- [Tabs](/docs/workspace/tabs/): close, reopen, and move the tabs of a workspace.
- [Worktrees and Branches](/docs/workspace/worktrees-and-branches/): give each agent its own copy of the repository.
- [Workspace and tab commands](/docs/reference/commands/workspaces-and-tabs/): create, archive, and export workspaces from a script.
