import { isObject } from '~/lib/jsonPick'
import { isLocalLinkHref } from './localLinks'

export const HTML_PREVIEW_LIMITS = {
  nodes: 2000,
  styleRules: 500,
  declarations: 32,
  maxDiagnostics: 50,
  maxDiagnosticLength: 240,
  maxStyleValueLength: 240,
  timers: 32,
  pendingJobs: 32,
  rate: 30,
  requestTimeoutMs: 250,
  startupTimeoutMs: 5000,
  sliceMs: 50,
  heapBytes: 16 * 1024 * 1024,
  stackBytes: 256 * 1024,
  stringLength: 4096,
  svgGeometryLength: 64 * 1024,
  totalSvgGeometryLength: 512 * 1024,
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
const mathLengthAtom = /^-?(?:\d{1,5}(?:\.\d{1,5})?|\.\d{1,5})(?:px|rem|em|%|vh|vw|ch)?$/u
const dimensionList = /^[-\d.,\s]{1,1600}$/u
const paint = /^(?:#[a-f\d]{3,8}|[a-z]{1,24}|rgba?\([\d.,% /]{1,64}\)|hsla?\([\d.,% /a-z]{1,64}\)|oklch\([-\d.,+% /a-z]{1,64}\)|oklab\([-\d.,+% /]{1,64}\))$/iu
const pathData = /^[mlhvcsqtaz0-9e+.,\s-]+$/iu
const pointData = /^[-\d.,\s]+$/u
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
const svgStyleAttributes = new Set([
  'shape-rendering',
  'vector-effect',
  'fill-opacity',
  'stroke-opacity',
  'font-family',
  'font-style',
  'text-rendering',
  'clip-rule',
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
export interface AllowedDeclaration { property: string, value: string, important?: boolean }
export interface ProjectionStyle { selector: string, declarations: AllowedDeclaration[], media?: string }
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

/** Count both live geometry and all writes in one operation, including repeated replacements. */
export class SvgGeometryBudget {
  private readonly lengths = new Map<string, number>()
  private total = 0
  private written = 0

  beginBatch() {
    this.written = 0
  }

  tryApply(nodeId: string, name: string, value: AttributeValue['value'] | number | null): boolean {
    if (!isGeometryAttribute(name))
      return true
    // A path has only d. A polygon or polyline has only points.
    const length = value === null
      ? 0
      : String(value).length
    const next = this.total - (this.lengths.get(nodeId) ?? 0) + length
    if (next > HTML_PREVIEW_LIMITS.totalSvgGeometryLength || this.written + length > HTML_PREVIEW_LIMITS.totalSvgGeometryLength)
      return false
    this.written += length
    this.total = next
    this.lengths.set(nodeId, length)
    return true
  }
}

export function isGeometryAttribute(name: string | undefined): boolean {
  return name === 'd' || name === 'points'
}

interface ProjectionUpdateTarget {
  tag: Exclude<AllowedTag, '#text'>
  acceptsText: boolean
}

/** Text updates may change text inside an element but must preserve its element descendants. */
export function projectionUpdateTargets(nodes: readonly ProjectionNode[]) {
  const geometry = new SvgGeometryBudget()
  const containers = new Set(nodes.flatMap(node => node.tag === '#text' || node.parentId === null
    ? []
    : [node.parentId]))
  const elements = new Map<string, ProjectionUpdateTarget>()
  for (const { id, tag, attributes } of nodes) {
    for (const { name, value } of attributes)
      geometry.tryApply(id, name, value)
    if (tag !== '#text') {
      elements.set(id, {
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
  return { elements, geometry }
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
  | { type: 'tree', nodes: ProjectionNode[], style: ProjectionStyle[], keyframes: ProjectionKeyframes[], scripts: boolean, diagnostics?: PreviewDiagnosticsSummary | undefined }
  | { type: 'patch', ops: ProjectionPatch[] }
  | { type: 'timerScheduled', timerId: string, delayMs: number, frame: boolean }
  | { type: 'timerCancelled', timerId: string }
  | { type: 'log', text: string }
  | { type: 'done' }
  | ({ type: 'failure' } & PreviewDiagnostic)
)

export interface ProjectionKeyframes { name: string, steps: { percent: number, declarations: AllowedDeclaration[] }[] }
export interface PreviewDiagnostic { line?: number | undefined, reason: string, warning?: true }
export interface PreviewDiagnosticsSummary { items: PreviewDiagnostic[], omitted: number }
export type PreviewTreePayload = Pick<Extract<PreviewResponse, { type: 'tree' }>, 'nodes' | 'style' | 'keyframes' | 'scripts' | 'diagnostics'>

export function hasBlockingDiagnostic(items: readonly PreviewDiagnostic[]): boolean {
  return items.some(item => item.warning !== true)
}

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
  if (name === 'd')
    return tag === 'path' && value.length <= HTML_PREVIEW_LIMITS.svgGeometryLength && pathData.test(value)
  if (name === 'points')
    return (tag === 'polyline' || tag === 'polygon') && value.length <= HTML_PREVIEW_LIMITS.svgGeometryLength && pointData.test(value)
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
  if (name === 'fill' || name === 'stroke')
    return isSvgProjectionTag(tag) && paint.test(value)
  if (svgStyleAttributes.has(name))
    return isSvgProjectionTag(tag) && allowProjectionDeclaration(name, value)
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
      || (name === 'd' && tag === 'path')
      || (name === 'points' && (tag === 'polyline' || tag === 'polygon'))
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
  maxLength: 240,
  maxSegments: 8,
  maxCompoundTokens: 6,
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
  ':indeterminate',
  ':placeholder-shown',
  ':read-only',
  ':read-write',
  ':valid',
  ':invalid',
  ':required',
  ':optional',
  ':default',
  ':first-child',
  ':last-child',
  ':only-child',
  ':empty',
  ':first-of-type',
  ':last-of-type',
])
const nthChildPseudo = /^:nth-(?:last-)?(?:child|of-type)\((?:odd|even|[+-]?\d{0,3}n(?:\s*[+-]\s*\d{1,3})?|[+-]?\d{1,3})\)$/iu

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
        let paren = 1
        end++
        while (end < segment.length && paren > 0) {
          if (segment[end] === '(')
            paren++
          else if (segment[end] === ')')
            paren--
          end++
        }
        if (paren !== 0)
          return undefined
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

function allowCompoundSegment(segment: string, allowFunctionalPseudo: boolean): boolean {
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
      const lower = token.toLowerCase()
      if (allowedSimplePseudo.has(lower) || nthChildPseudo.test(lower))
        continue
      if (!allowFunctionalPseudo)
        return false
      let prefixLen = 0
      if (lower.startsWith(':not('))
        prefixLen = 5
      else if (lower.startsWith(':is('))
        prefixLen = 4
      else if (lower.startsWith(':where('))
        prefixLen = 7
      if (prefixLen > 0 && lower.endsWith(')')) {
        const inner = token.slice(prefixLen, -1).trim()
        const items = splitCssArgs(inner, ',')
        if (!items || items.length === 0 || items.length > 6)
          return false
        if (items.every(item => allowCompoundSegment(item, false)))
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

const hostChildPrefix = ':host > div > '

export function allowProjectionSelector(value: string): boolean {
  const hasHostWrapper = value.startsWith(hostChildPrefix)
  const maxLength = SELECTOR_LIMITS.maxLength + (hasHostWrapper
    ? hostChildPrefix.length
    : 0)
  const maxSegments = SELECTOR_LIMITS.maxSegments + (hasHostWrapper
    ? 1
    : 0)
  if (value.length === 0 || value.length > maxLength)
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
    if (part === ':host' && segments === 0) {
      segments++
      expectSegment = false
      continue
    }
    if (!allowCompoundSegment(part, true))
      return false
    segments++
    if (segments > maxSegments)
      return false
    expectSegment = false
  }
  return !expectSegment && segments > 0
}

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
      else if (delimiter === ',')
        return undefined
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
  else if (delimiter === ',' && parts.length > 0)
    return undefined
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

function isMathOperand(token: string, allowVars: boolean): boolean {
  return mathLengthAtom.test(token)
    || (allowVars && isCssVarRef(token, fallback => mathLengthAtom.test(fallback)))
}

function tokenizeCalcExpression(expr: string): string[] | undefined {
  const lower = expr.toLowerCase()
  if (lower.includes('calc(') || lower.includes('min(') || lower.includes('max(') || lower.includes('clamp(') || lower.includes('url('))
    return undefined
  const tokens: string[] = []
  let current = ''
  let paren = 0
  for (let i = 0; i < expr.length; i++) {
    const ch = expr[i]!
    if (ch === '(') {
      paren++
      if (paren > 1)
        return undefined
      current += ch
      continue
    }
    if (ch === ')') {
      paren--
      if (paren < 0)
        return undefined
      current += ch
      continue
    }
    if (paren === 0) {
      if (ch === ' ') {
        if (current) {
          tokens.push(current)
          current = ''
        }
        continue
      }
      if (ch === '*' || ch === '/') {
        if (current) {
          tokens.push(current)
          current = ''
        }
        tokens.push(ch)
        continue
      }
      if ((ch === '+' || ch === '-') && current === '' && expr[i - 1] === ' ' && expr[i + 1] === ' ') {
        tokens.push(ch)
        continue
      }
    }
    current += ch
  }
  if (paren !== 0)
    return undefined
  if (current)
    tokens.push(current)
  return tokens
}

function isZeroMathAtom(atom: string): boolean {
  return mathLengthAtom.test(atom) && Number.parseFloat(atom) === 0
}

function isZeroMathOperand(token: string): boolean {
  return isZeroMathAtom(token) || isCssVarRef(token, isZeroMathAtom)
}

function isCalcExpression(expr: string, allowVars: boolean): boolean {
  const tokens = tokenizeCalcExpression(expr.trim())
  if (!tokens || tokens.length === 0 || tokens.length > 7 || tokens.length % 2 === 0)
    return false
  for (let i = 0; i < tokens.length; i++) {
    const token = tokens[i]!
    if (i % 2 === 1) {
      if (token !== '+' && token !== '-' && token !== '*' && token !== '/')
        return false
      if (token === '/' && isZeroMathOperand(tokens[i + 1] ?? ''))
        return false
    }
    else if (!isMathOperand(token, allowVars)) {
      return false
    }
  }
  return true
}

function isMathLengthValue(value: string, allowVars: boolean): boolean {
  if (!value.endsWith(')'))
    return false
  const lower = value.toLowerCase()
  if (lower.startsWith('calc('))
    return isCalcExpression(value.slice(5, -1), allowVars)
  if (lower.startsWith('min(') || lower.startsWith('max(')) {
    const args = splitCssArgs(value.slice(4, -1), ',')
    return args !== undefined && args.length >= 2 && args.length <= 4
      && args.every(arg => isCalcExpression(arg, allowVars))
  }
  if (lower.startsWith('clamp(')) {
    const args = splitCssArgs(value.slice(6, -1), ',')
    return args !== undefined && args.length === 3
      && args.every(arg => isCalcExpression(arg, allowVars))
  }
  return false
}

function isLiteralLength(value: string): boolean {
  return lengthValue.test(value) || isMathLengthValue(value, false)
}

function isLengthOrVar(value: string): boolean {
  return lengthValue.test(value)
    || isMathLengthValue(value, true)
    || isCssVarRef(value, isLiteralLength)
}

function isBoxValue(value: string): boolean {
  const parts = splitCssArgs(value, ' ')
  return parts !== undefined && parts.length >= 1 && parts.length <= 4
    && parts.every(part => part === 'auto' || part === 'normal' || part === 'fit-content' || part === 'max-content' || part === 'min-content' || isLengthOrVar(part))
}

function isLiteralPaint(value: string): boolean {
  return paint.test(value)
}

const colorMixSpace = /^in (?:srgb|srgb-linear|lab|oklab|lch|oklch|hsl|hwb|xyz)(?: (?:shorter|longer|increasing|decreasing) hue)?$/iu
const colorMixPercent = /^(?:\d{1,3}(?:\.\d{1,2})?|\.\d{1,2})%$/u

function isColorMixValue(value: string, allowVars: boolean): boolean {
  const lower = value.toLowerCase()
  if (!lower.startsWith('color-mix(') || !value.endsWith(')') || lower.includes('url('))
    return false
  const inner = value.slice('color-mix('.length, -1)
  if (inner.toLowerCase().includes('color-mix('))
    return false
  const args = splitCssArgs(inner, ',')
  if (!args || args.length !== 3 || !colorMixSpace.test(args[0]!))
    return false
  const checkBasePaint = (token: string) => isLiteralPaint(token)
    || (allowVars && isCssVarRef(token, isLiteralPaint))
  for (let i = 1; i <= 2; i++) {
    const tokens = splitCssArgs(args[i]!, ' ')
    if (!tokens || tokens.length < 1 || tokens.length > 2)
      return false
    if (tokens.length === 1) {
      if (!checkBasePaint(tokens[0]!))
        return false
    }
    else {
      const firstIsPct = colorMixPercent.test(tokens[0]!) && checkBasePaint(tokens[1]!)
      const secondIsPct = checkBasePaint(tokens[0]!) && colorMixPercent.test(tokens[1]!)
      if (!firstIsPct && !secondIsPct)
        return false
    }
  }
  return true
}

function isPaintValue(value: string, allowVars: boolean): boolean {
  if (isLiteralPaint(value) || isColorMixValue(value, allowVars))
    return true
  return allowVars && isCssVarRef(value, fallback => isLiteralPaint(fallback) || isColorMixValue(fallback, false))
}

function isPaintOrVar(value: string): boolean {
  return isPaintValue(value, true)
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
  for (let i = startIndex; i < stops.length; i++) {
    const tokens = splitCssArgs(stops[i]!, ' ')
    if (!tokens || tokens.length < 1 || tokens.length > 3)
      return false
    if (!isPaintValue(tokens[0]!, allowVars))
      return false
    for (let j = 1; j < tokens.length; j++) {
      if (!lengthValue.test(tokens[j]!))
        return false
    }
  }
  return true
}

function isShadowValue(value: string, allowVars: boolean, allowInset: boolean): boolean {
  if (value === 'none')
    return true
  if (allowVars && isCssVarRef(value, fallback => isShadowValue(fallback, false, allowInset)))
    return true
  const shadows = splitCssArgs(value, ',')
  if (!shadows || shadows.length === 0 || shadows.length > 3)
    return false
  const maxTokens = allowInset
    ? 6
    : 4
  const maxLengths = allowInset
    ? 4
    : 3
  return shadows.every((shadow) => {
    const tokens = splitCssArgs(shadow, ' ')
    if (!tokens || tokens.length < 2 || tokens.length > maxTokens)
      return false
    let lengths = 0
    let hasInset = false
    let hasColor = false
    for (const token of tokens) {
      if (allowInset && token === 'inset' && !hasInset) {
        hasInset = true
      }
      else if (lengthValue.test(token)) {
        lengths++
      }
      else if (!hasColor && isPaintValue(token, allowVars)) {
        hasColor = true
      }
      else {
        return false
      }
    }
    return lengths >= 2 && lengths <= maxLengths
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

const borderStyleValues = [
  'solid',
  'dotted',
  'dashed',
  'double',
  'none',
] as const
const borderStyles: ReadonlySet<string> = new Set(borderStyleValues)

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
  'inset-inline',
  'inset-block',
  'inset-inline-start',
  'inset-inline-end',
  'inset-block-start',
  'inset-block-end',
  'left',
  'right',
  'top',
  'bottom',
  'padding',
  'padding-inline',
  'padding-inline-start',
  'padding-inline-end',
  'padding-block',
  'padding-block-start',
  'padding-block-end',
  'padding-top',
  'padding-right',
  'padding-bottom',
  'padding-left',
  'margin',
  'margin-inline',
  'margin-inline-start',
  'margin-inline-end',
  'margin-block',
  'margin-block-start',
  'margin-block-end',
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
  'border-block-width',
  'border-inline-width',
  'border-spacing',
  'outline-width',
  'outline-offset',
  'font-size',
  'letter-spacing',
  'word-spacing',
  'line-height',
  'text-indent',
  'text-underline-offset',
  'text-decoration-thickness',
  'tab-size',
  'scroll-margin',
  'scroll-margin-top',
  'scroll-padding',
  'scroll-padding-top',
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

const timingFunctions = [
  'linear',
  'ease',
  'ease-in',
  'ease-out',
  'ease-in-out',
] as const

const overscrollValues = ['auto', 'contain', 'none'] as const
const flexDirectionValues = [
  'row',
  'column',
  'row-reverse',
  'column-reverse',
] as const
const flexWrapValues = ['wrap', 'nowrap', 'wrap-reverse'] as const
const alignmentWithAutoValues = [...alignmentValues, 'auto'] as const
const textDecorationLineValues = [
  'none',
  'underline',
  'line-through',
  'overline',
] as const
const alignmentSet: ReadonlySet<string> = new Set(alignmentValues)
const alignmentWithAutoSet: ReadonlySet<string> = new Set(alignmentWithAutoValues)
const flexDirectionSet: ReadonlySet<string> = new Set(flexDirectionValues)
const flexWrapSet: ReadonlySet<string> = new Set(flexWrapValues)

function isAlignmentPair(value: string, allowAuto: boolean): boolean {
  const tokens = splitCssArgs(value, ' ')
  if (!tokens || tokens.length < 1 || tokens.length > 2)
    return false
  const allowed = allowAuto
    ? alignmentWithAutoSet
    : alignmentSet
  return tokens.every(token => allowed.has(token))
}

function isFlexFlowShorthand(value: string): boolean {
  const tokens = splitCssArgs(value, ' ')
  if (!tokens || tokens.length < 1 || tokens.length > 2)
    return false
  let hasDir = false
  let hasWrap = false
  for (const token of tokens) {
    if (!hasDir && flexDirectionSet.has(token))
      hasDir = true
    else if (!hasWrap && flexWrapSet.has(token))
      hasWrap = true
    else
      return false
  }
  return hasDir || hasWrap
}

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
    'flow-root',
    'list-item',
    'table',
    'table-row',
    'table-cell',
    'table-header-group',
    'table-row-group',
    'table-footer-group',
    'contents',
  ],
  'box-sizing': ['border-box', 'content-box'],
  'appearance': ['none', 'auto'],
  'resize': [
    'none',
    'both',
    'horizontal',
    'vertical',
    'inline',
    'block',
  ],
  'position': [
    'relative',
    'absolute',
    'static',
    'sticky',
  ],
  'overflow': overflowValues,
  'overflow-x': overflowValues,
  'overflow-y': overflowValues,
  'overscroll-behavior': overscrollValues,
  'overscroll-behavior-x': overscrollValues,
  'overscroll-behavior-y': overscrollValues,
  'scroll-behavior': ['auto', 'smooth'],
  'scrollbar-width': ['auto', 'thin', 'none'],
  'scrollbar-gutter': ['auto', 'stable', 'stable both-edges'],
  '-webkit-font-smoothing': [
    'auto',
    'none',
    'antialiased',
    'subpixel-antialiased',
  ],
  '-moz-osx-font-smoothing': ['auto', 'grayscale'],
  'font-optical-sizing': ['auto', 'none'],
  'shape-rendering': [
    'auto',
    'optimizespeed',
    'crispedges',
    'geometricprecision',
  ],
  'clip-rule': ['nonzero', 'evenodd'],
  'isolation': ['auto', 'isolate'],
  'contain': [
    'none',
    'layout',
    'style',
    'paint',
    'size',
    'inline-size',
    'content',
    'strict',
  ],
  'visibility': ['visible', 'hidden', 'collapse'],
  'align-items': alignmentValues,
  'align-self': alignmentWithAutoValues,
  'align-content': alignmentValues,
  'justify-content': alignmentValues,
  'justify-items': alignmentValues,
  'justify-self': alignmentWithAutoValues,
  'flex-direction': flexDirectionValues,
  'flex-wrap': flexWrapValues,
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
    'break-spaces',
  ],
  'word-break': [
    'normal',
    'break-all',
    'keep-all',
    'break-word',
  ],
  'overflow-wrap': ['normal', 'break-word', 'anywhere'],
  'hyphens': ['none', 'manual', 'auto'],
  'text-wrap': [
    'wrap',
    'nowrap',
    'balance',
    'pretty',
    'stable',
  ],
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
  'text-decoration': textDecorationLineValues,
  'text-decoration-line': textDecorationLineValues,
  'text-decoration-style': [
    'solid',
    'double',
    'dotted',
    'dashed',
    'wavy',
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
  'font-kerning': ['auto', 'normal', 'none'],
  'text-rendering': [
    'auto',
    'optimizespeed',
    'optimizelegibility',
    'geometricprecision',
  ],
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
  'border-block-style': borderStyleValues,
  'border-inline-style': borderStyleValues,
  'outline-style': borderStyleValues,
  'border-collapse': ['collapse', 'separate'],
  'table-layout': ['auto', 'fixed'],
  'caption-side': ['top', 'bottom'],
  'empty-cells': ['show', 'hide'],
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
    'ew-resize',
    'ns-resize',
    'col-resize',
    'row-resize',
    'zoom-in',
    'zoom-out',
    'wait',
    'progress',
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
  'vector-effect': ['none', 'non-scaling-stroke'],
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

export function isMotionProperty(property: string): boolean {
  return property === 'transition'
    || property.startsWith('transition-')
    || property === 'animation'
    || property.startsWith('animation-')
}

export function allowProjectionImportant(property: string): boolean {
  return !isMotionProperty(property)
}

const mediaLength = /^(?:0|(?:\d{1,5}(?:\.\d{1,4})?|\.\d{1,4})(?:px|rem|em))$/iu
const mediaTypeToken = /^(?:not )?(?:all|screen|print)$/iu
const mediaHoverValues = ['none', 'hover'] as const
const mediaPointerValues = ['none', 'coarse', 'fine'] as const
const mediaEnumFeatures: Readonly<Record<string, readonly string[]>> = {
  'orientation': ['portrait', 'landscape'],
  'prefers-color-scheme': ['light', 'dark'],
  'prefers-reduced-motion': ['reduce', 'no-preference'],
  'prefers-contrast': [
    'no-preference',
    'more',
    'less',
    'custom',
  ],
  'hover': mediaHoverValues,
  'any-hover': mediaHoverValues,
  'pointer': mediaPointerValues,
  'any-pointer': mediaPointerValues,
}
const mediaDimensionFeatures = new Set([
  'width',
  'min-width',
  'max-width',
  'height',
  'min-height',
  'max-height',
])
const mediaRangeSingleDim = /^(?:width|height)\s*(?:<=|>=|[<>=])\s*([^\s()<>=]+)$/iu
const mediaRangeSingleVal = /^([^\s()<>=]+)\s*(?:<=|>=|[<>=])\s*(?:width|height)$/iu
const mediaRangeBetween = /^([^\s()<>=]+)\s*(<=|<|>=|>)\s*(?:width|height)\s*(<=|<|>=|>)\s*([^\s()<>=]+)$/iu

function isAllowedMediaFeature(raw: string): boolean {
  if (!raw.startsWith('(') || !raw.endsWith(')'))
    return false
  const inner = raw.slice(1, -1).trim()
  if (inner.length === 0 || inner.includes('(') || inner.includes(')'))
    return false
  const colon = inner.indexOf(':')
  if (colon !== -1) {
    const name = inner.slice(0, colon).trim().toLowerCase()
    const val = inner.slice(colon + 1).trim().toLowerCase()
    if (mediaDimensionFeatures.has(name))
      return mediaLength.test(val)
    return Object.hasOwn(mediaEnumFeatures, name) && mediaEnumFeatures[name]!.includes(val)
  }
  const between = mediaRangeBetween.exec(inner)
  if (between) {
    const leftOp = between[2]!
    const rightOp = between[3]!
    const sameDirection = (leftOp.startsWith('<') && rightOp.startsWith('<'))
      || (leftOp.startsWith('>') && rightOp.startsWith('>'))
    return sameDirection && mediaLength.test(between[1]!) && mediaLength.test(between[4]!)
  }
  const dimFirst = mediaRangeSingleDim.exec(inner)
  if (dimFirst)
    return mediaLength.test(dimFirst[1]!)
  const valFirst = mediaRangeSingleVal.exec(inner)
  if (valFirst)
    return mediaLength.test(valFirst[1]!)
  return false
}

export function allowProjectionMediaQuery(value: string): boolean {
  const trimmed = value.trim()
  if (trimmed.length === 0 || trimmed.length > 160 || trimmed.toLowerCase().includes('url('))
    return false
  const queries = splitCssArgs(trimmed, ',')
  if (!queries || queries.length === 0 || queries.length > 4)
    return false
  return queries.every((query) => {
    const parts = query.split(/\s+and\s+/iu).map(part => part.trim()).filter(Boolean)
    if (parts.length === 0 || parts.length > 5)
      return false
    let start = 0
    if (mediaTypeToken.test(parts[0]!)) {
      if (parts.length === 1)
        return true
      start = 1
    }
    if (parts.length - start > 4)
      return false
    for (let i = start; i < parts.length; i++) {
      if (!isAllowedMediaFeature(parts[i]!))
        return false
    }
    return true
  })
}

function allowCustomPropertyValue(value: string): boolean {
  const lower = value.toLowerCase()
  if (lower.includes('var(') || lower.includes('url('))
    return false
  return isPaintValue(value, false)
    || isLiteralLength(value)
    || isShadowValue(value, false, true)
    || isGradientValue(value, false)
    || isFontFamilyValue(value, false)
}

const smallNumberValue = /^(?:\d{1,2}(?:\.\d{1,4})?|\.\d{1,4})$/u
const isSmallNumber = (value: string) => smallNumberValue.test(value)
const isTimeValue = (value: string) => timeValue.test(value)
const isGridPlacement = (value: string) => gridPlacement.test(value)
function isZIndexValue(value: string) {
  if (value === 'auto')
    return true
  if (!integerRange.test(value))
    return false
  const parsed = Number(value)
  return parsed >= -10 && parsed <= 100
}
function isOrderValue(value: string) {
  if (!integerRange.test(value))
    return false
  const parsed = Number(value)
  return parsed >= -20 && parsed <= 20
}
const isBackgroundValue = (value: string) => value === 'none' || isPaintOrVar(value) || isGradientValue(value, true)
const isBackgroundImageValue = (value: string) => value === 'none' || isGradientValue(value, true)
const isBoxShadowDecl = (value: string) => isShadowValue(value, true, true)
const isTextShadowDecl = (value: string) => isShadowValue(value, true, false)
const isFontFamilyDecl = (value: string) => isFontFamilyValue(value, true)
const isPlacePair = (value: string) => isAlignmentPair(value, false)
const isPlaceSelfPair = (value: string) => isAlignmentPair(value, true)
const isAspectRatioDecl = (value: string) => aspectRatioValue.test(value)
const isStrokeDasharrayDecl = (value: string) => value === 'none' || /^[\d.,\s]{1,120}$/u.test(value)
const isStrokeDashoffsetDecl = (value: string) => lengthValue.test(value)
const isTransformDecl = (value: string) => transformValue.test(value)
const isAnimationNameDecl = (value: string) => identityToken.test(value)
const isTransitionPropertyDecl = (value: string) => value.split(/, */u).every(part => dynamicStyles.has(part))

function isFontLength(value: string): boolean {
  return !value.startsWith('-') && !/(?:fr|deg)$/u.test(value) && isLengthOrVar(value)
}

function isFontShorthand(value: string): boolean {
  if (/^(?:inherit|initial|unset|revert|revert-layer)$/iu.test(value))
    return true
  // The parser spaces the slash between font-size and line-height.
  const tokens = splitCssArgs(value, ' ')
  if (!tokens)
    return false
  // A leading "normal" can specify either weight or style.
  const styles = enumStyles['font-style']!
  const weights = enumStyles['font-weight']!
  const first = tokens[0]?.toLowerCase() ?? ''
  const second = tokens[1]?.toLowerCase() ?? ''
  let i = 0
  if ((styles.includes(first) && weights.includes(second)) || (weights.includes(first) && styles.includes(second)))
    i = 2
  else if (styles.includes(first) || weights.includes(first))
    i = 1
  const size = tokens[i++]
  if (!size || !isFontLength(size) || (size !== '0' && /^[\d.]+$/u.test(size)))
    return false
  if (tokens[i] === '/') {
    i++
    const height = tokens[i++]
    if (!height || (height !== 'normal' && !isFontLength(height)))
      return false
  }
  return isFontFamilyDecl(tokens.slice(i).join(' '))
}

const customPropertyValidators: Readonly<Record<string, (value: string) => boolean>> = {
  'color': isPaintOrVar,
  'background-color': isPaintOrVar,
  'border-color': isPaintOrVar,
  'border-top-color': isPaintOrVar,
  'border-right-color': isPaintOrVar,
  'border-bottom-color': isPaintOrVar,
  'border-left-color': isPaintOrVar,
  'border-block-color': isPaintOrVar,
  'border-inline-color': isPaintOrVar,
  'outline-color': isPaintOrVar,
  'text-decoration-color': isPaintOrVar,
  'caret-color': isPaintOrVar,
  'column-rule-color': isPaintOrVar,
  'accent-color': isPaintOrVar,
  'fill': isPaintOrVar,
  'stroke': isPaintOrVar,
  'background': isBackgroundValue,
  'background-image': isBackgroundImageValue,
  'border': isBorderShorthand,
  'border-top': isBorderShorthand,
  'border-right': isBorderShorthand,
  'border-bottom': isBorderShorthand,
  'border-left': isBorderShorthand,
  'border-block': isBorderShorthand,
  'border-inline': isBorderShorthand,
  'border-block-start': isBorderShorthand,
  'border-block-end': isBorderShorthand,
  'border-inline-start': isBorderShorthand,
  'border-inline-end': isBorderShorthand,
  'outline': isBorderShorthand,
  'box-shadow': isBoxShadowDecl,
  'text-shadow': isTextShadowDecl,
  'font-family': isFontFamilyDecl,
  'font': isFontShorthand,
  'flex': isFlexShorthand,
  'flex-flow': isFlexFlowShorthand,
  'place-items': isPlacePair,
  'place-content': isPlacePair,
  'place-self': isPlaceSelfPair,
  'aspect-ratio': isAspectRatioDecl,
  'z-index': isZIndexValue,
  'order': isOrderValue,
  'opacity': isSmallNumber,
  'fill-opacity': isSmallNumber,
  'stroke-opacity': isSmallNumber,
  'stroke-width': isSmallNumber,
  'flex-grow': isSmallNumber,
  'flex-shrink': isSmallNumber,
  'stroke-dasharray': isStrokeDasharrayDecl,
  'stroke-dashoffset': isStrokeDashoffsetDecl,
  'transform': isTransformDecl,
  'animation': isAnimationShorthand,
  'animation-name': isAnimationNameDecl,
  'transition': isTransitionShorthand,
  'transition-property': isTransitionPropertyDecl,
  'animation-duration': isTimeValue,
  'transition-duration': isTimeValue,
  'animation-delay': isTimeValue,
  'transition-delay': isTimeValue,
  'grid-template-columns': isGridTemplateValue,
  'grid-template-rows': isGridTemplateValue,
  'grid-auto-columns': isGridTemplateValue,
  'grid-auto-rows': isGridTemplateValue,
  'grid-column': isGridPlacement,
  'grid-row': isGridPlacement,
}

export function isKnownProjectionProperty(property: string): boolean {
  return customPropertyName.test(property)
    || measurementProperties.has(property)
    || Object.hasOwn(enumStyles, property)
    || Object.hasOwn(customPropertyValidators, property)
}

export function allowProjectionDeclaration(property: string, value: string): boolean {
  if (value === '' || value.length > HTML_PREVIEW_LIMITS.maxStyleValueLength)
    return false
  if (customPropertyName.test(property))
    return allowCustomPropertyValue(value)
  if (measurementProperties.has(property))
    return isBoxValue(value)
  if (Object.hasOwn(enumStyles, property))
    return enumStyles[property]!.includes(value.toLowerCase())
  return Object.hasOwn(customPropertyValidators, property) && customPropertyValidators[property]!(value)
}

export function matchesPreviewIdentity(value: unknown, identity: PreviewRequestIdentity): value is Record<string, unknown> & PreviewRequestIdentity {
  return isObject(value) && value.previewId === identity.previewId && value.runGeneration === identity.runGeneration && value.requestId === identity.requestId
}

export function isProjectionNodeID(value: unknown): value is string {
  return typeof value === 'string' && projectionNodeId.test(value)
}
