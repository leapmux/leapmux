import type { Page } from '@playwright/test'

// The Desktop Chrome preset can report Windows on a macOS runner. LeapMux
// chooses its history bindings from the user agent of the page.
export async function historyKeys(page: Page) {
  const mac = await page.evaluate(() => /Mac|iPod|iPhone|iPad/.test(navigator.userAgent))
  return mac
    ? { backKey: 'Meta+BracketLeft', forwardKey: 'Meta+BracketRight' }
    : { backKey: 'Alt+ArrowLeft', forwardKey: 'Alt+ArrowRight' }
}
