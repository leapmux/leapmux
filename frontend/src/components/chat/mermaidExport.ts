import { DIAGRAM_LINK_ATTRIBUTE, DIAGRAM_LOCAL_LINK_ATTRIBUTE } from '~/lib/mermaidProtocol'

const SVG_NS = 'http://www.w3.org/2000/svg'
const COLOR_PROPS = new Set([
  'fill',
  'stroke',
  'color',
  'stop-color',
  'background',
  'background-color',
])
const MAX_VAR_RESOLVE_DEPTH = 8

/**
 * Find the matching closing parenthesis index for `openIdx` (`(`) while
 * respecting nested parentheses and quoted strings.
 */
function findMatchingParen(input: string, openIdx: number): number {
  let depth = 0
  let quote: '"' | '\'' | null = null
  for (let i = openIdx; i < input.length; i++) {
    const ch = input[i]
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
    if (ch === '(') {
      depth++
    }
    else if (ch === ')') {
      depth--
      if (depth === 0)
        return i
    }
  }
  return -1
}

/** Split `var(--name, fallback)` inner args at the first top-level comma. */
function splitVarArgs(inner: string): { name: string, fallback: string | undefined } {
  let depth = 0
  let quote: '"' | '\'' | null = null
  for (let i = 0; i < inner.length; i++) {
    const ch = inner[i]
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
    }
    else if (ch === '(') {
      depth++
    }
    else if (ch === ')') {
      depth--
    }
    else if (ch === ',' && depth === 0) {
      return {
        name: inner.slice(0, i).trim(),
        fallback: inner.slice(i + 1).trim(),
      }
    }
  }
  return {
    name: inner.trim(),
    fallback: undefined,
  }
}

/** Resolve all `var(...)` expressions in `value` using live computed styles. */
function resolveCssVarExpressions(
  value: string,
  elComputed: CSSStyleDeclaration,
  rootComputed: CSSStyleDeclaration,
  depth = 0,
): string {
  if (!value.includes('var(') || depth >= MAX_VAR_RESOLVE_DEPTH)
    return value

  let result = ''
  let i = 0
  while (i < value.length) {
    const varIdx = value.indexOf('var(', i)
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
  let depth = 0
  let quote: '"' | '\'' | null = null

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

  for (let i = 0; i < styleText.length; i++) {
    const ch = styleText[i]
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
    }
    else if (ch === '(') {
      depth++
    }
    else if (ch === ')') {
      depth--
    }
    else if (ch === ';' && depth === 0) {
      pushSlice(i)
      start = i + 1
    }
  }
  pushSlice(styleText.length)
  return decls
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
  const w = Number.parseFloat(svgEl.getAttribute('width') ?? '')
  const h = Number.parseFloat(svgEl.getAttribute('height') ?? '')
  if (Number.isFinite(w) && Number.isFinite(h) && w > 0 && h > 0)
    return { x: 0, y: 0, w, h }
  return null
}

/**
 * Serialize `svgEl` into a standalone XML SVG string. Resolves every `--pele-*`
 * and `--_*` CSS custom property in inline styles and presentation attributes
 * to concrete computed values, strips interactive diagram-link attributes, and
 * prepends a `viewBox`-sized backdrop `<rect>` so dark-theme exports stay
 * legible in external viewers.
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

    cloneEl.removeAttribute(DIAGRAM_LINK_ATTRIBUTE)
    cloneEl.removeAttribute(DIAGRAM_LOCAL_LINK_ATTRIBUTE)
    cloneEl.removeAttribute('role')
    cloneEl.removeAttribute('tabindex')

    const styleAttr = cloneEl.getAttribute('style')
    if (styleAttr) {
      const resolvedDecls: string[] = []
      for (const { prop, val } of splitStyleDeclarations(styleAttr)) {
        // Drop private Pele custom-property definitions once resolved into real properties.
        if (prop.startsWith('--'))
          continue
        let resolvedVal = resolveCssVarExpressions(val, elComputed, rootComputed)
        if (COLOR_PROPS.has(prop.toLowerCase()) && resolvedVal.includes('color-mix(')) {
          const liveProp = elComputed.getPropertyValue(prop).trim()
          if (liveProp && !liveProp.includes('var(') && !liveProp.includes('color-mix('))
            resolvedVal = liveProp
        }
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
      if (
        lowerName === 'style'
        || lowerName.startsWith('aria-')
        || lowerName.startsWith('data-')
        || !attrVal.includes('var(')
      ) {
        continue
      }
      let resolved = resolveCssVarExpressions(attrVal, elComputed, rootComputed)
      if (COLOR_PROPS.has(lowerName) && resolved.includes('color-mix(')) {
        const liveProp = elComputed.getPropertyValue(lowerName).trim()
        if (liveProp && !liveProp.includes('var(') && !liveProp.includes('color-mix('))
          resolved = liveProp
      }
      if (resolved)
        cloneEl.setAttribute(name, resolved)
      else
        cloneEl.removeAttribute(name)
    }
  }

  if (!clone.getAttribute('xmlns'))
    clone.setAttribute('xmlns', SVG_NS)

  const resolvedBg = resolveCssVarExpressions('var(--pele-bg, var(--card, #ffffff))', rootComputed, rootComputed).trim()
    || '#ffffff'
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

/** Trigger a browser download of `svgEl` as a standalone resolved `.svg` file. */
export function downloadMermaidSvg(svgEl: SVGSVGElement, filename = 'diagram.svg'): void {
  const svgString = resolveSvgCssVariables(svgEl)
  const blob = new Blob([svgString], { type: 'image/svg+xml;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = filename
  link.rel = 'noopener'
  document.body.appendChild(link)
  link.click()
  link.remove()
  setTimeout(() => URL.revokeObjectURL(url), 0)
}
