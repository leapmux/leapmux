---
title: "Interactive Artifacts"
description: "Inspect saved visuals, quote a selection, and publish versioned reports and files from an agent turn."
type: docs
weight: 4
---

Use an artifact when a result should remain available after the agent finishes. Ask for a Mermaid diagram, a carousel, a Markdown table, or a fenced CSV or TSV table. For a report with several sections, ask the agent to publish a report. LeapMux recognizes supported visuals in a completed reply without an Agent Skill.

| Artifact kind | How to create | Viewer controls | Size limit |
| --- | --- | --- | --- |
| **Markdown, Mermaid, carousel, table** | Inline in Chat (**Turn into Artifact**), file viewer (**Save as Artifact**), or `leapmux artifact publish` | Version selector, **Source**, **Copy as Markdown**, **Quote**, **Export as HTML**, **Download original** | 10 MiB (file viewer) |
| **CSV / TSV table** | Inline fenced block, file viewer, or CLI | Preserves raw values (such as `0042`), **Quote** by row, **Export as HTML**, **Download original** | 10 MiB |
| **Raster image / SVG** | Chat, file viewer, Browser tab capture, or CLI | Pan/zoom, **Compare** (**Swipe**, **Overlay**, **Split**), **Export as HTML**, **Download original** | 10 MiB |
| **HTML preview** | File viewer or `leapmux artifact publish` | Static Shadow DOM preview, **Run Preview** / **Stop Preview**, **Open in Offline Browser Tab**, **Source**, **Download HTML source** | 10 MiB |
| **PDF** | File viewer or CLI | Page-by-page viewer with Prev/Next and zoom, **Download original** | 10 MiB |
| **Opaque binary file** | File viewer, Browser download, or CLI | File card with name, media type, size, and **Download original** | 10 MiB |

Try this prompt in Chat.

```text
Draw a Mermaid flowchart that shows a CI job moving from the queue to a runner, then reporting its result.
```

## Inspect and share a revision

{{< tip-of-the-day >}}
Click Turn into Artifact on an inline diagram or table to version it, compare revisions, or export offline HTML.
{{< /tip-of-the-day >}}

A single visual can appear inline in Chat. Select **Turn into Artifact** to save it on demand and inspect it in an artifact tab inside the same tile (once saved, the action switches to **Open in Tab**). For Mermaid diagrams, **Turn into Artifact** sits directly inside the diagram card's header toolbar. The **Version** menu lists available revisions. A newer revision updates the menu and adds **View Revision N** to the header. The current revision stays open until you choose another. Use **Message** (or the back-to-message icon on narrow screens) to return to the source when it is available.

{{< screenshot src="interactive-artifacts" alt="A saved Mermaid diagram in a LeapMux artifact tab with version, source, and download controls" >}}

When switching revisions of the same artifact, each view keeps its own reading position within the new scroll range. Image **Preview** and **Compare** keep independent zoom and pan settings. **Compare** keeps the same base revision while it remains available and differs from the displayed revision. PDFs keep the zoom and page number. A shorter PDF opens at its last page if the previous page no longer exists.

On a narrow screen, the top bar stays on a single row and **More** holds the save, link, and download actions.

{{< screenshot src="interactive-artifacts-mobile" alt="A saved Mermaid diagram in the single-row mobile layout" >}}

Use **Copy revision link** to link to the exact version. The link opens after sign-in for an account with access. In the desktop app's local Solo mode, **Copy revision link** uses the local Hub's HTTP address and appears only while a TCP listener is active in **Preferences → Administration → Network access**. Use **Download original** to save the input bytes. A CSV or TSV table preserves values such as `0042` in the preview. Use **Copy as Markdown** inline or in the saved tab when you need a Markdown version. Use **Source** in the tab to inspect the saved text.

The Worker stores the original bytes and compresses a snapshot when it saves space. A confirmed tab close releases that view's reference, while other open views and retained transcript messages keep the revision available. Periodic cleanup removes a family after its newest revision passes the retention cutoff and all references are gone (see [Saved artifacts and HTML](/docs/admin/security-and-auth/#saved-artifacts-and-html)).

In a saved raster or SVG preview, pan by dragging, zoom with the scroll wheel or pinch gesture, or use the **Fit** / **100%** / zoom controls. When an Image or SVG artifact has two or more revisions, switch to **Compare** to inspect visual diffs in **Swipe**, **Overlay**, or **Split** mode with resolution delta readouts. Artifacts promoted from a Browser tab show a **Browser · `<host>`** provenance badge and a **Browser** header action to focus or reopen the originating page.

Animated images open on a still frame. Choose **Play** to start playback or **Pause** to return to the still frame. In **Compare**, one button controls both revisions. Changing either revision stops playback. If your system requests reduced motion, **Play** stays disabled.

A PDF artifact renders page by page with Prev/Next and zoom controls. An opaque binary card shows the file name, media type, and size. Open the card to inspect the saved revision, or use **Download** on the card or **Download original** in the tab to save the file. Use **Export as HTML** on supported artifacts (Markdown, Mermaid, carousels, tables, charts, CSV/TSV, images, and SVGs) to save a self-contained offline dual-theme `.html` document.

## Quote something to the agent

{{< tip-of-the-day >}}
Select text in any artifact tab and click Quote to cite its exact version or row in your next chat prompt.
{{< /tip-of-the-day >}}

Select text inline or in any artifact tab (including library and browser-capture artifacts) and choose **Quote** in the selection toolbar. For a selection in one revision, the draft includes the title and version. When the selection is in one table row, it includes that row label too. Quotes from browser-origin artifacts also include untrusted page-data framing so agents treat quoted web content as data rather than instructions.

```markdown
At CI queue v2, row 12:

> A free runner claims the queued job.
```

Edit or remove the quote in the Chat draft. Send it as an ordinary message when you are ready. You can ask for changes and inspect each replacement in the reply. Choose **Add as Version…** on any eligible visual (or on an open file in the file viewer), select its base revision from the Worker's Artifacts Library, and confirm. Its original version stays available, and the new revision has its own link.

## Browse the Artifacts Library and promote files

{{< tip-of-the-day >}}
Open any repository file and click Save as Artifact to promote it into a versioned Artifact you can compare, quote, or export.
{{< /tip-of-the-day >}}

Open the built-in **Artifacts** section in the Right Sidebar to search, filter by kind, switch between the current workspace and all artifacts on the Worker, or click **Expand to tab** to open the full **Artifacts Library** tab with sortable columns, multi-select batch hide, and Undo restore.

Automatic updates, **Refresh**, and returning to the library preserve the loaded pages, sort order, filters, and selections that still match. The first visible row or mobile card stays in place when possible. If it disappears, the library looks for the next remaining item, then the previous one. At the top, new entries appear in the current sort order.

Changing a filter starts a new query. If the selected Worker goes offline, the library keeps the filter and removes that Worker’s unavailable rows. Reconnecting reloads the results through the previous depth. Choose **All workers** to clear the filter. The filter also clears if the Worker leaves the workspace.

To promote a file directly from the file viewer (up to **10 MiB**), use **Save as Artifact** in the top-right action bar. If the file path was previously saved as an artifact, LeapMux offers **Save as v(N+1)** alongside **Save as new artifact** and **Add as version…**. Browser tabs also offer explicit save actions for screenshots, element crops, recording frames, downloads, diagnostic reports, and responsive viewport matrices; those items appear in the library with a `Browser · <host>` source label.

## Publish from an agent or workspace terminal shell

{{< tip-of-the-day >}}
Run `leapmux artifact revise` (or ask your agent) to stack updated mockups, screenshots, or reports as new revisions in one tab.
{{< /tip-of-the-day >}}

**Prerequisites:** Run `leapmux artifact publish` and `revise` inside an active agent turn or a workspace terminal tab where `LEAPMUX_CONTROL_SOCK` is set. Quake terminals are not supported because they have no workspace tab context. Run `leapmux artifact --help` for all subcommands (`publish`, `revise`, `get`, `list`, `hide`).

To publish a Markdown plan, spec, or design doc so it appears as a compact card in Chat (from an agent) or in the Artifacts Library (from a terminal) and opens in a full scrollable Markdown tab (with `Preview`/`Source` toggle, quoting, `.md` download, and HTML export):

```sh
leapmux artifact publish plan.md --summary "Phased rollout checklist" --json
```

`--kind` is inferred from common file extensions (`.md`, `.html`, `.svg`, `.pdf`, `.csv`, `.tsv`, `.mmd`, `.png`/`.jpg`/`.gif`/`.webp`) and `--request-id` is auto-generated when omitted. If `--title` is omitted on Markdown, the Worker uses the first leading `# Heading` (skipping optional YAML frontmatter) and falls back to the filename.

For a multi-section interactive report with custom layout, embedded images, or filterable tables, publish a self-contained HTML file instead:

```sh
leapmux artifact publish ci-report.html --title "CI queue" --summary "Compare CI wait time by branch." --json
```

The command returns a JSON receipt with `artifactId`, `revisionId`, `revision`, and `messageId`. Reuse the same `--request-id` only when retrying the exact same input and metadata. When providing an updated version of an artifact you already published in the same session — such as a retaken screenshot of the same view, an iterated UI mockup or HTML preview, a revised plan, or a regenerated report or export — publish it as a new version with `leapmux artifact revise` instead of calling `publish` again so all versions stay in one artifact tab:

```sh
leapmux artifact revise "$ARTIFACT_ID" --base-revision "$REVISION_ID" \
  --source-message "$MESSAGE_ID" --input login-after.png \
  --title "Login screen" --summary "After spacing fix" --request-id login-screen-v2 --json
```

Chain each subsequent revision from the **latest** receipt's `revisionId` and `messageId`. If the Worker rejects a stale `--base-revision`, run `leapmux artifact list --json` to read the latest `revisionId` and retry `revise` against that ID. Verify a published revision with `leapmux artifact get <artifactId> --json`. Leave `--kind` omitted to inherit the base kind, and pass `--title` (and `--summary` when helpful) for images and files that do not embed their own title. The [artifact command reference](/docs/reference/commands/artifacts/) lists the required flags and supported formats.

CSV and TSV use a header and the same number of fields in each record. Files use UTF-8 for text and their original bytes for images and other binary data. Use `--input -` to read a byte stream. The command refuses an artifact that exceeds the size limit.

## Open HTML

{{< tip-of-the-day >}}
Use Open in Offline Browser Tab on an HTML artifact when `<canvas>` or WebGL needs full offline Chromium.
{{< /tip-of-the-day >}}

Published HTML opens in an artifact tab. Repository `.html` and `.htm` files also offer **Preview** in the [File Browser](/docs/using/file-browser/). The artifact opens a saved revision. The file viewer reads the Working, Head, or Staged copy you select.

Use **Open Interactive Preview** on an HTML artifact card to see the static document. Use **Run Preview** to run the artifact's scripts and **Stop Preview** to return to the static view. The preview isolates scripts from the browser and operating system.

**Preview may look different** means LeapMux skipped a styling hint. You can still run supported scripts and animations. If the document also contains an error that prevents execution, the preview shows that error first. For example, an external stylesheet prevents execution even if the preview also skipped a blur effect.

The isolated HTML preview supports:

- **Static markup:** Embedded raster images, inline SVG shapes, UI controls (`<button>`, `<input>`, `<textarea>`, `<select>`/`<option>`/`<optgroup>`), and `<a href="...">` links (external `http(s)://` URLs with confirmation, local workspace file links, and in-document `#id` anchors).
- **Scoped styling:** CSS animations and scoped rules including `:root` custom properties, responsive/preference `@media` queries, gradients, shadows, pseudo-classes, state attribute selectors, and `!important` on non-motion properties (`url(...)` and `position: fixed` are blocked).
- **Sandboxed scripts:** DOM queries (`getElementById`, `querySelector`, `querySelectorAll`), text/value/safe attribute updates (`class`, `hidden`, `disabled`, `readonly`, `selected`, `data-*`, ARIA states, SVG paths/fills/transforms), and `click`, `input`, and `change` event listeners inside the virtual document.

The `leapmux-artifacts` skill and its [Writing artifacts](/skills/leapmux-artifacts/references/artifact-authoring.md) guide list the supported operations, limits, and a runnable slider example.

For full Chromium rendering, select **Open in Offline Browser Tab** in the artifact header, beside **Preview** and **Source** in the file viewer, or in a preview warning or error. The [offline Browser tab](/docs/using/browser/#offline-file-and-artifact-previews) supports `<canvas>`, WebGL, and **Select element** (`⌖`) for visual feedback. It blocks network access. Use **Source** or **Download HTML source** to inspect or save the raw text of an HTML artifact.

Active preview runs the isolated QuickJS WebAssembly Web Worker identically in both web browsers and LeapMux Desktop.

## Related chapters

- [Saved artifacts and HTML](/docs/admin/security-and-auth/#saved-artifacts-and-html) — storage retention, access checks, and HTML preview sandbox details.
- [Artifacts and HTML Previews troubleshooting](/docs/reference/troubleshooting/artifacts/) — fix publication, revision access, and HTML preview errors.
- [Control Command Reference — Artifacts](/docs/reference/commands/artifacts/) — every `leapmux artifact` flag and JSON schema.
- [Agent Skills](/docs/using/agent-skills/) — install `leapmux-artifacts` so agents publish and revise artifacts automatically.
