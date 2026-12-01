import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { visibleOnly } from './ui'

export const EPISODE_HEADER = '[data-testid="chat-episode-header"]'
export const EPISODE_HEADER_TOGGLE = '[data-testid="chat-episode-header-toggle"]'
export const EPISODE_HEADER_STEP_BUTTONS = '[data-testid="chat-episode-header-step-buttons"]'
export const EPISODE_HEADER_PREVIOUS_PROMPT = '[data-testid="chat-episode-header-previous-prompt"]'
export const EPISODE_HEADER_NEXT_PROMPT = '[data-testid="chat-episode-header-next-prompt"]'
export const READ_MARKER_PILL = '[data-testid="chat-read-marker-pill"]'
export const READ_MARKER_DISMISS = '[data-testid="chat-read-marker-dismiss"]'
export const OUTLINE = '[data-testid="chat-outline"]'
export const OUTLINE_EPISODE = '[data-testid="chat-outline-episode"]'
export const OUTLINE_EPISODE_TOGGLE = '[data-testid="chat-outline-episode-toggle"]'
export const OUTLINE_ENTRY = '[data-testid="chat-outline-entry"]'
export const OUTLINE_FILTER_INPUT = '[data-testid="chat-outline-filter-input"]'
export const OUTLINE_CLOSE = '[data-testid="chat-outline-close"]'
export const BACK_CHIP = '[data-testid="chat-back-chip"]'
export const READ_DIVIDER = '[data-testid="chat-read-divider"]'
export const STEP_BUTTONS = '[data-testid="chat-step-buttons"]'
export const STEP_PREVIOUS_PROMPT = '[data-testid="chat-step-previous-prompt"]'

/** Open the chat outline via the episode header toggle if it is not already open. */
export async function openOutline(page: Page): Promise<void> {
  const outline = visibleOnly(page.locator(OUTLINE))
  if (await outline.count() === 0)
    await visibleOnly(page.locator(EPISODE_HEADER_TOGGLE)).click()
  await expect(outline).toBeVisible()
}

/** Open the outline if closed and press the episode row whose text matches `text`. */
export async function jumpToOutlineEpisode(page: Page, text: string): Promise<void> {
  await openOutline(page)
  const row = visibleOnly(page.locator(OUTLINE_EPISODE)).filter({ hasText: text }).first()
  await expect(row).toBeVisible()
  await row.click()
}

/**
 * Open the outline if closed, expand the current episode (or the first episode with entries
 * when none is marked current), and press the entry row matching `role` (and optional `nth`).
 */
export async function jumpToOutlineEntry(page: Page, opts: { role: string, nth?: number }): Promise<void> {
  await openOutline(page)
  const outline = visibleOnly(page.locator(OUTLINE))
  const currentEpisode = outline.locator(`${OUTLINE_EPISODE}[data-current="true"]`).first()
  const episodeItem = (await currentEpisode.count()) > 0
    ? currentEpisode.locator('xpath=..')
    : outline.locator(OUTLINE_EPISODE).first().locator('xpath=..')
  const toggle = episodeItem.locator(OUTLINE_EPISODE_TOGGLE)
  if ((await toggle.count()) > 0 && await toggle.getAttribute('aria-expanded') !== 'true')
    await toggle.click()
  const entry = outline.locator(`${OUTLINE_ENTRY}[data-role="${opts.role}"]`).nth(opts.nth ?? 0)
  await expect(entry).toBeVisible()
  await entry.click()
}
