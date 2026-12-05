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

A single visual can appear inline. Open it with **Open in tab** to inspect that revision separately in the same tile. The revision control lists available versions. Open a newer revision to compare it with the one you already have open. Use **Back to message** to return to the source when it is available.

{{< screenshot src="interactive-artifacts" alt="A saved Mermaid diagram in a LeapMux artifact tab with version, source, and download controls" >}}

On a narrow screen, **More** holds the save, link, and download actions. The revision and source controls appear above the visual.

{{< screenshot src="interactive-artifacts-mobile" alt="A saved Mermaid diagram in the single-column mobile layout" >}}

Use **Copy revision link** to link to the exact version. The link opens after sign-in for an account with access. Use **Download original** to save the input bytes. A CSV or TSV table preserves values such as `0042` in the preview. Use **Copy as Markdown** inline or in the saved tab when you need a Markdown version. Use **Source** in the tab to inspect the saved text.

In a report, switch to **Data** and choose **Download CSV** on a table. The export uses the current filters and escapes text that starts like a spreadsheet formula. **Download original** saves the report's original JSON.

The Worker stores the original bytes and compresses a snapshot when it saves space. A confirmed tab close releases that view's reference. Other views and retained transcript messages can still keep the revision available. Periodic cleanup removes a family after its newest revision passes the retention cutoff and all references are gone. [Saved artifacts and HTML](/docs/admin/security-and-auth/#saved-artifacts-and-html)

In a saved raster preview, use **Zoom in** and **Zoom out**. An animated image opens still. Use **Play** when playback is available. An opaque binary card shows the file name, media type, and size. Open the card to inspect the saved revision, or use **Download** on the card or **Download original** in the tab to save the file.

## Quote something to the agent

Select text inline or in the artifact tab and choose **Quote** in the selection toolbar. For a selection in one revision, the draft includes the title and version. When the selection is in one table row or timeline step, it includes that label too.

```markdown
At CI queue v2, row 12:

> A free runner claims the queued job.
```

Edit or remove the quote in the Chat draft. Send it as an ordinary message when you are ready. You can ask for changes and inspect each replacement in the reply. Choose **Save as revision** on the replacement, select its base, and confirm. Its original version stays available, and the new revision has its own link.

## Publish from the agent's shell

For a composed report or an exact file, use the scoped CLI from an active agent turn. `LEAPMUX_ARTIFACTS=1` identifies a launch with the publication command. Run `leapmux artifact --help` for the commands and `leapmux artifact report-schema` for the report format.

Save this example as `ci-report.json` on the Worker that runs the agent.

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

The command returns the artifact ID, revision ID, revision number, and source message ID. Reuse the request ID when retrying the same input and metadata. Use the IDs from the receipt to publish a new version with `leapmux artifact revise`. The [artifact command reference](/docs/reference/commands/artifacts/) lists the required flags and supported formats.

Reports use lower camel case JSON keys. Use unique IDs in each collection and give each block one body. Table rows need one cell for every column. Filters and table charts use existing table and column IDs. Graph edges use existing node IDs. A timeline step may highlight nodes and edges and select a row in the graph's linked table.

CSV and TSV use a header and the same number of fields in each record. Files use UTF-8 for text and their original bytes for images and other binary data. Use `--input -` to read a byte stream. The command refuses an artifact that exceeds the size limit.

## Open HTML

Published HTML opens in an artifact tab. Repository `.html` and `.htm` files also offer **Preview** in the [File Browser](/docs/using/file-browser/). The artifact opens a saved revision. The file viewer reads the Working, Head, or Staged copy you select.

Use **Open interactive preview** on an HTML artifact card to see the static document. Use **Run preview** to start author scripts and **Stop preview** to return to the static view. The preview isolates scripts from the browser and operating system.

The preview supports embedded raster images and simple SVG shapes, inline CSS and scoped selectors, and selected CSS animations. Inline scripts can find elements in a virtual document, update text or supported attributes, and listen for click, input, and change events. The authoring reference gives the supported operations and a runnable slider example. [Artifact authoring](/skills/leapmux/references/artifact-authoring.md)

Use **Source** or **Download HTML source** when a document needs features outside the preview profile. [Security & Authentication](/docs/admin/security-and-auth/#saved-artifacts-and-html) · [Artifact troubleshooting](/docs/reference/troubleshooting/artifacts/)

Active preview is available in supported browsers. This desktop build offers Source, static Preview, and Download.
