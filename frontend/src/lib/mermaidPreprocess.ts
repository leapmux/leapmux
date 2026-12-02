// Shared Mermaid source preprocessor for the app worker, site browser card
// runtime, and site build/verification scripts.
//
// Runs before Pele's `render()` / `renderAsync()` to enforce two policies:
// 1. Strip author chart-series palette overrides (`themeVariables` pie/git/
//    cScale/venn/xyChart.plotColorPalette) across both `%%{init:...}%%`
//    directives and YAML frontmatter, while keeping layout options and
//    node-level `classDef` / `style` / `linkStyle` / `rect` / `box` accents.
// 2. Normalize quoted Windows backslash link targets across `click`, `; click`,
//    `classDiagram` `link`, and C4 `$link="..."` statements (`"C:\repo\app.ts"`
//    -> `"C:/repo/app.ts"`, `"src\notes\test.ts"` -> `"src/notes/test.ts"`)
//    before Pele's URL sanitizer strips `\r`, `\n`, and `\t` sequences.

import { createMermaidDirectiveRegex, findMermaidFrontmatterRange } from './mermaidProtocol'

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

const DIRECTIVE_NAME_RE = /^([a-z]+)/i
const YAML_BLOCK_SCALAR_RE = /^[|>][-+0-9]*\s*(?:#.*)?$/
const URL_SCHEME_RE = /^[a-z][a-z0-9+.-]*:\/\//i
const ANY_COLON_SCHEME_RE = /^[a-z][a-z0-9+.-]*:/i
const WINDOWS_DRIVE_RE = /^[A-Z]:\\/i
const LINK_STATEMENT_RE = /^([ \t]*(?:click|link)[ \t]+[^\s"'[\](){};]+[ \t]+(?:href[ \t]+)?)"([^"\r\n]*)"/i
const C4_LINK_PARAM_RE = /(\$link[ \t]*=[ \t]*)"([^"\r\n]*)"/g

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
 * Iteratively clone a parsed JSON value while discarding prototype-pollution
 * keys (`__proto__`, `constructor`, `prototype`). Uses an explicit stack so
 * deeply nested directives (e.g. thousands of nested `[` brackets) cannot
 * throw `RangeError: Maximum call stack size exceeded`.
 */
function cloneSafeJson(root: unknown): unknown {
  if (!Array.isArray(root) && !isPlainObject(root))
    return root

  const rootOut: unknown[] | Record<string, unknown> = Array.isArray(root)
    ? []
    : Object.create(null) as Record<string, unknown>

  const stack: Array<{ src: unknown[] | Record<string, unknown>, dst: unknown[] | Record<string, unknown> }> = [
    { src: root, dst: rootOut },
  ]

  while (stack.length > 0) {
    const { src, dst } = stack.pop()!
    if (Array.isArray(src)) {
      const dstArr = dst as unknown[]
      for (let i = 0; i < src.length; i++) {
        const item = src[i]
        if (Array.isArray(item)) {
          const nextArr: unknown[] = []
          dstArr[i] = nextArr
          stack.push({ src: item, dst: nextArr })
        }
        else if (isPlainObject(item)) {
          const nextObj = Object.create(null) as Record<string, unknown>
          dstArr[i] = nextObj
          stack.push({ src: item, dst: nextObj })
        }
        else {
          dstArr[i] = item
        }
      }
    }
    else {
      const dstObj = dst as Record<string, unknown>
      for (const key of Object.keys(src)) {
        if (FORBIDDEN_KEYS.has(key))
          continue
        const item = src[key]
        if (Array.isArray(item)) {
          const nextArr: unknown[] = []
          dstObj[key] = nextArr
          stack.push({ src: item, dst: nextArr })
        }
        else if (isPlainObject(item)) {
          const nextObj = Object.create(null) as Record<string, unknown>
          dstObj[key] = nextObj
          stack.push({ src: item, dst: nextObj })
        }
        else {
          dstObj[key] = item
        }
      }
    }
  }

  return rootOut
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
  const directiveRe = createMermaidDirectiveRegex()
  return source.replace(directiveRe, (fullMatch, inner: string) => {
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

const YAML_SIMPLE_ESCAPES: Readonly<Record<string, string>> = {
  '0': '\0',
  'a': '\u0007',
  'b': '\b',
  't': '\t',
  '\t': '\t',
  'n': '\n',
  'v': '\v',
  'f': '\f',
  'r': '\r',
  'e': '\u001B',
  ' ': ' ',
  '"': '"',
  '/': '/',
  '\\': '\\',
  'N': '\u0085',
  '_': '\u00A0',
  'L': '\u2028',
  'P': '\u2029',
}

/**
 * Decode a YAML 1.2 double-quoted scalar body (without surrounding quotes),
 * supporting `\xNN`, `\uNNNN`, `\UNNNNNNNN`, and standard YAML escapes that
 * `JSON.parse` rejects so encoded keys like `"pie\x31"` cannot bypass stripping.
 */
function decodeYamlDoubleQuoted(inner: string): string {
  if (!inner.includes('\\'))
    return inner
  let out = ''
  for (let i = 0; i < inner.length; i++) {
    const ch = inner[i]!
    if (ch !== '\\' || i + 1 >= inner.length) {
      out += ch
      continue
    }
    const esc = inner[++i]!
    const simple = YAML_SIMPLE_ESCAPES[esc]
    if (simple !== undefined) {
      out += simple
      continue
    }
    if (esc === '\r' || esc === '\n') {
      if (esc === '\r' && inner[i + 1] === '\n')
        i++
      while (i + 1 < inner.length && (inner[i + 1] === ' ' || inner[i + 1] === '\t'))
        i++
      continue
    }
    if (esc === 'x' || esc === 'u' || esc === 'U') {
      const hexLen = esc === 'x'
        ? 2
        : esc === 'u'
          ? 4
          : 8
      const hex = inner.slice(i + 1, i + 1 + hexLen)
      if (hex.length === hexLen && /^[0-9a-f]+$/i.test(hex)) {
        const cp = Number.parseInt(hex, 16)
        if (esc === 'U') {
          if (cp <= 0x10FFFF && (cp < 0xD800 || cp > 0xDFFF)) {
            out += String.fromCodePoint(cp)
            i += hexLen
            continue
          }
        }
        else {
          out += String.fromCharCode(cp)
          i += hexLen
          continue
        }
      }
    }
    out += esc
  }
  return out
}

/** Strip surrounding single or double quotes from a YAML mapping key. */
function unquoteYamlKey(rawKey: string): string {
  const trimmed = rawKey.trim()
  if (trimmed.length >= 2) {
    const first = trimmed[0]
    const last = trimmed[trimmed.length - 1]
    if (first === '"' && last === '"')
      return decodeYamlDoubleQuoted(trimmed.slice(1, -1))
    if (first === '\'' && last === '\'')
      return trimmed.slice(1, -1).replace(/''/g, '\'')
  }
  return trimmed
}

/** Scan a single- or double-quoted YAML key starting at `start`, returning the index past its closing quote. */
function scanQuotedYamlKeyEnd(text: string, start: number): number {
  const quote = text[start]!
  let i = start + 1
  while (i < text.length) {
    const ch = text[i]!
    if (quote === '"' && ch === '\\') {
      i += 2
      continue
    }
    if (quote === '\'' && ch === '\'' && text[i + 1] === '\'') {
      i += 2
      continue
    }
    i++
    if (ch === quote)
      break
  }
  return i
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
    i = scanQuotedYamlKeyEnd(line, start)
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
  openBraceCount: number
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
    openBraceCount: insideRootMapping
      ? 1
      : 0,
  }
}

function isYamlCommentStart(text: string, index: number): boolean {
  return text[index] === '#' && (index === 0 || /\s/.test(text[index - 1]!))
}

/**
 * Step quote state for index `i` in `text`. Returns the number of characters
 * consumed (`1` or `2`) if index `i` is inside or opens a quoted string, or
 * `0` if index `i` is a normal unquoted character.
 */
function stepYamlFlowQuote(state: YamlFlowScanState, text: string, i: number): number {
  const ch = text[i]!
  if (state.quote !== null) {
    if (state.quote === '"' && ch === '\\') {
      return i + 1 < text.length
        ? 2
        : 1
    }
    if (state.quote === '\'' && ch === '\'' && text[i + 1] === '\'')
      return 2
    if (ch === state.quote) {
      state.quote = null
      state.expectTokenStart = false
      state.afterQuotedToken = true
    }
    return 1
  }
  if (state.expectTokenStart && (ch === '"' || ch === '\'')) {
    state.quote = ch
    state.expectTokenStart = false
    state.afterQuotedToken = false
    return 1
  }
  return 0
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
    if (ch === '{')
      state.openBraceCount++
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
      if (expected === '{')
        state.openBraceCount--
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
    const consumed = stepYamlFlowQuote(state, inner, i)
    if (consumed > 0) {
      i += consumed - 1
      continue
    }
    if (inner[i] === ',' && state.frames.length === 1) {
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
  if (trimmed[0] === '"' || trimmed[0] === '\'') {
    let i = scanQuotedYamlKeyEnd(trimmed, 0)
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
  // Match Pele's flow separator rule so unquoted keys containing internal colons
  // (e.g. `a:b: 1`) split only at a YAML flow separator colon.
  let colonIdx = -1
  for (let i = 0; i < trimmed.length; i++) {
    if (trimmed[i] === ':' && isFlowColonSeparator(trimmed, i, false)) {
      colonIdx = i
      break
    }
  }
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
  const parts: string[] = []
  let segStart = 0
  const state = createYamlFlowScanState(true)
  for (let i = 0; i < text.length; i++) {
    const consumed = stepYamlFlowQuote(state, text, i)
    if (consumed > 0) {
      i += consumed - 1
      continue
    }
    if (isYamlCommentStart(text, i)) {
      parts.push(text.slice(segStart, i))
      while (i < text.length && text[i] !== '\n' && text[i] !== '\r')
        i++
      segStart = i
      continue
    }
    advanceUnquotedFlowChar(state, text, i, 1)
  }
  parts.push(text.slice(segStart))
  return parts.join('')
}

/**
 * Collapse unquoted line breaks and surrounding horizontal whitespace in a flow
 * value to single spaces in O(n) time without quadratic rope rescans.
 */
function collapseFlowWhitespace(text: string): string {
  if (!text.includes('\n') && !text.includes('\r'))
    return text
  const parts: string[] = []
  let segStart = 0
  const state = createYamlFlowScanState(false)
  for (let i = 0; i < text.length; i++) {
    const consumed = stepYamlFlowQuote(state, text, i)
    if (consumed > 0) {
      i += consumed - 1
      continue
    }
    const ch = text[i]!
    if (ch === '\n' || ch === '\r') {
      let segEnd = i
      while (segEnd > segStart && (text[segEnd - 1] === ' ' || text[segEnd - 1] === '\t'))
        segEnd--
      if (segEnd > segStart)
        parts.push(text.slice(segStart, segEnd))
      while (i + 1 < text.length && (text[i + 1] === ' ' || text[i + 1] === '\t' || text[i + 1] === '\n' || text[i + 1] === '\r'))
        i++
      if (parts.length > 0 && i + 1 < text.length)
        parts.push(' ')
      segStart = i + 1
      continue
    }
    advanceUnquotedFlowChar(state, text, i)
  }
  if (segStart < text.length)
    parts.push(text.slice(segStart))
  return parts.join('')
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

function scopeForPath(path: readonly string[]): FlowScope | null {
  let scope: FlowScope | null = 'root'
  for (const segment of path) {
    scope = childFlowScope(scope, segment)
    if (scope === null)
      return null
  }
  return scope
}

function isStrippedKeyInScope(scope: FlowScope | null, key: string): boolean {
  return (scope === 'themeVariables' && SERIES_OVERRIDE_KEYS.has(key))
    || (scope === 'xyChart' && key === 'plotColorPalette')
}

interface KeptFlowEntry {
  readonly rawEntry?: string
  readonly rawKey?: string
  readonly rawValue?: string
  readonly preformatted?: string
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
  const kept: KeptFlowEntry[] = []

  for (const entry of entries) {
    if (entry.trim() === '')
      continue
    const parsed = splitFlowKeyValue(entry)
    if (!parsed) {
      kept.push({
        rawEntry: entry.trim(),
      })
      continue
    }
    const { rawKey, key, value } = parsed
    if (FORBIDDEN_KEYS.has(key) || isStrippedKeyInScope(scope, key)) {
      changed = true
      continue
    }
    const nestedScope = childFlowScope(scope, key)
    if (nestedScope !== null && value.startsWith('{') && value.endsWith('}')) {
      const sub = cleanFlowMapping(value, nestedScope)
      if (sub.changed) {
        changed = true
        if (sub.text !== '{}')
          kept.push({ preformatted: `${rawKey}: ${sub.text}` })
        continue
      }
    }
    kept.push({ rawKey, rawValue: value })
  }

  if (!changed)
    return { text: rawFlow, changed: false }

  const rendered = kept.map((item) => {
    if (item.preformatted !== undefined)
      return item.preformatted
    if (item.rawEntry !== undefined)
      return collapseFlowWhitespace(item.rawEntry)
    const collapsedValue = collapseFlowWhitespace(item.rawValue!)
    return collapsedValue === ''
      ? `${item.rawKey!}:`
      : `${item.rawKey!}: ${collapsedValue}`
  })
  return {
    text: rendered.length === 0
      ? '{}'
      : `{ ${rendered.join(', ')} }`,
    changed: true,
  }
}

/**
 * Count balanced braces across lines starting at a flow mapping `{`.
 * Uses precomputed `suffixCloseBraces` so unclosed `{` floods abort in O(1)
 * instead of rescanning the remaining suffix quadratically, and skips string
 * accumulation when `collectText` is false.
 */
function collectBalancedFlowLines(
  lines: readonly string[],
  startIndex: number,
  initialValue: string,
  suffixCloseBraces: Uint32Array,
  collectText: boolean,
): { endIndex: number, flowText: string, trailingComment: string, sawCloseBrace: boolean } | null {
  const state = createYamlFlowScanState(false)
  const chunks: string[] | null = collectText
    ? []
    : null
  let sawCloseBrace = false

  for (let idx = startIndex; idx < lines.length; idx++) {
    const chunk = idx === startIndex
      ? initialValue
      : `\n${lines[idx]!}`
    const remainingAfterLine = idx + 1 < suffixCloseBraces.length
      ? suffixCloseBraces[idx + 1]!
      : 0
    for (let i = 0; i < chunk.length; i++) {
      const consumed = stepYamlFlowQuote(state, chunk, i)
      if (consumed > 0) {
        i += consumed - 1
        continue
      }
      if (isYamlCommentStart(chunk, i))
        break
      const ch = chunk[i]!
      const prevOpenBraces = state.openBraceCount
      if (!advanceUnquotedFlowChar(state, chunk, i))
        return null
      if (state.openBraceCount < prevOpenBraces)
        sawCloseBrace = true
      if (ch === '}' && state.frames.length === 0) {
        if (chunks !== null)
          chunks.push(chunk.slice(0, i + 1))
        const trailingComment = chunk.slice(i + 1)
        if (trailingComment.trim() !== '' && !trailingComment.trimStart().startsWith('#'))
          return null
        return {
          endIndex: idx,
          flowText: chunks !== null
            ? chunks.join('')
            : '',
          trailingComment,
          sawCloseBrace: true,
        }
      }
    }
    if (state.openBraceCount > remainingAfterLine)
      return null
    if (chunks !== null)
      chunks.push(chunk)
  }
  return sawCloseBrace
    ? null
    : {
        endIndex: -1,
        flowText: '',
        trailingComment: '',
        sawCloseBrace: false,
      }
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
    const consumed = stepYamlFlowQuote(state, line, i)
    if (consumed > 0) {
      i += consumed - 1
      continue
    }
    if (isYamlCommentStart(line, i))
      break
    advanceUnquotedFlowChar(state, line, i)
  }
}

type NestedYamlValue
  = | { kind: 'empty' }
    | { kind: 'flowOrQuoted', text: string }
    | { kind: 'scalar', ownerIndent: number, isBlock: boolean }

function classifyYamlMappingValue(rest: string, ownerIndent: number): NestedYamlValue {
  const val = rest.trim()
  if (val === '' || val.startsWith('#'))
    return { kind: 'empty' }
  if (startsYamlFlowOrQuoted(val))
    return { kind: 'flowOrQuoted', text: val }
  return {
    kind: 'scalar',
    ownerIndent,
    isBlock: YAML_BLOCK_SCALAR_RE.test(val),
  }
}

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
      return classifyYamlMappingValue(inlineMapping.rest, inlineKeyIndent)
    }
    return classifyYamlMappingValue(afterDashTrimmed, probeIndent)
  }
  const subMapping = parseYamlMappingLine(probeLine)
  if (subMapping)
    return classifyYamlMappingValue(subMapping.rest, probeIndent)
  if (startsYamlFlowOrQuoted(probeTrimmed))
    return { kind: 'flowOrQuoted', text: probeTrimmed }
  return {
    kind: 'scalar',
    ownerIndent: Math.max(lineIndent, probeIndent - 1),
    isBlock: YAML_BLOCK_SCALAR_RE.test(probeTrimmed),
  }
}

function lineLeadingIndent(line: string): number {
  let indent = 0
  while (indent < line.length && (line[indent] === ' ' || line[indent] === '\t'))
    indent++
  return indent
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
    const probeIndent = lineLeadingIndent(probeLine)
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

/** Skip lines belonging to a non-stripped YAML block scalar (`|` / `>`), returning the last consumed index. */
function skipNonStrippedBlockScalar(dedentedLines: readonly string[], startIndex: number, lineIndent: number): number {
  let lastIdx = startIndex
  let probe = startIndex + 1
  while (probe < dedentedLines.length) {
    const probeLine = dedentedLines[probe]!
    if (probeLine.trim() === '') {
      probe++
      continue
    }
    if (lineLeadingIndent(probeLine) <= lineIndent)
      break
    lastIdx = probe
    probe++
  }
  return lastIdx
}

/** Skip continuation lines of a non-stripped multi-line quoted scalar or flow collection. */
function skipNonStrippedFlowOrQuoted(
  dedentedLines: readonly string[],
  startIndex: number,
  restTrimmed: string,
): number {
  const flow = createYamlFlowScanState(false)
  advanceYamlFlowLine(flow, restTrimmed)
  let lastIdx = startIndex
  while (isYamlFlowOrQuotedOpen(flow) && lastIdx + 1 < dedentedLines.length) {
    lastIdx++
    advanceYamlFlowLine(flow, dedentedLines[lastIdx]!)
  }
  return lastIdx
}

function stripYamlFrontmatter(source: string): string {
  const range = findMermaidFrontmatterRange(source)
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

  // Precompute suffix `}` counts so unclosed `{` floods abort in O(1).
  const suffixCloseBraces = new Uint32Array(dedentedLines.length)
  let runningCloseBraces = 0
  for (let i = dedentedLines.length - 1; i >= 0; i--) {
    const line = dedentedLines[i]!
    for (let j = 0; j < line.length; j++) {
      if (line[j] === '}')
        runningCloseBraces++
    }
    suffixCloseBraces[i] = runningCloseBraces
  }

  const outLines = lineEntries.map(entry => entry.text)
  const stack: Array<{ indent: number, key: string }> = []
  let changed = false
  let seenContent = false
  let noCloseBraceFrom = Number.POSITIVE_INFINITY

  const rewriteFlowMappingAt = (
    startIndex: number,
    initialValue: string,
    scope: FlowScope | null,
    prefix: string,
  ): number | null => {
    if (startIndex >= noCloseBraceFrom || suffixCloseBraces[startIndex] === 0)
      return null
    const collected = collectBalancedFlowLines(
      dedentedLines,
      startIndex,
      initialValue,
      suffixCloseBraces,
      scope !== null,
    )
    if (!collected)
      return null
    if (collected.endIndex === -1) {
      if (!collected.sawCloseBrace)
        noCloseBraceFrom = Math.min(noCloseBraceFrom, startIndex)
      return null
    }
    if (scope !== null) {
      const cleaned = cleanFlowMapping(collected.flowText, scope)
      if (cleaned.changed) {
        changed = true
        writeCleanedFlowLines(
          outLines,
          startIndex,
          collected.endIndex,
          prefix,
          range.indent,
          cleaned.text,
          collected.trailingComment,
        )
      }
    }
    return collected.endIndex
  }

  for (let idx = 0; idx < dedentedLines.length; idx++) {
    const line = dedentedLines[idx]!
    const trimmed = line.trim()
    if (trimmed === '' || trimmed.startsWith('#'))
      continue

    const lineIndent = lineLeadingIndent(line)
    while (stack.length > 0 && stack[stack.length - 1]!.indent >= lineIndent)
      stack.pop()

    const path = stack.map(entry => entry.key)
    const currentScope = scopeForPath(path)

    const isFirstContent = !seenContent
    seenContent = true

    // Handle root-level flow mappings (`{ ... }`) and next-line flow mappings
    // under `config:`, `themeVariables:`, or `xyChart:`.
    if (trimmed.startsWith('{')) {
      const standaloneFlowScope: FlowScope | null = path.length === 0
        ? (isFirstContent ? 'root' : null)
        : currentScope
      const endIndex = rewriteFlowMappingAt(
        idx,
        line.slice(lineIndent),
        standaloneFlowScope,
        range.indent + line.slice(0, lineIndent),
      )
      if (endIndex !== null)
        idx = endIndex
      continue
    }

    const parsed = parseYamlMappingLine(line)
    if (!parsed)
      continue

    const { key, rawKey, rest } = parsed
    const restTrimmed = rest.trim()

    // Handle inline flow mappings on `config:`, `themeVariables:`, or `xyChart:`.
    const nestedScope = currentScope !== null
      ? childFlowScope(currentScope, key)
      : null
    if (nestedScope !== null && restTrimmed.startsWith('{')) {
      const endIndex = rewriteFlowMappingAt(
        idx,
        restTrimmed,
        nestedScope,
        `${range.indent}${line.slice(0, lineIndent)}${rawKey}: `,
      )
      if (endIndex !== null) {
        idx = endIndex
        continue
      }
    }

    if (isStrippedKeyInScope(currentScope, key)) {
      changed = true
      idx = blankStrippedYamlEntry(dedentedLines, outLines, idx, lineIndent, restTrimmed)
      continue
    }

    // Skip block-scalar bodies (`title: |`) and multi-line quoted/flow scalars
    // on non-stripped keys so lines inside a diagram title are never misread
    // as top-level `themeVariables:` / `pie1:` entries.
    if (YAML_BLOCK_SCALAR_RE.test(restTrimmed)) {
      idx = skipNonStrippedBlockScalar(dedentedLines, idx, lineIndent)
      continue
    }
    if (startsYamlFlowOrQuoted(restTrimmed)) {
      idx = skipNonStrippedFlowOrQuoted(dedentedLines, idx, restTrimmed)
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

function normalizeWindowsLinkTarget(target: string): string {
  if (!target.includes('\\'))
    return target
  if (URL_SCHEME_RE.test(target))
    return target
  if (WINDOWS_DRIVE_RE.test(target) || !ANY_COLON_SCHEME_RE.test(target))
    return target.replace(/\\+/g, '/')
  return target
}

/** Split one code line into semicolon-delimited statements outside quoted strings, stopping before `%%` comments. */
function rewriteWindowsLinksInLine(line: string): string {
  if (!line.includes('\\'))
    return line
  if (/^[ \t]*%%/.test(line))
    return line

  // Locate unquoted `%%` comment start on this line so comment text stays untouched.
  let codeEnd = line.length
  let quote: '"' | '\'' | null = null
  for (let i = 0; i < line.length; i++) {
    const ch = line[i]!
    if (quote !== null) {
      if (ch === quote)
        quote = null
      continue
    }
    if (ch === '"' || ch === '\'') {
      quote = ch
      continue
    }
    if (ch === '%' && line[i + 1] === '%') {
      codeEnd = i
      break
    }
  }

  const codePart = line.slice(0, codeEnd)
  const commentPart = line.slice(codeEnd)

  // Split `codePart` by unquoted `;` while preserving separators verbatim.
  const segments: string[] = []
  let segStart = 0
  quote = null
  for (let i = 0; i < codePart.length; i++) {
    const ch = codePart[i]!
    if (quote !== null) {
      if (ch === quote)
        quote = null
      continue
    }
    if (ch === '"' || ch === '\'') {
      quote = ch
      continue
    }
    if (ch === ';') {
      segments.push(codePart.slice(segStart, i))
      segStart = i + 1
    }
  }
  segments.push(codePart.slice(segStart))

  let changed = false
  for (let s = 0; s < segments.length; s++) {
    let stmt = segments[s]!
    if (!stmt.includes('\\'))
      continue
    const clickMatch = LINK_STATEMENT_RE.exec(stmt)
    if (clickMatch) {
      const normalized = normalizeWindowsLinkTarget(clickMatch[2]!)
      if (normalized !== clickMatch[2]!) {
        stmt = `${clickMatch[1]!}"${normalized}"${stmt.slice(clickMatch[0].length)}`
        changed = true
      }
    }
    if (stmt.includes('$link')) {
      C4_LINK_PARAM_RE.lastIndex = 0
      const rewrittenC4 = stmt.replace(C4_LINK_PARAM_RE, (full, prefix: string, rawTarget: string) => {
        const normalized = normalizeWindowsLinkTarget(rawTarget)
        if (normalized === rawTarget)
          return full
        changed = true
        return `${prefix}"${normalized}"`
      })
      stmt = rewrittenC4
    }
    segments[s] = stmt
  }

  return changed
    ? `${segments.join(';')}${commentPart}`
    : line
}

/**
 * Normalize quoted Windows backslash link targets across `click`, `; click`,
 * `classDiagram` `link`, and C4 `$link="..."` statements (`"C:\repo\app.ts"`
 * -> `"C:/repo/app.ts"`, `"src\notes\test.ts"` -> `"src/notes/test.ts"`) so
 * Pele's internal URL sanitizer never strips `\r`, `\n`, or `\t` from Windows
 * paths, without mutating node labels (`click["..."]`) or tooltips.
 */
export function normalizeMermaidWindowsClickPaths(source: string): string {
  if (!source || !source.includes('\\'))
    return source
  const fm = findMermaidFrontmatterRange(source)
  const prefix = fm
    ? source.slice(0, fm.afterEnd)
    : ''
  const body = fm
    ? source.slice(fm.afterEnd)
    : source
  if (!body.includes('\\'))
    return source

  let changed = false
  const out: string[] = []
  let cursor = 0
  while (cursor < body.length) {
    let end = cursor
    while (end < body.length && body[end] !== '\n' && body[end] !== '\r')
      end++
    let eol = ''
    if (body[end] === '\r' && body[end + 1] === '\n')
      eol = '\r\n'
    else if (end < body.length)
      eol = body[end]!
    const line = body.slice(cursor, end)
    const nextLine = rewriteWindowsLinksInLine(line)
    if (nextLine !== line)
      changed = true
    out.push(nextLine, eol)
    cursor = end + eol.length
  }
  return changed
    ? `${prefix}${out.join('')}`
    : source
}

/** Run all pre-render Mermaid source transforms before `pele/lazy` `renderAsync()`. */
export function preprocessMermaidSource(source: string): string {
  return normalizeMermaidWindowsClickPaths(stripMermaidSeriesOverrides(source))
}
