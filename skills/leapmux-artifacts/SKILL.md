---
name: leapmux-artifacts
description: Create, publish, and revise LeapMux artifacts for plans, design docs, Markdown documents, screenshots, images, UI mockups, visualizations, animations, interactive diagrams, charts, data tables, HTML previews, multi-section reports, or downloadable files. Activate whenever the user asks to write a plan or standalone Markdown document, share or update a screenshot or image, mock up or wireframe a UI, or visualize, animate, chart, tabulate, or build a report or interactive HTML preview. Check whether `$LEAPMUX_CONTROL_SOCK` is set before choosing the output format; if unset, fall back to ordinary Markdown or workspace files without calling `leapmux`.
user-invocable: true
argument-hint: "<plan, Markdown document, screenshot, UI mockup, visualization, animation, report, interactive HTML, or file to publish>"
---

# LeapMux Artifacts

Publish and revise plans, Markdown documents, screenshots, images, UI mockups, visualizations, interactive reports, sandboxed HTML previews, and exact downloadable files as versioned LeapMux artifacts.

Load [references/artifact-authoring.md](references/artifact-authoring.md) (or run `leapmux skill show leapmux-artifacts --reference artifact-authoring`) for full examples, the sandboxed HTML preview profile, limits, and revision syntax.

## 1. Check LeapMux Session Presence First

Do not assume you are outside LeapMux just because you have not run a shell command yet. Before choosing the output format for a plan, Markdown document, screenshot, image, UI mockup, visualization, animation, chart, report, or downloadable file, check whether `$LEAPMUX_CONTROL_SOCK` is set:

```sh
test -n "$LEAPMUX_CONTROL_SOCK" && echo "in-leapmux-tab"
```

- **If `$LEAPMUX_CONTROL_SOCK` is unset:** Do not call `leapmux artifact`. Respond with ordinary Markdown or workspace files as usual.
- **If `$LEAPMUX_CONTROL_SOCK` is set:** Publish during the active turn in the current agent tab using `leapmux` (or `"$LEAPMUX_CONTROL_CLI"` if the shell does not resolve `leapmux`).

## 2. Choose the Right Artifact Format

- **Plans, design docs, RFCs, specs, and generated Markdown documents (`--kind markdown`):** Whenever you write a plan or other standalone Markdown document — including after writing a `.md` file to disk — publish it with `leapmux artifact publish --kind markdown --input <file.md> --request-id <id> --json` (pass `--summary` for a short card subtitle; `--title` defaults to the first leading `# Heading`). It renders as a compact card in chat with **Open in tab** for a full-tab Markdown reader, `Preview`/`Source` toggle, quoting, and `.md` download, rather than leaving the user with only a file path.
- **Simple inline visuals (Mermaid diagrams, carousels, simple Markdown tables, fenced `csv`/`tsv` blocks):** Emit them directly in ordinary Markdown. LeapMux renders recognized blocks inline in chat so the user can turn any of them into an artifact on demand.
- **Multi-section reports, linked filterable tables, charts, or animated graph timelines (`--kind report`):** Prefer `--kind report` for structured interactive walkthroughs because reports run interactively on **both desktop and browser**. Inspect the JSON Schema with `leapmux artifact report-schema`, write the UTF-8 JSON file, and publish with `leapmux artifact publish --kind report`.
- **UI mockups, custom animations, or bespoke interactive visuals (`--kind html`):** Author a self-contained UTF-8 HTML file inside LeapMux's sandboxed HTML preview profile (pre-rendered HTML/SVG DOM including `<button>`, `<input>`, `<textarea>`, `<select>`/`<option>`/`<optgroup>`, `<details>`, and `<a href="...">` for external `http(s)://` URLs, local files — relative or absolute, with or without `#fragment` or `:line` — and in-document `#id` anchors; inline CSS with `:root` custom properties, everyday shorthands/gradients/shadows, pseudo-classes, and `[data-*]`/`[aria-*]` selectors; classic `<script>` with `getElementById`/`querySelector`/`querySelectorAll`, `textContent` on text-only leaf elements, `value`/`checked`/`selected`, `classList`/`setAttribute`/`removeAttribute`/`hidden`/`disabled`, `click`/`input`/`change` listeners, `stopPropagation`, and `setTimeout`/`requestAnimationFrame`; no `innerHTML`, `createElement`, `element.style`, `url(...)`, `position: fixed`, `<form>`, `<canvas>`, `window` listeners, remote resources, or ES modules). Note that static HTML previews render on both desktop and browser, while active HTML script execution runs in supported browsers — prefer `--kind report` whenever a structured report or animated graph timeline fits.
- **Screenshots, images, delimited tables, or binary downloads (`--kind image|csv|tsv|binary|...`):** Publish the exact bytes (or `--input -` from stdin) with `leapmux artifact publish --kind <kind>`. Pass a clear `--title` (for example, `'Login screen'` or `'Dashboard layout'`) so the card and version history stay identifiable.

## 3. Publish, Revise, and Verify

- **Revise instead of re-publishing whenever you update an existing artifact.** This applies to **every** artifact kind — updated screenshots of the same view or fix, iterated UI mockups and HTML previews, revised plans and docs, regenerated reports, and updated CSV/TSV or binary exports. Use `leapmux artifact revise` so every iteration stays in one artifact family and the user can compare versions in the same tab. Call `leapmux artifact publish` only for a distinct new artifact, or when the `--kind` changes (a revision must keep the base kind).
- Always pass `--json` on `publish` and `revise`, and keep the returned `artifactId`, `revisionId`, and `messageId` from the **latest** receipt. When publishing v2, v3, and later revisions, chain from the newest receipt — a stale `--base-revision` fails:

```sh
leapmux artifact revise "$ARTIFACT_ID" \
  --base-revision "$REVISION_ID" \
  --source-message "$MESSAGE_ID" \
  --input <updated-file> \
  --title '<title>' \
  --request-id <new-request-id> --json
```

- Leave `--kind` omitted on `revise` to inherit the base kind. `revise` does **not** inherit `--title` or `--summary`: pass `--title` (and `--summary` when helpful) for images and files that do not embed their own heading or title, otherwise the Worker falls back to the filename.
- Store scratch input files under `<git toplevel>/.leapmux/tmp/` (`mkdir -p .leapmux/tmp` first) instead of leaving untracked files in the workspace unless the user also asked for a workspace file.
- Pass a stable `--request-id` for each publication. Reuse the same `--request-id` only when retrying the exact same payload and metadata; pick a new `--request-id` when bytes or metadata change.
- Wait for the CLI receipt before telling the user the artifact is saved. If publication fails or the CLI is unavailable, include any useful Markdown in the reply and state the exact publication failure.
