import type { Platform } from './types'

const MAC_RE = /Mac|iPod|iPhone|iPad/
const WIN_RE = /Windows/

let cachedPlatform: Platform | undefined

export function getPlatform(): Platform {
  if (cachedPlatform)
    return cachedPlatform

  const ua = typeof navigator !== 'undefined'
    ? navigator.userAgent
    : ''
  if (MAC_RE.test(ua)) {
    cachedPlatform = 'mac'
  }
  else if (WIN_RE.test(ua)) {
    cachedPlatform = 'windows'
  }
  else {
    cachedPlatform = 'linux'
  }
  return cachedPlatform
}

export function isMac(): boolean {
  return getPlatform() === 'mac'
}

const FIREFOX_RE = /Firefox\//i
const SEAMONKEY_RE = /Seamonkey\//i

export function isFirefoxUserAgent(ua: string): boolean {
  return FIREFOX_RE.test(ua) && !SEAMONKEY_RE.test(ua)
}

export function isFirefox(): boolean {
  const ua = typeof navigator !== 'undefined'
    ? navigator.userAgent
    : ''
  return isFirefoxUserAgent(ua)
}
