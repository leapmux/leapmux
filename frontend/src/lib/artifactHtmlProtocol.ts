import type { StyleTarget } from './artifactHtmlSelectors'
import { isObject } from '~/lib/jsonPick'
import { allowProjectionDeclaration } from './artifactHtmlCss'
import { allowGradientAttribute, gradientPaintId, isGradientDefinition } from './artifactHtmlGradients'
import { SELECTOR_LIMITS, selectorSafeAttributes, simpleAttrSelector, simpleTagToken } from './artifactHtmlSelectors'
import { dataAttributeName, identityToken, lengthValue, transformValue } from './artifactHtmlSyntax'
import { isLocalLinkHref } from './localLinks'

export const HTML_PREVIEW_LIMITS = {
  nodes: 2000,
  staticNodes: 4000,
  styleRules: 500,
  declarations: 32,
  rootDeclarations: 128,
  maxDiagnostics: 50,
  maxDiagnosticLength: 240,
  timers: 32,
  pendingJobs: 32,
  rate: 30,
  requestTimeoutMs: 250,
  startupTimeoutMs: 5000,
  sliceMs: 1000,
  heapBytes: 16 * 1024 * 1024,
  stackBytes: 256 * 1024,
  stringLength: 4096,
  svgGeometryLength: 64 * 1024,
  totalSvgGeometryLength: 512 * 1024,
  nodeDepth: 48,
  maxPatches: 256,
  maxQueryMatches: 256,
  maxImageCharacters: 2 * 1024 * 1024,
} as const

// A comma-separated rule spends the budget once per projected selector.
export const maxStyleDeclarations = HTML_PREVIEW_LIMITS.styleRules * HTML_PREVIEW_LIMITS.declarations

export function projectionNodeLimit(scripts: boolean): number {
  return scripts ? HTML_PREVIEW_LIMITS.nodes : HTML_PREVIEW_LIMITS.staticNodes
}

export function styleDeclarationLimit(target: StyleTarget): number {
  return target === 'root' ? HTML_PREVIEW_LIMITS.rootDeclarations : HTML_PREVIEW_LIMITS.declarations
}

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
  'defs',
  'linearGradient',
  'radialGradient',
  'stop',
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

const tokenList = /^[a-z_][\w-]{0,63}(?: [a-z_][\w-]{0,63}){0,24}$/iu

const dimensionList = /^[-\d.,\s]{1,1600}$/u

const pathData = /^[mlhvcsqtaz0-9e+.,\s-]+$/iu
const pointData = /^[-\d.,\s]+$/u

export const rasterSource = /^data:image\/(?:png|jpeg|gif|webp);base64,[a-z\d+/]+={0,2}$/iu
export const BODY_PROJECTION_NODE_ID = 'body'
const projectionNodeId = /^n\d{1,4}$/u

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
  'fill',
  'stroke',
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
    'menuitemradio',
    'menuitemcheckbox',
    'button',
    'tooltip',
    'alert',
    'progressbar',
    'toolbar',
    'radiogroup',
    'radio',
  ],
  'aria-disabled': ['true', 'false'],
  'aria-haspopup': [
    'false',
    'true',
    'menu',
    'listbox',
    'tree',
    'grid',
    'dialog',
  ],
  'aria-hidden': ['true', 'false'],
  'aria-checked': ['true', 'false', 'mixed'],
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
  'aria-disabled',
  'aria-haspopup',
  'aria-checked',
  'aria-pressed',
  'aria-expanded',
  'aria-selected',
  'aria-current',
  'aria-label',
  'aria-valuenow',
  'aria-valuemin',
  'aria-valuemax',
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
export interface ProjectionStyle { selector: string, declarations: AllowedDeclaration[], media?: string, container?: string }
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
  isBody?: true
}

/** Text updates may change text inside an element but must preserve its element descendants. */
export function projectionUpdateTargets(nodes: readonly ProjectionNode[]) {
  const geometry = new SvgGeometryBudget()
  const containers = new Set(nodes.flatMap(node => node.tag === '#text' || node.parentId === null
    ? []
    : [node.parentId]))
  const elements = new Map<string, ProjectionUpdateTarget>()
  elements.set(BODY_PROJECTION_NODE_ID, {
    tag: 'div',
    acceptsText: false,
    isBody: true,
  })
  for (const { id, tag, attributes } of nodes) {
    for (const { name, value } of attributes)
      geometry.tryApply(id, name, value)
    if (tag !== '#text' && !isGradientDefinition(tag)) {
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
  | {
    type: 'tree'
    nodes: ProjectionNode[]
    bodyAttributes?: AttributeValue[] | undefined
    bodyDeclarations?: AllowedDeclaration[] | undefined
    style: ProjectionStyle[]
    keyframes: ProjectionKeyframes[]
    scripts: boolean
    diagnostics?: PreviewDiagnosticsSummary | undefined
  }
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
export type PreviewTreePayload = Pick<Extract<PreviewResponse, { type: 'tree' }>, 'nodes' | 'bodyAttributes' | 'bodyDeclarations' | 'style' | 'keyframes' | 'scripts' | 'diagnostics'>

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

/** Only the initial tree can define gradients or refer to them. */
export function allowProjectionAttribute(tag: AllowedTag, name: string, value: string | boolean): boolean {
  if (isGradientDefinition(tag))
    return allowGradientAttribute(tag, name, value)
  if (gradientPaintId(name, value))
    return isSvgProjectionTag(tag)
  return allowElementAttribute(tag, name, value)
}

function allowElementAttribute(tag: AllowedTag, name: string, value: string | boolean): boolean {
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

/** Forwarded `<body>` attributes are restricted to `class` and `data-*`. */
export function allowBodyAttribute(name: string, value: string): boolean {
  return (name === 'class' || dataAttributeName.test(name)) && allowProjectionAttribute('div', name, value)
}

/** Guest writes on `document.body` may only add, update, or remove `class` and `data-*`. */
export function allowBodyPatch(name: string, value: string | number | boolean | null): boolean {
  if (name !== 'class' && !dataAttributeName.test(name))
    return false
  if (value === null)
    return true
  if (typeof value === 'boolean')
    return false
  return allowBodyAttribute(name, typeof value === 'number'
    ? String(value)
    : value)
}

/** Guest writes cannot change an element identity, resource, style, or control type. */
export function allowProjectionPatch(tag: AllowedTag, name: string, value: string | number | boolean | null): boolean {
  if (isGradientDefinition(tag))
    return false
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
  return value === null || allowElementAttribute(tag, name, typeof value === 'number'
    ? String(value)
    : value)
}

export interface GuestRegexSpec {
  source: string
  flags: string
}

export interface GuestProtocolConfig {
  bodyNodeId: string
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
  bodyNodeId: BODY_PROJECTION_NODE_ID,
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

export function matchesPreviewIdentity(value: unknown, identity: PreviewRequestIdentity): value is Record<string, unknown> & PreviewRequestIdentity {
  return isObject(value) && value.previewId === identity.previewId && value.runGeneration === identity.runGeneration && value.requestId === identity.requestId
}

export function isProjectionNodeID(value: unknown): value is string {
  return typeof value === 'string' && projectionNodeId.test(value)
}

export function isProjectionPatchNodeID(value: unknown): value is string {
  return value === BODY_PROJECTION_NODE_ID || isProjectionNodeID(value)
}
