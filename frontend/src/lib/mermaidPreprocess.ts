// Worker-side Mermaid source preprocessor.
//
// Runs before `pele/lazy`'s `renderAsync()` to enforce two policies:
// 1. Strip author chart-series palette overrides (`themeVariables` pie/git/
//    cScale/venn/xyChart.plotColorPalette) across both `%%{init:...}%%`
//    directives and YAML frontmatter, while keeping layout options and
//    node-level `classDef` / `style` / `linkStyle` / `rect` / `box` accents.
// 2. Normalize quoted Windows drive-letter backslash paths inside `click`
//    statements (`"C:\repo\app.ts"` -> `"C:/repo/app.ts"`) before Pele's URL
//    sanitizer strips `\r`, `\n`, and `\t` sequences.

const FORBIDDEN_KEYS = new Set(['__proto__', 'constructor', 'prototype'])

const SERIES_OVERRIDE_KEYS = new Set([
  'pie1',
  'pie2',
  'pie3',
  'pie4',
  'pie5',
  'pie6',
  'pie7',
  'pie8',
  'git0',
  'git1',
  'git2',
  'git3',
  'git4',
  'git5',
  'git6',
  'git7',
  'cScale0',
  'cScale1',
  'cScale2',
  'cScale3',
  'cScale4',
  'cScale5',
  'cScale6',
  'cScale7',
  'cScale8',
  'venn1',
  'venn2',
  'venn3',
  'venn4',
  'venn5',
  'venn6',
  'venn7',
  'venn8',
])

// Matches Mermaid `%%{...}%%` directives (including unclosed EOF `%%{...` forms).
const DIRECTIVE_RE = /%%\{([\s\S]*?)(?:\}%%|$)/g
const DIRECTIVE_NAME_RE = /^([a-z]+)/i

// Matches quoted Windows drive-letter backslash paths inside `click` lines.
const WINDOWS_CLICK_PATH_RE = /^([ \t]*click\b[^\r\n]*?)"([A-Za-z]:\\[^"\r\n]*)"/gm

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function countNewlines(text: string): number {
  let count = 0
  for (let i = 0; i < text.length; i++) {
    if (text.charCodeAt(i) === 10)
      count++
  }
  return count
}

function detectEol(text: string): string {
  return text.includes('\r\n')
    ? '\r\n'
    : '\n'
}

/**
 * Convert single-quoted JSON strings (`'...'`) into double-quoted JSON strings
 * without touching double-quoted strings, so apostrophes inside double quotes
 * stay intact and valid single-quoted Mermaid init directives parse cleanly.
 */
function normalizeDirectiveJsonQuotes(raw: string): string {
  let out = ''
  let i = 0
  while (i < raw.length) {
    const ch = raw[i]!
    if (ch === '"') {
      out += ch
      i++
      while (i < raw.length) {
        const cur = raw[i]!
        out += cur
        i++
        if (cur === '\\' && i < raw.length) {
          out += raw[i]!
          i++
        }
        else if (cur === '"') {
          break
        }
      }
      continue
    }
    if (ch === '\'') {
      out += '"'
      i++
      while (i < raw.length) {
        const cur = raw[i]!
        i++
        if (cur === '\\' && i < raw.length) {
          const next = raw[i]!
          i++
          if (next === '\'')
            out += '\''
          else
            out += `\\${next}`
        }
        else if (cur === '\'') {
          out += '"'
          break
        }
        else if (cur === '"') {
          out += '\\"'
        }
        else {
          out += cur
        }
      }
      continue
    }
    out += ch
    i++
  }
  return out
}

/**
 * Clone a parsed JSON value while discarding prototype-pollution keys
 * (`__proto__`, `constructor`, `prototype`).
 */
function cloneSafeJson(value: unknown): unknown {
  if (Array.isArray(value))
    return value.map(cloneSafeJson)
  if (!isPlainObject(value))
    return value
  const out: Record<string, unknown> = Object.create(null) as Record<string, unknown>
  for (const key of Object.keys(value)) {
    if (FORBIDDEN_KEYS.has(key))
      continue
    out[key] = cloneSafeJson(value[key])
  }
  return out
}

/**
 * Strip series palette overrides from a parsed `themeVariables` object in place.
 * Returns true if any override key was removed.
 */
function stripThemeVariablesObject(themeVars: Record<string, unknown>): boolean {
  let changed = false
  for (const key of Object.keys(themeVars)) {
    if (SERIES_OVERRIDE_KEYS.has(key)) {
      delete themeVars[key]
      changed = true
    }
  }
  const xyChart = themeVars.xyChart
  if (isPlainObject(xyChart) && 'plotColorPalette' in xyChart) {
    delete xyChart.plotColorPalette
    changed = true
    if (Object.keys(xyChart).length === 0)
      delete themeVars.xyChart
  }
  return changed
}

/** Strip series palette overrides from a parsed init directive config object. */
function stripConfigObject(obj: Record<string, unknown>): boolean {
  let changed = false
  if (isPlainObject(obj.themeVariables)) {
    if (stripThemeVariablesObject(obj.themeVariables)) {
      changed = true
      if (Object.keys(obj.themeVariables).length === 0)
        delete obj.themeVariables
    }
  }
  if (isPlainObject(obj.config) && isPlainObject(obj.config.themeVariables)) {
    if (stripThemeVariablesObject(obj.config.themeVariables)) {
      changed = true
      if (Object.keys(obj.config.themeVariables).length === 0)
        delete obj.config.themeVariables
      if (Object.keys(obj.config).length === 0)
        delete obj.config
    }
  }
  return changed
}

function stripDirectives(source: string): string {
  if (!source.includes('%%{'))
    return source
  const eol = detectEol(source)
  DIRECTIVE_RE.lastIndex = 0
  return source.replace(DIRECTIVE_RE, (fullMatch, inner: string) => {
    const trimmedInner = inner.trimStart()
    const nameMatch = DIRECTIVE_NAME_RE.exec(trimmedInner)
    if (!nameMatch)
      return fullMatch
    const directive = nameMatch[1]!.toLowerCase()
    if (directive !== 'init' && directive !== 'initialize')
      return fullMatch
    let rest = trimmedInner.slice(nameMatch[0].length).trimStart()
    if (rest.startsWith(':'))
      rest = rest.slice(1).trimStart()
    if (!rest)
      return fullMatch

    const normalizedBody = normalizeDirectiveJsonQuotes(rest.trimEnd())
    let parsed: unknown
    try {
      parsed = JSON.parse(normalizedBody)
    }
    catch {
      // Unclosed EOF directive with `}` present but trailing `%%` omitted:
      // `jsonBody` absorbs the outer `}` of `%%{...}`. Retry without that outer `}`.
      if (!fullMatch.trimEnd().endsWith('}%%') && normalizedBody.endsWith('}')) {
        try {
          parsed = JSON.parse(normalizedBody.slice(0, -1).trim())
        }
        catch {
          return fullMatch
        }
      }
      else {
        return fullMatch
      }
    }
    if (!isPlainObject(parsed))
      return fullMatch

    const safe = cloneSafeJson(parsed) as Record<string, unknown>
    if (!stripConfigObject(safe))
      return fullMatch

    const newlines = countNewlines(fullMatch)
    const pad = newlines > 0
      ? eol.repeat(newlines)
      : ''
    if (Object.keys(safe).length === 0)
      return pad
    return `%%{init: ${JSON.stringify(safe)}}%%${pad}`
  })
}

/** Strip surrounding single or double quotes from a YAML mapping key. */
function unquoteYamlKey(rawKey: string): string {
  const trimmed = rawKey.trim()
  if (trimmed.length >= 2) {
    const first = trimmed[0]
    const last = trimmed[trimmed.length - 1]
    if (first === '"' && last === '"') {
      try {
        const parsed: unknown = JSON.parse(trimmed)
        if (typeof parsed === 'string')
          return parsed
      }
      catch {
        return trimmed.slice(1, -1)
      }
    }
    if (first === '\'' && last === '\'')
      return trimmed.slice(1, -1).replace(/''/g, '\'')
  }
  return trimmed
}

/**
 * Parse a YAML mapping line (`key: value` or `"key": value` or `'key': value`).
 * Returns null if the line does not open a mapping entry.
 */
function parseYamlMappingLine(line: string): { key: string, rawKey: string, rest: string } | null {
  let i = 0
  while (i < line.length && (line[i] === ' ' || line[i] === '\t'))
    i++
  if (i >= line.length || line[i] === '#')
    return null

  const start = i
  if (line[i] === '"' || line[i] === '\'') {
    const quote = line[i]!
    i++
    while (i < line.length) {
      const ch = line[i]!
      if (quote === '"' && ch === '\\') {
        i += 2
        continue
      }
      if (quote === '\'' && ch === '\'' && line[i + 1] === '\'') {
        i += 2
        continue
      }
      i++
      if (ch === quote)
        break
    }
    const rawKey = line.slice(start, i)
    while (i < line.length && (line[i] === ' ' || line[i] === '\t'))
      i++
    if (line[i] !== ':')
      return null
    const afterColon = line[i + 1]
    if (afterColon !== undefined && afterColon !== ' ' && afterColon !== '\t' && afterColon !== '\r')
      return null
    return {
      key: unquoteYamlKey(rawKey),
      rawKey,
      rest: line.slice(i + 1),
    }
  }

  // Unquoted key: scan until `:` followed by whitespace or end-of-line.
  while (i < line.length) {
    if (line[i] === ':') {
      const next = line[i + 1]
      if (next === undefined || next === ' ' || next === '\t' || next === '\r') {
        const rawKey = line.slice(start, i).trimEnd()
        if (!rawKey)
          return null
        return {
          key: rawKey,
          rawKey,
          rest: line.slice(i + 1),
        }
      }
    }
    i++
  }
  return null
}

interface YamlFlowFrame {
  kind: '{' | '['
  seenColon: boolean
}

interface YamlFlowScanState {
  quote: '"' | '\'' | null
  expectTokenStart: boolean
  afterQuotedToken: boolean
  frames: YamlFlowFrame[]
}

function createYamlFlowScanState(insideRootMapping: boolean): YamlFlowScanState {
  return {
    quote: null,
    expectTokenStart: true,
    afterQuotedToken: false,
    frames: insideRootMapping
      ? [
          { kind: '{', seenColon: false },
        ]
      : [],
  }
}

function isFlowColonSeparator(text: string, index: number, afterQuotedToken: boolean): boolean {
  if (afterQuotedToken)
    return true
  const next = text[index + 1]
  return next === undefined || /[\s,[\]{}]/.test(next)
}

/**
 * Advance YAML flow token/container state for one non-quote, non-comment
 * character outside quotes. Matches Pele's `C()` flow parser, which opens `{`,
 * `[`, and quoted scalars only at token start, treats cross-container `}`/`]`
 * as plain-scalar characters inside open containers, and treats `:` as a
 * separator only once per mapping entry. Returns `false` when a closing `}` or
 * `]` closes past `minFrameDepth` or appears where a delimiter is required.
 */
function advanceUnquotedFlowChar(
  state: YamlFlowScanState,
  text: string,
  index: number,
  minFrameDepth = 0,
): boolean {
  const ch = text[index]!
  if (ch === ' ' || ch === '\t' || ch === '\n' || ch === '\r')
    return true
  if (state.expectTokenStart && (ch === '{' || ch === '[')) {
    state.frames.push({ kind: ch, seenColon: false })
    state.expectTokenStart = true
    state.afterQuotedToken = false
    return true
  }
  if (ch === '}' || ch === ']') {
    const expected: '{' | '[' = ch === '}'
      ? '{'
      : '['
    const top = state.frames[state.frames.length - 1]
    if (top?.kind === expected) {
      if (state.frames.length <= minFrameDepth)
        return false
      state.frames.pop()
      state.expectTokenStart = false
      state.afterQuotedToken = true
      return true
    }
    const wasAfterQuoted = state.afterQuotedToken
    state.expectTokenStart = false
    state.afterQuotedToken = false
    return top !== undefined && !wasAfterQuoted
  }
  if (ch === ',') {
    const top = state.frames[state.frames.length - 1]
    if (top?.kind === '{')
      top.seenColon = false
    state.expectTokenStart = true
    state.afterQuotedToken = false
    return true
  }
  if (ch === ':') {
    const top = state.frames[state.frames.length - 1]
    if (top?.kind === '{' && !top.seenColon && isFlowColonSeparator(text, index, state.afterQuotedToken)) {
      top.seenColon = true
      state.expectTokenStart = true
      state.afterQuotedToken = false
      return true
    }
    state.expectTokenStart = false
    state.afterQuotedToken = false
    return true
  }
  state.expectTokenStart = false
  state.afterQuotedToken = false
  return true
}

/** Split a top-level YAML flow mapping `{ ... }` into raw `key: value` entries. */
function splitFlowEntries(inner: string): string[] | null {
  const entries: string[] = []
  const state = createYamlFlowScanState(true)
  let start = 0

  for (let i = 0; i < inner.length; i++) {
    const ch = inner[i]!
    if (state.quote !== null) {
      if (state.quote === '"' && ch === '\\') {
        if (i + 1 < inner.length)
          i++
        continue
      }
      if (state.quote === '\'' && ch === '\'' && inner[i + 1] === '\'') {
        i++
        continue
      }
      if (ch === state.quote) {
        state.quote = null
        state.expectTokenStart = false
        state.afterQuotedToken = true
      }
      continue
    }
    if (state.expectTokenStart && (ch === '"' || ch === '\'')) {
      state.quote = ch
      state.expectTokenStart = false
      state.afterQuotedToken = false
      continue
    }
    if (ch === ',' && state.frames.length === 1) {
      entries.push(inner.slice(start, i))
      start = i + 1
    }
    if (!advanceUnquotedFlowChar(state, inner, i, 1))
      return null
  }
  if (state.quote !== null || state.frames.length !== 1)
    return null
  const tail = inner.slice(start)
  if (tail.trim() !== '')
    entries.push(tail)
  return entries
}

/** Find the colon separating key and value in one flow-mapping entry. */
function splitFlowKeyValue(entry: string): { rawKey: string, key: string, value: string } | null {
  const trimmed = entry.trim()
  if (!trimmed)
    return null
  let i = 0
  if (trimmed[0] === '"' || trimmed[0] === '\'') {
    const quote = trimmed[0]
    i = 1
    while (i < trimmed.length) {
      const ch = trimmed[i]!
      if (quote === '"' && ch === '\\') {
        i += 2
        continue
      }
      if (quote === '\'' && ch === '\'' && trimmed[i + 1] === '\'') {
        i += 2
        continue
      }
      i++
      if (ch === quote)
        break
    }
    const rawKey = trimmed.slice(0, i)
    while (i < trimmed.length && /\s/.test(trimmed[i]!))
      i++
    if (trimmed[i] !== ':')
      return null
    return {
      rawKey,
      key: unquoteYamlKey(rawKey),
      value: trimmed.slice(i + 1).trim(),
    }
  }
  const colonIdx = trimmed.indexOf(':')
  if (colonIdx <= 0)
    return null
  const rawKey = trimmed.slice(0, colonIdx).trim()
  return {
    rawKey,
    key: unquoteYamlKey(rawKey),
    value: trimmed.slice(colonIdx + 1).trim(),
  }
}

/** Remove YAML `#` comments outside quoted strings in a flow mapping body. */
function stripFlowComments(text: string): string {
  if (!text.includes('#'))
    return text
  let out = ''
  const state = createYamlFlowScanState(true)
  for (let i = 0; i < text.length; i++) {
    const ch = text[i]!
    if (state.quote !== null) {
      out += ch
      if (state.quote === '"' && ch === '\\' && i + 1 < text.length) {
        out += text[++i]!
        continue
      }
      if (state.quote === '\'' && ch === '\'' && text[i + 1] === '\'') {
        out += text[++i]!
        continue
      }
      if (ch === state.quote) {
        state.quote = null
        state.expectTokenStart = false
        state.afterQuotedToken = true
      }
      continue
    }
    if (state.expectTokenStart && (ch === '"' || ch === '\'')) {
      state.quote = ch
      state.expectTokenStart = false
      state.afterQuotedToken = false
      out += ch
      continue
    }
    if (ch === '#' && (i === 0 || /\s/.test(text[i - 1]!))) {
      while (i < text.length && text[i] !== '\n' && text[i] !== '\r')
        i++
      if (i < text.length)
        out += text[i]!
      continue
    }
    advanceUnquotedFlowChar(state, text, i, 1)
    out += ch
  }
  return out
}

/** Collapse unquoted line breaks and surrounding horizontal whitespace in a flow value to single spaces. */
function collapseFlowWhitespace(text: string): string {
  if (!text.includes('\n') && !text.includes('\r'))
    return text
  let out = ''
  const state = createYamlFlowScanState(false)
  for (let i = 0; i < text.length; i++) {
    const ch = text[i]!
    if (state.quote !== null) {
      out += ch
      if (state.quote === '"' && ch === '\\' && i + 1 < text.length) {
        out += text[++i]!
        continue
      }
      if (state.quote === '\'' && ch === '\'' && text[i + 1] === '\'') {
        out += text[++i]!
        continue
      }
      if (ch === state.quote) {
        state.quote = null
        state.expectTokenStart = false
        state.afterQuotedToken = true
      }
      continue
    }
    if (state.expectTokenStart && (ch === '"' || ch === '\'')) {
      state.quote = ch
      state.expectTokenStart = false
      state.afterQuotedToken = false
      out += ch
      continue
    }
    if (ch === '\n' || ch === '\r') {
      out = out.replace(/[ \t]+$/, '')
      while (i + 1 < text.length && (text[i + 1] === ' ' || text[i + 1] === '\t' || text[i + 1] === '\n' || text[i + 1] === '\r'))
        i++
      if (out.length > 0 && i + 1 < text.length)
        out += ' '
      continue
    }
    advanceUnquotedFlowChar(state, text, i)
    out += ch
  }
  return out
}

type FlowScope = 'root' | 'config' | 'themeVariables' | 'xyChart'

function childFlowScope(scope: FlowScope, key: string): FlowScope | null {
  if (scope === 'root') {
    if (key === 'config' || key === 'themeVariables')
      return key
    return null
  }
  if (scope === 'config') {
    return key === 'themeVariables'
      ? 'themeVariables'
      : null
  }
  if (scope === 'themeVariables') {
    return key === 'xyChart'
      ? 'xyChart'
      : null
  }
  return null
}

/** Clean a YAML inline flow mapping `{ ... }` according to its scope. */
function cleanFlowMapping(rawFlow: string, scope: FlowScope): { text: string, changed: boolean } {
  const trimmed = rawFlow.trim()
  if (!trimmed.startsWith('{') || !trimmed.endsWith('}'))
    return { text: rawFlow, changed: false }

  const entries = splitFlowEntries(stripFlowComments(trimmed.slice(1, -1)))
  if (entries === null)
    return { text: rawFlow, changed: false }

  let changed = false
  const kept: string[] = []

  for (const entry of entries) {
    if (entry.trim() === '')
      continue
    const parsed = splitFlowKeyValue(entry)
    if (!parsed) {
      kept.push(collapseFlowWhitespace(entry.trim()))
      continue
    }
    const { rawKey, key, value } = parsed
    if (FORBIDDEN_KEYS.has(key)) {
      changed = true
      continue
    }
    if ((scope === 'xyChart' && key === 'plotColorPalette')
      || (scope === 'themeVariables' && SERIES_OVERRIDE_KEYS.has(key))) {
      changed = true
      continue
    }
    const nestedScope = childFlowScope(scope, key)
    if (nestedScope !== null && value.startsWith('{') && value.endsWith('}')) {
      const sub = cleanFlowMapping(value, nestedScope)
      if (sub.changed) {
        changed = true
        if (sub.text !== '{}')
          kept.push(`${rawKey}: ${sub.text}`)
        continue
      }
    }
    const collapsedValue = collapseFlowWhitespace(value)
    kept.push(collapsedValue === ''
      ? `${rawKey}:`
      : `${rawKey}: ${collapsedValue}`)
  }

  if (!changed)
    return { text: rawFlow, changed: false }
  return {
    text: kept.length === 0
      ? '{}'
      : `{ ${kept.join(', ')} }`,
    changed: true,
  }
}

/**
 * Find a leading YAML frontmatter block matching Pele's `fn()` rules, including
 * uniformly space/tab-indented `---` delimiters and `\r\n` or `\n` line endings.
 */
function findFrontmatterRange(source: string): { indent: string, bodyStart: number, bodyEnd: number } | null {
  let indentEnd = 0
  while (indentEnd < source.length && (source[indentEnd] === ' ' || source[indentEnd] === '\t'))
    indentEnd++
  const indent = source.slice(0, indentEnd)
  if (!source.startsWith('---', indentEnd))
    return null

  let pos = indentEnd + 3
  while (pos < source.length && (source[pos] === ' ' || source[pos] === '\t'))
    pos++
  if (source[pos] === '\r' && source[pos + 1] === '\n')
    pos += 2
  else if (source[pos] === '\n' || source[pos] === '\r')
    pos += 1
  else
    return null

  const bodyStart = pos
  const closeMarker = `${indent}---`
  let lineStart = bodyStart
  while (lineStart <= source.length) {
    let lineEnd = lineStart
    while (lineEnd < source.length && source[lineEnd] !== '\n' && source[lineEnd] !== '\r')
      lineEnd++
    const line = source.slice(lineStart, lineEnd)
    if (line.startsWith(closeMarker)) {
      const trailing = line.slice(closeMarker.length)
      if (/^[ \t]*$/.test(trailing))
        return { indent, bodyStart, bodyEnd: lineStart }
    }
    if (lineEnd >= source.length)
      break
    lineStart = source[lineEnd] === '\r' && source[lineEnd + 1] === '\n'
      ? lineEnd + 2
      : lineEnd + 1
  }
  return null
}

/** Count balanced braces across lines starting at a flow mapping `{`. */
function collectBalancedFlowLines(
  lines: readonly string[],
  startIndex: number,
  initialValue: string,
): { endIndex: number, flowText: string, trailingComment: string } | null {
  const state = createYamlFlowScanState(false)
  let acc = ''

  for (let idx = startIndex; idx < lines.length; idx++) {
    const chunk = idx === startIndex
      ? initialValue
      : `\n${lines[idx]!}`
    for (let i = 0; i < chunk.length; i++) {
      const ch = chunk[i]!
      if (state.quote !== null) {
        if (state.quote === '"' && ch === '\\') {
          if (i + 1 < chunk.length)
            i++
          continue
        }
        if (state.quote === '\'' && ch === '\'' && chunk[i + 1] === '\'') {
          i++
          continue
        }
        if (ch === state.quote) {
          state.quote = null
          state.expectTokenStart = false
          state.afterQuotedToken = true
        }
        continue
      }
      if (ch === '#' && (i === 0 || /\s/.test(chunk[i - 1]!)))
        break
      if (state.expectTokenStart && (ch === '"' || ch === '\'')) {
        state.quote = ch
        state.expectTokenStart = false
        state.afterQuotedToken = false
        continue
      }
      if (!advanceUnquotedFlowChar(state, chunk, i))
        return null
      if (ch === '}' && state.frames.length === 0) {
        const flowText = acc + chunk.slice(0, i + 1)
        const trailingComment = chunk.slice(i + 1)
        if (trailingComment.trim() !== '' && !trailingComment.trimStart().startsWith('#'))
          return null
        return { endIndex: idx, flowText, trailingComment }
      }
    }
    acc += chunk
  }
  return null
}

/** Write a cleaned flow mapping back across its original line span so line count stays unchanged. */
function writeCleanedFlowLines(
  outLines: string[],
  startIndex: number,
  endIndex: number,
  prefix: string,
  continuationIndent: string,
  cleanedText: string,
  trailingComment: string,
): void {
  const parts = cleanedText.split('\n')
  for (let offset = 0; offset <= endIndex - startIndex; offset++) {
    const targetIdx = startIndex + offset
    if (offset < parts.length) {
      const linePrefix = offset === 0
        ? prefix
        : continuationIndent
      const lineSuffix = offset === parts.length - 1
        ? trailingComment
        : ''
      outLines[targetIdx] = `${linePrefix}${parts[offset]!}${lineSuffix}`
    }
    else {
      outLines[targetIdx] = ''
    }
  }
}

const YAML_BLOCK_SCALAR_RE = /^[|>][-+0-9]*\s*(?:#.*)?$/

function startsYamlFlowOrQuoted(value: string): boolean {
  const first = value[0]
  return first === '{' || first === '[' || first === '"' || first === '\''
}

function isYamlFlowOrQuotedOpen(state: YamlFlowScanState): boolean {
  return state.frames.length > 0 || state.quote !== null
}

/** Advance flow-collection/quoted-scalar state across one YAML line, stopping at unquoted `#` comments. */
function advanceYamlFlowLine(state: YamlFlowScanState, line: string): void {
  for (let i = 0; i < line.length; i++) {
    const ch = line[i]!
    if (state.quote !== null) {
      if (state.quote === '"' && ch === '\\') {
        if (i + 1 < line.length)
          i++
        continue
      }
      if (state.quote === '\'' && ch === '\'' && line[i + 1] === '\'') {
        i++
        continue
      }
      if (ch === state.quote) {
        state.quote = null
        state.expectTokenStart = false
        state.afterQuotedToken = true
      }
      continue
    }
    if (ch === '#' && (i === 0 || /\s/.test(line[i - 1]!)))
      break
    if (state.expectTokenStart && (ch === '"' || ch === '\'')) {
      state.quote = ch
      state.expectTokenStart = false
      state.afterQuotedToken = false
      continue
    }
    advanceUnquotedFlowChar(state, line, i)
  }
}

type NestedYamlValue
  = | { kind: 'empty' }
    | { kind: 'flowOrQuoted', text: string }
    | { kind: 'scalar', ownerIndent: number, isBlock: boolean }

/** Classify a nested YAML line under a stripped empty mapping key, matching Pele's `D()` and `K()`. */
function classifyNestedYamlLine(
  probeLine: string,
  probeTrimmed: string,
  probeIndent: number,
  lineIndent: number,
): NestedYamlValue {
  if (probeTrimmed === '-')
    return { kind: 'empty' }
  if (probeTrimmed.startsWith('- ')) {
    const afterDashRaw = probeLine.slice(probeIndent + 1)
    const afterDashTrimmed = afterDashRaw.trim()
    if (afterDashTrimmed === '' || afterDashTrimmed.startsWith('#'))
      return { kind: 'empty' }
    const inlineMapping = parseYamlMappingLine(afterDashTrimmed)
    if (inlineMapping) {
      const inlineKeyIndent = probeIndent + 1 + (afterDashRaw.length - afterDashRaw.trimStart().length)
      const val = inlineMapping.rest.trim()
      if (val === '' || val.startsWith('#'))
        return { kind: 'empty' }
      if (startsYamlFlowOrQuoted(val))
        return { kind: 'flowOrQuoted', text: val }
      return {
        kind: 'scalar',
        ownerIndent: inlineKeyIndent,
        isBlock: YAML_BLOCK_SCALAR_RE.test(val),
      }
    }
    if (startsYamlFlowOrQuoted(afterDashTrimmed))
      return { kind: 'flowOrQuoted', text: afterDashTrimmed }
    return {
      kind: 'scalar',
      ownerIndent: probeIndent,
      isBlock: YAML_BLOCK_SCALAR_RE.test(afterDashTrimmed),
    }
  }
  const subMapping = parseYamlMappingLine(probeLine)
  if (subMapping) {
    const val = subMapping.rest.trim()
    if (val === '' || val.startsWith('#'))
      return { kind: 'empty' }
    if (startsYamlFlowOrQuoted(val))
      return { kind: 'flowOrQuoted', text: val }
    return {
      kind: 'scalar',
      ownerIndent: probeIndent,
      isBlock: YAML_BLOCK_SCALAR_RE.test(val),
    }
  }
  if (startsYamlFlowOrQuoted(probeTrimmed))
    return { kind: 'flowOrQuoted', text: probeTrimmed }
  return {
    kind: 'scalar',
    ownerIndent: Math.max(lineIndent, probeIndent - 1),
    isBlock: YAML_BLOCK_SCALAR_RE.test(probeTrimmed),
  }
}

/**
 * Blank a stripped YAML mapping entry at `startIndex` together with any
 * continuation lines that belong to its value. Returns the last line index
 * consumed.
 */
function blankStrippedYamlEntry(
  dedentedLines: readonly string[],
  outLines: string[],
  startIndex: number,
  lineIndent: number,
  restTrimmed: string,
): number {
  let lastIdx = startIndex
  outLines[startIndex] = ''

  // Inline flow collections (`[...]` / `{...}`) and quoted scalars can close on
  // a line at `probeIndent <= lineIndent` (Pele's `K()` keeps reading until `C()`
  // closes), and `K()` finishes immediately once that value closes.
  if (startsYamlFlowOrQuoted(restTrimmed)) {
    const inlineFlow = createYamlFlowScanState(false)
    advanceYamlFlowLine(inlineFlow, restTrimmed)
    while (isYamlFlowOrQuotedOpen(inlineFlow) && lastIdx + 1 < dedentedLines.length) {
      lastIdx++
      outLines[lastIdx] = ''
      advanceYamlFlowLine(inlineFlow, dedentedLines[lastIdx]!)
    }
    return lastIdx
  }

  const isBlockScalar = YAML_BLOCK_SCALAR_RE.test(restTrimmed)
  const allowsSameIndentSeq = restTrimmed === '' || restTrimmed.startsWith('#')
  let activeFlow: YamlFlowScanState | null = null
  let nestedScalar: { ownerIndent: number, isBlock: boolean } | null = null
  let probe = lastIdx + 1
  while (probe < dedentedLines.length) {
    const probeLine = dedentedLines[probe]!
    const probeTrimmed = probeLine.trim()
    if (activeFlow !== null) {
      outLines[probe] = ''
      lastIdx = probe
      advanceYamlFlowLine(activeFlow, probeLine)
      if (!isYamlFlowOrQuotedOpen(activeFlow))
        activeFlow = null
      probe++
      continue
    }
    if (probeTrimmed === '') {
      probe++
      continue
    }
    let probeIndent = 0
    while (probeIndent < probeLine.length && (probeLine[probeIndent] === ' ' || probeLine[probeIndent] === '\t'))
      probeIndent++
    if (nestedScalar !== null) {
      if (probeIndent > nestedScalar.ownerIndent) {
        if (!probeTrimmed.startsWith('#') || nestedScalar.isBlock) {
          outLines[probe] = ''
          lastIdx = probe
        }
        probe++
        continue
      }
      nestedScalar = null
    }
    const isSameIndentSeq = allowsSameIndentSeq
      && probeIndent === lineIndent
      && (probeTrimmed === '-' || probeTrimmed.startsWith('- '))
    if (probeIndent <= lineIndent && !isSameIndentSeq)
      break
    if (probeTrimmed.startsWith('#')) {
      if (isBlockScalar) {
        outLines[probe] = ''
        lastIdx = probe
      }
      probe++
      continue
    }
    outLines[probe] = ''
    lastIdx = probe
    if (allowsSameIndentSeq) {
      const classified = classifyNestedYamlLine(probeLine, probeTrimmed, probeIndent, lineIndent)
      if (classified.kind === 'flowOrQuoted') {
        const nextFlow = createYamlFlowScanState(false)
        advanceYamlFlowLine(nextFlow, classified.text)
        if (isYamlFlowOrQuotedOpen(nextFlow))
          activeFlow = nextFlow
      }
      else if (classified.kind === 'scalar') {
        nestedScalar = { ownerIndent: classified.ownerIndent, isBlock: classified.isBlock }
      }
    }
    probe++
  }
  return lastIdx
}

function stripYamlFrontmatter(source: string): string {
  const range = findFrontmatterRange(source)
  if (!range)
    return source

  const rawBody = source.slice(range.bodyStart, range.bodyEnd)
  if (rawBody === '')
    return source

  // Split preserving each line's exact line ending so `\r\n` vs `\n` and line count never drift.
  const lineEntries: Array<{ text: string, eol: string }> = []
  let cursor = 0
  while (cursor < rawBody.length) {
    let end = cursor
    while (end < rawBody.length && rawBody[end] !== '\n' && rawBody[end] !== '\r')
      end++
    let eol = ''
    if (rawBody[end] === '\r' && rawBody[end + 1] === '\n')
      eol = '\r\n'
    else if (end < rawBody.length)
      eol = rawBody[end]!
    lineEntries.push({
      text: rawBody.slice(cursor, end),
      eol,
    })
    cursor = end + eol.length
  }

  const dedentedLines = lineEntries.map(({ text }) =>
    range.indent && text.startsWith(range.indent)
      ? text.slice(range.indent.length)
      : text,
  )

  const outLines = lineEntries.map(entry => entry.text)
  const stack: Array<{ indent: number, key: string }> = []
  let changed = false
  let seenContent = false

  for (let idx = 0; idx < dedentedLines.length; idx++) {
    const line = dedentedLines[idx]!
    const trimmed = line.trim()
    if (trimmed === '' || trimmed.startsWith('#'))
      continue

    let lineIndent = 0
    while (lineIndent < line.length && (line[lineIndent] === ' ' || line[lineIndent] === '\t'))
      lineIndent++

    while (stack.length > 0 && stack[stack.length - 1]!.indent >= lineIndent)
      stack.pop()

    const path = stack.map(entry => entry.key)
    const inThemeVars = (path.length === 1 && path[0] === 'themeVariables')
      || (path.length === 2 && path[0] === 'config' && path[1] === 'themeVariables')
    const inXyChart = (path.length === 2 && path[0] === 'themeVariables' && path[1] === 'xyChart')
      || (path.length === 3 && path[0] === 'config' && path[1] === 'themeVariables' && path[2] === 'xyChart')

    const isFirstContent = !seenContent
    seenContent = true

    // Handle root-level flow mappings (`{ ... }`) and next-line flow mappings
    // under `config:`, `themeVariables:`, or `xyChart:`.
    if (trimmed.startsWith('{')) {
      let standaloneFlowScope: FlowScope | null = null
      if (isFirstContent && path.length === 0)
        standaloneFlowScope = 'root'
      else if (path.length === 1 && path[0] === 'config')
        standaloneFlowScope = 'config'
      else if (inThemeVars)
        standaloneFlowScope = 'themeVariables'
      else if (inXyChart)
        standaloneFlowScope = 'xyChart'

      const collected = collectBalancedFlowLines(dedentedLines, idx, line.slice(lineIndent))
      if (collected) {
        if (standaloneFlowScope !== null) {
          const cleaned = cleanFlowMapping(collected.flowText, standaloneFlowScope)
          if (cleaned.changed) {
            changed = true
            const prefixIndent = range.indent + line.slice(0, lineIndent)
            writeCleanedFlowLines(
              outLines,
              idx,
              collected.endIndex,
              prefixIndent,
              range.indent,
              cleaned.text,
              collected.trailingComment,
            )
          }
        }
        idx = collected.endIndex
      }
      continue
    }

    const parsed = parseYamlMappingLine(line)
    if (!parsed)
      continue

    const { key, rawKey, rest } = parsed
    const restTrimmed = rest.trim()

    const isThemeVarsKey = key === 'themeVariables' && (path.length === 0 || (path.length === 1 && path[0] === 'config'))
    const isConfigKey = key === 'config' && path.length === 0

    // Handle inline flow mappings on `config:`, `themeVariables:`, or `xyChart:`.
    let flowScope: FlowScope | null = null
    if (isConfigKey && restTrimmed.startsWith('{'))
      flowScope = 'config'
    else if (isThemeVarsKey && restTrimmed.startsWith('{'))
      flowScope = 'themeVariables'
    else if (inThemeVars && key === 'xyChart' && restTrimmed.startsWith('{'))
      flowScope = 'xyChart'

    if (flowScope !== null) {
      const collected = collectBalancedFlowLines(dedentedLines, idx, restTrimmed)
      if (collected) {
        const cleaned = cleanFlowMapping(collected.flowText, flowScope)
        if (cleaned.changed) {
          changed = true
          const prefix = `${range.indent}${line.slice(0, lineIndent)}${rawKey}: `
          writeCleanedFlowLines(
            outLines,
            idx,
            collected.endIndex,
            prefix,
            range.indent,
            cleaned.text,
            collected.trailingComment,
          )
        }
        idx = collected.endIndex
        continue
      }
    }

    if ((inThemeVars && SERIES_OVERRIDE_KEYS.has(key)) || (inXyChart && key === 'plotColorPalette')) {
      changed = true
      idx = blankStrippedYamlEntry(dedentedLines, outLines, idx, lineIndent, restTrimmed)
      continue
    }

    if (restTrimmed === '' || restTrimmed.startsWith('#'))
      stack.push({ indent: lineIndent, key })
  }

  if (!changed)
    return source

  const rebuiltBody = lineEntries
    .map((entry, idx) => `${outLines[idx]!}${entry.eol}`)
    .join('')
  return `${source.slice(0, range.bodyStart)}${rebuiltBody}${source.slice(range.bodyEnd)}`
}

/**
 * Strip author `themeVariables` chart-series palette overrides across all
 * Pele-accepted directive and YAML frontmatter forms while preserving layout
 * options, node-level accents (`classDef`/`style`/`linkStyle`/`rect`/`box`),
 * and exact line counts.
 */
export function stripMermaidSeriesOverrides(source: string): string {
  if (!source)
    return source
  return stripDirectives(stripYamlFrontmatter(source))
}

/**
 * Normalize quoted Windows drive-letter backslash paths inside `click`
 * statements (`"C:\repo\app.ts"` -> `"C:/repo/app.ts"`) so Pele's internal URL
 * sanitizer never strips `\r`, `\n`, or `\t` from Windows paths.
 */
export function normalizeMermaidWindowsClickPaths(source: string): string {
  if (!source)
    return source
  WINDOWS_CLICK_PATH_RE.lastIndex = 0
  return source.replace(WINDOWS_CLICK_PATH_RE, (_match, prefix: string, winPath: string) =>
    `${prefix}"${winPath.replace(/\\+/g, '/')}"`)
}

/** Run all pre-render Mermaid source transforms before `pele/lazy` `renderAsync()`. */
export function preprocessMermaidSource(source: string): string {
  return normalizeMermaidWindowsClickPaths(stripMermaidSeriesOverrides(source))
}
