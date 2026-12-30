---
title: "Workspaces"
description: "Create a workspace, find a tab in the sidebar, group your workspaces by repository, pin folders, and use one workspace on several devices."
type: docs
weight: 1
---

A **workspace** holds the tabs of one piece of work, such as a feature or a bug fix. Its tabs can use any folder on any of your machines. This page shows how to create a workspace, how to find a tab in it, and how to keep the sidebar in order.

You look at one workspace at a time. The agents and terminals of your other workspaces continue to run. A workspace belongs to your account, and you cannot share it with another person. [Your machines keep its title](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles), and the Hub cannot read it.

## Create a workspace

{{< tip-of-the-day >}}
Start a workspace in a repository that you already use: open the `⋯` menu of Workspaces and choose the repository under New Workspace In.
{{< /tip-of-the-day >}}

You start a workspace with its first tab. LeapMux creates the workspace when that tab opens.

1. Click **New Workspace** (**+**) beside **Workspaces** in the left sidebar, or press `⌥⌘N` / `Ctrl+Alt+N`. The launcher opens with a greeting above the form. Each new draft gets a random greeting.
2. Choose the machine and the folder, and [open the first tab](/docs/workspace/open-a-tab/).

{{< screenshot src="workspace-launcher" alt="The launcher with the buttons for the machine, the folder, and Scratch, a message for the agent, and a note that the first tab opens in a new workspace" caption="The first tab opens in a new workspace." >}}

The new workspace opens, and the sidebar shows its title. LeapMux takes the title from the first of these that exists:

1. The start of your message to the agent.
2. The first command of a terminal.
3. The branch of a new worktree.
4. The name of the folder.

To change the title, double-click it. One of your machines must be online for this. If you go to another workspace before you open the tab, LeapMux creates no workspace. It keeps the text that you typed in the launcher.

The **`⋯`** menu beside **Workspaces** has more ways to start:

- **In a repository:** Choose a repository under **New Workspace In**. The launcher then starts in that folder, with the [Git mode](/docs/workspace/worktrees-and-branches/#the-five-git-modes) that you used there last. The menu lists up to eight repositories that your open tabs use.
- **Without a project:** Choose **New Scratch Agent** or **New Scratch Terminal**. The launcher then uses a [scratch folder](/docs/agents/start-an-agent/#work-without-a-project). The button with a box beside **Workspaces** does the same as **New Scratch Agent**. In a wide sidebar, this button shows **Scratch**.
- **On a schedule or a check:** Choose **New Automation…** to create an [Automation](/docs/automations/) with its own workspace.

{{< screenshot src="workspace-section-menu" alt="Menu of the Workspaces section with New Workspace, New Scratch Agent, New Scratch Terminal, New Automation…, repositories under New Workspace In, Filter Workspaces, Compact Indentation, sort choices for workspaces, checkouts and folders, and tabs, Collapse All, Expand All, Locate Active Tab, and Memory…" caption="The menu beside Workspaces." >}}

## Find your way in the sidebar

{{< tip-of-the-day >}}
Click the crosshair beside Workspaces to show the current tab in the sidebar, even when its group is closed.
{{< /tip-of-the-day >}}

The sidebar lists pinned workspaces first, under **Pinned**. A line separates them from the other workspaces. Below each workspace, it groups the tabs by location:

- A **checkout** is one working copy of a repository. Its row shows the repository and the branch, such as `payments-api · main`.
- A **folder** without Git shows its path.
- A **scratch folder** shows `Scratch` and the name of its machine.
- **Viewers** holds the tabs that belong to no folder, such as an image.

Many workspaces have only one location. The row of the workspace then shows the location also, such as `Fix the login · fix-login`, and the tabs follow directly below. When the location has the same text as the title, the row shows it once.

{{< screenshot src="sidebar-workspaces" alt="Left sidebar with three workspaces, one of them open with three checkouts and their tabs, the Archived section, two Workers, and the Usage section" caption="Each workspace lists its tabs below the repository and the branch that they use." >}}

A check mark shows the tab that you look at. The badge on the right of a workspace shows how many tabs are open. **No tabs** means the workspace still has a pinned checkout or folder. **Empty** means it has no tabs or pins.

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
| Hide the workspaces that you do not need now | Choose **Filter Workspaces** in the menu of **Workspaces**, and type a part of the title (or repository name when **Group by Repository** is on) |
| Change the order | Open the menu beside **Workspaces** and choose a level under **Sort By** |
| Give the titles more room | Choose **Compact Indentation** in the menu of **Workspaces**. It changes **Files** also. |
| Put a finished workspace away | [Archive or delete it](/docs/workspace/archive-and-delete/) |

The list below the **Workspaces** heading holds the [tabs that need you](/docs/workspace/attention/), from every workspace.

### Arrange the rows

Open the **`⋯`** menu beside **Workspaces** or **Archived**. Under **Sort By**, choose a level. Each level starts on **Manual**.

| Level | What you can arrange | Other choices |
| --- | --- | --- |
| **Workspaces** | Workspaces in the same section and group, with pinned workspaces first | **Name**, **Recently active**, **Created** |
| **Checkouts and Folders** | Locations in the same workspace, including empty pinned locations | **Checkouts first**, **Name**, **Worker** |
| **Tabs** | Tabs in the same location or under the same parent, with pinned tabs first | **Title**, **Type**, **Created** |

For example, choose **Title** for **Tabs** and leave **Checkouts and Folders** on **Manual**. Drag a folder above a checkout. The tabs of the folder move with it and stay in alphabetical order. They keep their tiles and folders.

On a touch screen, drag the grip at the right of a row. Swipe the label to scroll. With the keyboard, focus a row and press `⌥↑` or `⌥↓` / `Alt+↑` or `Alt+↓`. To move a workspace, clear the filter first. A filter does not prevent you from [arranging tabs](/docs/workspace/tabs/#move-a-tab) in a visible workspace.

Until you arrange the locations, LeapMux lists checkouts before folders. After you arrange them, a new location goes last. A branch switch keeps the checkout in place. A location without a pin disappears when its last top-level tab leaves.

In an open archived workspace you can change the order of locations and tabs. You cannot change a tab’s parent, pin, tile, or workspace. Arranging the rows leaves agents, terminals, and Automations stopped.

## Group the workspaces by repository

{{< tip-of-the-day >}}
To see your work by repository, choose Workspaces under Sort By and turn on Group by Repository.
{{< /tip-of-the-day >}}

To show the workspaces of each repository together, open the **`⋯`** menu beside **Workspaces**, and choose **Workspaces → Group by Repository** under **Sort By**.

{{< screenshot src="workspaces-by-repository" alt="The sidebar with one group for each repository, and the groups Several repositories and No repository below them" caption="Each workspace stands in the group of its repository." >}}

The folders of its tabs and its [pinned folders](#pin-a-repository-or-a-folder) decide the group of a workspace, so you cannot drag it to another group. Three more groups follow the repositories:

- **Several repositories** holds the workspaces with tabs or pinned folders in more than one repository.
- **No repository** holds the workspaces whose folders are not in Git.
- **Repository not known** appears only while a machine is offline, and only when this browser never saw its folders.

Click the header of a group to close it. Pinned workspaces stay under **Pinned**, and the archive has no groups. `leapmux workspace list --by-repository` prints the same groups.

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

## Use a workspace on several devices

{{< tip-of-the-day >}}
Open the same workspace on a second device: the tabs and the layout follow you.
{{< /tip-of-the-day >}}

You see the same workspaces in every browser and every LeapMux Desktop that signs in to the same Hub with your account. The Hub shares the manual order. On each device, **Workspaces** and **Archived** share that device’s three sort choices. Choose **Manual** again to see changes that another device made to the order.

| Same on all devices | Separate on each device |
| --- | --- |
| Workspaces, their titles, and their pins | The workspace, the tile, and the tab that you look at |
| Tabs, their titles, and the manual order at all three levels | Text that you typed but did not send |
| Tiles, their sizes, and floating windows | [Drafts](/docs/workspace/open-a-tab/#drafts) |
| Agents, terminals, and their output | The three sort choices, filters, and groups of the sidebar |
| The [shared memory](/docs/workspace/shared-memory/) | The list of closed tabs |

To open the workspaces of your computer on a phone or on another computer, see [Use a Phone or Another Computer](/docs/machines/phone-and-other-devices/).

Only the window that you used last [plays the turn-end sound](/docs/workspace/attention/#hear-when-a-turn-ends).

## If something goes wrong

### LeapMux did not confirm the new workspace

The connection to the Hub can fail while LeapMux creates a workspace. The launcher then shows the error and keeps your text. Start the tab again. When the workspace exists already, LeapMux uses it, so you do not get a second one.

If the workspace opens without a layout, click **Retry Load**.

### A workspace has no title

Your machines keep the titles. A browser that already loaded a title keeps showing it offline; otherwise, when no machine is online, the row shows how many tabs of each type the workspace has, such as "2 agents, 1 terminal". You can still open the workspace. Start one of your machines to see the titles again.

### A pinned location shows a warning

Point at the row to see the saved path and the reason. Then use the menu of the row.

| Label | Meaning | What to do |
| --- | --- | --- |
| **Missing** | The folder is not at the saved path. | Put the folder back, and choose **Retry**. |
| **Inaccessible** | LeapMux cannot read the folder. | Correct the permissions, and choose **Retry**. |
| **Replaced** | The path holds another folder or repository. | Open a tab there, pin the new row, and unpin the old row. |

When the Worker is offline, a pinned folder or checkout shows **Offline** on the right. You can still unpin it. If this device already identified the location, you can move it among other known locations. A pin that shows only **Pinned location** has no grip. Start the Worker to identify it or to open a tab there.

If a workspace shows the button **Retry Pin Change**, the Hub did not confirm your last pin or unpin. Click the button to send it again.

### A second device does not show a change

1. Check that both devices use the same Hub and the same account.
2. Check that both devices show the same workspace.
3. Reload the page, or restart LeapMux Desktop, on the device that shows the old state.

## Related

- [Tabs](/docs/workspace/tabs/): close, reopen, and move tabs, or give a checkout a workspace of its own.
- [Archive or Delete a Workspace](/docs/workspace/archive-and-delete/): put old work away.
- [Worktrees and Branches](/docs/workspace/worktrees-and-branches/): give each agent its own copy of the repository.
- [Workspace and tab commands](/docs/reference/commands/workspaces-and-tabs/): create, list, and archive workspaces from a script.
