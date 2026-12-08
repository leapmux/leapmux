---
name: leapmux-artifacts
description: Create, publish, and revise LeapMux artifacts for plans, design docs, Markdown documents, screenshots, images, SVG diagrams, PDFs, UI mockups, visualizations, animations, interactive diagrams, charts, data tables, HTML previews, multi-section reports, or downloadable files. Activate whenever the user asks to write a plan or standalone Markdown document, share or update a screenshot or image, mock up or wireframe a UI, or visualize, animate, chart, tabulate, or build a report or interactive HTML preview. Check whether `$LEAPMUX_CONTROL_SOCK` is set before choosing the output format; if unset, fall back to ordinary Markdown or workspace files without calling `leapmux`.
user-invocable: true
argument-hint: "<plan, Markdown document, screenshot, SVG, PDF, UI mockup, visualization, animation, report, interactive HTML, or file to publish>"
---

# LeapMux Artifacts

Publish and revise plans, Markdown documents, screenshots, images, standalone SVGs, PDFs, UI mockups, visualizations, interactive reports, sandboxed HTML previews, and exact downloadable files as versioned LeapMux artifacts.

Load [references/artifact-authoring.md](references/artifact-authoring.md) (or run `leapmux skill show leapmux-artifacts --reference artifact-authoring`) for full examples, the sandboxed HTML preview profile, limits, and revision syntax.

## 1. Check LeapMux Session Presence First

Do not assume you are outside LeapMux just because you have not run a shell command yet. Before choosing the output format for a plan, Markdown document, screenshot, image, SVG, PDF, UI mockup, visualization, animation, chart, report, or downloadable file, check whether `$LEAPMUX_CONTROL_SOCK` is set:

```sh
test -n "$LEAPMUX_CONTROL_SOCK" && echo "in-leapmux-tab"
```

- **If `$LEAPMUX_CONTROL_SOCK` is unset:** Do not call `leapmux artifact`. Respond with ordinary Markdown or workspace files as usual.
- **If `$LEAPMUX_CONTROL_SOCK` is set:** Publish from an active agent turn or a workspace terminal tab using `leapmux` (or `"$LEAPMUX_CONTROL_CLI"` if the shell does not resolve `leapmux`). Quake terminals cannot publish artifacts.

## 2. Choose the Right Artifact Format

- **Plans, design docs, RFCs, specs, and generated Markdown documents (`markdown`):** Whenever you write a plan or other standalone Markdown document — including after writing a `.md` file to disk — publish it with `leapmux artifact publish <file.md> --json` (`--kind` is inferred from `.md`/`.markdown`, `--request-id` is auto-generated, and `--title` defaults to the first leading `# Heading`; pass `--summary` for a short card subtitle). It renders as a compact card in chat with **Open in tab**, `Preview`/`Source` toggle, quoting, **Export as HTML**, and `.md` download.
- **Simple inline visuals (Mermaid diagrams, carousels, simple Markdown tables, fenced `csv`/`tsv` blocks):** Emit them directly in ordinary Markdown. LeapMux renders recognized blocks inline in chat so the user can turn any of them into an artifact on demand. Separate carousel slides with a line that holds only `<!-- slide -->`, and give a `csv` or `tsv` block a header row and the same number of fields in every row. The section "Write Markdown That LeapMux Renders" of the **leapmux** skill gives each form.
- **Multi-section reports, linked filterable tables, charts, embedded images, or animated graph timelines (`--kind report`):** Inspect the JSON Schema with `leapmux artifact report-schema`, write the UTF-8 JSON file (up to 10 MiB; supports `image` blocks with base64 raster `data`, `alt`, and `caption`), and publish with `leapmux artifact publish --kind report <report.json> --json`. For live Browser tabs, generate reports directly with `leapmux browser report --publish` (diagnostic snapshot) or `leapmux browser screenshot --viewports 1440x900,390x844 --publish` (responsive matrix).
- **UI mockups, custom animations, or bespoke interactive visuals (`html`):** Author a self-contained UTF-8 HTML file (up to 10 MiB) inside LeapMux's sandboxed HTML preview profile (pre-rendered HTML/SVG DOM, inline CSS with `:root` custom properties, and classic `<script>` running in an isolated QuickJS WASM Worker on **both browser and Tauri Desktop**). Publish with `leapmux artifact publish <file.html> --json`.
- **Standalone SVGs (`svg`) and PDFs (`pdf`):** Publish `.svg` files (root `<svg xmlns="http://www.w3.org/2000/svg">`, rendered safely via `<img src="blob:...">` with pan/zoom) or `.pdf` files (up to 10 MiB, rendered lazily via `pdfjs-dist` Canvas + Worker) directly with `leapmux artifact publish <file.svg|file.pdf> --json`.
- **Screenshots, images, delimited tables, or binary downloads (`image|csv|tsv|binary|...`):** Publish the exact bytes (up to 10 MiB, or `--input -` with explicit `--kind` from stdin) with `leapmux artifact publish <file> --title '<title>' --json`.

## 3. Publish, Revise, List, Hide, and Verify

- **Revise instead of re-publishing whenever you update an existing artifact.** This applies to **every** artifact kind — updated screenshots, iterated UI mockups and HTML previews, revised plans and docs, regenerated reports, and updated SVGs/PDFs/CSVs. Use `leapmux artifact revise <artifactId> <updated-file> --json` (or `leapmux browser screenshot --revise <artifactId> --json` for visual regression chains so the user can inspect diffs in Image Compare mode) so every iteration stays in one artifact family. Omit `--base-revision` and `--source-*` to resolve the current head from the Artifacts Library automatically, or pass `--base-revision` explicitly for optimistic concurrency.
- Inspect existing artifacts on the Worker with `leapmux artifact list [--kind ...] [--query ...] --json`, download bytes with `leapmux artifact get <artifactId> [--output <path>]`, and soft-hide obsolete items from the Artifacts Library with `leapmux artifact hide <artifactId>` (or `--undo` to restore).
- Leave `--kind` omitted on `revise` to inherit the base kind. `revise` does **not** inherit `--title` or `--summary`: pass `--title` (and `--summary` when helpful) for images and files that do not embed their own heading or title.
- Link files, lines, and images inside a Markdown artifact, a report `markdown` block, or an HTML `<a href>`, as in a reply: `[src/auth.ts:42](src/auth.ts#L42)` and `[src/auth.ts:42-50](src/auth.ts#L42-L50)` open in LeapMux's file viewer. A relative path resolves against the working directory of the agent that published the artifact, so use absolute paths in an artifact that must work elsewhere. See "Links to files, lines, and images" in [references/artifact-authoring.md](references/artifact-authoring.md).
- Store scratch input files under `$LEAPMUX_DIR/tmp/` (`mkdir -p "${LEAPMUX_DIR:?}/tmp"` first) instead of leaving untracked files in the workspace unless the user also asked for a workspace file.
- Pass an explicit `--request-id` when you want deterministic idempotent retry of the exact same payload and metadata; omit it for one-shot commands.
- Wait for the CLI receipt before telling the user the artifact is saved. If publication fails or the CLI is unavailable, include any useful Markdown in the reply and state the exact publication failure.
