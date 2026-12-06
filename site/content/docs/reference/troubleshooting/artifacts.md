---
title: "Artifacts and HTML Previews"
description: "Recover from artifact publication, revision access, and HTML preview problems."
weight: 5
---

| Symptom | What to check |
| --- | --- |
| The agent cannot publish | In the affected agent's shell, check whether `LEAPMUX_CONTROL_SOCK` is set and run `leapmux artifact --help`. Publish during the active turn using that tab's local control connection. If the provider reports an operating-system permission error for the socket, inspect the tool's current permission prompt or sandbox settings. |
| The report fails validation | Run `leapmux artifact report-schema` for the JSON fields. Read the validation error for the ID, column, or block that caused it. |
| The table shows a CSV or TSV error | Find the row or column in the error. Check the header, the field count, and quoting around delimiters or line breaks. Download the original bytes to inspect the input. |
| A revision link fails to open | Sign in to the account that owns the Worker. Confirm the source message or saved viewer is still available. If another authorized viewer opens the revision, use its **Copy revision link**. |
| **Back to message** is unavailable | The revision can still be in the saved viewer after its source message is removed. Read or download it from that viewer while it is available. |
| HTML stays static or Run fails | Read the message near **Preview**. Source and download are available when markup uses unsupported features, the file exceeds the preview limit, or its script cannot run on the current surface. |
| A saved Git download reports that the version changed | Switch to the intended Head or Staged view again, verify its source, and start the download from that view. |

See [Interactive Artifacts](/docs/using/interactive-artifacts/) for the publishing and revision workflows.
