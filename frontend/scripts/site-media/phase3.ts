import type { Locator, Page } from '@playwright/test'
import type { ClipRect } from '../sitePageHelpers'
import { mkdir } from 'node:fs/promises'
import { join } from 'node:path'
import process from 'node:process'
import { requireBox, setSiteMediaSnapFilter, snap } from '../sitePageHelpers'

/** Capture a rendered Part B component screenshot for visual inspection against the plan mockups. */
export async function capturePartB(component: Locator, name: string) {
  const shots = process.env.LEAPMUX_PARTB_SHOTS
  if (!shots)
    return
  await mkdir(shots, { recursive: true })
  await component.screenshot({ path: join(shots, `${name}.png`), animations: 'disabled' })
}

async function captureInBothThemes(
  page: Page,
  component: Locator,
  capture: (theme: 'light' | 'dark', rect: ClipRect) => Promise<void>,
) {
  const names = process.env.LEAPMUX_PHASE3_SITE_MEDIA
  if (!names)
    return
  setSiteMediaSnapFilter(new Set(names.split(',')))
  try {
    for (const theme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme: theme })
      await capture(theme, await requireBox(component, 'Part B component'))
    }
  }
  finally {
    await page.emulateMedia({ colorScheme: 'light' })
    setSiteMediaSnapFilter(null)
  }
}

export function captureBrowserProfilesMedia(page: Page, component: Locator) {
  return captureInBothThemes(page, component, (theme, rect) => snap(page, 'browser-profiles', theme, rect, {}))
}

export function captureAutomationWebhookMedia(page: Page, component: Locator) {
  return captureInBothThemes(page, component, (theme, rect) => snap(page, 'automation-webhook', theme, rect, {}))
}

export function capturePreferencesNotificationsMedia(page: Page, component: Locator) {
  return captureInBothThemes(page, component, (theme, rect) => snap(page, 'preferences-notifications', theme, rect, {}))
}
