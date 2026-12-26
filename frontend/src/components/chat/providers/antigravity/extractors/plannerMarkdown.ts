/**
 * Preprocesses Antigravity CLI planner Markdown into standard inline Markdown.
 * Mirrors backend/internal/worker/agent/providers/antigravity/planner_markdown.go
 * byte-for-byte; both implementations share testdata/antigravity_planner_markdown_conformance.json.
 */

import { hasAsciiControlChar } from '~/lib/linkFragments'

interface CodeBlock {
  text: string
  isCode: boolean
}

interface ProseToken {
  text: string
  isProtected: boolean
}

interface LogicalLine {
  tokens: ProseToken[]
  ending: string
}

type LinePiece
  = | { kind: 'protected', text: string }
    | { kind: 'text', text: string }
    | { kind: 'marker' }

interface CustomTagSpec {
  name: string
  caseInsensitive: boolean
  requireSpaceAfterName: boolean
  format: (attrs: Map<string, string>) => string | null
}

const FAST_PATH_TRIGGER_RE = /<|[cC][cC][iI]:|[cC][oO][nN][vV][eE][rR][sS][aA][tT][iI][oO][nN]:\/\//

const PLUGIN_ID_VALID_RE = /^[A-Za-z0-9_.@:/ -]{1,256}$/
const PLUGIN_ID_MARKETPLACE_RE = /^(?:-?[0-9]+|[^/ \t\r\n]+\/[^/ \t\r\n]+\/[^/ \t\r\n]+)$/
const AUTOMATION_SEGMENT_RE = /^[A-Za-z0-9_.-]+$/
const AGENT_EMBED_SRC_RE = /^file:\/\/\/[^"<>?#]+\.html$/i
const AGENT_EMBED_UNC_RE = /^file:\/\/\/(?:[/\\]|%2f|%5c)/i
const PERCENT_ENCODED_CONTROL_RE = /%(?:[01][0-9a-f]|7f)/i

const MARKDOWN_ESCAPE_RE = /[\\`*_[\]<>~|#&]/g
const BLANK_LINE_AT_RE = /\r?\n[ \t]*\r?\n/y
const CCI_LINE_SUFFIX_RE = /:([0-9]+)(:[0-9]+)?(?:-([0-9]+)(:[0-9]+)?)?$/

const CCI_REF_DEF_RE = /^([ ]{0,3}\[[^\]\r\n]+\]:[ \t]*)(?:<[cC][cC][iI]:[0-9]+:\/\/([fF][iI][lL][eE]:\/\/\/[^<>\r\n]+)>|[cC][cC][iI]:[0-9]+:\/\/([fF][iI][lL][eE]:\/\/\/[^<> \t\r\n]+))/gm
const CCI_AUTOLINK_RE = /<([cC][cC][iI]:[0-9]+:\/\/)([fF][iI][lL][eE]:\/\/\/[^<> \t\r\n]+)>/g
const CONVERSATION_AUTOLINK_RE = /<[cC][oO][nN][vV][eE][rR][sS][aA][tT][iI][oO][nN]:\/\/([A-Za-z0-9._-]+)>/g

const GOAL_MARKER_RE = /<!--[ \t]*(?:GOAL_COMPLETE|GOAL_CANCELLED)[ \t]*-->/g
const HORIZONTAL_SPACE_ONLY_RE = /^[ \t]*$/

const CUSTOM_TAG_SPECS: readonly CustomTagSpec[] = [
  {
    name: 'plugin-card',
    caseInsensitive: false,
    requireSpaceAfterName: true,
    format: attrs => formatPluginCard(attrs.get('catalog-id') ?? ''),
  },
  {
    name: 'credential-card',
    caseInsensitive: false,
    requireSpaceAfterName: true,
    format: formatCredentialCard,
  },
  {
    name: 'automation-card',
    caseInsensitive: true,
    requireSpaceAfterName: false,
    format: formatAutomationCard,
  },
  {
    name: 'agent-embed',
    caseInsensitive: true,
    requireSpaceAfterName: false,
    format: formatAgentEmbed,
  },
]

function isAsciiSpace(code: number): boolean {
  return code === 0x20 || code === 0x09 || code === 0x0D || code === 0x0A
}

function isAsciiAlpha(code: number): boolean {
  return (code >= 0x41 && code <= 0x5A) || (code >= 0x61 && code <= 0x7A)
}

function isAsciiDigit(code: number): boolean {
  return code >= 0x30 && code <= 0x39
}

function isAsciiAttrNameChar(code: number): boolean {
  return isAsciiAlpha(code) || isAsciiDigit(code) || code === 0x5F || code === 0x2D
}

function isAsciiPunct(code: number): boolean {
  return (code >= 0x21 && code <= 0x2F)
    || (code >= 0x3A && code <= 0x40)
    || (code >= 0x5B && code <= 0x60)
    || (code >= 0x7B && code <= 0x7E)
}

function toAsciiLower(value: string): string {
  let out = ''
  let last = 0
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i)
    if (code >= 0x41 && code <= 0x5A) {
      out += value.slice(last, i) + String.fromCharCode(code + 32)
      last = i + 1
    }
  }
  return last === 0
    ? value
    : out + value.slice(last)
}

function hasAsciiPrefixFold(text: string, pos: number, lowerPrefix: string): boolean {
  if (pos + lowerPrefix.length > text.length)
    return false
  for (let i = 0; i < lowerPrefix.length; i++) {
    let code = text.charCodeAt(pos + i)
    if (code >= 0x41 && code <= 0x5A)
      code += 32
    if (code !== lowerPrefix.charCodeAt(i))
      return false
  }
  return true
}

function containsAsciiFolded(haystack: string, lowerNeedle: string): boolean {
  if (lowerNeedle.length === 0)
    return true
  const limit = haystack.length - lowerNeedle.length
  const first = lowerNeedle.charCodeAt(0)
  for (let i = 0; i <= limit; i++) {
    let code = haystack.charCodeAt(i)
    if (code >= 0x41 && code <= 0x5A)
      code += 32
    if (code === first && hasAsciiPrefixFold(haystack, i, lowerNeedle))
      return true
  }
  return false
}

function trimAsciiSpace(value: string): string {
  let start = 0
  let end = value.length
  while (start < end && isAsciiSpace(value.charCodeAt(start)))
    start++
  while (end > start && isAsciiSpace(value.charCodeAt(end - 1)))
    end--
  return value.slice(start, end)
}

function normalizeAttrText(value: string): string {
  let out = ''
  let pendingSpace = false
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i)
    if (code <= 0x20 || code === 0x7F) {
      if (out.length > 0)
        pendingSpace = true
      continue
    }
    if (pendingSpace) {
      out += ' '
      pendingSpace = false
    }
    out += value[i]
  }
  return out
}

function escapeMarkdownText(value: string): string {
  return normalizeAttrText(value).replace(MARKDOWN_ESCAPE_RE, '\\$&')
}

function inlineCodeSpan(value: string): string {
  const norm = normalizeAttrText(value)
  let maxRun = 0
  let run = 0
  for (let i = 0; i < norm.length; i++) {
    if (norm.charCodeAt(i) === 0x60) {
      run++
      if (run > maxRun)
        maxRun = run
    }
    else {
      run = 0
    }
  }
  const fence = '`'.repeat(maxRun + 1)
  return norm.startsWith('`') || norm.endsWith('`')
    ? `${fence} ${norm} ${fence}`
    : `${fence}${norm}${fence}`
}

function encodeMarkdownLinkDest(uri: string): string {
  let out = ''
  let last = 0
  for (let i = 0; i < uri.length; i++) {
    let encoded: string | null = null
    switch (uri.charCodeAt(i)) {
      case 0x20:
        encoded = '%20'
        break
      case 0x26:
        encoded = '%26'
        break
      case 0x28:
        encoded = '%28'
        break
      case 0x29:
        encoded = '%29'
        break
      case 0x3C:
        encoded = '%3C'
        break
      case 0x3E:
        encoded = '%3E'
        break
      case 0x5C:
        encoded = '%5C'
        break
      default:
        break
    }
    if (encoded !== null) {
      out += uri.slice(last, i) + encoded
      last = i + 1
    }
  }
  return last === 0
    ? uri
    : out + uri.slice(last)
}

function safeDecodePathSegment(segment: string): string {
  try {
    return decodeURIComponent(segment)
  }
  catch {
    return segment
  }
}

function isDriveRelativeFileUri(src: string): boolean {
  const prefixLen = 'file:///'.length
  if (src.length <= prefixLen + 1 || !isAsciiAlpha(src.charCodeAt(prefixLen)))
    return false
  let afterColon: number
  if (src.charCodeAt(prefixLen + 1) === 0x3A)
    afterColon = prefixLen + 2
  else if (hasAsciiPrefixFold(src, prefixLen + 1, '%3a'))
    afterColon = prefixLen + 4
  else
    return false
  if (afterColon >= src.length)
    return true
  const next = src.charCodeAt(afterColon)
  if (next === 0x2F || next === 0x5C)
    return false
  return !hasAsciiPrefixFold(src, afterColon, '%2f') && !hasAsciiPrefixFold(src, afterColon, '%5c')
}

function shortConversationId(id: string): string {
  return id.slice(0, 8)
}

function matchesTagNameAt(text: string, pos: number, tagName: string, caseInsensitive: boolean): boolean {
  if (pos + tagName.length > text.length)
    return false
  return caseInsensitive
    ? hasAsciiPrefixFold(text, pos, tagName)
    : text.slice(pos, pos + tagName.length) === tagName
}

function matchTrailingCloseTag(text: string, pos: number, tagName: string, caseInsensitive: boolean): number {
  let cur = pos
  const len = text.length
  while (cur < len && isAsciiSpace(text.charCodeAt(cur)))
    cur++
  if (cur + 2 + tagName.length > len || text.charCodeAt(cur) !== 0x3C || text.charCodeAt(cur + 1) !== 0x2F)
    return -1
  cur += 2
  if (!matchesTagNameAt(text, cur, tagName, caseInsensitive))
    return -1
  cur += tagName.length
  while (cur < len && isAsciiSpace(text.charCodeAt(cur)))
    cur++
  if (cur >= len || text.charCodeAt(cur) !== 0x3E)
    return -1
  return cur + 1
}

interface ParsedCustomTag {
  attrs: Map<string, string>
  end: number
  malformed: boolean
}

/**
 * Parses an opening custom tag with quote-aware attributes and its closing delimiter
 * (`/>` or `>[ \t\r\n]*</tagName[ \t\r\n]*>`), flagging self-closing tags followed
 * by a redundant closing tag as malformed.
 */
function parseCustomTag(text: string, pos: number, spec: CustomTagSpec): ParsedCustomTag | null {
  if (text.charCodeAt(pos) !== 0x3C)
    return null
  const nameStart = pos + 1
  if (!matchesTagNameAt(text, nameStart, spec.name, spec.caseInsensitive))
    return null

  const len = text.length
  let cur = nameStart + spec.name.length
  const hasLeadingSpace = cur < len && isAsciiSpace(text.charCodeAt(cur))
  if (spec.requireSpaceAfterName && !hasLeadingSpace)
    return null
  if (!hasLeadingSpace) {
    const isClose = (cur < len && text.charCodeAt(cur) === 0x3E)
      || (cur + 1 < len && text.charCodeAt(cur) === 0x2F && text.charCodeAt(cur + 1) === 0x3E)
    if (!isClose)
      return null
  }

  const attrs = new Map<string, string>()
  let selfClosing = false
  let closed = false

  while (cur < len) {
    while (cur < len && isAsciiSpace(text.charCodeAt(cur)))
      cur++
    if (cur >= len)
      return null

    const ch = text.charCodeAt(cur)
    if (ch === 0x3E) {
      cur++
      closed = true
      break
    }
    if (ch === 0x2F && cur + 1 < len && text.charCodeAt(cur + 1) === 0x3E) {
      cur += 2
      selfClosing = true
      closed = true
      break
    }

    if (!isAsciiAlpha(ch))
      return null
    const attrNameStart = cur
    cur++
    while (cur < len && isAsciiAttrNameChar(text.charCodeAt(cur)))
      cur++
    const name = text.slice(attrNameStart, cur)

    const wsStart = cur
    while (cur < len && isAsciiSpace(text.charCodeAt(cur)))
      cur++
    const consumedWs = cur > wsStart

    const hasValue = cur < len && text.charCodeAt(cur) === 0x3D
    if (hasValue) {
      cur++
      while (cur < len && isAsciiSpace(text.charCodeAt(cur)))
        cur++
      if (cur >= len)
        return null
      const quote = text.charCodeAt(cur)
      if (quote !== 0x22 && quote !== 0x27)
        return null
      cur++
      const valStart = cur
      while (cur < len && text.charCodeAt(cur) !== quote)
        cur++
      if (cur >= len)
        return null
      const val = text.slice(valStart, cur)
      cur++
      const key = spec.caseInsensitive
        ? toAsciiLower(name)
        : name
      if (!attrs.has(key))
        attrs.set(key, val)
    }

    if (cur >= len)
      return null
    const next = text.charCodeAt(cur)
    const spaceOK = (hasValue && isAsciiSpace(next)) || (!hasValue && consumedWs)
    if (!spaceOK && next !== 0x3E && !(next === 0x2F && cur + 1 < len && text.charCodeAt(cur + 1) === 0x3E))
      return null
  }

  if (!closed)
    return null

  if (selfClosing) {
    const closeEnd = matchTrailingCloseTag(text, cur, spec.name, spec.caseInsensitive)
    if (closeEnd !== -1)
      return { attrs, end: closeEnd, malformed: true }
    return { attrs, end: cur, malformed: false }
  }

  const closeEnd = matchTrailingCloseTag(text, cur, spec.name, spec.caseInsensitive)
  if (closeEnd === -1)
    return null
  return { attrs, end: closeEnd, malformed: false }
}

function leadingColumns(line: string): { cols: number, byteIdx: number } {
  let cols = 0
  let byteIdx = 0
  while (byteIdx < line.length) {
    const code = line.charCodeAt(byteIdx)
    if (code === 0x20) {
      cols++
      byteIdx++
    }
    else if (code === 0x09) {
      cols += 4 - (cols % 4)
      byteIdx++
    }
    else {
      break
    }
  }
  return { cols, byteIdx }
}

function stripColumns(line: string, targetCols: number): string {
  let cols = 0
  let i = 0
  while (i < line.length && cols < targetCols) {
    const code = line.charCodeAt(i)
    if (code === 0x20) {
      cols++
      i++
    }
    else if (code === 0x09) {
      cols += 4 - (cols % 4)
      i++
    }
    else {
      return line.slice(i)
    }
  }
  return line.slice(i)
}

function stripBlockquotePrefix(line: string): { depth: number, rest: string } {
  let depth = 0
  let cur = line
  while (true) {
    let i = 0
    while (i < cur.length && i < 3 && cur.charCodeAt(i) === 0x20)
      i++
    if (i < cur.length && cur.charCodeAt(i) === 0x3E) {
      depth++
      i++
      if (i < cur.length && cur.charCodeAt(i) === 0x20)
        i++
      cur = cur.slice(i)
      continue
    }
    return { depth, rest: cur }
  }
}

function parseListMarker(rest: string, baseCols: number): { contentCol: number, remainder: string } | null {
  const { cols: leadCols, byteIdx: idx } = leadingColumns(rest)
  if (leadCols - baseCols > 3 || idx >= rest.length)
    return null
  const first = rest.charCodeAt(idx)
  let markerEnd: number
  if (first === 0x2D || first === 0x2B || first === 0x2A) {
    markerEnd = idx + 1
  }
  else {
    if (!isAsciiDigit(first))
      return null
    let digitsEnd = idx
    while (digitsEnd < rest.length && isAsciiDigit(rest.charCodeAt(digitsEnd)) && digitsEnd - idx < 9)
      digitsEnd++
    if (digitsEnd >= rest.length)
      return null
    const delim = rest.charCodeAt(digitsEnd)
    if (delim !== 0x2E && delim !== 0x29)
      return null
    markerEnd = digitsEnd + 1
  }

  if (markerEnd < rest.length && rest.charCodeAt(markerEnd) !== 0x20 && rest.charCodeAt(markerEnd) !== 0x09)
    return null
  const afterMarkerCol = leadCols + (markerEnd - idx)
  if (markerEnd === rest.length)
    return { contentCol: afterMarkerCol + 1, remainder: '' }

  let spaceCols = 0
  let wsEnd = markerEnd
  while (wsEnd < rest.length) {
    const code = rest.charCodeAt(wsEnd)
    if (code === 0x20) {
      spaceCols++
      wsEnd++
    }
    else if (code === 0x09) {
      spaceCols += 4 - ((afterMarkerCol + spaceCols) % 4)
      wsEnd++
    }
    else {
      break
    }
  }
  if (wsEnd === rest.length || spaceCols >= 5)
    return { contentCol: afterMarkerCol + 1, remainder: rest.slice(markerEnd + 1) }
  return { contentCol: afterMarkerCol + spaceCols, remainder: rest.slice(wsEnd) }
}

function isAtxHeading(line: string): boolean {
  let i = 0
  while (i < line.length && i < 3 && line.charCodeAt(i) === 0x20)
    i++
  const start = i
  while (i < line.length && line.charCodeAt(i) === 0x23)
    i++
  const hashes = i - start
  if (hashes < 1 || hashes > 6)
    return false
  return i === line.length || line.charCodeAt(i) === 0x20 || line.charCodeAt(i) === 0x09
}

function parseOpeningFence(lineContent: string): { char: number, length: number } | null {
  let i = 0
  while (i < lineContent.length && i < 3 && lineContent.charCodeAt(i) === 0x20)
    i++
  if (i >= lineContent.length)
    return null
  const fenceChar = lineContent.charCodeAt(i)
  if (fenceChar !== 0x60 && fenceChar !== 0x7E)
    return null
  const start = i
  while (i < lineContent.length && lineContent.charCodeAt(i) === fenceChar)
    i++
  const length = i - start
  if (length < 3)
    return null
  if (fenceChar === 0x60 && lineContent.includes('`', i))
    return null
  return { char: fenceChar, length }
}

function isClosingFence(lineContent: string, fenceChar: number, minLen: number): boolean {
  let i = 0
  while (i < lineContent.length && i < 3 && lineContent.charCodeAt(i) === 0x20)
    i++
  const start = i
  while (i < lineContent.length && lineContent.charCodeAt(i) === fenceChar)
    i++
  if (i - start < minLen)
    return false
  while (i < lineContent.length) {
    const code = lineContent.charCodeAt(i)
    if (code !== 0x20 && code !== 0x09)
      return false
    i++
  }
  return true
}

function appendCodeBlock(blocks: CodeBlock[], text: string, isCode: boolean): void {
  if (text.length === 0)
    return
  const prev = blocks[blocks.length - 1]
  if (prev && prev.isCode === isCode) {
    prev.text += text
    return
  }
  blocks.push({ text, isCode })
}

function splitCodeBlocks(text: string): CodeBlock[] {
  const blocks: CodeBlock[] = []
  let inFence = false
  let fenceChar = 0
  let fenceLen = 0
  let fenceQuoteDepth = 0
  let fenceListIndent = 0
  let prevQuoteDepth = 0
  let inParagraph = false
  const listIndents: number[] = []
  let blockStart = 0
  let blockIsCode = false
  let pos = 0

  const flush = (end: number, nextIsCode: boolean) => {
    if (end > blockStart)
      appendCodeBlock(blocks, text.slice(blockStart, end), blockIsCode)
    blockStart = end
    blockIsCode = nextIsCode
  }

  while (pos < text.length) {
    const nl = text.indexOf('\n', pos)
    const lineEnd = nl === -1
      ? text.length
      : nl + 1
    let contentEnd = nl === -1
      ? text.length
      : nl
    if (contentEnd > pos && text.charCodeAt(contentEnd - 1) === 0x0D)
      contentEnd--
    const lineContent = text.slice(pos, contentEnd)
    const { depth: quoteDepth, rest: afterQuote } = stripBlockquotePrefix(lineContent)

    if (inFence) {
      if (quoteDepth < fenceQuoteDepth) {
        flush(pos, false)
        inFence = false
        inParagraph = false
        listIndents.length = 0
        prevQuoteDepth = quoteDepth
      }
      else {
        const trimmedForClose = stripColumns(afterQuote, fenceListIndent)
        if (isClosingFence(trimmedForClose, fenceChar, fenceLen)) {
          flush(lineEnd, false)
          inFence = false
          inParagraph = false
          pos = lineEnd
          continue
        }
        pos = lineEnd
        continue
      }
    }

    if (quoteDepth !== prevQuoteDepth) {
      listIndents.length = 0
      inParagraph = false
      prevQuoteDepth = quoteDepth
    }

    const { cols: leadCols, byteIdx: nonSpaceIdx } = leadingColumns(afterQuote)
    if (nonSpaceIdx === afterQuote.length) {
      if (blockIsCode)
        flush(pos, false)
      inParagraph = false
      pos = lineEnd
      continue
    }

    while (listIndents.length > 0 && leadCols < listIndents[listIndents.length - 1]!)
      listIndents.pop()
    let activeListIndent = listIndents.length > 0
      ? listIndents[listIndents.length - 1]!
      : 0

    if (!inParagraph && leadCols >= activeListIndent + 4) {
      if (!blockIsCode)
        flush(pos, true)
      pos = lineEnd
      continue
    }

    if (blockIsCode)
      flush(pos, false)

    let candidate = afterQuote
    while (true) {
      const marker = parseListMarker(candidate, activeListIndent)
      if (!marker)
        break
      listIndents.push(marker.contentCol)
      activeListIndent = marker.contentCol
      candidate = marker.remainder
      if (candidate.length === 0)
        break
    }

    const fenceCandidate = candidate === afterQuote
      ? stripColumns(afterQuote, activeListIndent)
      : candidate
    const open = parseOpeningFence(fenceCandidate)
    if (open) {
      flush(pos, true)
      inFence = true
      fenceChar = open.char
      fenceLen = open.length
      fenceQuoteDepth = quoteDepth
      fenceListIndent = activeListIndent
      inParagraph = false
      pos = lineEnd
      continue
    }

    inParagraph = !isAtxHeading(fenceCandidate) && candidate.length > 0
    pos = lineEnd
  }

  if (blockStart < text.length)
    appendCodeBlock(blocks, text.slice(blockStart), blockIsCode)

  return blocks
}

function formatPluginCard(rawId: string): string | null {
  const id = trimAsciiSpace(rawId)
  if (!PLUGIN_ID_VALID_RE.test(id))
    return null
  const action = PLUGIN_ID_MARKETPLACE_RE.test(id)
    ? 'install via Antigravity `/plugin`.'
    : 'sign in via Antigravity `/plugin`.'
  return `**Plugin:** ${inlineCodeSpan(id)} — ${action}`
}

function formatEnvCredential(label: string, envVar: string): string {
  let subject: string
  if (label && envVar && label !== envVar)
    subject = `${escapeMarkdownText(label)} (${inlineCodeSpan(envVar)})`
  else if (envVar)
    subject = inlineCodeSpan(envVar)
  else if (label)
    subject = escapeMarkdownText(label)
  else
    return '**Credential:** Add this environment secret via Antigravity `/credentials`.'
  return `**Credential:** ${subject} — add this environment secret via Antigravity \`/credentials\`.`
}

function formatCredentialCard(attrs: Map<string, string>): string | null {
  const get = (key: string) => normalizeAttrText(attrs.get(key) ?? '')
  const kind = get('kind')
  const pluginId = get('plugin-id')
  const label = get('label')
  const envVar = get('env-var')
  const reason = get('reason')
  const allowedHosts = get('allowed-hosts')
  const headerName = get('header-name')
  const headerPrefix = get('header-prefix')
  const location = get('location')

  let body: string | null = null
  if (kind === 'env') {
    body = formatEnvCredential(label, envVar)
  }
  else if (kind === 'http_secret') {
    const parts: string[] = []
    if (location && !(toAsciiLower(location) === 'header' && headerName))
      parts.push(`location ${inlineCodeSpan(location)}`)
    if (headerName && headerPrefix)
      parts.push(`header ${inlineCodeSpan(headerName)} with prefix ${inlineCodeSpan(headerPrefix)}`)
    else if (headerName)
      parts.push(`header ${inlineCodeSpan(headerName)}`)
    else if (headerPrefix)
      parts.push(`prefix ${inlineCodeSpan(headerPrefix)}`)
    if (allowedHosts)
      parts.push(`hosts ${inlineCodeSpan(allowedHosts)}`)

    const details = parts.join(', ')
    if (label)
      body = `**Credential:** ${escapeMarkdownText(label)}${details ? ` (${details})` : ''} — add this HTTP secret via Antigravity \`/credentials\`.`
    else if (details)
      body = `**Credential:** HTTP secret (${details}) — add via Antigravity \`/credentials\`.`
    else
      body = '**Credential:** Add this HTTP secret via Antigravity `/credentials`.'
  }
  else if (pluginId) {
    body = label && label !== pluginId
      ? `**Credential:** ${escapeMarkdownText(label)} for plugin ${inlineCodeSpan(pluginId)} — configure via Antigravity \`/plugin\`.`
      : `**Credential:** Plugin ${inlineCodeSpan(pluginId)} — configure credentials via Antigravity \`/plugin\`.`
  }
  else if (!kind && (envVar || label)) {
    body = envVar
      ? formatEnvCredential(label, envVar)
      : `**Credential:** ${escapeMarkdownText(label)} — configure via Antigravity \`/credentials\`.`
  }

  if (!body)
    return null
  return reason
    ? `${body} Reason: ${escapeMarkdownText(reason)}`
    : body
}

function formatAutomationCard(attrs: Map<string, string>): string | null {
  const sidecarId = trimAsciiSpace(attrs.get('sidecar-id') ?? '')
  if (sidecarId.length === 0 || sidecarId.length > 256)
    return null
  const segments = sidecarId.split('/')
  for (const seg of segments) {
    if (seg.length === 0 || seg === '.' || seg === '..' || !AUTOMATION_SEGMENT_RE.test(seg))
      return null
  }
  return `**Automation:** ${inlineCodeSpan(sidecarId)} — manage in the Antigravity Automations dashboard.`
}

function formatAgentEmbed(attrs: Map<string, string>): string | null {
  const src = attrs.get('src') ?? ''
  if (
    !AGENT_EMBED_SRC_RE.test(src)
    || hasAsciiControlChar(src)
    || PERCENT_ENCODED_CONTROL_RE.test(src)
    || AGENT_EMBED_UNC_RE.test(src)
    || isDriveRelativeFileUri(src)
  ) {
    return null
  }

  const pathPart = src.slice('file:///'.length)
  const rawSegment = pathPart.slice(pathPart.lastIndexOf('/') + 1)
  const filename = escapeMarkdownText(safeDecodePathSegment(rawSegment))
  if (!filename)
    return null
  return `Embedded view ([${filename}](${encodeMarkdownLinkDest(src)}))`
}

/**
 * Scans forward in the current paragraph for a backtick run of exact length `fenceLen`.
 * On a miss, returns the paragraph boundary and last index of every run length seen
 * so subsequent unclosed runs in the same paragraph fail in O(1).
 */
function findClosingBackticks(
  text: string,
  start: number,
  fenceLen: number,
): { closeEnd: number, paraEnd: number, lastByLen: Map<number, number> | null } {
  let pos = start
  let lastByLen: Map<number, number> | null = null
  while (pos < text.length) {
    const code = text.charCodeAt(pos)
    if (code === 0x0A || code === 0x0D) {
      BLANK_LINE_AT_RE.lastIndex = pos
      if (BLANK_LINE_AT_RE.test(text))
        return { closeEnd: -1, paraEnd: pos, lastByLen }
      pos++
      continue
    }
    if (code === 0x60) {
      const runStart = pos
      while (pos < text.length && text.charCodeAt(pos) === 0x60)
        pos++
      const runLen = pos - runStart
      if (runLen === fenceLen)
        return { closeEnd: pos, paraEnd: -1, lastByLen: null }
      if (lastByLen === null)
        lastByLen = new Map<number, number>()
      lastByLen.set(runLen, pos)
      continue
    }
    pos++
  }
  return { closeEnd: -1, paraEnd: text.length, lastByLen }
}

function tryMatchCustomTag(text: string, pos: number): { end: number, rewritten: string | null } | null {
  for (const spec of CUSTOM_TAG_SPECS) {
    const parsed = parseCustomTag(text, pos, spec)
    if (!parsed)
      continue
    if (parsed.malformed)
      return { end: parsed.end, rewritten: null }
    return { end: parsed.end, rewritten: spec.format(parsed.attrs) }
  }
  return null
}

function coalesceTokens(tokens: ProseToken[]): ProseToken[] {
  const out: ProseToken[] = []
  for (const tok of tokens) {
    if (tok.text.length === 0)
      continue
    const prev = out[out.length - 1]
    if (prev && !prev.isProtected && !tok.isProtected)
      prev.text += tok.text
    else
      out.push({ text: tok.text, isProtected: tok.isProtected })
  }
  return out
}

// Pass 1: Backslash escapes, inline code spans, and custom tag rewriting.
function scanProseAndCustomTags(text: string): ProseToken[] {
  const tokens: ProseToken[] = []
  let plainStart = 0
  let pos = 0
  let failedParaEnd = -1
  let failedLastByLen: Map<number, number> | null = null

  while (pos < text.length) {
    const code = text.charCodeAt(pos)
    if (code === 0x5C && pos + 1 < text.length && isAsciiPunct(text.charCodeAt(pos + 1))) {
      if (pos > plainStart)
        tokens.push({ text: text.slice(plainStart, pos), isProtected: false })
      tokens.push({ text: text.slice(pos, pos + 2), isProtected: true })
      pos += 2
      plainStart = pos
      continue
    }

    if (code === 0x60) {
      const runStart = pos
      while (pos < text.length && text.charCodeAt(pos) === 0x60)
        pos++
      const fenceLen = pos - runStart
      if (pos < failedParaEnd && (failedLastByLen?.get(fenceLen) ?? -1) <= pos)
        continue
      const { closeEnd, paraEnd, lastByLen } = findClosingBackticks(text, pos, fenceLen)
      if (closeEnd !== -1) {
        if (runStart > plainStart)
          tokens.push({ text: text.slice(plainStart, runStart), isProtected: false })
        tokens.push({ text: text.slice(runStart, closeEnd), isProtected: true })
        pos = closeEnd
        plainStart = pos
      }
      else if (paraEnd > failedParaEnd) {
        failedParaEnd = paraEnd
        failedLastByLen = lastByLen
      }
      continue
    }

    if (code === 0x3C) {
      const tag = tryMatchCustomTag(text, pos)
      if (tag) {
        if (pos > plainStart)
          tokens.push({ text: text.slice(plainStart, pos), isProtected: false })
        tokens.push({ text: tag.rewritten ?? text.slice(pos, tag.end), isProtected: true })
        pos = tag.end
        plainStart = pos
        continue
      }
    }

    pos++
  }

  if (plainStart < text.length)
    tokens.push({ text: text.slice(plainStart), isProtected: false })

  return coalesceTokens(tokens)
}

type InlineLinkMatch
  = | {
    kind: 'conversation'
    endTokenIdx: number
    endOffset: number
    captured: ProseToken[]
    id: string
  }
  | {
    kind: 'cci'
    endTokenIdx: number
    endOffset: number
    captured: ProseToken[]
    cciPrefix: string
    cciDest: string
  }

function isAllZeros(value: string): boolean {
  if (value.length === 0)
    return false
  for (let i = 0; i < value.length; i++) {
    if (value.charCodeAt(i) !== 0x30)
      return false
  }
  return true
}

function normalizeCciFileUri(uri: string): string {
  const match = CCI_LINE_SUFFIX_RE.exec(uri)
  if (!match)
    return uri
  let startLine = match[1]!
  const startCol = match[2] ?? ''
  const hasEnd = match[3] !== undefined
  let endLine = match[3] ?? ''
  const endCol = match[4] ?? ''
  const startZero = isAllZeros(startLine)
  const endZero = hasEnd && isAllZeros(endLine)
  if (!startZero && !endZero)
    return uri
  if (startZero && (!hasEnd || endZero))
    return uri.slice(0, match.index)
  if (startZero)
    startLine = '1'
  if (endZero)
    endLine = '1'
  return `${uri.slice(0, match.index)}:${startLine}${startCol}-${endLine}${endCol}`
}

function isConversationIdChar(code: number): boolean {
  return isAsciiAlpha(code) || isAsciiDigit(code) || code === 0x2E || code === 0x5F || code === 0x2D
}

function skipOptionalLinkWs(text: string, pos: number): number {
  let cur = pos
  while (cur < text.length && (text.charCodeAt(cur) === 0x20 || text.charCodeAt(cur) === 0x09))
    cur++
  if (cur < text.length && text.charCodeAt(cur) === 0x0D) {
    if (cur + 1 < text.length && text.charCodeAt(cur + 1) === 0x0A)
      cur += 2
    else
      return cur
  }
  else if (cur < text.length && text.charCodeAt(cur) === 0x0A) {
    cur++
  }
  else {
    return cur
  }
  while (cur < text.length && (text.charCodeAt(cur) === 0x20 || text.charCodeAt(cur) === 0x09))
    cur++
  return cur
}

function skipOptionalLinkTitle(text: string, pos: number): number {
  const wsEnd = skipOptionalLinkWs(text, pos)
  if (wsEnd < text.length && text.charCodeAt(wsEnd) === 0x29)
    return wsEnd + 1
  if (wsEnd === pos || wsEnd >= text.length)
    return -1
  let closeQuote: number
  switch (text.charCodeAt(wsEnd)) {
    case 0x22:
      closeQuote = 0x22
      break
    case 0x27:
      closeQuote = 0x27
      break
    case 0x28:
      closeQuote = 0x29
      break
    default:
      return -1
  }
  let cur = wsEnd + 1
  while (cur < text.length) {
    const code = text.charCodeAt(cur)
    if (code === closeQuote) {
      const afterTitle = skipOptionalLinkWs(text, cur + 1)
      return afterTitle < text.length && text.charCodeAt(afterTitle) === 0x29
        ? afterTitle + 1
        : -1
    }
    if (closeQuote === 0x29 && code === 0x28)
      return -1
    if (code === 0x0A || code === 0x0D) {
      BLANK_LINE_AT_RE.lastIndex = cur
      if (BLANK_LINE_AT_RE.test(text))
        return -1
    }
    cur++
  }
  return -1
}

function matchInlineConversationDest(text: string, pos: number): { end: number, id: string } | null {
  if (pos >= text.length || text.charCodeAt(pos) !== 0x28)
    return null
  let cur = skipOptionalLinkWs(text, pos + 1)
  const angle = cur < text.length && text.charCodeAt(cur) === 0x3C
  if (angle)
    cur++
  if (!hasAsciiPrefixFold(text, cur, 'conversation://'))
    return null
  const idStart = cur + 'conversation://'.length
  let idEnd = idStart
  while (idEnd < text.length && isConversationIdChar(text.charCodeAt(idEnd)))
    idEnd++
  if (idEnd === idStart)
    return null
  cur = idEnd
  if (angle) {
    if (cur >= text.length || text.charCodeAt(cur) !== 0x3E)
      return null
    cur++
  }
  const end = skipOptionalLinkTitle(text, cur)
  if (end === -1)
    return null
  return { end, id: text.slice(idStart, idEnd) }
}

function matchInlineCciDest(text: string, pos: number): { prefixEnd: number, destEnd: number, normalized: string } | null {
  if (pos >= text.length || text.charCodeAt(pos) !== 0x28)
    return null
  let cur = skipOptionalLinkWs(text, pos + 1)
  const angle = cur < text.length && text.charCodeAt(cur) === 0x3C
  if (angle)
    cur++
  if (!hasAsciiPrefixFold(text, cur, 'cci:'))
    return null
  const digitsStart = cur + 'cci:'.length
  let digitsEnd = digitsStart
  while (digitsEnd < text.length && isAsciiDigit(text.charCodeAt(digitsEnd)))
    digitsEnd++
  if (digitsEnd === digitsStart || !text.startsWith('://', digitsEnd))
    return null
  const afterScheme = digitsEnd + '://'.length
  if (!hasAsciiPrefixFold(text, afterScheme, 'file:///'))
    return null
  if (angle) {
    let closeAngle = -1
    for (let i = afterScheme + 'file:///'.length; i < text.length; i++) {
      const c = text.charCodeAt(i)
      if (c === 0x3E) {
        closeAngle = i
        break
      }
      if (c === 0x3C || c === 0x0D || c === 0x0A)
        return null
    }
    if (closeAngle === -1)
      return null
    return {
      prefixEnd: cur,
      destEnd: closeAngle,
      normalized: normalizeCciFileUri(text.slice(afterScheme, closeAngle)),
    }
  }

  let parenDepth = 0
  let scanEnd = afterScheme + 'file:///'.length
  while (scanEnd < text.length) {
    const code = text.charCodeAt(scanEnd)
    if (isAsciiSpace(code) || code === 0x3C || code === 0x3E)
      break
    if (code === 0x28) {
      parenDepth++
    }
    else if (code === 0x29) {
      if (parenDepth === 0)
        break
      parenDepth--
    }
    scanEnd++
  }
  return {
    prefixEnd: cur,
    destEnd: scanEnd,
    normalized: normalizeCciFileUri(text.slice(afterScheme, scanEnd)),
  }
}

function tryMatchInlineLink(tokens: ProseToken[], startTokenIdx: number, openBracketOffset: number): InlineLinkMatch | null {
  const captured: ProseToken[] = []
  let curTok = startTokenIdx
  let curOff = openBracketOffset + 1
  let bracketDepth = 0

  while (curTok < tokens.length) {
    const tok = tokens[curTok]!
    if (tok.isProtected) {
      captured.push(tok)
      curTok++
      curOff = 0
      continue
    }

    const t = tok.text
    for (let i = curOff; i < t.length; i++) {
      const code = t.charCodeAt(i)
      if (code === 0x0A || code === 0x0D) {
        BLANK_LINE_AT_RE.lastIndex = i
        if (BLANK_LINE_AT_RE.test(t))
          return null
      }
      else if (code === 0x5B) {
        bracketDepth++
      }
      else if (code === 0x5D) {
        if (bracketDepth > 0) {
          bracketDepth--
          if (bracketDepth === 0 && i + 1 < t.length && t.charCodeAt(i + 1) === 0x28)
            return null
          continue
        }
        const afterBracket = i + 1
        const convMatch = matchInlineConversationDest(t, afterBracket)
        if (convMatch) {
          if (i > curOff)
            captured.push({ text: t.slice(curOff, i), isProtected: false })
          return {
            kind: 'conversation',
            endTokenIdx: curTok,
            endOffset: convMatch.end,
            captured,
            id: convMatch.id,
          }
        }
        const cciMatch = matchInlineCciDest(t, afterBracket)
        if (cciMatch) {
          if (i > curOff)
            captured.push({ text: t.slice(curOff, i), isProtected: false })
          return {
            kind: 'cci',
            endTokenIdx: curTok,
            endOffset: cciMatch.destEnd,
            captured,
            cciPrefix: t.slice(afterBracket, cciMatch.prefixEnd),
            cciDest: cciMatch.normalized,
          }
        }
        return null
      }
    }

    if (curOff < t.length)
      captured.push({ text: t.slice(curOff), isProtected: false })
    curTok++
    curOff = 0
  }

  return null
}

function appendConversationLink(out: ProseToken[], captured: ProseToken[], id: string): void {
  const shortId = shortConversationId(id)
  const labelText = captured.map(piece => piece.text).join('')
  const trimmedLabel = trimAsciiSpace(labelText)
  if (trimmedLabel.length === 0) {
    out.push({ text: `conversation ${shortId}`, isProtected: false })
    return
  }
  for (const piece of captured)
    out.push(piece)
  if (!toAsciiLower(trimmedLabel).includes(toAsciiLower(shortId)))
    out.push({ text: ` (${shortId})`, isProtected: false })
}

function rewriteInlineLinksInToken(
  tokens: ProseToken[],
  tokenIdx: number,
  startOffset: number,
  out: ProseToken[],
): { tokenIdx: number, offset: number } {
  const t = tokens[tokenIdx]!.text
  let offset = startOffset
  let plainStart = startOffset
  while (offset < t.length) {
    if (t.charCodeAt(offset) !== 0x5B || (offset > 0 && t.charCodeAt(offset - 1) === 0x21)) {
      offset++
      continue
    }
    const match = tryMatchInlineLink(tokens, tokenIdx, offset)
    if (!match) {
      offset++
      continue
    }
    if (offset > plainStart)
      out.push({ text: t.slice(plainStart, offset), isProtected: false })
    if (match.kind === 'conversation') {
      appendConversationLink(out, match.captured, match.id)
    }
    else {
      out.push({ text: '[', isProtected: false })
      for (const piece of match.captured)
        out.push(piece)
      out.push({ text: `]${match.cciPrefix}${match.cciDest}`, isProtected: false })
    }
    if (match.endTokenIdx !== tokenIdx)
      return { tokenIdx: match.endTokenIdx, offset: match.endOffset }
    offset = match.endOffset
    plainStart = offset
  }

  if (plainStart < t.length)
    out.push({ text: t.slice(plainStart), isProtected: false })
  return { tokenIdx: tokenIdx + 1, offset: 0 }
}

// Pass 2: Token-aware inline Markdown links for conversation://<id> and cci:<n>://file:///.
function rewriteInlineLinks(tokens: ProseToken[]): ProseToken[] {
  const hasCandidate = tokens.some(tok => !tok.isProtected && (containsAsciiFolded(tok.text, 'conversation://') || containsAsciiFolded(tok.text, 'cci:')))
  if (!hasCandidate)
    return tokens

  const out: ProseToken[] = []
  let tokenIdx = 0
  let offset = 0

  while (tokenIdx < tokens.length) {
    const tok = tokens[tokenIdx]!
    if (tok.isProtected) {
      out.push(tok)
      tokenIdx++
      offset = 0
      continue
    }
    const next = rewriteInlineLinksInToken(tokens, tokenIdx, offset, out)
    tokenIdx = next.tokenIdx
    offset = next.offset
  }

  return coalesceTokens(out)
}

// Pass 3: Per-prose-token cci: reference definitions/autolinks and <conversation://<id>> autolinks.
function rewriteCciAndConversationAutolinks(tokens: ProseToken[]): ProseToken[] {
  let atLineStart = true
  const out: ProseToken[] = []

  for (const tok of tokens) {
    let nextText = tok.text
    if (!tok.isProtected) {
      if (containsAsciiFolded(nextText, 'cci:')) {
        nextText = nextText.replace(CCI_REF_DEF_RE, (match, prefix: string, angleDest: string | undefined, bareDest: string | undefined, offset: number, source: string) => {
          if (offset === 0 ? !atLineStart : source.charCodeAt(offset - 1) !== 0x0A)
            return match
          return angleDest !== undefined
            ? `${prefix}<${normalizeCciFileUri(angleDest)}>`
            : `${prefix}${normalizeCciFileUri(bareDest ?? '')}`
        })
        nextText = nextText.replace(CCI_AUTOLINK_RE, (_match, _scheme: string, dest: string) => `<${normalizeCciFileUri(dest)}>`)
      }
      if (containsAsciiFolded(nextText, 'conversation://'))
        nextText = nextText.replace(CONVERSATION_AUTOLINK_RE, (_match, id: string) => `conversation ${shortConversationId(id)}`)
    }
    out.push({ text: nextText, isProtected: tok.isProtected })
    if (nextText.length > 0)
      atLineStart = nextText.endsWith('\n')
  }

  return out
}

function splitTokensIntoLogicalLines(tokens: ProseToken[]): LogicalLine[] {
  const lines: LogicalLine[] = []
  let current: LogicalLine = { tokens: [], ending: '' }
  let hasContent = false

  for (const tok of tokens) {
    if (tok.isProtected) {
      current.tokens.push(tok)
      hasContent = true
      continue
    }

    let pos = 0
    while (pos < tok.text.length) {
      const nl = tok.text.indexOf('\n', pos)
      if (nl === -1) {
        current.tokens.push({ text: tok.text.slice(pos), isProtected: false })
        hasContent = true
        break
      }
      const hasCr = nl > pos && tok.text.charCodeAt(nl - 1) === 0x0D
      const contentEnd = hasCr
        ? nl - 1
        : nl
      if (contentEnd > pos)
        current.tokens.push({ text: tok.text.slice(pos, contentEnd), isProtected: false })
      current.ending = hasCr
        ? '\r\n'
        : '\n'
      lines.push(current)
      current = { tokens: [], ending: '' }
      hasContent = false
      pos = nl + 1
    }
  }

  if (hasContent || lines.length === 0)
    lines.push(current)

  return lines
}

function hasGoalMarker(text: string): boolean {
  GOAL_MARKER_RE.lastIndex = 0
  return GOAL_MARKER_RE.test(text)
}

function trimTrailingHorizontalSpace(text: string): string {
  let end = text.length
  while (end > 0) {
    const code = text.charCodeAt(end - 1)
    if (code !== 0x20 && code !== 0x09)
      break
    end--
  }
  return text.slice(0, end)
}

function trimLeadingHorizontalSpace(text: string): string {
  let start = 0
  while (start < text.length) {
    const code = text.charCodeAt(start)
    if (code !== 0x20 && code !== 0x09)
      break
    start++
  }
  return text.slice(start)
}

function stripGoalMarkersFromLine(line: LogicalLine): { text: string, removed: boolean } {
  const hasMarker = line.tokens.some(tok => !tok.isProtected && hasGoalMarker(tok.text))
  if (!hasMarker)
    return { text: line.tokens.map(tok => tok.text).join(''), removed: false }

  const expanded: LinePiece[] = []
  for (const tok of line.tokens) {
    if (tok.isProtected) {
      expanded.push({ kind: 'protected', text: tok.text })
      continue
    }
    GOAL_MARKER_RE.lastIndex = 0
    let last = 0
    let match: RegExpExecArray | null
    while ((match = GOAL_MARKER_RE.exec(tok.text)) !== null) {
      if (match.index > last)
        expanded.push({ kind: 'text', text: tok.text.slice(last, match.index) })
      expanded.push({ kind: 'marker' })
      last = GOAL_MARKER_RE.lastIndex
    }
    if (last < tok.text.length)
      expanded.push({ kind: 'text', text: tok.text.slice(last) })
  }

  const out: ProseToken[] = []
  let i = 0
  while (i < expanded.length) {
    const piece = expanded[i]!
    if (piece.kind !== 'marker') {
      out.push({ text: piece.text, isProtected: piece.kind === 'protected' })
      i++
      continue
    }

    let runHasSpace = false
    const prev = out[out.length - 1]
    if (prev && !prev.isProtected) {
      const trimmed = trimTrailingHorizontalSpace(prev.text)
      if (trimmed.length < prev.text.length)
        runHasSpace = true
      if (trimmed.length === 0)
        out.pop()
      else
        prev.text = trimmed
    }

    let j = i + 1
    while (j < expanded.length) {
      const next = expanded[j]!
      if (next.kind === 'marker') {
        j++
        continue
      }
      if (next.kind === 'text' && HORIZONTAL_SPACE_ONLY_RE.test(next.text)) {
        if (next.text.length > 0)
          runHasSpace = true
        j++
        continue
      }
      break
    }

    let nextTextPiece: string | null = null
    if (j < expanded.length && expanded[j]!.kind === 'text') {
      const nextPiece = expanded[j] as { kind: 'text', text: string }
      const trimmed = trimLeadingHorizontalSpace(nextPiece.text)
      if (trimmed.length < nextPiece.text.length)
        runHasSpace = true
      nextTextPiece = trimmed
      j++
    }

    const hasBefore = out.length > 0
    const hasAfter = (nextTextPiece !== null && nextTextPiece.length > 0) || j < expanded.length
    if (hasBefore && hasAfter && runHasSpace)
      out.push({ text: ' ', isProtected: false })
    if (nextTextPiece !== null && nextTextPiece.length > 0)
      out.push({ text: nextTextPiece, isProtected: false })
    i = j
  }

  if (out.length === 0)
    return { text: '', removed: true }

  return {
    text: out.map(tok => tok.text).join(''),
    removed: false,
  }
}

// Pass 4: Single-line goal marker stripping with leftover blank-line collapsing.
function stripGoalMarkers(tokens: ProseToken[], atDocStart: boolean, atDocEnd: boolean): string {
  const hasAnyGoalMarker = tokens.some(tok => !tok.isProtected && hasGoalMarker(tok.text))
  if (!hasAnyGoalMarker)
    return tokens.map(tok => tok.text).join('')

  const logicalLines = splitTokensIntoLogicalLines(tokens)
  const processed = logicalLines.map((line) => {
    const res = stripGoalMarkersFromLine(line)
    const hasProtected = line.tokens.some(tok => tok.isProtected)
    const isBlank = !res.removed && !hasProtected && HORIZONTAL_SPACE_ONLY_RE.test(res.text)
    return {
      text: res.text,
      ending: line.ending,
      removed: res.removed,
      isBlank,
    }
  })

  const kept: { text: string, ending: string, origIndex: number }[] = []
  let i = 0
  while (i < processed.length) {
    const line = processed[i]!
    if (!line.removed && !line.isBlank) {
      kept.push({ text: line.text, ending: line.ending, origIndex: i })
      i++
      continue
    }

    const runStart = i
    let hasRemoved = false
    let firstBlankIndex = -1
    while (i < processed.length && (processed[i]!.removed || processed[i]!.isBlank)) {
      if (processed[i]!.removed)
        hasRemoved = true
      else if (firstBlankIndex === -1)
        firstBlankIndex = i
      i++
    }
    const runEnd = i

    if (!hasRemoved) {
      for (let k = runStart; k < runEnd; k++) {
        const blank = processed[k]!
        kept.push({ text: blank.text, ending: blank.ending, origIndex: k })
      }
      continue
    }

    if (firstBlankIndex === -1)
      continue
    if (runStart === 0 && atDocStart)
      continue
    if (runEnd === processed.length && atDocEnd)
      continue

    const blank = processed[firstBlankIndex]!
    kept.push({ text: '', ending: blank.ending, origIndex: firstBlankIndex })
  }

  if (kept.length === 0)
    return ''

  if (atDocEnd) {
    const last = kept[kept.length - 1]!
    if (last.origIndex < processed.length - 1)
      last.ending = ''
  }

  return kept.map(line => line.text + line.ending).join('')
}

function preprocessProseBlock(text: string, atDocStart: boolean, atDocEnd: boolean): string {
  const pass1 = scanProseAndCustomTags(text)
  const pass2 = rewriteInlineLinks(pass1)
  const pass3 = rewriteCciAndConversationAutolinks(pass2)
  return stripGoalMarkers(pass3, atDocStart, atDocEnd)
}

export function preprocessAntigravityPlannerMarkdown(text: string): string {
  if (!FAST_PATH_TRIGGER_RE.test(text))
    return text

  const blocks = splitCodeBlocks(text)
  let out = ''
  for (let i = 0; i < blocks.length; i++) {
    const block = blocks[i]!
    out += block.isCode
      ? block.text
      : preprocessProseBlock(block.text, i === 0, i === blocks.length - 1)
  }
  return out
}
