import type { Locator, Page } from '@playwright/test'
import { captureInBothThemes, captureSnapshot } from './captureThemes'

/** Capture a rendered Part B component screenshot for visual inspection against the plan mockups. */
export function capturePartB(component: Locator, name: string) {
  return captureSnapshot('LEAPMUX_PARTB_SHOTS', component, name)
}

export function captureBrowserProfilesMedia(page: Page, component: Locator) {
  return captureInBothThemes(page, component, 'LEAPMUX_PHASE3_SITE_MEDIA', 'Part B component', 'browser-profiles')
}

export function captureAutomationWebhookMedia(page: Page, component: Locator) {
  return captureInBothThemes(page, component, 'LEAPMUX_PHASE3_SITE_MEDIA', 'Part B component', 'automation-webhook')
}

export function capturePreferencesNotificationsMedia(page: Page, component: Locator) {
  return captureInBothThemes(page, component, 'LEAPMUX_PHASE3_SITE_MEDIA', 'Part B component', 'preferences-notifications')
}
