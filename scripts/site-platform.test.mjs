// Tests the platform detection of the site's download buttons
// (site/assets/js/lib/platform.mjs) with user agent strings of real browsers.

import { describe, expect, it } from 'bun:test'
import { detectPlatform, navigatorHints, PLATFORMS } from '../site/assets/js/lib/platform.mjs'

const UA = {
  macChrome: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0.0.0 Safari/537.36',
  macSafari: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.5 Safari/605.1.15',
  macFirefox: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:140.0) Gecko/20100101 Firefox/140.0',
  windowsChrome: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0.0.0 Safari/537.36',
  windowsFirefox: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:140.0) Gecko/20100101 Firefox/140.0',
  linuxChrome: 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0.0.0 Safari/537.36',
  linuxFirefox: 'Mozilla/5.0 (X11; Ubuntu; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0',
  iphone: 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.5 Mobile/15E148 Safari/604.1',
  ipadMobileSite: 'Mozilla/5.0 (iPad; CPU OS 18_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.5 Mobile/15E148 Safari/604.1',
  androidChrome: 'Mozilla/5.0 (Linux; Android 16; Pixel 10) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0.0.0 Mobile Safari/537.36',
  androidFirefox: 'Mozilla/5.0 (Android 16; Mobile; rv:140.0) Gecko/140.0 Firefox/140.0',
  chromeOS: 'Mozilla/5.0 (X11; CrOS x86_64 14541.0.0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0.0.0 Safari/537.36',
}

describe('detectPlatform', () => {
  it('detects each desktop platform from its user agent', () => {
    for (const [name, expected] of [
      ['macChrome', 'macos'],
      ['macSafari', 'macos'],
      ['macFirefox', 'macos'],
      ['windowsChrome', 'windows'],
      ['windowsFirefox', 'windows'],
      ['linuxChrome', 'linux'],
      ['linuxFirefox', 'linux'],
    ])
      expect(detectPlatform({ userAgent: UA[name] }), name).toBe(expected)
  })

  it('never offers a phone a desktop platform, although its user agent quotes one', () => {
    // An iPhone says "like Mac OS X", and Android says "Linux".
    expect(detectPlatform({ userAgent: UA.iphone, platform: 'iPhone', maxTouchPoints: 5 })).toBe('ios')
    expect(detectPlatform({ userAgent: UA.ipadMobileSite, platform: 'iPad', maxTouchPoints: 5 })).toBe('ios')
    expect(detectPlatform({ userAgent: UA.androidChrome, platform: 'Linux armv81', maxTouchPoints: 5 })).toBe('android')
    expect(detectPlatform({ userAgent: UA.androidFirefox, platform: 'Linux aarch64', maxTouchPoints: 5 })).toBe('android')
    expect(detectPlatform({ userAgentDataPlatform: 'Android', userAgent: UA.linuxChrome })).toBe('android')
  })

  it('detects an iPad that asks for the desktop site by its touch screen', () => {
    // iPadOS Safari sends the user agent of a Mac by default.
    expect(detectPlatform({ userAgent: UA.macSafari, platform: 'MacIntel', maxTouchPoints: 5 })).toBe('ios')
    // A Mac reports no touch point, and a browser that hides the count reports 0.
    for (const maxTouchPoints of [0, 1, undefined])
      expect(detectPlatform({ userAgent: UA.macSafari, platform: 'MacIntel', maxTouchPoints }), String(maxTouchPoints)).toBe('macos')
  })

  it('sends Chrome OS to the general download page', () => {
    expect(detectPlatform({ userAgent: UA.chromeOS, platform: 'Linux x86_64' })).toBe('unknown')
    expect(detectPlatform({ userAgentDataPlatform: 'Chrome OS', userAgent: UA.linuxChrome })).toBe('unknown')
  })

  it('reads the platform of the user agent data when the user agent says little', () => {
    expect(detectPlatform({ userAgentDataPlatform: 'macOS' })).toBe('macos')
    expect(detectPlatform({ userAgentDataPlatform: 'Windows' })).toBe('windows')
    expect(detectPlatform({ userAgentDataPlatform: 'Linux' })).toBe('linux')
    expect(detectPlatform({ platform: 'Win32' })).toBe('windows')
    expect(detectPlatform({ platform: 'Linux x86_64' })).toBe('linux')
  })

  it('returns unknown for empty, absent, and unfamiliar hints', () => {
    expect(detectPlatform()).toBe('unknown')
    expect(detectPlatform({})).toBe('unknown')
    expect(detectPlatform({ userAgent: '', platform: '', userAgentDataPlatform: '' })).toBe('unknown')
    expect(detectPlatform({
      userAgent: null,
      platform: null,
      userAgentDataPlatform: null,
      maxTouchPoints: null,
    })).toBe('unknown')
    expect(detectPlatform({ userAgent: 'curl/8.23.0' })).toBe('unknown')
    expect(detectPlatform({ userAgent: 'Mozilla/5.0 (PlayStation; PlayStation 5/2.26) AppleWebKit/605.1.15' })).toBe('unknown')
  })

  it('returns only a listed platform', () => {
    for (const userAgent of Object.values(UA))
      expect(PLATFORMS).toContain(detectPlatform({ userAgent }))
  })
})

describe('navigatorHints', () => {
  it('reads the four fields of a navigator object', () => {
    expect(navigatorHints({
      userAgentData: { platform: 'macOS' },
      userAgent: UA.macChrome,
      platform: 'MacIntel',
      maxTouchPoints: 0,
    })).toEqual({
      userAgentDataPlatform: 'macOS',
      userAgent: UA.macChrome,
      platform: 'MacIntel',
      maxTouchPoints: 0,
    })
  })

  it('tolerates a navigator without user agent data, and no navigator at all', () => {
    expect(navigatorHints({ userAgent: UA.macSafari, platform: 'MacIntel' })).toEqual({
      userAgentDataPlatform: '',
      userAgent: UA.macSafari,
      platform: 'MacIntel',
      maxTouchPoints: 0,
    })
    expect(navigatorHints(undefined)).toEqual({
      userAgentDataPlatform: '',
      userAgent: '',
      platform: '',
      maxTouchPoints: 0,
    })
    expect(detectPlatform(navigatorHints(undefined))).toBe('unknown')
  })
})
