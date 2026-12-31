import type { Locator, Page } from '@playwright/test'
import { requireBox, snap } from '../sitePageHelpers'
import { captureInBothThemes, captureSnapshot } from './captureThemes'

/** Capture the rendered component for the design check. */
export function capturePhase2(component: Locator, name: string) {
  return captureSnapshot('LEAPMUX_PARTA_SHOTS', component, name)
}

export function captureSideQuestionMedia(page: Page, component: Locator) {
  return captureInBothThemes(page, 'LEAPMUX_PHASE2_SITE_MEDIA', async theme =>
    snap(page, 'side-question', theme, await requireBox(component, 'Part A component'), {}))
}

export function captureFailoverMedia(page: Page, component: Locator) {
  return captureInBothThemes(page, 'LEAPMUX_PHASE2_SITE_MEDIA', async theme =>
    snap(page, 'agent-failover', theme, await requireBox(component, 'Part A component'), {}))
}

export function captureOverviewMedia(page: Page, component: Locator) {
  return captureInBothThemes(page, 'LEAPMUX_PHASE2_SITE_MEDIA', async theme =>
    snap(page, 'workspace-overview', theme, await requireBox(component, 'Part A component'), {}))
}
