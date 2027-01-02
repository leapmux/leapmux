import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'
import { collectFiles, frontendRoot, posixRelative } from '~/test-support/sourceTree'
import { collectStyleFiles } from '~/test-support/styleFiles'

// Passive status, metadata, count, language, and category badges must use Oat
// UI's `<span class="badge" data-variant="...">` or `<span class="badge compact"
// data-variant="...">` instead of hand-rolling badge geometry in `.css.ts`.
//
// Bare `class="badge"` without `data-variant` (or `.outline`) paints Oat's solid
// `--primary` fill and breaks Warm Precision's teal restraint.

const srcRoot = join(frontendRoot, 'src')
const componentsRoot = join(srcRoot, 'components')

/**
 * Genuine non-Oat specialized controls whose CSS export name matches the badge /
 * pill pattern. Each entry must exist; remove an entry when the control retires.
 */
const ALLOWED_HAND_ROLLED_STYLES: ReadonlyMap<string, string> = new Map([
  ['components/chat/AttachmentStrip.css.ts: pill', 'interactive removable attachment chip with remove button'],
  ['components/computer/ComputerPane.css.ts: shortcutGrabPill', 'notice over the desktop picture with a Release button'],
  ['components/desktop/ceremonyPage.css.ts: hubPill', 'full-width desktop ceremony URL callout with icon'],
  ['components/review/DraftsTriggerPill.css.ts: countBadge', 'compact counter inside interactive toolbar trigger pill'],
  ['components/shell/LauncherContextBar.css.ts: dirPill', 'interactive directory picker chip button'],
])

const BADGE_EXPORT_RE = /export const (\w*(?:[Bb]adge|[Tt]ag|[Pp]ill))\s*=\s*style\(/g
const HAS_BG_RE = /\bbackground(?:Color)?\s*:/
const HAS_RADIUS_RE = /\bborderRadius\s*:/
const HAS_PADDING_RE = /\bpadding(?:Inline|Block|Left|Right|Top|Bottom)?\s*:/

/** Extract the balanced `style(...)` call starting at `openParenIdx`. */
function balancedCall(source: string, openParenIdx: number): string {
  let depth = 0
  for (let i = openParenIdx; i < source.length; i++) {
    const ch = source[i]
    if (ch === '(')
      depth++
    else if (ch === ')' && --depth === 0)
      return source.slice(openParenIdx, i + 1)
  }
  return source.slice(openParenIdx)
}

/**
 * Extract every JSX opening tag (`<tag ...>`) from TSX source, respecting
 * nested `{ ... }` expressions and quoted strings so `>` inside arrows or
 * expressions does not prematurely end the tag.
 */
function extractJsxOpeningTags(source: string): { line: number, text: string }[] {
  const tags: { line: number, text: string }[] = []
  let line = 1
  const n = source.length
  let i = 0
  while (i < n) {
    const ch = source[i]!
    if (ch === '\n') {
      line++
      i++
      continue
    }
    // Skip single-line and multi-line comments.
    if (ch === '/' && source[i + 1] === '/') {
      while (i < n && source[i] !== '\n') i++
      continue
    }
    if (ch === '/' && source[i + 1] === '*') {
      i += 2
      while (i < n && !(source[i] === '*' && source[i + 1] === '/')) {
        if (source[i] === '\n')
          line++
        i++
      }
      i += 2
      continue
    }
    if (ch === '<' && i + 1 < n && /[a-z]/.test(source[i + 1]!)) {
      const start = i
      const startLine = line
      let braceDepth = 0
      let quote: string | null = null
      i++
      while (i < n) {
        const c = source[i]!
        if (c === '\n')
          line++
        if (quote) {
          if (c === '\\') {
            i += 2
            continue
          }
          if (c === quote)
            quote = null
          i++
          continue
        }
        if (c === '"' || c === '\'' || c === '`') {
          quote = c
          i++
          continue
        }
        if (c === '{') {
          braceDepth++
          i++
          continue
        }
        if (c === '}') {
          if (braceDepth > 0)
            braceDepth--
          i++
          continue
        }
        if (c === '>' && braceDepth === 0) {
          i++
          tags.push({ line: startLine, text: source.slice(start, i) })
          break
        }
        i++
      }
      continue
    }
    i++
  }
  return tags
}

/**
 * Reports whether a JSX opening tag applies the Oat `badge` class token in its
 * `class=` attribute (string literal, template literal, or array literal).
 */
function hasOatBadgeClass(tagText: string): boolean {
  const classMatch = /\bclass\s*=\s*(?:"([^"]*)"|\{([\s\S]*?)\})/.exec(tagText)
  if (!classMatch)
    return false
  const raw = classMatch[1] ?? classMatch[2] ?? ''
  return /(?:^|[\s"'`])badge(?=$|[\s"'`])/.test(raw)
}

function hasBadgeOutlineClass(tagText: string): boolean {
  const classMatch = /\bclass\s*=\s*(?:"([^"]*)"|\{([\s\S]*?)\})/.exec(tagText)
  if (!classMatch)
    return false
  const raw = classMatch[1] ?? classMatch[2] ?? ''
  return /(?:^|[\s"'`])outline(?=$|[\s"'`])/.test(raw)
}

describe('badges use standard Oat UI classes', () => {
  it('bans hand-rolled passive badge/tag/pill styles in component .css.ts files', () => {
    const files = collectStyleFiles(componentsRoot)
    expect(files.length).toBeGreaterThan(0)

    const offenders: string[] = []
    const matchedAllowed = new Set<string>()

    for (const file of files) {
      const source = readFileSync(file, 'utf8')
      const rel = posixRelative(srcRoot, file)
      for (const match of source.matchAll(BADGE_EXPORT_RE)) {
        const name = match[1]!
        const callStart = match.index + match[0].length - 1
        const body = balancedCall(source, callStart)
        if (!HAS_BG_RE.test(body) || !HAS_RADIUS_RE.test(body) || !HAS_PADDING_RE.test(body))
          continue
        const key = `${rel}: ${name}`
        if (ALLOWED_HAND_ROLLED_STYLES.has(key)) {
          matchedAllowed.add(key)
          continue
        }
        offenders.push(key)
      }
    }

    expect(
      offenders,
      `Replace hand-rolled badge/tag CSS with Oat <span class="badge compact" data-variant="...">:\n  ${offenders.join('\n  ')}`,
    ).toEqual([])

    const staleAllowlist = [...ALLOWED_HAND_ROLLED_STYLES.keys()].filter(k => !matchedAllowed.has(k))
    expect(
      staleAllowlist,
      `Remove retired entries from ALLOWED_HAND_ROLLED_STYLES:\n  ${staleAllowlist.join('\n  ')}`,
    ).toEqual([])
  })

  it('requires data-variant (or .outline) on every Oat .badge element in component .tsx files', () => {
    const files = collectFiles(componentsRoot, {
      matches: name => name.endsWith('.tsx') && !name.endsWith('.test.tsx'),
    })
    expect(files.length).toBeGreaterThan(0)

    const offenders: string[] = []
    let checkedBadgeCount = 0

    for (const file of files) {
      const source = readFileSync(file, 'utf8')
      if (!source.includes('badge'))
        continue
      const rel = posixRelative(srcRoot, file)
      for (const tag of extractJsxOpeningTags(source)) {
        if (!hasOatBadgeClass(tag.text))
          continue
        checkedBadgeCount++
        if (/\bdata-variant\s*=/.test(tag.text) || hasBadgeOutlineClass(tag.text))
          continue
        offenders.push(`${rel}:${tag.line}: ${tag.text.replace(/\s+/g, ' ').slice(0, 120)}`)
      }
    }

    expect(checkedBadgeCount).toBeGreaterThan(20)
    expect(
      offenders,
      `Bare class="badge" without data-variant or .outline paints solid --primary teal:\n  ${offenders.join('\n  ')}`,
    ).toEqual([])
  })
})
