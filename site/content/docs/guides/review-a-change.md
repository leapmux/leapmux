---
title: "Review a Change and Send Comments"
description: "Read what an agent changed on a branch, comment on single lines, send all comments in one message, and then commit, push, and open a pull request."
type: docs
weight: 2
---

This guide shows how to review the work of an agent like the work of a colleague: read the diff, comment on lines, check the correction, and push the result.

{{< video-clip src="review-and-fix" alt="The diff of a change shows beside the chat. The reviewer drags down the line numbers of three lines, quotes them into the composer of the agent with a note, and the agent corrects the comparison while the diff follows the file." caption="The short way for one comment: quote the lines into your message, and watch the diff follow the correction." >}}

## Before you begin

- An agent changed files on a branch of a Git repository, and it finished its turn. It does not matter whether the agent committed the change.

## Review the change in the app

{{< tip-of-the-day >}}
Choose Branch in the Files section, and write a comment on lines of several files. The agent then reads all of your comments in one message.
{{< /tip-of-the-day >}}

1. Select the tab of the agent. The **Files** section on the right shows the folder of that agent. If the right sidebar is hidden, press `⌥⌘]` / `Ctrl+Alt+]`.
2. Choose **Branch**. The list shows each file that differs from the base branch, such as `main`: the commits of the branch, the changes without a commit, and the new files.
3. Click a file. Its diff opens in a tab. To see the chat at the same time, click **Split Vertically** on the tab bar. Right-click the file tab, choose **Move to Tile**, and select the empty tile.
4. Drag down the line numbers of the lines that you want to discuss — including deleted and added lines together — and click **Comment** in the small toolbar. Write your comment in Markdown inside the inline card, optionally click **Attach File**, and click **Add Comment**. For example:

   ```text
   This comparison stops at the first different character. Use a comparison in constant time, and add a test.
   ```

   The comment is a draft. The agent does not get it yet. You can also select text in rendered Markdown, an HTML preview, an artifact, a chat message, or a terminal to add a draft comment there.

   When you do not understand the lines, click **Ask in Side Chat…** in place of **Comment**. **Add as Comment** below the answer starts a comment with the text of the answer. See [Ask in a side chat](/docs/agents/chat/#ask-in-a-side-chat).
5. After you read the whole file, turn on **Mark Viewed** above the diff. The list then shows how many files you viewed.
6. Repeat steps 3 to 5 for the other files.
7. Open **Drafts** in the title bar or below a file to inspect, edit, or jump to your drafts from any tab, choose the recipient in the **Target Agent** menu, and click the send button (such as **Send 3 Comments**). The agent gets one message with every comment, each with its location, quoted excerpt, and attachments. Large batches split automatically into ordered parts.
8. Watch the diff. It follows the file, so you see the correction as soon as the agent saves it.
9. A file that changes after you marked it loses the badge **Viewed** in the list. Open it again, and click **Since Last Review** below the file. The diff then shows only what changed after your mark.
10. Click **New Terminal**, open the terminal in the same folder, and run the check of your project, for example `npm test`.

Repeat this until you agree with the change. To send lines with one message of your own instead, click **Quote** in place of **Comment**. [Files and Diffs](/docs/workspace/files-and-diffs/#send-lines-to-an-agent) explains this.

When three or more workspaces wait for your review, the left sidebar shows a note, such as **127 unreviewed lines in 4 workspaces**. Click the note to see the number of unreviewed lines in each workspace, and choose a workspace to open the list of its changed files in **Branch**. See [See what you did not review](/docs/workspace/attention/#see-what-you-did-not-review).

## Choose the base branch

LeapMux compares the branch with the commit where it left the base branch. So a change that somebody else made on `main` later does not appear.

The base branch is the default branch of `origin`. Without a remote repository, it is `main` or `master`. To choose another one, click the text above the list, such as **4 changed since main**, and select a branch. LeapMux keeps your choice for this checkout on this device.

## Commit, push, and open a pull request

Ask the agent. It knows the change, so it can write the commit message:

```text
Commit this change with a short message that says why. Then push the branch.
```

LeapMux has no command for a pull request. Ask the agent to open one, or run the tool of your Git host in a terminal tab. With the GitHub CLI, for example:

```sh
gh pr create --fill
```

When you close the last tab of a worktree, LeapMux asks what to do with the folder and the branch. [Close and Delete Worktrees](/docs/workspace/close-and-delete-worktrees/) explains each choice.

## From the command line

Open a terminal tab of LeapMux in the folder of the agent. List the files of the branch, and read the diff. `--base` selects the base branch:

```sh
leapmux git review status --base main
leapmux git diff --base main
```

Write a comment on lines 12 to 14 of a file, and mark another file as viewed. Your comments and marks are the same in the app and on the command line:

```sh
leapmux git review comment create src/login.js:12-14 "Use a comparison in constant time, and add a test."
leapmux git review mark src/session.js
```

Send all comments. Replace `rate-limit` with the title of your agent:

```sh
leapmux git review send title:rate-limit
```

When a file changes after you marked it, this command shows only the later change:

```sh
leapmux git review diff
```

Check the result, commit it, and push the branch:

```sh
npm test
leapmux git commit --all --message "Compare the token in constant time"
leapmux git push
```

## Next steps

- [Get a Second Opinion](/docs/guides/second-opinion-review/) — let another agent review the change before you do.
- [Files and Diffs](/docs/workspace/files-and-diffs/) — staged changes, the split view, and other file types.
- [Commands for Git](/docs/reference/commands/git-and-files/#leapmux-git-review) — every option of `leapmux git review`.
- [Verify Parallel Work Before You Merge](/docs/guides/verify-parallel-work/) — check the changes of several agents together.
