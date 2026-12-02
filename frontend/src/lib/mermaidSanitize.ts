// Strict worker-side XML-subset parser and allowlist sanitizer for Pele SVG output.
//
// Runs inside `mermaidWorker.ts` with zero DOM globals required. Enforces:
// - Strict XML-subset syntax (rejects comments, CDATA, DOCTYPE, PIs, unquoted
//   or single-quoted attributes, duplicate attributes, bare `&`, mismatched tags).
// - Root `<title>` promotion to `aria-label` (max 500 chars) and removal of all
//   `<title>`, `<desc>`, `id`, `aria-labelledby`, and `aria-describedby`.
// - Conversion of every `<a>` into an inert `<g>` carrying verified
//   `data-diagram-link` (lowercase http/https) or `data-diagram-local-link`
//   (`isLocalLinkHref`) attributes, stripping forged input link attributes.
// - Strict 11-element SVG allowlist, per-tag attribute allowlist, and CSS
//   declaration/value allowlist (blocking `--pele-series-*` declarations and
//   unsafe CSS functions or foreign `var(...)` reads).

import { isLocalLinkHref } from '~/lib/localLinks'
import { DIAGRAM_LINK_ATTRIBUTE, DIAGRAM_LOCAL_LINK_ATTRIBUTE } from '~/lib/mermaidProtocol'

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

const TAG_EXTRA_ATTRS: Readonly<Record<string, ReadonlySet<string>>> = {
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
  polyline: new Set(['points']),
  polygon: new Set(['points']),
  path: new Set(['d']),
  text: new Set([
    'x',
    'y',
    'dx',
    'dy',
    'textLength',
    'lengthAdjust',
    'xml:space',
  ]),
  tspan: new Set([
    'x',
    'y',
    'dx',
    'dy',
    'textLength',
    'lengthAdjust',
    'xml:space',
  ]),
}

const CSS_VALUED_ATTRS = new Set([
  'fill-opacity',
  'fill-rule',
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
  'vector-effect',
  'shape-rendering',
  'paint-order',
])

const NUMERIC_LENGTH_ATTRS = new Set([
  'x',
  'y',
  'x1',
  'y1',
  'x2',
  'y2',
  'cx',
  'cy',
  'r',
  'rx',
  'ry',
  'width',
  'height',
  'dx',
  'dy',
  'textLength',
])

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

function hasControlChar(value: string): boolean {
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i)
    if (code <= 0x1F || code === 0x7F)
      return true
  }
  return false
}

function stripControlChars(value: string): string {
  let out = ''
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i)
    if (code > 0x1F && code !== 0x7F)
      out += value[i]!
  }
  return out
}

function escapeXml(value: string): string {
  return value
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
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
    if (entity === 'amp') {
      out += '&'
    }
    else if (entity === 'lt') {
      out += '<'
    }
    else if (entity === 'gt') {
      out += '>'
    }
    else if (entity === 'quot') {
      out += '"'
    }
    else if (entity === 'apos') {
      out += '\''
    }
    else if (/^#\d+$/.test(entity)) {
      const cp = Number.parseInt(entity.slice(1), 10)
      if (!Number.isFinite(cp) || cp <= 0 || cp > 0x10FFFF || (cp >= 0xD800 && cp <= 0xDFFF))
        throw new Error(`Malformed XML: invalid numeric character reference &${entity};`)
      out += String.fromCodePoint(cp)
    }
    else if (/^#x[0-9a-fA-F]+$/.test(entity)) {
      const cp = Number.parseInt(entity.slice(2), 16)
      if (!Number.isFinite(cp) || cp <= 0 || cp > 0x10FFFF || (cp >= 0xD800 && cp <= 0xDFFF))
        throw new Error(`Malformed XML: invalid hex character reference &${entity};`)
      out += String.fromCodePoint(cp)
    }
    else {
      throw new Error(`Malformed XML: unknown entity &${entity};`)
    }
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
 * Validate a single CSS value for Pele SVG output.
 *
 * Permits Unicode font names (e.g. `"맑은 고딕"`), safe color/calc/var CSS
 * functions, and `var(--_*)` / `var(--pele-*)` custom-property references while
 * rejecting unsafe functions, unbalanced parentheses, control characters, CSS
 * escapes, and over-long values.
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

  // Track parentheses and quotes; inspect every CSS function invocation outside quotes.
  let parenDepth = 0
  let quote: '"' | '\'' | null = null
  for (let i = 0; i < trimmed.length; i++) {
    const ch = trimmed[i]!
    if (quote !== null) {
      if (ch === quote)
        quote = null
      continue
    }
    if (ch === '"' || ch === '\'') {
      quote = ch
      continue
    }
    if (ch === '(') {
      parenDepth++
      // Walk backward over whitespace and identifier characters to inspect the function name.
      let fnEnd = i
      while (fnEnd > 0 && /\s/.test(trimmed[fnEnd - 1]!))
        fnEnd--
      let fnStart = fnEnd
      while (fnStart > 0 && /[\w-]/.test(trimmed[fnStart - 1]!))
        fnStart--
      const fnName = trimmed.slice(fnStart, fnEnd).toLowerCase()
      if (!fnName) {
        // Parenthesised sub-expressions inside calc(...) are valid; top-level bare `(...)` is rejected.
        if (parenDepth === 1)
          return undefined
      }
      else {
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
          // Ensure varName is immediately followed by optional whitespace then `,` or `)`.
          let afterVar = argEnd
          while (afterVar < trimmed.length && /\s/.test(trimmed[afterVar]!))
            afterVar++
          if (trimmed[afterVar] !== ',' && trimmed[afterVar] !== ')')
            return undefined
        }
      }
    }
    else if (ch === ')') {
      parenDepth--
      if (parenDepth < 0)
        return undefined
    }
  }

  if (quote !== null || parenDepth !== 0)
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

/** Classify a raw `<a>` `href` attribute into a verified diagram link attribute, or undefined. */
function classifyDiagramLinkHref(rawHref: string): [string, string] | undefined {
  const trimmed = rawHref.trim()
  if (!trimmed || hasControlChar(trimmed))
    return undefined
  if (LOWERCASE_HTTP_RE.test(trimmed)) {
    try {
      const url = new URL(trimmed)
      if (url.protocol === 'http:' || url.protocol === 'https:')
        return [DIAGRAM_LINK_ATTRIBUTE, trimmed]
    }
    catch {
      return undefined
    }
    return undefined
  }
  if (isLocalLinkHref(trimmed))
    return [DIAGRAM_LOCAL_LINK_ATTRIBUTE, trimmed]
  return undefined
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

  if (attr === 'style') {
    const filtered = filterPeleStyle(rawVal)
    return filtered || undefined
  }
  if (attr === 'fill' || attr === 'stroke')
    return filterPaintValue(rawVal)
  if (attr === 'xmlns') {
    return rawVal === 'http://www.w3.org/2000/svg'
      ? rawVal
      : undefined
  }
  if (attr === 'xml:space') {
    return rawVal === 'preserve' || rawVal === 'default'
      ? rawVal
      : undefined
  }
  if (attr === 'viewBox') {
    return VIEWBOX_RE.test(rawVal.trim())
      ? rawVal.trim()
      : undefined
  }
  if (attr === 'points') {
    return POINTS_RE.test(rawVal.trim())
      ? rawVal.trim()
      : undefined
  }
  if (attr === 'd') {
    return PATH_D_RE.test(rawVal)
      ? rawVal
      : undefined
  }
  if (attr === 'transform') {
    return TRANSFORM_FN_RE.test(rawVal)
      ? rawVal.trim()
      : undefined
  }
  if (attr === 'class') {
    return CLASS_RE.test(rawVal.trim())
      ? rawVal.trim()
      : undefined
  }
  if (attr === 'preserveAspectRatio') {
    return PRESERVE_ASPECT_RE.test(rawVal.trim())
      ? rawVal.trim()
      : undefined
  }
  if (attr === 'aria-hidden') {
    return rawVal === 'true' || rawVal === 'false'
      ? rawVal
      : undefined
  }
  if (attr === 'lengthAdjust') {
    return rawVal === 'spacing' || rawVal === 'spacingAndGlyphs'
      ? rawVal
      : undefined
  }
  if (attr === 'aria-label') {
    const cleaned = stripControlChars(rawVal).trim().slice(0, MAX_ARIA_LABEL_LENGTH)
    return cleaned || undefined
  }
  if (attr === 'role' || attr === 'aria-roledescription' || attr === 'data-icon' || attr === 'data-id') {
    return SAFE_TOKEN_RE.test(rawVal.trim())
      ? rawVal.trim()
      : undefined
  }
  if (NUMERIC_LENGTH_ATTRS.has(attr)) {
    const trimmed = rawVal.trim()
    if (NUMBER_OR_LENGTH_RE.test(trimmed))
      return trimmed
    if (attr === 'rx' || attr === 'ry')
      return filterPeleCssValue(trimmed)
    return undefined
  }
  if (CSS_VALUED_ATTRS.has(attr))
    return filterPeleCssValue(rawVal)

  return undefined
}

function sanitizeElement(node: XmlElementNode, isRoot: boolean): XmlElementNode | null {
  let targetTag = node.tag
  let verifiedLinkAttr: [string, string] | undefined

  if (node.tag === 'a') {
    targetTag = 'g'
    const rawHref = node.attrs.get('href')
    if (rawHref !== undefined)
      verifiedLinkAttr = classifyDiagramLinkHref(rawHref)
  }

  if (!ALLOWED_ELEMENTS.has(targetTag))
    return null

  const cleanAttrs = new Map<string, string>()
  for (const [attr, val] of node.attrs) {
    const sanitized = sanitizeAttribute(targetTag, attr, val)
    if (sanitized !== undefined)
      cleanAttrs.set(attr, sanitized)
  }

  if (verifiedLinkAttr !== undefined)
    cleanAttrs.set(verifiedLinkAttr[0], verifiedLinkAttr[1])

  // Promote the root <svg>'s first direct <title> child into `aria-label` when absent.
  if (isRoot && !cleanAttrs.has('aria-label')) {
    const directTitle = node.children.find(
      (child): child is XmlElementNode => child.kind === 'element' && child.tag === 'title',
    )
    if (directTitle) {
      const label = stripControlChars(extractTextContent(directTitle)).trim().slice(0, MAX_ARIA_LABEL_LENGTH)
      if (label)
        cleanAttrs.set('aria-label', label)
    }
  }

  const cleanChildren: XmlNode[] = []
  for (const child of node.children) {
    if (child.kind === 'text') {
      cleanChildren.push(child)
    }
    else {
      const sanitizedChild = sanitizeElement(child, false)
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
  let attrStr = ''
  for (const [name, value] of node.attrs)
    attrStr += ` ${name}="${escapeXml(value)}"`
  if (node.children.length === 0)
    return `<${node.tag}${attrStr}/>`
  let inner = ''
  for (const child of node.children)
    inner += serializeXmlNode(child)
  return `<${node.tag}${attrStr}>${inner}</${node.tag}>`
}

/**
 * Parse, validate, and sanitize a Pele-rendered SVG string into a standalone,
 * safe XML SVG string. Throws on malformed XML or non-`<svg>` root input.
 */
export function sanitizePeleSvg(svg: string): string {
  const parsed = parseStrictXml(svg)
  const sanitized = sanitizeElement(parsed, true)
  if (!sanitized)
    throw new Error('Sanitizer rejected root <svg> element')
  return serializeXmlNode(sanitized)
}
