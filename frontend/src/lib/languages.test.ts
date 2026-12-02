import { isSupportedLanguage } from '@pierre/highlights/core'
import { describe, expect, it } from 'vitest'
import { resolveBundledLang } from './bundledLanguage'
import { LANGUAGES } from './languages'

describe('language option list (LANGUAGES)', () => {
  it('lists Plain Text first followed by all 190 built-in languages', () => {
    expect(LANGUAGES[0]).toEqual({ id: 'plaintext', label: 'Plain Text' })
    expect(LANGUAGES.length).toBeGreaterThanOrEqual(191)
  })

  it('contains unique IDs and non-empty labels including common languages', () => {
    const ids = new Set(LANGUAGES.map(l => l.id))
    expect(ids.size).toBe(LANGUAGES.length)
    for (const id of [
      'typescript',
      'python',
      'ruby',
      'go',
      'rust',
      'swift',
    ]) {
      expect(ids.has(id), id).toBe(true)
    }
    expect(LANGUAGES.every(l => l.label.length > 0)).toBe(true)
  })

  it('validates every non-plaintext ID with isSupportedLanguage and resolveBundledLang', () => {
    for (const lang of LANGUAGES) {
      if (lang.id === 'plaintext')
        continue
      expect(isSupportedLanguage(lang.id), lang.id).toBe(true)
      expect(resolveBundledLang(lang.id), lang.id).toBeDefined()
    }
  })

  it('is sorted alphabetically by label after Plain Text', () => {
    const labels = LANGUAGES.slice(1).map(l => l.label)
    const sorted = [...labels].sort((a, b) => a.localeCompare(b))
    expect(labels).toEqual(sorted)
  })
})
