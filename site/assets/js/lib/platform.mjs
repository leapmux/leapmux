// The platform of a visitor, for the download buttons of the site.
//
// scripts/site-platform.test.mjs tests this module with real user agent
// strings. assets/js/platform-attribute.js is its one consumer in the browser.

/** Every value that detectPlatform returns. */
export const PLATFORMS = ['macos', 'windows', 'linux', 'ios', 'android', 'unknown'];

/**
 * Detect the platform from the values that a browser reports.
 *
 * The order of the checks matters, because user agent strings quote other
 * platforms. An iPhone says "like Mac OS X", and Android says "Linux". A check
 * for "mac" or "linux" alone therefore offers a phone a desktop installer.
 *
 * `hints` takes the fields of `navigator`:
 * - `userAgentDataPlatform`: `navigator.userAgentData.platform`, when the browser has it
 * - `userAgent`: `navigator.userAgent`
 * - `platform`: `navigator.platform`
 * - `maxTouchPoints`: `navigator.maxTouchPoints`
 */
export function detectPlatform(hints = {}) {
  const dataPlatform = String(hints.userAgentDataPlatform ?? '').toLowerCase();
  const userAgent = String(hints.userAgent ?? '').toLowerCase();
  const platform = String(hints.platform ?? '').toLowerCase();
  const touchPoints = Number(hints.maxTouchPoints ?? 0);

  if (dataPlatform === 'android' || userAgent.includes('android')) return 'android';
  if (dataPlatform === 'ios' || /iphone|ipad|ipod/.test(userAgent) || /iphone|ipad|ipod/.test(platform)) {
    return 'ios';
  }
  // An iPad asks for the desktop site by default, and then reports a Mac. A
  // real Mac has no touch screen, so more than one touch point shows the iPad.
  const reportsMac = dataPlatform === 'macos' || userAgent.includes('macintosh') || platform.startsWith('mac');
  if (reportsMac) return touchPoints > 1 ? 'ios' : 'macos';
  // Chrome OS reports "Linux" in some fields. It cannot run a desktop build
  // without extra setup, so it gets the general download page.
  if (dataPlatform === 'chrome os' || dataPlatform === 'chromeos' || userAgent.includes('cros ')) {
    return 'unknown';
  }
  if (dataPlatform === 'windows' || userAgent.includes('windows') || platform.startsWith('win')) {
    return 'windows';
  }
  if (dataPlatform === 'linux' || userAgent.includes('linux') || userAgent.includes('x11') || platform.startsWith('linux')) {
    return 'linux';
  }
  return 'unknown';
}

/** Read the detection hints from a `navigator` object. */
export function navigatorHints(nav) {
  return {
    userAgentDataPlatform: nav?.userAgentData?.platform ?? '',
    userAgent: nav?.userAgent ?? '',
    platform: nav?.platform ?? '',
    maxTouchPoints: nav?.maxTouchPoints ?? 0,
  };
}
