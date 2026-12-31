import type { CompletionMatch, CompletionTriggerKind } from './types'
import { isMentionKind } from '~/lib/mentions/mentionUri'

export interface DetectTriggerOptions {
  afterCaret?: string | undefined
  /** The commands, without their slash, whose argument is an option of an agent setting. */
  settingCommands?: readonly string[] | undefined
  knownInvocations?: readonly string[] | undefined
  enabledTriggers: readonly CompletionTriggerKind[]
  /** Supported skill trigger prefixes from the target provider (defaults to `['/']`). */
  triggerPrefixes?: readonly string[] | undefined
  /** True when the current paragraph is the first paragraph of the document (required for leading `/`). */
  isAtDocStart?: boolean | undefined
}

function atBoundary(pattern: RegExp): RegExp {
  return new RegExp(/(?:^|[\s([{"'])/.source + pattern.source)
}

const LEADING_SLASH_RE = /^([ \t]*)\/([^\s]*)$/
const LEADING_SLASH_ARG_RE = /^([ \t]*)\/(\S+)[ \t]([^\n]*)$/
const INLINE_DOLLAR_RE = atBoundary(/\$([a-zA-Z0-9_.:-]*)$/)
const MENTION_AT_RE = atBoundary(/@([^\s]*)$/)
// Discord includes descriptive shortcodes longer than 32 characters.
const EMOJI_COLON_RE = atBoundary(/:([a-zA-Z0-9_+-]{2,64})$/)
const ENTITY_AMP_RE = atBoundary(/&(?:(U\+[0-9a-fA-F]{1,6})|(#[xX][0-9a-fA-F]{1,6})|(#[0-9]{1,7})|([a-zA-Z][a-zA-Z0-9_-]{1,31}))$/)

function emojiQuery(text: string): string | undefined {
  const token = EMOJI_COLON_RE.exec(text)?.[1]
  return token && !/^\d+$/.test(token) ? token : undefined
}

function inCommandArguments(text: string, opts: DetectTriggerOptions): boolean {
  const token = /^[ \t]*(\S+)\s+/.exec(text)?.[1]
  if (!token)
    return false
  if (opts.knownInvocations?.includes(token))
    return true
  if (token.startsWith('$'))
    return Boolean(opts.triggerPrefixes?.includes('$') && /^\$[\p{L}_]/u.test(token))
  return /^\/[^/\s]+$/.test(token) || /^\/\S(?:[^\s:]*:\/)*[^\s:]*:[^\s/]+(?:\/(?:[^\s:]*:\/)*[^\s:]*:[^\s/]+)*$/.test(token)
}

/**
 * Detect whether the text immediately before the caret activates one of the
 * four completion triggers (`/`/`$`, `@`, `:`, `&`).
 *
 * Returns `null` for all negative cases (`https://`, `std::vector`, `foo:bar`,
 * `10:30`, `:)`, `&&`, `&mut`, `AT&T`, `?a=1&b=2`, `user@example.com`,
 * `@scope/pkg`, etc.).
 */
export function detectCompletionTrigger(
  textBeforeCaret: string,
  opts: DetectTriggerOptions,
): CompletionMatch | null {
  const enabled = new Set(opts.enabledTriggers)
  const triggerPrefixes = opts.triggerPrefixes ?? ['/']
  const isAtDocStart = opts.isAtDocStart ?? true
  const to = textBeforeCaret.length
  const endOfToken = (suffix: RegExp) => to + (suffix.exec(opts.afterCaret ?? '')?.[0].length ?? 0)

  // 1. Leading `/` skill command at start of message.
  if (enabled.has('skill') && isAtDocStart && triggerPrefixes.includes('/')) {
    const slashMatch = LEADING_SLASH_RE.exec(textBeforeCaret)
    if (slashMatch) {
      const leadingWs = slashMatch[1]!
      const query = slashMatch[2]!
      // A double slash does not start a command.
      if (!query.startsWith('/')) {
        return {
          trigger: 'skill',
          prefix: '/',
          query,
          from: leadingWs.length,
          to: endOfToken(/^[\p{L}\p{N}_./:-]*/u),
        }
      }
    }
    // The options of a setting follow its command. The check stands before `@`, which has no meaning in a setting.
    // `to` stops at the next space, so a prompt after the caret stays.
    const args = opts.settingCommands?.length && LEADING_SLASH_ARG_RE.exec(textBeforeCaret)
    if (args && opts.settingCommands?.includes(args[2]!.toLowerCase())) {
      return {
        trigger: 'skill',
        prefix: '/',
        settingCommand: args[2]!.toLowerCase(),
        query: args[3]!.trimStart(),
        from: args[1]!.length,
        to: endOfToken(/^\S*/),
      }
    }
  }

  // 2. Inline `$` skill token (only when provider's `trigger_prefixes` includes `"$"`).
  if (enabled.has('skill') && triggerPrefixes.includes('$')) {
    const dollarMatch = INLINE_DOLLAR_RE.exec(textBeforeCaret)
    if (dollarMatch) {
      const query = dollarMatch[1]!
      const from = to - 1 - query.length
      return {
        trigger: 'skill',
        prefix: '$',
        query,
        from,
        to: endOfToken(/^[a-zA-Z0-9_.:-]*/),
      }
    }
  }

  // 3. `@` structured mention (with optional `@scope:` filter).
  if (enabled.has('mention')) {
    const atMatch = MENTION_AT_RE.exec(textBeforeCaret)
    if (atMatch) {
      const rawQuery = atMatch[1]!
      const from = to - 1 - rawQuery.length
      // Reject `@scope/pkg` npm package patterns unless an explicit `@file:`/`@dir:` scope is active.
      const colonIdx = rawQuery.indexOf(':')
      let scope: string | undefined
      let query = rawQuery
      if (colonIdx > 0) {
        const maybeScope = rawQuery.slice(0, colonIdx).toLowerCase()
        if (isMentionKind(maybeScope)) {
          scope = maybeScope
          query = rawQuery.slice(colonIdx + 1)
        }
      }
      const isScopedPkg = !scope && /^[a-z0-9._-]+\/[a-z0-9._/-]*$/i.test(rawQuery)
      if (!isScopedPkg) {
        return {
          trigger: 'mention',
          prefix: '@',
          query,
          from,
          to: endOfToken(/^[\p{L}\p{N}_./:-]*/u),
          ...(scope ? { scope } : {}),
          inCommandArgs: isAtDocStart && inCommandArguments(textBeforeCaret, opts),
        }
      }
    }
  }

  // 4. `:` emoji shortcode (2+ chars, non-numeric, at boundary).
  if (enabled.has('emoji')) {
    const query = emojiQuery(textBeforeCaret)
    if (query) {
      return {
        trigger: 'emoji',
        prefix: ':',
        query,
        from: to - 1 - query.length,
        to: endOfToken(/^[a-zA-Z0-9_+-]*:?/),
      }
    }
  }

  // 5. `&` HTML5 named entity / Unicode character (2+ chars or codepoint syntax, at boundary).
  if (enabled.has('character')) {
    const ampMatch = ENTITY_AMP_RE.exec(textBeforeCaret)
    if (ampMatch) {
      const query = ampMatch[1] ?? ampMatch[2] ?? ampMatch[3] ?? ampMatch[4] ?? ''
      const from = to - 1 - query.length
      // Reject Rust `&mut`, C/JS `&&`, and URL query params (`?a=1&b=2`).
      if (query !== 'mut') {
        return {
          trigger: 'character',
          prefix: '&',
          query,
          from,
          to: endOfToken(/^[a-zA-Z0-9_-]*;?/),
        }
      }
    }
  }

  return null
}

export interface ClosingAutoReplaceMatch {
  kind: 'emoji' | 'entity'
  /** Token name without delimiters (`laugh` or `middot`). */
  token: string
  /** Exact raw literal typed by the user (`:laugh:` or `&middot;`). */
  raw: string
  from: number
  to: number
}

const CLOSING_ENTITY_RE = atBoundary(/(&([a-zA-Z][a-zA-Z0-9]{1,31});)$/)

/**
 * Detect a completed closing-delimiter shortcode right before the caret
 * (`:laugh:` or `&middot;`), enforcing word/punctuation boundaries and
 * rejecting URLs, times, Rust references, and `::` / `&&` operators.
 */
export function detectClosingAutoReplace(
  textBeforeCaret: string,
  opts: { enableEmoji: boolean, enableEntity: boolean },
): ClosingAutoReplaceMatch | null {
  const to = textBeforeCaret.length
  if (opts.enableEmoji && textBeforeCaret.endsWith(':')) {
    const token = emojiQuery(textBeforeCaret.slice(0, -1))
    if (token) {
      const from = to - token.length - 2
      return { kind: 'emoji', token: token.toLowerCase(), raw: textBeforeCaret.slice(from), from, to }
    }
  }
  if (opts.enableEntity && textBeforeCaret.endsWith(';')) {
    const m = CLOSING_ENTITY_RE.exec(textBeforeCaret)
    if (m) {
      const raw = m[1]!
      const token = m[2]!
      const from = to - raw.length
      return { kind: 'entity', token, raw, from, to }
    }
  }
  return null
}

const MARKDOWN_LINK_RE = /!?\[(?:[^\]\\]|\\.)*\]\((?:[^)\\]|\\.)*\)/g
const AUTOLINK_RE = /<(?:https?|ftp|mailto|leapmux):[^>\s]*>?/gi
const BARE_URL_SCHEME_RE = /^(?:https?:\/\/|ftp:\/\/|mailto:|leapmux:)/i

/**
 * Return true when the caret sits inside a Markdown link `[label](url)`,
 * an unclosed link destination `[label](...`, an autolink `<https://...>`,
 * or a bare URL token (`https://`, `ftp://`, `mailto:`, `leapmux:`).
 */
export function isInsideMarkdownLinkOrUrl(
  fullText: string,
  caret: number,
  lineStart = caret > 0 ? fullText.lastIndexOf('\n', caret - 1) + 1 : 0,
): boolean {
  const nextNewline = fullText.indexOf('\n', caret)
  const lineEnd = nextNewline === -1 ? fullText.length : nextNewline
  const fullLine = fullText.slice(lineStart, lineEnd)
  const col = caret - lineStart

  // 1. Caret inside a complete Markdown link `[label](url)` (either label or destination).
  MARKDOWN_LINK_RE.lastIndex = 0
  for (let m = MARKDOWN_LINK_RE.exec(fullLine); m !== null; m = MARKDOWN_LINK_RE.exec(fullLine)) {
    const start = m.index
    const end = start + m[0].length
    if (col > start && col < end)
      return true
  }

  // 2. Caret inside an unclosed Markdown link destination `[label](...`.
  const lineBeforeCaret = fullLine.slice(0, col)
  const destOpenIdx = lineBeforeCaret.lastIndexOf('](')
  if (destOpenIdx > 0) {
    const beforeDest = lineBeforeCaret.slice(0, destOpenIdx)
    const labelOpenIdx = beforeDest.lastIndexOf('[')
    const afterDest = lineBeforeCaret.slice(destOpenIdx + 2)
    if (labelOpenIdx >= 0 && !afterDest.includes(')'))
      return true
  }

  // 3. Caret inside an autolink `<https://...>` / `<mailto:...>`.
  AUTOLINK_RE.lastIndex = 0
  for (let m = AUTOLINK_RE.exec(fullLine); m !== null; m = AUTOLINK_RE.exec(fullLine)) {
    const start = m.index
    const end = start + m[0].length
    if (col > start && col <= end)
      return true
  }

  // 4. Caret inside a bare URL token (`https://...`, `leapmux:...`, etc.).
  let tokenStart = col
  while (tokenStart > 0 && !/\s/.test(fullLine[tokenStart - 1]!))
    tokenStart--
  let tokenEnd = col
  while (tokenEnd < fullLine.length && !/\s/.test(fullLine[tokenEnd]!))
    tokenEnd++
  const token = fullLine.slice(tokenStart, tokenEnd).replace(/^[([{"'<]+/, '')
  if (BARE_URL_SCHEME_RE.test(token))
    return true

  return false
}
