// The checks of every built page and Markdown companion: widgets, copy buttons, images, anchors, llms.txt, and Pagefind.

import { existsSync, readFileSync } from 'node:fs'
import { relative, resolve } from 'node:path'
import { createSiteRouteIndex, elementWithClass, normalizeSiteTargetRoute, normalizeText, splitSiteHref, walkFilesByExtension, withDocument } from './built-site.mjs'
import { downloadExportErrors } from './verify-site-releases.mjs'
import { externalCdnIntegrityErrors, immutableAssetErrors, thirdPartyStylesheetErrors } from './verify-site-security.mjs'

/**
 * Check the preloads of the poster of the first scene on the home page (custom/head-end.html): one for each theme,
 * each with the source set and the sizes of the poster of that theme. A preload that differs from its poster in either
 * one makes the browser fetch the poster a second time, and LCP gains nothing.
 */
export function posterPreloadErrors(html) {
  return withDocument(html, (document) => {
    const errors = []
    for (const variant of ['light', 'dark']) {
      const preloads = Array.from(document.querySelectorAll('link[rel="preload"][as="image"]'))
        .filter(link => (link.getAttribute('media') ?? '').includes(`(prefers-color-scheme: ${variant})`))
      const poster = document.querySelector(`.lm-scene-panel.is-active .lm-clip.doc-screenshot-${variant} img.lm-clip-poster`)
      if (!poster) {
        errors.push(`the first scene has no ${variant} poster`)
        continue
      }
      if (preloads.length !== 1) {
        errors.push(`the page has ${preloads.length} preloads of the ${variant} poster, expected 1`)
        continue
      }
      const [preload] = preloads
      if (preload.getAttribute('imagesrcset') !== poster.getAttribute('srcset') || preload.getAttribute('imagesizes') !== poster.getAttribute('sizes'))
        errors.push(`the preload of the ${variant} poster differs from the source set or the sizes of the poster`)
    }
    return errors
  })
}

/** Step-bearing docs pages whose H3 step headings must survive Markdown export. */
const REQUIRED_STEP_HEADINGS = [
  {
    file: 'docs/getting-started/quick-start/index.md',
    headings: [
      '### Install and open LeapMux',
      '### Start the first agent',
      '### Start the second agent',
      '### Show both agents side by side',
      '### Review the change',
      '### Finish the work',
      '### Keep the agents running',
    ],
  },
  {
    file: 'docs/security/encryption-and-data/index.md',
    headings: [
      '### Generate a new active key version',
      '### Restart the Hub',
      '### Re-encrypt existing persistent rows',
      '### Remove the retired key version (optional)',
    ],
  },
  {
    file: 'docs/self-hosting/reverse-proxy/index.md',
    headings: [
      '### Bind the Hub to loopback',
      '### Configure the proxy',
      '### Set the public URL, secure cookies, and trusted proxies',
      '### Verify HTTPS and HTTP/2',
      '### Register and start a Worker through the proxy',
    ],
  },
]

const REQUIRED_LLMS_FULL_HEADINGS = [
  '# Quick Start',
  '# Permissions and Approvals',
  '# Artifacts',
  '# Configuration',
  '# Trust Model',
  '# Troubleshooting',
]

const ARTIFACT_GUIDE = 'docs/workspace/artifacts/index.md'
const ARTIFACT_COMMANDS = 'docs/reference/commands/artifacts/index.md'
const ARTIFACT_SKILL_REFERENCE = 'skills/leapmux-artifacts/references/artifact-authoring.md'
const AUTOMATION_SKILL_REFERENCE = 'skills/leapmux-automations/references/checks.md'

const REQUIRED_CONFIG_SECTIONS = [
  'hub-configuration',
  'worker-configuration',
  'storage-backends',
]

const PRUNED_PAGEFIND_ASSETS = [
  'pagefind/pagefind-ui.js',
  'pagefind/pagefind-ui.css',
  'pagefind/pagefind-component-ui.js',
  'pagefind/pagefind-component-ui.css',
  'pagefind/pagefind-modular-ui.js',
  'pagefind/pagefind-modular-ui.css',
  'pagefind/pagefind-highlight.js',
]

const EXPECTED_ARTICLE_SECTIONS = [
  { file: 'docs/self-hosting/configuration/index.html', expected: 'Self-Hosting' },
  { file: 'docs/guides/parallel-agents/index.html', expected: 'Guides' },
]

/** Visit each Markdown line outside top-level fenced code blocks (CRLF normalized). */
function forEachUnfencedMarkdownLine(markdown, visit) {
  const lines = markdown.replace(/\r\n/g, '\n').split('\n')
  let fence = null

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]
    const fenceMatch = line.match(/^\s{0,3}(`{3,}|~{3,})/)
    if (fenceMatch) {
      const marker = fenceMatch[1]
      if (!fence)
        fence = { char: marker[0], length: marker.length }
      else if (marker[0] === fence.char && marker.length >= fence.length)
        fence = null
      continue
    }
    if (fence)
      continue
    visit(line, i, lines)
  }
}

/** Find any second top-level `# <Title>` heading that duplicates the opening H1 outside fenced code blocks. */
export function findDuplicateTopH1(markdown) {
  let firstH1 = null
  const duplicates = []

  forEachUnfencedMarkdownLine(markdown, (line, i) => {
    const match = line.match(/^#\s+(\S.*)$/)
    if (!match)
      return
    const heading = match[1].trim()
    if (firstH1 === null) {
      firstH1 = heading
    }
    else if (heading === firstH1) {
      duplicates.push({ line: i + 1, heading })
    }
  })
  return duplicates
}

/** Verify the five shipped reverse-proxy sample configs strip client-supplied forwarding headers. */
export function verifyReverseProxySamples(reverseProxyDir) {
  const errors = []
  const readSample = name => readFileSync(resolve(reverseProxyDir, name), 'utf8')

  const nginx = readSample('nginx.conf')
  if (!/proxy_set_header\s+Forwarded\s+""\s*;/.test(nginx))
    errors.push('reverse-proxy/nginx.conf: must strip client-supplied Forwarded header')
  if (nginx.includes('$proxy_add_x_forwarded_for') || !/proxy_set_header\s+X-Forwarded-For\s+\$remote_addr\s*;/.test(nginx))
    errors.push('reverse-proxy/nginx.conf: must set X-Forwarded-For from $remote_addr instead of $proxy_add_x_forwarded_for')

  const haproxy = readSample('haproxy.cfg')
  if (!/http-request\s+del-header\s+Forwarded\b/.test(haproxy))
    errors.push('reverse-proxy/haproxy.cfg: must strip client-supplied Forwarded header')
  if (/^[ \t]*option\s+forwardfor\b/m.test(haproxy) || !/http-request\s+set-header\s+X-Forwarded-For\s+%\[src\]/.test(haproxy))
    errors.push('reverse-proxy/haproxy.cfg: must set X-Forwarded-For from %[src] instead of appending with option forwardfor')

  const apache = readSample('apache.conf')
  if (!/RequestHeader\s+unset\s+Forwarded\b/.test(apache))
    errors.push('reverse-proxy/apache.conf: must unset client-supplied Forwarded header')
  if (!/RequestHeader\s+unset\s+X-Forwarded-For\b/.test(apache))
    errors.push('reverse-proxy/apache.conf: must unset client-supplied X-Forwarded-For header')

  const caddy = readSample('Caddyfile')
  if (!/header_up\s+-Forwarded\b/.test(caddy))
    errors.push('reverse-proxy/Caddyfile: must strip client-supplied Forwarded header with header_up -Forwarded')

  const traefik = readSample('traefik-dynamic.yml')
  if (!/Forwarded:\s*""/.test(traefik) || !/middlewares:\s*\[[^\]]*strip-forwarded/.test(traefik))
    errors.push('reverse-proxy/traefik-dynamic.yml: must attach a strip-forwarded middleware clearing Forwarded')

  return errors
}

/** Verify every internal #fragment anchor in built HTML pages resolves to a real target element ID. */
export function verifyInternalAnchors(publicDir, { siteIndex } = {}) {
  const index = siteIndex ?? createSiteRouteIndex(publicDir)
  const errors = []
  const anchorTagPattern = /<a\s[^>]*>/gi
  const hrefAttrPattern = /\shref=(?:"([^"]+)"|'([^']+)'|([^\s"'=<>`]+))/i
  for (const { route, html, isMetaRefresh } of index.htmlPages) {
    if (isMetaRefresh)
      continue
    let tagMatch = anchorTagPattern.exec(html)
    while (tagMatch !== null) {
      const hrefMatch = hrefAttrPattern.exec(tagMatch[0])
      tagMatch = anchorTagPattern.exec(html)
      if (!hrefMatch)
        continue
      const href = hrefMatch[1] ?? hrefMatch[2] ?? hrefMatch[3]
      if (!href || !href.includes('#'))
        continue
      if (/^(?:https?:|mailto:|tel:|javascript:)/i.test(href))
        continue
      const { rawPath, rawFragment, fragment } = splitSiteHref(href)
      if (!rawFragment)
        continue
      if (rawPath !== '' && !rawPath.startsWith('/'))
        continue
      const targetRoute = normalizeSiteTargetRoute(rawPath, route)
      const ids = index.getPageDomIds(targetRoute)
      if (!ids) {
        errors.push(`${route}: broken internal anchor link ${JSON.stringify(href)} (target page ${targetRoute} not found)`)
      }
      else if (!ids.has(fragment)) {
        errors.push(`${route}: broken internal anchor link ${JSON.stringify(href)} (missing #${fragment} on ${targetRoute})`)
      }
    }
  }
  return errors
}

/** Find H2 headings immediately followed by another H1/H2 heading or EOF (ignoring fenced code blocks). */
export function findOrphanH2Headings(markdown) {
  const orphans = []

  forEachUnfencedMarkdownLine(markdown, (line, i, lines) => {
    if (!/^##\s+\S/.test(line))
      return

    let nextIndex = i + 1
    while (nextIndex < lines.length && lines[nextIndex].trim() === '')
      nextIndex++

    if (nextIndex >= lines.length || /^#{1,2}\s+\S/.test(lines[nextIndex])) {
      orphans.push({
        line: i + 1,
        heading: line.trim(),
      })
    }
  })
  return orphans
}

const REQUIRED_NGINX_VARS = [
  '$http_upgrade',
  '$host',
  '$request_uri',
  '$scheme',
]

function readMetaProperty(html, property) {
  return withDocument(html, (document) => {
    return document.querySelector(`meta[property="${property}"]`)?.getAttribute('content') ?? null
  })
}

function readJsonLdType(html) {
  return withDocument(html, (document) => {
    for (const script of document.querySelectorAll('script[type="application/ld+json"]')) {
      try {
        const data = JSON.parse(script.textContent ?? '')
        const entries = Array.isArray(data?.['@graph'])
          ? data['@graph']
          : [data]
        for (const entry of entries) {
          if (entry?.['@type'] && entry['@type'] !== 'BreadcrumbList')
            return entry['@type']
        }
      }
      catch {
        return null
      }
    }
    return null
  })
}

/**
 * The sections of the site that publish a Markdown companion for each page. A section that the
 * build does not hold is skipped.
 */
const MARKDOWN_SECTIONS = [
  'docs',
  'agents',
  'compare',
  'privacy',
  'download',
  'changelog',
]

/** The elements whose text a reader sees as written, so that a backtick in them is no Markdown left unrendered. */
const VERBATIM_ELEMENTS = 'code, kbd, pre, script, style, template, textarea'

/**
 * One error for a page whose text shows a backtick outside VERBATIM_ELEMENTS: Markdown of a page or of a data file
 * that a template printed as plain text. html/template escapes a backtick only in an unquoted attribute value, so a
 * page that holds no literal backtick needs no parse.
 */
function unrenderedBacktickErrors(html, rel) {
  if (!html.includes('`'))
    return []
  return withDocument(html, (document, window) => {
    const walker = document.createTreeWalker(document.body, window.NodeFilter.SHOW_TEXT)
    for (let node = walker.nextNode(); node; node = walker.nextNode()) {
      if (node.data.includes('`') && !node.parentElement?.closest(VERBATIM_ELEMENTS))
        return [`${rel}: a text of the page contains unrendered Markdown backticks`]
    }
    return []
  })
}

/**
 * One error for a page whose text shows the asterisks of bold text. CommonMark does not close bold text when its last
 * character is a punctuation mark and a letter follows, as in the Korean "**New Agent…**를". The translation then needs
 * `\\ ` between them (`cjk.escapedSpace` in site/hugo.yaml).
 * A single pair of asterisks, as in a glob, is no bold text.
 */
export function unrenderedBoldErrors(html, rel) {
  if (!html.includes('**'))
    return []
  return withDocument(html, (document, window) => {
    const walker = document.createTreeWalker(document.body, window.NodeFilter.SHOW_TEXT)
    for (let node = walker.nextNode(); node; node = walker.nextNode()) {
      const text = node.data.match(/\*\*[^*\n]+\*\*/)?.[0]
      if (text && !node.parentElement?.closest(VERBATIM_ELEMENTS))
        return [`${rel}: the text ${JSON.stringify(text)} shows the asterisks of bold text`]
    }
    return []
  })
}

/** English texts that the Hextra theme shows on each page of the manual. */
const THEME_TEXTS = [
  'Search...',
  'On this page',
  'Skip to content',
  'Edit this page on GitHub',
]

/**
 * The English texts of the theme on a page in another language. Hugo falls back to English without a message when
 * neither the theme nor site/i18n/<language>.yml has a text in the language.
 */
export function englishThemeTextErrors(html, rel) {
  const language = html.match(/<html[^>]*\slang="?([\w-]+)/)?.[1] ?? 'en'
  if (language.startsWith('en'))
    return []
  return THEME_TEXTS.filter(text => html.includes(`>${text}`) || html.includes(`placeholder=${text}`) || html.includes(`placeholder="${text}`))
    .map(text => `${rel}: the theme shows the English text ${JSON.stringify(text)}. Add it to site/i18n/${language}.yml`)
}

/**
 * The widgets whose markup needs a script, with the markup of each and the path of its script. A page that
 * shows a widget and loads no script for it shows a dead control: a Copy button that copies nothing, or a clip
 * that never plays. A pattern matches an attribute of an element, never a style rule or a text that only gives
 * the class.
 */
const WIDGET_SCRIPTS = [
  {
    widget: 'a copy button',
    markup: elementWithClass('copy-prompt-btn'),
    script: '/js/copy-prompt',
  },
  {
    widget: 'a clip',
    markup: elementWithClass('lm-clip-poster'),
    script: '/js/site-media',
  },
  {
    widget: 'a CLI replay',
    markup: elementWithClass('lm-cli-cast-mount'),
    script: '/js/cli-cast',
  },
  { widget: 'a table filter', markup: /<[^>]*\sdata-table-filter(?=[\s=>])/, script: '/js/table-filter' },
  { widget: 'a direct download link', markup: /<a\s[^>]*\bdata-lm-download-file=/, script: '/js/download' },
  { widget: 'a Mermaid diagram card', markup: /<[^>]*\sdata-lm-mermaid-card(?=[\s=>])/, script: '/js/generated/mermaid-card' },
]

/** One error for each widget that `html` shows without loading its script (see WIDGET_SCRIPTS). */
export function widgetScriptErrors(html, rel) {
  const errors = []
  for (const { widget, markup, script } of WIDGET_SCRIPTS) {
    // A script path holds only letters, `/` and `-`, so it needs no escape in a pattern.
    if (markup.test(html) && !new RegExp(`\\ssrc="?${script}\\.`).test(html))
      errors.push(`${rel}: shows ${widget}, but loads no ${script} script`)
  }
  return errors
}

/**
 * One error for each name that two or more copy buttons of `html` share, and for each element that a button names
 * itself by and the page lacks. A screen reader lists the buttons of a page by name, so each one must state the card
 * that it copies.
 */
export function copyButtonNameErrors(html, rel) {
  return withDocument(html, (document) => {
    const errors = []
    const counts = new Map()
    for (const button of document.querySelectorAll('button.copy-prompt-btn')) {
      const ids = (button.getAttribute('aria-labelledby') ?? '').split(/\s+/).filter(Boolean)
      const parts = []
      for (const id of ids) {
        const element = document.getElementById(id)
        if (element)
          parts.push(normalizeText(element.textContent))
        else
          errors.push(`${rel}: a copy button names itself by the element "${id}", which the page does not hold`)
      }
      const name = ids.length > 0
        ? parts.join(' ')
        : normalizeText(button.textContent)
      counts.set(name, (counts.get(name) ?? 0) + 1)
    }
    for (const [name, count] of counts) {
      if (count > 1)
        errors.push(`${rel}: ${count} copy buttons have the name "${name}", so a screen reader cannot tell them apart`)
    }
    return errors
  })
}

/**
 * One error for each code block of `markdown` that starts at column 0 between two items of one numbered list. In
 * CommonMark such a block ends the list, so the reader of the Markdown export sees the code outside its step, and the
 * list restarts after it.
 */
export function listBreakingFenceErrors(markdown, rel) {
  const errors = []
  let lastItem
  let fenceLine
  let inFence = false
  for (const [index, line] of markdown.split('\n').entries()) {
    const fence = /^([ \t]*)```/.exec(line)
    if (fence) {
      if (!inFence && fence[1] === '' && lastItem !== undefined && fenceLine === undefined)
        fenceLine = index + 1
      inFence = !inFence
      continue
    }
    if (inFence)
      continue
    const item = /^(\d+)\. /.exec(line)
    if (item) {
      const number = Number(item[1])
      if (lastItem !== undefined && fenceLine !== undefined && number === lastItem + 1)
        errors.push(`${rel}: the code block at line ${fenceLine} ends the numbered list before item ${number}`)
      lastItem = number
      fenceLine = undefined
    }
    else if (/^#{1,6} /.test(line)) {
      lastItem = undefined
      fenceLine = undefined
    }
  }
  return errors
}

/** The largest width descriptor of a source set, such as 2560 for "a.webp 1280w, b.webp 2560w". */
function largestWidthDescriptor(srcset) {
  const widths = srcset
    .split(',')
    .map(candidate => /\s(\d+)w$/.exec(candidate.trim())?.[1])
    .filter(width => width !== undefined)
    .map(Number)
  return widths.length > 0
    ? Math.max(...widths)
    : undefined
}

/** The integer value of the custom property `name` in the inline style of `element`, or undefined. */
function inlineCustomProperty(element, name) {
  const match = new RegExp(`(?:^|;)\\s*${name}\\s*:\\s*(\\d+)\\s*(?:;|$)`).exec(element.getAttribute('style') ?? '')
  return match
    ? Number(match[1])
    : undefined
}

/**
 * One error for each size of a screenshot or a clip of `html` that differs from its image. Every master is a 2x
 * capture, and the largest width of the source set of an image is the width of its master, so the layout width of
 * the image must be half of it. A size that a page states goes stale when the generator captures the image again,
 * and the browser then reserves a box of the wrong size until the image loads. A source set states widths only, so
 * the check reads no height of a master. These must also agree:
 *
 * - The frame of a figure (`--doc-screenshot-w`, `--lm-clip-w`) with the light image, because custom.css sizes the
 *   frame from it.
 * - The <video> of a clip with its poster, because the clip lies over its poster.
 *
 * A CLI replay is a `doc-screenshot` figure too, but it holds no image, so the check skips it.
 */
export function docImageSizeErrors(html, rel) {
  return withDocument(html, (document) => {
    const errors = []
    const images = 'img.doc-screenshot-light, img.doc-screenshot-dark, img.lm-clip-poster'
    for (const image of document.querySelectorAll(`figure.doc-screenshot :is(${images})`)) {
      const name = image.getAttribute('src') ?? image.getAttribute('data-lm-poster') ?? 'an image with no source'
      const master = largestWidthDescriptor(image.getAttribute('srcset') ?? image.getAttribute('data-lm-poster-set') ?? '')
      if (master === undefined) {
        errors.push(`${rel}: ${name} has no width descriptor in its source set`)
        continue
      }
      const width = Number(image.getAttribute('width'))
      if (width !== Math.floor(master / 2))
        errors.push(`${rel}: ${name} is ${width}px wide, but its master is ${master}px wide`)
    }
    for (const figure of document.querySelectorAll('figure.doc-screenshot')) {
      if (!figure.querySelector(`.lm-clip, ${images}`))
        continue
      const clip = figure.querySelector('.lm-clip') !== null
      const property = clip ? '--lm-clip-w' : '--doc-screenshot-w'
      const light = figure.querySelector(clip ? '.doc-screenshot-light img.lm-clip-poster' : 'img.doc-screenshot-light')
      const frameWidth = inlineCustomProperty(figure, property)
      if (!light)
        errors.push(`${rel}: a figure has no light image`)
      else if (frameWidth === undefined)
        errors.push(`${rel}: a figure states no ${property}`)
      else if (frameWidth !== Number(light.getAttribute('width')))
        errors.push(`${rel}: a figure has ${property} ${frameWidth}, but its light image is ${light.getAttribute('width')}px wide`)
    }
    for (const clip of document.querySelectorAll('.lm-clip')) {
      const poster = clip.querySelector('img.lm-clip-poster')
      const video = clip.querySelector('video')
      if (!poster || !video) {
        errors.push(`${rel}: a clip has no ${poster ? '<video>' : 'poster'}`)
        continue
      }
      for (const attribute of ['width', 'height']) {
        if (video.getAttribute(attribute) !== poster.getAttribute(attribute))
          errors.push(`${rel}: a clip has a <video> ${attribute} of ${video.getAttribute(attribute)}, but its poster has ${poster.getAttribute(attribute)}`)
      }
    }
    return errors
  })
}

/** Return whether `html` contains a `<link>` or `<script>` tag pointing at `cdn.jsdelivr.net`. */
function hasExternalCdnAssetTag(html) {
  for (const tag of html.match(/<(?:link|script)\b[^>]*>/gi) ?? []) {
    const match = /\s(?:href|src)=(?:"([^"]+)"|'([^']+)'|([^\s"'=<>`]+))/i.exec(tag)
    const raw = match?.[1] ?? match?.[2] ?? match?.[3]
    if (!raw || !raw.startsWith('https://'))
      continue
    try {
      if (new URL(raw).hostname === 'cdn.jsdelivr.net')
        return true
    }
    catch {
      // Malformed URLs are ignored here; DOM verification checks valid tags.
    }
  }
  return false
}

/**
 * Verify every built page (widget scripts, CDN integrity, copy button names, unrendered backticks, image sizes), the
 * Markdown companions, llms.txt, llms-full.txt, config-reference.json, OG metadata, _headers, and Pagefind output.
 */
export function verifyBuiltSiteArtifacts(publicDir, checklist) {
  const errors = []
  if (walkFilesByExtension(resolve(publicDir, 'docs'), '.md').length === 0)
    errors.push('no generated Markdown companions found under site/public/docs/')
  const mdFiles = MARKDOWN_SECTIONS
    .map(section => resolve(publicDir, section))
    .filter(directory => existsSync(directory))
    .flatMap(directory => walkFilesByExtension(directory, '.md'))

  const metaTagPattern = /<meta\s[^>]*>/gi
  const metaRefreshAttrPattern = /\shttp-equiv=["']?refresh["']?(?=[\s/>])/i
  for (const htmlFile of walkFilesByExtension(publicDir, '.html')) {
    const rel = relative(publicDir, htmlFile).replace(/\\/g, '/')
    const html = readFileSync(htmlFile, 'utf8')
    const metaTags = html.match(metaTagPattern) ?? []
    if (metaTags.some(tag => metaRefreshAttrPattern.test(tag)))
      errors.push(`${rel}: contains meta-refresh redirect (Hugo alias); the pre-release site must not keep old URLs working`)
    errors.push(...widgetScriptErrors(html, rel))
    errors.push(...unrenderedBacktickErrors(html, rel))
    errors.push(...unrenderedBoldErrors(html, rel))
    errors.push(...englishThemeTextErrors(html, rel))
    // Each page whose theme partial loads an asset from the CDN.
    if (hasExternalCdnAssetTag(html))
      errors.push(...externalCdnIntegrityErrors(html, rel))
    if (elementWithClass('copy-prompt-btn').test(html))
      errors.push(...copyButtonNameErrors(html, rel))
    if (elementWithClass('doc-screenshot').test(html))
      errors.push(...docImageSizeErrors(html, rel))
  }

  for (const file of mdFiles) {
    const rel = relative(publicDir, file).replace(/\\/g, '/')
    const text = readFileSync(file, 'utf8')
    if (text.includes('{{<') || text.includes('{{%'))
      errors.push(`${rel}: contains unexpanded Hugo shortcode`)
    if (text.includes('<!-- The command tree generates'))
      errors.push(`${rel}: leaks internal generated-file HTML comment`)
    if (rel.startsWith('docs/reference/commands/') && (text.includes('&lt;') || text.includes('&gt;')))
      errors.push(`${rel}: contains unescaped HTML angle-bracket entities`)
    for (const orphan of findOrphanH2Headings(text))
      errors.push(`${rel}: orphan empty heading ${JSON.stringify(orphan.heading)} at line ${orphan.line}`)
    errors.push(...listBreakingFenceErrors(text, rel))
  }

  for (const { file, headings } of REQUIRED_STEP_HEADINGS) {
    const fullPath = resolve(publicDir, file)
    if (!existsSync(fullPath)) {
      errors.push(`${file}: missing generated Markdown companion`)
      continue
    }
    const content = readFileSync(fullPath, 'utf8')
    for (const heading of headings) {
      if (!content.includes(heading))
        errors.push(`${file}: missing expected step heading ${JSON.stringify(heading)}`)
    }
  }

  const reverseProxyMd = readFileSync(resolve(publicDir, 'docs/self-hosting/reverse-proxy/index.md'), 'utf8')
  for (const nginxVar of REQUIRED_NGINX_VARS) {
    if (!reverseProxyMd.includes(nginxVar))
      errors.push(`docs/self-hosting/reverse-proxy/index.md: missing nginx variable ${nginxVar}`)
  }

  const recoverPath = resolve(publicDir, 'docs/self-hosting/recover/index.md')
  if (existsSync(recoverPath)) {
    const recoverMd = readFileSync(recoverPath, 'utf8')
    if (recoverMd.includes('> **Warning:**') && !recoverMd.includes('> The directory above it, without `/hub`'))
      errors.push('docs/self-hosting/recover/index.md: multi-paragraph callout lost blockquote prefix on continuation paragraph')
  }

  for (const rel of ['download/index.md', 'changelog/index.md']) {
    const fullPath = resolve(publicDir, rel)
    if (!existsSync(fullPath))
      continue
    const text = readFileSync(fullPath, 'utf8')
    if (/<script\b/i.test(text))
      errors.push(`${rel}: leaks raw <script> tag`)
    if (/<div\b/i.test(text))
      errors.push(`${rel}: leaks raw <div> tag`)
    for (const dup of findDuplicateTopH1(text))
      errors.push(`${rel}: duplicates top-level H1 ${JSON.stringify(dup.heading)} at line ${dup.line}`)
  }

  const downloadHtmlPath = resolve(publicDir, 'download/index.html')
  const downloadMarkdownPath = resolve(publicDir, 'download/index.md')
  if (existsSync(downloadHtmlPath) && existsSync(downloadMarkdownPath))
    errors.push(...downloadExportErrors(readFileSync(downloadHtmlPath, 'utf8'), readFileSync(downloadMarkdownPath, 'utf8')))

  const reverseProxyHtmlPath = resolve(publicDir, 'docs/self-hosting/reverse-proxy/index.html')
  if (existsSync(reverseProxyHtmlPath)) {
    const reverseProxyHtml = readFileSync(reverseProxyHtmlPath, 'utf8')
    if (reverseProxyHtml.includes('<code>!Path(\\</code>'))
      errors.push('docs/self-hosting/reverse-proxy/index.html: broken backslash-escaped backtick code span in Traefik row')
  }

  const glossaryHtmlPath = resolve(publicDir, 'docs/reference/glossary/index.html')
  if (existsSync(glossaryHtmlPath)) {
    const glossaryHtml = readFileSync(glossaryHtmlPath, 'utf8')
    if (glossaryHtml.includes('<code>Ctrl+\\``'))
      errors.push('docs/reference/glossary/index.html: broken backslash-escaped backtick code span in Quake-mode terminal')
  }

  const faqMd = readFileSync(resolve(publicDir, 'docs/reference/faq/index.md'), 'utf8')
  const firstProvider = checklist.providerGroups.flat()[0]
  if (firstProvider && !faqMd.includes(firstProvider.label))
    errors.push(`docs/reference/faq/index.md: missing expanded provider roster (expected ${firstProvider.label})`)

  const matrixMd = readFileSync(resolve(publicDir, 'docs/reference/agent-feature-matrix/index.md'), 'utf8')
  if (!matrixMd.includes('### Coding agent feature matrix'))
    errors.push('docs/reference/agent-feature-matrix/index.md: missing rendered Markdown feature matrix')

  const llmsTxt = readFileSync(resolve(publicDir, 'llms.txt'), 'utf8')
  if (!llmsTxt.includes('/docs/reference/commands/index.md'))
    errors.push('llms.txt: missing /docs/reference/commands/index.md overview entry')
  if (!llmsTxt.includes('/changelog/index.md'))
    errors.push('llms.txt: missing /changelog/index.md entry')
  for (const page of [ARTIFACT_GUIDE, ARTIFACT_COMMANDS]) {
    if (!llmsTxt.includes(`/${page}`))
      errors.push(`llms.txt: missing /${page} entry`)
  }
  if (/&amp;|&#39;|&#43;/.test(llmsTxt))
    errors.push('llms.txt: contains HTML-escaped entities')

  const llmsSmallPath = resolve(publicDir, 'llms-small.txt')
  if (!existsSync(llmsSmallPath)) {
    errors.push('site/public/llms-small.txt: missing compact Markdown guide index')
  }
  else {
    const llmsSmall = readFileSync(llmsSmallPath, 'utf8')
    if (!llmsSmall.includes(`/${ARTIFACT_GUIDE}`))
      errors.push(`llms-small.txt: missing /${ARTIFACT_GUIDE} entry`)
    if (/&amp;|&#39;|&#43;/.test(llmsSmall))
      errors.push('llms-small.txt: contains HTML-escaped entities')
  }

  for (const path of [ARTIFACT_GUIDE, ARTIFACT_COMMANDS, ARTIFACT_SKILL_REFERENCE]) {
    const file = resolve(publicDir, path)
    if (!existsSync(file) || !readFileSync(file, 'utf8').includes('leapmux artifact publish'))
      errors.push(`${path}: missing artifact publish command`)
  }
  {
    const file = resolve(publicDir, AUTOMATION_SKILL_REFERENCE)
    if (!existsSync(file) || !readFileSync(file, 'utf8').includes('exit 126'))
      errors.push(`${AUTOMATION_SKILL_REFERENCE}: missing automation checks reference`)
  }

  const llmsFullPath = resolve(publicDir, 'llms-full.txt')
  if (!existsSync(llmsFullPath)) {
    errors.push('site/public/llms-full.txt: missing bundled Markdown guide export')
  }
  else {
    const llmsFull = readFileSync(llmsFullPath, 'utf8')
    if (llmsFull.includes('{{<') || llmsFull.includes('{{%'))
      errors.push('llms-full.txt: contains unexpanded Hugo shortcode')
    if (!llmsFull.includes('$http_upgrade'))
      errors.push('llms-full.txt: missing nginx variable $http_upgrade')
    if (llmsFull.includes('# Command Reference'))
      errors.push('llms-full.txt: must exclude Command Reference (llms_full: false)')
    for (const heading of REQUIRED_LLMS_FULL_HEADINGS) {
      if (!llmsFull.includes(heading))
        errors.push(`llms-full.txt: missing core guide heading ${JSON.stringify(heading)}`)
    }
  }

  const configRefPath = resolve(publicDir, 'config-reference.json')
  if (!existsSync(configRefPath)) {
    errors.push('site/public/config-reference.json: missing generated configuration reference JSON')
  }
  else {
    let configRef = null
    try {
      configRef = JSON.parse(readFileSync(configRefPath, 'utf8'))
    }
    catch (err) {
      errors.push(`config-reference.json: invalid JSON (${err.message})`)
    }
    if (configRef) {
      if (configRef.schema_version !== 1)
        errors.push(`config-reference.json: schema_version is ${JSON.stringify(configRef.schema_version)}, expected 1`)
      const sections = Array.isArray(configRef.sections)
        ? configRef.sections
        : []
      for (const sectionId of REQUIRED_CONFIG_SECTIONS) {
        const section = sections.find(candidate => candidate?.id === sectionId)
        if (!section || !Array.isArray(section.groups) || section.groups.length === 0)
          errors.push(`config-reference.json: missing populated section ${JSON.stringify(sectionId)}`)
      }
    }
  }

  const homeHTML = readFileSync(resolve(publicDir, 'index.html'), 'utf8')
  if (homeHTML.includes('og:image:alt" content="LeapMux — LeapMux"'))
    errors.push('index.html: og:image:alt duplicates site title')
  const ogLocale = readMetaProperty(homeHTML, 'og:locale')
  if (ogLocale !== 'en_US')
    errors.push(`index.html: og:locale is ${JSON.stringify(ogLocale)}, expected "en_US"`)
  if (/<video\b[^>]+\bautoplay\b/i.test(homeHTML))
    errors.push('index.html: contains <video autoplay> attribute; video playback must be gated by JS')
  if (!homeHTML.includes('asciinema-player-theme-leapmux') || !homeHTML.includes('--term-color-15:'))
    errors.push('index.html: missing generated asciinema-player terminal theme from contracts/theme-default.json')
  errors.push(...thirdPartyStylesheetErrors(homeHTML, 'index.html'))

  const adminSectionPath = resolve(publicDir, 'docs/self-hosting/index.html')
  if (existsSync(adminSectionPath)) {
    const schemaType = readJsonLdType(readFileSync(adminSectionPath, 'utf8'))
    if (schemaType !== 'CollectionPage')
      errors.push(`docs/self-hosting/index.html: JSON-LD @type is ${JSON.stringify(schemaType)}, expected "CollectionPage"`)
  }

  errors.push(...immutableAssetErrors(publicDir))

  const headersPath = resolve(publicDir, '_headers')
  if (existsSync(headersPath)) {
    const headers = readFileSync(headersPath, 'utf8')
    if (!/^\/\*\.txt$/m.test(headers) || !/^\/\*\.md$/m.test(headers))
      errors.push('_headers: must define disjoint /*.txt and /*.md rules')
    if (/^\/skills\/\*$/m.test(headers) || /^\/agent-guide\.md$/m.test(headers))
      errors.push('_headers: contains overlapping /skills/* or /agent-guide.md rule that duplicates Content-Type on Cloudflare')
    if (/^[ \t]*Vary:\s*Accept\b/im.test(headers))
      errors.push('_headers: must not emit Vary: Accept for static assets without content negotiation')
    // A browser must show the installer as text, so that a reader can inspect it before running it.
    if (existsSync(resolve(publicDir, 'install.sh')) && !/^\/install\.sh\n\s+Content-Type:\s*text\/plain\b/m.test(headers))
      errors.push('_headers: must serve /install.sh as text/plain')
  }

  for (const { file, expected } of EXPECTED_ARTICLE_SECTIONS) {
    const fullPath = resolve(publicDir, file)
    if (!existsSync(fullPath)) {
      errors.push(`${file}: missing built HTML page`)
      continue
    }
    const actual = readMetaProperty(readFileSync(fullPath, 'utf8'), 'article:section')
    if (actual !== expected)
      errors.push(`${file}: article:section is ${JSON.stringify(actual)}, expected ${JSON.stringify(expected)}`)
  }

  if (!existsSync(resolve(publicDir, 'pagefind/pagefind.js')))
    errors.push('site/public/pagefind/pagefind.js: missing Pagefind search index')
  for (const vendorAsset of ['vendor/asciinema-player/asciinema-player.min.js', 'vendor/asciinema-player/asciinema-player.css']) {
    if (!existsSync(resolve(publicDir, vendorAsset)))
      errors.push(`site/public/${vendorAsset}: missing locked asciinema-player bundle asset`)
  }
  for (const asset of PRUNED_PAGEFIND_ASSETS) {
    if (existsSync(resolve(publicDir, asset)))
      errors.push(`site/public/${asset}: unused Pagefind stock UI asset should be pruned`)
  }
  if (existsSync(resolve(publicDir, 'en.search-data.json')))
    errors.push('site/public/en.search-data.json: monolithic FlexSearch JSON should not be emitted when Pagefind is enabled')

  return errors
}

const COMMIT_SHA_RE = /^[0-9a-f]{7,40}$/

/**
 * Verify that every changelog milestone in site/data/changelog.yaml declares a
 * valid contiguous commit range (start_commit..end_commit) and that both the
 * rendered HTML (/changelog/) and Markdown (/changelog/index.md) pages publish
 * each entry's GitHub compare link.
 */
export function verifyChangelogCommitRanges(publicDir, changelogPath, repositoryURL = 'https://github.com/leapmux/leapmux') {
  const errors = []
  if (!existsSync(changelogPath)) {
    errors.push(`${changelogPath}: missing changelog data file`)
    return errors
  }
  const parsed = Bun.YAML.parse(readFileSync(changelogPath, 'utf8'))
  const entries = Array.isArray(parsed?.entries)
    ? parsed.entries
    : []
  if (entries.length === 0) {
    errors.push('site/data/changelog.yaml: entries list is empty')
    return errors
  }

  const htmlPath = resolve(publicDir, 'changelog/index.html')
  const mdPath = resolve(publicDir, 'changelog/index.md')
  const htmlState = existsSync(htmlPath)
    ? withDocument(readFileSync(htmlPath, 'utf8'), document => ({
        hrefs: new Set(Array.from(document.querySelectorAll('a[href]'), anchor => anchor.getAttribute('href'))),
        groupTitles: new Set(Array.from(document.querySelectorAll('.lm-changelog-group-title'), heading => normalizeText(heading.textContent ?? ''))),
      }))
    : null
  const md = existsSync(mdPath)
    ? readFileSync(mdPath, 'utf8')
    : null
  const repo = repositoryURL.replace(/\/+$/, '')

  for (let i = 0; i < entries.length; i++) {
    const entry = entries[i]
    const label = `entry[${i}] (${entry?.date ?? 'unknown'})`
    const start = entry?.start_commit
    const end = entry?.end_commit
    if (typeof start !== 'string' || !COMMIT_SHA_RE.test(start)) {
      errors.push(`site/data/changelog.yaml: ${label} has invalid start_commit ${JSON.stringify(start)}`)
      continue
    }
    if (typeof end !== 'string' || !COMMIT_SHA_RE.test(end)) {
      errors.push(`site/data/changelog.yaml: ${label} has invalid end_commit ${JSON.stringify(end)}`)
      continue
    }
    if (start === end)
      errors.push(`site/data/changelog.yaml: ${label} has identical start_commit and end_commit (${start})`)

    if (i + 1 < entries.length) {
      const older = entries[i + 1]
      if (typeof older?.end_commit === 'string' && start !== older.end_commit) {
        errors.push(`site/data/changelog.yaml: ${label} start_commit (${start}) does not match older entry (${older.date ?? 'unknown'}) end_commit (${older.end_commit})`)
      }
    }

    const sections = Array.isArray(entry?.sections)
      ? entry.sections
      : null
    const highlights = Array.isArray(entry?.highlights)
      ? entry.highlights
      : null
    if (sections !== null && highlights !== null) {
      errors.push(`site/data/changelog.yaml: ${label} must define either sections or highlights, not both`)
    }
    else if (sections !== null) {
      if (sections.length === 0)
        errors.push(`site/data/changelog.yaml: ${label} sections list is empty`)
      for (let s = 0; s < sections.length; s++) {
        const section = sections[s]
        const title = typeof section?.title === 'string'
          ? section.title.trim()
          : ''
        if (!title)
          errors.push(`site/data/changelog.yaml: ${label} section[${s}] is missing a title`)
        if (!Array.isArray(section?.items) || section.items.length === 0)
          errors.push(`site/data/changelog.yaml: ${label} section[${s}] (${title || 'untitled'}) has no items`)
        if (title && htmlState !== null && !htmlState.groupTitles.has(title))
          errors.push(`changelog/index.html: missing group heading ${JSON.stringify(title)} for ${label}`)
        if (title && md !== null && !md.includes(`### ${title}`))
          errors.push(`changelog/index.md: missing group heading ${JSON.stringify(title)} for ${label}`)
      }
    }
    else if (!highlights || highlights.length === 0) {
      errors.push(`site/data/changelog.yaml: ${label} has neither sections nor highlights`)
    }

    const compareURL = `${repo}/compare/${start}...${end}`
    if (htmlState !== null && !htmlState.hrefs.has(compareURL))
      errors.push(`changelog/index.html: missing compare link ${compareURL} for ${label}`)
    if (md !== null && !md.includes(`](${compareURL})`))
      errors.push(`changelog/index.md: missing compare link ${compareURL} for ${label}`)
  }

  return errors
}
