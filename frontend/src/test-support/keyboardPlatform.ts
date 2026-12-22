import type { Platform } from '~/lib/shortcuts/types'

/** What a browser reports in `navigator` on each platform, as far as the shortcut code reads it. */
const NAVIGATOR: Record<Platform, { platform: string, userAgent: string }> = {
  mac: {
    platform: 'MacIntel',
    userAgent: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36',
  },
  windows: {
    platform: 'Win32',
    userAgent: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36',
  },
  linux: {
    platform: 'Linux x86_64',
    userAgent: 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36',
  },
}

/**
 * Make `navigator` report `platform` for the whole test file.
 *
 * Call it from `vi.hoisted`, before any import runs: tinykeys reads
 * `navigator.platform` once, when it loads, and `~/lib/shortcuts/platform`
 * caches its first answer. The test runner loads tinykeys outside its own
 * module graph, so `vi.resetModules()` cannot load it again for a second
 * platform. One test file therefore tests one platform.
 */
export function stubKeyboardPlatform(platform: Platform): void {
  for (const [name, value] of Object.entries(NAVIGATOR[platform]))
    Object.defineProperty(navigator, name, { value, configurable: true })
}
