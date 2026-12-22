// The checks of the text of the documentation: the words that site/WRITING.md rejects, and the UI labels.
//
// A page that spells a label in another way than the app fails a reader twice: the search of the page does not find the
// label on the screen, and the reader stops trusting the other labels. No person sees such a difference in a review, so
// site-prose.test.mjs compares each bold label with the strings of frontend/src.

import { labelKey } from './ui-labels.mjs'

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

/**
 * The bold labels of one Markdown document that the app spells in another way. The app adds the ellipsis of some labels at
 * run time, so a label with the character "…" matches the same label without it. These phrases are not labels: a phrase
 * that the app shows in no spelling, a phrase that ends in a colon or a period (the lead-in of a list item), and a
 * phrase without a capital letter outside a menu path (an emphasized word).
 */
export function uiLabelErrors(markdown, rel, labels) {
  const text = blankMarkdownCode(markdown)
  const errors = []
  for (const match of text.matchAll(BOLD_RE)) {
    const parts = match[1].split('→').map(piece => piece.trim())
    for (const part of parts) {
      if (!part || /[:.?!]$/.test(part.replace(/\.{3}$/, '')))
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
