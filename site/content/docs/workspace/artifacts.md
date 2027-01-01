---
title: "Artifacts"
description: "Keep a plan, diagram, report, table, or image that an agent made. Compare its versions, quote a part back to the agent, export it, or publish your own files."
type: docs
weight: 11
---

An **artifact** is a result that you keep, such as a plan, a diagram, a table, a report, or a screenshot. It opens in a tab of its own and keeps each version. You can find it again after a long chat, or after the file on disk changed.

## Get an artifact from an agent

{{< tip-of-the-day >}}
Ask an agent to publish its plan as an artifact. Each change then adds a version that you can compare and quote.
{{< /tip-of-the-day >}}

1. Ask for a result that you want to keep, for example:

   ```text
   Write a plan for the retry change and publish it as an artifact.
   ```

2. A card with the title appears in the chat. Click **Open in Tab**. For an HTML page, click **Preview**.
3. Read it, and ask the agent for a change.
4. The agent publishes a new version. A button such as **View Version 2** appears in the header of the tab. Click it to see the new version.

{{< screenshot src="interactive-artifacts" alt="A Mermaid diagram in an artifact tab. The header has the version menu, Preview and Source, and buttons to copy, download, and expand the diagram. The zoom controls sit above the drawing." caption="An artifact tab. The version menu beside the title lists each version." >}}

Agents learn to publish from the [skills of LeapMux](/docs/cli/agent-skills/).

### Keep something from the chat

{{< tip-of-the-day >}}
Click Turn into Artifact on a diagram or a table in the chat to keep it, compare its versions, or export it.
{{< /tip-of-the-day >}}

An agent can also draw directly in its reply. LeapMux shows Mermaid diagrams, tables, CSV and TSV data, and carousels, which hold several slides. This needs no skill. For example:

```text
Draw a Mermaid flowchart of a CI job, from the queue to the runner to its report.
```

Click **Turn into Artifact** on the drawing to keep it. When a later reply holds a better version, click **Add as Version…** on that one, and choose the artifact that it belongs to.

### Keep a file or a web page

- **A file:** Open it from the **Files** section and click **Save as Artifact**. Choose **Save as New Artifact**, or **Add as Version…** to add it to an artifact that exists. If you saved the same file before, the menu also offers the next version directly. In a diff, click **Working** or **HEAD** first.
- **A web page:** In a [browser tab](/docs/workspace/browser/), choose a save action in the **More** (`⋯`) menu. A download, a frame of a recording, and an element that you picked have a save button too.

## Read and compare

| Kind | What you can do in the tab |
| --- | --- |
| Markdown, table, carousel, chart | Read it, or see its **Source** |
| Mermaid diagram | Zoom, move, and expand the diagram, or see its **Source** |
| CSV and TSV | Read it as a table. Values such as `0042` keep their zeros |
| Image and SVG | Zoom, move, and **Compare** two versions |
| PDF | Turn the pages and zoom |
| HTML | See the page, and run its script. See [HTML artifacts](#html-artifacts) |
| Any other file | See its name and size, and download it |

- **Change the version:** Open the menu beside the title, such as **Version 1**. The tab stays on your version until you choose another.
- **Compare two images:** Click **Compare**, choose the other version, and choose **Swipe**, **Overlay**, or **Split**. This button appears when an image or an SVG has two versions.
- **Move between slides:** In a carousel tab or the expanded viewer, press `[` for the previous slide or `]` for the next one.
- **Zoom an image or a diagram:** Hold `⌘` or `Ctrl` and turn the scroll wheel, or pinch. Drag to move it.
- **Go back to the chat:** Click **Message** to see the message that published the artifact.
- **Jump between Markdown headings:** In **Preview**, a long Markdown artifact with two or more headings shows a floating **Contents** panel at the top right. Click a heading to jump to it, or use **Minimize Table of Contents** and **Show Table of Contents** to collapse or expand the panel.

An animated image starts as a still image. Click **Play** to start it. When your system asks for reduced motion, the button is disabled.

## Ask about a part of it

{{< tip-of-the-day >}}
Select text in an artifact and click Quote. The agent sees which artifact, version, and table row you mean.
{{< /tip-of-the-day >}}

1. Select a part of the text.
2. Click **Quote** in the small toolbar.
3. The composer, the message box below the chat, now holds the quote. Write your question below it, and send the message.

The quote says where the text comes from:

```markdown
At CI queue v2, row 12:

> A free runner claims the queued job.
```

A quote from a web page also tells the agent that the text is data from a page, and not an instruction from you.

To ask a question that stays out of the chat of the agent, click **Ask in Side Chat…** in the same toolbar. [Ask in a side chat](/docs/agents/chat/#ask-in-a-side-chat) explains it.

## Export and link

- **Send it to somebody:** Click **Export as HTML**. You get one file that opens in any web browser without a network connection. PDF files, HTML files, and other files have only a download button.
- **Copy an image:** Click **Copy Image** in the header to copy the image as a PNG. For an animation, the PNG contains one frame.
- **Get a Mermaid diagram:** In **Preview**, click **Copy Source** in the header for the text or **Download SVG** for the drawing. To save the original file, open **More Artifact Actions** (`⋯`) and click **Download Original**.
- **Get the original file:** Click **Download Original**, or **Download HTML Source** for an HTML page.
- **Get a table for a document:** Click **Copy as Markdown** on a CSV or TSV table.
- **Link to one version:** Click **Copy Version Link**. The link opens only for your own account, so it is not a way to share. In LeapMux Desktop in solo mode, this button appears only after you add an address in **Preferences → Administration → Network Access**.

In a narrow tab, some actions move to **More Artifact Actions** (`⋯`).

## Find an artifact again

{{< tip-of-the-day >}}
Click Expand to Tab in the Artifacts section to sort all artifacts, select several of them, and hide the ones that you no longer need.
{{< /tip-of-the-day >}}

The **Artifacts** section of the right sidebar lists what you kept in this workspace. Choose **All** to see the artifacts of every workspace. You can search and filter by kind and by machine.

When the workspace uses more than one [Worker](/docs/machines/workers/), the icon before each artifact title identifies its Worker. Point at the icon to see the Worker name.

Click **Expand to Tab** to open the **Artifacts Library** with a table that you can sort. Select rows there to hide several artifacts at once.

### Hide and delete

When you close the tab of an artifact, the artifact stays in the list. **Hide** removes it from the list, and **Undo** in the message brings it back. Later, turn on **Show hidden** in the library and click **Restore**. Links in the chat still work.

LeapMux deletes old artifacts to free space. It never deletes one that a message or an open tab still uses, so an artifact in a chat stays as long as its message. Two rules apply to the others:

- **An artifact that an agent published:** LeapMux can delete it 7 days after its last version.
- **An artifact that you saved, or that a terminal published:** It stays until you hide it. LeapMux can delete it 7 days after you hide it.

## Artifact groups

An **artifact group** holds related artifacts, such as the screenshots and the report of one test run. It shows as one card in the chat and as one row in the **Artifacts Library**, and it opens as a gallery. Each artifact in it keeps its own versions. See [Artifact Groups](/docs/workspace/artifact-groups/).

## HTML artifacts

{{< tip-of-the-day >}}
When an HTML preview looks wrong, choose Open in Offline Browser Tab. It shows the page in a real browser without a network connection.
{{< /tip-of-the-day >}}

An HTML artifact opens as a page without scripts. Click **Run Preview** to run its script, and **Stop Preview** to stop it. The script runs in isolation: it cannot reach the network, your files, or LeapMux.

The preview supports a part of HTML, CSS, and JavaScript. When the page needs more, such as a canvas, WebGL, or an external file, a message says why the preview looks different or cannot run the script.

In both cases, click **Open in Offline Browser Tab** in the message. The page then runs in a real browser, and an **Offline preview** badge shows that the tab has no network connection. You can also [point at an element](/docs/workspace/browser/#ask-about-an-element) there and send it to an agent.

The skill reference [Publish an artifact](/skills/leapmux-artifacts/references/artifact-authoring.md) lists all supported HTML, CSS, and script functions.

## Publish from a command

{{< tip-of-the-day >}}
Publish a file from a terminal tab with `leapmux artifact publish <file>`, and add a newer copy with `leapmux artifact revise`.
{{< /tip-of-the-day >}}

An agent uses these commands during its turn, and you can use them in a terminal tab. They do not work in the Quake terminal.

1. Publish a file. LeapMux finds the kind from the name of the file. When a Markdown file starts with a `# ` heading, this heading is the title of the artifact.

   ```sh
   leapmux artifact publish plan.md --json
   ```

   The answer holds the `artifactId`. The artifact of an agent shows as a card in the chat. An artifact from a terminal appears in the **Artifacts** section.

2. Add a version after you change the file. Replace `<artifact>` with the `artifactId`.

   ```sh
   leapmux artifact revise <artifact> plan.md --json
   ```

3. Check the result. The list shows the last version of each artifact.

   ```sh
   leapmux artifact list --json
   ```

Three rules are useful in a script:

- **Title:** An HTML page, an image, or a binary file supplies no title. Give one with `--title`, also for each new version. Without it, the title is the name of the file.
- **Another writer:** Any agent or terminal tab on the Worker that holds the artifact can add a version, even when another tab published it. Pass `--fork` to keep the original as it is. The command then creates a new artifact with version 1.
- **Two writers:** Pass `--base-revision` with the `revisionId` of the last answer. The command then fails when somebody else published a version after yours.

To publish a whole folder at once, see [Publish a folder from a command](/docs/workspace/artifact-groups/#publish-a-folder-from-a-command).

To read from standard input, use `--input -` and give the kind with `--kind`. To get the bytes of an artifact, run `leapmux artifact get <artifact> --output <file>`. The [artifact command reference](/docs/reference/commands/artifacts/) lists every flag.

### Read from another Worker

The commands `list`, `get`, and `hide` search all online Workers for artifacts and groups, even from an agent or terminal tab. The list shows the newest changes first. Each row gives the Worker ID. Replace `<artifact>` with an artifact ID from the list.

```sh
leapmux artifact list --json
leapmux artifact get <artifact> --output plan.md
```

The command writes `plan.md` on the machine where you run it. A tab cannot read a version from an archived workspace. A Worker can [refuse calls from another machine](/docs/self-hosting/managing-workers/#refuse-your-other-workers).

Use `--worker <worker>` or `--ssh <host>` to search one Worker. If several Workers have the same ID for an artifact or group, select one Worker. If a Worker fails to answer, a read can still return results with a warning. In that case, select the Worker that holds the item before you hide or restore it, or change the title or summary of a group.

## Limits

| What | Limit |
| --- | --- |
| Size of one artifact | 10 MiB |
| CSV or TSV table | 2,000 rows, 128 columns, and 20,000 cells |
| PNG, JPEG, GIF, or WebP image | 8,192 pixels on each side, and 16,777,216 pixels in total |
| Artifact group | 200 artifacts and 100 MiB, in at most 64 subgroups and 8 levels |
| One command that publishes a group | 50 MiB |
| Picture in a card or in the gallery | 480 pixels on the longer side. An SVG above 512 KiB shows an icon |

## Related

- [Artifact Groups](/docs/workspace/artifact-groups/): a gallery of related artifacts.
- [Fix Artifact Problems](/docs/troubleshooting/artifacts/): a failed publication, table, link, or HTML preview.
- [Files and Diffs](/docs/workspace/files-and-diffs/): open and save a file.
- [Trust Model](/docs/security/trust-model/): where the content is, and who can read it.
