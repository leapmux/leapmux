/**
 * Preprocesses Antigravity CLI planner Markdown into standard inline Markdown.
 * Mirrors backend/internal/worker/agent/providers/antigravity/planner_markdown.go
 * byte-for-byte; both implementations share testdata/antigravity_planner_markdown_conformance.json.
 */

interface FencedBlock {
  text: string
  isFenced: boolean
}

interface ProseToken {
  text: string
  isProtected: boolean
}

type LinePiece
  = | { kind: 'protected', text: string }
    | { kind: 'text', text: string }
    | { kind: 'marker' }

interface LogicalLine {
  pieces: LinePiece[]
  ending: string
  hasProtected: boolean
}

const FAST_PATH_TRIGGER_RE = /<|[cC][cC][iI]:|[cC][oO][nN][vV][eE][rR][sS][aA][tT][iI][oO][nN]:\/\//

const PLUGIN_CARD_RE = /<plugin-card[ \t\r\n]+catalog-id[ \t\r\n]*=[ \t\r\n]*(?:"([^"<>]*)"|'([^'<>]*)')[ \t\r\n]*(?:\/>|>[ \t\r\n]*<\/plugin-card[ \t\r\n]*>)/y

const TRAILING_CLOSE_PLUGIN_RE = /[ \t\r\n]*<\/plugin-card[ \t\r\n]*>/y
const TRAILING_CLOSE_CREDENTIAL_RE = /[ \t\r\n]*<\/credential-card[ \t\r\n]*>/y
const TRAILING_CLOSE_AUTOMATION_RE = /[ \t\r\n]*<\/automation-card[ \t\r\n]*>/iy
const TRAILING_CLOSE_AGENT_EMBED_RE = /[ \t\r\n]*<\/agent-embed[ \t\r\n]*>/iy

const PLUGIN_ID_VALID_RE = /^[A-Za-z0-9_.@:/ -]{1,256}$/
const PLUGIN_ID_MARKETPLACE_RE = /^(?:-?[0-9]+|[^/ \t\r\n]+\/[^/ \t\r\n]+\/[^/ \t\r\n]+)$/
const AUTOMATION_SEGMENT_RE = /^[A-Za-z0-9_.-]+$/
const AGENT_EMBED_SRC_RE = /^file:\/\/\/[^"<>?#]+\.html$/i
const AGENT_EMBED_UNC_RE = /^file:\/\/\/(?:[/\\]|%2f|%5c)/i

const MARKDOWN_ESCAPE_RE = /[\\`*_[\]<>~|#]/g
const BLANK_LINE_AT_RE = /\r?\n[ \t]*\r?\n/y
const CONVERSATION_DEST_RE = /\(<?[cC][oO][nN][vV][eE][rR][sS][aA][tT][iI][oO][nN]:\/\/([A-Za-z0-9._-]+)>?\)/y

const CCI_INLINE_LINK_RE = /(\]\([ \t]*<?)[cC][cC][iI]:[0-9]+:\/\/([fF][iI][lL][eE]:\/\/\/)/g
const CCI_REF_DEF_RE = /^([ ]{0,3}\[[^\]\r\n]+\]:[ \t]*<?)[cC][cC][iI]:[0-9]+:\/\/([fF][iI][lL][eE]:\/\/\/)/gm
const CCI_AUTOLINK_RE = /(<)[cC][cC][iI]:[0-9]+:\/\/([fF][iI][lL][eE]:\/\/\/[^<> \t\r\n]+>)/g
const CONVERSATION_AUTOLINK_RE = /<[cC][oO][nN][vV][eE][rR][sS][aA][tT][iI][oO][nN]:\/\/([A-Za-z0-9._-]+)>/g

const GOAL_MARKER_RE = /<!--[ \t]*(?:GOAL_COMPLETE|GOAL_CANCELLED)[ \t]*-->/g
const GOAL_MARKER_TEST_RE = /<!--[ \t]*(?:GOAL_COMPLETE|GOAL_CANCELLED)[ \t]*-->/
const HORIZONTAL_SPACE_ONLY_RE = /^[ \t]*$/

function isAsciiSpace(code: number): boolean {
  return code === 0x20 || code === 0x09 || code === 0x0D || code === 0x0A
}

function isAsciiAlpha(code: number): boolean {
  return (code >= 0x41 && code <= 0x5A) || (code >= 0x61 && code <= 0x7A)
}

function isAsciiAttrNameChar(code: number): boolean {
  return isAsciiAlpha(code) || (code >= 0x30 && code <= 0x39) || code === 0x5F || code === 0x2D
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
  const needsPad = norm.startsWith('`') || norm.endsWith('`')
    || (norm.length > 0 && norm.startsWith(' ') && norm.endsWith(' '))
  return needsPad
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

function hasAsciiControlChar(value: string): boolean {
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i)
    if (code <= 0x1F || code === 0x7F)
      return true
  }
  return false
}

function shortConversationId(id: string): string {
  return [...id].slice(0, 8).join('')
}

interface ParsedCustomTag {
  attrs: Map<string, string>
  end: number
  selfClosing: boolean
}

function matchesTagNameAt(text: string, pos: number, tagName: string, caseInsensitive: boolean): boolean {
  if (pos + tagName.length > text.length)
    return false
  const slice = text.slice(pos, pos + tagName.length)
  return caseInsensitive
    ? toAsciiLower(slice) === tagName
    : slice === tagName
}

/**
 * Parses an opening custom tag with quote-aware attributes and its closing delimiter
 * (`/>` or `>[ \t\r\n]*</tagName[ \t\r\n]*>`) in a single linear scan.
 */
function parseCustomTag(
  text: string,
  pos: number,
  tagName: string,
  caseInsensitive: boolean,
  requireSpaceAfterName: boolean,
  trailingCloseRe: RegExp,
): ParsedCustomTag | null {
  if (text.charCodeAt(pos) !== 0x3C)
    return null
  const nameStart = pos + 1
  if (!matchesTagNameAt(text, nameStart, tagName, caseInsensitive))
    return null

  const len = text.length
  let cur = nameStart + tagName.length
  const hasLeadingSpace = cur < len && isAsciiSpace(text.charCodeAt(cur))
  if (requireSpaceAfterName && !hasLeadingSpace)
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

    if (cur < len && text.charCodeAt(cur) === 0x3D) {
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
      const key = caseInsensitive
        ? toAsciiLower(name)
        : name
      if (!attrs.has(key))
        attrs.set(key, val)

      if (cur >= len)
        return null
      const next = text.charCodeAt(cur)
      const nextIsDelimiter = isAsciiSpace(next)
        || next === 0x3E
        || (next === 0x2F && cur + 1 < len && text.charCodeAt(cur + 1) === 0x3E)
      if (!nextIsDelimiter)
        return null
    }
    else {
      if (cur >= len)
        return null
      const next = text.charCodeAt(cur)
      const nextIsDelimiter = consumedWs
        || next === 0x3E
        || (next === 0x2F && cur + 1 < len && text.charCodeAt(cur + 1) === 0x3E)
      if (!nextIsDelimiter)
        return null
    }
  }

  if (!closed)
    return null

  if (!selfClosing) {
    trailingCloseRe.lastIndex = cur
    if (!trailingCloseRe.test(text))
      return null
    cur = trailingCloseRe.lastIndex
  }

  return { attrs, end: cur, selfClosing }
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

function splitFencedCodeBlocks(text: string): FencedBlock[] {
  const blocks: FencedBlock[] = []
  let inFence = false
  let fenceChar = 0
  let fenceLen = 0
  let blockStart = 0
  let pos = 0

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

    if (!inFence) {
      const open = parseOpeningFence(lineContent)
      if (open) {
        if (pos > blockStart)
          blocks.push({ text: text.slice(blockStart, pos), isFenced: false })
        inFence = true
        fenceChar = open.char
        fenceLen = open.length
        blockStart = pos
      }
    }
    else if (isClosingFence(lineContent, fenceChar, fenceLen)) {
      blocks.push({ text: text.slice(blockStart, lineEnd), isFenced: true })
      inFence = false
      blockStart = lineEnd
    }

    pos = lineEnd
  }

  if (blockStart < text.length)
    blocks.push({ text: text.slice(blockStart), isFenced: inFence })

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
  if (label && envVar && label !== envVar)
    return `**Credential:** ${escapeMarkdownText(label)} (${inlineCodeSpan(envVar)}) — add this environment secret via Antigravity \`/credentials\`.`
  if (envVar)
    return `**Credential:** ${inlineCodeSpan(envVar)} — add this environment secret via Antigravity \`/credentials\`.`
  if (label)
    return `**Credential:** ${escapeMarkdownText(label)} — add this environment secret via Antigravity \`/credentials\`.`
  return '**Credential:** Add this environment secret via Antigravity `/credentials`.'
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
  if (!AGENT_EMBED_SRC_RE.test(src) || hasAsciiControlChar(src) || AGENT_EMBED_UNC_RE.test(src))
    return null

  const pathPart = src.slice('file:///'.length)
  const segments = pathPart.split('/')
  let rawSegment = ''
  for (let i = segments.length - 1; i >= 0; i--) {
    if (segments[i]!.length > 0) {
      rawSegment = segments[i]!
      break
    }
  }
  if (!rawSegment)
    return null
  const filename = escapeMarkdownText(safeDecodePathSegment(rawSegment))
  if (!filename)
    return null
  return `Embedded view ([${filename}](${encodeMarkdownLinkDest(src)}))`
}

function countPrecedingBackslashes(text: string, pos: number, minPos: number): number {
  let count = 0
  let i = pos - 1
  while (i >= minPos && text.charCodeAt(i) === 0x5C) {
    count++
    i--
  }
  return count
}

function findClosingBackticks(text: string, start: number, fenceLen: number): number {
  let pos = start
  while (pos < text.length) {
    const code = text.charCodeAt(pos)
    if (code === 0x0A || code === 0x0D) {
      BLANK_LINE_AT_RE.lastIndex = pos
      if (BLANK_LINE_AT_RE.test(text))
        return -1
      pos++
      continue
    }
    if (code === 0x60) {
      const runStart = pos
      while (pos < text.length && text.charCodeAt(pos) === 0x60)
        pos++
      if (pos - runStart === fenceLen)
        return pos
      continue
    }
    pos++
  }
  return -1
}

function tryMatchCustomTag(text: string, pos: number): { end: number, rewritten: string | null } | null {
  PLUGIN_CARD_RE.lastIndex = pos
  const pluginMatch = PLUGIN_CARD_RE.exec(text)
  if (pluginMatch) {
    const end = PLUGIN_CARD_RE.lastIndex
    if (pluginMatch[0].endsWith('/>')) {
      TRAILING_CLOSE_PLUGIN_RE.lastIndex = end
      if (TRAILING_CLOSE_PLUGIN_RE.test(text))
        return { end: TRAILING_CLOSE_PLUGIN_RE.lastIndex, rewritten: null }
    }
    return { end, rewritten: formatPluginCard(pluginMatch[1] ?? pluginMatch[2] ?? '') }
  }

  const credMatch = parseCustomTag(text, pos, 'credential-card', false, true, TRAILING_CLOSE_CREDENTIAL_RE)
  if (credMatch) {
    if (credMatch.selfClosing) {
      TRAILING_CLOSE_CREDENTIAL_RE.lastIndex = credMatch.end
      if (TRAILING_CLOSE_CREDENTIAL_RE.test(text))
        return { end: TRAILING_CLOSE_CREDENTIAL_RE.lastIndex, rewritten: null }
    }
    return { end: credMatch.end, rewritten: formatCredentialCard(credMatch.attrs) }
  }

  const autoMatch = parseCustomTag(text, pos, 'automation-card', true, false, TRAILING_CLOSE_AUTOMATION_RE)
  if (autoMatch) {
    if (autoMatch.selfClosing) {
      TRAILING_CLOSE_AUTOMATION_RE.lastIndex = autoMatch.end
      if (TRAILING_CLOSE_AUTOMATION_RE.test(text))
        return { end: TRAILING_CLOSE_AUTOMATION_RE.lastIndex, rewritten: null }
    }
    return { end: autoMatch.end, rewritten: formatAutomationCard(autoMatch.attrs) }
  }

  const embedMatch = parseCustomTag(text, pos, 'agent-embed', true, false, TRAILING_CLOSE_AGENT_EMBED_RE)
  if (embedMatch) {
    if (embedMatch.selfClosing) {
      TRAILING_CLOSE_AGENT_EMBED_RE.lastIndex = embedMatch.end
      if (TRAILING_CLOSE_AGENT_EMBED_RE.test(text))
        return { end: TRAILING_CLOSE_AGENT_EMBED_RE.lastIndex, rewritten: null }
    }
    return { end: embedMatch.end, rewritten: formatAgentEmbed(embedMatch.attrs) }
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

// Pass 1: Tag-aware inline code scan and custom tag rewriting.
function scanProseAndCustomTags(text: string): ProseToken[] {
  const tokens: ProseToken[] = []
  let plainStart = 0
  let segmentMin = 0
  let pos = 0

  while (pos < text.length) {
    const code = text.charCodeAt(pos)
    if (code === 0x60) {
      if (countPrecedingBackslashes(text, pos, segmentMin) % 2 === 1) {
        pos++
        continue
      }
      const runStart = pos
      while (pos < text.length && text.charCodeAt(pos) === 0x60)
        pos++
      const fenceLen = pos - runStart
      const closeEnd = findClosingBackticks(text, pos, fenceLen)
      if (closeEnd !== -1) {
        if (runStart > plainStart)
          tokens.push({ text: text.slice(plainStart, runStart), isProtected: false })
        tokens.push({ text: text.slice(runStart, closeEnd), isProtected: true })
        pos = closeEnd
        plainStart = pos
        segmentMin = pos
      }
      continue
    }

    if (code === 0x3C) {
      const tag = tryMatchCustomTag(text, pos)
      if (tag) {
        if (tag.rewritten !== null) {
          if (pos > plainStart)
            tokens.push({ text: text.slice(plainStart, pos), isProtected: false })
          tokens.push({ text: tag.rewritten, isProtected: true })
          pos = tag.end
          plainStart = pos
          segmentMin = pos
        }
        else {
          pos = tag.end
        }
        continue
      }
    }

    pos++
  }

  if (plainStart < text.length)
    tokens.push({ text: text.slice(plainStart), isProtected: false })

  return coalesceTokens(tokens)
}

interface ConversationLinkMatch {
  endTokenIdx: number
  endOffset: number
  captured: ProseToken[]
  id: string
}

function tryMatchConversationLink(tokens: ProseToken[], startTokenIdx: number, openBracketOffset: number): ConversationLinkMatch | null {
  const captured: ProseToken[] = []
  let curTok = startTokenIdx
  let curOff = openBracketOffset + 1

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
        if (countPrecedingBackslashes(t, i, 0) % 2 === 0)
          return null
      }
      else if (code === 0x5D) {
        if (countPrecedingBackslashes(t, i, 0) % 2 === 0) {
          CONVERSATION_DEST_RE.lastIndex = i + 1
          const destMatch = CONVERSATION_DEST_RE.exec(t)
          if (!destMatch)
            return null
          if (i > curOff)
            captured.push({ text: t.slice(curOff, i), isProtected: false })
          return {
            endTokenIdx: curTok,
            endOffset: CONVERSATION_DEST_RE.lastIndex,
            captured,
            id: destMatch[1]!,
          }
        }
      }
    }

    if (curOff < t.length)
      captured.push({ text: t.slice(curOff), isProtected: false })
    curTok++
    curOff = 0
  }

  return null
}

// Pass 2: Token-aware inline Markdown conversation links [label](conversation://<id>).
function rewriteConversationLinks(tokens: ProseToken[]): ProseToken[] {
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

    const t = tok.text
    let plainStart = offset
    while (offset < t.length) {
      if (t.charCodeAt(offset) === 0x5B) {
        const precededByBang = offset > 0 && t.charCodeAt(offset - 1) === 0x21
        const escaped = countPrecedingBackslashes(t, offset, 0) % 2 === 1
        if (!precededByBang && !escaped) {
          const match = tryMatchConversationLink(tokens, tokenIdx, offset)
          if (match) {
            if (offset > plainStart)
              out.push({ text: t.slice(plainStart, offset), isProtected: false })

            const shortId = shortConversationId(match.id)
            const labelText = match.captured.map(piece => piece.text).join('')
            const trimmedLabel = trimAsciiSpace(labelText)
            if (trimmedLabel.length === 0) {
              out.push({ text: `conversation ${shortId}`, isProtected: false })
            }
            else if (toAsciiLower(trimmedLabel).includes(toAsciiLower(shortId))) {
              for (const piece of match.captured)
                out.push(piece)
            }
            else {
              for (const piece of match.captured)
                out.push(piece)
              out.push({ text: ` (${shortId})`, isProtected: false })
            }

            if (match.endTokenIdx !== tokenIdx) {
              tokenIdx = match.endTokenIdx
              offset = match.endOffset
              plainStart = offset
              break
            }
            offset = match.endOffset
            plainStart = offset
            continue
          }
        }
      }
      offset++
    }

    if (offset >= t.length && tokenIdx < tokens.length && tokens[tokenIdx] === tok) {
      if (plainStart < t.length)
        out.push({ text: t.slice(plainStart), isProtected: false })
      tokenIdx++
      offset = 0
    }
  }

  return coalesceTokens(out)
}

// Pass 3: Per-prose-token cci: and <conversation://<id>> rewrites.
function rewriteCciAndConversationAutolinks(tokens: ProseToken[]): ProseToken[] {
  let atLineStart = true
  const out: ProseToken[] = []

  for (const tok of tokens) {
    let nextText = tok.text
    if (!tok.isProtected) {
      nextText = nextText.replace(CCI_INLINE_LINK_RE, '$1$2')
      nextText = nextText.replace(CCI_REF_DEF_RE, (match, prefix: string, scheme: string, offset: number, source: string) => {
        if (offset === 0 ? !atLineStart : source.charCodeAt(offset - 1) !== 0x0A)
          return match
        return `${prefix}${scheme}`
      })
      nextText = nextText.replace(CCI_AUTOLINK_RE, '$1$2')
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
  let current: LogicalLine = { pieces: [], ending: '', hasProtected: false }
  let hasContent = false

  for (const tok of tokens) {
    if (tok.isProtected) {
      current.pieces.push({ kind: 'protected', text: tok.text })
      current.hasProtected = true
      hasContent = true
      continue
    }

    let pos = 0
    while (pos < tok.text.length) {
      const nl = tok.text.indexOf('\n', pos)
      if (nl === -1) {
        current.pieces.push({ kind: 'text', text: tok.text.slice(pos) })
        hasContent = true
        break
      }
      const hasCr = nl > pos && tok.text.charCodeAt(nl - 1) === 0x0D
      const contentEnd = hasCr
        ? nl - 1
        : nl
      if (contentEnd > pos)
        current.pieces.push({ kind: 'text', text: tok.text.slice(pos, contentEnd) })
      current.ending = hasCr
        ? '\r\n'
        : '\n'
      lines.push(current)
      current = { pieces: [], ending: '', hasProtected: false }
      hasContent = false
      pos = nl + 1
    }
  }

  if (hasContent || lines.length === 0)
    lines.push(current)

  return lines
}

function trimTrailingHorizontalSpace(text: string): { trimmed: string, removed: boolean } {
  let end = text.length
  while (end > 0) {
    const code = text.charCodeAt(end - 1)
    if (code !== 0x20 && code !== 0x09)
      break
    end--
  }
  return {
    trimmed: text.slice(0, end),
    removed: end < text.length,
  }
}

function trimLeadingHorizontalSpace(text: string): { trimmed: string, removed: boolean } {
  let start = 0
  while (start < text.length) {
    const code = text.charCodeAt(start)
    if (code !== 0x20 && code !== 0x09)
      break
    start++
  }
  return {
    trimmed: text.slice(start),
    removed: start > 0,
  }
}

function stripGoalMarkersFromLine(line: LogicalLine): { text: string, removed: boolean } {
  const expanded: LinePiece[] = []
  let hasMarker = false

  for (const piece of line.pieces) {
    if (piece.kind !== 'text') {
      expanded.push(piece)
      continue
    }
    GOAL_MARKER_RE.lastIndex = 0
    let last = 0
    let match: RegExpExecArray | null
    while ((match = GOAL_MARKER_RE.exec(piece.text)) !== null) {
      hasMarker = true
      if (match.index > last)
        expanded.push({ kind: 'text', text: piece.text.slice(last, match.index) })
      expanded.push({ kind: 'marker' })
      last = GOAL_MARKER_RE.lastIndex
    }
    if (last < piece.text.length)
      expanded.push({ kind: 'text', text: piece.text.slice(last) })
  }

  if (!hasMarker) {
    let raw = ''
    for (const piece of line.pieces) {
      if (piece.kind !== 'marker')
        raw += piece.text
    }
    return { text: raw, removed: false }
  }

  if (!line.hasProtected) {
    const allSpace = expanded.every(piece => piece.kind === 'marker' || (piece.kind === 'text' && HORIZONTAL_SPACE_ONLY_RE.test(piece.text)))
    if (allSpace)
      return { text: '', removed: true }
  }

  // Group maximal runs of markers and horizontal-whitespace-only text pieces that contain a marker.
  const out: { kind: 'protected' | 'text', text: string }[] = []
  let i = 0
  while (i < expanded.length) {
    const isSpaceOrMarker = (p: LinePiece) => p.kind === 'marker' || (p.kind === 'text' && HORIZONTAL_SPACE_ONLY_RE.test(p.text))
    if (isSpaceOrMarker(expanded[i]!)) {
      let j = i
      let runHasMarker = false
      let runHasSpace = false
      while (j < expanded.length && isSpaceOrMarker(expanded[j]!)) {
        const p = expanded[j]!
        if (p.kind === 'marker')
          runHasMarker = true
        else if (p.kind === 'text' && p.text.length > 0)
          runHasSpace = true
        j++
      }
      if (!runHasMarker) {
        for (let k = i; k < j; k++) {
          const p = expanded[k]!
          if (p.kind === 'text')
            out.push({ kind: 'text', text: p.text })
        }
        i = j
        continue
      }

      // Trim trailing horizontal space from the immediately preceding text piece.
      const prev = out[out.length - 1]
      if (prev && prev.kind === 'text') {
        const { trimmed, removed } = trimTrailingHorizontalSpace(prev.text)
        if (removed)
          runHasSpace = true
        prev.text = trimmed
        if (prev.text.length === 0)
          out.pop()
      }

      // Peek at the immediately following piece and trim leading horizontal space if text.
      let nextTextPiece: string | null = null
      if (j < expanded.length && expanded[j]!.kind === 'text') {
        const nextPiece = expanded[j] as { kind: 'text', text: string }
        const { trimmed, removed } = trimLeadingHorizontalSpace(nextPiece.text)
        if (removed)
          runHasSpace = true
        nextTextPiece = trimmed
        j++
      }

      const hasBefore = out.length > 0
      const hasAfter = (nextTextPiece !== null && nextTextPiece.length > 0) || j < expanded.length
      if (hasBefore && hasAfter && runHasSpace)
        out.push({ kind: 'text', text: ' ' })
      if (nextTextPiece !== null && nextTextPiece.length > 0)
        out.push({ kind: 'text', text: nextTextPiece })

      i = j
      continue
    }

    const piece = expanded[i]!
    if (piece.kind !== 'marker')
      out.push({ kind: piece.kind, text: piece.text })
    i++
  }

  return {
    text: out.map(p => p.text).join(''),
    removed: false,
  }
}

// Pass 4: Single-line goal marker stripping with leftover blank-line collapsing.
function stripGoalMarkers(tokens: ProseToken[], atDocStart: boolean, atDocEnd: boolean): string {
  const hasAnyGoalMarker = tokens.some(tok => !tok.isProtected && GOAL_MARKER_TEST_RE.test(tok.text))
  if (!hasAnyGoalMarker)
    return tokens.map(tok => tok.text).join('')

  const logicalLines = splitTokensIntoLogicalLines(tokens)
  const processed = logicalLines.map((line) => {
    const res = stripGoalMarkersFromLine(line)
    const isBlank = !res.removed && !line.hasProtected && HORIZONTAL_SPACE_ONLY_RE.test(res.text)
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

    // Group contiguous blank and removed lines.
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
  const pass2 = rewriteConversationLinks(pass1)
  const pass3 = rewriteCciAndConversationAutolinks(pass2)
  return stripGoalMarkers(pass3, atDocStart, atDocEnd)
}

export function preprocessAntigravityPlannerMarkdown(text: string): string {
  if (!FAST_PATH_TRIGGER_RE.test(text))
    return text

  const blocks = splitFencedCodeBlocks(text)
  let out = ''
  for (let i = 0; i < blocks.length; i++) {
    const block = blocks[i]!
    out += block.isFenced
      ? block.text
      : preprocessProseBlock(block.text, i === 0, i === blocks.length - 1)
  }
  return out
}
