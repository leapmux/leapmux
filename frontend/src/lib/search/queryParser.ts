import { SEARCH_FILTER_KEYS } from '~/generated/contracts/search'

export interface SearchFilter {
  readonly key: string
  readonly value: string
  readonly negated?: boolean | undefined
}

export type QueryNodeKind = 'and' | 'or' | 'not' | 'term' | 'phrase' | 'regex'

export interface QueryNode {
  readonly kind: QueryNodeKind
  readonly value?: string | undefined
  readonly children?: readonly QueryNode[] | undefined
}

export interface ParsedSearchQuery {
  readonly raw: string
  readonly filters: readonly SearchFilter[]
  readonly expr: QueryNode | null
  readonly positiveTerms: readonly string[]
  readonly hasPositive: boolean
  readonly error?: string | undefined
}

const KNOWN_FILTER_KEYS: ReadonlySet<string> = new Set(SEARCH_FILTER_KEYS)

const TokenKind = {
  Word: 0,
  Phrase: 1,
  Regex: 2,
  Filter: 3,
  LParen: 4,
  RParen: 5,
  Or: 6,
} as const

type TokenKindValue = typeof TokenKind[keyof typeof TokenKind]

interface Token {
  kind: TokenKindValue
  key?: string
  value: string
  negated: boolean
}

const UNICODE_SPACE_RE = /^\s/u

function isSpaceAt(raw: string, index: number): boolean {
  if (index >= raw.length)
    return false
  const ch = raw[index]!
  if (ch === ' ' || ch === '\t' || ch === '\n' || ch === '\r' || ch === '\f' || ch === '\v')
    return true
  return UNICODE_SPACE_RE.test(ch)
}

function readQuoted(raw: string, start: number): { value: string, next: number } {
  let out = ''
  let i = start + 1
  const n = raw.length
  while (i < n) {
    const c = raw[i]!
    if (c === '\\' && i + 1 < n) {
      const next = raw[i + 1]!
      if (next === '"' || next === '\\') {
        out += next
        i += 2
        continue
      }
    }
    if (c === '"') {
      return { value: out, next: i + 1 }
    }
    out += c
    i++
  }
  // Forgiving fallback for unclosed quotes while typing.
  return { value: out, next: n }
}

function tryReadRegex(raw: string, start: number): { pattern: string, next: number, ok: boolean } {
  let out = ''
  let i = start + 1
  const n = raw.length
  while (i < n) {
    if (isSpaceAt(raw, i)) {
      return { pattern: '', next: start, ok: false }
    }
    const c = raw[i]!
    if (c === '\\' && i + 1 < n) {
      if (raw[i + 1] === '/') {
        out += '/'
        i += 2
        continue
      }
      out += c + raw[i + 1]!
      i += 2
      continue
    }
    if (c === '/') {
      if (i + 1 < n && !isSpaceAt(raw, i + 1) && raw[i + 1] !== ')') {
        return { pattern: '', next: start, ok: false }
      }
      if (out.length === 0) {
        return { pattern: '', next: start, ok: false }
      }
      return { pattern: out, next: i + 1, ok: true }
    }
    out += c
    i++
  }
  return { pattern: '', next: start, ok: false }
}

const RE2_STANDALONE_FLAGS_RE = /\(\?[imsU-]+\)/g
const RE2_SCOPED_FLAGS_RE = /\(\?[imsU-]+:/g

/**
 * Validate a regex pattern without rejecting valid Go RE2 inline flag syntax
 * such as `(?i)foo`, `(?m)^bar`, or `(?i:baz)`. The Go Worker remains the
 * authoritative RE2 compiler.
 */
export function validateSearchRegex(pattern: string): string | undefined {
  const jsCompatible = pattern
    .replace(RE2_STANDALONE_FLAGS_RE, '')
    .replace(RE2_SCOPED_FLAGS_RE, '(?:')
  try {
    const compiled = new RegExp(jsCompatible)
    void compiled
    return undefined
  }
  catch (err) {
    return err instanceof Error ? err.message : String(err)
  }
}

function lex(raw: string): { tokens: Token[], error?: string } {
  const tokens: Token[] = []
  const n = raw.length
  let i = 0
  while (i < n) {
    while (i < n && isSpaceAt(raw, i)) {
      i++
    }
    if (i >= n)
      break

    if (raw[i] === '(') {
      tokens.push({ kind: TokenKind.LParen, value: '(', negated: false })
      i++
      continue
    }
    if (raw[i] === ')') {
      tokens.push({ kind: TokenKind.RParen, value: ')', negated: false })
      i++
      continue
    }

    let negated = false
    if (raw[i] === '-' && i + 1 < n && !isSpaceAt(raw, i + 1) && raw[i + 1] !== '-' && raw[i + 1] !== ')') {
      negated = true
      i++
      if (raw[i] === '(') {
        tokens.push({ kind: TokenKind.LParen, value: '(', negated: true })
        i++
        continue
      }
    }

    if (raw[i] === '"') {
      const { value, next } = readQuoted(raw, i)
      i = next
      if (value.length > 0) {
        tokens.push({ kind: TokenKind.Phrase, value, negated })
      }
      continue
    }

    if (raw[i] === '/') {
      const rx = tryReadRegex(raw, i)
      if (rx.ok) {
        const regexErr = validateSearchRegex(rx.pattern)
        if (regexErr !== undefined) {
          return { tokens: [], error: `invalid regular expression /${rx.pattern}/: ${regexErr}` }
        }
        tokens.push({ kind: TokenKind.Regex, value: rx.pattern, negated })
        i = rx.next
        continue
      }
    }

    let start = i
    while (i < n && !isSpaceAt(raw, i) && raw[i] !== '(' && raw[i] !== ')') {
      if (raw[i] === '"') {
        const prefix = raw.slice(start, i)
        const colonIdx = prefix.indexOf(':')
        if (colonIdx > 0 && start + colonIdx + 1 === i) {
          const key = prefix.slice(0, colonIdx).toLowerCase()
          if (KNOWN_FILTER_KEYS.has(key)) {
            const { value, next } = readQuoted(raw, i)
            i = next
            if (value.length > 0) {
              tokens.push({ kind: TokenKind.Filter, key, value, negated })
            }
            start = -1
            break
          }
        }
      }
      i++
    }
    if (start === -1)
      continue

    const word = raw.slice(start, i)
    if (!negated && word === 'OR') {
      tokens.push({ kind: TokenKind.Or, value: 'OR', negated: false })
      continue
    }

    const colonIdx = word.indexOf(':')
    if (colonIdx > 0 && colonIdx + 1 < word.length) {
      const key = word.slice(0, colonIdx).toLowerCase()
      const value = word.slice(colonIdx + 1)
      if (KNOWN_FILTER_KEYS.has(key) && !value.startsWith('//') && !value.startsWith(':')) {
        tokens.push({ kind: TokenKind.Filter, key, value, negated })
        continue
      }
    }

    tokens.push({ kind: TokenKind.Word, value: word, negated })
  }
  return { tokens }
}

class Parser {
  private pos = 0

  constructor(private readonly tokens: readonly Token[]) {}

  parseOr(stopOnRParen = false): QueryNode | null {
    const left = this.parseAnd(stopOnRParen)
    if (!left)
      return null
    const children: QueryNode[] = [left]
    while (this.pos < this.tokens.length && this.tokens[this.pos]!.kind === TokenKind.Or) {
      this.pos++
      const right = this.parseAnd(stopOnRParen)
      if (!right) {
        children.push({ kind: 'term', value: 'OR' })
        break
      }
      children.push(right)
    }
    if (children.length === 1)
      return children[0]!
    return { kind: 'or', children }
  }

  private parseAnd(stopOnRParen: boolean): QueryNode | null {
    const children: QueryNode[] = []
    while (this.pos < this.tokens.length) {
      const tok = this.tokens[this.pos]!
      if (tok.kind === TokenKind.Or)
        break
      if (tok.kind === TokenKind.RParen) {
        if (stopOnRParen)
          break
        // Ignore stray unmatched closing parentheses at top level instead of truncating remaining tokens.
        this.pos++
        continue
      }
      const atom = this.parseAtom()
      if (atom)
        children.push(atom)
    }
    if (children.length === 0)
      return null
    if (children.length === 1)
      return children[0]!
    return { kind: 'and', children }
  }

  private parseAtom(): QueryNode | null {
    if (this.pos >= this.tokens.length)
      return null
    const tok = this.tokens[this.pos]!
    this.pos++
    let node: QueryNode
    switch (tok.kind) {
      case TokenKind.LParen: {
        const inner = this.parseOr(true)
        if (this.pos < this.tokens.length && this.tokens[this.pos]!.kind === TokenKind.RParen) {
          this.pos++
        }
        if (!inner)
          return null
        node = inner
        break
      }
      case TokenKind.RParen:
        return null
      case TokenKind.Phrase:
        node = { kind: 'phrase', value: tok.value }
        break
      case TokenKind.Regex:
        node = { kind: 'regex', value: tok.value }
        break
      case TokenKind.Or:
        node = { kind: 'term', value: 'OR' }
        break
      default:
        node = { kind: 'term', value: tok.value }
        break
    }
    if (tok.negated) {
      return { kind: 'not', children: [node] }
    }
    return node
  }
}

function collectPositiveTerms(node: QueryNode | null): string[] {
  const out: string[] = []
  const seen = new Set<string>()
  const walk = (n: QueryNode | null): void => {
    if (!n)
      return
    switch (n.kind) {
      case 'not':
        // Match Go query.collectPositiveTerms: never descend into negated subtrees.
        return
      case 'and':
      case 'or':
        for (const c of n.children ?? []) {
          walk(c)
        }
        break
      case 'term':
      case 'phrase':
      case 'regex':
        if (n.value && !seen.has(n.value)) {
          seen.add(n.value)
          out.push(n.value)
        }
        break
    }
  }
  walk(node)
  return out
}

/**
 * Parse a LeapMux search query string into structured filters and a boolean
 * expression tree, matching backend/internal/worker/search/query/parser.go.
 */
export function parseSearchQuery(raw: string): ParsedSearchQuery {
  if (raw.trim().length === 0) {
    return {
      raw,
      filters: [],
      expr: null,
      positiveTerms: [],
      hasPositive: false,
    }
  }
  const lexed = lex(raw)
  if (lexed.error) {
    return {
      raw,
      filters: [],
      expr: null,
      positiveTerms: [],
      hasPositive: false,
      error: lexed.error,
    }
  }

  const filters: SearchFilter[] = []
  const exprTokens: Token[] = []
  for (const tok of lexed.tokens) {
    if (tok.kind === TokenKind.Filter && tok.key) {
      filters.push(tok.negated
        ? { key: tok.key, value: tok.value, negated: true }
        : { key: tok.key, value: tok.value })
    }
    else {
      exprTokens.push(tok)
    }
  }

  if (exprTokens.length === 0) {
    return {
      raw,
      filters,
      expr: null,
      positiveTerms: [],
      hasPositive: false,
    }
  }

  const expr = new Parser(exprTokens).parseOr()
  const positiveTerms = collectPositiveTerms(expr)
  return {
    raw,
    filters,
    expr,
    positiveTerms,
    hasPositive: positiveTerms.length > 0,
  }
}

export function hasIsFilter(parsed: ParsedSearchQuery, value: string): boolean {
  const lower = value.toLowerCase()
  return parsed.filters.some(f => f.key === 'is' && !f.negated && f.value.toLowerCase() === lower)
}

export function hasFilterValue(parsed: ParsedSearchQuery, key: string, value: string): boolean {
  const lowerKey = key.toLowerCase()
  const lowerVal = value.toLowerCase()
  return parsed.filters.some(f => f.key === lowerKey && !f.negated && f.value.toLowerCase() === lowerVal)
}

export function filterValues(parsed: ParsedSearchQuery, key: string): string[] {
  const lowerKey = key.toLowerCase()
  return parsed.filters
    .filter(f => f.key === lowerKey && !f.negated)
    .map(f => f.value)
}

export function negatedFilterValues(parsed: ParsedSearchQuery, key: string): string[] {
  const lowerKey = key.toLowerCase()
  return parsed.filters
    .filter(f => f.key === lowerKey && f.negated === true)
    .map(f => f.value)
}
