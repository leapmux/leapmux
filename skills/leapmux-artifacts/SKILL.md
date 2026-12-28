---
name: leapmux-artifacts
description: Create, publish, and revise LeapMux artifacts for standalone documents (plans, design docs, reports), images (screenshots, SVG diagrams, PDFs, charts), interactive HTML (UI mockups, visualizations, animations), data tables, and downloadable files. Activate whenever the user asks you to write, show, or update one of these. Check whether `$LEAPMUX_CONTROL_SOCK` is set before choosing the output format; if unset, fall back to ordinary Markdown or workspace files without calling `leapmux`. Do not use for a small diagram or table inside a reply, which LeapMux renders from Markdown.
user-invocable: true
argument-hint: "<plan, Markdown document, screenshot, SVG, PDF, UI mockup, visualization, animation, report, interactive HTML, or file to publish>"
---

# LeapMux Artifacts

An artifact is a document, an image, a page, or a file that the user opens in its own tab, with a history of its versions. Publish one when the user wants to keep, compare, or share a result.

## 1. Check that you run in LeapMux

```sh
test -n "$LEAPMUX_CONTROL_SOCK" && echo "in-leapmux-tab"
```

- **The variable is not set:** do not call `leapmux`. Answer with ordinary Markdown, or write a file in the workspace.
- **The variable is set:** publish during your turn. When the shell does not find `leapmux`, use `"$LEAPMUX_CONTROL_CLI"`. A terminal tab can also publish, but the Quake terminal cannot.

## 2. Choose the form

| The user wants | Do this |
|---|---|
| A diagram, a table, or a comparison inside the reply | Write it in the reply as Markdown: a `mermaid`, `carousel`, or `csv` block, or a table. The user can turn it into an artifact. The **leapmux** skill has each form. |
| A plan, a design document, or a report | Write a `.md` file, and publish it |
| A UI mockup | Write one self-contained `.html` file, publish it, and show a screenshot of it. See [section 3](#3-make-a-ui-mockup). |
| An animation, an interactive chart, or a report with its own layout | Write one self-contained `.html` file, and publish it |
| A screenshot, an image, an SVG, or a PDF | Publish the file |
| A data table, or a file to download | Publish the `.csv`, the `.tsv`, or any other file |
| Two or more related files, such as the screenshots and the report of one test run | Publish them as one [artifact group](#4-publish) |
| A capture of a page in a browser tab | `leapmux browser screenshot --publish`, or `leapmux browser report --publish` |

Publish each plan and each report that you write for the user, also when you saved it as a file in the workspace. Do not publish a file that is part of the project, such as a README or a docs page, unless the user asks.

A source can hold at most 10 MiB. Before you write HTML, read [references/artifact-authoring.md](references/artifact-authoring.md) (or run `leapmux skill show leapmux-artifacts --reference artifact-authoring`). The preview supports only a part of HTML, CSS, and JavaScript.

## 3. Make a UI mockup

1. **Find the design language of the project first.** Read its design docs, its theme and token files, its shared components, and the views next to the change. Reuse the token values and the look of the existing components. When the project has no design language, use a plain style.
2. **Show the changed elements with enough of their surroundings to find them.** Leave out large parts that do not matter to the change.
3. **Choose the layout from the context.** Decide whether the user needs the desktop layout, the phone layout, or both. The exact size does not matter.
4. **Take a screenshot, and crop it to the mockup with a small margin.** A large empty area makes the mockup small and hard to review.
5. **Look at the screenshot.** Correct what is clipped, overlapping, or unreadable, and take the screenshot again.
6. **Show the screenshot in the reply or the plan, together with the HTML.** Put a before-and-after pair, or several options, in a `carousel` block.

When the design changes, update the HTML and the screenshot together.

Read [UI mockups](references/artifact-authoring.md#ui-mockups) for the details of these steps, and run `leapmux guide browser` for the screenshot commands.

## 4. Publish

```sh
leapmux artifact publish docs/plan.md --summary 'Rollout in three phases' --json
leapmux artifact publish "$LEAPMUX_DIR/tmp/login.png" --title 'Login screen' --json
```

- **Title:** a Markdown document that starts with a `# ` heading has it as its title. Pass `--title` for every other document, such as an HTML page, an image, or a PDF, or the card shows the file name.
- **Kind:** the extension of the file decides. Pass `--kind` when it does not, and always with `--input -`, which reads from a pipe.
- **Scratch files:** write a source that the user does not need in the workspace under `$LEAPMUX_DIR/tmp/`, after `mkdir -p "${LEAPMUX_DIR:?}/tmp"`.
- **Links:** link files and lines as in a reply, such as `[src/auth.ts:42](src/auth.ts#L42)`. A relative path starts at your working directory.

Publish two or more related files as one artifact group, with one command. The chat then shows one card for all of them, and the user steps through them in one tab:

```sh
leapmux artifact group publish "$LEAPMUX_DIR/tmp/checkout" --title 'Checkout verification' \
  --summary 'Six screenshots, a report, and the timings' --json
```

- **Subgroups:** each directory inside the given one becomes a subgroup, such as `desktop/` and `mobile/`. Give the files short names, because the user sees them.
- **What to leave out:** `--exclude '*.log'` skips the files that the user does not need.

Keep the `artifactId` or the `groupId` of the receipt. Tell the user that the artifact exists only after the receipt arrives. When the command fails, put the useful content into the reply, and state the error.

## 5. Revise

When you change something that is already an artifact, publish a new version of it on the Worker that holds it. This also applies to the artifact of another agent or terminal. The user can then compare the versions in one tab:

```sh
leapmux artifact revise "$ARTIFACT_ID" "$LEAPMUX_DIR/tmp/login-after.png" \
  --title 'Login screen' --summary 'After the spacing fix' --json
```

- `revise` keeps the kind, but not the title and the summary. Pass `--title` again when the document does not supply it.
- `leapmux browser screenshot --revise "$ARTIFACT_ID" --json` captures the page again as the next version.
- To keep the original as it is, such as for an alternative design, pass `--fork`. The command then creates a new artifact at version 1. Use the `artifactId` of the new receipt from then on.
- When the command says that the source or the revision is unavailable, it cannot use that revision as its base. One reason is that its tab is in an archived workspace. Publish a new artifact instead.
- Without `--base-revision`, the command appends to the newest version. Pass `--base-revision <revisionId>` when it must fail after somebody else published a version. You do not need the `--source-*` flags, because the command finds the artifact in the library.

For a group, give the same directory again. The command compares the files by their paths in the group, publishes a new version of each file that changed, and adds the new files:

```sh
leapmux artifact group revise "$GROUP_ID" "$LEAPMUX_DIR/tmp/checkout" --json
```

A file that is no longer in the directory stays in the group. Pass `--prune` only when the directory holds the whole group, because it removes every artifact that the directory does not hold.

## 6. Find, read, and hide

The commands below search every online Worker by default. Each list row includes `workerId` in JSON. Use `--worker <worker>` or `--ssh <host>` to search one Worker. If two Workers hold the same ID, select one. The command writes the file you specify with `--output` on your machine.

```sh
leapmux artifact list --kind markdown,svg --query design --json
leapmux artifact get "$ARTIFACT_ID" --output design.md
leapmux artifact hide "$ARTIFACT_ID"
leapmux artifact group list --query checkout --json
leapmux artifact group get "$GROUP_ID" --json
leapmux artifact group get "$GROUP_ID" --output checkout.zip
leapmux artifact group hide "$GROUP_ID"
```

The command `leapmux artifact group revise "$GROUP_ID" --title "Final results"` also searches all online Workers when you change only the title or summary. To publish files, run the command in a tab on the Worker that holds the group.

`get` always writes the raw bytes of the artifact, also with `--json`, so give `--output`. To see the newest version number, use `list`. `hide` takes an old artifact out of the library, and the cards in chats still open it. `leapmux artifact hide "$ARTIFACT_ID" --undo` brings it back. The commands for a group work the same way, but `group get` lists the content of the group without `--output`, and writes a ZIP file with it.
