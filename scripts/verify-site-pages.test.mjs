import { mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { describe, expect, it } from 'bun:test'
import { createSiteRouteIndex } from './built-site.mjs'
import { checklist } from './test-support/site-fixtures.mjs'
import { copyButtonNameErrors, docImageSizeErrors, englishThemeTextErrors, findDuplicateTopH1, findOrphanH2Headings, listBreakingFenceErrors, posterPreloadErrors, unrenderedBoldErrors, verifyBuiltSiteArtifacts, verifyChangelogCommitRanges, verifyInternalAnchors, verifyReverseProxySamples, widgetScriptErrors } from './verify-site-pages.mjs'

const require = createRequire(new URL('../frontend/package.json', import.meta.url))

const { JSDOM } = require('jsdom')

describe('the 404 page', () => {
  // Cloudflare answers a missing address with an empty body unless this option selects the page, and `task site` cannot
  // see that: the built 404.html is correct in both cases.
  it('is the page that the deploy configuration serves for a missing address', () => {
    const config = Bun.JSONC.parse(readFileSync(resolve(import.meta.dirname, '../site/wrangler.jsonc'), 'utf8'))
    expect(config.assets.not_found_handling).toBe('404-page')
  })
})

describe('englishThemeTextErrors', () => {
  it('finds an English text of the theme only on a page in another language', () => {
    const page = (language, text) => `<html lang=${language} dir=ltr><input type=search placeholder=${text} aria-label=x><p>x</p>`
    expect(englishThemeTextErrors(page('pt-br', 'Search...'), 'pt-br/a.html')).toEqual([
      'pt-br/a.html: the theme shows the English text "Search...". Add it to site/i18n/pt-br.yml',
    ])
    expect(englishThemeTextErrors(page('pt-br', 'Pesquisar…'), 'pt-br/a.html')).toEqual([])
    expect(englishThemeTextErrors(page('en-US', 'Search...'), 'a.html')).toEqual([])
    expect(englishThemeTextErrors('<html lang="fr"><p class="t">On this page</p>', 'fr/a.html')).toHaveLength(1)
  })
})

describe('unrenderedBoldErrors', () => {
  it('reports bold text that Markdown did not close, and no asterisks in code', () => {
    expect(unrenderedBoldErrors('<p>**New Agent…**를 클릭합니다.</p>', 'ko/a.html')).toEqual([
      'ko/a.html: the text "**New Agent…**" shows the asterisks of bold text',
    ])
    expect(unrenderedBoldErrors('<p><strong>New Agent…</strong>를</p><p>a glob (such as “**/*.go”)</p><pre><code>**a**</code></pre>', 'ko/a.html')).toEqual([])
  })
})

describe('posterPreloadErrors', () => {
  const SIZES = '(min-width: 1280px) 1216px, calc(100vw - 3rem)'
  const srcset = variant => `/images/docs/fleet-poster-${variant}-1.webp 1280w, /images/docs/fleet-poster-${variant}-2.webp 2560w`
  const preload = (variant, set = srcset(variant), sizes = SIZES) => `<link rel="preload" as="image" imagesrcset="${set}" imagesizes="${sizes}" fetchpriority="high" media="(prefers-color-scheme: ${variant}) and (min-width: 1280px)">`
  const poster = variant => `<div class="lm-clip doc-screenshot-${variant}"><img class="lm-clip-poster" src="/x.webp" srcset="${srcset(variant)}" sizes="${SIZES}" alt=""></div>`
  const page = head => `<html><head>${head}</head><body><div class="lm-scene-panel is-active">${poster('light')}${poster('dark')}</div>`
    + `<div class="lm-scene-panel">${poster('light').replace('fleet', 'other')}</div></body></html>`

  it('accepts one preload for each theme with the source set and the sizes of its poster', () => {
    expect(posterPreloadErrors(page(preload('light') + preload('dark')))).toEqual([])
  })

  // The browser fetches the poster a second time when its preload differs from it.
  it('rejects a preload whose source set or sizes differ from its poster', () => {
    expect(posterPreloadErrors(page(preload('light', srcset('dark')) + preload('dark', srcset('dark'), '100vw')))).toEqual([
      'the preload of the light poster differs from the source set or the sizes of the poster',
      'the preload of the dark poster differs from the source set or the sizes of the poster',
    ])
  })

  it('rejects a theme without a preload, or with two', () => {
    expect(posterPreloadErrors(page(preload('light') + preload('light')))).toEqual([
      'the page has 2 preloads of the light poster, expected 1',
      'the page has 0 preloads of the dark poster, expected 1',
    ])
  })
})

describe('findOrphanH2Headings', () => {
  it('flags an H2 heading followed directly by another H2 heading or EOF', () => {
    const md = [
      '# Title',
      '',
      '## Empty section',
      '',
      '## Populated section',
      '',
      'Some text.',
      '',
      '## Trailing empty',
    ].join('\n')

    expect(findOrphanH2Headings(md)).toEqual([
      { line: 3, heading: '## Empty section' },
      { line: 9, heading: '## Trailing empty' },
    ])
  })

  it('allows an H2 heading followed by an H3 subsection and ignores headings inside fenced code blocks', () => {
    const md = [
      '## Run your first parallel session',
      '',
      '### Install and open LeapMux',
      '',
      '```bash',
      '## comment line one',
      '## comment line two',
      '```',
    ].join('\n')

    expect(findOrphanH2Headings(md)).toEqual([])
  })

  it('handles empty input, CRLF, H2-to-H1 boundary, H2 followed by code fence, nested/mismatched fences, and fence indentation boundaries', () => {
    expect(findOrphanH2Headings('')).toEqual([])
    expect(findOrphanH2Headings('## Code section\n\n```sh\necho hi\n```\n')).toEqual([])
    expect(findOrphanH2Headings('## Empty before H1\r\n\r\n# Next H1\r\nBody\r\n')).toEqual([
      { line: 1, heading: '## Empty before H1' },
    ])

    // Shorter inner fence (3 inside 4), mismatched fence chars, and 1-3 space indented fences stay fenced.
    const fenced = [
      '## Populated',
      '',
      '````md',
      '```',
      '## Inside four backticks',
      '## Still inside four backticks',
      '```',
      '````',
      '',
      '```md',
      '~~~',
      '## Inside backticks after tildes',
      '## Still inside backticks',
      '```',
      '',
      '~~~md',
      '```',
      '## Inside tildes after backticks',
      '## Still inside tildes',
      '~~~',
      '',
      '   ```md',
      '## Inside 3-space fence',
      '## Still inside 3-space fence',
      '   ```',
    ].join('\n')
    expect(findOrphanH2Headings(fenced)).toEqual([])

    // 4-space leading indentation does not open a fence, so following orphan H2 headings are flagged.
    const fourSpaceIndented = [
      '    ```md',
      '## Orphan after 4-space line',
      '',
      '## Populated after',
      'Text.',
    ].join('\n')
    expect(findOrphanH2Headings(fourSpaceIndented)).toEqual([
      { line: 2, heading: '## Orphan after 4-space line' },
    ])
  })
})

describe('widgetScriptErrors', () => {
  it('reports a widget whose page does not load its script', () => {
    expect(widgetScriptErrors('<div class="copy-prompt"><button type="button" class="copy-prompt-btn">Copy</button></div>', 'download/index.html'))
      .toEqual(['download/index.html: shows a copy button, but loads no /js/copy-prompt script'])
  })

  it('accepts a widget with its script, fingerprinted or not', () => {
    const button = '<button type="button" class="copy-prompt-btn">Copy</button>'
    expect(widgetScriptErrors(`${button}<script defer src="/js/copy-prompt.min.0a1b.js"></script>`, 'index.html')).toEqual([])
    expect(widgetScriptErrors(`${button}<script defer src="/js/copy-prompt.js"></script>`, 'index.html')).toEqual([])
  })

  it('reads the minified form of a page, which writes a value with no space without quotes', () => {
    const button = '<button type=button class=copy-prompt-btn data-copied-label=Copied>Copy</button>'
    expect(widgetScriptErrors(button, 'download/index.html'))
      .toEqual(['download/index.html: shows a copy button, but loads no /js/copy-prompt script'])
    expect(widgetScriptErrors(`${button}<script defer src=/js/copy-prompt.min.0a1b.js integrity="sha256-x"></script>`, 'download/index.html')).toEqual([])
  })

  it('knows the markup of each widget', () => {
    for (const [markup, message] of [
      ['<img class="lm-clip-poster" alt="">', 'a clip, but loads no /js/site-media script'],
      ['<div class="lm-cli-cast-mount" data-cast="x"></div>', 'a CLI replay, but loads no /js/cli-cast script'],
      ['<div class="lm-table-filter not-prose" data-table-filter></div>', 'a table filter, but loads no /js/table-filter script'],
      ['<a href="x" data-lm-download-file="x.dmg">Download</a>', 'a direct download link, but loads no /js/download script'],
      ['<figure class="lm-mermaid-card" data-lm-mermaid-card></figure>', 'a Mermaid diagram card, but loads no /js/generated/mermaid-card script'],
    ])
      expect(widgetScriptErrors(markup, 'page.html'), markup).toEqual([`page.html: shows ${message}`])

    expect(widgetScriptErrors(
      '<figure class="lm-mermaid-card" data-lm-mermaid-card></figure><script defer src="/js/generated/mermaid-card.min.0a1b.js"></script>',
      'docs/arch/index.html',
    )).toEqual([])
  })

  it('ignores a page that only names a widget in a style or a text', () => {
    expect(widgetScriptErrors('<style>.lm-cli-cast-mount .ap-player{}</style><p>The copy-prompt-btn class</p>', 'page.html')).toEqual([])
  })
})

describe('copyButtonNameErrors', () => {
  /** A copy card as partials/copy-prompt.html renders it, labelled by `labelledBy` when it is given. */
  const card = (label, labelledBy) => `<div class="copy-prompt"><span class="copy-prompt-label" id="${label}-label">${label}</span>`
    + `<button type="button" class="copy-prompt-btn" id="${label}-button"${labelledBy
      ? ` aria-labelledby="${labelledBy}"`
      : ''}>Copy</button></div>`

  it('reports copy buttons that a screen reader cannot tell apart', () => {
    expect(copyButtonNameErrors(`${card('a')}${card('b')}`, 'download/index.html'))
      .toEqual(['download/index.html: 2 copy buttons have the name "Copy", so a screen reader cannot tell them apart'])
  })

  it('accepts copy buttons whose names state their cards', () => {
    expect(copyButtonNameErrors(`${card('a', 'a-button a-label')}${card('b', 'b-button b-label')}`, 'download/index.html')).toEqual([])
  })

  it('reports a name that points at an element that the page does not hold', () => {
    expect(copyButtonNameErrors(card('a', 'a-button missing'), 'index.html'))
      .toEqual(['index.html: a copy button names itself by the element "missing", which the page does not hold'])
  })
})

describe('listBreakingFenceErrors', () => {
  it('reports a code block that leaves its list item and splits a numbered list', () => {
    const markdown = [
      '1. Download the app:',
      '',
      '```bash',
      'brew install x',
      '```',
      '',
      '2. Launch it.',
    ].join('\n')
    expect(listBreakingFenceErrors(markdown, 'docs/install/index.md'))
      .toEqual(['docs/install/index.md: the code block at line 3 ends the numbered list before item 2'])
  })

  it('accepts a code block that its list item indents', () => {
    const markdown = [
      '1. Download the app:',
      '',
      '   ```bash',
      '   brew install x',
      '   ```',
      '',
      '2. Launch it.',
    ].join('\n')
    expect(listBreakingFenceErrors(markdown, 'docs/install/index.md')).toEqual([])
  })

  it('accepts a code block after a list, and a new list after a heading', () => {
    const markdown = [
      '1. One',
      '2. Two',
      '',
      '```sh',
      'run',
      '```',
      '',
      '## Next',
      '',
      '1. Again',
      '',
      '```sh',
      'x',
      '```',
      '',
      '1. Fresh',
    ].join('\n')
    expect(listBreakingFenceErrors(markdown, 'page.md')).toEqual([])
  })

  it('reads no list marker inside a code block', () => {
    const markdown = [
      '1. Run:',
      '',
      '   ```sh',
      '2. not an item',
      '   ```',
      '',
      '2. Done',
    ].join('\n')
    expect(listBreakingFenceErrors(markdown, 'page.md')).toEqual([])
  })
})

/** A screenshot figure as _partials/theme-screenshot.html renders it, with a light image only. */
function screenshotFigure({ width, frameWidth, srcsetWidths }) {
  const srcset = srcsetWidths.map(w => `/images/docs/menu-light-${w}.webp ${w}w`).join(', ')
  return `<figure class="doc-screenshot doc-screenshot--sized" style=--doc-screenshot-w:${frameWidth};--doc-screenshot-h:294>`
    + `<div class=doc-screenshot-frame><img class=doc-screenshot-light src=/images/docs/menu-light.webp srcset="${srcset}" width=${width} height=294></div></figure>`
}

/** A clip figure as _partials/theme-video.html renders it, with a light clip only. */
function clipFigure({ frameWidth = 1280, posterWidth = 1280, posterHeight = 800, videoWidth = 1280, videoHeight = 800, deferred = false, scene = false } = {}) {
  const srcset = `/images/docs/clip-poster-light-1.webp 1280w, /images/docs/clip-poster-light-2.webp 2560w`
  const sources = deferred
    ? `data-lm-poster=/images/docs/clip-poster-light-1.webp data-lm-poster-set="${srcset}"`
    : `src=/images/docs/clip-poster-light-1.webp srcset="${srcset}"`
  // A scene of the home page passes no class, so its figure has no lm-video-clip class.
  return `<figure class="doc-screenshot${scene ? '' : ' lm-video-clip'}" style=--lm-clip-w:${frameWidth};--lm-clip-h:800><div class=doc-screenshot-frame>`
    + `<div class="lm-clip doc-screenshot-light"><img class=lm-clip-poster ${sources} alt width=${posterWidth} height=${posterHeight}>`
    + `<video class=lm-managed-video width=${videoWidth} height=${videoHeight}></video></div></div></figure>`
}

describe('docImageSizeErrors', () => {
  it('accepts a screenshot and a clip whose sizes are half the size of their masters', () => {
    const html = screenshotFigure({
      width: 608,
      frameWidth: 608,
      srcsetWidths: [608, 1216],
    }) + clipFigure() + clipFigure({ deferred: true })
    expect(docImageSizeErrors(html, 'docs/page/index.html')).toEqual([])
  })

  it('checks a scene clip, which has no lm-video-clip class, and skips a CLI replay, which holds no image', () => {
    const replay = '<figure class="doc-screenshot lm-cli-cast-figure"><div class=lm-cli-cast-frame><div class=lm-cli-cast-mount></div></div></figure>'
    expect(docImageSizeErrors(clipFigure({ scene: true }) + replay, 'index.html')).toEqual([])
    expect(docImageSizeErrors(clipFigure({ scene: true, frameWidth: 1440 }), 'index.html'))
      .toEqual(['index.html: a figure has --lm-clip-w 1440, but its light image is 1280px wide'])
  })

  it('reports a screenshot whose stated width differs from half of its master', () => {
    // The generator captured the menu again, 1 CSS pixel wider, and the page kept the old size.
    expect(docImageSizeErrors(screenshotFigure({
      width: 1006,
      frameWidth: 1006,
      srcsetWidths: [1007, 2014],
    }), 'docs/page/index.html'))
      .toEqual(['docs/page/index.html: /images/docs/menu-light.webp is 1006px wide, but its master is 2014px wide'])
  })

  it('reports a frame whose width differs from its light image', () => {
    expect(docImageSizeErrors(screenshotFigure({
      width: 608,
      frameWidth: 640,
      srcsetWidths: [608, 1216],
    }), 'page.html'))
      .toEqual(['page.html: a figure has --doc-screenshot-w 640, but its light image is 608px wide'])
    expect(docImageSizeErrors(clipFigure({ frameWidth: 1440 }), 'page.html'))
      .toEqual(['page.html: a figure has --lm-clip-w 1440, but its light image is 1280px wide'])
  })

  it('reports a deferred poster whose stated width differs from half of its master', () => {
    expect(docImageSizeErrors(clipFigure({
      deferred: true,
      posterWidth: 1200,
      videoWidth: 1200,
      frameWidth: 1200,
    }), 'index.html'))
      .toEqual(['index.html: /images/docs/clip-poster-light-1.webp is 1200px wide, but its master is 2560px wide'])
  })

  it('reports a clip whose video differs in size from its poster', () => {
    expect(docImageSizeErrors(clipFigure({ videoHeight: 720 }), 'index.html'))
      .toEqual(['index.html: a clip has a <video> height of 720, but its poster has 800'])
  })

  it('reports an image whose source set states no width', () => {
    const html = '<figure class="doc-screenshot doc-screenshot--sized" style=--doc-screenshot-w:608;--doc-screenshot-h:294>'
      + '<div class=doc-screenshot-frame><img class=doc-screenshot-light src=/a.webp srcset="/a.webp 1x, /b.webp 2x" width=608 height=294></div></figure>'
    expect(docImageSizeErrors(html, 'index.html')).toEqual(['index.html: /a.webp has no width descriptor in its source set'])
  })

  it('reports a figure with no light image, and a clip with no video', () => {
    const html = '<figure class="doc-screenshot lm-video-clip" style=--lm-clip-w:1280;--lm-clip-h:800><div class=doc-screenshot-frame>'
      + '<div class="lm-clip doc-screenshot-dark"><img class=lm-clip-poster src=/p.webp srcset="/p.webp 1280w, /q.webp 2560w" width=1280 height=800></div></div></figure>'
    expect(docImageSizeErrors(html, 'index.html')).toEqual([
      'index.html: a figure has no light image',
      'index.html: a clip has no <video>',
    ])
  })

  it('reports a figure that states no frame width', () => {
    const html = screenshotFigure({
      width: 608,
      frameWidth: 608,
      srcsetWidths: [608, 1216],
    }).replace('--doc-screenshot-w:608;', '')
    expect(docImageSizeErrors(html, 'index.html')).toEqual(['index.html: a figure states no --doc-screenshot-w'])
  })
})

describe('verifyBuiltSiteArtifacts', () => {
  function createMockConfigReference() {
    const metrics = Array.from({ length: 22 }, (_, index) => ({
      name: `leapmux_metric_${index + 1}`,
      type: 'Counter',
      labels: [],
      meaning: `Metric ${index + 1}.`,
      group: 'HTTP and RPC metrics',
    }))
    return {
      schema_version: 1,
      source: '/docs/self-hosting/configuration-reference/',
      sections: [
        {
          id: 'hub-configuration',
          title: 'Hub configuration',
          groups: [
            {
              id: 'server-options',
              title: 'Server options',
              columns: ['config_key'],
              entries: [
                { config_key: 'listen' },
              ],
            },
          ],
        },
        {
          id: 'worker-configuration',
          title: 'Worker configuration',
          groups: [
            {
              id: 'worker-options',
              title: 'Worker options',
              columns: ['config_key'],
              entries: [
                { config_key: 'name' },
              ],
            },
          ],
        },
        {
          id: 'storage-backends',
          title: 'Storage backends',
          groups: [
            {
              id: 'sqlite-default',
              title: 'SQLite (default)',
              columns: ['config_key'],
              entries: [
                { config_key: 'storage.sqlite.path' },
              ],
            },
          ],
        },
        {
          id: 'prometheus-metrics',
          title: 'Prometheus metrics',
          groups: [
            {
              id: 'http-and-rpc-metrics',
              title: 'HTTP and RPC metrics',
              columns: ['metric'],
              entries: [
                { metric: 'leapmux_metric_1' },
              ],
            },
          ],
        },
      ],
      metrics,
    }
  }

  function createMockPublicDir() {
    const dir = mkdtempSync(join(tmpdir(), 'leapmux-site-artifacts-'))
    const dirs = [
      'docs/getting-started/quick-start',
      'docs/getting-started/how-it-works',
      'docs/self-hosting/configuration',
      'docs/security/encryption-and-data',
      'docs/self-hosting/recover',
      'docs/self-hosting/reverse-proxy',
      'docs/self-hosting/services',
      'docs/guides/parallel-agents',
      'docs/reference/faq',
      'docs/reference/agent-feature-matrix',
      'docs/reference/commands',
      'docs/reference/commands/artifacts',
      'docs/workspace/artifacts',
      'skills/leapmux-artifacts/references',
      'download',
      'changelog',
      'pagefind',
      'vendor/asciinema-player',
    ]
    for (const relDir of dirs)
      mkdirSync(join(dir, relDir), { recursive: true })

    writeFileSync(join(dir, 'docs/getting-started/quick-start/index.md'), [
      '# Quick Start',
      '',
      '## Run your first parallel session',
      '',
      '### Install and open LeapMux',
      '### Start the first agent',
      '### Start the second agent',
      '### Show both agents side by side',
      '### Review the change',
      '### Finish the work',
      '### Keep the agents running',
      '',
      'Done.',
    ].join('\n'))
    writeFileSync(join(dir, 'docs/security/encryption-and-data/index.md'), [
      '# Encryption & Data',
      '',
      '### Generate a new active key version',
      '### Restart the Hub',
      '### Re-encrypt existing persistent rows',
      '### Remove the retired key version (optional)',
    ].join('\n'))
    writeFileSync(join(dir, 'docs/self-hosting/reverse-proxy/index.md'), [
      '# Reverse Proxy',
      '',
      '### Bind the Hub to loopback',
      '### Configure the proxy',
      '### Set the public URL, secure cookies, and trusted proxies',
      '### Verify HTTPS, HTTP/2, and `/metrics` protection',
      '### Register and start a Worker through the proxy',
      '',
      '```nginx',
      'proxy_set_header Upgrade $http_upgrade;',
      'proxy_set_header Host $host;',
      'return 301 https://$host$request_uri;',
      'proxy_set_header X-Forwarded-Proto $scheme;',
      '```',
    ].join('\n'))
    writeFileSync(join(dir, 'docs/self-hosting/recover/index.md'), [
      '# Recovery',
      '',
      '> **Warning:** First paragraph.',
      '>',
      '> The directory above it, without `/hub`, is the wrong place.',
    ].join('\n'))
    writeFileSync(join(dir, 'download/index.md'), '# Download LeapMux\n\nClean markdown.\n')
    writeFileSync(join(dir, 'changelog/index.md'), '# Changelog\n\n## 2026-11-01 — Release\n\n- A highlight.\n')
    writeFileSync(join(dir, 'docs/reference/faq/index.md'), '# FAQ\n\nSupported: Pi\n')
    writeFileSync(join(dir, 'docs/reference/agent-feature-matrix/index.md'), '# Supported Agents\n\n### Coding agent feature matrix\n')
    writeFileSync(join(dir, 'docs/reference/commands/index.md'), '# Commands\n\nUse <workspace>.\n')
    writeFileSync(join(dir, 'docs/reference/commands/artifacts/index.md'), '# Artifacts\n\n`leapmux artifact publish`\n')
    writeFileSync(join(dir, 'docs/workspace/artifacts/index.md'), '# Artifacts\n\n`leapmux artifact publish`\n')
    writeFileSync(join(dir, 'skills/leapmux-artifacts/references/artifact-authoring.md'), '# Artifact Authoring\n\n`leapmux artifact publish`\n')
    writeFileSync(join(dir, 'llms.txt'), [
      '# LeapMux',
      '- [Command Reference](https://leapmux.dev/docs/reference/commands/index.md)',
      '- [Changelog (Overview)](https://leapmux.dev/changelog/index.md)',
      '- [Artifacts](https://leapmux.dev/docs/reference/commands/artifacts/index.md)',
      '- [Artifacts](https://leapmux.dev/docs/workspace/artifacts/index.md)',
    ].join('\n'))
    writeFileSync(join(dir, 'llms-small.txt'), [
      '# LeapMux (Core Index)',
      '- [Concepts & Topologies](https://leapmux.dev/docs/getting-started/how-it-works/index.md)',
      '- [Artifacts](https://leapmux.dev/docs/workspace/artifacts/index.md)',
    ].join('\n'))
    writeFileSync(join(dir, 'llms-full.txt'), [
      '# LeapMux — Full Documentation Guides',
      '# Quick Start',
      '# Permissions and Approvals',
      '# Artifacts',
      '# Configuration',
      '# Trust Model',
      '# Troubleshooting',
      'proxy_set_header Upgrade $http_upgrade;',
    ].join('\n\n'))
    writeFileSync(join(dir, 'config-reference.json'), JSON.stringify(createMockConfigReference()))
    writeFileSync(join(dir, 'index.html'), [
      '<meta property="og:image:alt" content="LeapMux">',
      '<meta property="og:locale" content="en_US">',
      '<link rel="stylesheet" href="/css/compiled/main.css">',
      '<style>.lm-cli-cast-mount .ap-player.asciinema-player-theme-leapmux{--term-color-foreground:rgb(34 32 30);--term-color-15:#b8bdbe;}</style>',
      '<video muted loop playsinline preload="none"></video>',
    ].join('\n'))
    writeFileSync(join(dir, 'docs/self-hosting/index.html'), '<script type="application/ld+json">{"@context":"https://schema.org","@graph":[{"@type":"CollectionPage"},{"@type":"BreadcrumbList"}]}</script>')
    writeFileSync(join(dir, 'docs/getting-started/how-it-works/index.html'), '<script src="https://cdn.jsdelivr.net/npm/mermaid@11.12.2/dist/mermaid.min.js" integrity="sha384-test" crossorigin="anonymous"></script>')
    writeFileSync(join(dir, '_headers'), '/*.txt\n  Content-Type: text/plain; charset=utf-8\n\n/*.md\n  Content-Type: text/markdown; charset=utf-8\n')
    writeFileSync(join(dir, 'docs/self-hosting/configuration/index.html'), '<meta property="article:section" content="Self-Hosting">')
    writeFileSync(join(dir, 'docs/guides/parallel-agents/index.html'), '<meta property="article:section" content="Guides">')
    writeFileSync(join(dir, 'pagefind/pagefind.js'), '// pagefind')
    writeFileSync(join(dir, 'vendor/asciinema-player/asciinema-player.min.js'), '// asciinema')
    writeFileSync(join(dir, 'vendor/asciinema-player/asciinema-player.css'), '/* asciinema */')
    return dir
  }

  it('accepts clean Markdown companions, llms.txt, llms-full.txt, config-reference.json, OG metadata, and pruned Pagefind output', () => {
    const dir = createMockPublicDir()
    try {
      expect(verifyBuiltSiteArtifacts(dir, checklist)).toEqual([])
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('reports a missing artifact entry and missing bundled authoring reference', () => {
    const dir = createMockPublicDir()
    try {
      writeFileSync(join(dir, 'llms-small.txt'), '# LeapMux Core Index\n')
      rmSync(join(dir, 'skills/leapmux-artifacts/references/artifact-authoring.md'))
      expect(verifyBuiltSiteArtifacts(dir, checklist)).toEqual([
        'llms-small.txt: missing /docs/workspace/artifacts/index.md entry',
        'skills/leapmux-artifacts/references/artifact-authoring.md: missing artifact publish command',
      ])
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('requires the compact agent index file', () => {
    const dir = createMockPublicDir()
    try {
      rmSync(join(dir, 'llms-small.txt'))
      expect(verifyBuiltSiteArtifacts(dir, checklist)).toEqual([
        'site/public/llms-small.txt: missing compact Markdown guide index',
      ])
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('rejects unexpanded shortcodes, leaked comments, escaped entities, duplicate OG alt, and FlexSearch JSON', () => {
    const dir = createMockPublicDir()
    try {
      writeFileSync(join(dir, 'docs/reference/commands/index.md'), '<!-- The command tree generates -->\n{{< card >}} &lt;id&gt;\n')
      writeFileSync(join(dir, 'index.html'), '<meta property="og:image:alt" content="LeapMux — LeapMux">')
      writeFileSync(join(dir, 'en.search-data.json'), '{}')
      const errors = verifyBuiltSiteArtifacts(dir, checklist)
      expect(errors).toContain('docs/reference/commands/index.md: contains unexpanded Hugo shortcode')
      expect(errors).toContain('docs/reference/commands/index.md: leaks internal generated-file HTML comment')
      expect(errors).toContain('docs/reference/commands/index.md: contains unescaped HTML angle-bracket entities')
      expect(errors).toContain('index.html: og:image:alt duplicates site title')
      expect(errors).toContain('site/public/en.search-data.json: monolithic FlexSearch JSON should not be emitted when Pagefind is enabled')
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('rejects erased step headings and orphan empty H2 headings', () => {
    const dir = createMockPublicDir()
    try {
      writeFileSync(join(dir, 'docs/getting-started/quick-start/index.md'), '# Quick Start\n\n## Run your first parallel session\n\n## Where to go next\n\nDone.\n')
      const errors = verifyBuiltSiteArtifacts(dir, checklist)
      expect(errors).toContain('docs/getting-started/quick-start/index.md: orphan empty heading "## Run your first parallel session" at line 3')
      expect(errors).toContain('docs/getting-started/quick-start/index.md: missing expected step heading "### Install and open LeapMux"')
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('rejects invalid llms-full.txt, malformed config-reference.json, unpruned Pagefind UI assets, and wrong article:section metadata', () => {
    const dir = createMockPublicDir()
    try {
      writeFileSync(join(dir, 'llms-full.txt'), '# Quick Start\n{{% steps %}}\n')
      writeFileSync(join(dir, 'config-reference.json'), JSON.stringify({ schema_version: 1, sections: [], metrics: [] }))
      writeFileSync(join(dir, 'pagefind/pagefind-ui.js'), '// unused stock UI')
      writeFileSync(join(dir, 'docs/self-hosting/configuration/index.html'), '<meta property="article:section" content="Documentation">')
      writeFileSync(join(dir, 'docs/guides/parallel-agents/index.html'), '<meta property="article:section" content="Documentation">')
      const errors = verifyBuiltSiteArtifacts(dir, checklist)
      expect(errors).toContain('llms-full.txt: contains unexpanded Hugo shortcode')
      expect(errors).toContain('llms-full.txt: missing core guide heading "# Troubleshooting"')
      expect(errors).toContain('config-reference.json: missing populated section "hub-configuration"')
      expect(errors).toContain('config-reference.json: found 0 unique leapmux_ metrics (0 total), expected 22')
      expect(errors).toContain('site/public/pagefind/pagefind-ui.js: unused Pagefind stock UI asset should be pruned')
      expect(errors).toContain('docs/self-hosting/configuration/index.html: article:section is "Documentation", expected "Self-Hosting"')
      expect(errors).toContain('docs/guides/parallel-agents/index.html: article:section is "Documentation", expected "Guides"')
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('rejects mangled nginx variables, broken callouts, raw HTML in Markdown, escaped entities in llms.txt, overlapping _headers, missing SRI, autoplay video, and wrong section JSON-LD', () => {
    const dir = createMockPublicDir()
    try {
      writeFileSync(join(dir, 'docs/self-hosting/reverse-proxy/index.md'), '# Reverse Proxy\n\n### Bind the Hub to loopback\n### Set the public URL, secure cookies, and trusted proxies\n### Configure the proxy\n### Verify HTTPS, HTTP/2, and `/metrics` protection\n### Register and start a Worker through the proxy\n\nproxy_set_header Upgrade ;\n')
      writeFileSync(join(dir, 'docs/self-hosting/recover/index.md'), '# Recovery\n\n> **Warning:** First paragraph.\n\nThe directory above it.\n')
      writeFileSync(join(dir, 'download/index.md'), '# Download\n<div class="hero"><script>alert(1)</script></div>\n')
      writeFileSync(join(dir, 'llms.txt'), '# LeapMux\n- [Concepts &amp; Topologies](https://leapmux.dev/docs/reference/commands/index.md)\n')
      writeFileSync(join(dir, 'llms-small.txt'), '# Core\n- [It&#39;s escaped](https://leapmux.dev/)\n')
      writeFileSync(join(dir, 'llms-full.txt'), '# Quick Start\n# Command Reference\n')
      writeFileSync(join(dir, 'index.html'), [
        '<meta property="og:image:alt" content="LeapMux">',
        '<meta property="og:locale" content="en">',
        '<link rel="stylesheet" href="https://cdn.jsdelivr.net/npm/hack-font@3.3.0/build/web/hack.css">',
        '<video autoplay muted loop playsinline></video>',
      ].join('\n'))
      writeFileSync(join(dir, 'docs/self-hosting/index.html'), '<script type="application/ld+json">{"@context":"https://schema.org","@graph":[{"@type":"TechArticle"},{"@type":"BreadcrumbList"}]}</script>')
      mkdirSync(join(dir, 'docs/self-hosting/security'), { recursive: true })
      writeFileSync(join(dir, 'docs/self-hosting/security/index.html'), '<meta http-equiv="refresh" content="0; url=https://leapmux.dev/docs/security/trust-model/">')
      writeFileSync(join(dir, 'docs/getting-started/how-it-works/index.html'), '<script src="https://cdn.jsdelivr.net/npm/mermaid@11.12.2/dist/mermaid.min.js"></script>')
      // Every page that loads from the CDN needs the integrity check, not only the pages above.
      mkdirSync(join(dir, 'docs/self-hosting/topology'), { recursive: true })
      writeFileSync(join(dir, 'docs/self-hosting/topology/index.html'), '<script src="https://cdn.jsdelivr.net/npm/mermaid@11.12.2/dist/mermaid.min.js" integrity="sha384-x"></script>')
      writeFileSync(join(dir, '_headers'), '/*.md\n  Content-Type: text/markdown\n  Vary: Accept\n\n/skills/*\n  Content-Type: text/markdown\n')
      const errors = verifyBuiltSiteArtifacts(dir, checklist)
      expect(errors).toContain('docs/self-hosting/reverse-proxy/index.md: missing nginx variable $http_upgrade')
      expect(errors).toContain('docs/self-hosting/recover/index.md: multi-paragraph callout lost blockquote prefix on continuation paragraph')
      expect(errors).toContain('download/index.md: leaks raw <script> tag')
      expect(errors).toContain('download/index.md: leaks raw <div> tag')
      expect(errors).toContain('llms.txt: missing /changelog/index.md entry')
      expect(errors).toContain('llms.txt: contains HTML-escaped entities')
      expect(errors).toContain('llms-small.txt: contains HTML-escaped entities')
      expect(errors).toContain('llms-full.txt: must exclude Command Reference (llms_full: false)')
      expect(errors).toContain('index.html: og:locale is "en", expected "en_US"')
      expect(errors).toContain('index.html: contains <video autoplay> attribute; video playback must be gated by JS')
      expect(errors).toContain('index.html: missing generated asciinema-player terminal theme from contracts/theme-default.json')
      expect(errors).toContain('index.html: external CDN asset https://cdn.jsdelivr.net/npm/hack-font@3.3.0/build/web/hack.css lacks sha384 integrity')
      expect(errors).toContain('index.html: loads the stylesheet https://cdn.jsdelivr.net/npm/hack-font@3.3.0/build/web/hack.css from another host, which blocks the first paint')
      expect(errors).toContain('docs/self-hosting/index.html: JSON-LD @type is "TechArticle", expected "CollectionPage"')
      expect(errors).toContain('docs/self-hosting/security/index.html: contains meta-refresh redirect (Hugo alias); the pre-release site must not keep old URLs working')
      expect(errors).toContain('docs/getting-started/how-it-works/index.html: external CDN asset https://cdn.jsdelivr.net/npm/mermaid@11.12.2/dist/mermaid.min.js lacks sha384 integrity')
      expect(errors).toContain('docs/self-hosting/topology/index.html: external CDN asset https://cdn.jsdelivr.net/npm/mermaid@11.12.2/dist/mermaid.min.js lacks crossorigin="anonymous"')
      expect(errors).toContain('_headers: must define disjoint /*.txt and /*.md rules')
      expect(errors).toContain('_headers: contains overlapping /skills/* or /agent-guide.md rule that duplicates Content-Type on Cloudflare')
      expect(errors).toContain('_headers: must not emit Vary: Accept for static assets without content negotiation')
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('rejects duplicate H1 in download/index.md and broken backticks in download, reverse-proxy, and glossary HTML', () => {
    const dir = createMockPublicDir()
    try {
      mkdirSync(join(dir, 'docs/reference/glossary'), { recursive: true })
      writeFileSync(join(dir, 'download/index.md'), '# Download LeapMux\n\n# Download LeapMux\n')
      writeFileSync(join(dir, 'download/index.html'), '<p class="lm-download-intro">Run it.</p><p class="lm-platform-note">macOS (`.dmg`)</p>')
      writeFileSync(join(dir, 'docs/self-hosting/reverse-proxy/index.html'), '<td><code>!Path(\\</code>/metrics`)</td>')
      writeFileSync(join(dir, 'docs/reference/glossary/index.html'), '<p><code>Ctrl+\\`` (or </code>Ctrl)</p>')
      const errors = verifyBuiltSiteArtifacts(dir, checklist)
      expect(errors).toContain('download/index.md: duplicates top-level H1 "Download LeapMux" at line 3')
      expect(errors).toContain('download/index.html: a text of the page contains unrendered Markdown backticks')
      expect(errors).toContain('docs/self-hosting/reverse-proxy/index.html: broken backslash-escaped backtick code span in Traefik row')
      expect(errors).toContain('docs/reference/glossary/index.html: broken backslash-escaped backtick code span in Quake-mode terminal')
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('rejects unrendered Markdown backticks on every page, and accepts a backtick in code, a key, a code block, or a script', () => {
    const dir = createMockPublicDir()
    try {
      mkdirSync(join(dir, 'compare/tmux'), { recursive: true })
      writeFileSync(join(dir, 'compare/tmux/index.html'), '<table><tr><td>Run `tmux send-keys`</td></tr></table>')
      writeFileSync(join(dir, 'download/index.html'), '<p class="lm-download-body">Run <code>leapmux up</code>, or press <kbd>Ctrl+`</kbd>.</p><pre><code>echo `date`</code></pre><script>const s = `x`</script>')
      const errors = verifyBuiltSiteArtifacts(dir, checklist)
      expect(errors).toContain('compare/tmux/index.html: a text of the page contains unrendered Markdown backticks')
      expect(errors.filter(error => error.startsWith('download/'))).toEqual([])
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('rejects a screenshot of a page whose stated size differs from its master', () => {
    const dir = createMockPublicDir()
    try {
      mkdirSync(join(dir, 'docs/workspace/workspaces'), { recursive: true })
      writeFileSync(join(dir, 'docs/workspace/workspaces/index.html'), screenshotFigure({
        width: 1006,
        frameWidth: 1006,
        srcsetWidths: [1007, 2014],
      }))
      expect(verifyBuiltSiteArtifacts(dir, checklist)).toContain('docs/workspace/workspaces/index.html: /images/docs/menu-light.webp is 1006px wide, but its master is 2014px wide')
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('keeps the terminal colors out of every stylesheet, because contracts/theme-default.json supplies them', () => {
    const cssDir = resolve(import.meta.dirname, '../site/assets/css')
    const stylesheets = readdirSync(cssDir).filter(name => name.endsWith('.css'))
    expect(stylesheets).toContain('custom.css')
    expect(stylesheets).toContain('cli-cast.css')
    for (const name of stylesheets)
      expect(readFileSync(join(cssDir, name), 'utf8'), name).not.toContain('--term-color-')
  })

  it('checks the Markdown companions of every section, and finds a redirect page outside the docs', () => {
    const dir = createMockPublicDir()
    try {
      mkdirSync(join(dir, 'agents/pi'), { recursive: true })
      mkdirSync(join(dir, 'compare/page/1'), { recursive: true })
      writeFileSync(join(dir, 'agents/pi/index.md'), '# Pi in LeapMux\n\n{{< agent-cards >}}\n\n## What works\n\n## Next steps\n\nDone.\n')
      writeFileSync(join(dir, 'compare/page/1/index.html'), '<meta http-equiv="refresh" content="0; url=https://leapmux.dev/compare/">')
      const errors = verifyBuiltSiteArtifacts(dir, checklist)
      expect(errors).toContain('agents/pi/index.md: contains unexpanded Hugo shortcode')
      expect(errors).toContain('agents/pi/index.md: orphan empty heading "## What works" at line 5')
      expect(errors).toContain('compare/page/1/index.html: contains meta-refresh redirect (Hugo alias); the pre-release site must not keep old URLs working')
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('requires the headers file to serve the installer as plain text', () => {
    const dir = createMockPublicDir()
    try {
      writeFileSync(join(dir, 'install.sh'), '#!/bin/sh\n')
      expect(verifyBuiltSiteArtifacts(dir, checklist)).toEqual(['_headers: must serve /install.sh as text/plain'])
      writeFileSync(join(dir, '_headers'), '/*.txt\n  Content-Type: text/plain; charset=utf-8\n\n/*.md\n  Content-Type: text/markdown; charset=utf-8\n\n/install.sh\n  Content-Type: text/plain; charset=utf-8\n')
      expect(verifyBuiltSiteArtifacts(dir, checklist)).toEqual([])
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('rejects weak SRI hashes, missing crossorigin, malformed JSON-LD, missing nginx vars in llms-full.txt, and missing asciinema vendor assets', () => {
    const dir = createMockPublicDir()
    try {
      writeFileSync(join(dir, 'index.html'), [
        '<meta property="og:image:alt" content="LeapMux">',
        '<meta property="og:locale" content="en_US">',
        '<link rel="stylesheet" href="https://cdn.jsdelivr.net/npm/hack-font@3.3.0/build/web/hack.css" integrity="sha256-weak">',
        '<style>.lm-cli-cast-mount .ap-player.asciinema-player-theme-leapmux{--term-color-15:#b8bdbe;}</style>',
      ].join('\n'))
      writeFileSync(join(dir, 'docs/self-hosting/index.html'), '<script type="application/ld+json">{broken json</script>')
      writeFileSync(join(dir, 'llms-full.txt'), '# Quick Start\n# Permissions and Approvals\n# Configuration\n# Trust Model\n# Troubleshooting\n')
      rmSync(join(dir, 'vendor/asciinema-player/asciinema-player.min.js'))
      const errors = verifyBuiltSiteArtifacts(dir, checklist)
      expect(errors).toContain('index.html: external CDN asset https://cdn.jsdelivr.net/npm/hack-font@3.3.0/build/web/hack.css lacks sha384 integrity')
      expect(errors).toContain('index.html: external CDN asset https://cdn.jsdelivr.net/npm/hack-font@3.3.0/build/web/hack.css lacks crossorigin="anonymous"')
      expect(errors).toContain('docs/self-hosting/index.html: JSON-LD @type is null, expected "CollectionPage"')
      expect(errors).toContain('llms-full.txt: missing nginx variable $http_upgrade')
      expect(errors).toContain('site/public/vendor/asciinema-player/asciinema-player.min.js: missing locked asciinema-player bundle asset')
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })
})

describe('table-filter.js behavior', () => {
  const tableFilterSource = readFileSync(resolve(import.meta.dirname, '../site/assets/js/table-filter.js'), 'utf8')

  function mountTableFilter(bodyHtml, url = 'https://leapmux.dev/docs/test/') {
    const dom = new JSDOM(`<!doctype html><html><body>${bodyHtml}</body></html>`, {
      url,
      runScripts: 'dangerously',
    })
    dom.window.history.replaceState({ kept: 42 }, '', url)
    dom.window.eval(tableFilterSource)
    return dom
  }

  function widgetMarkup(attrs = '') {
    return `<div class="lm-table-filter" data-table-filter ${attrs}>
      <div class="lm-table-filter-bar">
        <input class="lm-table-filter-input" type="search">
        <button class="lm-table-filter-clear" type="button" hidden>Clear</button>
        <span class="lm-table-filter-count"></span>
      </div>
      <div class="lm-table-filter-pills"></div>
      <div class="lm-table-filter-empty" hidden>No matches</div>
    </div>`
  }

  it('filters rows, toggles category pills, preserves sibling prose wrappers, and keeps history.state on reset', () => {
    const dom = mountTableFilter(`
      <main class="content">
        ${widgetMarkup()}
        <h2>Hub</h2>
        <div class="prose-and-table">
          <p class="keep-prose">Important note beside table.</p>
          <table><tbody>
            <tr><td>listen</td><td>127.0.0.1:4327</td></tr>
            <tr><td>storage</td><td>sqlite</td></tr>
          </tbody></table>
        </div>
        <h2>Worker</h2>
        <div class="table-only">
          <table><tbody>
            <tr><td>hub_url</td><td>https://hub.example</td></tr>
          </tbody></table>
        </div>
      </main>
    `)
    try {
      const { document, Event, window } = dom.window
      const input = document.querySelector('.lm-table-filter-input')
      const clearBtn = document.querySelector('.lm-table-filter-clear')
      const countEl = document.querySelector('.lm-table-filter-count')
      const emptyEl = document.querySelector('.lm-table-filter-empty')
      const pills = Array.from(document.querySelectorAll('.lm-table-filter-pill'))

      expect(countEl.textContent).toBe('Showing 3 of 3 entries')
      expect(pills.map(p => p.textContent)).toEqual(['All', 'Hub', 'Worker'])

      // Filter to a row in Worker: Hub's wrapper with sibling prose must not be hidden.
      input.value = 'hub_url'
      input.dispatchEvent(new Event('input'))
      expect(countEl.textContent).toBe('Showing 1 of 3 entries')
      expect(emptyEl.hidden).toBe(true)
      expect(document.querySelector('.prose-and-table').hidden).toBe(false)

      // Zero matches shows the empty state.
      input.value = 'nonexistent-key'
      input.dispatchEvent(new Event('input'))
      expect(countEl.textContent).toBe('Showing 0 of 3 entries')
      expect(emptyEl.hidden).toBe(false)

      // Clear resets rows immediately and preserves history.state.
      clearBtn.click()
      expect(countEl.textContent).toBe('Showing 3 of 3 entries')
      expect(window.history.state).toEqual({ kept: 42 })

      // Clicking a category pill filters to that section and toggles aria-pressed.
      pills[1].click()
      expect(pills[1].getAttribute('aria-pressed')).toBe('true')
      expect(countEl.textContent).toBe('Showing 2 of 3 entries')
    }
    finally {
      dom.window.close()
    }
  })

  it('hides widgets with an invalid scope selector without breaking sibling widgets and isolates URL params', () => {
    const dom = mountTableFilter(`
      <main class="content">
        ${widgetMarkup('data-table-filter-scope="[invalid"')}
        ${widgetMarkup('id="w2"')}
        <table><tbody><tr><td>alpha</td></tr><tr><td>beta</td></tr></tbody></table>
      </main>
    `, 'https://leapmux.dev/docs/test/?q2=alpha')
    try {
      const { document } = dom.window
      const [badWidget, goodWidget] = document.querySelectorAll('[data-table-filter]')
      expect(badWidget.hidden).toBe(true)
      expect(goodWidget.hidden).toBe(false)
      expect(goodWidget.querySelector('.lm-table-filter-input').value).toBe('alpha')
      expect(goodWidget.querySelector('.lm-table-filter-count').textContent).toBe('Showing 1 of 2 entries')
    }
    finally {
      dom.window.close()
    }
  })
})

describe('docs content regression guards', () => {
  it('detects duplicate top-level H1 headings outside code fences', () => {
    expect(findDuplicateTopH1('')).toEqual([])
    expect(findDuplicateTopH1('# First\n\n# Second\n')).toEqual([])
    expect(findDuplicateTopH1('# Download LeapMux\r\n\r\n# Download LeapMux\r\n')).toEqual([
      { line: 3, heading: 'Download LeapMux' },
    ])
    expect(findDuplicateTopH1([
      '# Title',
      '',
      '````md',
      '```',
      '# Title',
      '```',
      '````',
      '',
      '```md',
      '~~~',
      '# Title',
      '```',
      '',
      '~~~md',
      '```',
      '# Title',
      '~~~',
      '',
      '   ```md',
      '# Title',
      '   ```',
    ].join('\n'))).toEqual([])
    expect(findDuplicateTopH1('# Title\n\n    ```md\n# Title\n    ```\n')).toEqual([
      { line: 4, heading: 'Title' },
    ])
  })

  it('verifies shipped reverse-proxy sample configs strip Forwarded and decode HAProxy /metrics', () => {
    const dir = resolve(import.meta.dirname, '../site/content/docs/self-hosting/reverse-proxy')
    expect(verifyReverseProxySamples(dir)).toEqual([])
  })

  it('rejects reverse-proxy configs that omit Forwarded stripping, append X-Forwarded-For, or skip HAProxy url_dec', () => {
    const dir = mkdtempSync(join(tmpdir(), 'leapmux-proxy-test-'))
    try {
      writeFileSync(join(dir, 'nginx.conf'), 'proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;\n')
      writeFileSync(join(dir, 'haproxy.cfg'), 'option forwardfor\nhttp-request deny deny_status 404 if { path /metrics }\n')
      writeFileSync(join(dir, 'apache.conf'), 'RequestHeader set X-Forwarded-Proto "https"\n')
      writeFileSync(join(dir, 'Caddyfile'), 'reverse_proxy 127.0.0.1:4327\n')
      writeFileSync(join(dir, 'traefik-dynamic.yml'), 'http:\n  routers:\n    leapmux:\n      service: leapmux\n')
      const errors = verifyReverseProxySamples(dir)
      expect(errors).toContain('reverse-proxy/nginx.conf: must strip client-supplied Forwarded header')
      expect(errors).toContain('reverse-proxy/nginx.conf: must set X-Forwarded-For from $remote_addr instead of $proxy_add_x_forwarded_for')
      expect(errors).toContain('reverse-proxy/haproxy.cfg: must strip client-supplied Forwarded header')
      expect(errors).toContain('reverse-proxy/haproxy.cfg: must set X-Forwarded-For from %[src] instead of appending with option forwardfor')
      expect(errors).toContain('reverse-proxy/haproxy.cfg: must decode percent-encoded paths (path,url_dec /metrics) before denying /metrics')
      expect(errors).toContain('reverse-proxy/apache.conf: must unset client-supplied Forwarded header')
      expect(errors).toContain('reverse-proxy/apache.conf: must unset client-supplied X-Forwarded-For header')
      expect(errors).toContain('reverse-proxy/Caddyfile: must strip client-supplied Forwarded header with header_up -Forwarded')
      expect(errors).toContain('reverse-proxy/traefik-dynamic.yml: must attach a strip-forwarded middleware clearing Forwarded')
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('rejects broken internal #anchor links and accepts valid ones', () => {
    const dir = mkdtempSync(join(tmpdir(), 'leapmux-anchors-test-'))
    try {
      mkdirSync(join(dir, 'docs/a'), { recursive: true })
      mkdirSync(join(dir, 'docs/b'), { recursive: true })
      writeFileSync(
        join(dir, 'docs/a/index.html'),
        [
          '<h2 id=ok-anchor>OK</h2>',
          '<a href="/docs/b/#good">ok</a>',
          '<a href="/docs/b/?tab=cli#good">query</a>',
          '<a href="/docs/b/#a#b">literal hash ok</a>',
          '<a href="/docs/b/#good#missing">literal hash bad</a>',
          '<a href="/docs/b/#phantom">phantom id</a>',
          '<a href="/docs/b/#missing">bad</a>',
          '<a href="/docs/gone/#sec">missing page</a>',
          '<a href="#ok-anchor">self</a>',
          '<a href="#">empty fragment</a>',
          '<a href="https://example.com/#external">external</a>',
        ].join(''),
      )
      writeFileSync(
        join(dir, 'docs/b/index.html'),
        '<h2 id="good">Good</h2><h3 id="a#b">Hash</h3><div data-hextra-search-id="phantom"></div><pre><code>id="phantom"</code></pre><script>const s = "id=phantom";</script>',
      )
      expect(verifyInternalAnchors(dir)).toEqual([
        '/docs/a/: broken internal anchor link "/docs/b/#good#missing" (missing #good#missing on /docs/b/)',
        '/docs/a/: broken internal anchor link "/docs/b/#phantom" (missing #phantom on /docs/b/)',
        '/docs/a/: broken internal anchor link "/docs/b/#missing" (missing #missing on /docs/b/)',
        '/docs/a/: broken internal anchor link "/docs/gone/#sec" (target page /docs/gone/ not found)',
      ])
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('handles shared siteIndex, meta-refresh stubs, missing trailing slashes, relative paths, self anchors, encoded/malformed fragments, quote forms, href-less anchors, and non-HTTP schemes in verifyInternalAnchors', () => {
    const dir = mkdtempSync(join(tmpdir(), 'leapmux-anchors-edges-'))
    try {
      mkdirSync(join(dir, 'docs/a'), { recursive: true })
      mkdirSync(join(dir, 'docs/b'), { recursive: true })
      mkdirSync(join(dir, 'docs/redir'), { recursive: true })

      writeFileSync(
        join(dir, 'docs/redir/index.html'),
        '<meta http-equiv="refresh" content="0; url=/docs/b/"><a href="/docs/missing/#ignored-from-redir">redirect stub</a><h2 id="stub-id">Stub</h2>',
      )
      writeFileSync(
        join(dir, 'docs/b/index.html'),
        '<h2 id="good">Good</h2><h2 id="c++">C++</h2><h2 id="100%ZZ">Raw Percent</h2>',
      )
      writeFileSync(
        join(dir, 'docs/a/index.html'),
        [
          '<h2 id="self-ok">Self</h2>',
          '<a id="no-href" class="anchor">No href</a>',
          '<a href="/docs/b#good">no trailing slash ok</a>',
          '<a href="/docs/b#missing">no trailing slash missing</a>',
          '<a href="sub/#sec">relative subpath</a>',
          '<a href="../b/#sec">relative parent path</a>',
          '<a href="#missing-self">broken self</a>',
          '<a href="/docs/b/#c%2B%2B">encoded ok</a>',
          '<a href="/docs/b/#100%ZZ">malformed existing ok</a>',
          '<a href="/docs/b/#bad%ZZ">malformed missing</a>',
          '<a href=\'/docs/b/#good\'>single quoted ok</a>',
          '<a href=\'/docs/b/#bad-single\'>single quoted bad</a>',
          '<a href=/docs/b/#good>unquoted ok</a>',
          '<a href=/docs/b/#bad-unquoted>unquoted bad</a>',
          '<a href="/docs/redir/#stub-id">meta refresh target</a>',
          '<a href="mailto:ops@example.com#ignored">mailto</a>',
          '<a href="tel:+15551234#ignored">tel</a>',
          '<a href="javascript:void(0)#ignored">js</a>',
        ].join(''),
      )

      const siteIndex = createSiteRouteIndex(dir)
      const errors = verifyInternalAnchors(dir, { siteIndex })
      expect(errors).toEqual([
        '/docs/a/: broken internal anchor link "/docs/b#missing" (missing #missing on /docs/b/)',
        '/docs/a/: broken internal anchor link "#missing-self" (missing #missing-self on /docs/a/)',
        '/docs/a/: broken internal anchor link "/docs/b/#bad%ZZ" (missing #bad%ZZ on /docs/b/)',
        '/docs/a/: broken internal anchor link "/docs/b/#bad-single" (missing #bad-single on /docs/b/)',
        '/docs/a/: broken internal anchor link "/docs/b/#bad-unquoted" (missing #bad-unquoted on /docs/b/)',
        '/docs/a/: broken internal anchor link "/docs/redir/#stub-id" (target page /docs/redir/ not found)',
      ])
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  it('verifies contiguous changelog commit ranges and compare links in HTML and Markdown', () => {
    const dir = mkdtempSync(join(tmpdir(), 'leapmux-changelog-ranges-'))
    try {
      mkdirSync(join(dir, 'public/changelog'), { recursive: true })
      const yamlPath = join(dir, 'changelog.yaml')
      const repo = 'https://github.com/leapmux/leapmux'

      writeFileSync(yamlPath, Bun.YAML.stringify({
        entries: [
          {
            date: '2026-12-11',
            start_commit: 'bbbbbbb',
            end_commit: 'ccccccc',
            title: 'Second',
            sections: [
              {
                title: 'Group A',
                items: ['Item 1'],
              },
            ],
          },
          {
            date: '2026-11-30',
            start_commit: 'aaaaaaa',
            end_commit: 'bbbbbbb',
            title: 'First',
            highlights: ['Highlight 1'],
          },
        ],
      }))
      writeFileSync(
        join(dir, 'public/changelog/index.html'),
        `<a class=lm-changelog-commits href=${repo}/compare/bbbbbbb...ccccccc>b</a><h3 class=lm-changelog-group-title>Group A</h3><a href="${repo}/compare/aaaaaaa...bbbbbbb">a</a>`,
      )
      writeFileSync(
        join(dir, 'public/changelog/index.md'),
        `Commits: [\`bbbbbbb...ccccccc\`](${repo}/compare/bbbbbbb...ccccccc)\n\n### Group A\n\n- Item 1\n\nCommits: [\`aaaaaaa...bbbbbbb\`](${repo}/compare/aaaaaaa...bbbbbbb)\n`,
      )
      expect(verifyChangelogCommitRanges(join(dir, 'public'), yamlPath, repo)).toEqual([])

      // Reject gaps, invalid SHAs, identical start/end commits, empty groups, and missing rendered links/headings.
      writeFileSync(yamlPath, Bun.YAML.stringify({
        entries: [
          {
            date: '2026-12-11',
            start_commit: 'ddddddd',
            end_commit: 'ddddddd',
            title: 'Gap and identical',
            sections: [
              { title: 'Missing Group', items: [] },
            ],
          },
          {
            date: '2026-11-30',
            start_commit: 'not-hex',
            end_commit: 'bbbbbbb',
            title: 'Bad SHA',
            highlights: ['One'],
          },
        ],
      }))
      writeFileSync(join(dir, 'public/changelog/index.html'), '<ol></ol>')
      writeFileSync(join(dir, 'public/changelog/index.md'), '# Changelog\n')
      const errors = verifyChangelogCommitRanges(join(dir, 'public'), yamlPath, repo)
      expect(errors).toContain('site/data/changelog.yaml: entry[0] (2026-12-11) has identical start_commit and end_commit (ddddddd)')
      expect(errors).toContain('site/data/changelog.yaml: entry[0] (2026-12-11) start_commit (ddddddd) does not match older entry (2026-11-30) end_commit (bbbbbbb)')
      expect(errors).toContain('site/data/changelog.yaml: entry[0] (2026-12-11) section[0] (Missing Group) has no items')
      expect(errors).toContain('changelog/index.html: missing group heading "Missing Group" for entry[0] (2026-12-11)')
      expect(errors).toContain('changelog/index.md: missing group heading "Missing Group" for entry[0] (2026-12-11)')
      expect(errors).toContain('site/data/changelog.yaml: entry[1] (2026-11-30) has invalid start_commit "not-hex"')
      expect(errors).toContain(`changelog/index.html: missing compare link ${repo}/compare/ddddddd...ddddddd for entry[0] (2026-12-11)`)
      expect(errors).toContain(`changelog/index.md: missing compare link ${repo}/compare/ddddddd...ddddddd for entry[0] (2026-12-11)`)
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })
})
