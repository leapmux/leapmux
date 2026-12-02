import { fnv1a32Hex } from './stringDigest'

// ---------------------------------------------------------------------------
// Shared classes for syntax token styles
//
// Highlighted bodies repeat a handful of distinct dual-theme style
// declarations (`--hls-light:#24292E;--hls-dark:#E1E4E8`, ...) across
// thousands of token <span>s. Minting one class per distinct declaration
// avoids inline style duplication and lets the browser share computed styles.
//
// Class names are derived purely from the declaration text (hash + length),
// so any thread (markdown worker, highlight worker client, main-thread ANSI)
// mints the same name without coordination. Declarations reach the main thread
// directly or as a `{ className: declaration }` delta dictionary, and
// `ensureSyntaxStyleRules` appends each rule once into a dedicated <style>.
// ---------------------------------------------------------------------------

const styleDeclCache = new WeakMap<Record<string, string>, string>()

/**
 * Canonical declaration text for a token's `htmlStyle` (`key:value;key:value`).
 * Returns `''` for an unstyled token (no class needed).
 *
 * `@pierre/highlights` interns `htmlStyle` objects by scope/style identity, so
 * memoizing object serialization in a `WeakMap` cuts per-block serialization
 * from O(tokens) to O(distinct styles).
 */
export function syntaxStyleDecl(style: string | Record<string, string>): string {
  if (typeof style === 'string')
    return style
  let decl = styleDeclCache.get(style)
  if (decl === undefined) {
    decl = Object.entries(style).map(([key, value]) => `${key}:${value}`).join(';')
    styleDeclCache.set(style, decl)
  }
  return decl
}

/**
 * The deterministic class name for a declaration. Folding in the declaration
 * length prevents collisions across declarations of different lengths.
 */
export function syntaxStyleClassName(decl: string): string {
  return `hl-${fnv1a32Hex(decl)}-${decl.length.toString(36)}`
}

/** Every name that `syntaxStyleClassName` can return, and nothing else. */
const RE_SYNTAX_STYLE_CLASS_NAME = /^hl-[0-9a-f]{8}-[0-9a-z]+$/

/** Whether `name` has the form of a token-style class (see `syntaxStyleClassName`). */
export function isSyntaxStyleClassName(name: string): boolean {
  return RE_SYNTAX_STYLE_CLASS_NAME.test(name)
}

/** `className -> declaration`, everything recorded in this thread. */
const declByClassName = new Map<string, string>()

/** Subset of `declByClassName` not yet shipped to another thread. */
const unshippedByClassName = new Map<string, string>()

/**
 * `className -> declaration` of each rule injected into this thread's document,
 * whether recorded locally or shipped from a worker.
 */
const injectedDeclByClassName = new Map<string, string>()
let styleEl: HTMLStyleElement | null = null

function ensureStyleEl(): HTMLStyleElement | null {
  if (typeof document === 'undefined')
    return null
  if (!styleEl) {
    styleEl = document.createElement('style')
    styleEl.setAttribute('data-syntax-style-classes', '')
    document.head.appendChild(styleEl)
  }
  return styleEl
}

/**
 * Append one `.class{decl}` rule via CSSOM `insertRule` (O(1), avoiding
 * quadratic `textContent +=` sheet reparsing). Guards `insertRule` so an
 * unparsable declaration is dropped silently instead of throwing.
 */
function insertStyleRule(el: HTMLStyleElement, className: string, decl: string): void {
  const sheet = el.sheet
  if (!sheet)
    return
  try {
    sheet.insertRule(`.${className}{${decl}}`, sheet.cssRules.length)
  }
  catch {
    // Unparsable declaration — drop cleanly so rendering continues.
  }
}

function injectRule(className: string, decl: string): void {
  if (injectedDeclByClassName.has(className))
    return
  const el = ensureStyleEl()
  if (!el)
    return
  injectedDeclByClassName.set(className, decl)
  insertStyleRule(el, className, decl)
}

/**
 * Record a declaration and return its class name, injecting the CSS rule when
 * a document is available. Idempotent; `''` records nothing and returns
 * `undefined`.
 */
export function recordSyntaxStyle(decl: string): string | undefined {
  if (decl === '')
    return undefined
  const className = syntaxStyleClassName(decl)
  const existing = declByClassName.get(className)
  if (existing === undefined) {
    declByClassName.set(className, decl)
    unshippedByClassName.set(className, decl)
    injectRule(className, decl)
  }
  else if (import.meta.env.DEV && existing !== decl) {
    console.warn(`[syntaxStyleClass] class collision: ${className} maps to both "${existing}" and "${decl}"`)
  }
  return className
}

/**
 * Inject rules for a worker-shipped `{ className: declaration }` dictionary.
 * Idempotent per class; appends each new rule in O(1) via `insertRule`.
 */
export function ensureSyntaxStyleRules(styles: Record<string, string>): void {
  const el = ensureStyleEl()
  if (!el)
    return
  for (const [className, decl] of Object.entries(styles)) {
    if (injectedDeclByClassName.has(className))
      continue
    injectedDeclByClassName.set(className, decl)
    insertStyleRule(el, className, decl)
  }
}

const RE_CLASS_ATTRIBUTE = /\sclass="([^"]*)"/g

/**
 * Return the declaration for every `hl-*` token-style class used in `html`, or
 * `undefined` if any used class lacks a known declaration in this thread.
 */
export function syntaxStylesUsedBy(html: string): Record<string, string> | undefined {
  const styles: Record<string, string> = {}
  for (const [, classList = ''] of html.matchAll(RE_CLASS_ATTRIBUTE)) {
    for (const className of classList.split(/\s+/)) {
      if (!isSyntaxStyleClassName(className) || Object.hasOwn(styles, className))
        continue
      const decl = injectedDeclByClassName.get(className) ?? declByClassName.get(className)
      if (decl === undefined)
        return undefined
      styles[className] = decl
    }
  }
  return styles
}

/** Test hook: snapshot of every declaration recorded in this thread, keyed by class name. */
export function _collectSyntaxStylesForTest(): Record<string, string> {
  return Object.fromEntries(declByClassName)
}

/**
 * Declarations recorded since the last call, keyed by class name. Clears the
 * pending set so each declaration ships across the worker boundary once.
 */
export function collectNewSyntaxStyles(): Record<string, string> {
  const styles = Object.fromEntries(unshippedByClassName)
  unshippedByClassName.clear()
  return styles
}

/** Test hook: clear every recorded declaration and injected rule. */
export function _resetSyntaxStyleClassesForTest(): void {
  declByClassName.clear()
  unshippedByClassName.clear()
  injectedDeclByClassName.clear()
  styleEl?.remove()
  styleEl = null
}
