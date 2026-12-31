import type { Locator, Page } from '@playwright/test'
import { requireBox, snap } from '../sitePageHelpers'
import { captureInBothThemes, captureSnapshot } from './captureThemes'

/** Capture a rendered Part B component screenshot for visual inspection against the plan mockups. */
export function capturePartB(component: Locator, name: string) {
  return captureSnapshot('LEAPMUX_PARTB_SHOTS', component, name)
}

export function captureBrowserProfilesMedia(page: Page, component: Locator) {
  return captureInBothThemes(page, 'LEAPMUX_PHASE3_SITE_MEDIA', async theme =>
    snap(page, 'browser-profiles', theme, await requireBox(component, 'Part B component'), {}))
}

export function captureAutomationWebhookMedia(page: Page, component: Locator) {
  return captureInBothThemes(page, 'LEAPMUX_PHASE3_SITE_MEDIA', async theme =>
    snap(page, 'automation-webhook', theme, await requireBox(component, 'Part B component'), {}))
}

export function capturePreferencesNotificationsMedia(page: Page, component: Locator) {
  return captureInBothThemes(page, 'LEAPMUX_PHASE3_SITE_MEDIA', async theme =>
    snap(page, 'preferences-notifications', theme, await requireBox(component, 'Part B component'), {}))
}
