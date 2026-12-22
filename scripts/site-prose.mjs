// The checks of the text of the documentation: the words that site/WRITING.md rejects, and the UI labels.
//
// A page that spells a label in another way than the app fails a reader twice: the search of the page does not find the
// label on the screen, and the reader stops trusting the other labels. No person sees such a difference in a review, so
// site-prose.test.mjs compares each bold label with the strings of frontend/src.

import { readdirSync, readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { join } from 'node:path'

const require = createRequire(new URL('../frontend/package.json', import.meta.url))
const ts = require('typescript')

const FENCE_RE = /^\s{0,3}(`{3,}|~{3,})/
const CODE_SPAN_RE = /(`+)(?:(?!\1)[\s\S])+?\1/g
const BOLD_RE = /\*\*([^*\n]+)\*\*/g
const LINK_TARGET_RE = /\]\([^)]*\)/g

/** Words that the documentation does not use, and what to write in their place (site/WRITING.md, "Words"). */
export const REJECTED_WORDS = [
  { pattern: /\b(?:Solo Desktop|Desktop Solo)\b/, instead: '"LeapMux Desktop in solo mode"' },
  { pattern: /\bSolo Daemon\b/, instead: '"solo mode", or `leapmux up`' },
  { pattern: /\btab kinds?\b/i, instead: '"tab type"' },
  { pattern: /\bcontrol (?:banner|request)s?\b/i, instead: '"approval prompt" or "question"' },
  { pattern: /\b(?:managed|spawned) tabs?\b/i, instead: '"a tab in LeapMux"' },
  { pattern: /\bplaybooks?\b/i, instead: '"instructions", or what the text holds' },
  { pattern: /\bzero[- ]knowledge\b/i, instead: 'what the Hub can and cannot see' },
  { pattern: /\bconfiguration files?\b/i, instead: '"config file"' },
  { pattern: /\bsidecar\b/i, instead: '"LeapMux Desktop", or "the local service"' },
]

/** Replace the code of a Markdown document with spaces, so that offsets and line numbers stay. */
export function blankMarkdownCode(markdown) {
  const blank = text => text.replace(/[^\n]/g, ' ')
  let fence = null
  const unfenced = markdown.replace(/\r\n/g, '\n').split('\n').map((line) => {
    const marker = line.match(FENCE_RE)?.[1]
    if (!fence) {
      if (!marker)
        return line
      fence = marker
      return blank(line)
    }
    if (marker && marker[0] === fence[0] && marker.length >= fence.length && line.trim() === marker)
      fence = null
    return blank(line)
  }).join('\n')
  return unfenced.replace(CODE_SPAN_RE, blank)
}

function lineOf(text, offset) {
  return text.slice(0, offset).split('\n').length
}

/** The rejected words of one Markdown document, outside code. */
export function rejectedWordErrors(markdown, rel) {
  const text = blankMarkdownCode(markdown).replace(LINK_TARGET_RE, target => ' '.repeat(target.length))
  const errors = []
  for (const { pattern, instead } of REJECTED_WORDS) {
    for (const match of text.matchAll(new RegExp(pattern.source, `${pattern.flags}g`)))
      errors.push(`${rel}:${lineOf(text, match.index)}: write ${instead}, not ${JSON.stringify(match[0])}`)
  }
  return errors
}

/** One spelling for the labels that differ only in letter case, in the ellipsis, or in the kind of apostrophe. */
export function labelKey(label) {
  return label
    .replace(/\.{3}/g, '…')
    .replace(/[‘’]/g, '\'')
    .replace(/\s+/g, ' ')
    .trim()
    .toLowerCase()
    .replace(/\s*…$/, '')
}

/**
 * The strings that one source file can show: its string literals, its JSX text, and the fixed parts of its template
 * literals. The TypeScript parser reads the file, because an apostrophe or a backtick in a comment shifts the matches of
 * a regular expression, and the labels after it disappear.
 */
export function visibleStrings(source) {
  const strings = []
  const add = (raw) => {
    const text = raw.replace(/\s+/g, ' ').trim()
    if (/^[A-Z+]/.test(text) && text.length <= 80)
      strings.push(text)
  }
  const visit = (node) => {
    if (ts.isStringLiteralLike(node) || ts.isJsxText(node))
      add(node.text)
    else if (ts.isTemplateHead(node))
      add(node.text)
    ts.forEachChild(node, visit)
  }
  visit(ts.createSourceFile('source.tsx', source, ts.ScriptTarget.Latest, false, ts.ScriptKind.TSX))
  return strings
}

/** Collect the strings of the app below `dir`, by their key. Tests and generated files show nothing to a user. */
export function collectUiLabels(dir) {
  /** @type {Map<string, Set<string>>} */
  const labels = new Map()
  const walk = (current) => {
    for (const entry of readdirSync(current, { withFileTypes: true })) {
      const path = join(current, entry.name)
      if (entry.isDirectory()) {
        if (entry.name !== 'generated')
          walk(path)
        continue
      }
      if (!/\.tsx?$/.test(entry.name) || /\.(?:test|spec|css)\.tsx?$/.test(entry.name))
        continue
      for (const text of visibleStrings(readFileSync(path, 'utf8'))) {
        const key = labelKey(text)
        if (!labels.has(key))
          labels.set(key, new Set())
        labels.get(key).add(text)
      }
    }
  }
  walk(dir)
  return labels
}

/**
 * The bold labels of one Markdown document that the app spells in another way. The app adds the ellipsis of some labels at
 * run time, so a label with the character "…" matches the same label without it. These phrases are not labels: a phrase
 * that the app shows in no spelling, a phrase that ends in a colon or a period (the lead-in of a list item), and a
 * phrase without a capital letter outside a menu path (an emphasized word).
 */
export function uiLabelErrors(markdown, rel, labels, allowed = new Set()) {
  const text = blankMarkdownCode(markdown)
  const errors = []
  for (const match of text.matchAll(BOLD_RE)) {
    const parts = match[1].split('→').map(piece => piece.trim())
    for (const part of parts) {
      if (!part || /[:.?!]$/.test(part.replace(/\.{3}$/, '')) || allowed.has(part))
        continue
      if (parts.length === 1 && part === part.toLowerCase())
        continue
      const spellings = labels.get(labelKey(part))
      const withoutEllipsis = part.replace(/…$/, '')
      if (!spellings || [...spellings].some(label => label.replace(/…$/, '') === withoutEllipsis))
        continue
      const shown = [...spellings].sort().map(label => `**${label}**`).join(' or ')
      errors.push(`${rel}:${lineOf(text, match.index)}: the app shows ${shown}, not **${part}**`)
    }
  }
  return errors
}
