#!/usr/bin/env bun
// Collects every `{{< tip-of-the-day >}}...{{< /tip-of-the-day >}}` shortcode
// from `site/content/**/*.md` and generates `frontend/src/generated/tips/tips.ts`.
//
// Each tip links to the exact documentation section (`https://leapmux.dev/.../#<anchor>`)
// derived from the nearest preceding Markdown heading (or an explicit `anchor="..."`
// attribute on the shortcode).
//
// Usage:
//   bun scripts/generate-tips.mjs --staging <dir>
//   bun scripts/generate-tips.mjs --out <file>

import { mkdirSync, readdirSync, readFileSync, writeFileSync } from 'node:fs'
import { dirname, join, relative, resolve } from 'node:path'
import process from 'node:process'

export const SITE_BASE_URL = 'https://leapmux.dev'
export const ROOT = resolve(import.meta.dirname, '..')
export const DEFAULT_CONTENT_DIR = resolve(ROOT, 'site/content')
export const GENERATED_REL_PATH = 'frontend/src/generated/tips/tips.ts'

const FENCE_RE = /^ {0,3}(`{3,}|~{3,})/
const HEADING_RE = /^ {0,3}(#{1,6})[ \t]+(\S.*)$/
const SHORTCODE_OPEN_RE = /\{\{[<%][ \t]*tip-of-the-day([^>%]*)[>%]\}\}/g
const SHORTCODE_CLOSE_RE = /\{\{[<%][ \t]*\/tip-of-the-day[ \t]*[>%]\}\}/
const ANCHOR_ATTR_RE = /\banchor=(?:"([^"]+)"|'([^']+)')/
const CODE_SPAN_RE = /``[\s\S]+?``|`[^`]+`/g
const VALID_SHORTCUT_TOKEN_RE = /\[\[(?:cmd:[a-z][\w.-]*|key:[a-zA-Z0-9+$ -]+)\]\]/g

/** Strip HTML tags (including nested or unclosed angle-bracket fragments) in one pass. */
function stripHtmlTags(text) {
  let out = ''
  let depth = 0
  for (const ch of text) {
    if (ch === '<') {
      depth++
    }
    else if (ch === '>') {
      if (depth > 0)
        depth--
    }
    else if (depth === 0) {
      out += ch
    }
  }
  return out
}

/**
 * Strip inline Markdown syntax from heading text before generating an anchor
 * or display label, preserving plain words and code identifiers.
 */
export function stripInlineMarkdown(raw) {
  const withoutMarkdown = raw
    // [label](url) -> label
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    // inline code backticks
    .replace(/`([^`]*)`/g, '$1')
    // bold/italic emphasis markers (avoid stripping underscores inside identifiers)
    .replace(/\*\*([^*]+)\*\*/g, '$1')
    .replace(/\*([^*]+)\*/g, '$1')
    .replace(/(^|\s)__([^_]+)__(?=$|[\s.,:;!?])/g, '$1$2')
    .replace(/(^|\s)_([^_]+)_(?=$|[\s.,:;!?])/g, '$1$2')
  return stripHtmlTags(withoutMarkdown)
    .replace(/\s+/g, ' ')
    .trim()
}

/**
 * Match Goldmark's default `autoHeadingIDType: github` algorithm used by Hugo:
 * lowercase, keep Unicode letters, numbers, spaces, hyphens, and underscores,
 * drop other punctuation, and replace each space with a single hyphen.
 */
export function githubHeadingSlug(rawHeading) {
  const plain = stripInlineMarkdown(rawHeading).toLowerCase()
  let out = ''
  for (const ch of plain) {
    if (ch === ' ') {
      out += '-'
    }
    else if (ch === '-' || ch === '_' || /[\p{L}\p{N}]/u.test(ch)) {
      out += ch
    }
  }
  return out
}

/** Convert a `site/content`-relative Markdown file path to its canonical site path. */
export function contentPathToRoute(relPosixPath) {
  const normalized = relPosixPath.replace(/\\/g, '/').replace(/^\/+/, '')
  if (normalized === '_index.md' || normalized === 'index.md')
    return '/'
  if (normalized.endsWith('/_index.md'))
    return `/${normalized.slice(0, -'/_index.md'.length)}/`
  if (normalized.endsWith('/index.md'))
    return `/${normalized.slice(0, -'/index.md'.length)}/`
  if (normalized.endsWith('.md'))
    return `/${normalized.slice(0, -'.md'.length)}/`
  return `/${normalized}`
}

/** Extract front-matter title (if present) for tips placed before any heading. */
function extractFrontMatterTitle(markdown) {
  const match = markdown.match(/^---\r?\n([\s\S]*?)\r?\n---(?:\r?\n|$)/)
  if (!match)
    return ''
  const titleMatch = match[1].match(/^title:[ \t]*(?:"([^"]+)"|'([^']+)'|(\S.*))$/m)
  if (!titleMatch)
    return ''
  return (titleMatch[1] ?? titleMatch[2] ?? titleMatch[3] ?? '').trim()
}

/** Strip YAML front matter while keeping line numbers aligned. */
function stripFrontMatterLines(lines) {
  if (lines[0]?.trim() !== '---')
    return 0
  for (let i = 1; i < lines.length; i++) {
    if (lines[i].trim() === '---')
      return i + 1
  }
  return 0
}

/**
 * Extract all `tip-of-the-day` shortcodes from one Markdown document.
 * Throws an Error with file and line context on malformed or empty shortcodes.
 */
export function extractTipsFromMarkdown(markdown, relPosixPath, baseUrl = SITE_BASE_URL) {
  const normalized = markdown.replace(/\r\n/g, '\n')
  const pageTitle = extractFrontMatterTitle(normalized)
  const route = contentPathToRoute(relPosixPath)
  const lines = normalized.split('\n')
  const startLine = stripFrontMatterLines(lines)

  /** @type {Array<{ text: string, url: string, section: string, source: string }>} */
  const tips = []
  /** @type {Map<string, number>} */
  const usedSlugs = new Map()
  let currentHeading = pageTitle
  let currentAnchor = ''
  let fenceChar = ''
  let fenceLen = 0

  for (let i = startLine; i < lines.length; i++) {
    const line = lines[i]
    const fenceMatch = line.match(FENCE_RE)
    if (fenceMatch) {
      const marker = fenceMatch[1]
      if (!fenceChar) {
        fenceChar = marker[0]
        fenceLen = marker.length
        continue
      }
      if (marker[0] === fenceChar && marker.length >= fenceLen && line.trim() === marker) {
        fenceChar = ''
        fenceLen = 0
        continue
      }
    }
    if (fenceChar)
      continue

    const headingMatch = line.match(HEADING_RE)
    if (headingMatch) {
      const rawHeading = headingMatch[2].replace(/[ \t]+#+[ \t]*$/, '').trim()
      currentHeading = stripInlineMarkdown(rawHeading)
      const baseSlug = githubHeadingSlug(rawHeading)
      const count = usedSlugs.get(baseSlug) ?? 0
      usedSlugs.set(baseSlug, count + 1)
      currentAnchor = count === 0
        ? baseSlug
        : `${baseSlug}-${count}`
      continue
    }

    SHORTCODE_OPEN_RE.lastIndex = 0
    const openMatch = SHORTCODE_OPEN_RE.exec(line)
    if (!openMatch)
      continue

    const rawAttrs = openMatch[1] ?? ''
    if (rawAttrs !== '' && !/^[ \t]/.test(rawAttrs))
      continue
    const attrs = rawAttrs.trim()
    const explicitAnchorMatch = attrs.match(ANCHOR_ATTR_RE)
    const explicitAnchor = explicitAnchorMatch
      ? (explicitAnchorMatch[1] ?? explicitAnchorMatch[2] ?? '').trim()
      : ''

    const openLine = i + 1
    const bodyChunk = line.slice(openMatch.index + openMatch[0].length)
    let closeMatch = bodyChunk.match(SHORTCODE_CLOSE_RE)
    const bodyParts = []
    if (closeMatch) {
      bodyParts.push(bodyChunk.slice(0, closeMatch.index))
    }
    else {
      bodyParts.push(bodyChunk)
      let foundClose = false
      for (i = i + 1; i < lines.length; i++) {
        const nextLine = lines[i]
        closeMatch = nextLine.match(SHORTCODE_CLOSE_RE)
        if (closeMatch) {
          bodyParts.push(nextLine.slice(0, closeMatch.index))
          foundClose = true
          break
        }
        bodyParts.push(nextLine)
      }
      if (!foundClose)
        throw new Error(`${relPosixPath}:${openLine}: unclosed tip-of-the-day shortcode`)
    }

    const rawBody = bodyParts.join('\n').trim()
    if (!rawBody)
      throw new Error(`${relPosixPath}:${openLine}: tip-of-the-day shortcode cannot be empty`)
    if (/\n\s*\n/.test(rawBody))
      throw new Error(`${relPosixPath}:${openLine}: tip-of-the-day must be a single paragraph`)

    const text = rawBody.replace(/\s+/g, ' ').trim()
    const outsideCode = text.replace(CODE_SPAN_RE, '').replace(VALID_SHORTCUT_TOKEN_RE, '')
    if (outsideCode.includes('[[') || outsideCode.includes(']]'))
      throw new Error(`${relPosixPath}:${openLine}: invalid shortcut token in tip-of-the-day`)
    // The app renders the code spans and the shortcuts of a tip, and no other Markdown.
    if (/\*\*|\]\(/.test(text.replace(CODE_SPAN_RE, '')))
      throw new Error(`${relPosixPath}:${openLine}: tip-of-the-day renders no bold text and no link`)
    const anchor = explicitAnchor || currentAnchor
    const url = anchor
      ? `${baseUrl}${route}#${anchor}`
      : `${baseUrl}${route}`
    const section = currentHeading || pageTitle || route

    tips.push({
      text,
      url,
      section,
      source: `${relPosixPath}:${openLine}`,
    })
  }

  return tips
}

function walkMarkdownFiles(dir) {
  /** @type {string[]} */
  const out = []
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = join(dir, entry.name)
    if (entry.isDirectory())
      out.push(...walkMarkdownFiles(full))
    else if (entry.name.endsWith('.md'))
      out.push(full)
  }
  return out
}

/** Collect every tip across `contentDir` in deterministic file order. */
export function collectSiteTips(contentDir = DEFAULT_CONTENT_DIR, baseUrl = SITE_BASE_URL) {
  const files = walkMarkdownFiles(contentDir).sort((a, b) => a.localeCompare(b, 'en'))
  /** @type {Array<{ text: string, url: string, section: string, source: string }>} */
  const all = []
  for (const file of files) {
    const rel = relative(contentDir, file).replace(/\\/g, '/')
    const content = readFileSync(file, 'utf8')
    all.push(...extractTipsFromMarkdown(content, rel, baseUrl))
  }
  return all
}

/** Render the generated TypeScript module consumed by the frontend. */
export function renderTipsTypeScript(tips) {
  const entries = tips.map(tip => (
    `  {\n`
    + `    text: ${JSON.stringify(tip.text)},\n`
    + `    url: ${JSON.stringify(tip.url)},\n`
    + `    section: ${JSON.stringify(tip.section)},\n`
    + `  },`
  )).join('\n')

  return [
    '// Code generated by scripts/generate-tips.mjs from site/content/**/*.md. DO NOT EDIT.',
    '',
    'export interface SiteTip {',
    '  readonly text: string',
    '  readonly url: string',
    '  readonly section: string',
    '}',
    '',
    'export const SITE_TIPS: readonly SiteTip[] = [',
    entries,
    '] as const',
    '',
  ].join('\n')
}

if (import.meta.main) {
  const argv = process.argv.slice(2)
  let stagingDir = ''
  let outFile = ''
  let contentDir = DEFAULT_CONTENT_DIR

  for (let i = 0; i < argv.length; i++) {
    switch (argv[i]) {
      case '--staging':
        stagingDir = argv[++i] ?? ''
        break
      case '--out':
        outFile = argv[++i] ?? ''
        break
      case '--content-dir':
        contentDir = resolve(argv[++i] ?? '')
        break
      default:
        process.stderr.write(`generate-tips: unknown argument ${argv[i]}\n`)
        process.exit(2)
    }
  }

  const target = outFile
    ? resolve(outFile)
    : stagingDir
      ? resolve(stagingDir, GENERATED_REL_PATH)
      : resolve(ROOT, GENERATED_REL_PATH)

  const tips = collectSiteTips(contentDir)
  if (tips.length === 0) {
    process.stderr.write(`generate-tips: found 0 tip-of-the-day shortcodes in ${contentDir}\n`)
    process.exit(1)
  }

  mkdirSync(dirname(target), { recursive: true })
  writeFileSync(target, renderTipsTypeScript(tips), 'utf8')
}
