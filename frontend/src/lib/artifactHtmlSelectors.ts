import { dataAttributeName, identityToken, splitCssArgs } from './artifactHtmlSyntax'

export const selectorSafeAttributes: ReadonlySet<string> = new Set([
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
  'aria-disabled',
  'aria-haspopup',
  'aria-checked',
  'aria-pressed',
  'aria-expanded',
  'aria-selected',
  'aria-current',
])

export const simpleTagToken = /^(?:\*|[a-z][a-z0-9-]{0,31})$/iu
// The QuickJS guest reads the attribute value from groups 2 through 4.
export const simpleAttrSelector = /^\[([a-z][a-z0-9-]{0,47})(?:=(?:"([\w .:-]{0,64})"|'([\w .:-]{0,64})'|([\w-]{1,64})))?\]$/iu
export const SELECTOR_LIMITS = {
  maxLength: 240,
  maxSegments: 8,
  maxCompoundTokens: 6,
} as const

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

const decorationSuffix = /::(?:before|after)$/iu

export type StyleTarget = 'root' | 'decoration' | 'element'

export function styleTarget(selector: string): StyleTarget {
  if (selector === ':host')
    return 'root'
  return decorationSuffix.test(selector) ? 'decoration' : 'element'
}

const hostSurfacePrefix = /^:host > div(?=$|[ .[:])/u
const hostWrapperOverhead = ':host > div > '.length

export function allowProjectionSelector(value: string): boolean {
  const hasHostWrapper = hostSurfacePrefix.test(value)
  const maxLength = SELECTOR_LIMITS.maxLength + (hasHostWrapper
    ? hostWrapperOverhead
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
  for (const [index, part] of parts.entries()) {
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
    // A decoration must end the selector and attach to a projected element.
    const compound = index === parts.length - 1 ? part.replace(decorationSuffix, '') : part
    if (!allowCompoundSegment(compound, true))
      return false
    segments++
    if (segments > maxSegments)
      return false
    expectSegment = false
  }
  return !expectSegment && segments > 0
}
