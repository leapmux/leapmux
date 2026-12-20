# Publish an artifact

Use ordinary assistant Markdown for a Mermaid diagram, carousel, simple Markdown table, or fenced `csv`/`tsv` block. Use the scoped CLI when the user needs a plan or standalone Markdown document, a screenshot or image, a standalone SVG or PDF, a UI mockup or interactive HTML preview, a composed report, an exact file download, or an updated revision of an existing artifact.

Use the current launch's `LEAPMUX_CONTROL_CLI` executable if the shell does not resolve `leapmux`. Publish during an active agent turn or inside a workspace terminal tab (quake terminals are not supported). Read `leapmux artifact --help` for all commands and flags.

## Markdown document (plans, specs, RFCs)

Publish plans, architecture specs, audit write-ups, and other generated Markdown files. `--kind` is inferred from `.md`/`.markdown`, `--request-id` is auto-generated when omitted, and `--title` defaults to the first leading `# Heading`:

```sh
# Publish a plan or document you wrote to disk
leapmux artifact publish docs/plan.md \
  --summary 'Phased rollout plan and verification checklist' --json

# Or publish a scratch file with an explicit request ID for idempotent retry
leapmux artifact publish "$LEAPMUX_DIR/tmp/rfc.md" \
  --title 'Session migration RFC' --request-id session-rfc-v1 --json
```

When you revise the plan or document, publish the updated Markdown as a new version with `leapmux artifact revise` so the user can switch between versions in the same tab.

## Links to files, lines, and images

A Markdown artifact and an `<a href>` of an HTML preview take the link forms of a reply (the section "Write Markdown That LeapMux Renders" of the **leapmux** skill). For example, `[src/auth.ts:42](src/auth.ts#L42)` opens the file at that line in LeapMux's file viewer, on the artifact's Worker, and `[src/auth.ts:42-50](src/auth.ts#L42-L50)` opens it at that range. Two rules differ from a reply:

- A relative path resolves against the working directory of the agent that published the artifact. A preview in an archived workspace resolves it against the Worker's home directory, so use absolute paths in an artifact that must keep working there.
- `![Login screen](out/login.png)` shows a local image only while the file exists on the Worker. Publish an image that must outlive its file as an artifact of its own.

## Multi-section reports

Write rich multi-section reports as self-contained HTML (`.html`, up to 10 MiB) or Markdown (`.md`) and publish them with `leapmux artifact publish <file> --json`. Use HTML when you want custom layout, metric cards, filterable tables, inline SVG charts, or embedded screenshots (`data:image/png;base64,...`), and Markdown when prose, code blocks, and Mermaid diagrams suffice.

```sh
leapmux artifact publish "$LEAPMUX_DIR/tmp/ci-report.html" --title 'CI run report' --json
```

## Screenshots, images, SVGs, PDFs, and files

All artifact kinds support sources up to **10 MiB** (`10,485,760` bytes). Common extensions (`.md`, `.markdown`, `.html`, `.htm`, `.svg`, `.pdf`, `.csv`, `.tsv`, `.mmd`, `.mermaid`, `.png`, `.jpg`, `.jpeg`, `.gif`, `.webp`) infer `--kind` automatically.

```sh
leapmux artifact publish "$LEAPMUX_DIR/tmp/login-before.png" \
  --title 'Login screen' --summary 'Before spacing fix' --json
leapmux artifact publish "$LEAPMUX_DIR/tmp/architecture.svg" --title 'Architecture diagram' --json
leapmux artifact publish "$LEAPMUX_DIR/tmp/benchmark.pdf" --title 'Benchmark report' --json
leapmux artifact publish timings.csv --json
leapmux artifact publish --kind binary --input - --file-name results.zip \
  --title 'CI raw results' --media-type application/zip --json < results.zip
```

- **Browser captures:** Promote directly from a Browser tab with `leapmux browser screenshot --publish` (or `--revise <artifactId>` for multi-revision Compare mode, or `--viewports 1440x900,390x844 --publish` for a responsive viewport matrix report), `leapmux browser report --publish` for a diagnostic snapshot report, `leapmux browser downloads --save <id> --publish`, or `leapmux browser picks --publish-crop <id>`.
- **Standalone SVGs (`--kind svg`):** Must be well-formed UTF-8 XML with a single root `<svg xmlns="http://www.w3.org/2000/svg">` element. LeapMux renders them safely via `<img src="blob:...">` inside `PanZoomViewport`.
- **PDFs (`--kind pdf`):** Must contain a `%PDF-` header within the first 1,024 bytes. LeapMux renders them lazily with `pdfjs-dist` Canvas + Web Worker.
- Supply `--title` for a screenshot, image, SVG, PDF, or binary stream so the card and version history stay identifiable (otherwise the Worker falls back to the filename).

## HTML preview profile (UI mockups and interactive visuals)

Publish a self-contained UTF-8 HTML file (up to **10 MiB**) with `leapmux artifact publish <file.html> --json` for UI mockups, wireframes, custom animations, and bespoke interactive visuals. Preview renders HTML, CSS, and animations immediately (pausing CSS motion under `prefers-reduced-motion: reduce`), and the reader selects **Run preview** to start inline classic scripts inside an isolated QuickJS WASM Web Worker on **both browser and Tauri Desktop**. When a document needs `<canvas>`, WebGL, or browser APIs outside the QuickJS profile, the reader can click **Open in offline Browser tab** to render it in a hermetic offline Chromium tab with zero network egress.

### Supported markup, CSS, and script API

- **Pre-rendered HTML & SVG DOM:** Use semantic containers (`article`, `section`, `header`, `footer`, `main`, `nav`, `aside`, `div`, `span`, `figure`, `figcaption`, headings, paragraphs, lists, tables, `blockquote`, `pre`, `code`, `kbd`, `time`, `progress`, `meter`, `output`, `fieldset`, `legend`), `<details>`/`<summary>`, `<a href="...">` (for external `http(s)://` URLs, local files — relative or absolute, with or without `#fragment` or `:line`, handled like Markdown links — and in-document `#id` fragment links), `<button>`, `<input>` (`button`, `range`, `number`, `text`, `checkbox`, `radio`), `<textarea>`, and `<select>`/`<option>`/`<optgroup>`. `<body>` also forwards `class` and `data-*` attributes onto the Shadow DOM surface container (matching `body.dark`, `body[data-theme="dark"]`, and `body:not(.dark)` selectors). Use `data-*` attributes, ARIA state attributes (`aria-pressed`, `aria-expanded`, `aria-selected`, `aria-current`, `aria-hidden`, `aria-label`, `role`), `hidden`, `disabled`, `readonly`, and `selected`. Embed PNG (including APNG), JPEG, GIF, or WebP images directly as `data:image/png;base64,...`, `data:image/jpeg;base64,...`, `data:image/gif;base64,...`, or `data:image/webp;base64,...` (up to 2,097,152 characters — ~1.5 MiB raw — per `<img>`, bounded overall by the 10 MiB markup limit). Use inline SVG (`svg`, `g`, `path`, `circle`, `ellipse`, `line`, `polyline`, `polygon`, `rect`, `text`, `tspan`, `title`, `desc`) with geometry, paths, `transform`, `stroke-dasharray`, and fills/strokes.
- **CSS:** Style the document with inline declarations or a `<style>` element. Supports `:root`/`:host` single-level CSS custom properties (`--token` with literal colors, lengths, shadows, gradients, `color-mix(...)`, or font stacks, consumed via `var(--token)` with optional literal fallback), `*`, tag/class/ID selectors (up to 8 segments), combinators (` `, `>`, `+`, `~`), interactive and structural pseudo-classes (`:hover`, `:focus-visible`, `:active`, `:disabled`, `:checked`, `:placeholder-shown`, `:read-only`, `:indeterminate`, `:first-child`, `:last-child`, `:nth-child(...)`, `:nth-last-child(...)`, and 1-level `:not(...)`, `:is(...)`, `:where(...)`), and exact state attribute selectors (`[data-*="..."]`, `[aria-*="..."]`, `[hidden]`, `[open]`, `[disabled]`, `[readonly]`, `[selected]`). Supports responsive and preference `@media` queries (`min-width`, `max-width`, `width`/`height` ranges, `orientation`, `prefers-color-scheme`, `prefers-reduced-motion`, `prefers-contrast`, `hover`, `pointer`), `!important` on non-motion properties (such as `[hidden] { display: none !important; }`), everyday layout and styling properties including `box-sizing`, `appearance`, `resize`, `margin*`/`padding*`/`inset*`, `border*`/`outline*` shorthands, `background` colors/`color-mix(...)`/`oklab(...)` and `linear-gradient`/`radial-gradient`/`conic-gradient`, `box-shadow`, `text-shadow`, `text-wrap`, `flex`/`flex-flow` and `grid` (`repeat(auto-fit, minmax(...))`), 1-level `calc(...)`/`min(...)`/`max(...)`/`clamp(...)` (with 1-level `var()`), capped `z-index` (`-10..100`), `cursor`, `transition`, `animation`, and `@keyframes`.
- **Virtual DOM script API (classic inline `<script>` only):** Access `document.body` (for `classList`, `getAttribute`/`hasAttribute`/`setAttribute`/`removeAttribute` on `class` and `data-*`, `querySelector`/`querySelectorAll`, and `addEventListener`), and find pre-rendered elements with `document.getElementById`, `document.querySelector`, `document.querySelectorAll` (up to 256 matches), and element-scoped `querySelector`/`querySelectorAll`/`closest`/`matches`. Set `textContent` on text-only leaf elements (elements with no element descendants). Update controls, visibility, state, and SVG graphics through `value` (on `<input>`, `<textarea>`, and `<select>`), `checked`, `selected`, `hidden`, `disabled`, `open`, `classList` (`add`, `remove`, `contains`, `toggle`), `getAttribute`/`hasAttribute`/`setAttribute`/`removeAttribute` (for `class`, `data-*`, ARIA states, `hidden`, `disabled`, `readonly`, `selected`, `open`, `title`, and SVG geometry/`d`/`points`/`fill`/`stroke`/`transform`). Listen for `click`, `input`, or `change` on elements, `document.body`, or the virtual `document` with `addEventListener` and `event.stopPropagation()`. Schedule work with `setTimeout`/`clearTimeout` or `requestAnimationFrame`/`cancelAnimationFrame`, and log preview messages with `console.log`.

Use `font: inherit` on buttons to match nearby text. A font shorthand can also specify style, weight, size, optional line height, and a font stack, as in `font: italic 600 14px/1.5 system-ui, sans-serif`. The preview supports `-webkit-font-smoothing`, `-moz-osx-font-smoothing`, `scrollbar-width`, and `scrollbar-gutter`. Use `shape-rendering="crispEdges"` on SVGs such as QR codes, or set `shape-rendering` in CSS.

For responsive layouts, use grid tracks such as `minmax(0, 1fr) 12rem` or a flex basis such as `flex: 1 1 min-content`. The preview accepts font weights from 1 through 1000, `small-caps` in the font shorthand, and unquoted family names such as `Open Sans`. Quote multiword families in custom properties. A gradient can include a position, size and repeat mode, as in `background: linear-gradient(to right, transparent, #fff) center / cover no-repeat`. Omit background attachment keywords such as `fixed`.

**Preview may look different** means the preview skipped a recognized styling hint, such as `backdrop-filter: blur(4px)`. The reader can still run supported scripts. Unrecognized properties, external resources, and limit violations prevent execution.

### Not supported in preview

- DOM construction or HTML injection (`innerHTML`, `createElement`, `appendChild`), direct `element.style` mutations, and `id`/`src`/`href`/`style`/`on*` attribute writes (pre-render the DOM/SVG and toggle CSS classes, `hidden`, `data-*`, or ARIA attributes instead).
- External resource loading or layout escape: `url(...)` anywhere in CSS, `position: fixed`, nested `var()` chains, `!important` on `animation*`/`transition*` properties or inside `@keyframes`, CSS nesting, pseudo-elements (`::before`/`::after`), `@import`, `@font-face`, remote URLs, and external stylesheets/scripts.
- Form submission and tags outside the allowlist, including `<form>` and `<canvas>`, unsafe link schemes (`javascript:`, `data:`, `mailto:`, non-local `file://`), and SVG `<defs>`, `<marker>`, `<linearGradient>`, and `<animate>`.
- `window` event listeners, ES modules (`type="module"`), and general browser APIs (`fetch`, `localStorage`, navigation).

### Limits

Keep markup within **10 MiB**, 2,000 nodes (max depth 48), 500 style/keyframe rules (max 32 declarations per rule), 32 active timers, 256 `querySelectorAll` matches, and 256 DOM patches per turn.

Each embedded `<img>` `src` data URI accepts up to 2,097,152 characters (~1.5 MiB raw PNG, JPEG, GIF, or WebP, including animated rasters), bounded overall by the 10 MiB markup limit and the cumulative raster pixel budget.

Each SVG `d` or `points` attribute accepts up to 65,536 characters. Together these attributes can contain up to 524,288 characters in the document. A single script operation can write at most 524,288 geometry characters, counting every replacement.

Save this example as `$LEAPMUX_DIR/tmp/queue.html`. The range input updates the queue target after the reader selects **Run preview**.

```html
<!doctype html>
<label>Queue target <input id="target" type="range" min="1" max="9" value="2"></label>
<p id="status">Static queue</p>
<script>
  const status = document.getElementById('status');
  const target = document.getElementById('target');
  status.textContent = 'Queue ready';
  target.addEventListener('input', () => {
    status.textContent = 'Queue target ' + target.value;
  });
</script>
```

```sh
leapmux artifact publish "$LEAPMUX_DIR/tmp/queue.html" --title 'Queue controls' --json
```

## Revise, list, download, and hide artifacts

Always prefer `leapmux artifact revise` over `leapmux artifact publish` when providing an updated version of an artifact you already published — including updated screenshots, iterated UI mockups and HTML previews, revised plans or design docs, regenerated reports, and refreshed SVGs, PDFs, or CSVs.

```sh
# Revise using automatic head resolution via the Artifacts Library
leapmux artifact revise "$ARTIFACT_ID" "$LEAPMUX_DIR/tmp/login-after.png" \
  --title 'Login screen' --summary 'After spacing fix' --json

# Or pass an explicit --base-revision and --request-id for deterministic retry
leapmux artifact revise "$ARTIFACT_ID" --base-revision "$REVISION_ID" \
  --source-message "$MESSAGE_ID" --input "$LEAPMUX_DIR/tmp/ci-report-v2.html" \
  --request-id ci-run-second --json

# List, download, and soft-hide artifacts on the current Worker
leapmux artifact list --kind markdown,svg --query design --json
leapmux artifact get "$ARTIFACT_ID" --output downloaded.md
leapmux artifact hide "$ARTIFACT_ID"
leapmux artifact hide "$ARTIFACT_ID" --undo
```

- Omit `--kind` on `revise` to inherit the base kind.
- Pass `--title` (and `--summary` when useful) on `revise` for images and files that do not embed their own title; omitting `--title` falls back to the document's heading/title or the filename.
- Wait for the receipt before telling the user the artifact is saved. If publication fails or the CLI is unavailable, send any useful Markdown in the reply and describe the exact publication failure.
