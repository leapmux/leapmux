# LeapMux documentation site

The source for <https://leapmux.dev>, a static site built with
[Hugo](https://gohugo.io/) and the [Hextra](https://imfing.github.io/hextra/)
theme. The LeapMux user manual is served from `/docs/`.

This page explains how the site builds. [WRITING.md](WRITING.md) holds the rules
for its text: the readers of each section, the page that owns each fact, the
words to use, and the UI labels. Read it before you add or change a page.

## How it works

- **Hugo is not installed system-wide.** It is declared as a Go tool dependency
  in [`go.mod`](go.mod) (`tool github.com/gohugoio/hugo`) and invoked with
  `go tool hugo`, exactly like `sqlc` and `golangci-lint` elsewhere in this
  repository.
- **Hextra is a Hugo module.** It is imported in [`hugo.yaml`](hugo.yaml) and
  pinned in `go.mod` (`github.com/imfing/hextra`). Hugo resolves it from the Go
  module cache at build time.
- This module is intentionally **kept out of the root `go.work`** so its large
  dependency graph does not leak into the backend/desktop workspace. All
  commands run with `GOWORK=off`.
- The coding-agent matrix reads `frontend/tests/e2e/feature-matrix/features.json`
  and `checklist.json` through a Hugo data mount. The features file holds the
  feature groups and the definitions. The checklist holds the support state and
  the two notes of each cell, and it records each provider-feature browser spec.
  The site shows the user note of a cell and never its detail note.
  `task validate-json` checks both files before the site builds.

## Building

From the repository root:

```bash
task site                                         # builds and verifies the site into site/public/
task generate-site-media                          # regenerates all light/dark docs PNGs and MP4 clips
task generate-site-media -- transcript-navigation # regenerates specific clip(s) or screenshot(s)
task generate-site-media -- --list                # lists all selectable screenshot and clip targets
task generate-site-cli-cast                       # regenerates the live CLI asciicast v2 replay
```

`task site` installs the locked site tools (`pagefind`, `wrangler`,
`asciinema-player`), prepares the self-hosted Mermaid diagram assets via
`task prepare-site-diagrams` (`scripts/prepare-site-diagrams.mjs`), validates
the matrix JSON files, runs
`cd site && GOWORK=off go tool hugo --gc --minify --cleanDestinationDir`,
generates `site/public/config-reference.json`, builds and prunes the Pagefind
search index, copies the locked `asciinema-player` bundle into
`site/public/vendor/asciinema-player/`, and runs
`scripts/verify-site.mjs`. The first run compiles Hugo from source
(cached afterward) and downloads the Hextra module, so it needs network access.

`task generate-site-media` builds the embedded frontend binary, boots an
isolated LeapMux Hub and Worker with deterministic Git worktrees and the local
mock model server via `frontend/scripts/generate-site-media.ts`, and
writes updated light and dark Retina PNGs under `site/static/images/docs/` and
MP4 clips under `site/static/videos/docs/`. The pictures of a Computer tab show an
invented desktop, which `leapmux-computer-use --fake-scene` plays, and never the
desktop of your machine. `task generate-site-cli-cast` runs
real `leapmux` CLI commands against the isolated stack and writes
`site/static/casts/cli-fleet-demo.cast`. Run either task explicitly whenever
the UI, CLI output, or fixtures change.

## Local preview

From the repository root:

```bash
task dev-site        # live-reloading dev server
```

That runs `task site` and then `bun scripts/dev-site.mjs`, which starts
`cd site && GOWORK=off go tool hugo server --buildDrafts --disableFastRender`
and watches diagram sources from `Taskfile.yaml` to rebuild Mermaid assets live.
Then open <http://localhost:1313>. Edits to `content/`, `hugo.yaml`, `static/`,
or shared diagram sources reload automatically.

## Structure

```
site/
├── go.mod              # Hugo (as a go tool) + Hextra (as a Hugo module)
├── hugo.yaml           # Site configuration (baseURL, menu, output formats, theme params)
├── content/
│   ├── _index.md       # Home page: front matter only (see "The home page")
│   ├── docs/           # User manual (https://leapmux.dev/docs/)
│   │   ├── _index.md   # Manual landing page
│   │   └── <section>/  # one directory for each kind of reader (see WRITING.md)
│   │       ├── _index.md   # section index (cards)
│   │       └── *.md        # chapters, ordered by `weight`
│   ├── agents/         # /agents/: one generated page for each coding agent
│   ├── compare/        # /compare/: LeapMux and six other tools
│   ├── download/       # /download/: text below the generated download cards
│   ├── changelog/      # /changelog/
│   └── privacy.md      # /privacy/
├── translations/       # The translated pages, the glossary, and english-only.yaml
├── i18n/               # <language>.yaml: the translations of every other text. <language>.yml: the texts of the theme
├── data/               # The text and the facts that the layouts render
├── layouts/            # The home, download, and agent layouts, partials, shortcodes
├── assets/             # Stylesheets and scripts, one file for each concern
├── static/             # Logo, fonts, install.sh, agent-guide.md, screenshots, clips
└── WRITING.md          # The rules for the text
```

To add or edit a chapter, drop a Markdown file in the right `content/docs/<section>/`
directory with front matter that sets `title`, `type: docs`, and a `weight`
(controls sidebar order), then add a card for it in the section's `_index.md`.
Internal links use absolute paths, e.g. `[Configuration](/docs/self-hosting/configuration/)`.
If you move or rename a page, update every inbound link (the project is
pre-release: old URLs are not kept working).

## Translations

English is the source. The other languages are under `languages` in
`hugo.yaml`, and one with `disabled: true` does not build.

- **Pages.** The translation of `content/<page>` is
  `translations/<language>/<page>`. Its field `source_blob` is the Git blob ID
  of the English page that it translates, so a later change is visible with
  `git diff`. Translations are outside `content/`, because the app takes its
  tips from every page there.
- **Every other text.** A layout passes each English text to the partial
  `t.html`, and `site-data.html` returns a file of `data/` in the language of
  the page. Both look the English text up in `i18n/<language>.yaml`. A script
  shows a text through `text('…')` or `siteText('…')`, and
  `data/script_text.yaml` lists these texts. Never write a visible text into a
  layout or a script without one of these.
- **The texts of the theme.** Hextra translates its own texts, such as the search
  box. `i18n/<language>.yml` replaces one that reads badly, and it holds all of
  them for a language that Hextra does not have, such as Brazilian Portuguese.
- **English only.** `translations/english-only.yaml` lists the pages that no
  language translates. Each language shows them in its sidebar, with a link to
  the English page. `llms.txt`, the release indexes, and `security.txt` exist in
  English only.
- **Links.** A Markdown link and the partial `page-url.html` lead to the page in
  the language of the reader, and to the English page when no translation exists.
- **Line breaks in Japanese and Chinese.** These languages have no spaces between
  words. `custom.css` asks the browser to break a short Japanese text between
  phrases (`word-break: auto-phrase`). Safari and Firefox do not support this,
  so `assets/js/japanese-phrases.js` puts a `<wbr>` between the phrases there.
- **Social cards.** Each page has a card in its own language. Hugo draws the
  title with one font and never uses a font of the computer, so `card_font`
  gives a font under `assets/fonts/` that holds the script. The Noto fonts there
  are subsets with the common characters of each language.

`task test-site` compares every translation with English in about a second. The
CI job `site-translations` runs it, and no other job waits for it: the skill
`translate-site` (`.agents/skills/translate-site/SKILL.md`) updates the
translations after a change.

## The home page

`content/_index.md` holds only the title. In `hugo.yaml`, `params.description`
holds the description, and `params.tagline` holds the plain sentence that the
`<title>` of the page and the footer of every page show. Every other word of the
page is in [`data/home.yaml`](data/home.yaml), `layouts/home.html` sets the
order of the sections, and one partial under `layouts/_partials/home/` renders
each section. The FAQ of the page and its `FAQPage` structured data come from
the same list of that file.

The landing page comes before the page [How LeapMux Works](content/docs/getting-started/how-it-works.md)
of the manual, so its text never says Hub, Worker, or Frontend. `data/home.yaml` states the rule and the
plain words to use. The section "Latest updates" shows the title and the summary
of the three newest entries of `data/changelog.yaml`, and
`_partials/home/changelog.html` fails the build when one of them uses these
words.

## Generated pages

- **Agent pages.** `content/agents/_content.gotmpl` adds one page for each
  provider of the feature matrix, and `layouts/_partials/agent-page-body.html`
  writes its Markdown body. To change a page, change the matrix
  (`frontend/tests/e2e/feature-matrix/checklist.json`) or the partial.
  `data/agent_notes.yaml` holds the facts about one agent that belong to no
  feature of the matrix. Its entry `permissions` gives the mode of a new agent.
  The page of the agent shows this entry and the notes under "Good to know". The
  shortcode `agent-start-modes` also renders the entry in the table of
  `/docs/agents/permissions/`. The build fails when an agent of the matrix has
  no such entry, when a key belongs to no agent, or when a note has no title or
  no text.
  The commands that a Worker looks for are `executables` in
  `contracts/providers.json`, the list that the locator of each provider
  probes. `data/agent_command_notes.yaml` adds a few words after the commands
  of some agents. The build fails when an agent of the matrix has no entry in
  the contract.
- **Comparison tables.** `data/compare.yaml` holds one summary line for each
  tool and the mapping of its concepts. The `compare-table` shortcode renders
  the summary on the index of `/compare/`, and the mapping of one tool on its
  page. A statement about another product repeats
  what its own site, documentation, and repository said on the date that the
  file gives.
- **Container images.** The `container-image` shortcode renders an image with a
  tag that the registry holds: `dev` until the first stable release, and then
  `latest`. It works inside a code block. Never write a tag by hand.
- **Install commands.** `layouts/_partials/install-command.html` states each
  command once. Use the `install-command` shortcode in a page, and never write
  a Homebrew package name: it differs between a pre-release and a release.
  Take the address of the site from `params.publicURL` in a command that the
  reader copies. `absURL` gives the address of the local server in a preview.

## Release data

The download buttons, the download page, the `brew` commands, and the indexes
that `static/install.sh` reads come from `data/release.json`. An index is
`/releases/<channel>.txt` for the newest release of a channel, and
`/releases/<tag>.txt` for each release that is still on GitHub. `scripts/site-release-manifest.mjs` writes that file from
the newest GitHub releases before each build: `task site` runs it, and the
workflow that publishes the site runs it with `--require`. Git ignores the file.

A build without a network connection still succeeds. The script then writes a
manifest without release data, and every download link leads to the download
page or to the release list on GitHub.

The site links the files of a pre-release directly, and CI deletes a
pre-release after three newer ones. The CI workflow and the release workflow
therefore publish the site again after each pre-release and each release.

## Images and clips

A screenshot is one PNG master for each theme under `static/images/docs/`.
`layouts/_partials/doc-image.html` derives the published WebP files from it at
two widths, and no master reaches the published site. Use the `screenshot`
shortcode, or the `theme-screenshot.html` partial in a layout.

Every master is a 2x capture, so a screenshot or a clip shows at half the size
of its master or its poster. No page states that size: the `screenshot` and
`video-clip` shortcodes refuse a `width` or a `height`, because a stated size
goes stale when the generator captures the image again.

A clip is two MP4 files for each theme under `static/videos/docs/`:
`<clip>-<theme>.mp4` at 1280x800 and `<clip>-<theme>-2x.mp4` at 2560x1600. Its
poster image pair `<clip>-poster` is under `static/images/docs/`.
`assets/js/lib/clip-source.mjs` gives an element the small file when the
element shows at most as many device pixels as that file holds, and the large
file otherwise, so the browser never enlarges a clip. No clip has the
`autoplay` attribute: `assets/js/site-media.js` starts a clip when it scrolls
into view. When the visitor prefers reduced motion, or the browser refuses to
start a clip by itself, it starts nothing and shows the clip with its playback
controls over the poster.

Capture System Settings in a clean macOS guest at 2× in both appearances.
The browser cannot reproduce these dialogs. Keep only the relevant window
or sheet and exclude unrelated apps. The list `MAC_SETTINGS` in
`scripts/site-media-files.test.mjs` identifies these pairs.

`task generate-site-media` writes every other screenshot, clip, and poster, and
`scripts/site-media-files.test.mjs` fails for an unexpected media file. Never add or edit one of these files by hand.

Two runs give the same layout, and not the same pixels: the app shows values
that differ in each run, such as times. A full run therefore changes many files;
commit the whole set of that run. Pass `-- <targets>` (or `-- --list` to see
all target names) when iterating on specific screenshots or clips so only the
requested targets regenerate.

## Styles and scripts

`assets/css/custom.css` holds the theme and the components that every page can
use. The styles of one page or of one widget live in their own file beside it
(including `assets/css/mermaid-card.css`, `assets/css/panzoom-dialog.css`, and
the generated `assets/css/generated/diagram-palette.css`).
`layouts/_partials/custom/head-end.html` bundles the files that a page needs,
and it loads each widget script (including `assets/js/generated/mermaid-card.js`)
only where the page shows the widget.

## Verification

`task site` ends with `scripts/verify-site.mjs`. The script reads the built
pages and compares them with their sources: each matrix cell, each agent page,
each count on the landing page, each download link against
`data/release.json`, the Markdown export of each page, and the internal
anchors. Each concern has its own module beside it, with its own test:

- `verify-site-matrix.mjs`: the feature matrix, the home page, and the agent
  pages
- `verify-site-pages.mjs`: every built page and Markdown companion
- `verify-site-diagrams.mjs`: Mermaid diagrams, dimension hints, page asset
  isolation, and diagram links
- `verify-site-releases.mjs`: the download links and the release indexes
- `verify-site-theme.mjs`: the colors against the theme contract, and the tabs,
  whose active one has a fill and no bar
- `verify-site-favicons.mjs`: the favicon set against the official LeapMux
  icon, and the sizes that the icon link of favicon.ico declares
- `verify-site-security.mjs`: security.txt, the CDN integrity, and the
  immutable assets
- `built-site.mjs`: the helpers that every module reads

`task test-site` compares the translations with English. It reads only sources
and is no part of `task site`, so a stale translation never stops a deployment.

`bun test scripts/site-prose.test.mjs` checks the text itself: it rejects the
words that [WRITING.md](WRITING.md) lists, and it compares each bold UI label
with the strings of `frontend/src`. `task test-scripts` runs it with the other
script tests.
