---
title: "Review a Change and Send Comments"
description: "Read the diff of an agent's change, send single lines back with a comment, watch the agent correct them, and then commit, push, and open a pull request."
type: docs
weight: 2
---

This guide shows how to review the work of an agent like the work of a colleague: read the diff, comment on lines, check the correction, and push the result.

{{< video-clip src="review-and-fix" alt="The diff of a change shows beside the chat. The reviewer drags down the line numbers of three lines, quotes them into the composer of the agent with a note, and the agent corrects the comparison while the diff follows the file." caption="Drag down the line numbers, quote the lines with a note, and watch the diff follow the correction." >}}

## Before you begin

- An agent changed files in a Git repository and finished its turn.
- The change is not committed. LeapMux compares the files with the last commit, so a committed change shows no diff. For that case, see [The agent already committed](#the-agent-already-committed).

## Review the change in the app

{{< tip-of-the-day >}}
Quote lines from several files before you send. The agent then reads all of your comments in one message.
{{< /tip-of-the-day >}}

1. Select the tab of the agent. The **Files** section on the right shows the folder of that agent. If the right sidebar is hidden, press `⇧⌘]` / `Ctrl+Shift+]`.
2. Choose **Changed**. The list shows each changed file and each new file.
3. Click a file. Its diff opens in a tab. To see the chat at the same time, click **Split Vertically** on the tab bar, and drag the tab of the file onto the tab bar of the new tile.
4. Drag down the line numbers of the lines that you want to discuss, and click **Quote**. The path, the line numbers, and the code go into the composer, which is the message box of the agent.
5. Write your comment below the quoted lines, for example:

   ```text
   This comparison stops at the first different character. Use a comparison in constant time, and add a test.
   ```

6. Repeat steps 3 to 5 for other lines. Then click **Send**.
7. Watch the diff. It follows the file, so you see the correction as soon as the agent saves it.
8. Click **New Terminal**, open the terminal in the same folder, and run the check of your project, for example `npm test`.

Repeat this until you agree with the change.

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

## The agent already committed

The **Changed** list is then empty. Open a terminal tab in the folder of the agent, and compare the branch with `main`:

```sh
leapmux git diff --base main
```

The output also holds the changes without a commit. Send your comments with the path and the line number. To see the next change in the **Changed** list, tell the agent not to commit before you reviewed it.

## From the command line

Open a terminal tab of LeapMux in the folder of the agent. Read the diff, and list your agents:

```sh
leapmux git diff --base main
leapmux agent list
```

Send a comment. Replace `rate-limit` with the title of your agent. `--wait` prints the answer when the agent finishes:

```sh
leapmux agent send title:rate-limit "In src/login.js, use a comparison in constant time, and add a test." --wait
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
- [Verify Parallel Work Before You Merge](/docs/guides/verify-parallel-work/) — check the changes of several agents together.
