import { isObject } from '~/lib/jsonPick'
import { isLocalLinkHref } from './localLinks'

export const HTML_PREVIEW_LIMITS = {
  nodes: 2000,
  styleRules: 500,
  declarations: 32,
  timers: 32,
  pendingJobs: 32,
  rate: 30,
  requestTimeoutMs: 250,
  startupTimeoutMs: 5000,
  sliceMs: 50,
  heapBytes: 16 * 1024 * 1024,
  stackBytes: 256 * 1024,
  stringLength: 4096,
  nodeDepth: 48,
  maxPatches: 256,
  maxQueryMatches: 256,
  maxImageCharacters: 96 * 1024,
} as const

const allowedHtml = [
  'article',
  'section',
  'header',
  'footer',
  'main',
  'nav',
  'aside',
  'div',
  'span',
  'p',
  'h1',
  'h2',
  'h3',
  'h4',
  'h5',
  'h6',
  'label',
  'small',
  'strong',
  'b',
  'em',
  'i',
  'u',
  's',
  'sub',
  'sup',
  'mark',
  'abbr',
  'cite',
  'q',
  'time',
  'kbd',
  'samp',
  'var',
  'pre',
  'code',
  'br',
  'hr',
  'blockquote',
  'ol',
  'ul',
  'li',
  'dl',
  'dt',
  'dd',
  'details',
  'summary',
  'a',
  'button',
  'input',
  'textarea',
  'select',
  'option',
  'optgroup',
  'fieldset',
  'legend',
  'output',
  'progress',
  'meter',
  'img',
  'figure',
  'figcaption',
  'table',
  'caption',
  'colgroup',
  'col',
  'thead',
  'tbody',
  'tfoot',
  'tr',
  'th',
  'td',
] as const

const allowedSvg = [
  'svg',
  'g',
  'path',
  'circle',
  'ellipse',
  'line',
  'polyline',
  'polygon',
  'rect',
  'text',
  'tspan',
  'title',
  'desc',
] as const

export type HtmlTag = typeof allowedHtml[number]
export type SvgTag = typeof allowedSvg[number]
export type AllowedTag = HtmlTag | SvgTag | '#text'

const svgTags: ReadonlySet<string> = new Set(allowedSvg)
const tags: ReadonlySet<string> = new Set([
  ...allowedHtml,
  ...allowedSvg,
  '#text',
])
export const isSvgProjectionTag = (tag: string): tag is SvgTag => svgTags.has(tag)
export const isProjectionTag = (tag: string): tag is AllowedTag => tags.has(tag)

export const identityToken = /^[a-z_][\w-]{0,63}$/iu
export const customPropertyName = /^--[a-z][a-z0-9-]{0,47}$/u
export const dataAttributeName = /^data-[a-z][a-z0-9-]{0,47}$/u
const tokenList = /^[a-z_][\w-]{0,63}(?: [a-z_][\w-]{0,63}){0,24}$/iu
const lengthValue = /^-?(?:\d{1,5}(?:\.\d{1,5})?|\.\d{1,5})(?:px|rem|em|%|deg|vh|vw|ch|fr)?$/u
const calcLengthValue = /^calc\(-?(?:\d{1,5}(?:\.\d{1,5})?|\.\d{1,5})(?:px|rem|em|%|vh|vw|ch) [+-] -?(?:\d{1,5}(?:\.\d{1,5})?|\.\d{1,5})(?:px|rem|em|%|vh|vw|ch)\)$/u
const dimensionList = /^[-\d.,\s]{1,1600}$/u
const paint = /^(?:#[a-f\d]{3,8}|[a-z]{1,24}|rgba?\([\d.,% /]{1,64}\)|hsla?\([\d.,% /a-z]{1,64}\)|oklch\([\d.,% /]{1,64}\))$/iu
const pathData = /^[mlhvcsqtaz0-9e+.,\s-]{1,4096}$/iu
const transformValue = /^(?:none|(?:(?:translate|translateX|translateY|rotate|scale|scaleX|scaleY)\([-\d,. %a-z]{1,40}\) ?){1,4})$/u
export const rasterSource = /^data:image\/(?:png|jpeg);base64,[a-z\d+/]+={0,2}$/iu
const projectionNodeId = /^n\d{1,4}$/u
const integerRange = /^-?\d{1,4}$/u

const textAttributes = new Set([
  'title',
  'alt',
  'aria-label',
  'placeholder',
  'value',
  'datetime',
])
export const booleanAttributes: ReadonlySet<string> = new Set([
  'open',
  'checked',
  'disabled',
  'hidden',
  'selected',
  'readonly',
])
const dimensionAttributes = new Set([
  'x',
  'y',
  'x1',
  'x2',
  'y1',
  'y2',
  'cx',
  'cy',
  'r',
  'rx',
  'ry',
  'width',
  'height',
  'stroke-width',
  'opacity',
  'min',
  'max',
  'step',
  'low',
  'high',
  'optimum',
  'font-size',
  'letter-spacing',
  'stroke-dashoffset',
])
const enumAttributes: Readonly<Record<string, readonly string[]>> = {
  'type': [
    'button',
    'range',
    'number',
    'text',
    'checkbox',
    'radio',
  ],
  'role': [
    'img',
    'group',
    'status',
    'presentation',
    'note',
    'tablist',
    'tab',
    'tabpanel',
    'region',
    'list',
    'listitem',
    'menu',
    'menuitem',
    'alert',
    'progressbar',
    'toolbar',
  ],
  'aria-hidden': ['true', 'false'],
  'aria-pressed': ['true', 'false', 'mixed'],
  'aria-expanded': ['true', 'false'],
  'aria-selected': ['true', 'false'],
  'aria-current': [
    'page',
    'step',
    'location',
    'date',
    'time',
    'true',
    'false',
  ],
  'aria-live': ['off', 'polite', 'assertive'],
  'tabindex': ['0', '-1'],
  'text-anchor': ['start', 'middle', 'end'],
  'dominant-baseline': [
    'auto',
    'middle',
    'central',
    'hanging',
    'text-top',
    'text-bottom',
  ],
  'stroke-linecap': ['butt', 'round', 'square'],
  'stroke-linejoin': ['miter', 'round', 'bevel'],
  'fill-rule': ['nonzero', 'evenodd'],
  'font-weight': [
    'normal',
    'bold',
    '300',
    '400',
    '500',
    '600',
    '700',
    '800',
  ],
  'scope': ['row', 'col', 'rowgroup', 'colgroup'],
}

const patchableAriaAttributes = new Set([
  'aria-hidden',
  'aria-pressed',
  'aria-expanded',
  'aria-selected',
  'aria-current',
  'aria-label',
  'aria-valuenow',
  'aria-valuemin',
  'aria-valuemax',
])

const selectorSafeAttributes = new Set([
  'open',
  'disabled',
  'hidden',
  'checked',
  'selected',
  'readonly',
  'type',
  'role',
  'scope',
  'aria-hidden',
  'aria-pressed',
  'aria-expanded',
  'aria-selected',
  'aria-current',
])

const HTTP_URL_RE = /^https?:\/\//
const FRAGMENT_HREF_RE = /^#([a-z_][\w-]{0,63})$/iu
const allowedAnchorRelTokens = new Set([
  'noopener',
  'noreferrer',
  'nofollow',
  'external',
])

export type ArtifactHtmlHref
  = | { kind: 'external', href: string }
    | { kind: 'fragment', targetId: string }
    | { kind: 'local', href: string }

/**
 * Classify an `<a href="...">` inside an HTML preview using the same external
 * `http(s)://` and local filesystem link rules as rendered Markdown, plus safe
 * in-document `#id` fragment links.
 */
export function classifyArtifactHtmlHref(rawHref: string): ArtifactHtmlHref | null {
  if (rawHref.length === 0 || rawHref.length > HTML_PREVIEW_LIMITS.stringLength || rawHref !== rawHref.trim())
    return null
  for (let i = 0; i < rawHref.length; i++) {
    const code = rawHref.charCodeAt(i)
    if (code <= 0x1F || code === 0x7F)
      return null
  }
  if (HTTP_URL_RE.test(rawHref)) {
    if (/\s/u.test(rawHref))
      return null
    let parsed: URL
    try {
      parsed = new URL(rawHref)
    }
    catch {
      return null
    }
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:')
      return null
    return { kind: 'external', href: rawHref }
  }
  const fragment = FRAGMENT_HREF_RE.exec(rawHref)
  if (fragment)
    return { kind: 'fragment', targetId: fragment[1]! }
  if (isLocalLinkHref(rawHref))
    return { kind: 'local', href: rawHref }
  return null
}

const controlProjectionTags = ['input', 'textarea', 'select'] as const

/** Tags whose live value is synchronized between the ShadowRoot DOM and the QuickJS guest. */
export function isControlProjectionTag(tag: AllowedTag): tag is typeof controlProjectionTags[number] {
  return (controlProjectionTags as readonly string[]).includes(tag)
}

export interface AttributeValue { name: string, value: string | boolean }
export interface AllowedDeclaration { property: string, value: string }
export interface ProjectionStyle { selector: string, declarations: AllowedDeclaration[] }
export interface ProjectionNode {
  id: string
  parentId: string | null
  tag: AllowedTag
  attributes: AttributeValue[]
  declarations: AllowedDeclaration[]
  text?: string
}
export interface ProjectionControlValue {
  nodeId: string
  value: string
  checked: boolean
}
export interface ProjectionUpdateTarget {
  tag: Exclude<AllowedTag, '#text'>
  acceptsText: boolean
}

/** Text updates may change text inside an element but must preserve its element descendants. */
export function projectionUpdateTargets(nodes: readonly ProjectionNode[]): Map<string, ProjectionUpdateTarget> {
  const containers = new Set(nodes.flatMap(node => node.tag === '#text' || node.parentId === null
    ? []
    : [node.parentId]))
  const targets = new Map<string, ProjectionUpdateTarget>()
  for (const { id, tag } of nodes) {
    if (tag !== '#text') {
      targets.set(id, {
        tag,
        acceptsText: !containers.has(id)
          && tag !== 'input'
          && tag !== 'textarea'
          && tag !== 'select'
          && tag !== 'optgroup'
          && tag !== 'img'
          && tag !== 'br'
          && tag !== 'hr'
          && tag !== 'col',
      })
    }
  }
  return targets
}

export type ProjectionPatch
  = | { nodeId: string, text: string }
    | { nodeId: string, attribute: string, value: string | number | boolean | null }
export type ProjectionEvent = 'click' | 'input' | 'change'

export interface PreviewRequestIdentity {
  previewId: string
  runGeneration: number
  requestId: number
}

export type PreviewRequest = PreviewRequestIdentity & (
  | { type: 'init', markup: string, reducedMotion: boolean }
  | { type: 'start' }
  | { type: 'input', nodeId: string, event: ProjectionEvent, value?: string | undefined, checked?: boolean | undefined }
  | { type: 'timer', timerId: string }
  | { type: 'motion', reducedMotion: boolean }
  | { type: 'dispose' }
)

export type PreviewResponse = PreviewRequestIdentity & (
  | { type: 'tree', nodes: ProjectionNode[], style: ProjectionStyle[], keyframes: ProjectionKeyframes[], scripts: boolean, diagnostic?: PreviewDiagnostic | undefined }
  | { type: 'patch', ops: ProjectionPatch[] }
  | { type: 'timerScheduled', timerId: string, delayMs: number, frame: boolean }
  | { type: 'timerCancelled', timerId: string }
  | { type: 'log', text: string }
  | { type: 'done' }
  | ({ type: 'failure' } & PreviewDiagnostic)
)

export interface ProjectionKeyframes { name: string, steps: { percent: number, declarations: AllowedDeclaration[] }[] }
export interface PreviewDiagnostic { line?: number | undefined, reason: string }

function allowNumericAriaValue(name: string, value: string): boolean {
  return (name === 'aria-valuenow' || name === 'aria-valuemin' || name === 'aria-valuemax')
    && /^-?\d{1,8}(?:\.\d{1,4})?$/u.test(value)
}

function allowIdRefAttribute(name: string, value: string): boolean {
  return (name === 'aria-controls' || name === 'aria-labelledby' || name === 'aria-describedby')
    && tokenList.test(value)
}

export function allowProjectionAttribute(tag: AllowedTag, name: string, value: string | boolean): boolean {
  if (tag === '#text')
    return false
  if (booleanAttributes.has(name)) {
    if (typeof value !== 'boolean')
      return false
    if (name === 'hidden')
      return !isSvgProjectionTag(tag)
    if (name === 'open')
      return tag === 'details'
    if (name === 'checked')
      return tag === 'input'
    if (name === 'selected')
      return tag === 'option'
    if (name === 'readonly')
      return tag === 'input' || tag === 'textarea'
    return tag === 'input' || tag === 'button' || tag === 'fieldset' || tag === 'textarea' || tag === 'select' || tag === 'option' || tag === 'optgroup'
  }
  if (typeof value !== 'string')
    return false
  if (name === 'src')
    return tag === 'img' && value.length <= HTML_PREVIEW_LIMITS.maxImageCharacters && rasterSource.test(value)
  if (value.length > HTML_PREVIEW_LIMITS.stringLength)
    return false
  if (name === 'href')
    return tag === 'a' && classifyArtifactHtmlHref(value) !== null
  if (name === 'target')
    return tag === 'a' && value === '_blank'
  if (name === 'rel')
    return tag === 'a' && value.length > 0 && value.split(' ').every(token => allowedAnchorRelTokens.has(token))
  if (name === 'id')
    return identityToken.test(value)
  if (name === 'class')
    return value === '' || tokenList.test(value)
  if (name === 'name' && (tag === 'input' || tag === 'textarea' || tag === 'select'))
    return identityToken.test(value)
  if (name === 'label' && (tag === 'option' || tag === 'optgroup'))
    return true
  if (name === 'rows' && tag === 'textarea')
    return /^[1-9]\d?$/u.test(value)
  if (name === 'cols' && tag === 'textarea')
    return /^[1-9]\d{0,2}$/u.test(value)
  if (name === 'maxlength' && (tag === 'input' || tag === 'textarea'))
    return /^[1-9]\d{0,3}$/u.test(value)
  if (name === 'size' && tag === 'select')
    return /^[1-9]\d?$/u.test(value)
  if (name === 'for' && tag === 'label')
    return identityToken.test(value)
  if (dataAttributeName.test(name))
    return value.length <= 160
  if (textAttributes.has(name))
    return true
  if (allowNumericAriaValue(name, value) || allowIdRefAttribute(name, value))
    return true
  if (name === 'viewBox')
    return tag === 'svg' && dimensionList.test(value)
  if (name === 'preserveAspectRatio')
    return tag === 'svg' && /^(?:none|x(?:Min|Mid|Max)Y(?:Min|Mid|Max)(?: (?:meet|slice))?)$/u.test(value)
  if (name === 'd')
    return tag === 'path' && pathData.test(value)
  if (name === 'points')
    return (tag === 'polyline' || tag === 'polygon') && dimensionList.test(value)
  if (name === 'fill' || name === 'stroke')
    return isSvgProjectionTag(tag) && paint.test(value)
  if (name === 'transform')
    return isSvgProjectionTag(tag) && transformValue.test(value)
  if (name === 'stroke-dasharray')
    return isSvgProjectionTag(tag) && (value === 'none' || /^[\d.,\s]{1,120}$/u.test(value))
  if (name === 'colspan' || name === 'rowspan')
    return (tag === 'td' || tag === 'th') && /^[1-9]\d?$/u.test(value)
  if (dimensionAttributes.has(name))
    return lengthValue.test(value)
  return Object.hasOwn(enumAttributes, name) && enumAttributes[name]!.includes(value)
}

/** Guest writes cannot change an element identity, resource, style, or control type. */
export function allowProjectionPatch(tag: AllowedTag, name: string, value: string | number | boolean | null): boolean {
  const allowedName = name === 'class'
    || name === 'value'
    || name === 'checked'
    || name === 'selected'
    || name === 'hidden'
    || name === 'disabled'
    || name === 'readonly'
    || (name === 'open' && tag === 'details')
    || name === 'title'
    || patchableAriaAttributes.has(name)
    || dataAttributeName.test(name)
    || (isSvgProjectionTag(tag) && (
      dimensionAttributes.has(name)
      || name === 'd'
      || name === 'points'
      || name === 'fill'
      || name === 'stroke'
      || name === 'transform'
      || name === 'stroke-dasharray'
    ))
  if (!allowedName)
    return false
  return value === null || allowProjectionAttribute(tag, name, typeof value === 'number'
    ? String(value)
    : value)
}

const simpleTagToken = /^(?:\*|[a-z][a-z0-9-]{0,31})$/iu
// eslint-disable-next-line regexp/no-unused-capturing-group -- Capturing groups 2-4 extract the attribute value in guestPrelude via GUEST_PROTOCOL_CONFIG.attrSelRe.
const simpleAttrSelector = /^\[([a-z][a-z0-9-]{0,47})(?:=(?:"([\w .:-]{0,64})"|'([\w .:-]{0,64})'|([\w-]{1,64})))?\]$/iu
const SELECTOR_LIMITS = {
  maxLength: 160,
  maxSegments: 4,
  maxCompoundTokens: 5,
} as const

export interface GuestRegexSpec {
  source: string
  flags: string
}

export interface GuestProtocolConfig {
  boolAttrs: readonly string[]
  safeAttrNames: readonly string[]
  controlTags: readonly string[]
  dataAttrRe: GuestRegexSpec
  identRe: GuestRegexSpec
  tagRe: GuestRegexSpec
  attrSelRe: GuestRegexSpec
  maxSelectorLength: number
  maxSelectorSegments: number
  maxCompoundTokens: number
  maxQueryMatches: number
}

function regexSpec(re: RegExp): GuestRegexSpec {
  return { source: re.source, flags: re.flags }
}

/**
 * Runtime protocol configuration injected into the QuickJS guest prelude so
 * selector/attribute allowlists, regexes, and limits stay single-sourced.
 */
export const GUEST_PROTOCOL_CONFIG: GuestProtocolConfig = {
  boolAttrs: [...booleanAttributes],
  safeAttrNames: [...selectorSafeAttributes],
  controlTags: [...controlProjectionTags],
  dataAttrRe: regexSpec(dataAttributeName),
  identRe: regexSpec(identityToken),
  tagRe: regexSpec(simpleTagToken),
  attrSelRe: regexSpec(simpleAttrSelector),
  maxSelectorLength: SELECTOR_LIMITS.maxLength,
  maxSelectorSegments: SELECTOR_LIMITS.maxSegments,
  maxCompoundTokens: SELECTOR_LIMITS.maxCompoundTokens,
  maxQueryMatches: HTML_PREVIEW_LIMITS.maxQueryMatches,
}
const allowedSimplePseudo = new Set([
  ':hover',
  ':focus',
  ':focus-visible',
  ':focus-within',
  ':active',
  ':disabled',
  ':enabled',
  ':checked',
  ':first-child',
  ':last-child',
  ':only-child',
  ':empty',
  ':first-of-type',
  ':last-of-type',
])
const nthChildPseudo = /^:nth-(?:child|of-type)\((?:odd|even|\d{1,3}n(?:[+-]\d{1,3})?|\d{1,3})\)$/iu

function isAllowedAttrSelector(token: string): boolean {
  const match = simpleAttrSelector.exec(token)
  if (!match)
    return false
  const name = match[1]!.toLowerCase()
  return selectorSafeAttributes.has(name) || dataAttributeName.test(name)
}

function tokenizeCompound(segment: string): string[] | undefined {
  const tokens: string[] = []
  let index = 0
  while (index < segment.length) {
    const ch = segment[index]!
    if (ch === '.' || ch === '#') {
      let end = index + 1
      while (end < segment.length && /[\w-]/u.test(segment[end]!))
        end++
      if (end === index + 1)
        return undefined
      tokens.push(segment.slice(index, end))
      index = end
    }
    else if (ch === '[') {
      const close = segment.indexOf(']', index + 1)
      if (close === -1)
        return undefined
      tokens.push(segment.slice(index, close + 1))
      index = close + 1
    }
    else if (ch === ':') {
      let end = index + 1
      while (end < segment.length && /[a-z-]/iu.test(segment[end]!))
        end++
      if (end < segment.length && segment[end] === '(') {
        const close = segment.indexOf(')', end + 1)
        if (close === -1)
          return undefined
        end = close + 1
      }
      if (end === index + 1)
        return undefined
      tokens.push(segment.slice(index, end))
      index = end
    }
    else if (index === 0) {
      let end = index
      while (end < segment.length && (segment[end] === '*' || /[a-z0-9-]/iu.test(segment[end]!)))
        end++
      if (end === index)
        return undefined
      tokens.push(segment.slice(index, end))
      index = end
    }
    else {
      return undefined
    }
  }
  return tokens
}

function allowCompoundSegment(segment: string, allowPseudo: boolean): boolean {
  const tokens = tokenizeCompound(segment)
  if (!tokens || tokens.length === 0 || tokens.length > SELECTOR_LIMITS.maxCompoundTokens)
    return false
  for (let i = 0; i < tokens.length; i++) {
    const token = tokens[i]!
    const ch = token[0]!
    if (ch === '.' || ch === '#') {
      if (!identityToken.test(token.slice(1)))
        return false
    }
    else if (ch === '[') {
      if (!isAllowedAttrSelector(token))
        return false
    }
    else if (ch === ':') {
      if (!allowPseudo)
        return false
      const lower = token.toLowerCase()
      if (allowedSimplePseudo.has(lower) || nthChildPseudo.test(lower))
        continue
      if (lower.startsWith(':not(') && lower.endsWith(')')) {
        const inner = token.slice(5, -1).trim()
        if (!inner || inner.includes(' ') || !allowCompoundSegment(inner, false))
          return false
        continue
      }
      return false
    }
    else if (i === 0) {
      if (!simpleTagToken.test(token))
        return false
    }
    else {
      return false
    }
  }
  return true
}

function splitSelectorParts(value: string): string[] | undefined {
  const parts: string[] = []
  let current = ''
  let bracket = 0
  let paren = 0
  let quote = ''
  for (let i = 0; i < value.length; i++) {
    const ch = value[i]!
    if (quote) {
      current += ch
      if (ch === quote)
        quote = ''
      continue
    }
    if (ch === '"' || ch === '\'') {
      quote = ch
      current += ch
      continue
    }
    if (ch === '[')
      bracket++
    else if (ch === ']')
      bracket--
    else if (ch === '(')
      paren++
    else if (ch === ')')
      paren--
    if (bracket < 0 || paren < 0)
      return undefined
    if (bracket === 0 && paren === 0 && ch === ' ') {
      if (current) {
        parts.push(current)
        current = ''
      }
      continue
    }
    current += ch
  }
  if (quote || bracket !== 0 || paren !== 0)
    return undefined
  if (current)
    parts.push(current)
  return parts
}

const combinators = new Set(['>', '+', '~'])

function validateSelector(value: string, allowPseudo: boolean): boolean {
  if (value.length === 0 || value.length > SELECTOR_LIMITS.maxLength)
    return false
  const parts = splitSelectorParts(value)
  if (!parts || parts.length === 0)
    return false
  let segments = 0
  let expectSegment = true
  for (const part of parts) {
    if (combinators.has(part)) {
      if (expectSegment)
        return false
      expectSegment = true
      continue
    }
    if (part === ':host' && allowPseudo && segments === 0) {
      segments++
      expectSegment = false
      continue
    }
    if (!allowCompoundSegment(part, allowPseudo))
      return false
    segments++
    if (segments > SELECTOR_LIMITS.maxSegments)
      return false
    expectSegment = false
  }
  return !expectSegment && segments > 0
}

export const allowProjectionSelector = (value: string) => validateSelector(value, true)

function splitCssArgs(value: string, delimiter: ',' | ' '): string[] | undefined {
  const parts: string[] = []
  let current = ''
  let depth = 0
  let quote = ''
  for (let i = 0; i < value.length; i++) {
    const ch = value[i]!
    if (quote) {
      current += ch
      if (ch === quote)
        quote = ''
      continue
    }
    if (ch === '"' || ch === '\'') {
      quote = ch
      current += ch
      continue
    }
    if (ch === '(')
      depth++
    else if (ch === ')')
      depth--
    if (depth < 0)
      return undefined
    if (depth === 0 && ch === delimiter) {
      const trimmed = current.trim()
      if (trimmed)
        parts.push(trimmed)
      current = ''
      continue
    }
    current += ch
  }
  if (quote || depth !== 0)
    return undefined
  const trimmed = current.trim()
  if (trimmed)
    parts.push(trimmed)
  return parts
}

function isCssVarRef(value: string, checkFallback: (fallback: string) => boolean): boolean {
  if (!value.startsWith('var(') || !value.endsWith(')'))
    return false
  const inner = value.slice(4, -1).trim()
  if (inner.includes('var(') || inner.includes('url('))
    return false
  const comma = inner.indexOf(',')
  if (comma === -1)
    return customPropertyName.test(inner)
  const name = inner.slice(0, comma).trim()
  const fallback = inner.slice(comma + 1).trim()
  return customPropertyName.test(name) && fallback.length > 0 && checkFallback(fallback)
}

function isLiteralLength(value: string): boolean {
  return lengthValue.test(value) || calcLengthValue.test(value)
}

function isLengthOrVar(value: string): boolean {
  return isLiteralLength(value) || isCssVarRef(value, isLiteralLength)
}

function isBoxValue(value: string): boolean {
  const parts = splitCssArgs(value, ' ')
  return parts !== undefined && parts.length >= 1 && parts.length <= 4
    && parts.every(part => part === 'auto' || part === 'normal' || part === 'fit-content' || part === 'max-content' || part === 'min-content' || isLengthOrVar(part))
}

function isLiteralPaint(value: string): boolean {
  return paint.test(value)
}

function isPaintOrVar(value: string): boolean {
  return isLiteralPaint(value) || isCssVarRef(value, isLiteralPaint)
}

const gradientDirections = new Set([
  'to top',
  'to bottom',
  'to left',
  'to right',
  'to top left',
  'to top right',
  'to bottom left',
  'to bottom right',
  'circle',
  'ellipse',
])
const gradientAngle = /^-?\d{1,3}(?:\.\d{1,2})?(?:deg|turn|rad)$/u

function isGradientValue(value: string, allowVars: boolean): boolean {
  const lower = value.toLowerCase()
  if (lower.includes('url('))
    return false
  let prefixLength = 0
  if (lower.startsWith('linear-gradient('))
    prefixLength = 'linear-gradient('.length
  else if (lower.startsWith('radial-gradient('))
    prefixLength = 'radial-gradient('.length
  else
    return false
  if (!value.endsWith(')'))
    return false
  const stops = splitCssArgs(value.slice(prefixLength, -1), ',')
  if (!stops || stops.length < 2 || stops.length > 10)
    return false
  let startIndex = 0
  const first = stops[0]!.toLowerCase()
  if (gradientAngle.test(first) || gradientDirections.has(first))
    startIndex = 1
  if (stops.length - startIndex < 2)
    return false
  const checkPaint = allowVars
    ? isPaintOrVar
    : isLiteralPaint
  for (let i = startIndex; i < stops.length; i++) {
    const tokens = splitCssArgs(stops[i]!, ' ')
    if (!tokens || tokens.length < 1 || tokens.length > 3)
      return false
    if (!checkPaint(tokens[0]!))
      return false
    for (let j = 1; j < tokens.length; j++) {
      if (!lengthValue.test(tokens[j]!))
        return false
    }
  }
  return true
}

function isBoxShadowValue(value: string, allowVars: boolean): boolean {
  if (value === 'none')
    return true
  if (allowVars && isCssVarRef(value, fallback => isBoxShadowValue(fallback, false)))
    return true
  const shadows = splitCssArgs(value, ',')
  if (!shadows || shadows.length === 0 || shadows.length > 3)
    return false
  const checkPaint = allowVars
    ? isPaintOrVar
    : isLiteralPaint
  return shadows.every((shadow) => {
    const tokens = splitCssArgs(shadow, ' ')
    if (!tokens || tokens.length < 2 || tokens.length > 6)
      return false
    let lengths = 0
    let hasInset = false
    let hasColor = false
    for (const token of tokens) {
      if (token === 'inset' && !hasInset) {
        hasInset = true
      }
      else if (lengthValue.test(token)) {
        lengths++
      }
      else if (!hasColor && checkPaint(token)) {
        hasColor = true
      }
      else {
        return false
      }
    }
    return lengths >= 2 && lengths <= 4
  })
}

const fontFamilyToken = /^(?:"[a-z0-9 -]{1,40}"|'[a-z0-9 -]{1,40}'|[a-z-]{1,32})$/iu

function isFontFamilyValue(value: string, allowVars: boolean): boolean {
  if (allowVars && isCssVarRef(value, fallback => isFontFamilyValue(fallback, false)))
    return true
  const families = splitCssArgs(value, ',')
  return families !== undefined && families.length >= 1 && families.length <= 8
    && families.every(family => fontFamilyToken.test(family))
}

const borderStyles = new Set([
  'solid',
  'dotted',
  'dashed',
  'double',
  'none',
])

function isBorderShorthand(value: string): boolean {
  if (value === 'none' || value === '0')
    return true
  const tokens = splitCssArgs(value, ' ')
  if (!tokens || tokens.length === 0 || tokens.length > 3)
    return false
  let hasWidth = false
  let hasStyle = false
  let hasColor = false
  for (const token of tokens) {
    if (!hasWidth && (isLengthOrVar(token) || token === 'thin' || token === 'medium' || token === 'thick'))
      hasWidth = true
    else if (!hasStyle && borderStyles.has(token))
      hasStyle = true
    else if (!hasColor && isPaintOrVar(token))
      hasColor = true
    else
      return false
  }
  return hasWidth || hasStyle || hasColor
}

function isFlexShorthand(value: string): boolean {
  if (value === 'none' || value === 'auto' || value === 'initial')
    return true
  const tokens = splitCssArgs(value, ' ')
  if (!tokens || tokens.length === 0 || tokens.length > 3)
    return false
  const num = /^\d{1,3}(?:\.\d{1,3})?$/u
  if (tokens.length === 1)
    return num.test(tokens[0]!) || isLengthOrVar(tokens[0]!)
  if (tokens.length === 2)
    return num.test(tokens[0]!) && (num.test(tokens[1]!) || tokens[1] === 'auto' || isLengthOrVar(tokens[1]!))
  return num.test(tokens[0]!) && num.test(tokens[1]!) && (tokens[2] === 'auto' || isLengthOrVar(tokens[2]!))
}

const gridTrack = /^(?:\d{1,3}(?:\.\d{1,2})?(?:fr|px|em|rem|%)|auto|min-content|max-content)$/u
const gridMinmax = /^minmax\((?:\d{1,4}(?:\.\d{1,2})?(?:px|em|rem|%)|auto|min-content|max-content),\s*(?:\d{1,4}(?:\.\d{1,2})?(?:fr|px|em|rem|%)|auto|max-content)\)$/u
const gridRepeat = /^repeat\((?:[1-9]\d?|auto-fit|auto-fill),\s*(?:\d{1,4}(?:\.\d{1,2})?(?:fr|px|em|rem|%)|auto|minmax\([^()]{1,48}\))\)$/u

function isGridTemplateValue(value: string): boolean {
  if (value === 'none')
    return true
  const tokens = splitCssArgs(value, ' ')
  if (!tokens || tokens.length === 0 || tokens.length > 12)
    return false
  return tokens.every(token => gridTrack.test(token) || gridMinmax.test(token) || gridRepeat.test(token))
}

const gridPlacement = /^(?:auto|span [1-9]\d?|-?[1-9]\d?(?: \/ (?:span [1-9]\d?|-?[1-9]\d?))?)$/u
const aspectRatioValue = /^(?:auto|\d{1,4}(?:\.\d{1,3})?(?: \/ \d{1,4}(?:\.\d{1,3})?)?)$/u

const dynamicStyles = new Set([
  'all',
  'color',
  'background-color',
  'background',
  'border-color',
  'border',
  'box-shadow',
  'opacity',
  'stroke',
  'fill',
  'stroke-width',
  'stroke-dashoffset',
  'transform',
  'width',
  'height',
])
const measurementProperties: ReadonlySet<string> = new Set([
  'width',
  'height',
  'min-width',
  'max-width',
  'min-height',
  'max-height',
  'inset',
  'left',
  'right',
  'top',
  'bottom',
  'padding',
  'padding-inline',
  'padding-block',
  'padding-top',
  'padding-right',
  'padding-bottom',
  'padding-left',
  'margin',
  'margin-inline',
  'margin-block',
  'margin-top',
  'margin-right',
  'margin-bottom',
  'margin-left',
  'gap',
  'row-gap',
  'column-gap',
  'border-radius',
  'border-top-left-radius',
  'border-top-right-radius',
  'border-bottom-right-radius',
  'border-bottom-left-radius',
  'border-width',
  'border-top-width',
  'border-right-width',
  'border-bottom-width',
  'border-left-width',
  'border-spacing',
  'outline-offset',
  'font-size',
  'letter-spacing',
  'line-height',
  'flex-basis',
])

const alignmentValues = [
  'start',
  'end',
  'flex-start',
  'flex-end',
  'center',
  'stretch',
  'baseline',
  'space-between',
  'space-around',
  'space-evenly',
  'normal',
] as const

const overflowValues = [
  'visible',
  'hidden',
  'auto',
  'clip',
  'scroll',
] as const

const borderStyleValues = [
  'solid',
  'dotted',
  'dashed',
  'double',
  'none',
] as const
const timingFunctions = [
  'linear',
  'ease',
  'ease-in',
  'ease-out',
  'ease-in-out',
] as const

const enumStyles: Readonly<Record<string, readonly string[]>> = {
  'display': [
    'block',
    'inline',
    'inline-block',
    'none',
    'flex',
    'grid',
    'inline-flex',
    'inline-grid',
    'table',
    'table-row',
    'table-cell',
    'contents',
  ],
  'box-sizing': ['border-box', 'content-box'],
  'position': [
    'relative',
    'absolute',
    'static',
    'sticky',
  ],
  'overflow': overflowValues,
  'overflow-x': overflowValues,
  'overflow-y': overflowValues,
  'visibility': ['visible', 'hidden'],
  'align-items': alignmentValues,
  'align-self': [...alignmentValues, 'auto'],
  'align-content': alignmentValues,
  'justify-content': alignmentValues,
  'justify-items': alignmentValues,
  'justify-self': [...alignmentValues, 'auto'],
  'place-items': alignmentValues,
  'place-content': alignmentValues,
  'flex-direction': [
    'row',
    'column',
    'row-reverse',
    'column-reverse',
  ],
  'flex-wrap': ['wrap', 'nowrap', 'wrap-reverse'],
  'grid-auto-flow': [
    'row',
    'column',
    'dense',
    'row dense',
    'column dense',
  ],
  'white-space': [
    'normal',
    'pre',
    'pre-wrap',
    'nowrap',
    'pre-line',
  ],
  'word-break': [
    'normal',
    'break-all',
    'keep-all',
    'break-word',
  ],
  'overflow-wrap': ['normal', 'break-word', 'anywhere'],
  'text-overflow': ['clip', 'ellipsis'],
  'text-align': [
    'left',
    'right',
    'center',
    'start',
    'end',
    'justify',
  ],
  'text-transform': [
    'none',
    'uppercase',
    'lowercase',
    'capitalize',
  ],
  'text-decoration': [
    'none',
    'underline',
    'line-through',
    'overline',
  ],
  'vertical-align': [
    'baseline',
    'middle',
    'top',
    'bottom',
    'text-top',
    'text-bottom',
  ],
  'font-style': ['normal', 'italic', 'oblique'],
  'font-variant-numeric': [
    'normal',
    'tabular-nums',
    'lining-nums',
    'proportional-nums',
  ],
  'font-weight': [
    'normal',
    'bold',
    'lighter',
    'bolder',
    '100',
    '200',
    '300',
    '400',
    '500',
    '550',
    '600',
    '650',
    '700',
    '800',
    '900',
  ],
  'border-style': borderStyleValues,
  'border-top-style': borderStyleValues,
  'border-right-style': borderStyleValues,
  'border-bottom-style': borderStyleValues,
  'border-left-style': borderStyleValues,
  'border-collapse': ['collapse', 'separate'],
  'list-style': [
    'none',
    'disc',
    'circle',
    'square',
    'decimal',
  ],
  'list-style-type': [
    'none',
    'disc',
    'circle',
    'square',
    'decimal',
  ],
  'cursor': [
    'auto',
    'default',
    'pointer',
    'text',
    'move',
    'grab',
    'grabbing',
    'not-allowed',
    'help',
    'crosshair',
  ],
  'user-select': ['none', 'text', 'auto', 'all'],
  'pointer-events': ['auto', 'none'],
  'object-fit': [
    'contain',
    'cover',
    'fill',
    'none',
    'scale-down',
  ],
  'stroke-linecap': ['butt', 'round', 'square'],
  'stroke-linejoin': ['miter', 'round', 'bevel'],
  'fill-rule': ['nonzero', 'evenodd'],
  'text-anchor': ['start', 'middle', 'end'],
  'dominant-baseline': [
    'auto',
    'middle',
    'central',
    'hanging',
    'text-top',
    'text-bottom',
  ],
  'animation-timing-function': timingFunctions,
  'transition-timing-function': timingFunctions,
  'animation-iteration-count': ['1', '2', '3', '4', '5', 'infinite'],
  'animation-fill-mode': [
    'none',
    'forwards',
    'backwards',
    'both',
  ],
  'animation-direction': [
    'normal',
    'reverse',
    'alternate',
    'alternate-reverse',
  ],
}
const timeValue = /^(?:\d{1,2}(?:\.\d{1,3})?s|\d{1,4}ms)$/u

function isTransitionShorthand(value: string): boolean {
  if (value === 'none')
    return true
  const items = splitCssArgs(value, ',')
  if (!items || items.length === 0 || items.length > 6)
    return false
  return items.every((item) => {
    const tokens = splitCssArgs(item, ' ')
    if (!tokens || tokens.length === 0 || tokens.length > 4)
      return false
    let times = 0
    for (const token of tokens) {
      if (dynamicStyles.has(token) || timingFunctions.includes(token as typeof timingFunctions[number]))
        continue
      if (timeValue.test(token)) {
        times++
        if (times > 2)
          return false
        continue
      }
      return false
    }
    return times >= 1
  })
}

const animationTimingSet: ReadonlySet<string> = new Set(timingFunctions)
const animationCountSet: ReadonlySet<string> = new Set(['1', '2', '3', '4', '5', 'infinite'])
const animationFillSet: ReadonlySet<string> = new Set([
  'none',
  'forwards',
  'backwards',
  'both',
])
const animationDirSet: ReadonlySet<string> = new Set([
  'normal',
  'reverse',
  'alternate',
  'alternate-reverse',
])

function isAnimationShorthand(value: string): boolean {
  if (value === 'none')
    return true
  const tokens = splitCssArgs(value, ' ')
  if (!tokens || tokens.length < 2 || tokens.length > 6)
    return false
  let times = 0
  let names = 0
  for (const token of tokens) {
    if (timeValue.test(token)) {
      times++
      if (times > 2)
        return false
    }
    else if (animationTimingSet.has(token) || animationCountSet.has(token) || animationFillSet.has(token) || animationDirSet.has(token)) {
      continue
    }
    else if (identityToken.test(token)) {
      names++
      if (names > 1)
        return false
    }
    else {
      return false
    }
  }
  return times >= 1 && names === 1
}

export function isAnimationKeyword(token: string): boolean {
  return timeValue.test(token)
    || animationTimingSet.has(token)
    || animationCountSet.has(token)
    || animationFillSet.has(token)
    || animationDirSet.has(token)
}

function allowCustomPropertyValue(value: string): boolean {
  const lower = value.toLowerCase()
  if (lower.includes('var(') || lower.includes('url('))
    return false
  return isLiteralPaint(value)
    || isLiteralLength(value)
    || isBoxShadowValue(value, false)
    || isGradientValue(value, false)
    || isFontFamilyValue(value, false)
}

export function allowProjectionDeclaration(property: string, value: string): boolean {
  if (value === '' || value.length > 240)
    return false
  if (customPropertyName.test(property))
    return allowCustomPropertyValue(value)
  if (measurementProperties.has(property))
    return isBoxValue(value)
  if (Object.hasOwn(enumStyles, property))
    return enumStyles[property]!.includes(value)
  switch (property) {
    case 'color':
    case 'background-color':
    case 'border-color':
    case 'border-top-color':
    case 'border-right-color':
    case 'border-bottom-color':
    case 'border-left-color':
    case 'accent-color':
    case 'fill':
    case 'stroke':
      return isPaintOrVar(value)
    case 'background':
      return value === 'none' || isPaintOrVar(value) || isGradientValue(value, true)
    case 'background-image':
      return value === 'none' || isGradientValue(value, true)
    case 'border':
    case 'border-top':
    case 'border-right':
    case 'border-bottom':
    case 'border-left':
    case 'outline':
      return isBorderShorthand(value)
    case 'box-shadow':
      return isBoxShadowValue(value, true)
    case 'font-family':
      return isFontFamilyValue(value, true)
    case 'flex':
      return isFlexShorthand(value)
    case 'aspect-ratio':
      return aspectRatioValue.test(value)
    case 'z-index': {
      if (value === 'auto')
        return true
      if (!integerRange.test(value))
        return false
      const parsed = Number(value)
      return parsed >= -10 && parsed <= 100
    }
    case 'order': {
      if (!integerRange.test(value))
        return false
      const parsed = Number(value)
      return parsed >= -20 && parsed <= 20
    }
    case 'opacity':
    case 'stroke-width':
    case 'flex-grow':
    case 'flex-shrink':
      return /^\d{1,2}(?:\.\d{1,4})?$/u.test(value)
    case 'stroke-dasharray':
      return value === 'none' || /^[\d.,\s]{1,120}$/u.test(value)
    case 'stroke-dashoffset':
      return lengthValue.test(value)
    case 'transform':
      return transformValue.test(value)
    case 'animation':
      return isAnimationShorthand(value)
    case 'animation-name':
      return identityToken.test(value)
    case 'transition':
      return isTransitionShorthand(value)
    case 'transition-property':
      return value.split(/, */u).every(part => dynamicStyles.has(part))
    case 'animation-duration':
    case 'transition-duration':
    case 'animation-delay':
    case 'transition-delay':
      return timeValue.test(value)
    case 'grid-template-columns':
    case 'grid-template-rows':
      return isGridTemplateValue(value)
    case 'grid-column':
    case 'grid-row':
      return gridPlacement.test(value)
    default:
      return false
  }
}

export function matchesPreviewIdentity(value: unknown, identity: PreviewRequestIdentity): value is Record<string, unknown> & PreviewRequestIdentity {
  return isObject(value) && value.previewId === identity.previewId && value.runGeneration === identity.runGeneration && value.requestId === identity.requestId
}

export function isProjectionNodeID(value: unknown): value is string {
  return typeof value === 'string' && projectionNodeId.test(value)
}
