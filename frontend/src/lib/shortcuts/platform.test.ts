import { describe, expect, it } from 'vitest'
import { isFirefoxUserAgent } from './platform'

describe('isFirefoxUserAgent', () => {
  it('returns true for desktop and mobile Firefox user agents', () => {
    expect(isFirefoxUserAgent('Mozilla/5.0 (X11; Linux x86_64; rv:132.0) Gecko/20100101 Firefox/132.0')).toBe(true)
    expect(isFirefoxUserAgent('Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:128.0) Gecko/20100101 Firefox/128.0')).toBe(true)
    expect(isFirefoxUserAgent('Mozilla/5.0 (Android 14; Mobile; rv:131.0) Gecko/131.0 Firefox/131.0')).toBe(true)
  })

  it('returns false for Seamonkey, Chromium, Safari, and empty strings', () => {
    expect(isFirefoxUserAgent('Mozilla/5.0 (X11; Linux x86_64; rv:91.0) Gecko/20100101 Firefox/91.0 SeaMonkey/2.53.19')).toBe(false)
    expect(isFirefoxUserAgent('Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36')).toBe(false)
    expect(isFirefoxUserAgent('Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15')).toBe(false)
    expect(isFirefoxUserAgent('')).toBe(false)
  })
})
