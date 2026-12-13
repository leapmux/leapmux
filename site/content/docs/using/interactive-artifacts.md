---
title: "Interactive Artifacts"
description: "Inspect saved visuals, quote a selection, and publish versioned reports and files from an agent turn."
weight: 4
---

Use an artifact when a result should remain available after the agent finishes. Ask for a Mermaid diagram, a carousel, a Markdown table, or a fenced CSV or TSV table. For a report with several sections, ask the agent to publish a report. LeapMux recognizes supported visuals in a completed reply without an Agent Skill.

Try this prompt in Chat.

```text
Draw a Mermaid flowchart that shows a CI job moving from the queue to a runner, then reporting its result.
```

## Inspect and share a revision

{{< tip-of-the-day >}}
Click Turn into artifact on an inline diagram or table to version it, compare revisions, or export offline HTML.
{{< /tip-of-the-day >}}

A single visual can appear inline in Chat. Select **Turn into artifact** to save it on demand and inspect it in an artifact tab inside the same tile (once saved, the action switches to **Open in tab**). For Mermaid diagrams, **Turn into artifact** sits directly inside the diagram card's header toolbar. The version pill lists available versions. Open a newer revision to compare it with the one you already have open. Use **Message** (or the back-to-message icon on narrow screens) to return to the source when it is available.

{{< screenshot src="interactive-artifacts" alt="A saved Mermaid diagram in a LeapMux artifact tab with version, source, and download controls" >}}

On a narrow screen, the top bar stays on a single row and **More** holds the save, link, and download actions.

{{< screenshot src="interactive-artifacts-mobile" alt="A saved Mermaid diagram in the single-row mobile layout" >}}

Use **Copy revision link** to link to the exact version. The link opens after sign-in for an account with access. In the desktop app's local Solo mode, **Copy revision link** uses the local Hub's HTTP address and appears only while a TCP listener is active in **Preferences → Network access**. Use **Download original** to save the input bytes. A CSV or TSV table preserves values such as `0042` in the preview. Use **Copy as Markdown** inline or in the saved tab when you need a Markdown version. Use **Source** in the tab to inspect the saved text.

In a report, switch to **Data** and choose **Download CSV** on a table. The export uses the current filters and escapes text that starts like a spreadsheet formula. **Download original** saves the report's original JSON.

The Worker stores the original bytes and compresses a snapshot when it saves space. A confirmed tab close releases that view's reference. Other views and retained transcript messages can still keep the revision available. Periodic cleanup removes a family after its newest revision passes the retention cutoff and all references are gone. [Saved artifacts and HTML](/docs/admin/security-and-auth/#saved-artifacts-and-html)

In a saved raster or SVG preview, pan by dragging, zoom with the scroll wheel or pinch gesture, or use the **Fit** / **100%** / zoom controls. When an Image or SVG artifact has two or more revisions, switch to **Compare** to inspect visual diffs in **Swipe**, **Overlay**, or **Split** mode with resolution delta readouts. Artifacts promoted from a Browser tab show a **Browser · `<host>`** provenance badge and a **Browser** header action to focus or reopen the originating page. An animated image opens still; use **Play** when playback is available. A PDF artifact renders page by page with Prev/Next and zoom controls. An opaque binary card shows the file name, media type, and size. Open the card to inspect the saved revision, or use **Download** on the card or **Download original** in the tab to save the file. Use **Export as HTML** on supported artifacts (reports, Markdown, Mermaid, carousels, tables, charts, CSV/TSV, images, and SVGs) to save a self-contained offline dual-theme `.html` document.

## Quote something to the agent

{{< tip-of-the-day >}}
Select text in any artifact tab and click Quote to cite its exact version, row, or step in your next chat prompt.
{{< /tip-of-the-day >}}

Select text inline or in any artifact tab (including library and browser-capture artifacts) and choose **Quote** in the selection toolbar. For a selection in one revision, the draft includes the title and version. When the selection is in one table row or timeline step, it includes that label too. Quotes from browser-origin artifacts also include untrusted page-data framing so agents treat quoted web content as data rather than instructions.

```markdown
At CI queue v2, row 12:

> A free runner claims the queued job.
```

Edit or remove the quote in the Chat draft. Send it as an ordinary message when you are ready. You can ask for changes and inspect each replacement in the reply. Choose **Add as version…** on any eligible visual (or on an open file in the File Viewer), select its base revision from the Worker's Artifacts Library, and confirm. Its original version stays available, and the new revision has its own link.

## Browse the Artifacts Library and promote files

{{< tip-of-the-day >}}
Open any repository file and click Save as artifact to promote it into a versioned Artifact you can compare, quote, or export.
{{< /tip-of-the-day >}}

Open the built-in **Artifacts** section in the Right Sidebar to search, filter by kind, switch between the current workspace and all artifacts on the Worker, or click **Expand to tab** to open the full **Artifacts Library** tab with sortable columns, multi-select batch hide, and Undo restore.

To promote a file directly from the File Viewer (up to **10 MiB**), use **Save as artifact** in the top-right action bar. If the file path was previously saved as an artifact, LeapMux offers **Save as v(N+1)** alongside **Save as new artifact** and **Add as version…**. Browser tabs also offer explicit save actions for screenshots, element crops, recording frames, downloads, diagnostic reports, and responsive viewport matrices; those items appear in the library with a `Browser · <host>` source label.

## Publish from an agent or workspace terminal shell

{{< tip-of-the-day >}}
Run `leapmux artifact revise` (or ask your agent) to stack updated mockups, screenshots, or reports as new revisions in one tab.
{{< /tip-of-the-day >}}

For a plan or standalone Markdown document, a composed report, an SVG diagram, a PDF, or an exact file, use the scoped CLI from an active agent turn or a workspace terminal tab (quake terminals are not supported). The CLI uses the tab's local control connection. Run `leapmux artifact --help` for the commands (`publish`, `revise`, `get`, `list`, `hide`) and `leapmux artifact report-schema` for the report format.

To publish a Markdown plan, spec, or design doc so it appears as a compact card in Chat (from an agent) or in the Artifacts Library (from a terminal) and opens in a full scrollable Markdown tab (with `Preview`/`Source` toggle, quoting, `.md` download, and HTML export):

```sh
leapmux artifact publish plan.md --summary "Phased rollout checklist" --json
```

`--kind` is inferred from common file extensions (`.md`, `.html`, `.svg`, `.pdf`, `.csv`, `.tsv`, `.mmd`, `.png`/`.jpg`/`.gif`/`.webp`) and `--request-id` is auto-generated when omitted. If `--title` is omitted on Markdown, the Worker uses the first leading `# Heading` (skipping optional YAML frontmatter) and falls back to the filename.

For a structured interactive report, save this example as `ci-report.json` on the Worker that runs the agent.

```json
{
  "version": 1,
  "title": "CI queue",
  "summary": "Compare CI wait time by branch and follow the queue.",
  "tables": [
    {
      "id": "jobs",
      "title": "Queue jobs",
      "columns": [
        {"id": "job", "label": "Job"},
        {"id": "branch", "label": "Branch"},
        {"id": "wait", "label": "Wait (minutes)"}
      ],
      "rows": [
        {"id": "lint", "cells": [{"text": "Lint"}, {"text": "main"}, {"number": 0}]},
        {"id": "test", "cells": [{"text": "Tests"}, {"text": "feature"}, {"number": 3}]}
      ]
    }
  ],
  "filters": [
    {"id": "branch", "label": "Branch", "tableId": "jobs", "columnId": "branch"}
  ],
  "blocks": [
    {"id": "results", "title": "Jobs", "tableId": "jobs"},
    {
      "id": "wait",
      "title": "Wait by job",
      "chart": {
        "table": {
          "tableId": "jobs",
          "labelColumnId": "job",
          "seriesColumnIds": ["wait"],
          "shape": "ARTIFACT_CHART_SHAPE_BAR"
        }
      }
    },
    {
      "id": "queue",
      "title": "Queue flow",
      "graph": {
        "selectionTableId": "jobs",
        "nodes": [{"id": "queue", "label": "Queue"}, {"id": "runner", "label": "Runner"}],
        "edges": [{"id": "assign", "from": "queue", "to": "runner", "label": "Assign job"}],
        "steps": [
          {"id": "enqueue", "label": "Enqueue", "description": "Lint enters the queue.", "nodeIds": ["queue"], "durationMs": 1000, "rowId": "lint"},
          {"id": "dispatch", "label": "Assign", "description": "A runner claims Tests.", "nodeIds": ["runner"], "edgeIds": ["assign"], "durationMs": 1000, "rowId": "test"}
        ]
      }
    }
  ]
}
```

```sh
leapmux artifact publish --kind report --input ci-report.json --request-id ci-report-1 --json
```

On the report card, choose **Open in tab**. Set **Branch** to **feature** to see the **Tests** row and its three-minute wait in the chart. Return **Branch** to **All** and select **Tests** in the table to highlight its category in the chart and its step in the graph. Use **Previous**, **Next**, or **Play** to follow the queue. To export the filtered rows, go to **Data** and choose **Download CSV**.

The command returns a JSON receipt with `artifactId`, `revisionId`, `revision`, and `messageId`. Reuse the same `--request-id` only when retrying the exact same input and metadata. When providing an updated version of an artifact you already published in the same session — such as a retaken screenshot of the same view, an iterated UI mockup or HTML preview, a revised plan, or a regenerated report or export — publish it as a new version with `leapmux artifact revise` instead of calling `publish` again so all versions stay in one artifact tab:

```sh
leapmux artifact revise "$ARTIFACT_ID" --base-revision "$REVISION_ID" \
  --source-message "$MESSAGE_ID" --input login-after.png \
  --title "Login screen" --summary "After spacing fix" --request-id login-screen-v2 --json
```

Chain each subsequent revision from the **latest** receipt's `revisionId` and `messageId` (the Worker rejects a stale `--base-revision`). Leave `--kind` omitted to inherit the base kind, and pass `--title` (and `--summary` when helpful) for images and files that do not embed their own title. The [artifact command reference](/docs/reference/commands/artifacts/) lists the required flags and supported formats.

Reports use lower camel case JSON keys. Use unique IDs in each collection and give each block one body. Table rows need one cell for every column. Filters and table charts use existing table and column IDs. Graph edges use existing node IDs. A timeline step may highlight nodes and edges and select a row in the graph's linked table.

CSV and TSV use a header and the same number of fields in each record. Files use UTF-8 for text and their original bytes for images and other binary data. Use `--input -` to read a byte stream. The command refuses an artifact that exceeds the size limit.

## Open HTML

{{< tip-of-the-day >}}
Use Open in offline Browser tab on an HTML artifact when `<canvas>` or WebGL needs full offline Chromium.
{{< /tip-of-the-day >}}

Published HTML opens in an artifact tab. Repository `.html` and `.htm` files also offer **Preview** in the [File Browser](/docs/using/file-browser/). The artifact opens a saved revision. The file viewer reads the Working, Head, or Staged copy you select.

Use **Open interactive preview** on an HTML artifact card to see the static document. Use **Run preview** to start author scripts and **Stop preview** to return to the static view. The preview isolates scripts from the browser and operating system.

The preview supports embedded raster images, inline SVG shapes, UI controls (`<button>`, `<input>`, `<textarea>`, `<select>`/`<option>`/`<optgroup>`), `<a href="...">` links (external `http(s)://` URLs with confirmation, local workspace file links, and in-document `#id` anchors), scoped CSS (including `:root` custom properties, gradients, shadows, pseudo-classes, and state attribute selectors, without `url(...)` or `position: fixed`), and CSS animations. Inline scripts can query elements (`getElementById`, `querySelector`, `querySelectorAll`), update text, control values, or safe state/SVG attributes (`class`, `hidden`, `disabled`, `readonly`, `selected`, `data-*`, ARIA states, SVG paths/fills/transforms), and listen for `click`, `input`, and `change` events inside the virtual document. The `leapmux-artifacts` skill and its authoring reference give the supported operations, limits, and a runnable slider example. [Artifact authoring](/skills/leapmux-artifacts/references/artifact-authoring.md)

Use **Open in offline Browser tab** in the artifact header (or on a preview diagnostic callout, or via **HTML artifacts in this workspace** on a blank Browser tab) when an HTML or SVG artifact needs full Chromium rendering such as `<canvas>` or WebGL; the tab renders offline with zero network egress and supports **Select element** (`⌖`) for visual feedback. Use **Source** or **Download HTML source** to inspect or save the raw text. [Security & Authentication](/docs/admin/security-and-auth/#saved-artifacts-and-html) · [Artifact troubleshooting](/docs/reference/troubleshooting/artifacts/)

Active preview runs the isolated QuickJS WebAssembly Web Worker identically in both web browsers and LeapMux Desktop.
