import { isObject } from '~/lib/jsonPick'

export const HTML_PREVIEW_LIMITS = {
  nodes: 2000,
  styleRules: 200,
  declarations: 20,
  timers: 32,
  pendingJobs: 32,
  rate: 30,
  requestTimeoutMs: 250,
  startupTimeoutMs: 2000,
  sliceMs: 50,
  heapBytes: 16 * 1024 * 1024,
  stackBytes: 256 * 1024,
  stringLength: 4096,
  nodeDepth: 48,
  maxPatches: 128,
  maxImageCharacters: 96 * 1024,
} as const

const allowedHtml = [
  'article',
  'section',
  'header',
  'footer',
  'main',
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
  'mark',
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
  'button',
  'input',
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
const tokenList = /^[a-z_][\w-]{0,63}(?: [a-z_][\w-]{0,63}){0,15}$/iu
const lengthValue = /^-?(?:\d{1,5}(?:\.\d{1,5})?|\.\d{1,5})(?:px|rem|em|%|deg)?$/u
const dimensionList = /^[-\d.,\s]{1,1600}$/u
const paint = /^(?:#[a-f\d]{3,8}|[a-z]{1,24}|rgba?\([\d.,% ]{1,50}\)|hsla?\([\d.,% ]{1,50}\))$/iu
const pathData = /^[mlhvcsqtaz0-9e+.,\s-]{1,4096}$/iu
export const rasterSource = /^data:image\/(?:png|jpeg);base64,[a-z\d+/]+={0,2}$/iu
const projectionNodeId = /^n\d{1,4}$/u

const textAttributes = new Set([
  'title',
  'alt',
  'aria-label',
  'placeholder',
  'value',
])
const booleanAttributes = new Set(['open', 'checked', 'disabled'])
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
  'font-size',
])
const enumAttributes: Readonly<Record<string, readonly string[]>> = {
  'type': [
    'button',
    'range',
    'number',
    'text',
    'checkbox',
  ],
  'role': [
    'img',
    'group',
    'status',
    'presentation',
    'note',
  ],
  'aria-hidden': ['true', 'false'],
  'text-anchor': ['start', 'middle', 'end'],
  'stroke-linecap': ['butt', 'round', 'square'],
  'stroke-linejoin': ['miter', 'round', 'bevel'],
  'fill-rule': ['nonzero', 'evenodd'],
  'scope': ['row', 'col', 'rowgroup', 'colgroup'],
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
        acceptsText: !containers.has(id) && tag !== 'input' && tag !== 'img' && tag !== 'br' && tag !== 'hr' && tag !== 'col',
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

export function allowProjectionAttribute(tag: AllowedTag, name: string, value: string | boolean): boolean {
  if (tag === '#text')
    return false
  if (booleanAttributes.has(name)) {
    return typeof value === 'boolean' && (name === 'open'
      ? tag === 'details'
      : tag === 'input' || tag === 'button')
  }
  if (typeof value !== 'string')
    return false
  if (name === 'src')
    return tag === 'img' && value.length <= HTML_PREVIEW_LIMITS.maxImageCharacters && rasterSource.test(value)
  if (value.length > HTML_PREVIEW_LIMITS.stringLength)
    return false
  if (name === 'id')
    return identityToken.test(value)
  if (name === 'class')
    return value === '' || tokenList.test(value)
  if (textAttributes.has(name))
    return true
  if (name === 'viewBox')
    return tag === 'svg' && dimensionList.test(value)
  if (name === 'd')
    return tag === 'path' && pathData.test(value)
  if (name === 'points')
    return (tag === 'polyline' || tag === 'polygon') && dimensionList.test(value)
  if (name === 'fill' || name === 'stroke')
    return isSvgProjectionTag(tag) && paint.test(value)
  if (name === 'colspan' || name === 'rowspan')
    return (tag === 'td' || tag === 'th') && /^[1-9]\d?$/u.test(value)
  if (dimensionAttributes.has(name))
    return lengthValue.test(value)
  return Object.hasOwn(enumAttributes, name) && enumAttributes[name]!.includes(value)
}

/** Guest writes cannot change an element identity, resource, style, or control type. */
export function allowProjectionPatch(tag: AllowedTag, name: string, value: string | number | boolean | null): boolean {
  if (name !== 'class' && name !== 'value' && name !== 'checked' && !(isSvgProjectionTag(tag) && dimensionAttributes.has(name)))
    return false
  return value === null || allowProjectionAttribute(tag, name, typeof value === 'number'
    ? String(value)
    : value)
}

const selectorQualifier = '[.#][a-z_][\\w-]{0,63}'
const selectorCompound = `(?:[a-z][a-z0-9-]{0,63}|${selectorQualifier})(?:${selectorQualifier}){0,3}`
export const projectionSelector = new RegExp(`^${selectorCompound}(?:(?: | > )${selectorCompound}){0,3}$`, 'iu')
export const allowProjectionSelector = (value: string) => value.length <= 160 && projectionSelector.test(value)

const dynamicStyles = new Set([
  'color',
  'background-color',
  'border-color',
  'opacity',
  'stroke',
  'fill',
  'stroke-width',
  'transform',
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
  'margin',
  'margin-inline',
  'margin-block',
  'gap',
  'row-gap',
  'column-gap',
  'border-radius',
  'border-width',
  'font-size',
  'letter-spacing',
  'line-height',
  'flex-basis',
])
const boxValue = new RegExp(`^(?:${lengthValue.source.slice(1, -1)}|auto|normal)(?: (?:${lengthValue.source.slice(1, -1)}|auto|normal)){0,3}$`, 'u')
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
  ],
  'position': ['relative', 'absolute', 'static'],
  'overflow': [
    'visible',
    'hidden',
    'auto',
    'clip',
    'scroll',
  ],
  'align-items': [
    'start',
    'center',
    'end',
    'stretch',
    'baseline',
  ],
  'justify-content': [
    'start',
    'center',
    'end',
    'space-between',
    'space-around',
    'space-evenly',
  ],
  'flex-direction': [
    'row',
    'column',
    'row-reverse',
    'column-reverse',
  ],
  'flex-wrap': ['wrap', 'nowrap'],
  'white-space': ['normal', 'pre', 'pre-wrap', 'nowrap'],
  'text-align': [
    'left',
    'right',
    'center',
    'start',
    'end',
  ],
  'font-family': [
    'sans-serif',
    'serif',
    'monospace',
    'system-ui',
  ],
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
  'border-style': ['solid', 'dotted', 'dashed', 'none'],
  'animation-timing-function': [
    'linear',
    'ease',
    'ease-in',
    'ease-out',
    'ease-in-out',
  ],
  'transition-timing-function': [
    'linear',
    'ease',
    'ease-in',
    'ease-out',
    'ease-in-out',
  ],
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
const transformValue = /^(?:none|(?:(?:translate|translateX|translateY|rotate|scale|scaleX|scaleY)\([-\d,. %a-z]{1,40}\) ?){1,4})$/u

export function allowProjectionDeclaration(property: string, value: string): boolean {
  if (value === '' || value.length > 160)
    return false
  if (measurementProperties.has(property))
    return boxValue.test(value)
  if (Object.hasOwn(enumStyles, property))
    return enumStyles[property]!.includes(value)
  switch (property) {
    case 'color':
    case 'background-color':
    case 'border-color':
    case 'fill':
    case 'stroke':
      return paint.test(value)
    case 'opacity':
    case 'stroke-width':
    case 'flex-grow':
    case 'flex-shrink':
      return /^\d{1,2}(?:\.\d{1,4})?$/u.test(value)
    case 'transform':
      return transformValue.test(value)
    case 'animation-name':
      return identityToken.test(value)
    case 'transition-property':
      return value.split(/, */u).every(part => dynamicStyles.has(part))
    case 'animation-duration':
    case 'transition-duration':
    case 'animation-delay':
    case 'transition-delay':
      return timeValue.test(value)
    case 'grid-template-columns':
    case 'grid-template-rows':
      return /^(?:(?:\d{1,3}(?:\.\d{1,2})?(?:fr|px|em|rem|%)|auto)(?: |$)){1,12}$/u.test(value)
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
