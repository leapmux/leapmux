import { cssColor4ToSrgb, formatSrgb } from '../styles/colorMath'
import { triggerBlobDownload } from './blobDownload'
import { DIAGRAM_LINK_ATTRIBUTE, DIAGRAM_LOCAL_LINK_ATTRIBUTE } from './mermaidProtocol'

const SVG_NS = 'http://www.w3.org/2000/svg'
const XMLNS_NS = 'http://www.w3.org/2000/xmlns/'
export const SVG_MIME_TYPE = 'image/svg+xml;charset=utf-8'
const DIAGRAM_LINK_ACTIVE_ATTRIBUTE = 'data-diagram-link-active'
const COLOR_PROPS = new Set([
  'fill',
  'stroke',
  'color',
  'stop-color',
  'background',
  'background-color',
])
const SKIP_VAR_ATTRS = new Set([
  'style',
  'href',
  'target',
  'rel',
])
const VAR_FN_RE = /var\(/i
const LIVE_COMPUTED_COLOR_FN_RE = /(?:color-mix|light-dark|hwb)\(/i
const CSS_COLOR4_FN_RE = /(?:oklab|oklch|lab|lch|color)\(/i
const RGB_SPACE_RE = /^rgba?\(\s*[^\s,/)]+\s+[^\s,/)]+\s+[^\s,/)]+(?:\s*\/\s*[^\s)]+)?\s*\)$/i
const ABSOLUTE_SVG_LENGTH_RE = /^\s*(\d+(?:\.\d+)?|\.\d+)(?:px)?\s*$/i
const MAX_VAR_RESOLVE_DEPTH = 8

let colorProbeCtx: CanvasRenderingContext2D | null | undefined

/** Find the next case-insensitive `var(` occurrence starting at `start`. */
function indexOfVarFn(value: string, start: number): number {
  const re = /var\(/gi
  re.lastIndex = start
  const match = re.exec(value)
  return match
    ? match.index
    : -1
}

/**
 * Fallback sRGB rasterization for CSS Color 4 formats not handled directly by
 * `cssColor4ToSrgb` (such as `lab()`, `lch()`, `hwb()`, `color-mix()`, and
 * `color(display-p3 ...)`). Returns `undefined` when Canvas 2D is unavailable
 * or `value` is not a valid color.
 */
function canvasColorToSrgb(value: string): string | undefined {
  if (colorProbeCtx === undefined) {
    try {
      const canvas = document.createElement('canvas')
      canvas.width = 1
      canvas.height = 1
      colorProbeCtx = canvas.getContext('2d', { willReadFrequently: true })
    }
    catch {
      colorProbeCtx = null
    }
  }
  const ctx = colorProbeCtx
  if (!ctx)
    return undefined

  try {
    ctx.fillStyle = '#010203'
    ctx.fillStyle = value
    if (ctx.fillStyle === '#010203')
      return undefined
    ctx.clearRect(0, 0, 1, 1)
    ctx.fillRect(0, 0, 1, 1)
    const [r, g, b, a] = ctx.getImageData(0, 0, 1, 1).data
    if (r === undefined || g === undefined || b === undefined || a === undefined)
      return undefined
    return formatSrgb([r, g, b], a / 255)
  }
  catch {
    return undefined
  }
}

/**
 * Resolve a live CSS color expression (such as `color-mix(...)`, `light-dark(...)`,
 * or `hwb(...)`) against `container`'s active `color-scheme` and custom-property
 * scope using a temporary hidden probe element.
 */
function probeColorInContainer(value: string, container: Element | null): string | undefined {
  const parent = container ?? document.body
  if (!parent)
    return undefined
  const probe = document.createElement('span')
  probe.style.display = 'none'
  probe.style.color = value
  if (!probe.style.color)
    return undefined
  parent.appendChild(probe)
  try {
    const computed = getComputedStyle(probe).color.trim()
    if (!computed || VAR_FN_RE.test(computed) || LIVE_COMPUTED_COLOR_FN_RE.test(computed))
      return undefined
    return computed
  }
  finally {
    probe.remove()
  }
}

/**
 * Scan a CSS value/expression while tracking nested parentheses and quoted
 * strings (with backslash escapes). Invokes `onChar(ch, index, depth)` on
 * every unquoted character; returning `true` stops the scan early.
 */
function scanCssTokens(
  input: string,
  start: number,
  onChar: (ch: string, index: number, depth: number) => boolean | void,
): void {
  let depth = 0
  let quote: '"' | '\'' | null = null
  for (let i = start; i < input.length; i++) {
    const ch = input[i]!
    if (quote !== null) {
      if (ch === '\\') {
        i++
        continue
      }
      if (ch === quote)
        quote = null
      continue
    }
    if (ch === '"' || ch === '\'') {
      quote = ch
      continue
    }
    if (ch === '(')
      depth++
    else if (ch === ')')
      depth--
    if (onChar(ch, i, depth) === true)
      return
  }
}

/** Find the matching closing parenthesis index for `openIdx` (`(`). */
function findMatchingParen(input: string, openIdx: number): number {
  let match = -1
  scanCssTokens(input, openIdx, (ch, index, depth) => {
    if (ch === ')' && depth === 0) {
      match = index
      return true
    }
    return false
  })
  return match
}

/** Split `var(--name, fallback)` inner args at the first top-level comma. */
function splitVarArgs(inner: string): { name: string, fallback: string | undefined } {
  let commaIdx = -1
  scanCssTokens(inner, 0, (ch, index, depth) => {
    if (ch === ',' && depth === 0) {
      commaIdx = index
      return true
    }
    return false
  })
  if (commaIdx === -1) {
    return {
      name: inner.trim(),
      fallback: undefined,
    }
  }
  return {
    name: inner.slice(0, commaIdx).trim(),
    fallback: inner.slice(commaIdx + 1).trim(),
  }
}

/** Resolve all `var(...)` expressions in `value` using live computed styles. */
function resolveCssVarExpressions(
  value: string,
  elComputed: CSSStyleDeclaration,
  rootComputed: CSSStyleDeclaration,
  depth = 0,
): string {
  if (!VAR_FN_RE.test(value) || depth >= MAX_VAR_RESOLVE_DEPTH)
    return value

  let result = ''
  let i = 0
  while (i < value.length) {
    const varIdx = indexOfVarFn(value, i)
    if (varIdx === -1) {
      result += value.slice(i)
      break
    }
    result += value.slice(i, varIdx)
    const openIdx = varIdx + 3
    const closeIdx = findMatchingParen(value, openIdx)
    if (closeIdx === -1) {
      result += value.slice(varIdx)
      break
    }
    const inner = value.slice(openIdx + 1, closeIdx)
    const { name, fallback } = splitVarArgs(inner)
    const liveValue = name.startsWith('--')
      ? (elComputed.getPropertyValue(name).trim() || rootComputed.getPropertyValue(name).trim())
      : ''
    const chosen = liveValue || fallback || ''
    result += resolveCssVarExpressions(chosen, elComputed, rootComputed, depth + 1)
    i = closeIdx + 1
  }
  return result
}

/** Parse style declarations (`prop: value; ...`) respecting quoted strings and parens. */
function splitStyleDeclarations(styleText: string): Array<{ prop: string, val: string }> {
  const decls: Array<{ prop: string, val: string }> = []
  let start = 0

  const pushSlice = (end: number) => {
    const raw = styleText.slice(start, end).trim()
    if (!raw)
      return
    const colon = raw.indexOf(':')
    if (colon <= 0)
      return
    const prop = raw.slice(0, colon).trim()
    const val = raw.slice(colon + 1).trim()
    if (prop && val)
      decls.push({ prop, val })
  }

  scanCssTokens(styleText, 0, (ch, index, depth) => {
    if (ch === ';' && depth === 0) {
      pushSlice(index)
      start = index + 1
    }
  })
  pushSlice(styleText.length)
  return decls
}

function resolveCssPropertyValue(
  propLower: string,
  rawVal: string,
  elComputed: CSSStyleDeclaration,
  rootComputed: CSSStyleDeclaration,
  opts?: { allowLiveComputedProp?: boolean, probeContainer?: Element | null },
): string {
  let resolved = resolveCssVarExpressions(rawVal, elComputed, rootComputed)
  if (!COLOR_PROPS.has(propLower))
    return resolved
  if (LIVE_COMPUTED_COLOR_FN_RE.test(resolved)) {
    if (opts?.allowLiveComputedProp !== false) {
      const computedProp = propLower === 'background'
        ? 'background-color'
        : propLower
      const liveProp = elComputed.getPropertyValue(computedProp).trim()
      if (liveProp && !VAR_FN_RE.test(liveProp) && !LIVE_COMPUTED_COLOR_FN_RE.test(liveProp))
        resolved = liveProp
    }
    else {
      const probed = probeColorInContainer(resolved, opts?.probeContainer ?? null)
      if (probed)
        resolved = probed
    }
  }
  if (CSS_COLOR4_FN_RE.test(resolved) || RGB_SPACE_RE.test(resolved) || LIVE_COMPUTED_COLOR_FN_RE.test(resolved))
    resolved = cssColor4ToSrgb(resolved) ?? canvasColorToSrgb(resolved) ?? resolved
  return resolved
}

function parseAbsoluteSvgLength(raw: string | null): number | null {
  if (!raw)
    return null
  const match = ABSOLUTE_SVG_LENGTH_RE.exec(raw)
  if (!match)
    return null
  const value = Number(match[1])
  return Number.isFinite(value) && value > 0
    ? value
    : null
}

function parseViewBox(svgEl: SVGSVGElement): { x: number, y: number, w: number, h: number } | null {
  const vb = svgEl.getAttribute('viewBox')
  if (vb) {
    const parts = vb.trim().split(/[\s,]+/).map(Number)
    if (parts.length === 4 && parts.every(Number.isFinite) && parts[2]! > 0 && parts[3]! > 0) {
      return {
        x: parts[0]!,
        y: parts[1]!,
        w: parts[2]!,
        h: parts[3]!,
      }
    }
  }
  const w = parseAbsoluteSvgLength(svgEl.getAttribute('width'))
  const h = parseAbsoluteSvgLength(svgEl.getAttribute('height'))
  if (w !== null && h !== null)
    return { x: 0, y: 0, w, h }
  return null
}

/**
 * Serialize `svgEl` into a standalone XML SVG string. Resolves every `--pele-*`
 * and `--_*` CSS custom property and browser-computed color function in inline
 * styles and presentation attributes to concrete computed values (leaving
 * `href`, `target`, `rel`, `aria-*`, and `data-*` attributes untouched), strips
 * interactive diagram-link attributes while preserving the root `<svg>` role
 * and unrelated inner semantic roles, and prepends a `viewBox`-sized backdrop
 * `<rect>` so dark-theme exports stay legible in external viewers.
 */
export function resolveSvgCssVariables(svgEl: SVGSVGElement): string {
  const clone = svgEl.cloneNode(true) as SVGSVGElement
  const rootComputed = getComputedStyle(svgEl)

  const liveNodes: Element[] = [
    svgEl,
    ...svgEl.querySelectorAll('*'),
  ]
  const cloneNodes: Element[] = [
    clone,
    ...clone.querySelectorAll('*'),
  ]
  const count = Math.min(liveNodes.length, cloneNodes.length)

  for (let i = 0; i < count; i++) {
    const liveEl = liveNodes[i]!
    const cloneEl = cloneNodes[i]!
    const elComputed = i === 0
      ? rootComputed
      : getComputedStyle(liveEl)

    // Strip interactive wrapper attributes only from elements carrying
    // app-injected diagram-link markers, leaving unrelated semantic roles
    // (such as `role="group"` or `role="graphics-document document"`) intact.
    const isDiagramLink = cloneEl.hasAttribute(DIAGRAM_LINK_ATTRIBUTE)
      || cloneEl.hasAttribute(DIAGRAM_LOCAL_LINK_ATTRIBUTE)
    if (isDiagramLink) {
      cloneEl.removeAttribute(DIAGRAM_LINK_ATTRIBUTE)
      cloneEl.removeAttribute(DIAGRAM_LOCAL_LINK_ATTRIBUTE)
      cloneEl.removeAttribute(DIAGRAM_LINK_ACTIVE_ATTRIBUTE)
      if (i > 0)
        cloneEl.removeAttribute('role')
      cloneEl.removeAttribute('tabindex')
    }

    const styleAttr = cloneEl.getAttribute('style')
    if (styleAttr) {
      const resolvedDecls: string[] = []
      for (const { prop, val } of splitStyleDeclarations(styleAttr)) {
        // Drop private Pele custom-property definitions once resolved into real properties.
        if (prop.startsWith('--'))
          continue
        const resolvedVal = resolveCssPropertyValue(prop.toLowerCase(), val, elComputed, rootComputed)
        if (resolvedVal)
          resolvedDecls.push(`${prop}:${resolvedVal}`)
      }
      if (resolvedDecls.length > 0)
        cloneEl.setAttribute('style', resolvedDecls.join(';'))
      else
        cloneEl.removeAttribute('style')
    }

    for (const { name, value: attrVal } of Array.from(cloneEl.attributes)) {
      const lowerName = name.toLowerCase()
      if (SKIP_VAR_ATTRS.has(lowerName) || lowerName.startsWith('aria-') || lowerName.startsWith('data-'))
        continue
      const needsVar = VAR_FN_RE.test(attrVal)
      const needsComputedColor = COLOR_PROPS.has(lowerName)
        && (LIVE_COMPUTED_COLOR_FN_RE.test(attrVal) || CSS_COLOR4_FN_RE.test(attrVal) || RGB_SPACE_RE.test(attrVal))
      if (!needsVar && !needsComputedColor)
        continue
      const resolved = resolveCssPropertyValue(lowerName, attrVal, elComputed, rootComputed)
      if (resolved)
        cloneEl.setAttribute(name, resolved)
      else
        cloneEl.removeAttribute(name)
    }
  }

  // Use the XMLNS namespace when setting `xmlns` on DOM-created SVGs so strict
  // XML serializers (such as jsdom/w3c-xmlserializer) never emit duplicate
  // `xmlns` attributes.
  if (!clone.hasAttribute('xmlns'))
    clone.setAttributeNS(XMLNS_NS, 'xmlns', SVG_NS)

  const resolvedBg = resolveCssPropertyValue(
    'background-color',
    'var(--pele-bg, var(--lm-theme-card, var(--card, #ffffff)))',
    rootComputed,
    rootComputed,
    { allowLiveComputedProp: false, probeContainer: svgEl.parentElement },
  ).trim() || '#ffffff'
  const box = parseViewBox(clone)
  if (box) {
    const backdrop = document.createElementNS(SVG_NS, 'rect')
    backdrop.setAttribute('x', String(box.x))
    backdrop.setAttribute('y', String(box.y))
    backdrop.setAttribute('width', String(box.w))
    backdrop.setAttribute('height', String(box.h))
    backdrop.setAttribute('fill', resolvedBg)
    clone.insertBefore(backdrop, clone.firstChild)
  }

  return new XMLSerializer().serializeToString(clone)
}

/**
 * Stage serialized sanitized SVG markup off-screen inside `hostParent` (so
 * subtree `[data-theme]` or `.dark` custom properties inherit cleanly) and
 * resolve all CSS variables into a standalone XML SVG string. Returns `null`
 * when `svgMarkup` does not contain a root `<svg>` element.
 */
export function resolveSvgMarkupCssVariables(
  svgMarkup: string,
  hostParent: HTMLElement | undefined,
): string | null {
  const host = document.createElement('div')
  host.style.position = 'fixed'
  host.style.left = '-99999px'
  host.style.visibility = 'hidden'
  host.innerHTML = svgMarkup
  ;(hostParent ?? document.body).appendChild(host)
  try {
    const offscreenSvg = host.querySelector<SVGSVGElement>('svg')
    if (!offscreenSvg)
      return null
    return resolveSvgCssVariables(offscreenSvg)
  }
  finally {
    host.remove()
  }
}

export type ResolvedSvgSource
  = | { svgEl: SVGSVGElement | null | undefined, svgMarkup?: string | undefined, hostParent?: HTMLElement | undefined }
    | { svgEl?: SVGSVGElement | null | undefined, svgMarkup: string | undefined, hostParent?: HTMLElement | undefined }

/**
 * Resolve a live mounted `<svg>` when available, otherwise stage serialized
 * sanitized SVG markup off-screen inside `hostParent` so scoped `[data-theme]`
 * custom properties resolve identically. Returns `null` if neither yields an
 * `<svg>`.
 */
export function resolveSvgForExport(source: ResolvedSvgSource): string | null {
  if (source.svgEl)
    return resolveSvgCssVariables(source.svgEl)
  if (source.svgMarkup !== undefined)
    return resolveSvgMarkupCssVariables(source.svgMarkup, source.hostParent)
  return null
}

/**
 * Trigger a browser Blob download of a live `<svg>` or off-screen SVG markup
 * as a standalone resolved `.svg` file. No-ops cleanly when `source` yields no
 * `<svg>`.
 */
export function downloadResolvedSvgBlob(source: ResolvedSvgSource, filename = 'diagram.svg'): void {
  const svgString = resolveSvgForExport(source)
  if (svgString === null)
    return
  triggerBlobDownload(new Blob([svgString], { type: SVG_MIME_TYPE }), filename)
}
