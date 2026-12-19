import type { Page } from '@playwright/test'
import type { ModelScript } from './modelScriptFixture'
import { expect } from '@playwright/test'
import { settleFrames } from './frames'
import { sendScriptedTurn } from './scriptedTurn'
import { chatScrollContainer, visibleOnly, waitForAgentStarted } from './ui'

/**
 * The chat scroll rail as the E2E specs reach it: its locators, and helpers that seed
 * overflowing transcripts and position the thumb clear of marks.
 */

export const RAIL = '[data-testid="chat-scroll-rail"]'
export const RAIL_TRACK = '[data-testid="chat-scroll-rail-track"]'
export const THUMB = '[data-testid="chat-scroll-rail-thumb"]'
export const RAIL_MARK = '[data-testid="chat-scroll-rail-mark"]'
export const RAIL_DENSITY = '[data-testid="chat-scroll-rail-density"]'
export const RAIL_CARET = '[data-testid="chat-scroll-rail-caret"]'
export const RAIL_READ_LINE = '[data-testid="chat-scroll-rail-read-line"]'
export const LENS = '[data-testid="chat-rail-lens"]'
export const LENS_ROW = '[data-testid="chat-rail-lens-row"]'
export const LENS_CURRENT_ROW = `${LENS_ROW}[data-current="true"]`
export const LENS_ORIGIN_ROW = `${LENS_ROW}[data-role="origin"]`
export const LENS_HINT = '[data-testid="chat-rail-lens-hint"]'

/** The start of {@link RAIL_FILLER_MESSAGE}, which the lens row shows. */
export const RAIL_FILLER_PREVIEW = 'Please just reply with "ok"'

/**
 * A message that is long enough that its user bubble is tall: a short viewport then overflows,
 * and the rail shows. Without the overflow the rail correctly hides itself.
 */
export const RAIL_FILLER_MESSAGE = `${RAIL_FILLER_PREVIEW}. Ignore this filler: ${'the quick brown fox jumps over the lazy dog. '.repeat(12)}`

/**
 * Send `messages` tall messages, one scripted turn each, so the conversation overflows and the
 * rail takes over scrolling. When `prompts` is given, turn `i` sends `${prompts[i]}. ${RAIL_FILLER_MESSAGE}`.
 */
export async function seedOverflowingConversation(
  page: Page,
  script: ModelScript,
  messages = 1,
  prompts?: readonly string[],
): Promise<void> {
  if (!Number.isSafeInteger(messages) || messages < 1)
    throw new RangeError(`A conversation that overflows needs at least one message, not ${messages}.`)
  await waitForAgentStarted(page)
  for (let i = 0; i < messages; i++) {
    const prefix = prompts?.[i]
    const prompt = prefix !== undefined
      ? `${prefix}. ${RAIL_FILLER_MESSAGE}`
      : RAIL_FILLER_MESSAGE
    await sendScriptedTurn(page, script, { prompt, answer: 'ok' })
  }
  await expect(visibleOnly(page.locator(RAIL)), 'the conversation overflows, so the rail shows').toBeVisible()
  await expect(visibleOnly(page.locator(`${RAIL_MARK}[data-lane="reader"]`))).toHaveCount(messages)
}

/**
 * Scroll the chat list toward the middle of its scroll range with wheel steps, trying a few
 * middle fractions so the centre of the thumb lands more than 2 px away from every rail mark.
 * Throws with the mark distances if no candidate position is clear.
 */
export async function scrollToMiddleAwayFromMarks(page: Page): Promise<void> {
  const scroller = chatScrollContainer(page)
  const scrollerBox = await scroller.boundingBox()
  if (scrollerBox === null)
    throw new Error('Chat scroll container has no bounding box.')

  const centerX = scrollerBox.x + scrollerBox.width / 2
  const centerY = scrollerBox.y + scrollerBox.height / 2
  await page.mouse.move(centerX, centerY)

  const candidates = [0.5, 0.4, 0.6, 0.35, 0.65] as const
  let lastThumbCentreY = 0
  let lastDistances: Array<{ index: number, dist: number }> = []

  for (const fraction of candidates) {
    const { maxScroll, current } = await scroller.evaluate(el => ({
      maxScroll: Math.max(0, el.scrollHeight - el.clientHeight),
      current: el.scrollTop,
    }))
    const target = maxScroll * fraction
    const delta = target - current
    const steps = Math.max(1, Math.min(12, Math.ceil(Math.abs(delta) / 80)))
    const stepDelta = delta / steps
    for (let i = 0; i < steps; i++)
      await page.mouse.wheel(0, stepDelta)

    // Chromium acknowledges the wheel before applying its last scroll step.
    // Wait for the rail to paint that step before measuring the thumb.
    await settleFrames(page)
    const thumb = visibleOnly(page.locator(THUMB))
    await expect(thumb).toBeVisible()
    const thumbBox = await thumb.boundingBox()
    if (thumbBox === null)
      throw new Error('Scroll rail thumb has no bounding box.')
    const thumbCentreY = thumbBox.y + thumbBox.height / 2

    const marks = visibleOnly(page.locator(RAIL_MARK))
    const markCount = await marks.count()
    const distances: Array<{ index: number, dist: number }> = []
    for (let i = 0; i < markCount; i++) {
      const box = await marks.nth(i).boundingBox()
      if (box === null)
        continue
      const markCentreY = box.y + box.height / 2
      distances.push({
        index: i,
        dist: Math.abs(thumbCentreY - markCentreY),
      })
    }

    lastThumbCentreY = thumbCentreY
    lastDistances = distances
    if (distances.every(d => d.dist > 2))
      return
  }

  const summary = lastDistances.map(d => `#${d.index}:${d.dist.toFixed(1)}px`).join(', ')
  throw new Error(`Thumb centre (${lastThumbCentreY.toFixed(1)}px) is within 2px of a rail mark (distances: ${summary}).`)
}
