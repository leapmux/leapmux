import type { StyleTarget } from './artifactHtmlSelectors'
import { identityToken, lengthValue, paint, splitCssArgs, transformValue } from './artifactHtmlSyntax'

export const maxStyleValueLength = 240
const customPropertyName = /^--[a-z][a-z0-9-]{0,47}$/u
const mathLengthAtom = /^-?(?:\d{1,5}(?:\.\d{1,5})?|\.\d{1,5})(?:px|rem|em|%|vh|vw|ch)?$/u
const integerRange = /^-?\d{1,4}$/u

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

function isNonNegativeLengthOrNumber(value: string): boolean {
  return !value.startsWith('-') && !/(?:fr|deg)$/u.test(value) && isLengthOrVar(value)
}

function isNonNegativeLength(value: string): boolean {
  return isNonNegativeLengthOrNumber(value) && (!/^[\d.]+$/u.test(value) || Number(value) === 0)
}

function isSideList(value: string, check: (token: string) => boolean): boolean {
  const tokens = splitCssArgs(value, ' ')
  return tokens !== undefined && tokens.length >= 1 && tokens.length <= 4 && tokens.every(check)
}

function isBoxValue(value: string): boolean {
  return isSideList(value, part => part === 'auto' || part === 'normal'
    || part === 'fit-content' || part === 'max-content' || part === 'min-content' || isLengthOrVar(part))
}

// The paint syntax accepts alphabetic color keywords. In a background shorthand
// these keywords set attachment instead, including through a custom property.
const backgroundAttachment = /^(?:fixed|local|scroll)$/iu

function isLiteralPaint(value: string): boolean {
  return paint.test(value) && !backgroundAttachment.test(value)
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
  const checkPercent = (token: string) => colorMixPercent.test(token)
    || (allowVars && isCssVarRef(token, fallback => colorMixPercent.test(fallback)))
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
      const firstIsPct = checkPercent(tokens[0]!) && checkBasePaint(tokens[1]!)
      const secondIsPct = checkBasePaint(tokens[0]!) && checkPercent(tokens[1]!)
      if (!firstIsPct && !secondIsPct)
        return false
    }
  }
  return true
}

// Preserve RGB channels and replace only the alpha of a literal or variable color.
function isRelativeRgb(value: string, allowVars: boolean): boolean {
  const parts = /^rgb\(from (.+) r g b *\/ *((?:\d{1,3}(?:\.\d{1,5})?|\.\d{1,5})%?)\)$/u.exec(value)
  if (!parts)
    return false
  const base = parts[1]!
  const alpha = parts[2]!
  return Number.parseFloat(alpha) <= (alpha.endsWith('%') ? 100 : 1)
    && (isLiteralPaint(base) || (allowVars && isCssVarRef(base, isLiteralPaint)))
}

function isPaintValue(value: string, allowVars: boolean): boolean {
  if (isLiteralPaint(value) || isColorMixValue(value, allowVars) || isRelativeRgb(value, allowVars))
    return true
  return allowVars && isCssVarRef(value, fallback => isLiteralPaint(fallback) || isColorMixValue(fallback, false))
}

function isPaintOrVar(value: string): boolean {
  return isPaintValue(value, true)
}

const linearGradientDirections = new Set([
  'to top',
  'to bottom',
  'to left',
  'to right',
  'to top left',
  'to top right',
  'to bottom left',
  'to bottom right',
])
const radialGradientShapes = new Set([
  'circle',
  'ellipse',
])
// Match the alphabetic color regex but are gradient keywords, not CSS colors.
const nonColorGradientKeywords = new Set([
  'circle',
  'ellipse',
  'from',
  'at',
  'to',
])
const gradientAngle = /^-?\d{1,3}(?:\.\d{1,2})?(?:deg|turn|rad)$/u
const radialGradientPosition = /^(?:(?:circle|ellipse) )?at (?:center|left|right|top|bottom)$/u
const conicGradientPrelude = /^(?:from -?\d{1,3}(?:\.\d{1,2})?(?:deg|turn|rad)(?: at (?:center|left|right|top|bottom))?|at (?:center|left|right|top|bottom))$/u
const conicStopPosition = /^(?:0|-?(?:\d{1,3}(?:\.\d{1,2})?|\.\d{1,2})(?:%|deg|turn|rad))$/u

function isGradientValue(value: string, allowVars: boolean): boolean {
  const lower = value.toLowerCase()
  if (lower.includes('url('))
    return false
  let kind: 'linear' | 'radial' | 'conic'
  let prefixLength: number
  if (lower.startsWith('linear-gradient(')) {
    kind = 'linear'
    prefixLength = 'linear-gradient('.length
  }
  else if (lower.startsWith('radial-gradient(')) {
    kind = 'radial'
    prefixLength = 'radial-gradient('.length
  }
  else if (lower.startsWith('conic-gradient(')) {
    kind = 'conic'
    prefixLength = 'conic-gradient('.length
  }
  else {
    return false
  }
  if (!value.endsWith(')'))
    return false
  const stops = splitCssArgs(value.slice(prefixLength, -1), ',')
  if (!stops || stops.length < 2 || stops.length > 10)
    return false
  let startIndex = 0
  const first = stops[0]!.toLowerCase()
  const hasPrelude = kind === 'linear'
    ? gradientAngle.test(first) || linearGradientDirections.has(first)
    : kind === 'radial'
      ? radialGradientShapes.has(first) || radialGradientPosition.test(first)
      : conicGradientPrelude.test(first)
  if (hasPrelude)
    startIndex = 1
  if (stops.length - startIndex < 2)
    return false
  const stopPosition = kind === 'conic'
    ? conicStopPosition
    : lengthValue
  for (let i = startIndex; i < stops.length; i++) {
    const tokens = splitCssArgs(stops[i]!, ' ')
    if (!tokens || tokens.length < 1 || tokens.length > 3)
      return false
    if (nonColorGradientKeywords.has(tokens[0]!.toLowerCase()) || !isPaintValue(tokens[0]!, allowVars))
      return false
    for (let j = 1; j < tokens.length; j++) {
      if (!stopPosition.test(tokens[j]!))
        return false
    }
  }
  return true
}

function isBackgroundValue(value: string): boolean {
  if (value === 'none' || isPaintOrVar(value))
    return true
  // Only a gradient may carry these modifiers. Background attachment stays outside the profile.
  const tokens = splitCssArgs(value, ' ')
  if (!tokens?.length || !isGradientValue(tokens[0]!, true))
    return false
  let i = 1
  if (/^(?:center|left|right|top|bottom)$/u.test(tokens[i] ?? '')) {
    i++
    if (tokens[i] === '/') {
      if (tokens[i + 1] !== 'cover' && tokens[i + 1] !== 'contain')
        return false
      i += 2
    }
  }
  if (tokens[i] === 'no-repeat' || tokens[i] === 'repeat')
    i++
  return i === tokens.length
}

function isShadowValue(value: string, allowVars: boolean, allowInset: boolean): boolean {
  if (value === 'none')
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
    if (allowVars && isCssVarRef(shadow, fallback => isShadowValue(fallback, false, allowInset)))
      return true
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

// Unquoted words can form a shorthand after substitution. Only accept
// unquoted multiword families where the property fixes the value's meaning.
function isFontStack(value: string, allowMultiword: boolean): boolean {
  const families = splitCssArgs(value, ',')
  return families !== undefined && families.length >= 1 && families.length <= 8
    && families.every(family => fontFamilyToken.test(family)
      || (allowMultiword && family.length <= 40 && /^[a-z-][a-z0-9-]*(?: [a-z-][a-z0-9-]*)+$/iu.test(family)))
}

function isFontFamilyDecl(value: string): boolean {
  return isCssVarRef(value, fallback => isFontStack(fallback, true)) || isFontStack(value, true)
}

const borderStyleValues = [
  'solid',
  'dotted',
  'dashed',
  'double',
  'none',
] as const
const borderStyles: ReadonlySet<string> = new Set(borderStyleValues)

function isBorderWidth(value: string): boolean {
  return value === 'thin' || value === 'medium' || value === 'thick' || (isNonNegativeLength(value) && !value.endsWith('%'))
}

function isBorderRadius(value: string): boolean {
  const axes = splitCssArgs(value, '/')
  return axes !== undefined && axes.length >= 1 && axes.length <= 2
    && axes.every(axis => isSideList(axis, isNonNegativeLength))
}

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
    if (!hasWidth && isBorderWidth(token))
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
  if (value === 'none' || value === 'initial')
    return true
  const tokens = splitCssArgs(value, ' ')
  if (!tokens || tokens.length < 1 || tokens.length > 3)
    return false
  const num = /^\d{1,3}(?:\.\d{1,3})?$/u
  const basis = tokens.at(-1)!
  return tokens.slice(0, -1).every(token => num.test(token))
    && (basis === 'auto' || basis === 'min-content' || basis === 'max-content' || basis === 'content' || isLengthOrVar(basis))
}

const gridTrack = /^(?:0|\d{1,3}(?:\.\d{1,2})?(?:fr|px|em|rem|%)|auto|min-content|max-content)$/u
const gridBreadth = /^(?:0|(?:\d{1,4}(?:\.\d{1,5})?|\.\d{1,5})(?:px|em|rem|ch|vw|vh|vmin|vmax|%)|auto|min-content|max-content)$/u
const gridFraction = /^(?:\d{1,4}(?:\.\d{1,5})?|\.\d{1,5})fr$/u
const gridRepeat = /^repeat\((?:[1-9]\d?|auto-fit|auto-fill),\s*(\S.*)\)$/u
const repeatedTrack = /^(?:0|\d{1,4}(?:\.\d{1,2})?(?:fr|px|em|rem|%)|auto)$/u

function isGridTrack(token: string): boolean {
  const repeated = gridRepeat.exec(token)?.[1]
  const track = repeated ?? token
  if (!track.startsWith('minmax(') || !track.endsWith(')')) {
    return repeated
      ? repeatedTrack.test(track)
      : gridTrack.test(track)
  }

  // Both standalone and repeated tracks must validate the two arguments.
  // A fraction can size the maximum only.
  const sizes = splitCssArgs(track.slice(7, -1), ',')
  return sizes?.length === 2 && gridBreadth.test(sizes[0]!)
    && (gridBreadth.test(sizes[1]!) || gridFraction.test(sizes[1]!))
}

function isGridTemplateValue(value: string): boolean {
  if (value === 'none')
    return true
  const tokens = splitCssArgs(value, ' ')
  if (!tokens || tokens.length === 0 || tokens.length > 12)
    return false
  return tokens.every(isGridTrack)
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
  'border-top-left-radius',
  'border-top-right-radius',
  'border-bottom-right-radius',
  'border-bottom-left-radius',
  'border-top-width',
  'border-right-width',
  'border-bottom-width',
  'border-left-width',
  'border-block-width',
  'border-inline-width',
  'border-spacing',
  'outline-width',
  'outline-offset',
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
  'container-type': ['normal', 'inline-size'],
  '-webkit-box-orient': ['horizontal', 'vertical'],
  'display': [
    '-webkit-box',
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
  'text-decoration-line': textDecorationLineValues,
  'text-decoration-style': [
    'solid',
    'double',
    'dotted',
    'dashed',
    'wavy',
  ],
  'font-style': ['normal', 'italic', 'oblique'],
  'font-kerning': ['auto', 'normal', 'none'],
  'text-rendering': [
    'auto',
    'optimizespeed',
    'optimizelegibility',
    'geometricprecision',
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

/** Unnamed width queries only. The renderer supplies a preview-specific container name. */
export function allowProjectionContainerQuery(value: string): boolean {
  return value.length <= 160 && /\bwidth\b/iu.test(value) && isAllowedMediaFeature(value)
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
  if (lower.includes('url(') || backgroundAttachment.test(value.trim()))
    return false
  // The dependency check runs on the complete document, after declaration validation.
  if (lower.includes('var('))
    return isCssVarRef(value, allowCustomPropertyValue) || isPaintValue(value, true) || isShadowValue(value, true, true)
  return isPaintValue(value, false)
    || isLiteralLength(value)
    || isShadowValue(value, false, true)
    || isGradientValue(value, false)
    || isFontStack(value, false)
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
const isBackgroundImageValue = (value: string) => value === 'none' || isGradientValue(value, true)
const isBoxShadowDecl = (value: string) => isShadowValue(value, true, true)
const isTextShadowDecl = (value: string) => isShadowValue(value, true, false)
const isPlacePair = (value: string) => isAlignmentPair(value, false)
const isPlaceSelfPair = (value: string) => isAlignmentPair(value, true)
const isAspectRatioDecl = (value: string) => aspectRatioValue.test(value)
const isStrokeDasharrayDecl = (value: string) => value === 'none' || /^[\d.,\s]{1,120}$/u.test(value)
const isStrokeDashoffsetDecl = (value: string) => lengthValue.test(value)
const isTransformDecl = (value: string) => transformValue.test(value)
const isAnimationNameDecl = (value: string) => identityToken.test(value)
const isTransitionPropertyDecl = (value: string) => value.split(/, */u).every(part => dynamicStyles.has(part))

function isFontSize(value: string): boolean {
  return /^(?:xx-small|x-small|small|medium|large|x-large|xx-large|xxx-large|smaller|larger)$/iu.test(value)
    || isNonNegativeLength(value)
}

function isFontWeight(value: string): boolean {
  if (/^(?:normal|bold|lighter|bolder)$/iu.test(value))
    return true
  const weight = Number(value)
  return weight >= 1 && weight <= 1000 && /^\d{1,4}(?:\.\d{1,5})?$/u.test(value)
}

function isFontShorthand(value: string): boolean {
  if (/^(?:inherit|initial|unset|revert|revert-layer)$/iu.test(value))
    return true
  const tokens = splitCssArgs(value, ' ')
  if (!tokens)
    return false
  // Style, variant and weight can occur in any order. Each "normal" fills an unused slot.
  let i = 0
  let style = false
  let variant = false
  let weight = false
  while (i < 3 && i < tokens.length) {
    const token = tokens[i]!.toLowerCase()
    if (token !== 'normal') {
      if (!style && enumStyles['font-style']!.includes(token))
        style = true
      else if (!variant && token === 'small-caps')
        variant = true
      else if (!weight && isFontWeight(token))
        weight = true
      else
        break
    }
    i++
  }
  if (!isFontSize(tokens[i++] ?? ''))
    return false
  if (tokens[i] === '/') {
    i++
    const height = tokens[i++]
    if (!height || (height !== 'normal' && !isNonNegativeLengthOrNumber(height)))
      return false
  }
  return isFontFamilyDecl(tokens.slice(i).join(' '))
}

function isNumericVariant(value: string): boolean {
  if (value.toLowerCase() === 'normal')
    return true
  const tokens = value.toLowerCase().split(' ')
  const figure = (token: string) => token === 'lining-nums' || token === 'oldstyle-nums'
  const spacing = (token: string) => token === 'tabular-nums' || token === 'proportional-nums'
  return tokens.length <= 2 && tokens.every(token => figure(token) || spacing(token))
    && (tokens.length === 1 || figure(tokens[0]!) !== figure(tokens[1]!))
}

function isTextDecoration(value: string): boolean {
  const parts = splitCssArgs(value, ' ')
  if (!parts?.length || parts.length > 3)
    return false
  let line = false
  let style = false
  let color = false
  for (const part of parts) {
    const keyword = part.toLowerCase()
    if (enumStyles['text-decoration-line']!.includes(keyword)) {
      if (line)
        return false
      line = true
    }
    else if (enumStyles['text-decoration-style']!.includes(keyword)) {
      if (style)
        return false
      style = true
    }
    else if (!color && isPaintOrVar(part)) {
      color = true
    }
    else {
      return false
    }
  }
  return line
}

const customPropertyValidators: Readonly<Record<string, (value: string) => boolean>> = {
  'color': isPaintOrVar,
  'background-color': isPaintOrVar,
  'border-color': value => isSideList(value, isPaintOrVar),
  'border-width': value => isSideList(value, isBorderWidth),
  'border-radius': isBorderRadius,
  'border-top-color': isPaintOrVar,
  'border-right-color': isPaintOrVar,
  'border-bottom-color': isPaintOrVar,
  'border-left-color': isPaintOrVar,
  'border-block-start-color': isPaintOrVar,
  'border-block-end-color': isPaintOrVar,
  'border-inline-start-color': isPaintOrVar,
  'border-inline-end-color': isPaintOrVar,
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
  'font-weight': value => isFontWeight(value) || isCssVarRef(value, isFontWeight),
  'vertical-align': value => /^(?:baseline|middle|top|bottom|text-top|text-bottom|sub|super)$/iu.test(value)
    || (lengthValue.test(value) && /(?:px|em|%|vh|vw|ch)$/u.test(value)) || value === '0',
  '-webkit-line-clamp': value => value === 'none' || /^[1-9]\d?$/u.test(value),
  'font-size': isFontSize,
  'font-variant-numeric': isNumericVariant,
  'text-decoration': isTextDecoration,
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

export function allowProjectionDeclaration(property: string, value: string, target: StyleTarget = 'element'): boolean {
  if (property === 'content')
    return target === 'decoration' && (value === '""' || value === '\'\'')
  if (value === '' || value.length > maxStyleValueLength)
    return false
  if (customPropertyName.test(property))
    return allowCustomPropertyValue(value)
  if (measurementProperties.has(property))
    return isBoxValue(value)
  if (Object.hasOwn(enumStyles, property))
    return enumStyles[property]!.includes(value.toLowerCase())
  return Object.hasOwn(customPropertyValidators, property) && customPropertyValidators[property]!(value)
}
