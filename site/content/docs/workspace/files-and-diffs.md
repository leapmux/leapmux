---
title: "Files and Diffs"
description: "See what an agent changed, compare versions of a file, send lines back to the agent with a comment, and preview Markdown, images, and HTML."
type: docs
weight: 8
---

The **Files** section of the right sidebar shows the folder of the active tab, on the machine where that tab runs. Use it to see what an agent changed, to read a file, and to send lines back to the agent with a comment.

You cannot edit a file here. Ask an agent, or use an editor in a [terminal tab](/docs/workspace/terminals/).

## See what an agent changed

{{< tip-of-the-day >}}
Choose Changes in the Files section, then Flat List, to see only the files that an agent changed, without the folders.
{{< /tip-of-the-day >}}

1. Select the tab of the agent. **Files** then shows the folder of that agent.
2. Choose **Changes** at the top of the section. The list shows each file that differs from the last commit, and each new file.
3. Click a file. It opens in a tab as a diff between the last commit (`HEAD`) and the file on disk.
4. Click **Split** to see the two versions side by side, or **Unified** to see them in one column. **Preferences → Appearance → Diff view** sets the layout of the next diffs that you open.

{{< screenshot src="file-browser-diff" alt="The Files section with the Changes filter, which lists three changed files with the numbers of added and deleted lines. A diff of backoff.go is open beside it." caption="The Changes filter lists the files that differ from the last commit. A click opens the diff." >}}

The diff follows the file: when the agent changes the file again, the open tab shows the new version.

To review a change from start to end, including the commit, see [Review a Change and Send Comments](/docs/guides/review-a-change/).

### Staged and unstaged changes

The filter that you choose at the top of the section sets what a click opens. **Branch** and **Changes** show live file counts:

| Filter | Files in the list | A click opens |
| --- | --- | --- |
| **All** | Every file | The file as it is on disk |
| **Branch** | Files that differ from the base branch: commits, changes without a commit, and new files | The version that the branch started from, compared with the file on disk |
| **Changes** | Files with uncommitted changes, and new files | `HEAD` compared with the file on disk |

When the repository has staged changes, **Changes** shows **All**, **Staged**, and **Unstaged** buttons below the filter bar. Choosing **Staged** shows only staged files and opens `HEAD` compared with the staged copy; choosing **Unstaged** shows only unstaged files and opens `HEAD` compared with the file on disk.

In the tab, **Base** shows the version that the branch started from, **HEAD** shows the last committed version, and **Working** shows the file on disk.

{{< tip-of-the-day >}}
When a file has staged and unstaged changes, choose vs Staged in the diff to see exactly what the next commit holds.
{{< /tip-of-the-day >}}

When a file has both staged and unstaged changes, two more buttons appear. **vs Working** compares `HEAD` with the file on disk. **vs Staged** compares `HEAD` with the staged copy, which is what the next commit holds.

{{< screenshot src="file-browser-split-diff" alt="A diff in the Split view. The toolbar above it shows Base, HEAD, Working, Unified, Split, vs Working, vs Staged, and Mark Viewed." caption="The buttons above a file choose the version, the layout, and the comparison." >}}

### Everything that a branch changes

{{< tip-of-the-day >}}
Choose Branch in the Files section to see the commits of an agent and its changes without a commit in one list.
{{< /tip-of-the-day >}}

Choose **Branch** when an agent commits its work. The text above the list shows the number of files and the base branch, such as **4 changed since main**. Click it to [choose another base branch](/docs/guides/review-a-change/#choose-the-base-branch).

- **Mark Viewed** above a diff marks a file that you read. The mark holds for the content that the file has now. After the next change, the tab of the file says **Changed since last review**, and **Since Last Review** shows only that change.
- Both **Branch** and **Changes** start in **Tree View** and share the **Tree View** / **Flat List** toggle. In **Branch**, **Sort By → Review Risk** orders files for a review: first database schemas and API definitions, then build files and lock files, then source code, tests, and documents.
- **Comment** in the toolbar of a selection writes a draft comment with Markdown and optional file attachments on diffs (including deleted and added lines together), source files, rendered Markdown, HTML previews, artifacts, chat messages, or terminal output. Code and diff comments appear inline below the commented lines; comments on rendered prose, artifacts, and chat messages appear as highlights with a pin. A comment on terminal output appears only in **Drafts**. Open **Drafts** in the title bar or below a file to filter, jump to, edit, or send your drafts to a chosen agent. A comment on lines shows in each view with the version of these lines. For example, a comment on an added line of a diff against the file on disk also shows in **Working**. The editor of a comment that you did not save follows the same rule and keeps its text. When the lines of a comment no longer hold the text that you commented on, for example after an edit by the agent, the comment stays at its line and shows **Anchor moved** and the text that you commented on. While the file is open, **Drafts** shows the same badge. When a view cannot show a comment, the bar below the file says why: **1 comment in another version**, **1 comment on a line not shown here**, or **1 comment past the shown part**. An unsaved comment shows there as **1 unsaved comment**. Click **Show** there to go to the comment.

Your viewed marks belong to the branch, and your draft comments stay scoped to the workspace across every tab — including folders outside Git and checkouts with a detached HEAD. You see them on every device, and `leapmux git review` uses the same branch comments and marks. A change on another device or on the command line shows immediately. Marking a file as viewed still requires a checked-out branch, so **Mark Viewed** is disabled on a detached HEAD.

{{< screenshot src="branch-review-comments" alt="The Files section with the Branch filter showing 3 changed since main and 1 of 3 viewed, next to a diff of backoff.go with Mark Viewed, a draft review comment on lines 18-19, and the Send 2 Comments button." caption="Branch lists every file changed on the branch, tracks Viewed marks, and queues draft review comments to send together." >}}

## Send lines to an agent

{{< tip-of-the-day >}}
Drag down the line numbers of a diff and click Quote. The agent gets the path, the line numbers, and the code, and you add your comment.
{{< /tip-of-the-day >}}

1. Drag down the line numbers of a file or a diff to select whole lines. You can also select a part of the text.
2. Click **Quote** in the small toolbar that appears. Point at the button first to see which agent receives the lines.
3. The composer, the message box below the chat, now holds the path, the line numbers, and the lines. Write your comment below them, and send the message.

LeapMux chooses an agent that is on your screen and works in the same checkout, which is the same copy of the repository. Without one, it chooses the agent that you used last.

**Paste into Chat** in the same toolbar inserts the same text without quote marks. **Copy** puts it on your clipboard.

To ask about the lines without a message to the agent, click **Ask in Side Chat…**. The [side chat](/docs/agents/side-chats/) opens below the lines.

{{< screenshot src="side-chat-inline" alt="A diff of a Go file with a side chat below two added lines. It shows two questions with their answers and the field for a follow-up." >}}

To refer to a whole file, open its **`⋯`** menu and choose **Mention in Chat**. This adds the path to your message, such as `@src/app.ts`.

## Find a file

{{< tip-of-the-day >}}
Refresh the Files section with [[cmd:app.refreshDirectoryTree]], and show or hide dotfiles with [[cmd:app.toggleHiddenFiles]].
{{< /tip-of-the-day >}}

Type in the search box above the file list to filter by file name or path in **All**, **Branch**, or **Changes**. Searching in **All** finds matching files inside unopened folders as well; press `Escape` to clear the filter.

LeapMux reads the folder again each time an agent finishes a turn. To read it at another time, click **Refresh** (`⌘R` / `Ctrl+R`).

The icons in the header of the section do the rest:

- **Locate Active File** shows the file of the active tab in the tree.
- **Collapse All** closes all folders.
- **Hide Hidden Files** and **Show Hidden Files** (`⇧⌘H` / `Ctrl+Shift+H`) hide and show files such as `.env`. LeapMux shows them by default.
- **Sort By** orders the files by name, change date, size, type, or (in **Branch**) **Review Risk**.
- **Tree View** and **Flat List** switch the layout of **Branch** and **Changes** and remember your choice across both tabs.

An agent can have [more than one folder](/docs/agents/start-an-agent/). A menu above the tree then chooses the folder that **Files** shows.

The color of an icon shows the state of a file. Green is a new or staged file, amber is a changed file, and red is a merge conflict. The numbers beside a name count the changes: `+16 -9 *1` means 16 added lines, 9 deleted lines, and 1 new file.

A folder with more than 256 entries shows the first 256 by name.

### Actions on a file or a folder

{{< tip-of-the-day >}}
Open the `⋯` menu of a folder and choose Open a Terminal Tab Here to start a shell in that folder.
{{< /tip-of-the-day >}}

The **`⋯`** menu of a row has these actions:

- **Mention in Chat** adds the path to your message to an agent.
- **Open as Child Tab…** opens the file below another tab in the sidebar.
- **Open a Terminal Tab Here** starts a shell in the folder.
- **Copy Path** and **Copy Relative Path** copy the path.
- **Download** saves the file on your device. LeapMux Desktop has **Save As…** and **Save to Downloads** instead.

{{< screenshot src="file-context-menu" alt="The menu of a file in the Files section, with its size and change date, Mention in Chat, Open as Child Tab, Copy Path, Copy Relative Path, and Download." caption="The menu of a file also shows its size and the time of its last change." >}}

## Read a file

| Type | What you see | Limit |
| --- | --- | --- |
| Text and code | The text with line numbers and colors | The first 1 MiB, and at most 16,384 lines |
| Markdown | **Rendered View**, **Side-by-Side View**, or **Source View** | The first 1 MiB |
| Image | The image, which you can zoom and move | 5.25 MiB |
| SVG | The image, the source, or both | 5.25 MiB |
| HTML | **Preview** or **Source** | 10 MiB for the preview |
| Any other file | A download button, and **Show Anyway** for the bytes | |

LeapMux cuts a line after 1,000 characters. A button at the cut shows the rest of the line.

{{< screenshot src="file-viewer-markdown" alt="A README file in the side-by-side view, with the rendered text on the left and the Markdown source on the right. Three icons at the top right switch the view." caption="Three icons switch a Markdown or SVG file between the rendered view, both views, and the source." >}}

In **Rendered View** and **Side-by-Side View**, a long Markdown file with two or more headings shows a floating **Contents** panel at the top right. It highlights your current section as you scroll, and a click jumps directly to that heading. On a wide pane the panel opens expanded, and **Minimize Table of Contents** collapses it to a **Show Table of Contents** icon button and remembers your choice for other files. On a narrow pane it starts minimized.

To zoom an image, hold `⌘` or `Ctrl` and turn the scroll wheel, or pinch. Drag to move it.

### HTML files

{{< tip-of-the-day >}}
Open an `.html` file from the Files section to see it as a page. Click Run Preview when the page needs its script.
{{< /tip-of-the-day >}}

An HTML file opens as a page without scripts. Click **Run Preview** to run a simple script in an isolated preview. When the file changes, LeapMux stops the script and shows the new version.

The preview supports only a part of HTML and CSS. To see the complete page, click the globe icon, **Open in Offline Browser Tab**. The page then runs in a real browser without a network connection. It is a copy of this moment and does not follow later changes. For a page that needs a server, open your dev server in a [browser tab](/docs/workspace/browser/).

## Keep a version of a file

**Save as Artifact** at the top of a file saves the content as an [artifact](/docs/workspace/artifacts/). An artifact keeps each version that you save, also after the file changes or disappears. In a diff, click **Working** or **HEAD** first, because LeapMux saves one version of the file and not the diff.

## If something goes wrong

- **The filters are missing:** The folder is not in a Git repository. If you chose the folder in a launcher and did not open the tab yet, click **Refresh** first.
- **You do not see your last changes:** Click **Refresh**.
- **You want to read the staged copy as a file:** No button shows it. Run `leapmux file open <path> --view-mode staged` in a terminal tab.
- **A file disappeared while its tab was open:** Leave the tab open. It shows the file again when the file returns.
- **You need a file from the scratch folder of an agent that you closed:** Click **New Agent**, open the folder menu, and choose **Previous Scratch Folders**. Choose the folder and open the agent. **Files** then shows the folder.

## Related

- [Review a Change and Send Comments](/docs/guides/review-a-change/): from the diff to the commit.
- [Worktrees and Branches](/docs/workspace/worktrees-and-branches/): where the changes of each agent are, and how to push them.
- [Artifacts](/docs/workspace/artifacts/): save, compare, and quote results.
