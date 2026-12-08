// Pure Layer 2 parser for `leapmux-browser-pick` fenced blocks inside human
// user messages. Keeps zero UI, Solid, or store imports so it complies with
// `chatPipelinePlugin` (`layer-imports`) and runs identically in premeasure
// and visible passes.

import {
  BROWSER_PICK_APPROXIMATE_NOTE,
  BROWSER_PICK_FENCE_INFO,
  BROWSER_PICK_INSTRUCTION_PREFIX,
} from '~/generated/contracts/browser-pick'
import { isReservedOfflineDocumentHost } from '~/lib/url'

export interface ParsedBrowserPick {
  tabId: string
  pageId: string
  pickId: string
  url: string
  role: string
  name: string
  ref: string
  locator: string
  elementPath: string
  source: string
  box: string
  styles: string
  errors: string[]
  outerHtml: string
  instruction: string
}

export type UserPickSegment
  = | { kind: 'markdown', text: string }
    | { kind: 'pick', pick: ParsedBrowserPick }

export interface PickDisplayUrl {
  host: string
  path: string
}

export interface PickSourceLocation {
  /** Local file target with optional `:line[:col]` for `MarkdownLocalLinkProvider`. */
  fileRef: string
  /** Remaining component / framework / approximate suffix after `fileRef`. */
  suffix: string
}

function openingPickFenceLength(line: string): number {
  let count = 0
  while (count < line.length && line[count] === '`')
    count++
  if (count < 3)
    return 0
  const rest = line.slice(count)
  if (!rest.startsWith(BROWSER_PICK_FENCE_INFO))
    return 0
  for (let i = BROWSER_PICK_FENCE_INFO.length; i < rest.length; i++) {
    const ch = rest[i]
    if (ch !== ' ' && ch !== '\t')
      return 0
  }
  return count
}

function parseOuterFenceOpen(line: string): { char: '`' | '~', len: number } | null {
  let pos = 0
  while (pos < line.length && pos < 3 && line[pos] === ' ')
    pos++
  const char = line[pos]
  if (char !== '`' && char !== '~')
    return null
  let len = 0
  while (pos + len < line.length && line[pos + len] === char)
    len++
  if (len < 3)
    return null
  const info = line.slice(pos + len)
  // CommonMark: backtick fence info strings cannot contain backticks.
  if (char === '`' && info.includes('`'))
    return null
  return { char, len }
}

function isOuterFenceClose(line: string, char: '`' | '~', minLen: number): boolean {
  let pos = 0
  while (pos < line.length && pos < 3 && line[pos] === ' ')
    pos++
  let count = 0
  while (pos + count < line.length && line[pos + count] === char)
    count++
  if (count < minLen)
    return false
  for (let i = pos + count; i < line.length; i++) {
    const ch = line[i]
    if (ch !== ' ' && ch !== '\t')
      return false
  }
  return true
}

function closingFenceLength(line: string): number {
  let count = 0
  while (count < line.length && line[count] === '`')
    count++
  if (count < 3)
    return 0
  for (let i = count; i < line.length; i++) {
    const ch = line[i]
    if (ch !== ' ' && ch !== '\t')
      return 0
  }
  return count
}

const SIMPLE_GO_ESCAPES: ReadonlyMap<string, string> = new Map([
  ['a', '\u0007'],
  ['b', '\b'],
  ['f', '\f'],
  ['n', '\n'],
  ['r', '\r'],
  ['t', '\t'],
  ['v', '\v'],
  ['\\', '\\'],
  ['"', '"'],
])

function parseHexCodePoint(raw: string, start: number, len: number): number | null {
  if (start + len > raw.length)
    return null
  const slice = raw.slice(start, start + len)
  if (!/^[0-9a-f]+$/i.test(slice))
    return null
  const code = Number.parseInt(slice, 16)
  return code <= 0x10FFFF
    ? code
    : null
}

function unescapeGoQuoted(raw: string): string {
  let out = ''
  for (let i = 0; i < raw.length; i++) {
    if (raw[i] === '\\' && i + 1 < raw.length) {
      const next = raw[i + 1]!
      const simple = SIMPLE_GO_ESCAPES.get(next)
      if (simple !== undefined) {
        out += simple
        i++
        continue
      }
      if (next === 'x' || next === 'u' || next === 'U') {
        const digits = next === 'x'
          ? 2
          : next === 'u'
            ? 4
            : 8
        const code = parseHexCodePoint(raw, i + 2, digits)
        if (code !== null) {
          out += String.fromCodePoint(code)
          i += 1 + digits
          continue
        }
      }
    }
    out += raw[i]
  }
  return out
}

function parseHeaderLine(line: string): { tabId: string, pageId: string, pickId: string, url: string } | null {
  if (!line.startsWith('tab: '))
    return null
  const pageIdx = line.indexOf(' page: ', 5)
  if (pageIdx < 0)
    return null
  const tabId = line.slice(5, pageIdx).trim()
  const afterPage = pageIdx + ' page: '.length
  const urlIdx = line.indexOf(' url: ', afterPage)
  if (urlIdx < 0)
    return null
  const beforeUrl = line.slice(afterPage, urlIdx)
  const pickIdx = beforeUrl.indexOf(' pick: ')
  const pageId = (pickIdx >= 0
    ? beforeUrl.slice(0, pickIdx)
    : beforeUrl).trim()
  const pickId = pickIdx >= 0
    ? beforeUrl.slice(pickIdx + ' pick: '.length).trim()
    : ''
  const url = line.slice(urlIdx + ' url: '.length).trim()
  if (!tabId)
    return null
  return { tabId, pageId, pickId, url }
}

function parseElementLine(line: string): { role: string, name: string, ref: string } | null {
  if (!line.startsWith('element: '))
    return null
  const rest = line.slice('element: '.length)
  const refIdx = rest.lastIndexOf(' ref=')
  if (refIdx < 0)
    return null
  const ref = rest.slice(refIdx + ' ref='.length).trim()
  if (!ref)
    return null
  const head = rest.slice(0, refIdx).trim()
  const firstQuote = head.indexOf('"')
  if (firstQuote < 0)
    return { role: head, name: '', ref }
  const lastQuote = head.lastIndexOf('"')
  if (lastQuote <= firstQuote)
    return { role: head, name: '', ref }
  const role = head.slice(0, firstQuote).trim()
  const name = unescapeGoQuoted(head.slice(firstQuote + 1, lastQuote))
  return { role, name, ref }
}

function parsePickBody(bodyLines: string[], instruction: string): ParsedBrowserPick | null {
  if (bodyLines.length < 2)
    return null
  const header = parseHeaderLine(bodyLines[0] ?? '')
  if (!header)
    return null
  const element = parseElementLine(bodyLines[1] ?? '')
  if (!element)
    return null

  let locator = ''
  let elementPath = ''
  let source = ''
  let box = ''
  let styles = ''
  const errors: string[] = []
  let outerHtml = ''

  for (let i = 2; i < bodyLines.length; i++) {
    const line = bodyLines[i] ?? ''
    if (line.startsWith('html: ')) {
      outerHtml = [
        line.slice('html: '.length),
        ...bodyLines.slice(i + 1),
      ].join('\n')
      break
    }
    if (line.startsWith('locator: '))
      locator = line.slice('locator: '.length)
    else if (line.startsWith('path: '))
      elementPath = line.slice('path: '.length)
    else if (line.startsWith('source: '))
      source = line.slice('source: '.length)
    else if (line.startsWith('box: '))
      box = line.slice('box: '.length)
    else if (line.startsWith('styles: '))
      styles = line.slice('styles: '.length)
    else if (line.startsWith('errors: '))
      errors.push(line.slice('errors: '.length))
  }

  return {
    tabId: header.tabId,
    pageId: header.pageId,
    pickId: header.pickId,
    url: header.url,
    role: element.role,
    name: element.name,
    ref: element.ref,
    locator,
    elementPath,
    source,
    box,
    styles,
    errors,
    outerHtml,
    instruction,
  }
}

/**
 * Split a human user's message into alternating markdown prose segments and
 * structured `leapmux-browser-pick` blocks. Malformed or unclosed fences stay
 * in markdown segments untouched so text is never dropped.
 */
export function parseUserBrowserPickSegments(text: string): UserPickSegment[] {
  if (!text.includes(BROWSER_PICK_FENCE_INFO)) {
    return text.trim().length > 0
      ? [
          { kind: 'markdown', text },
        ]
      : []
  }

  const lines = text.replace(/\r\n?/g, '\n').split('\n')
  const segments: UserPickSegment[] = []
  let proseLines: string[] = []

  const flushProse = () => {
    const joined = proseLines.join('\n').trim()
    proseLines = []
    if (joined.length > 0)
      segments.push({ kind: 'markdown', text: joined })
  }

  // Precompute closing-fence lengths and the longest closing fence strictly
  // after each line in one O(n) pass so unclosed opening fences never trigger
  // quadratic rescans.
  const closingLen = new Int32Array(lines.length)
  const maxClosingAfter = new Int32Array(lines.length)
  let maxSoFar = 0
  for (let k = lines.length - 1; k >= 0; k--) {
    maxClosingAfter[k] = maxSoFar
    const len = closingFenceLength(lines[k] ?? '')
    closingLen[k] = len
    if (len > maxSoFar)
      maxSoFar = len
  }

  let outerFence: { char: '`' | '~', len: number } | null = null
  let i = 0
  while (i < lines.length) {
    const line = lines[i] ?? ''
    if (outerFence !== null) {
      proseLines.push(line)
      if (isOuterFenceClose(line, outerFence.char, outerFence.len))
        outerFence = null
      i++
      continue
    }

    const fenceLen = openingPickFenceLength(line)
    if (fenceLen === 0) {
      const opened = parseOuterFenceOpen(line)
      if (opened)
        outerFence = opened
      proseLines.push(line)
      i++
      continue
    }

    if (maxClosingAfter[i]! < fenceLen) {
      proseLines.push(line)
      i++
      continue
    }

    let closeIdx = i + 1
    while (closingLen[closeIdx]! < fenceLen)
      closeIdx++

    let nextIdx = closeIdx + 1
    let instruction = ''
    const afterClose = lines[nextIdx]
    if (afterClose !== undefined && afterClose.startsWith(BROWSER_PICK_INSTRUCTION_PREFIX)) {
      instruction = afterClose
      nextIdx++
    }

    const parsed = parsePickBody(lines.slice(i + 1, closeIdx), instruction)
    if (!parsed) {
      for (let k = i; k < nextIdx; k++)
        proseLines.push(lines[k] ?? '')
      i = nextIdx
      continue
    }

    flushProse()
    segments.push({ kind: 'pick', pick: parsed })
    i = nextIdx
  }

  flushProse()
  return segments
}

/**
 * Format a picked element's role and accessible name consistently for both the
 * Browser pick popover and the chat `BrowserPickCard` (e.g. `button "Save"`).
 */
export function formatPickElementLabel(role: string, name: string): string {
  const cleanRole = role.trim() || 'element'
  const cleanName = name.trim()
  return cleanName
    ? `${cleanRole} "${cleanName}"`
    : cleanRole
}

/**
 * Sanitize a picked page URL for compact display: keeps only http(s) host and
 * pathname, dropping credentials, query strings, fragments, and reserved
 * synthetic offline document hosts.
 */
export function sanitizePickUrlForDisplay(rawUrl: string): PickDisplayUrl | null {
  const trimmed = rawUrl.trim()
  if (!trimmed)
    return null
  try {
    const parsed = new URL(trimmed)
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:')
      return null
    if (isReservedOfflineDocumentHost(parsed.hostname))
      return null
    const host = parsed.host
    if (!host)
      return null
    const path = parsed.pathname && parsed.pathname !== '/'
      ? parsed.pathname
      : ''
    return { host, path }
  }
  catch {
    return null
  }
}

/**
 * Split a `source:` line formatted by `sourceLine` (`<file>[:line[:col]][ Component][ (framework)][ (approximate: ...)]`)
 * into the clickable local file reference and its trailing metadata suffix.
 */
export function parsePickSourceLocation(sourceLine: string): PickSourceLocation | null {
  const trimmed = sourceLine.trim()
  if (!trimmed)
    return null
  // Match `<file>:<line>[:<col>]` at a token boundary without backtracking.
  const firstMatch = /:\d+(?::\d+)?(?=\s|$)/.exec(trimmed)
  if (firstMatch && firstMatch.index > 0) {
    const endIdx = firstMatch.index + firstMatch[0].length
    const fileRef = trimmed.slice(0, endIdx).trim()
    const suffix = trimmed.slice(endIdx).trim()
    return fileRef
      ? { fileRef, suffix }
      : null
  }
  // No `:line[:col]` suffix: peel trailing parenthesized metadata (`(framework)`
  // and/or `(approximate: ...)`) from the right so spaces in directory or file
  // names stay intact.
  let head = trimmed
  const parenParts: string[] = []
  if (head.endsWith(BROWSER_PICK_APPROXIMATE_NOTE)) {
    parenParts.unshift(BROWSER_PICK_APPROXIMATE_NOTE.trim())
    head = head.slice(0, -BROWSER_PICK_APPROXIMATE_NOTE.length).trimEnd()
  }
  while (true) {
    const parenMatch = / \([^()]+\)$/.exec(head)
    if (!parenMatch || parenMatch.index <= 0)
      break
    parenParts.unshift(parenMatch[0].trim())
    head = head.slice(0, parenMatch.index).trimEnd()
  }

  // If a component token follows the file extension after the last path
  // separator (e.g. `src/My Components/App.tsx SaveBar`), split there without
  // truncating spaces inside directory or file names.
  let component = ''
  const lastSep = Math.max(head.lastIndexOf('/'), head.lastIndexOf('\\'))
  const tail = head.slice(lastSep + 1)
  const extBoundary = /\.[a-z0-9]+ /i.exec(tail)
  if (extBoundary) {
    const splitAt = lastSep + 1 + extBoundary.index + extBoundary[0].length - 1
    component = head.slice(splitAt + 1).trim()
    head = head.slice(0, splitAt)
  }

  const suffixParts = component
    ? [component, ...parenParts]
    : parenParts
  return {
    fileRef: head,
    suffix: suffixParts.join(' '),
  }
}
