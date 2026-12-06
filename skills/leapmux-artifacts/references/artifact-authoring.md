# Publish an artifact

Use ordinary assistant Markdown for a Mermaid diagram, carousel, simple Markdown table, or fenced `csv`/`tsv` block. Use the scoped CLI when the user needs a plan or standalone Markdown document, a screenshot or image, a UI mockup or interactive HTML preview, a composed report, an exact file download, or an updated revision of an existing artifact.

Use the current launch's `LEAPMUX_CONTROL_CLI` executable if the shell does not resolve `leapmux`. Publish during the active turn in the current agent tab. Read `leapmux artifact --help` and, for a report, `leapmux artifact report-schema`.

## Markdown document (plans, specs, RFCs)

Publish plans, architecture specs, audit write-ups, and other generated Markdown files with `--kind markdown`. Even when you also save the file to the workspace (for example `docs/plan.md`), publishing it gives the user a versioned card in chat with **Open in tab**, full-tab rendered Markdown (including tables, code blocks, checklists, and embedded Mermaid diagrams), a `Preview`/`Source` toggle, quoting back to chat, and `.md` download.

```sh
# Publish a plan or document you wrote to disk (--title defaults to its leading # Heading)
leapmux artifact publish --kind markdown --input docs/plan.md \
  --summary 'Phased rollout plan and verification checklist' --request-id rollout-plan-v1 --json

# Or write a scratch file when the user did not ask for a tracked workspace file
leapmux artifact publish --kind markdown --input .leapmux/tmp/rfc.md \
  --title 'Session migration RFC' --request-id session-rfc-v1 --json
```

If `--title` is omitted, the Worker extracts the first leading `# Heading` (skipping optional YAML frontmatter) and otherwise falls back to the filename. When you revise the plan or document, publish the updated Markdown as a new version with `leapmux artifact revise` so the user can switch between versions in the same tab.

## Report

Prefer `--kind report` for structured interactive walkthroughs (linked tables, filters, charts, metrics, and animated graph timelines) because reports run interactively on both desktop and browser.

Create a UTF-8 JSON file with version `1`, a title, and at least one block. Use `leapmux artifact report-schema` for block types and field names. The [Interactive Artifacts guide](https://leapmux.dev/docs/using/interactive-artifacts/index.md) describes the cross-field rules.

```json
{
  "version": 1,
  "title": "CI run",
  "blocks": [
    {"id": "tests", "title": "Tests", "metric": {"label": "Passed", "value": "42"}}
  ]
}
```

```sh
leapmux artifact publish --kind report --input .leapmux/tmp/ci-report.json --request-id ci-run-initial --json
```

## Screenshots, images, and files

```sh
leapmux artifact publish --kind image --input .leapmux/tmp/login-before.png \
  --title 'Login screen' --summary 'Before spacing fix' --request-id login-screen-v1 --json
leapmux artifact publish --kind csv --input timings.csv --request-id ci-timings-1 --json
leapmux artifact publish --kind binary --input - --file-name results.zip \
  --title 'CI raw results' --media-type application/zip --request-id ci-archive-1 --json < results.zip
```

Supply `--title` for a screenshot, image, or binary stream so the card and version history stay identifiable (otherwise the Worker falls back to the filename). Keep binary and image inputs as raw bytes. When you retake a screenshot of the same view or regenerate the same file, publish it as a revision with `leapmux artifact revise` instead of calling `publish` again.

## HTML preview profile (UI mockups and interactive visuals)

Publish a self-contained UTF-8 HTML file with `--kind html` for UI mockups, wireframes, custom animations, and bespoke interactive visuals. Preview starts with static markup (which renders on both desktop and browser). In supported browsers, the reader selects **Run preview** to start inline classic scripts and supported animation; desktop builds offer Source, static Preview, and Download.

### Supported markup, CSS, and script API

- **Pre-rendered HTML & SVG DOM:** Use semantic containers (`article`, `section`, `header`, `footer`, `main`, `nav`, `aside`, `div`, `span`, `figure`, `figcaption`, headings, paragraphs, lists, tables, `blockquote`, `pre`, `code`, `kbd`, `time`, `progress`, `meter`, `output`, `fieldset`, `legend`), `<details>`/`<summary>`, `<a href="...">` (for external `http(s)://` URLs, local files — relative or absolute, with or without `#fragment` or `:line`, handled like Markdown links — and in-document `#id` fragment links), `<button>`, `<input>` (`button`, `range`, `number`, `text`, `checkbox`, `radio`), `<textarea>`, and `<select>`/`<option>`/`<optgroup>`. Use `data-*` attributes, ARIA state attributes (`aria-pressed`, `aria-expanded`, `aria-selected`, `aria-current`, `aria-hidden`, `aria-label`, `role`), `hidden`, `disabled`, `readonly`, and `selected`. Embed PNG or JPEG images directly as `data:image/png;base64,...` or `data:image/jpeg;base64,...` (up to 96 KiB per image). Use inline SVG (`svg`, `g`, `path`, `circle`, `ellipse`, `line`, `polyline`, `polygon`, `rect`, `text`, `tspan`, `title`, `desc`) with geometry, paths, `transform`, `stroke-dasharray`, and fills/strokes.
- **CSS:** Style the document with inline declarations or a `<style>` element. Supports `:root`/`:host` single-level CSS custom properties (`--token` with literal colors, lengths, shadows, gradients, or font stacks, consumed via `var(--token)` with optional literal fallback), `*`, tag/class/ID selectors, combinators (` `, `>`, `+`, `~`), interactive and structural pseudo-classes (`:hover`, `:focus-visible`, `:active`, `:disabled`, `:checked`, `:first-child`, `:last-child`, `:nth-child(...)`, `:not(...)`), and exact state attribute selectors (`[data-*="..."]`, `[aria-*="..."]`, `[hidden]`, `[open]`, `[disabled]`, `[readonly]`, `[selected]`). Supports everyday layout and styling properties including `box-sizing`, `margin*`/`padding*`, `border*`/`outline` shorthands, `background` colors and `linear-gradient`/`radial-gradient`, `box-shadow`, `flex` and `grid` (`repeat(auto-fit, minmax(...))`), `calc(...)` (1-level), bounded `z-index` (`-10..100`), `cursor`, `transition`, `animation`, and `@keyframes`.
- **Virtual DOM script API (classic inline `<script>` only):** Find pre-rendered elements with `document.getElementById`, `document.querySelector`, `document.querySelectorAll` (up to 256 matches), and element-scoped `querySelector`/`querySelectorAll`/`closest`/`matches`. Set `textContent` on text-only leaf elements (elements with no element descendants). Update controls, visibility, state, and SVG graphics through `value` (on `<input>`, `<textarea>`, and `<select>`), `checked`, `selected`, `hidden`, `disabled`, `open`, `classList` (`add`, `remove`, `contains`, `toggle`), `getAttribute`/`hasAttribute`/`setAttribute`/`removeAttribute` (for `class`, `data-*`, ARIA states, `hidden`, `disabled`, `readonly`, `selected`, `open`, `title`, and SVG geometry/`d`/`points`/`fill`/`stroke`/`transform`). Listen for `click`, `input`, or `change` on elements or the virtual `document` with `addEventListener` and `event.stopPropagation()`. Schedule work with `setTimeout`/`clearTimeout` or `requestAnimationFrame`/`cancelAnimationFrame`, and log preview messages with `console.log`.

### Not supported in preview

- DOM construction or HTML injection (`innerHTML`, `createElement`, `appendChild`), direct `element.style` mutations, and `id`/`src`/`href`/`style`/`on*` attribute writes (pre-render the DOM/SVG and toggle CSS classes, `hidden`, `data-*`, or ARIA attributes instead).
- External resource loading or layout escape: `url(...)` anywhere in CSS, `position: fixed`, nested `var()` chains, `@import`, `@font-face`, remote URLs, and external stylesheets/scripts.
- Form submission and tags outside the allowlist, including `<form>` and `<canvas>`, unsafe link schemes (`javascript:`, `data:`, `mailto:`, non-local `file://`), and SVG `<defs>`, `<marker>`, `<linearGradient>`, and `<animate>`.
- `window` event listeners, ES modules (`type="module"`), and general browser APIs (`fetch`, `localStorage`, navigation).

### Limits

Keep markup within 512 KiB, 2,000 nodes (max depth 48), 500 style/keyframe rules (max 32 declarations per rule), 32 active timers, 256 `querySelectorAll` matches, and 256 DOM patches per turn. Use ordinary report blocks or an original HTML download for work that needs features outside the preview profile.

Save this example as `.leapmux/tmp/queue.html`. The range input updates the queue target after the reader selects **Run preview**.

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
leapmux artifact publish --kind html --input .leapmux/tmp/queue.html --title 'Queue controls' --request-id queue-controls-1 --json
```

## Revise an existing artifact

Always prefer `leapmux artifact revise` over `leapmux artifact publish` when providing an updated version of an artifact you already published in this session — including updated screenshots of the same page or UI fix, iterated UI mockups and HTML previews, revised plans or design docs, regenerated reports, and refreshed CSV/TSV or binary exports. Keeping updates in one artifact family lets the user switch between versions in the same tab instead of comparing separate cards.

Call `leapmux artifact publish` only for a genuinely new artifact, or when the `--kind` changes (a revision must preserve the base kind).

Pass `artifactId`, `revisionId`, and `messageId` from the **latest** receipt in your transcript:

- Chain every subsequent update (v2 -> v3 -> v4) from the most recent receipt's `revisionId` and `messageId`. The Worker rejects a stale `--base-revision`.
- Omit `--kind` to inherit the base kind.
- Pass `--title` (and `--summary` when useful) on `revise` for images and files that do not embed their own title. `revise` does not inherit `--title` or `--summary` from the previous revision; omitting `--title` falls back to the document's heading/title or the filename.
- Keep the same `--request-id` only when retrying the exact same bytes and metadata. Use a new `--request-id` for every changed revision.

```sh
# Revised screenshot of the same UI after a fix
leapmux artifact revise "$ARTIFACT_ID" --base-revision "$REVISION_ID" \
  --source-message "$MESSAGE_ID" --input .leapmux/tmp/login-after.png \
  --title 'Login screen' --summary 'After spacing fix' --request-id login-screen-v2 --json

# Revised report
leapmux artifact revise "$ARTIFACT_ID" --base-revision "$REVISION_ID" \
  --source-message "$MESSAGE_ID" --input .leapmux/tmp/ci-report-v2.json --request-id ci-run-second --json
```

Wait for the receipt before telling the user the artifact is saved. If the CLI is unavailable, send any useful Markdown in the reply and describe the exact publication failure.
