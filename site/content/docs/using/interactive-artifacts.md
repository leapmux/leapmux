---
title: "Interactive Artifacts"
description: "Inspect saved visuals, quote a selection, and publish versioned reports and files from an agent turn."
weight: 4
---

Use an artifact when a result should remain available after the agent finishes. Ask for a Mermaid diagram, a carousel, a Markdown table, or a fenced CSV or TSV table. For a report with several sections, ask the agent to publish a report. LeapMux recognizes supported visuals in a completed reply without an Agent Skill.

## Inspect and share a revision

A single visual can appear inline. Open it with **Open in tab** to inspect that revision separately in the same tile. The revision control lists available versions. Open a newer revision to compare it with the one you already have open. Use **Back to message** to return to the source when it is available.

{{< screenshot src="interactive-artifacts" alt="A saved Mermaid diagram in a LeapMux artifact tab with version, source, and download controls" >}}

On a narrow screen, **More** holds the save, link, and download actions. The revision and source controls appear above the visual.

{{< screenshot src="interactive-artifacts-mobile" alt="A saved Mermaid diagram in the single-column mobile layout" >}}

Use **Copy revision link** to link to the exact version. The link opens after sign-in for an account with access. Use **Download original** to save the input bytes. A CSV or TSV table preserves values such as `0042` in the preview. Use **Copy as Markdown** on an inline delimited table when you need a Markdown version.

In a report, switch to **Data** and choose **Download CSV** on a table. The export uses the current filters and escapes text that starts like a spreadsheet formula. **Download original** saves the report's original JSON.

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
  "summary": "The build queue completed twelve jobs.",
  "blocks": [
    {"id": "results", "title": "Build results", "metric": {"label": "Completed", "value": "12"}},
    {"id": "queue", "title": "Queue flow", "mermaid": "flowchart LR\n  Queue --> Runner --> Complete"}
  ]
}
```

```sh
leapmux artifact publish --kind report --input ci-report.json --request-id ci-report-1 --json
```

The command returns the artifact ID, revision ID, revision number, and source message ID. Reuse the request ID when retrying the same input and metadata. Use the IDs from the receipt to publish a new version with `leapmux artifact revise`. The [artifact command reference](/docs/reference/commands/artifacts/) lists the required flags and supported formats.

Reports use lower camel case JSON keys. Use unique IDs in each collection and give each block one body. Table rows need one cell for every column. Filters and table charts use existing table and column IDs. Graph edges use existing node IDs. A timeline step may highlight nodes and edges and select a row in the graph's linked table.

CSV and TSV use a header and the same number of fields in each record. Files use UTF-8 for text and their original bytes for images and other binary data. Use `--input -` to read a byte stream. The command refuses an artifact that exceeds the size limit.

## Open HTML

Published HTML opens in an artifact tab. Repository `.html` and `.htm` files also offer **Preview** in the [File Browser](/docs/using/file-browser/). The artifact opens a saved revision. The file viewer reads the Working, Head, or Staged copy you select.

Preview first shows a static document. Use **Run preview** to start supported scripts and **Stop preview** to return to the static view. The preview supports a standalone subset of HTML, CSS, SVG, and JavaScript. It isolates scripts from the browser and operating system. Use **Source** or download the bytes when the document uses unsupported features. See [Security & Authentication](/docs/admin/security-and-auth/) for what the preview and Hub can access and [artifact troubleshooting](/docs/reference/troubleshooting/artifacts/) for recovery steps.

Active preview is available in supported browsers. This desktop build offers Source, static Preview, and Download.
