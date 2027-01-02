# Publish an artifact

This reference holds the details of the `leapmux-artifacts` skill: each kind of source, UI mockups, the HTML that the preview supports, and its limits. `leapmux artifact <command> --help` prints every flag.

## Kinds of sources

The file extension selects the kind. `.md`, `.markdown`, `.html`, `.htm`, `.svg`, `.pdf`, `.csv`, `.tsv`, `.mmd`, `.mermaid`, `.png`, `.jpg`, `.jpeg`, `.gif`, and `.webp` have a kind of their own. For another extension, or for a pipe, pass `--kind`.

```sh
leapmux artifact publish docs/plan.md --summary 'Phases and checks' --json
leapmux artifact publish "$LEAPMUX_DIR/tmp/architecture.svg" --title 'Architecture' --json
leapmux artifact publish "$LEAPMUX_DIR/tmp/benchmark.pdf" --title 'Benchmark report' --json
leapmux artifact publish timings.csv --title 'Timings' --json
leapmux artifact publish --kind binary --input - --file-name results.zip \
  --media-type application/zip --title 'CI raw results' --json < results.zip
```

| Source | What it must hold |
|---|---|
| Every kind | At most 10 MiB (10,485,760 bytes) |
| Markdown | UTF-8 text. A `# ` heading at the start becomes the title. |
| SVG | Well-formed UTF-8 XML with one root element, `<svg xmlns="http://www.w3.org/2000/svg">` |
| PDF | A `%PDF-` header in the first 1,024 bytes |
| CSV and TSV | A header row, and the same number of fields in each row. At most 2,000 data rows, 128 columns, and 20,000 cells. |
| PNG, JPEG, GIF, and WebP | At most 8,192 pixels on each side, and 16,777,216 pixels in total |

**Retries:** the command creates a `--request-id` when you give none. Pass your own when a script can run the same publication twice. The same ID with the same content publishes nothing new.

## Captures of a browser tab

```sh
leapmux browser screenshot --publish --title 'Login screen' --json
leapmux browser screenshot --viewports 1440x900,390x844 --publish --json
leapmux browser report --publish --json
leapmux browser downloads --save <id> --publish
leapmux browser picks --publish-crop <id>
```

These publish an image, a report with the screen sizes that you give, a report with the console and the network, a file that the page downloaded, and the image of an element that the user picked.

## Artifact groups and batch publishing

An artifact group is a folder of artifacts. Each artifact in it keeps its own versions. One command publishes the whole group, and the chat shows one card for it:

```sh
leapmux artifact group publish ./results --title 'Checkout verification' --json
leapmux artifact group publish notes.md screenshots --title 'Release notes' --exclude '*.tmp' --json
```

- **One directory:** its content goes directly into the group, and each directory inside it becomes a subgroup.
- **Several paths:** each file goes into the group under its own name, and each directory becomes a subgroup.
- **Skipped entries:** `.git`, and every entry that `--exclude` matches.
- **Refused entries:** an empty file, a symbolic link that leaves the directory, and a symbolic link to a directory.

`--artifact <id>` moves an artifact that exists into the group, with all its versions. It takes the path after `=`. Without a path, it keeps its file name, or uses its title when it has no file name. When the group already has that name, the artifact gets a number, such as `screenshot-2.png`. Use `--artifact` with or without paths, and also with `group revise`:

```sh
leapmux artifact group publish --title 'Login redesign' --artifact "$PLAN_ID" --artifact "$MOCKUP_ID=mockups/login-after.html" --json
```

Use a manifest to give each file its own title, or to describe a whole tree:

```sh
leapmux artifact group publish --manifest group.json --json
```

```json
{
  "title": "Checkout verification",
  "items": [
    { "file": "summary.md", "title": "Summary" },
    { "existingArtifactId": "<artifact>", "path": "timings.csv" }
  ],
  "subgroups": [
    { "path": "desktop", "title": "Desktop", "items": [{ "file": "shots/cart.png" }] }
  ]
}
```

A `file` is relative to the directory of the manifest. The optional fields of an item are `path`, `kind`, `title`, `summary`, `mediaType`, and `fileName`.

To add one artifact to a group or subgroup that exists, give the ID of that group. `--group-path` sets its filename directly inside that group (no `/`):

```sh
leapmux artifact publish "$LEAPMUX_DIR/tmp/cart.png" --group "$GROUP_ID" --group-path cart.png --json
```

`--no-card` publishes without a card in the chat. Use it when you publish several files one by one and one card is enough. `leapmux artifact group create --title 'Nightly results'` creates an empty group for that.

`leapmux artifact group revise "$GROUP_ID" ./results --json` publishes what changed:

- A file with new content becomes the next version of the artifact at the same path.
- A file at a new path becomes a new artifact.
- An unchanged file publishes nothing.
- An artifact without a file stays, unless you pass `--prune`.

`leapmux artifact group get "$GROUP_ID" --output results.zip` downloads the newest version of each artifact as a ZIP file.

| What | Limit |
|---|---|
| Artifacts in one group, with its subgroups | 200 |
| Subgroups in one group | 64, at most 8 levels deep |
| Content of one group | 100 MiB |
| Content of one `publish` or `revise` command | 50 MiB. Publish a part first, and add the rest with `group revise`. |

## Links and images inside a document

A Markdown artifact, and an `<a href="...">` of an HTML artifact, take the links of a reply: `[src/auth.ts:42](src/auth.ts#L42)` opens the file at that line in the file viewer of LeapMux. Two rules differ:

- A relative path starts at the working directory of the tab that published the version, so two versions of one artifact can start at two checkouts. For a version without a known directory in an archived workspace, it starts at the home directory of the Worker's user. Write absolute paths in a document that must keep its links.
- `![Login screen](out/login.png)` shows an image only while the file exists on the Worker. Publish an image that must stay as an artifact of its own.

## UI mockups

A mockup has two files: the HTML, and a screenshot of it. The user sees the screenshot in the reply or the plan without opening anything, and opens the HTML to try it.

### Write the HTML

Put the mockup into one container with a label and padding. The label gives the container a ref, which the crop needs, and the padding becomes the margin of the image:

```html
<style>
  .mockup { width: fit-content; max-width: 100%; box-sizing: border-box; padding: 24px; }
</style>
<section class="mockup" aria-label="Mockup of the login form">
  ...
</section>
```

- Copy the token values of the project, such as its colors, its spacing, and its fonts, into the file. The preview loads no external style sheet.
- Use a neighboring element, such as the toolbar above a new button, to show the place of the change.
- Give a dialog `role="group"`, because `role="dialog"` stops every script of the page in the preview.
- Use realistic text. A long name or a long message shows a layout problem that a short one hides.

### Take the screenshot

[Browser commands](../../leapmux/references/browser.md#take-a-screenshot-or-publish-a-report) (`leapmux guide browser`) shows how to open a local HTML file, set the size, and crop the image to the container. Two choices matter for a mockup:

- **Sharp text:** Set the viewport with `--scale 2`. The image then has twice as many pixels as the mockup, so show it with the width of the mockup in CSS pixels.
- **A new file for each version:** Give a name with `--out`, such as `login-v2.png`. LeapMux can show the old picture of an overwritten file until the user reloads the app. After that, the earlier replies show the new picture.

### Show it

Publish the HTML of one mockup with a `--title`. Publish several mockups, such as a before-and-after pair, and a plan with its mockups, as one [artifact group](#artifact-groups-and-batch-publishing). Put each screenshot into the reply. In a plan, link the HTML file next to the screenshot. Write absolute paths, because the text of a plan can appear in the chat, in a file, and in an artifact.

Put a before-and-after pair, or several options, in a carousel, with the same width for each image:

````markdown
```carousel
### Before

<img src="/home/ada/app/.leapmux/tmp/mockup/login-before.png" alt="Login form without a hint" width="408">

<!-- slide -->

### After

<img src="/home/ada/app/.leapmux/tmp/mockup/login-after.png" alt="Login form with a hint below the password" width="408">
```
````

When the design changes, publish the new version with `leapmux artifact revise`, or with `leapmux artifact group revise` for a group. Take a new screenshot, and show the new image. In a plan, replace the image and the link also.

## HTML previews

Write one self-contained UTF-8 file for UI mockups, wireframes, animations, reports with their own layout, and interactive visuals. Embed screenshots and other images as data.

```sh
leapmux artifact publish "$LEAPMUX_DIR/tmp/ci-report.html" --title 'CI run report' --json
```

The user sees the page at once, with its CSS and its animations. Scripts start only after the user selects **Run Preview**, and they run in an isolated worker, not in the page. An animation pauses when the user prefers reduced motion.

When the page needs `<canvas>`, WebGL, or another browser function that the list below does not hold, the user can select **Open in Offline Browser Tab**. It opens the file in a Chromium that has no network.

### The main rules

1. Write every element into the HTML. A script can change an element, but it cannot create one.
2. To change how something looks, let the script change a class, an attribute, or `hidden`. It cannot write `element.style`.
3. Put all CSS and all scripts into the file. The preview loads nothing from outside.

### Elements

- **Structure:** `article`, `section`, `header`, `footer`, `main`, `nav`, `aside`, `div`, `span`, `figure`, `figcaption`, headings, paragraphs, lists, tables, `blockquote`, `pre`, `code`, `kbd`, `time`, `output`, `progress`, `meter`, `details`, and `summary`.
- **Text:** `strong`, `b`, `em`, `i`, `u`, `s`, `small`, `mark`, `sub`, `sup`, `abbr`, `cite`, `q`, `samp`, `var`, `br`, and `hr`.
- **Controls:** `<label>`, `<button>`, `<input>` of the type `button`, `range`, `number`, `text`, `checkbox`, or `radio`, `<textarea>`, `<select>` with `<option>` and `<optgroup>`, `fieldset`, and `legend`.
- **Links:** `<a href="...">` to an `http://` or `https://` URL, to a local file, or to an `#id` in the document.
- **Images:** `<img>` with a `data:image/png;base64,...` source, or `jpeg`, `gif`, or `webp`. An animated image works.
- **Inline SVG:** Omit `xmlns` or use `xmlns="http://www.w3.org/2000/svg"`. The preview accepts `svg`, `g`, `path`, `circle`, `ellipse`, `line`, `polyline`, `polygon`, `rect`, `text`, `tspan`, `title`, and `desc`.

#### SVG gradients

Put `<defs>` directly inside `<svg>`. Give each `<linearGradient>` or `<radialGradient>` in it an ID unique to the document. Use `fill="url(#ink)"` or `stroke="url(#ink)"` on a shape in that same SVG for a gradient with `id="ink"`. The shape can come before the definition.

- Use `gradientUnits="objectBoundingBox"` or `gradientUnits="userSpaceOnUse"`. A linear gradient accepts `x1`, `y1`, `x2` and `y2`. A radial gradient accepts `cx`, `cy`, `r`, `fx`, `fy` and `fr`.
- Add up to 32 `<stop>` elements per gradient. Use a literal `stop-color`, a `stop-opacity` from 0 to 1 and an `offset` from 0 to 1 or 0% to 100%.
- Use SVG attributes for the gradient and its stops. A script cannot edit the definitions or set a gradient reference.

### Attributes

For `<defs>`, gradients, and stops, use only the attributes listed under [SVG gradients](#svg-gradients). For other elements, use the attributes below. Almost every other attribute, such as `required`, `autocomplete`, or `onclick`, stops every script of the page.

| Element | Attributes |
|---|---|
| Every element except `<html>`, `<body>`, and SVG gradient definitions | `class`, `id`, `data-*`, `title`, `style`, `tabindex` (`0` or `-1`), and, outside SVG, `hidden` |
| `<html>` | `lang` and `dir` |
| `<body>` | `lang`, `dir`, `style`, `class`, and `data-*`, so `body.dark` and `body[data-theme="dark"]` select a theme |
| Controls | `type`, `name`, `for`, `value`, `placeholder`, `min`, `max`, `step`, `maxlength`, `rows`, `cols`, `size`, `label`, `checked`, `selected`, `disabled`, and `readonly` |
| `<progress>` and `<meter>` | `value`, `min`, `max`, `low`, `high`, and `optimum` |
| `<details>` | `open` |
| `<time>` | `datetime` |
| `<td>` and `<th>` | `colspan`, `rowspan`, and `scope` |
| `<a>` | `href`, `target="_blank"`, and `rel` with `noopener`, `noreferrer`, `nofollow`, or `external` |
| `<img>` | `src`, `alt`, `width`, and `height` |
| Inline SVG, position and shape | `viewBox`, `preserveAspectRatio`, `transform`, `d`, `points`, `x`, `y`, `x1`, `y1`, `x2`, `y2`, `cx`, `cy`, `r`, `rx`, `ry`, `width`, and `height` |
| Inline SVG, paint | `fill`, `fill-opacity`, `fill-rule`, `clip-rule`, `opacity`, `stroke`, `stroke-width`, `stroke-opacity`, `stroke-linecap`, `stroke-linejoin`, `stroke-dasharray`, `stroke-dashoffset`, `vector-effect`, and `shape-rendering` |
| Inline SVG, text | `text-anchor`, `dominant-baseline`, `text-rendering`, `font-family`, `font-size`, `font-style`, `font-weight`, and `letter-spacing` |

The same elements that accept `class` and `id` also accept ARIA attributes and roles.

- **ARIA:** `aria-label`, `aria-labelledby`, `aria-describedby`, `aria-controls`, `aria-live`, `aria-hidden`, `aria-disabled`, `aria-haspopup`, `aria-checked`, `aria-pressed`, `aria-expanded`, `aria-selected`, `aria-current`, `aria-valuenow`, `aria-valuemin`, and `aria-valuemax`.
- **`role`:** only `img`, `group`, `status`, `presentation`, `note`, `tablist`, `tab`, `tabpanel`, `region`, `list`, `listitem`, `menu`, `menuitem`, `menuitemradio`, `menuitemcheckbox`, `button`, `tooltip`, `alert`, `progressbar`, `toolbar`, `radiogroup`, and `radio`.

### CSS

Use inline styles or a `<style>` element.

- **Selectors:** `*`, tags, classes, and IDs, at most eight parts, with the combinators ` `, `>`, `+`, and `~`.
- **State:** `:hover`, `:focus-visible`, `:active`, `:disabled`, `:checked`, `:placeholder-shown`, `:read-only`, `:indeterminate`, `:first-child`, `:last-child`, `:nth-child(...)`, `:nth-last-child(...)`, and one level of `:not(...)`, `:is(...)`, and `:where(...)`. Also `[data-*="..."]`, `[role="..."]`, `[hidden]`, `[open]`, `[disabled]`, `[readonly]`, and `[selected]`. Of the ARIA attributes, a selector takes only `aria-hidden`, `aria-disabled`, `aria-haspopup`, `aria-checked`, `aria-pressed`, `aria-expanded`, `aria-selected`, and `aria-current`.
- **Decorations:** End a selector with `::before` or `::after`. Use `content: ""` to draw a shape. Put text in the HTML.
- **Variables:** define `--token` on `:root` or `:host`, and use `var(--token)`, with a fixed fallback if you want one. A variable can use another variable declared in the document. For example, define `--foreground: #272523`, then `--ink: var(--foreground)` and `--edge: rgb(from var(--ink) r g b / 0.12)`. You can use variables in colors, shadows, font weights and percentages in `color-mix(...)`.
- **Media queries:** `min-width`, `max-width`, ranges of `width` and `height`, `orientation`, `prefers-color-scheme`, `prefers-reduced-motion`, `prefers-contrast`, `hover`, and `pointer`.
- **Container queries:** Give the parent `container-type: inline-size`. Use one width condition per rule, such as `@container (min-width: 320px) { .label { display: inline } }`. Omit the container name.
- **Line clamping:** Use `display: -webkit-box`, `-webkit-box-orient: vertical`, `overflow: hidden`, and `-webkit-line-clamp` with a number from 1 to 99.
- **Layout:** `box-sizing`, `margin`, `padding`, `inset`, `flex`, and `grid`, with `repeat(auto-fit, minmax(...))`. Use tracks such as `minmax(0, 1fr) 12rem`, or a basis such as `flex: 1 1 min-content`. `z-index` works from -10 to 100.
- **Lengths:** one level of `calc(...)`, `min(...)`, `max(...)`, and `clamp(...)`.
- **Colors and backgrounds:** `color-mix(...)`, `oklab(...)`, and linear, radial, and conic gradients, with a position, a size, and a repeat mode. Omit `fixed`.
- **Decoration:** `vertical-align` with a keyword or an offset, `border`, logical border colors such as `border-inline-start-color`, `outline`, `box-shadow`, `text-shadow`, `appearance`, `resize`, `cursor`, `scrollbar-width`, and `scrollbar-gutter`.
- **Text:** the `font` shorthand, as in `font: italic 600 14px/1.5 system-ui, sans-serif`, weights from 1 to 1000, `small-caps`, `text-wrap`, `-webkit-font-smoothing`, and `-moz-osx-font-smoothing`. Quote a font family with several words in a variable. `font: inherit` gives a button the font of its surroundings.
- **SVG:** `shape-rendering="crispEdges"` keeps a QR code sharp.
- **Motion:** `transition`, `animation`, and `@keyframes`.
- **`!important`:** for every property except the ones of `transition` and `animation`, and not inside `@keyframes`.

### Scripts

Write classic `<script>` elements without a `src`.

- **Find an element:** `document.getElementById`, and `querySelector` or `querySelectorAll` (at most 256 matches) on `document`, on `document.body`, or on an element. An element also has `closest` and `matches`.
- **Change it:** `textContent` of an element that holds only text, `value`, `checked`, `selected`, `hidden`, `disabled`, `open`, and `classList`. `setAttribute` and `removeAttribute` accept `class`, `data-*`, ARIA states, `title`, and the shape attributes of SVG, such as `d`, `points`, `fill`, `stroke`, and `transform`.
- **Listen:** `addEventListener` for `click`, `input`, and `change`, on an element, on `document.body`, or on `document`, and `event.stopPropagation()`.
- **Wait and log:** `setTimeout`, `requestAnimationFrame`, and `console.log`, with `clearTimeout` and `cancelAnimationFrame`.

### Not supported

- `innerHTML`, `createElement`, `appendChild`, writes to `element.style`, and writes to the attributes `id`, `src`, `href`, `style`, and `on*`
- `url(...)` in CSS, `@import`, `@font-face`, remote URLs, and external style sheets or scripts
- `position: fixed`, nested selectors, named containers, and generated text or images
- `<form>`, `<canvas>`, SVG `<marker>` and `<animate>`, and links between gradients
- `javascript:`, `data:`, and `mailto:` links
- Listeners on `window`, ES modules (`type="module"`), `fetch`, `localStorage`, and navigation

### Limits

| What | Limit |
|---|---|
| Nodes | 4,000 without a script or 2,000 with a script, at most 48 levels deep |
| CSS rules, keyframes included | 500 |
| CSS declarations | 128 per root rule, such as `:root` or `:host`. Other rules, inline styles and keyframe steps each accept 32. |
| Declarations in style rules | 16,000 across the document. A rule with several selectors counts once per selector. |
| Variable dependencies | 8 levels. The preview checks all definitions together, including those in different themes. It rejects cycles. |
| Variable expansion | 2,048 characters per definition, counting its text and the full cost of each variable it uses. A repeated variable counts each time. |
| Active timers | 32 |
| Changes of elements in one turn of the script | 256 |
| `src` of one `<img>` | 2,097,152 characters, which is about 1.5 MiB of image data |
| One `d` or `points` attribute | 65,536 characters |
| All `d` and `points` attributes together | 524,288 characters, and the same for all that one script operation writes |

### Messages of the preview

- **Preview may look different:** the preview left out a style that it knows but does not support, such as `backdrop-filter: blur(4px)`, `all: unset`, or print page sizes and margins. Scripts still run.
- **Another message:** the preview found an unsupported element, attribute, or selector, an unknown property, an external resource, or a value above a limit. One of them, such as `role="dialog"`, stops every script of the page. Correct the file, and publish a revision.

### Example

Save this as `$LEAPMUX_DIR/tmp/queue.html`. After **Run Preview**, the slider changes the text.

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

## Revise with an exact base

`leapmux artifact revise "$ARTIFACT_ID" <file> --json` appends to the newest version of the artifact, also when another agent or terminal on this Worker published it. `--fork` creates a new artifact at version 1 instead, and leaves the original as it is.

When two writers work on one artifact, give the version that you started from. The command then fails when somebody published a newer one:

```sh
leapmux artifact revise "$ARTIFACT_ID" "$LEAPMUX_DIR/tmp/ci-report-v2.html" \
  --base-revision "$REVISION_ID" --request-id ci-run-second --json
```

`REVISION_ID` is the `revisionId` of the last receipt, or of `leapmux artifact list --json`.
