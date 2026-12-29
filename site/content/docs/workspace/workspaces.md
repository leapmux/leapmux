---
title: "Workspaces"
description: "Create a workspace, find the tab that needs you, pin a repository, archive or delete old work, and use one workspace on several devices."
type: docs
weight: 1
---

A **workspace** holds the tabs of one piece of work, such as a feature or a bug fix. This page shows how to create a workspace, how to find a tab in it, and how to put old work away.

You look at one workspace at a time. The agents and terminals of your other workspaces continue to run. A workspace belongs to your account, and you cannot share it with another person.

## Create a workspace

{{< tip-of-the-day >}}
Start a workspace in a repository that you already use: open the `⋯` menu of Workspaces and choose the repository under New Workspace In.
{{< /tip-of-the-day >}}

1. Open the **`⋯`** menu beside **Workspaces** in the left sidebar.
2. Choose **New Workspace…**, or press `⌥⌘N` / `Ctrl+Alt+N`.
3. Keep the suggested title, or type your own. The [Hub](/docs/getting-started/how-it-works/) can read the title, so do not put a secret or a private path in it.
4. Click **Create**.

The new workspace opens and shows the launcher. This is the form in which you [open the first tab](/docs/workspace/open-a-tab/).

{{< screenshot src="workspace-section-menu" alt="Menu of the Workspaces section with New Workspace, four repositories under New Workspace In, Filter Workspaces, Sort By, Collapse All, Expand All, and Locate Active Tab" caption="The menu beside Workspaces." >}}

There are two shorter ways:

- **From the launcher:** When you have no open workspace, LeapMux shows the launcher under the heading **Start a Workspace**. Open a tab there. LeapMux creates the workspace and gives it a title of three random words.
- **In a repository:** Choose a repository under **New Workspace In** in the same menu, and click **Create**. The launcher then starts in that folder, with the [Git mode](/docs/workspace/worktrees-and-branches/#the-five-git-modes) that you used there last. The menu lists up to eight repositories that your open tabs use.

## Find your way in the sidebar

{{< tip-of-the-day >}}
Click the crosshair beside Workspaces to show the current tab in the sidebar, even when its group is closed.
{{< /tip-of-the-day >}}

Below each workspace, the sidebar groups the tabs by location:

- A **checkout** is one working copy of a repository. Its row shows the repository and the branch, such as `payments-api · main`.
- A **folder** without Git shows its path.
- **Viewers** holds the tabs that belong to no folder, such as an image.

{{< screenshot src="sidebar-workspaces" alt="Left sidebar with three workspaces, one of them open with three checkouts and their tabs, the Archived section, two Workers, and the Usage section" caption="Each workspace lists its tabs below the repository and the branch that they use." >}}

A check mark shows the tab that you look at. The badge on the right of a workspace shows how many tabs are open. **No tabs** means the workspace still has a pinned checkout or folder. **Empty** means it has no tabs or pins.

| To | Do this |
| --- | --- |
| Go to a workspace | Click its title |
| Go to a tab in any workspace | Click the tab |
| Show the current tab in the sidebar | Click the crosshair beside **Workspaces** |
| Show another tab of the tab bar in the sidebar | Right-click the tab, and choose **Locate in Sidebar** |
| Rename a workspace | Double-click its title |
| Open the menu of a row | Click **`⋯`**, or right-click the row |
| Hide the workspaces that you do not need now | Choose **Filter Workspaces** in the menu of **Workspaces**, and type a part of the title |
| Change the order | Choose **Sort By** in the menu of **Workspaces** |

To put the workspaces in your own order, keep **Sort By → Manual** and drag a row. You cannot drag a row to another position while a filter or another sort order is active.

## See which tabs need you

{{< tip-of-the-day >}}
Press [[cmd:app.nextAttentionTab]] to go to the next tab that needs you, in any workspace.
{{< /tip-of-the-day >}}

LeapMux shows a list of updates below the **Workspaces** heading. It covers all your workspaces that are not archived, with the most urgent items first:

1. Agents that wait for a permission, an answer, or the approval of a plan.
2. Errors, and terminals that ended.
3. Completed turns, and new activity in terminals. A turn is the work of an agent from your message to its last reply.

Click an item to go to its tab, or press `⇧⌘A` / `Ctrl+Shift+A` for the next one. The list shows two items. Click **Show N More** to see the rest.

A request stays in the list until you answer it or the agent cancels it. To remove another item, click **×**. When the list has more than two items, **Clear Done** removes all items of the third group.

The list does not show an error or an update of a tab that is on your screen. It also skips [muted and delegated tabs](/docs/workspace/tabs/#tab-notifications), except when a delegated child waits for an approval prompt or a question and its parent stops or stays idle.

Click the bell beside **Workspaces** to hide or show the list. The bell disappears when the list is empty. A crossed-out bell means that the turn-end sound is off.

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

You can also pin a repository when you create a workspace for it. Select **Pin this checkout** in the dialog.

{{< screenshot src="new-workspace-dialog" alt="New Workspace dialog with the title Rate limit middleware, the path of a repository, and the checkbox Pin this checkout" caption="The dialog shows the path and the pin only when you chose a repository in the menu." >}}

## Archive or delete a workspace

{{< tip-of-the-day >}}
Archive a workspace to stop its agents and terminals and still read their transcripts. Unarchive it later to continue.
{{< /tip-of-the-day >}}

Archive a workspace when you want to keep its transcripts. Delete it when you do not need them.

| | **Archive** | **Delete** |
| --- | --- | --- |
| Running agents and terminals | Stop | Stop |
| Tabs, transcripts, and layout | Stay, read-only | Gone |
| Files, branches, and worktrees | Stay on disk | Stay on disk |
| Way back | **Unarchive** | None |

{{< callout type="warning" >}}
You cannot undo the deletion of a workspace.
{{< /callout >}}

1. Open the **`⋯`** menu of the workspace.
2. Choose **Archive** or **Delete**.
3. Confirm the dialog.

You can also drag the workspace onto the **Archived** section. The same dialog then opens.

If a machine is offline at that moment, its agents and terminals stop when it connects again.

An archived workspace moves to the **Archived** section. You can read its transcripts, but you cannot send a message, open a tab, or change a branch.

To continue the work, choose **Unarchive** in the menu of the workspace. LeapMux starts its agents again and resumes their queues. The turn that the archive stopped does not continue, so tell the agent to go on. To start a new shell in a terminal, press `Enter` in it.

The **`⋯`** menu beside **Archived** has two more commands. **Unarchive All** restores every archived workspace. **Empty Archive…** deletes every archived workspace.

A deleted workspace leaves its worktrees on disk. To remove them, see [Clean up old worktrees](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees). For the other events that stop an agent, see [What Stops and What Keeps Running](/docs/machines/keep-agents-running/).

## Use a workspace on several devices

{{< tip-of-the-day >}}
Open the same workspace on a second device: the tabs and the layout follow you, and only the window that you used last plays the turn-end sound.
{{< /tip-of-the-day >}}

You see the same workspaces in every browser and every LeapMux Desktop that signs in to the same Hub with your account. A change on one device shows on the others at once. If two devices change the same thing at the same moment, the later change stays.

| Same on all devices | Separate on each device |
| --- | --- |
| Workspaces, their titles, their order, and their pins | The workspace, the tile, and the tab that you look at |
| Tabs and their titles | Text that you typed but did not send |
| Tiles, their sizes, and floating windows | [Drafts](/docs/workspace/open-a-tab/#drafts), and the list of closed tabs |
| Agents, terminals, and their output | The sort order, the filters, and the closed groups of the sidebar |

To open the workspaces of your computer on a phone or on another computer, see [Use a Phone or Another Computer](/docs/machines/phone-and-other-devices/).

LeapMux plays the turn-end sound only in the window that you used last. Each browser tab and each desktop window counts as one window, whatever workspace it shows. To keep one device quiet, do these steps on that device:

1. Open **Preferences → Notifications**.
2. Click **Account default** beside **Turn-end sound**, and choose **Override on This Device**. Without this step, your next choice applies to all your devices.
3. Choose **None**.

## If something goes wrong

### LeapMux did not confirm the new workspace

The connection to the Hub can fail while LeapMux creates a workspace. The workspace can exist although the dialog shows an error. Click **Retry Same Creation**. LeapMux sends the same request again, so you do not get a second workspace.

If the workspace opens without a layout, click **Retry Load**.

### A pinned location shows a warning

Point at the row to see the saved path and the reason. Then use the menu of the row.

| Label | Meaning | What to do |
| --- | --- | --- |
| **Missing** | The folder is not at the saved path. | Put the folder back, and choose **Retry**. |
| **Inaccessible** | LeapMux cannot read the folder. | Correct the permissions, and choose **Retry**. |
| **Replaced** | The path holds another folder or repository. | Open a tab there, pin the new row, and unpin the old row. |

When the Worker is offline, a pinned folder or checkout shows **Offline** on the right. You can still unpin it. When the Worker reconnects, you can open a tab there again.

If a workspace shows the button **Retry Pin Change**, the Hub did not confirm your last pin or unpin. Click the button to send it again.

### A second device does not show a change

1. Check that both devices use the same Hub and the same account.
2. Check that both devices show the same workspace.
3. Reload the page, or restart LeapMux Desktop, on the device that shows the old state.

## Related

- [Tabs](/docs/workspace/tabs/): close, reopen, and move the tabs of a workspace.
- [Worktrees and Branches](/docs/workspace/worktrees-and-branches/): give each agent its own copy of the repository.
- [Workspace and tab commands](/docs/reference/commands/workspaces-and-tabs/): create, archive, and export workspaces from a script.
