// Framework-free strict XML-subset parser and allowlist sanitizer for Pele SVG
// output. Shared by both the SolidJS app worker (`mermaidSanitize.ts`) and the
// documentation site (`frontend/src/site/mermaidCard.ts`, `scripts/`).
//
// Enforces:
// - Strict XML-subset syntax (rejects comments, CDATA, DOCTYPE, PIs, unquoted
//   or single-quoted attributes, duplicate attributes, bare `&`, mismatched tags).
// - Root `<title>` promotion to `aria-label` (max 500 UTF-16 units without
//   splitting surrogate pairs) and removal of all `<title>`, `<desc>`, `id`,
//   `aria-labelledby`, and `aria-describedby`.
// - Explicit link handling by mode:
//   - `'app'`: converts every `<a>` into an inert `<g>` carrying verified
//     `data-diagram-link` (lowercase http/https) or `data-diagram-local-link`
//     (via injected `isLocalLink`) attributes, stripping forged link attributes.
//   - `'site'`: keeps `<a>` only when `classifySiteDiagramHref` approves a
//     root-relative `/...` path (emitting `href` with no `target`/`rel`) or a
//     lowercase `http://`/`https://` URL (emitting `href`, `target="_blank"`,
//     and `rel="noopener noreferrer"`). Converts every other `<a>` to inert `<g>`.
// - Strict 11-element SVG allowlist, per-tag attribute allowlist, and CSS
//   declaration/value allowlist (blocking `--pele-series-*` declarations and
//   unsafe CSS functions or foreign `var(...)` reads).

import { DIAGRAM_LINK_ATTRIBUTE, DIAGRAM_LOCAL_LINK_ATTRIBUTE } from './mermaidProtocol'

const MAX_ARIA_LABEL_LENGTH = 500
const MAX_CSS_VALUE_LENGTH = 2000

const ALLOWED_ELEMENTS = new Set([
  'svg',
  'g',
  'rect',
  'circle',
  'ellipse',
  'line',
  'polyline',
  'polygon',
  'path',
  'text',
  'tspan',
])

/** Pele's 25 shape, text, and root-layout CSS properties permitted in inline `style`. */
const ALLOWED_STYLE_PROPERTIES = new Set([
  // Shape properties (12)
  'fill',
  'fill-opacity',
  'stroke',
  'stroke-width',
  'stroke-dasharray',
  'stroke-dashoffset',
  'stroke-linecap',
  'stroke-linejoin',
  'stroke-opacity',
  'opacity',
  'rx',
  'ry',
  // Text properties (8 additional; opacity already included above)
  'color',
  'font-size',
  'font-family',
  'font-weight',
  'font-style',
  'text-decoration',
  'letter-spacing',
  'word-spacing',
  // Root <svg> layout and typography properties (5)
  'max-width',
  'height',
  'font',
  'text-transform',
  'direction',
])

/** Private Pele internal CSS variables (`--_bg`, `--_fg`, `--_fm`, etc.). Explicitly excludes `--pele-series-*`. */
const PRIVATE_CUSTOM_PROP_RE = /^--_[a-z]{1,3}$/

/** Safe CSS functions permitted inside validated CSS values. */
const ALLOWED_CSS_FUNCTIONS = new Set([
  'var',
  'rgb',
  'rgba',
  'hsl',
  'hsla',
  'hwb',
  'lab',
  'lch',
  'oklab',
  'oklch',
  'color',
  'color-mix',
  'light-dark',
  'calc',
])

const CSS_VALUE_CHARS_RE = /^[\p{L}\p{N}_\s#%.,+\-/()'"]*$/u
const ALLOWED_VAR_NAME_RE = /^--(?:_[\w-]*|pele-[\w-]+)$/
const URL_FALLBACK_RE = /^url\(\s*#[\w-]+\s*\)\s+(\S.*)$/i
const LOWERCASE_HTTP_RE = /^https?:\/\//

const PRESENTATION_ATTRS = new Set([
  'class',
  'style',
  'transform',
  'fill',
  'fill-opacity',
  'fill-rule',
  'stroke',
  'stroke-width',
  'stroke-dasharray',
  'stroke-dashoffset',
  'stroke-linecap',
  'stroke-linejoin',
  'stroke-opacity',
  'opacity',
  'color',
  'font-size',
  'font-family',
  'font-weight',
  'font-style',
  'text-decoration',
  'letter-spacing',
  'word-spacing',
  'text-anchor',
  'dominant-baseline',
  'baseline-shift',
  'aria-hidden',
  'role',
  'aria-label',
  'vector-effect',
  'shape-rendering',
  'paint-order',
])

const SVG_ATTRS = new Set([
  'xmlns',
  'viewBox',
  'width',
  'height',
  'x',
  'y',
  'data-icon',
  'class',
  'style',
  'role',
  'aria-label',
  'aria-roledescription',
  'aria-hidden',
  'preserveAspectRatio',
  'fill',
  'stroke',
  'stroke-width',
  'stroke-linecap',
  'stroke-linejoin',
  'opacity',
  'color',
])

const POLY_EXTRA_ATTRS = new Set(['points'])
const TEXT_EXTRA_ATTRS = new Set([
  'x',
  'y',
  'dx',
  'dy',
  'textLength',
  'lengthAdjust',
  'xml:space',
])

const TAG_EXTRA_ATTRS: Readonly<Record<string, ReadonlySet<string>>> = {
  a: new Set(['data-id']),
  g: new Set(['data-id']),
  rect: new Set([
    'x',
    'y',
    'width',
    'height',
    'rx',
    'ry',
  ]),
  circle: new Set(['cx', 'cy', 'r']),
  ellipse: new Set(['cx', 'cy', 'rx', 'ry']),
  line: new Set(['x1', 'y1', 'x2', 'y2']),
  polyline: POLY_EXTRA_ATTRS,
  polygon: POLY_EXTRA_ATTRS,
  path: new Set(['d']),
  text: TEXT_EXTRA_ATTRS,
  tspan: TEXT_EXTRA_ATTRS,
}

const NUMBER_OR_LENGTH_RE = /^[+-]?(?:\d+(?:\.\d+)?|\.\d+)(?:px|em|rem|%)?$/
const VIEWBOX_RE = /^[+-]?(?:\d+(?:\.\d+)?|\.\d+)(?:[\s,]+[+-]?(?:\d+(?:\.\d+)?|\.\d+)){3}$/
const POINTS_RE = /^[+-]?(?:\d+(?:\.\d+)?|\.\d+)(?:[\s,]+[+-]?(?:\d+(?:\.\d+)?|\.\d+))*$/
const PATH_D_RE = /^[mzlhvcsqta0-9e.,+\-\s]+$/i
const CLASS_RE = /^[\w\s-]+$/
const PRESERVE_ASPECT_RE = /^(?:none|x(?:Min|Mid|Max)Y(?:Min|Mid|Max)(?:\s+(?:meet|slice))?)$/
const SAFE_TOKEN_RE = /^[\w\s.:/-]{1,200}$/
const TRANSFORM_FN_RE = /^\s*(?:(?:translate|scale|rotate|skewX|skewY|matrix)\(\s*[+-]?(?:\d+(?:\.\d+)?|\.\d+)(?:[\s,]+[+-]?(?:\d+(?:\.\d+)?|\.\d+))*\s*\)\s*)+$/
const XML_NAME_RE = /^[a-z_][\w:.-]*$/i

const FORBIDDEN_INPUT_ATTRS = new Set([
  'id',
  'href',
  'xlink:href',
  'src',
  'target',
  'rel',
  'title',
  'data-href',
  'aria-labelledby',
  'aria-describedby',
  DIAGRAM_LINK_ATTRIBUTE,
  DIAGRAM_LOCAL_LINK_ATTRIBUTE,
])

interface XmlTextNode {
  kind: 'text'
  value: string
}

interface XmlElementNode {
  kind: 'element'
  tag: string
  attrs: Map<string, string>
  children: XmlNode[]
}

type XmlNode = XmlTextNode | XmlElementNode

export type SanitizePeleSvgOptions
  = | { linkMode: 'app', isLocalLink: (href: string) => boolean }
    | { linkMode: 'site' }

export interface ClassifiedSiteDiagramHref {
  kind: 'site' | 'external'
  href: string
}

function hasControlChar(value: string): boolean {
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i)
    if (code <= 0x1F || code === 0x7F)
      return true
  }
  return false
}

/**
 * Truncate `value` to at most `maxUnits` UTF-16 code units without splitting
 * a surrogate pair (avoiding a trailing lone high surrogate in XML output).
 */
function truncateUtf16Safe(value: string, maxUnits: number): string {
  if (value.length <= maxUnits)
    return value
  let end = maxUnits
  const lastCode = value.charCodeAt(end - 1)
  if (lastCode >= 0xD800 && lastCode <= 0xDBFF)
    end--
  return value.slice(0, end)
}

/**
 * Clean a `<title>` text string for promotion to `aria-label`: collapse
 * horizontal/vertical whitespace (`\t`, `\n`, `\r`) to single spaces, strip
 * other control characters, trim, and cap safely at `MAX_ARIA_LABEL_LENGTH`.
 */
function sanitizeTitleForAriaLabel(raw: string): string {
  let out = ''
  let pendingSpace = false
  for (let i = 0; i < raw.length; i++) {
    const code = raw.charCodeAt(i)
    if (code === 0x09 || code === 0x0A || code === 0x0D || code === 0x20) {
      if (out.length > 0)
        pendingSpace = true
      continue
    }
    if (code <= 0x1F || code === 0x7F || code === 0xFFFE || code === 0xFFFF)
      continue
    if (pendingSpace) {
      out += ' '
      pendingSpace = false
    }
    out += raw[i]!
  }
  return truncateUtf16Safe(out, MAX_ARIA_LABEL_LENGTH)
}

/**
 * Strip characters forbidden in XML 1.0 text nodes (`U+0000..U+0008`, `U+000B`,
 * `U+000C`, `U+000E..U+001F`, `U+FFFE`, `U+FFFF`) while preserving valid XML
 * whitespace (`\t`, `\n`, `\r`) and printable Unicode text.
 */
function stripXmlForbiddenTextChars(value: string): string {
  let out = ''
  let lastClean = 0
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i)
    const forbidden = (code < 0x20 && code !== 0x09 && code !== 0x0A && code !== 0x0D)
      || code === 0xFFFE
      || code === 0xFFFF
    if (forbidden) {
      out += value.slice(lastClean, i)
      lastClean = i + 1
    }
  }
  if (lastClean === 0)
    return value
  return out + value.slice(lastClean)
}

function escapeXml(value: string): string {
  return value
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
}

function decodeNumericCodePoint(digits: string, radix: 10 | 16, entity: string): string {
  const cp = Number.parseInt(digits, radix)
  if (!Number.isFinite(cp) || cp <= 0 || cp > 0x10FFFF || (cp >= 0xD800 && cp <= 0xDFFF)) {
    throw new Error(`Malformed XML: invalid ${radix === 16
      ? 'hex'
      : 'numeric'} character reference &${entity};`)
  }
  return String.fromCodePoint(cp)
}

/** Decode strict XML entities; throws on bare `&` or invalid numeric references. */
function decodeXmlEntities(raw: string): string {
  if (!raw.includes('&'))
    return raw
  let out = ''
  let i = 0
  while (i < raw.length) {
    const amp = raw.indexOf('&', i)
    if (amp === -1) {
      out += raw.slice(i)
      break
    }
    out += raw.slice(i, amp)
    const semi = raw.indexOf(';', amp + 1)
    if (semi === -1)
      throw new Error('Malformed XML: bare ampersand')
    const entity = raw.slice(amp + 1, semi)
    if (entity === 'amp')
      out += '&'
    else if (entity === 'lt')
      out += '<'
    else if (entity === 'gt')
      out += '>'
    else if (entity === 'quot')
      out += '"'
    else if (entity === 'apos')
      out += '\''
    else if (/^#\d+$/.test(entity))
      out += decodeNumericCodePoint(entity.slice(1), 10, entity)
    else if (/^#x[0-9a-fA-F]+$/.test(entity))
      out += decodeNumericCodePoint(entity.slice(2), 16, entity)
    else
      throw new Error(`Malformed XML: unknown entity &${entity};`)
    i = semi + 1
  }
  return out
}

/**
 * Strict XML-subset parser for Pele's SVG output.
 *
 * Rejects comments, CDATA, DOCTYPE, processing instructions, single-quoted or
 * unquoted attributes, duplicate attributes, bare `&`, mismatched or unclosed
 * tags, and trailing/multiple root elements.
 */
function parseStrictXml(input: string): XmlElementNode {
  let pos = 0
  const len = input.length

  const skipWs = () => {
    while (pos < len) {
      const code = input.charCodeAt(pos)
      if (code === 32 || code === 9 || code === 10 || code === 13)
        pos++
      else
        break
    }
  }

  const readName = (): string => {
    const start = pos
    while (pos < len) {
      const ch = input[pos]!
      if (/[\w:.-]/.test(ch))
        pos++
      else
        break
    }
    const name = input.slice(start, pos)
    if (!XML_NAME_RE.test(name))
      throw new Error(`Malformed XML: invalid name "${name}"`)
    return name
  }

  const parseElement = (): XmlElementNode => {
    if (input[pos] !== '<')
      throw new Error('Malformed XML: expected "<"')
    pos++
    if (pos >= len)
      throw new Error('Malformed XML: unexpected end of input')
    const next = input[pos]!
    if (next === '!' || next === '?' || next === '/')
      throw new Error(`Malformed XML: disallowed construct "<${next}"`)

    const tag = readName()
    const attrs = new Map<string, string>()

    while (pos < len) {
      const beforeWs = pos
      skipWs()
      if (pos >= len)
        throw new Error(`Malformed XML: unclosed start tag <${tag}>`)

      if (input[pos] === '>' || (input[pos] === '/' && input[pos + 1] === '>'))
        break

      if (pos === beforeWs)
        throw new Error(`Malformed XML: missing whitespace before attribute in <${tag}>`)

      const attrName = readName()
      if (attrs.has(attrName))
        throw new Error(`Malformed XML: duplicate attribute "${attrName}" on <${tag}>`)

      skipWs()
      if (input[pos] !== '=')
        throw new Error(`Malformed XML: expected "=" after attribute "${attrName}"`)
      pos++
      skipWs()

      if (input[pos] !== '"')
        throw new Error(`Malformed XML: attribute "${attrName}" must use double quotes`)
      pos++

      const valStart = pos
      while (pos < len && input[pos] !== '"') {
        if (input[pos] === '<')
          throw new Error(`Malformed XML: raw "<" inside attribute "${attrName}"`)
        pos++
      }
      if (pos >= len)
        throw new Error(`Malformed XML: unterminated attribute "${attrName}"`)

      const rawVal = input.slice(valStart, pos)
      pos++ // consume closing '"'
      attrs.set(attrName, decodeXmlEntities(rawVal))
    }

    if (input[pos] === '/' && input[pos + 1] === '>') {
      pos += 2
      return {
        kind: 'element',
        tag,
        attrs,
        children: [],
      }
    }
    if (input[pos] !== '>')
      throw new Error(`Malformed XML: expected ">" to close <${tag}>`)
    pos++

    const children: XmlNode[] = []
    while (pos < len) {
      if (input[pos] === '<') {
        if (input[pos + 1] === '/') {
          pos += 2
          const closeTag = readName()
          skipWs()
          if (input[pos] !== '>')
            throw new Error(`Malformed XML: expected ">" in closing tag </${closeTag}>`)
          pos++
          if (closeTag !== tag)
            throw new Error(`Malformed XML: mismatched closing tag </${closeTag}> for <${tag}>`)
          return {
            kind: 'element',
            tag,
            attrs,
            children,
          }
        }
        if (input[pos + 1] === '!' || input[pos + 1] === '?')
          throw new Error(`Malformed XML: disallowed construct "<${input[pos + 1]}"`)
        children.push(parseElement())
      }
      else {
        const textStart = pos
        while (pos < len && input[pos] !== '<') {
          if (input[pos] === '>')
            throw new Error('Malformed XML: bare ">" in text node')
          pos++
        }
        const rawText = input.slice(textStart, pos)
        children.push({
          kind: 'text',
          value: decodeXmlEntities(rawText),
        })
      }
    }

    throw new Error(`Malformed XML: unclosed tag <${tag}>`)
  }

  skipWs()
  if (pos >= len)
    throw new Error('Malformed XML: empty SVG input')

  const root = parseElement()
  skipWs()
  if (pos !== len)
    throw new Error('Malformed XML: trailing content after root element')
  if (root.tag !== 'svg')
    throw new Error(`Malformed XML: root element must be <svg>, got <${root.tag}>`)

  return root
}

/**
 * Validate a single CSS value for Pele SVG output using forward CSS
 * `<function-token>` scanning.
 */
export function filterPeleCssValue(value: string): string | undefined {
  const trimmed = value.trim()
  if (!trimmed || trimmed.length > MAX_CSS_VALUE_LENGTH)
    return undefined
  if (hasControlChar(trimmed))
    return undefined
  if (trimmed.includes('/*') || trimmed.includes('*/'))
    return undefined
  if (!CSS_VALUE_CHARS_RE.test(trimmed))
    return undefined

  const fnStack: string[] = []
  let quote: '"' | '\'' | null = null
  let i = 0
  while (i < trimmed.length) {
    const ch = trimmed[i]!
    if (quote !== null) {
      if (ch === quote)
        quote = null
      i++
      continue
    }
    if (ch === '"' || ch === '\'') {
      quote = ch
      i++
      continue
    }
    // CSS `<ident-token>` immediately followed by `(` forms a `<function-token>`
    // with zero intervening whitespace. A bare `-` operator (e.g. `100% - (10px)`)
    // is never an identifier start.
    const isIdentStart = /[a-z_]/i.test(ch)
      || (ch === '-' && i + 1 < trimmed.length && /[a-z_-]/i.test(trimmed[i + 1]!))
    if (isIdentStart) {
      const identStart = i
      i++
      while (i < trimmed.length && /[\w-]/.test(trimmed[i]!))
        i++
      if (trimmed[i] === '(') {
        const fnName = trimmed.slice(identStart, i).toLowerCase()
        if (!ALLOWED_CSS_FUNCTIONS.has(fnName))
          return undefined
        if (fnName === 'var') {
          let argPos = i + 1
          while (argPos < trimmed.length && /\s/.test(trimmed[argPos]!))
            argPos++
          let argEnd = argPos
          while (argEnd < trimmed.length && /[\w-]/.test(trimmed[argEnd]!))
            argEnd++
          const varName = trimmed.slice(argPos, argEnd)
          if (!ALLOWED_VAR_NAME_RE.test(varName))
            return undefined
          let afterVar = argEnd
          while (afterVar < trimmed.length && /\s/.test(trimmed[afterVar]!))
            afterVar++
          if (trimmed[afterVar] !== ',' && trimmed[afterVar] !== ')')
            return undefined
        }
        fnStack.push(fnName)
        i++ // consume '('
      }
      continue
    }
    if (ch === '(') {
      // Bare parenthesized sub-expressions are valid only inside `calc(...)`.
      if (!fnStack.includes('calc'))
        return undefined
      fnStack.push('')
      i++
      continue
    }
    if (ch === ')') {
      if (fnStack.length === 0)
        return undefined
      fnStack.pop()
      i++
      continue
    }
    i++
  }

  if (quote !== null || fnStack.length !== 0)
    return undefined

  return trimmed
}

/**
 * Unwrap `url(#id) <fallback>` paint values to their validated `<fallback>`,
 * dropping bare `url(#id)` without fallback and any other `url(...)`.
 */
function filterPaintValue(rawValue: string): string | undefined {
  const trimmed = rawValue.trim()
  const fallbackMatch = URL_FALLBACK_RE.exec(trimmed)
  if (fallbackMatch)
    return filterPeleCssValue(fallbackMatch[1]!)
  return filterPeleCssValue(trimmed)
}

/**
 * Filter an inline SVG `style` attribute down to Pele's 25 allowed CSS
 * properties plus private custom properties matching `/^--_[a-z]{1,3}$/`.
 * Explicitly blocks `--pele-series-*` declarations as a second defense layer.
 */
export function filterPeleStyle(style: string): string {
  const kept: string[] = []
  for (const decl of style.split(';')) {
    const trimmed = decl.trim()
    if (!trimmed)
      continue
    const colon = trimmed.indexOf(':')
    if (colon <= 0)
      continue
    const prop = trimmed.slice(0, colon).trim().toLowerCase()
    if (!ALLOWED_STYLE_PROPERTIES.has(prop) && !PRIVATE_CUSTOM_PROP_RE.test(prop))
      continue
    const rawVal = trimmed.slice(colon + 1)
    const val = prop === 'fill' || prop === 'stroke'
      ? filterPaintValue(rawVal)
      : filterPeleCssValue(rawVal)
    if (val !== undefined)
      kept.push(`${prop}:${val}`)
  }
  return kept.join(';')
}

/** Extract all concatenated text inside an element subtree. */
function extractTextContent(node: XmlElementNode): string {
  let out = ''
  for (const child of node.children) {
    if (child.kind === 'text')
      out += child.value
    else
      out += extractTextContent(child)
  }
  return out
}

/** Classify a raw `<a>` `href` for app mode into a verified `data-*` attribute, or undefined. */
function classifyAppDiagramLinkHref(
  rawHref: string,
  isLocalLink: (href: string) => boolean,
): [string, string] | undefined {
  const trimmed = rawHref.trim()
  if (!trimmed || hasControlChar(trimmed))
    return undefined
  if (LOWERCASE_HTTP_RE.test(trimmed)) {
    try {
      void new URL(trimmed)
      return [DIAGRAM_LINK_ATTRIBUTE, trimmed]
    }
    catch {
      return undefined
    }
  }
  if (isLocalLink(trimmed))
    return [DIAGRAM_LOCAL_LINK_ATTRIBUTE, trimmed]
  return undefined
}

/**
 * Classify a diagram `href` under the documentation site's strict link policy.
 *
 * Accepts:
 * - Same-origin root-relative paths starting with a single `/` (rejecting `//`,
 *   backslashes `\`, and ASCII control characters) as `{ kind: 'site', href }`.
 * - Valid lowercase `http://` or `https://` URLs with a non-empty hostname as
 *   `{ kind: 'external', href }`.
 *
 * Rejects every other input (`null`), including relative paths, bare `#sec`,
 * uppercase `HTTPS://`, `javascript:`, `data:`, `file:`, `//evil`, `/\evil`,
 * Windows drive paths, empty strings, and malformed URLs.
 */
export function classifySiteDiagramHref(rawHref: string): ClassifiedSiteDiagramHref | null {
  const trimmed = rawHref.trim()
  if (!trimmed || hasControlChar(trimmed))
    return null
  if (LOWERCASE_HTTP_RE.test(trimmed)) {
    try {
      const parsed = new URL(trimmed)
      if (!parsed.hostname)
        return null
      return { kind: 'external', href: trimmed }
    }
    catch {
      return null
    }
  }
  if (trimmed.startsWith('/') && !trimmed.startsWith('//') && !trimmed.includes('\\'))
    return { kind: 'site', href: trimmed }
  return null
}

type AttributeValidator = (rawVal: string) => string | undefined

function validateTrimmedRegex(re: RegExp): AttributeValidator {
  return (rawVal) => {
    const trimmed = rawVal.trim()
    return re.test(trimmed)
      ? trimmed
      : undefined
  }
}

function validateExactSet(...allowed: readonly string[]): AttributeValidator {
  const set = new Set(allowed)
  return rawVal => (set.has(rawVal)
    ? rawVal
    : undefined)
}

const validateNumericLength: AttributeValidator = validateTrimmedRegex(NUMBER_OR_LENGTH_RE)

const validateRadiusLength: AttributeValidator = (rawVal) => {
  const trimmed = rawVal.trim()
  return NUMBER_OR_LENGTH_RE.test(trimmed)
    ? trimmed
    : filterPeleCssValue(trimmed)
}

const validateSafeToken: AttributeValidator = validateTrimmedRegex(SAFE_TOKEN_RE)

const ATTRIBUTE_VALIDATORS: Readonly<Record<string, AttributeValidator>> = {
  'style': rawVal => filterPeleStyle(rawVal) || undefined,
  'fill': filterPaintValue,
  'stroke': filterPaintValue,
  'xmlns': validateExactSet('http://www.w3.org/2000/svg'),
  'xml:space': validateExactSet('preserve', 'default'),
  'viewBox': validateTrimmedRegex(VIEWBOX_RE),
  'points': validateTrimmedRegex(POINTS_RE),
  'd': rawVal => (PATH_D_RE.test(rawVal)
    ? rawVal
    : undefined),
  'transform': rawVal => (TRANSFORM_FN_RE.test(rawVal)
    ? rawVal.trim()
    : undefined),
  'class': validateTrimmedRegex(CLASS_RE),
  'preserveAspectRatio': validateTrimmedRegex(PRESERVE_ASPECT_RE),
  'aria-hidden': validateExactSet('true', 'false'),
  'lengthAdjust': validateExactSet('spacing', 'spacingAndGlyphs'),
  // Control characters were already rejected before reaching ATTRIBUTE_VALIDATORS.
  'aria-label': rawVal => truncateUtf16Safe(rawVal.trim(), MAX_ARIA_LABEL_LENGTH) || undefined,
  'role': validateSafeToken,
  'aria-roledescription': validateSafeToken,
  'data-icon': validateSafeToken,
  'data-id': validateSafeToken,
  'x': validateNumericLength,
  'y': validateNumericLength,
  'x1': validateNumericLength,
  'y1': validateNumericLength,
  'x2': validateNumericLength,
  'y2': validateNumericLength,
  'cx': validateNumericLength,
  'cy': validateNumericLength,
  'r': validateNumericLength,
  'rx': validateRadiusLength,
  'ry': validateRadiusLength,
  'width': validateNumericLength,
  'height': validateNumericLength,
  'dx': validateNumericLength,
  'dy': validateNumericLength,
  'textLength': validateNumericLength,
  'fill-opacity': filterPeleCssValue,
  'fill-rule': filterPeleCssValue,
  'stroke-width': filterPeleCssValue,
  'stroke-dasharray': filterPeleCssValue,
  'stroke-dashoffset': filterPeleCssValue,
  'stroke-linecap': filterPeleCssValue,
  'stroke-linejoin': filterPeleCssValue,
  'stroke-opacity': filterPeleCssValue,
  'opacity': filterPeleCssValue,
  'color': filterPeleCssValue,
  'font-size': filterPeleCssValue,
  'font-family': filterPeleCssValue,
  'font-weight': filterPeleCssValue,
  'font-style': filterPeleCssValue,
  'text-decoration': filterPeleCssValue,
  'letter-spacing': filterPeleCssValue,
  'word-spacing': filterPeleCssValue,
  'text-anchor': filterPeleCssValue,
  'dominant-baseline': filterPeleCssValue,
  'baseline-shift': filterPeleCssValue,
  'vector-effect': filterPeleCssValue,
  'shape-rendering': filterPeleCssValue,
  'paint-order': filterPeleCssValue,
}

function isAttrAllowedForTag(tag: string, attr: string): boolean {
  if (tag === 'svg')
    return SVG_ATTRS.has(attr)
  if (PRESENTATION_ATTRS.has(attr))
    return true
  return TAG_EXTRA_ATTRS[tag]?.has(attr) === true
}

function sanitizeAttribute(tag: string, attr: string, rawVal: string): string | undefined {
  const lower = attr.toLowerCase()
  if (lower.startsWith('on') || FORBIDDEN_INPUT_ATTRS.has(lower))
    return undefined
  if (!isAttrAllowedForTag(tag, attr))
    return undefined
  if (hasControlChar(rawVal))
    return undefined
  const validator = Object.hasOwn(ATTRIBUTE_VALIDATORS, attr)
    ? ATTRIBUTE_VALIDATORS[attr]
    : undefined
  return validator?.(rawVal)
}

function resolveAnchorElement(
  rawHref: string | undefined,
  options: SanitizePeleSvgOptions,
): { tag: 'a' | 'g', attrs: Array<[string, string]> } {
  if (options.linkMode === 'site') {
    const classified = rawHref !== undefined
      ? classifySiteDiagramHref(rawHref)
      : null
    if (classified === null)
      return { tag: 'g', attrs: [] }
    const attrs: Array<[string, string]> = [
      ['href', classified.href],
    ]
    if (classified.kind === 'external')
      attrs.push(['target', '_blank'], ['rel', 'noopener noreferrer'])
    return { tag: 'a', attrs }
  }
  const verified = rawHref !== undefined
    ? classifyAppDiagramLinkHref(rawHref, options.isLocalLink)
    : undefined
  return {
    tag: 'g',
    attrs: verified !== undefined
      ? [verified]
      : [],
  }
}

function sanitizeElement(
  node: XmlElementNode,
  isRoot: boolean,
  options: SanitizePeleSvgOptions,
): XmlElementNode | null {
  let targetTag: string
  let verifiedLinkAttrs: Array<[string, string]> = []

  if (node.tag === 'a') {
    const resolved = resolveAnchorElement(node.attrs.get('href'), options)
    targetTag = resolved.tag
    verifiedLinkAttrs = resolved.attrs
  }
  else {
    if (!ALLOWED_ELEMENTS.has(node.tag))
      return null
    targetTag = node.tag
  }

  const cleanAttrs = new Map<string, string>()
  for (const [attr, val] of node.attrs) {
    const sanitized = sanitizeAttribute(targetTag, attr, val)
    if (sanitized !== undefined)
      cleanAttrs.set(attr, sanitized)
  }

  for (const [attr, val] of verifiedLinkAttrs)
    cleanAttrs.set(attr, val)

  // Promote the root <svg>'s first direct <title> child into `aria-label` when absent.
  if (isRoot && !cleanAttrs.has('aria-label')) {
    const directTitle = node.children.find(
      (child): child is XmlElementNode => child.kind === 'element' && child.tag === 'title',
    )
    if (directTitle) {
      const label = sanitizeTitleForAriaLabel(extractTextContent(directTitle))
      if (label)
        cleanAttrs.set('aria-label', label)
    }
  }

  const cleanChildren: XmlNode[] = []
  for (const child of node.children) {
    if (child.kind === 'text') {
      cleanChildren.push({
        kind: 'text',
        value: stripXmlForbiddenTextChars(child.value),
      })
    }
    else {
      const sanitizedChild = sanitizeElement(child, false, options)
      if (sanitizedChild !== null)
        cleanChildren.push(sanitizedChild)
    }
  }

  return {
    kind: 'element',
    tag: targetTag,
    attrs: cleanAttrs,
    children: cleanChildren,
  }
}

function serializeXmlNode(node: XmlNode): string {
  if (node.kind === 'text')
    return escapeXml(node.value)
  let out = `<${node.tag}`
  for (const [attr, val] of node.attrs)
    out += ` ${attr}="${escapeXml(val)}"`
  if (node.children.length === 0)
    return `${out}/>`
  out += '>'
  for (const child of node.children)
    out += serializeXmlNode(child)
  return `${out}</${node.tag}>`
}

/**
 * Parse and strictly sanitize a Pele-rendered SVG string under the given link policy.
 * Throws if `rawSvg` violates the strict XML subset.
 */
export function sanitizePeleSvgCore(rawSvg: string, options: SanitizePeleSvgOptions): string {
  const parsed = parseStrictXml(rawSvg)
  const sanitized = sanitizeElement(parsed, true, options)
  if (!sanitized)
    throw new Error('Malformed XML: root <svg> element was rejected')
  return serializeXmlNode(sanitized)
}

/**
 * Parse and strictly sanitize a Pele-rendered SVG string for the documentation
 * site, preserving verified same-origin `/...` and hardened external `http(s)://`
 * `<a href>` anchors while converting all other anchors to inert `<g>`.
 */
export function sanitizePeleSvgForSite(rawSvg: string): string {
  return sanitizePeleSvgCore(rawSvg, { linkMode: 'site' })
}
