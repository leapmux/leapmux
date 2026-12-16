import { customAlphabet } from 'nanoid'

const ID_ALPHABET = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789'
const nanoid48 = customAlphabet(ID_ALPHABET, 48)

/**
 * Mints a 48-character alphanumeric identifier matching Go `util/id.Generate()`
 * and `id.IsGenerated`.
 */
export function generateId(): string {
  return nanoid48()
}

/**
 * Bytewise (UTF-16 code-unit) string comparison matching Go string ordering for
 * ASCII identifiers and LexoRank keys.
 */
export function cmpStr(a: string, b: string): number {
  return a < b
    ? -1
    : a > b
      ? 1
      : 0
}
