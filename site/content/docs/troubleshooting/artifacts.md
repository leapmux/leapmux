---
title: "Fix Artifact Problems"
description: "What to do when an agent cannot publish an artifact, a table shows an error, a link to a version does not open, or an HTML preview does not run."
type: docs
weight: 6
---

Each heading is a problem that you see. For normal use, see [Artifacts](/docs/workspace/artifacts/) and [Artifact Groups](/docs/workspace/artifact-groups/).

## An agent or a terminal cannot publish an artifact

`leapmux artifact publish` or `leapmux artifact revise` fails.

**Cause:** One of these conditions holds:

- The command runs outside a LeapMux tab, or in the Quake terminal.
- The agent runs the command after its turn ended.
- The sandbox of the agent does not let the command reach LeapMux.
- The file is empty or larger than 10 MiB.
- LeapMux cannot find the kind from the name of the file.

**Fix:**

1. In the tab that fails, print the variable that connects a command to LeapMux:

   ```sh
   echo "$LEAPMUX_CONTROL_SOCK"
   ```

   An empty line means that the command does not run in a LeapMux tab. Run it from an agent tab or a terminal tab.

2. When the turn of the agent ended, send a message that asks the agent to publish the file.
3. When the agent has no permission to use the socket, allow the command in its approval prompt. You can also change the sandbox settings of the agent.
4. When the message asks for `--kind`, add the kind, such as `--kind markdown`. `leapmux artifact publish --help` lists all kinds.

## An artifact group is too large to publish

`leapmux artifact group publish` or `leapmux artifact group revise` fails, and the message gives a limit.

**Cause:** One of these conditions holds:

- The group has more than 200 artifacts, more than 64 subgroups, or more than 8 levels of folders.
- One command publishes more than 50 MiB, or the whole group holds more than 100 MiB.
- One file is empty or larger than 10 MiB.

**Fix:**

1. Leave out the files that you do not need, such as with `--exclude "*.log"`.
2. For the limit of one command, publish a part of the files first. Add the others with `leapmux artifact group revise <group> <folder>`.
3. When the group is still too large, publish several groups.

## A new version is refused because the source is unavailable

`leapmux artifact revise` fails with **artifact source or revision is unavailable**.

**Cause:** The workspace of the tab that published this version is archived. A command in another tab cannot use that version, with or without `--fork`. LeapMux can also have deleted the artifact.

**Fix:** Unarchive the workspace, and run the command again. Or publish the file as a new artifact with `leapmux artifact publish`.

## A table shows an error instead of rows

A CSV or TSV artifact shows an error with a record number and a field number.

**Cause:** The table breaks one of these rules:

- The first line is a header.
- Each row has as many fields as the header.
- A field that holds a separator, a quote mark, or a line break is inside quote marks.
- The table has at most 2,000 rows, 128 columns, and 20,000 cells.

**Fix:** Correct the row that the message gives, and publish the file again. To see the exact file, click **Download Original**.

## A link to a version does not open {#a-revision-link-does-not-open}

LeapMux shows **Cannot open the artifact link**.

**Cause:** One of these conditions holds:

- You are not signed in to the account that made the link.
- The machine that holds the artifact is offline.
- LeapMux deleted the artifact.

**Fix:**

1. Sign in with the account that made the link. A link does not work for another account.
2. Look at the **Workers** section of the left sidebar, which lists your machines. When the machine is offline, start LeapMux there.
3. Click **Retry**.

If the link still fails, search for the title in the **Artifacts** section. LeapMux can delete an artifact that nothing uses, see [Hide and delete](/docs/workspace/artifacts/#hide-and-delete).

## The Message button does not find the message

You click **Message** in an artifact tab, and the tab says **The source message is unavailable. The saved version is still here.** Or the button is missing.

**Cause:** The message that published the artifact no longer exists. An artifact that you saved from a file, or that a terminal published, never had a message.

**Fix:** Nothing is lost. You can read, quote, and download the artifact.

## An HTML preview stays static or does not run

There is no **Run Preview** button, or the preview stops with a message.

**Cause:** The page has no script, or it uses something that the isolated preview does not support. Examples are a canvas, an external file, and a very large document.

**Fix:** Read the message above the preview. Then click **Open in Offline Browser Tab** to see the page in a real browser without a network connection. To correct the page, open its **Source**.

## A PDF does not show

**Cause:** The PDF has a password. LeapMux cannot show such a file.

**Fix:** Click **Download Original**, and open the file on your device.

## A download says that the Git file changed

You download the **HEAD** version or the staged copy of an HTML file, and LeapMux shows **The selected Git file changed. Refresh it and try again.**

**Cause:** Somebody committed or staged a new version while the file was open.

**Fix:** Click **Working**, then click **HEAD** again, and start the download. For the staged copy, run `leapmux file open <path> --view-mode staged` again.
