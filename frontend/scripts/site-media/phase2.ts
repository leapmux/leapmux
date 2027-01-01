import type { Locator, Page } from '@playwright/test'
import { requireBox, snap } from '../sitePageHelpers'
import { captureInBothThemes, captureSnapshot } from './captureThemes'

/** Capture the rendered component for the design check. */
export function capturePhase2(component: Locator, name: string) {
  return captureSnapshot('LEAPMUX_PARTA_SHOTS', component, name)
}

/** Capture a side chat above the composer. */
export function captureSideChatMedia(page: Page, component: Locator) {
  return captureInBothThemes(page, 'LEAPMUX_PHASE2_SITE_MEDIA', async theme =>
    snap(page, 'side-chat', theme, await requireBox(component, 'side chat'), {}))
}

/** Capture a side chat between the lines of a file. */
export function captureSideChatInlineMedia(page: Page, component: Locator) {
  return captureInBothThemes(page, 'LEAPMUX_PHASE2_SITE_MEDIA', async theme =>
    snap(page, 'side-chat-inline', theme, await requireBox(component, 'side chat'), {}))
}

/** Capture a side chat in its tab. */
export function captureSideChatsTabMedia(page: Page, component: Locator) {
  return captureInBothThemes(page, 'LEAPMUX_PHASE2_SITE_MEDIA', async theme =>
    snap(page, 'side-chats-tab', theme, await requireBox(component, 'side chat'), {}))
}

export function captureFailoverMedia(page: Page, component: Locator) {
  return captureInBothThemes(page, 'LEAPMUX_PHASE2_SITE_MEDIA', async theme =>
    snap(page, 'agent-failover', theme, await requireBox(component, 'Part A component'), {}))
}

export function captureOverviewMedia(page: Page, component: Locator) {
  return captureInBothThemes(page, 'LEAPMUX_PHASE2_SITE_MEDIA', async theme =>
    snap(page, 'workspace-overview', theme, await requireBox(component, 'Part A component'), {}))
}
