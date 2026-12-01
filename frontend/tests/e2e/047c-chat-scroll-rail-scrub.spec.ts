import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { EPISODE_HEADER_BACK } from './helpers/chatOutline'
import {
  LENS,
  LENS_CURRENT_ROW,
  LENS_HINT,
  LENS_ORIGIN_ROW,
  RAIL,
  RAIL_CARET,
  RAIL_MARK,
  scrollToMiddleAwayFromMarks,
  seedOverflowingConversation,
  THUMB,
} from './helpers/chatScrollRail'
import { COARSE_POINTER_METRICS, touchDown, touchSwipe } from './helpers/touch'
import { chatScrollContainer, chatScrollTop, visibleOnly } from './helpers/ui'

/**
 * Coarse-pointer touch scrubbing on the scroll rail: track scrub moves only caret + lens
 * until lift, thumb drag live-scrolls the transcript, returning to thumb cancels, and sliding
 * away from the rail engages 1/8 fine steps.
 */

async function revealRailByTouch(page: Page) {
  const scroller = chatScrollContainer(page)
  const scrollerBox = await scroller.boundingBox()
  expect(scrollerBox).not.toBeNull()
  const rail = visibleOnly(page.locator(RAIL))
  const railBox = await rail.boundingBox()
  expect(railBox).not.toBeNull()

  const swipeX = scrollerBox!.x + scrollerBox!.width / 3
  await touchSwipe(page, {
    from: { x: swipeX, y: scrollerBox!.y + scrollerBox!.height * 0.5 },
    to: { x: swipeX, y: scrollerBox!.y + scrollerBox!.height * 0.55 },
  })
  await expect(rail).toHaveCSS('opacity', '1')
  return railBox!
}

test.describe('chat scroll rail scrubbing', () => {
  test.use(COARSE_POINTER_METRICS)

  test('shows the lens and leaves the view in place while the finger is down', async ({ page, authenticatedWorkspace, modelScript }) => {
    await seedOverflowingConversation(page, modelScript, 3)
    const railBox = await revealRailByTouch(page)

    const scrollBefore = await chatScrollTop(page)
    const thumbBefore = await visibleOnly(page.locator(THUMB)).boundingBox()
    expect(thumbBefore).not.toBeNull()

    const x = railBox.x + railBox.width / 2
    const nearTop = railBox.y + 20
    const finger = await touchDown(page, x, nearTop)

    await expect(visibleOnly(page.locator(LENS))).toBeVisible()
    await expect(visibleOnly(page.locator(LENS_CURRENT_ROW))).toBeVisible()
    expect(await chatScrollTop(page)).toBe(scrollBefore)
    expect(await visibleOnly(page.locator(THUMB)).boundingBox()).toEqual(thumbBefore)

    await finger.end()
  })

  test('jumps when the finger lifts', async ({ page, authenticatedWorkspace, modelScript }) => {
    await seedOverflowingConversation(page, modelScript, 3)
    await revealRailByTouch(page)

    const firstReaderMark = visibleOnly(page.locator(`${RAIL_MARK}[data-lane="reader"]`)).first()
    const markBox = await firstReaderMark.boundingBox()
    expect(markBox).not.toBeNull()

    const finger = await touchDown(page, markBox!.x + markBox!.width / 2, markBox!.y + markBox!.height / 2)
    const currentRow = visibleOnly(page.locator(LENS_CURRENT_ROW))
    await expect(currentRow).toBeVisible()
    const seq = await currentRow.getAttribute('data-seq')
    expect(seq).not.toBeNull()

    await finger.end()
    await expect(chatScrollContainer(page).locator(`[data-seq="${seq}"]`).first()).toBeInViewport()
    await expect(visibleOnly(page.locator(EPISODE_HEADER_BACK))).toBeEnabled()
  })

  test('stays when the finger lifts on the thumb', async ({ page, authenticatedWorkspace, modelScript }) => {
    await seedOverflowingConversation(page, modelScript, 3)
    await scrollToMiddleAwayFromMarks(page)

    const rail = visibleOnly(page.locator(RAIL))
    await expect(rail).toHaveCSS('opacity', '1')
    const railBox = await rail.boundingBox()
    const thumbBox = await visibleOnly(page.locator(THUMB)).boundingBox()
    expect(railBox).not.toBeNull()
    expect(thumbBox).not.toBeNull()

    const scrollBefore = await chatScrollTop(page)
    const x = railBox!.x + railBox!.width / 2
    const finger = await touchDown(page, x, railBox!.y + 20)
    await finger.moveTo(x, thumbBox!.y + thumbBox!.height / 2)

    await expect(visibleOnly(page.locator(`${LENS_ORIGIN_ROW}[data-current="true"]`))).toBeVisible()
    await finger.end()

    expect(await chatScrollTop(page)).toBeCloseTo(scrollBefore, 0)
    await expect(visibleOnly(page.locator(EPISODE_HEADER_BACK))).toBeDisabled()
  })

  test('scrolls the view while the thumb is dragged', async ({ page, authenticatedWorkspace, modelScript }) => {
    await seedOverflowingConversation(page, modelScript, 3)
    const scroller = chatScrollContainer(page)
    await scroller.evaluate((el: HTMLElement) => {
      el.scrollTop = el.scrollHeight
    })
    await revealRailByTouch(page)

    const thumbBox = await visibleOnly(page.locator(THUMB)).boundingBox()
    expect(thumbBox).not.toBeNull()
    const scrollBefore = await chatScrollTop(page)
    expect(scrollBefore).toBeGreaterThan(0)

    const x = thumbBox!.x + thumbBox!.width / 2
    const y = thumbBox!.y + thumbBox!.height / 2
    const finger = await touchDown(page, x, y)
    await finger.moveTo(x, y - 60)

    await expect.poll(() => chatScrollTop(page)).toBeLessThan(scrollBefore)
    await expect(visibleOnly(page.locator(RAIL_CARET))).toHaveCount(0)
    await finger.end()

    const back = visibleOnly(page.locator(EPISODE_HEADER_BACK))
    await expect(back).toBeEnabled()
    await back.click()
    await expect.poll(() => scroller.evaluate(el => el.scrollHeight - el.scrollTop - el.clientHeight)).toBeLessThanOrEqual(4)
    await expect(back).toBeDisabled()
  })

  test('changes nothing for a tap on the thumb', async ({ page, authenticatedWorkspace, modelScript }) => {
    await seedOverflowingConversation(page, modelScript, 3)
    await revealRailByTouch(page)

    const scrollBefore = await chatScrollTop(page)
    const thumbBox = await visibleOnly(page.locator(THUMB)).boundingBox()
    expect(thumbBox).not.toBeNull()

    const finger = await touchDown(page, thumbBox!.x + thumbBox!.width / 2, thumbBox!.y + thumbBox!.height / 2)
    await finger.end()

    expect(await chatScrollTop(page)).toBeCloseTo(scrollBefore, 0)
    await expect(visibleOnly(page.locator(EPISODE_HEADER_BACK))).toBeDisabled()
  })

  test('slows the caret away from the rail', async ({ page, authenticatedWorkspace, modelScript }) => {
    await seedOverflowingConversation(page, modelScript, 3)
    // Scroll to the top so the thumb sits at the top, leaving the middle/lower rail open for track scrub.
    await chatScrollContainer(page).evaluate((el: HTMLElement) => {
      el.scrollTop = 0
    })
    const railBox = await revealRailByTouch(page)

    const startX = railBox.x + railBox.width / 2
    const startY = railBox.y + railBox.height * 0.7
    const finger = await touchDown(page, startX, startY)

    const caret = visibleOnly(page.locator(RAIL_CARET))
    await expect(caret).toBeVisible()
    const caretBefore = await caret.boundingBox()
    expect(caretBefore).not.toBeNull()

    // Slide 80 px left of the rail to enter level 1 (fine steps).
    await finger.moveTo(railBox.x - 80, startY)
    await expect(visibleOnly(page.locator(LENS_HINT))).toHaveText('Fine steps')

    // Move 80 px up at level 1 -> caret moves 80 * 0.125 = 10 px up.
    await finger.moveTo(railBox.x - 80, startY - 80)
    await expect.poll(async () => {
      const box = await caret.boundingBox()
      if (box === null)
        return Number.POSITIVE_INFINITY
      const moved = (caretBefore!.y + caretBefore!.height / 2) - (box.y + box.height / 2)
      return Math.abs(moved - 10)
    }).toBeLessThanOrEqual(2)

    await finger.end()
  })
})
