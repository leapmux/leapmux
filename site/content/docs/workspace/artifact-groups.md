---
title: "Artifact Groups"
description: "Keep related screenshots, reports, and tables of an agent in one group. Step through its gallery, download it as a ZIP file, and publish a folder."
type: docs
weight: 12
---

An **artifact group** is a folder of related [artifacts](/docs/workspace/artifacts/), such as the screenshots and the report of one test run. It can hold subgroups, and each artifact in it keeps its own versions.

## Get a group from an agent

{{< tip-of-the-day >}}
Ask an agent to publish a folder of screenshots as one artifact group. You get one card in the chat, and a gallery that you can step through.
{{< /tip-of-the-day >}}

1. Ask for several related results, for example:

   ```text
   Take screenshots of each checkout step on a desktop and on a phone, and publish them as one artifact group.
   ```

2. One card for the whole group appears in the chat, with small pictures of its first images. Click a picture to preview it over the chat. To preview another file, click **View Contents**, then click the file name. Click **Open in Tab** on the card to see the gallery.

In the preview, click **Previous Item** or **Next Item**, or press `[` or `]` to move through the whole group, including subgroups. Press `Esc` to return to the chat.

When the agent changes a file and publishes the folder again, the file gets a new version, and the group stays the same. An open tab shows the change without a reload.

## Look through a group

The tab of a group opens on its gallery. A list on the left shows its subgroups and its artifacts. In a narrow tile, the list moves above the gallery. On a phone, a menu at the top replaces the list.

- **Choose what you see:** **This Folder** shows the subgroups and the artifacts of one folder. **All Items** shows the artifacts of all subgroups together. The buttons below the title show only one kind, such as the images. **List** shows rows instead of pictures.
- **Open an artifact:** Click its card. The tab then shows the artifact with its versions, as a [tab of its own](/docs/workspace/artifacts/#read-and-compare) does. **Open in Tab** opens such a tab.
- **Go to the next one:** Click **Previous Item** or **Next Item**, or press `[` or `]`. You go through the artifacts that the gallery showed, so filter the gallery to images first to see only them. `Esc` goes back to the gallery.
- **Open a subgroup:** Click it in the gallery or in the list. **Open Group in Tab** opens it in a tab of its own.

The path above an artifact or subgroup starts with **Gallery**. Click it to return to the top of the group. If the path has too little space for the folder names, open **Parent Folders** (⋯) to choose a folder.

## Keep, link, and hide a group

- **Keep a copy:** Click **Download Archive** in the gallery. The ZIP file holds the newest version of each artifact, in the folders of the group.
- **Link to the group:** Click **Copy Group Link**. The link opens only for your own account.
- **Find it again:** The **Artifacts** section and the **Artifacts Library** show a group as one row. In the library, click the arrow in the row to see the content. A search also finds a file inside a group.
- **Hide it:** Select the row in the library and click **Hide**. This hides everything in the group. Links in the chat still work.

## Publish a folder from a command

An agent uses these commands during its turn, and you can use them in a terminal tab.

1. Publish a folder. Replace `<folder>` with its path. Each folder inside it becomes a subgroup.

   ```sh
   leapmux artifact group publish <folder> --title "Test run" --json
   ```

   The answer holds the `groupId`.

2. After you change some files, publish the same folder again. Replace `<group>` with the `groupId`.

   ```sh
   leapmux artifact group revise <group> <folder> --json
   ```

   Each file that changed gets a new version. A new file becomes a new artifact in the group.

3. Check the result:

   ```sh
   leapmux artifact group get <group> --json
   ```

These options help in a script:

- **Leave files out:** Pass `--exclude "*.log"`. LeapMux always leaves out `.git`.
- **Put artifacts that you published one by one into a group:** Pass `--artifact <artifact>` for each artifact, with or without a folder. Each one moves into the group with all its versions. It keeps its file name, or uses its title when it has no file name. When the group already has that name, LeapMux adds a number, such as `screenshot-2.png`.
- **Removed files:** An artifact stays in the group when its file is no longer in the folder. Pass `--prune` to remove it from the group.
- **One file:** `leapmux artifact publish <file> --group <group>` adds one artifact to the group.
- **No card in the chat:** Pass `--no-card`.
- **ZIP file:** `leapmux artifact group get <group> --output <file>` downloads the group.

You can [read a group on another Worker](/docs/workspace/artifacts/#read-from-another-worker) and change its title or summary with `leapmux artifact group revise <group> --worker <worker> --title "Final results"`. Publish files from a tab on the Worker that holds the group.

The [artifact command reference](/docs/reference/commands/artifacts/) lists every flag, and the format of a manifest that gives each file its own title.

## Related

- [Artifacts](/docs/workspace/artifacts/#limits): versions, quotes, exports, and all limits.
- [Fix Artifact Problems](/docs/troubleshooting/artifacts/): a group that is too large, and a version that LeapMux refuses.
