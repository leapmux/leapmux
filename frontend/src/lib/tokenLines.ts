import { recordSyntaxStyle, syntaxStyleDecl } from './syntaxStyleClass'

/**
 * Pure, Solid-free token projection, merging, and wire interning shared by
 * Web Workers (`markdownWorker.ts`, `highlightWorker.ts`) and the main thread
 * (`tokenCache.ts`, `renderAnsi.ts`).
 */

/**
 * Renderable token: only the fields TokenizedCode and the composer code
 * highlighter actually use. The syntax style itself lives in a shared CSS class
 * (see syntaxStyleClass): `className` is minted at the projection boundary
 * (`toCachedTokens` / `expandInternedTokenLines`), so consumers stamp a ~14-char
 * class attribute instead of a ~50-byte inline style — and thousands of
 * same-styled spans share ONE computed style instead of each holding a
 * private inline declaration.
 */
export interface CachedToken {
  content: string
  /** Shared style class from recordSyntaxStyle; absent for unstyled tokens. */
  className?: string
}

/** The raw highlighter token fields the projection/merge helpers read. */
export interface RawToken {
  content: string
  htmlStyle?: string | Record<string, string>
}

/**
 * Project `@pierre/highlights` `codeToTokens(...).tokens` into the renderable
 * `CachedToken[][]` shape, minting one shared style class per distinct
 * `htmlStyle` (and injecting its CSS rule when a document is available).
 */
export function toCachedTokens(lines: ReadonlyArray<ReadonlyArray<RawToken>>): CachedToken[][] {
  return lines.map(line => line.map((t): CachedToken => {
    const className = t.htmlStyle === undefined
      ? undefined
      : recordSyntaxStyle(syntaxStyleDecl(t.htmlStyle))
    return className === undefined
      ? { content: t.content }
      : { content: t.content, className }
  }))
}

const RE_WHITESPACE_ONLY = /^\s+$/

/** The declaration renders visibly even on whitespace (background bar). */
function hasVisibleBackground(decl: string): boolean {
  return decl.includes('background-color') || decl.includes('-bg:')
}

/** The declaration draws through/under the glyph box (underline/line-through). */
function hasTextDecoration(decl: string): boolean {
  return decl.includes('text-decoration')
}

/**
 * Shrink a line's token count without changing its rendered output:
 *
 * 1. Merge whitespace-only tokens into the FOLLOWING token (whitespace renders
 *    identically under any foreground color). Skipped when the whitespace's own
 *    style paints a background (an ANSI color bar is visible ink) or either
 *    side carries a text-decoration (a merged underline would extend under the
 *    spaces), and when the receiving token paints a background (its bar must
 *    not grow leftward over the spaces).
 * 2. Merge adjacent tokens whose declarations are identical, skipping
 *    text-decorated runs.
 *
 * Concatenation is preserved: the merged line's total content equals the
 * original's.
 */
export function mergeLineTokens(lines: ReadonlyArray<ReadonlyArray<RawToken>>): RawToken[][] {
  return lines.map((line) => {
    const decls = line.map(t => t.htmlStyle === undefined
      ? ''
      : syntaxStyleDecl(t.htmlStyle))

    // Pass 1: fold whitespace-only runs into the next token.
    const wsMerged: RawToken[] = []
    const wsDecls: string[] = []
    let carry = ''
    for (let i = 0; i < line.length; i++) {
      const token = line[i]
      const decl = decls[i]
      if (token === undefined || decl === undefined)
        continue
      const wsMergeable = RE_WHITESPACE_ONLY.test(token.content)
        && !hasVisibleBackground(decl) && !hasTextDecoration(decl)
      if (wsMergeable && i + 1 < line.length) {
        carry += token.content
        continue
      }
      if (carry !== '') {
        if (!hasVisibleBackground(decl) && !hasTextDecoration(decl)) {
          wsMerged.push({ ...token, content: carry + token.content })
          wsDecls.push(decl)
        }
        else {
          wsMerged.push({ content: carry }, token)
          wsDecls.push('', decl)
        }
        carry = ''
        continue
      }
      wsMerged.push(token)
      wsDecls.push(decl)
    }

    // Pass 2: concatenate adjacent same-declaration tokens.
    const merged: RawToken[] = []
    const mergedDecls: string[] = []
    for (let i = 0; i < wsMerged.length; i++) {
      const token = wsMerged[i]
      const decl = wsDecls[i]
      if (token === undefined || decl === undefined)
        continue
      const prevDecl = mergedDecls.length > 0
        ? mergedDecls[mergedDecls.length - 1]
        : undefined
      if (prevDecl === decl && !hasTextDecoration(decl)) {
        const prev = merged[merged.length - 1]
        if (prev !== undefined) {
          merged[merged.length - 1] = { ...prev, content: prev.content + token.content }
          continue
        }
      }
      merged.push(token)
      mergedDecls.push(decl)
    }
    return merged
  })
}

/**
 * Compact wire shape for tokenized lines crossing the worker boundary: the
 * distinct `htmlStyle` values are INTERNED into one `styles` table and each token
 * carries only its table index. A large body repeats a handful of dual-theme
 * style objects across thousands of tokens, so structured-cloning one small
 * object per DISTINCT style (instead of one per token) shrinks the per-message
 * copy. Expansion mints one shared style CLASS per table entry (syntaxStyleClass),
 * so the token cache retains only a class-name string per distinct style.
 *
 * Encode (worker) and decode (client) live side by side here so the index
 * convention cannot drift between the two threads. The persisted token
 * artifacts (`highlightWorkerClient`) store this same shape: it carries the
 * full declarations, which a later session needs to re-mint the classes.
 */
export interface InternedTokenLines {
  /** Distinct `htmlStyle` values indexed from `lines`. */
  styles: Array<string | Record<string, string>>
  /** Lines of `[styleIndex, content]` tokens; index -1 = unstyled. */
  lines: Array<Array<[number, string]>>
}

const internKeyCache = new WeakMap<Record<string, string>, string>()

function internStyleKey(style: string | Record<string, string>): string {
  if (typeof style === 'string')
    return `s:${style}`
  let key = internKeyCache.get(style)
  if (key === undefined) {
    key = `o:${JSON.stringify(style)}`
    internKeyCache.set(style, key)
  }
  return key
}

/** Worker-side encode: intern each token's `htmlStyle` into the styles table. */
export function internTokenLines(lines: ReadonlyArray<ReadonlyArray<RawToken>>): InternedTokenLines {
  const styles: Array<string | Record<string, string>> = []
  const indexByKey = new Map<string, number>()
  const internedLines = lines.map(line => line.map((t): [number, string] => {
    const s = t.htmlStyle
    if (s === undefined)
      return [-1, t.content]
    const key = internStyleKey(s)
    let index = indexByKey.get(key)
    if (index === undefined) {
      index = styles.length
      styles.push(s)
      indexByKey.set(key, index)
    }
    return [index, t.content]
  }))
  return { styles, lines: internedLines }
}

/**
 * Client-side decode to the `CachedToken[][]` every consumer renders: each
 * styles-table entry mints its shared class ONCE (registering the CSS rule),
 * and every token with that style shares the same class-name string.
 */
export function expandInternedTokenLines(interned: InternedTokenLines): CachedToken[][] {
  const classNames = interned.styles.map(s => recordSyntaxStyle(syntaxStyleDecl(s)))
  return interned.lines.map(line => line.map(([styleIndex, content]): CachedToken => {
    const className = styleIndex < 0
      ? undefined
      : classNames[styleIndex]
    return className === undefined
      ? { content }
      : { content, className }
  }))
}
