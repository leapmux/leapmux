import type { Lang } from '@pierre/highlights/core'
import { isSupportedLanguage } from '@pierre/highlights/core'

const NON_BUNDLED = new Set([
  '',
  'ansi',
  'plain',
  'plaintext',
  'text',
  'txt',
])

/**
 * Resolve a language ID or alias to a `@pierre/highlights` built-in language,
 * or `undefined` for plain text, ANSI, prototype keys, or unsupported names.
 *
 * Imports only `@pierre/highlights/core` (zero WASM) so main-thread callers
 * such as the Milkdown composer can resolve language names without bundling
 * any lexer engine.
 */
export function resolveBundledLang(lang: string): Lang | undefined {
  const key = lang.trim().toLowerCase()
  if (NON_BUNDLED.has(key) || key in Object.prototype)
    return undefined
  return isSupportedLanguage(key)
    ? (key as Lang)
    : undefined
}
