---
title: "Artifacts and HTML Previews"
description: "Recover from artifact publication, revision access, and HTML preview problems."
type: docs
weight: 5
---

Fixes for publishing artifacts from an agent or terminal tab, inspecting CSV/TSV tables, opening revision links, running sandboxed HTML previews, and saving Git file downloads. For workflows and controls, see [Interactive Artifacts](/docs/using/interactive-artifacts/).

### Agent cannot publish an artifact

**Symptom**
`leapmux artifact publish` or `revise` fails inside an agent or terminal shell.

**Cause**
Artifact publication requires an active agent turn or a workspace terminal tab with `LEAPMUX_CONTROL_SOCK` set (Quake terminals are not supported), or the provider's sandbox blocked access to the control socket.

**Fix**
In the affected tab's shell, check whether `LEAPMUX_CONTROL_SOCK` is set and run `leapmux artifact --help`. Publish during an active agent turn or inside a workspace terminal tab using that tab's local control connection. If the provider reports an operating-system permission error for the socket, inspect the tool's current permission prompt or sandbox settings.

### Table shows a CSV or TSV error

**Symptom**
A CSV or TSV artifact fails to parse and displays an error instead of a table.

**Cause**
One or more rows have mismatched field counts, malformed quotes around delimiters or line breaks, or a missing header row.

**Fix**
Find the row or column reported in the error, then check the header, field count, and quoting around delimiters or line breaks. Use **Download original** to inspect the exact saved bytes.

### Revision link fails to open

**Symptom**
Opening a copied revision link fails or denies access.

**Cause**
You are not signed in to the account that owns the Worker, or the source message and saved viewer are no longer retained.

**Fix**
Sign in to the account that owns the Worker and confirm the source message or saved viewer is still available. If another authorized viewer has the revision open, copy a fresh link with **Copy revision link**.

### Message button is unavailable

**Symptom**
The **Message** button (tooltip: **Back to Message**) in an artifact tab is disabled or unavailable.

**Cause**
The revision is still retained in the Artifacts Library or saved viewer after its original chat message was removed or compacted.

**Fix**
Read or download the revision from the open viewer or Artifacts Library while it remains available.

### HTML stays static or Run Preview fails

**Symptom**
An HTML artifact opens as a static document or fails when you click **Run Preview**.

**Cause**
The markup uses unsupported features, the file exceeds the preview size limit, or its script uses operations disallowed inside the isolated QuickJS Web Worker sandbox.

**Fix**
Read the diagnostic message near **Preview**. Use **Source** or **Download HTML source** to inspect the raw markup, or click **Open in Offline Browser Tab** when full Chromium rendering (such as `<canvas>` or WebGL) is required.

### Saved Git download reports that the version changed

**Symptom**
Downloading a saved Git copy from the file viewer reports that the version changed.

**Cause**
The selected **Head** or **Staged** ref moved between opening the preview and starting the download.

**Fix**
Switch to the intended **Head** or **Staged** view again, verify its source, and start the download from that view.
