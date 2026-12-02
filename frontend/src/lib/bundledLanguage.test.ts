import { describe, expect, it } from 'vitest'
import { resolveBundledLang } from './bundledLanguage'

describe('resolveBundledLang', () => {
  it('resolves canonical built-in language IDs', () => {
    expect(resolveBundledLang('typescript')).toBe('typescript')
    expect(resolveBundledLang('ruby')).toBe('ruby')
  })

  it('resolves supported language aliases directly', () => {
    expect(resolveBundledLang('ts')).toBe('ts')
    expect(resolveBundledLang('c++')).toBe('c++')
  })

  it('returns undefined for empty, plain, ansi, and unknown languages', () => {
    expect(resolveBundledLang('')).toBeUndefined()
    expect(resolveBundledLang('plain')).toBeUndefined()
    expect(resolveBundledLang('plaintext')).toBeUndefined()
    expect(resolveBundledLang('text')).toBeUndefined()
    expect(resolveBundledLang('txt')).toBeUndefined()
    expect(resolveBundledLang('ansi')).toBeUndefined()
    expect(resolveBundledLang('definitely-not-a-language')).toBeUndefined()
  })

  it('rejects Object.prototype keys', () => {
    for (const key of [
      'constructor',
      '__proto__',
      'toString',
      'valueOf',
      'hasOwnProperty',
      'isPrototypeOf',
    ]) {
      expect(resolveBundledLang(key), key).toBeUndefined()
    }
  })

  it('resolves mixed-case IDs case-insensitively', () => {
    expect(resolveBundledLang('TypeScript')).toBe('typescript')
    expect(resolveBundledLang('JSON')).toBe('json')
    expect(resolveBundledLang('TS')).toBe('ts')
  })
})
