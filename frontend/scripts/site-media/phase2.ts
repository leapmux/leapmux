import type { Locator, Page } from '@playwright/test'
import type { ClipRect } from '../sitePageHelpers'
import { mkdir } from 'node:fs/promises'
import { join } from 'node:path'
import process from 'node:process'
import { requireBox, setSiteMediaSnapFilter, snap } from '../sitePageHelpers'

/** Capture the rendered component for the design check. */
export async function capturePhase2(component: Locator, name: string) {
  const shots = process.env.LEAPMUX_PARTA_SHOTS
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
  const names = process.env.LEAPMUX_PHASE2_SITE_MEDIA
  if (!names)
    return
  setSiteMediaSnapFilter(new Set(names.split(',')))
  try {
    for (const theme of ['light', 'dark'] as const) {
      await page.emulateMedia({ colorScheme: theme })
      await capture(theme, await requireBox(component, 'Part A component'))
    }
  }
  finally {
    await page.emulateMedia({ colorScheme: 'light' })
    setSiteMediaSnapFilter(null)
  }
}

export function captureSideQuestionMedia(page: Page, component: Locator) {
  return captureInBothThemes(page, component, (theme, rect) => snap(page, 'side-question', theme, rect, {}))
}

export function captureFailoverMedia(page: Page, component: Locator) {
  return captureInBothThemes(page, component, (theme, rect) => snap(page, 'agent-failover', theme, rect, {}))
}

export function captureOverviewMedia(page: Page, component: Locator) {
  return captureInBothThemes(page, component, (theme, rect) => snap(page, 'workspace-overview', theme, rect, {}))
}
