import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { ROW_ALIGN_OFFSET_PX } from '~/components/chat/chatLayoutShift'
import { test } from './fixtures'
import { EPISODE_HEADER_BACK } from './helpers/chatOutline'
import {
  LENS,
  LENS_CURRENT_ROW,
  LENS_HINT,
  LENS_ORIGIN_ROW,
  LENS_ROW,
  RAIL,
  RAIL_CARET,
  RAIL_FILLER_PREVIEW,
  RAIL_MARK,
  scrollToMiddleAwayFromMarks,
  seedOverflowingConversation,
  THUMB,
} from './helpers/chatScrollRail'
import { chatScrollContainer, chatScrollTop, USER_BUBBLE_SELECTOR, userBubbles, visibleOnly } from './helpers/ui'

/**
 * Scroll-rail E2E tests covering native scrollbar replacement, two-lane marks, hover lens,
 * release-to-jump track scrub, return-to-thumb Stay-here cancel, and lens clamping inside the rail.
 */

async function lightRailWithWheel(page: Page): Promise<void> {
  const scroller = chatScrollContainer(page)
  await scroller.hover()
  await page.mouse.wheel(0, -120)
  await page.mouse.wheel(0, 120)
  await expect(visibleOnly(page.locator(RAIL))).toHaveCSS('opacity', '1')
}

async function firstReaderMarkCenter(page: Page): Promise<{ x: number, y: number }> {
  const firstReaderMark = visibleOnly(page.locator(`${RAIL_MARK}[data-lane="reader"]`)).first()
  const markBox = await firstReaderMark.boundingBox()
  expect(markBox).not.toBeNull()
  return {
    x: markBox!.x + markBox!.width / 2,
    y: markBox!.y + markBox!.height / 2,
  }
}

async function expectWheelStepAdvances(page: Page, notches: number): Promise<{
  seqAfter: string
  caretBoxAfter: { x: number, y: number, width: number, height: number }
}> {
  const scrollBefore = await chatScrollTop(page)
  const caretBoxBefore = await visibleOnly(page.locator(RAIL_CARET)).boundingBox()
  expect(caretBoxBefore).not.toBeNull()
  let currentSeq = await visibleOnly(page.locator(LENS_CURRENT_ROW)).getAttribute('data-seq')
  expect(currentSeq).not.toBeNull()

  for (let i = 0; i < notches; i++) {
    const prevSeq = currentSeq!
    await page.mouse.wheel(0, 120)
    await expect.poll(async () => {
      const seq = await visibleOnly(page.locator(LENS_CURRENT_ROW)).getAttribute('data-seq')
      return seq !== null && BigInt(seq) > BigInt(prevSeq)
    }).toBe(true)
    currentSeq = await visibleOnly(page.locator(LENS_CURRENT_ROW)).getAttribute('data-seq')
    expect(currentSeq).not.toBeNull()
  }

  const caretBoxAfter = await visibleOnly(page.locator(RAIL_CARET)).boundingBox()
  expect(caretBoxAfter).not.toBeNull()
  expect(caretBoxAfter!.y).toBeGreaterThan(caretBoxBefore!.y)
  expect(await chatScrollTop(page)).toBe(scrollBefore)
  return {
    seqAfter: currentSeq!,
    caretBoxAfter: caretBoxAfter!,
  }
}

test.describe('chat scroll rail', () => {
  test('hides the native scrollbar and shows the rail', async ({ page, authenticatedWorkspace, modelScript }) => {
    await page.setViewportSize({ width: 720, height: 380 })
    await seedOverflowingConversation(page, modelScript, 1)

    const scroller = chatScrollContainer(page)
    await expect.poll(() => scroller.evaluate(el => getComputedStyle(el).scrollbarWidth)).toBe('none')
    await expect(visibleOnly(page.locator(RAIL))).toBeVisible()
    await expect(visibleOnly(page.locator(THUMB))).toBeVisible()
  })

  test('draws one reader mark for each message and one attention mark for each finished turn', async ({ page, authenticatedWorkspace, modelScript }) => {
    await page.setViewportSize({ width: 720, height: 380 })
    await seedOverflowingConversation(page, modelScript, 2)
    await lightRailWithWheel(page)

    const readerMarks = visibleOnly(page.locator(`${RAIL_MARK}[data-lane="reader"][data-role="prompt"]`))
    const attentionMarks = visibleOnly(page.locator(`${RAIL_MARK}[data-lane="attention"][data-role="turn-waiting"]`))
    await expect(readerMarks).toHaveCount(2)
    await expect(attentionMarks).toHaveCount(2)
  })

  test('shows the lens for a hovered mark and leaves the view in place', async ({ page, authenticatedWorkspace, modelScript }) => {
    await page.setViewportSize({ width: 720, height: 380 })
    await seedOverflowingConversation(page, modelScript, 2)
    await lightRailWithWheel(page)

    const scrollBefore = await chatScrollTop(page)
    const thumbBefore = await visibleOnly(page.locator(THUMB)).boundingBox()
    expect(thumbBefore).not.toBeNull()

    const mark = await firstReaderMarkCenter(page)
    await page.mouse.move(mark.x, mark.y)
    const lens = visibleOnly(page.locator(LENS))
    await expect(lens).toBeVisible()
    await expect(visibleOnly(page.locator(LENS_CURRENT_ROW))).toContainText(RAIL_FILLER_PREVIEW)

    expect(await chatScrollTop(page)).toBe(scrollBefore)
    const thumbAfter = await visibleOnly(page.locator(THUMB)).boundingBox()
    expect(thumbAfter).toEqual(thumbBefore)
  })

  test('jumps when the button comes up', async ({ page, authenticatedWorkspace, modelScript }) => {
    await page.setViewportSize({ width: 720, height: 380 })
    await seedOverflowingConversation(page, modelScript, 3, ['Alpha', 'Bravo', 'Charlie'])
    await lightRailWithWheel(page)

    const scrollBefore = await chatScrollTop(page)
    expect(scrollBefore).toBeGreaterThan(0)

    const mark = await firstReaderMarkCenter(page)
    await page.mouse.move(mark.x, mark.y)
    await expect(visibleOnly(page.locator(RAIL))).toHaveCSS('opacity', '1')
    await page.mouse.down()

    // While down: view has not jumped.
    await expect(visibleOnly(page.locator(LENS))).toBeVisible()
    expect(await chatScrollTop(page)).toBe(scrollBefore)

    await page.mouse.up()
    await expect(userBubbles(page).filter({ hasText: 'Alpha' }).first()).toBeInViewport()
    await expect.poll(() => chatScrollTop(page)).toBe(0)
    await expect(visibleOnly(page.locator(EPISODE_HEADER_BACK))).toBeEnabled()

    // Jumping to the second reader mark lands ROW_ALIGN_OFFSET_PX below the scroll container top.
    await lightRailWithWheel(page)
    const secondReaderMark = visibleOnly(page.locator(`${RAIL_MARK}[data-lane="reader"]`)).nth(1)
    const secondMarkBox = await secondReaderMark.boundingBox()
    expect(secondMarkBox).not.toBeNull()
    await page.mouse.move(secondMarkBox!.x + secondMarkBox!.width / 2, secondMarkBox!.y + secondMarkBox!.height / 2)
    await page.mouse.down()
    await page.mouse.up()
    const scroller = chatScrollContainer(page)
    const bravoRow = scroller
      .locator('[data-seq]')
      .filter({
        has: page.locator(USER_BUBBLE_SELECTOR, { hasText: 'Bravo' }),
      })
      .first()
    await expect(bravoRow).toBeInViewport()
    await expect.poll(async () => {
      const scrollerBox = await scroller.boundingBox()
      const bravoBox = await bravoRow.boundingBox()
      if (scrollerBox === null || bravoBox === null)
        return Number.POSITIVE_INFINITY
      return Math.abs((bravoBox.y - scrollerBox.y) - ROW_ALIGN_OFFSET_PX)
    }).toBeLessThanOrEqual(2)
  })

  test('stays when the pointer returns to the thumb', async ({ page, authenticatedWorkspace, modelScript }) => {
    await page.setViewportSize({ width: 720, height: 380 })
    await seedOverflowingConversation(page, modelScript, 3, ['Alpha', 'Bravo', 'Charlie'])
    await scrollToMiddleAwayFromMarks(page)

    const scrollBefore = await chatScrollTop(page)
    const thumbBox = await visibleOnly(page.locator(THUMB)).boundingBox()
    const mark = await firstReaderMarkCenter(page)
    expect(thumbBox).not.toBeNull()

    await page.mouse.move(mark.x, mark.y)
    await expect(visibleOnly(page.locator(RAIL))).toHaveCSS('opacity', '1')
    await page.mouse.down()
    await page.mouse.move(thumbBox!.x + thumbBox!.width / 2, thumbBox!.y + thumbBox!.height / 2, { steps: 6 })

    const currentOrigin = visibleOnly(page.locator(`${LENS_ORIGIN_ROW}[data-current="true"]`))
    await expect(currentOrigin).toBeVisible()
    await expect(currentOrigin).toContainText('Stay here')

    await page.mouse.up()
    expect(await chatScrollTop(page)).toBeCloseTo(scrollBefore, 0)
    await expect(visibleOnly(page.locator(EPISODE_HEADER_BACK))).toBeDisabled()
  })

  test('keeps the thumb shorter than the rail', async ({ page, authenticatedWorkspace, modelScript }) => {
    await page.setViewportSize({ width: 720, height: 380 })
    await seedOverflowingConversation(page, modelScript, 2)

    const railBox = await visibleOnly(page.locator(RAIL)).boundingBox()
    const thumbBox = await visibleOnly(page.locator(THUMB)).boundingBox()
    expect(railBox).not.toBeNull()
    expect(thumbBox).not.toBeNull()
    expect(thumbBox!.height).toBeLessThan(railBox!.height)
  })

  test('keeps the lens inside the rail', async ({ page, authenticatedWorkspace, modelScript }) => {
    await page.setViewportSize({ width: 1024, height: 400 })
    await seedOverflowingConversation(page, modelScript, 2)
    await lightRailWithWheel(page)

    const railBox = await visibleOnly(page.locator(RAIL)).boundingBox()
    const lastMark = visibleOnly(page.locator(RAIL_MARK)).last()
    const markBox = await lastMark.boundingBox()
    expect(railBox).not.toBeNull()
    expect(markBox).not.toBeNull()

    await page.mouse.move(markBox!.x + markBox!.width / 2, markBox!.y + markBox!.height / 2)
    const lens = visibleOnly(page.locator(LENS))
    await expect(lens).toBeVisible()
    const lensBox = await lens.boundingBox()
    expect(lensBox).not.toBeNull()
    expect(lensBox!.y).toBeGreaterThanOrEqual(railBox!.y - 0.5)
    expect(lensBox!.y + lensBox!.height).toBeLessThanOrEqual(railBox!.y + railBox!.height + 0.5)

    // Shrink the viewport so the rail is shorter than LENS_MAX_HEIGHT_PX and confirm the lens clamps inside it.
    await page.setViewportSize({ width: 1024, height: 220 })
    await lightRailWithWheel(page)
    const shortRailBox = await visibleOnly(page.locator(RAIL)).boundingBox()
    const shortMarkBox = await visibleOnly(page.locator(RAIL_MARK)).last().boundingBox()
    expect(shortRailBox).not.toBeNull()
    expect(shortMarkBox).not.toBeNull()
    await page.mouse.move(shortMarkBox!.x + shortMarkBox!.width / 2, shortMarkBox!.y + shortMarkBox!.height / 2)
    await expect(lens).toBeVisible()
    const shortLensBox = await lens.boundingBox()
    expect(shortLensBox).not.toBeNull()
    expect(shortLensBox!.height).toBeLessThanOrEqual(shortRailBox!.height + 0.5)
    expect(shortLensBox!.y).toBeGreaterThanOrEqual(shortRailBox!.y - 0.5)
    expect(shortLensBox!.y + shortLensBox!.height).toBeLessThanOrEqual(shortRailBox!.y + shortRailBox!.height + 0.5)
  })

  test('jumps directly when clicking a row inside the hover lens', async ({ page, authenticatedWorkspace, modelScript }) => {
    await page.setViewportSize({ width: 720, height: 380 })
    await seedOverflowingConversation(page, modelScript, 3, ['Alpha', 'Bravo', 'Charlie'])
    await lightRailWithWheel(page)

    const mark = await firstReaderMarkCenter(page)
    await page.mouse.move(mark.x, mark.y)
    const lens = visibleOnly(page.locator(LENS))
    await expect(lens).toBeVisible()

    const bravoLensRow = lens.locator(LENS_ROW, { hasText: 'Bravo' }).first()
    await expect(bravoLensRow).toBeVisible()
    const rowBox = await bravoLensRow.boundingBox()
    expect(rowBox).not.toBeNull()

    // Move smoothly across the gutter onto the row, then click it.
    await page.mouse.move(rowBox!.x + rowBox!.width / 2, rowBox!.y + rowBox!.height / 2, { steps: 4 })
    await expect(lens).toBeVisible()
    await page.mouse.click(rowBox!.x + rowBox!.width / 2, rowBox!.y + rowBox!.height / 2)

    await expect(userBubbles(page).filter({ hasText: 'Bravo' }).first()).toBeInViewport()
    await expect(visibleOnly(page.locator(EPISODE_HEADER_BACK))).toBeEnabled()
    await expect(lens).toHaveCount(0)
  })

  test('steps landmarks by wheel inside the hover lens while anchoring the card and jumps on click', async ({ page, authenticatedWorkspace, modelScript }) => {
    await page.setViewportSize({ width: 720, height: 380 })
    await seedOverflowingConversation(page, modelScript, 3, ['Alpha', 'Bravo', 'Charlie'])
    await lightRailWithWheel(page)

    const railBox = await visibleOnly(page.locator(RAIL)).boundingBox()
    expect(railBox).not.toBeNull()
    const mark = await firstReaderMarkCenter(page)
    await page.mouse.move(mark.x, mark.y)
    const lens = visibleOnly(page.locator(LENS))
    await expect(lens).toBeVisible()
    await expect(visibleOnly(page.locator(LENS_CURRENT_ROW))).toContainText('Alpha')

    const lensBoxBefore = await lens.boundingBox()
    expect(lensBoxBefore).not.toBeNull()
    await page.mouse.move(lensBoxBefore!.x + lensBoxBefore!.width / 2, lensBoxBefore!.y + lensBoxBefore!.height / 2, { steps: 4 })
    await expect(lens).toBeVisible()

    // Three discrete notches move the caret past the rail midpoint where an un-anchored card would shift downward.
    const { seqAfter, caretBoxAfter } = await expectWheelStepAdvances(page, 3)
    expect(caretBoxAfter.y).toBeGreaterThan(railBox!.y + railBox!.height / 2)

    const lensBoxAfter = await lens.boundingBox()
    expect(lensBoxAfter).not.toBeNull()
    expect(Math.abs(lensBoxAfter!.y - lensBoxBefore!.y)).toBeLessThanOrEqual(1)

    // Clicking the newly highlighted row jumps to it.
    await visibleOnly(page.locator(LENS_CURRENT_ROW)).click()
    await expect(lens).toHaveCount(0)
    await expect(chatScrollContainer(page).locator(`[data-seq="${seqAfter}"]`).first()).toBeInViewport()
  })

  test('steps landmarks by wheel while holding a track press off-rail and commits on release', async ({ page, authenticatedWorkspace, modelScript }) => {
    await page.setViewportSize({ width: 720, height: 380 })
    await seedOverflowingConversation(page, modelScript, 3, ['Alpha', 'Bravo', 'Charlie'])
    await lightRailWithWheel(page)

    const mark = await firstReaderMarkCenter(page)
    await page.mouse.move(mark.x, mark.y)
    await expect(visibleOnly(page.locator(RAIL))).toHaveCSS('opacity', '1')
    await expect(visibleOnly(page.locator(LENS_HINT))).toHaveText('Drag away from the rail for fine steps')
    await page.mouse.down()
    await expect(visibleOnly(page.locator(LENS_HINT))).toHaveText('Drag away from the rail for fine steps')
    await page.mouse.move(mark.x - 80, mark.y, { steps: 4 })
    await expect(visibleOnly(page.locator(LENS_HINT))).toHaveText('Fine steps')

    const { seqAfter } = await expectWheelStepAdvances(page, 1)

    await page.mouse.up()
    await expect(visibleOnly(page.locator(LENS))).toHaveCount(0)
    await expect(chatScrollContainer(page).locator(`[data-seq="${seqAfter}"]`).first()).toBeInViewport()
  })
})
