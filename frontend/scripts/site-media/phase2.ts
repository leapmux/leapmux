import type { Locator, Page } from '@playwright/test'
import { captureInBothThemes, captureSnapshot } from './captureThemes'

/** Capture the rendered component for the design check. */
export function capturePhase2(component: Locator, name: string) {
  return captureSnapshot('LEAPMUX_PARTA_SHOTS', component, name)
}

export function captureSideQuestionMedia(page: Page, component: Locator) {
  return captureInBothThemes(page, component, 'LEAPMUX_PHASE2_SITE_MEDIA', 'Part A component', 'side-question')
}

export function captureFailoverMedia(page: Page, component: Locator) {
  return captureInBothThemes(page, component, 'LEAPMUX_PHASE2_SITE_MEDIA', 'Part A component', 'agent-failover')
}

export function captureOverviewMedia(page: Page, component: Locator) {
  return captureInBothThemes(page, component, 'LEAPMUX_PHASE2_SITE_MEDIA', 'Part A component', 'workspace-overview')
}
