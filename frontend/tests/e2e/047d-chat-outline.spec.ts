import { expect } from '@playwright/test'
import { test } from './fixtures'
import {
  EPISODE_HEADER,
  EPISODE_HEADER_BACK,
  EPISODE_HEADER_NEXT_PROMPT,
  EPISODE_HEADER_PREVIOUS_PROMPT,
  EPISODE_HEADER_STEP_BUTTONS,
  EPISODE_HEADER_TOGGLE,
  jumpToOutlineEpisode,
  openOutline,
  OUTLINE,
  OUTLINE_CLOSE,
  OUTLINE_ENTRY,
  OUTLINE_EPISODE,
  OUTLINE_EPISODE_TOGGLE,
  OUTLINE_FILTER_INPUT,
} from './helpers/chatOutline'
import { seedOverflowingConversation } from './helpers/chatScrollRail'
import { sendScriptedTurn } from './helpers/scriptedTurn'
import { COARSE_POINTER_METRICS } from './helpers/touch'
import { chatDistanceFromBottom, chatScrollContainer, focusComposer, PLATFORM_MOD, userBubbles, visibleOnly, waitForAgentStarted } from './helpers/ui'

/**
 * Episode header, outline panel/sheet, filter pills, text search, episode header Back and
 * prompt-step pill (desktop and touch), and keyboard step commands.
 */

const PROMPTS = ['Alpha', 'Bravo', 'Charlie'] as const

test.describe('chat outline and episode header', () => {
  test('shows the prompt of the visible rows in the header', async ({ page, authenticatedWorkspace, modelScript }) => {
    await page.setViewportSize({ width: 720, height: 380 })
    await seedOverflowingConversation(page, modelScript, 3, PROMPTS)

    const header = visibleOnly(page.locator(EPISODE_HEADER))
    await jumpToOutlineEpisode(page, 'Alpha')
    await expect(header).toContainText('Alpha')

    await jumpToOutlineEpisode(page, 'Bravo')
    await expect(header).toContainText('Bravo')
  })

  test('lists the episodes and jumps to one', async ({ page, authenticatedWorkspace, modelScript }) => {
    await page.setViewportSize({ width: 720, height: 380 })
    await seedOverflowingConversation(page, modelScript, 3, PROMPTS)

    await openOutline(page)
    const episodes = visibleOnly(page.locator(OUTLINE_EPISODE))
    await expect(episodes).toHaveCount(3)
    await expect(episodes.nth(0)).toContainText('Charlie')
    await expect(episodes.nth(1)).toContainText('Bravo')
    await expect(episodes.nth(2)).toContainText('Alpha')

    await episodes.filter({ hasText: 'Alpha' }).first().click()
    await expect(userBubbles(page).filter({ hasText: 'Alpha' }).first()).toBeInViewport()
    await expect(visibleOnly(page.locator(EPISODE_HEADER_BACK))).toBeEnabled()
  })

  test('returns with the Back button in the episode header', async ({ page, authenticatedWorkspace, modelScript }) => {
    await page.setViewportSize({ width: 720, height: 380 })
    await seedOverflowingConversation(page, modelScript, 3, PROMPTS)

    const back = visibleOnly(page.locator(EPISODE_HEADER_BACK))
    await expect(back).toBeDisabled()

    await openOutline(page)
    await visibleOnly(page.locator(OUTLINE_EPISODE)).filter({ hasText: 'Alpha' }).first().click()

    await expect(back).toBeEnabled()
    await back.click()

    await expect.poll(() => chatDistanceFromBottom(page)).toBeLessThanOrEqual(4)
    await expect(back).toBeDisabled()
  })

  test('steps between prompts with the keyboard', async ({ page, authenticatedWorkspace, modelScript }) => {
    await page.setViewportSize({ width: 720, height: 380 })
    await seedOverflowingConversation(page, modelScript, 3, PROMPTS)

    await jumpToOutlineEpisode(page, 'Alpha')
    await visibleOnly(page.locator(OUTLINE_CLOSE)).click()
    await expect(visibleOnly(page.locator(OUTLINE))).toHaveCount(0)

    const header = visibleOnly(page.locator(EPISODE_HEADER))
    await page.keyboard.press(`${PLATFORM_MOD}+Alt+ArrowDown`)
    await expect(header).toContainText('Bravo')

    await page.keyboard.press(`${PLATFORM_MOD}+Alt+ArrowDown`)
    await expect(userBubbles(page).filter({ hasText: 'Charlie' }).first()).toBeInViewport()

    await page.keyboard.press(`${PLATFORM_MOD}+Alt+ArrowUp`)
    await expect(header).toContainText('Bravo')
  })

  test('steps between prompts with the episode header buttons on desktop', async ({ page, authenticatedWorkspace, modelScript }) => {
    await page.setViewportSize({ width: 720, height: 380 })
    await seedOverflowingConversation(page, modelScript, 3, PROMPTS)

    await jumpToOutlineEpisode(page, 'Alpha')
    await visibleOnly(page.locator(OUTLINE_CLOSE)).click()
    await expect(visibleOnly(page.locator(OUTLINE))).toHaveCount(0)

    const header = visibleOnly(page.locator(EPISODE_HEADER))
    const prevBtn = visibleOnly(page.locator(EPISODE_HEADER_PREVIOUS_PROMPT))
    const nextBtn = visibleOnly(page.locator(EPISODE_HEADER_NEXT_PROMPT))

    await expect(visibleOnly(page.locator(EPISODE_HEADER_STEP_BUTTONS))).toBeVisible()
    await expect(prevBtn).toBeDisabled()
    await expect(nextBtn).toBeEnabled()

    await nextBtn.click()
    await expect(header).toContainText('Bravo')
    await expect(prevBtn).toBeEnabled()

    await nextBtn.click()
    await expect(userBubbles(page).filter({ hasText: 'Charlie' }).first()).toBeInViewport()
    await expect(nextBtn).toBeEnabled()
    await expect(nextBtn).toHaveAttribute('aria-label', /Jump to bottom/)

    // Pressing Down once more after the last prompt jumps to the bottom and disables Next.
    await nextBtn.click()
    await expect.poll(() => chatDistanceFromBottom(page)).toBeLessThanOrEqual(4)
    await expect(nextBtn).toBeDisabled()

    await prevBtn.click()
    await expect(header).toContainText('Bravo')
    await expect(nextBtn).toBeEnabled()
  })

  test('jumps to the bottom when pressing the down step button after the last user message', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    await page.setViewportSize({ width: 720, height: 380 })
    await waitForAgentStarted(page)

    const longAnswer = Array.from({ length: 48 }, (_, idx) => `Sentence ${idx + 1} with detailed audit notes.`).join(' ')
    await sendScriptedTurn(page, modelScript, { prompt: `Alpha. ${'filler '.repeat(24)}`, answer: 'ok' })
    await sendScriptedTurn(page, modelScript, { prompt: 'Charlie final prompt', answer: longAnswer })

    // Jump to the last prompt ("Charlie final prompt"): its long reply leaves the viewport above the bottom.
    await jumpToOutlineEpisode(page, 'Charlie')
    await visibleOnly(page.locator(OUTLINE_CLOSE)).click()
    await expect(visibleOnly(page.locator(OUTLINE))).toHaveCount(0)

    const prevBtn = visibleOnly(page.locator(EPISODE_HEADER_PREVIOUS_PROMPT))
    const nextBtn = visibleOnly(page.locator(EPISODE_HEADER_NEXT_PROMPT))
    await expect.poll(() => chatDistanceFromBottom(page)).toBeGreaterThan(40)
    await expect(nextBtn).toBeEnabled()
    await expect(nextBtn).toHaveAttribute('aria-label', /Jump to bottom/)

    // Pressing Down once more jumps to the bottom and disables the button.
    await nextBtn.click()
    await expect.poll(() => chatDistanceFromBottom(page)).toBeLessThanOrEqual(4)
    await expect(nextBtn).toBeDisabled()
    await expect(nextBtn).toHaveAttribute('aria-label', /Next prompt/)

    // Pressing Up from the bottom of the long reply returns to the last prompt.
    await prevBtn.click()
    await expect(userBubbles(page).filter({ hasText: 'Charlie final prompt' }).first()).toBeInViewport()
    await expect(nextBtn).toBeEnabled()
    await expect(nextBtn).toHaveAttribute('aria-label', /Jump to bottom/)
  })

  test('toggles the outline and focuses the search field with the keyboard', async ({ page, authenticatedWorkspace, modelScript }) => {
    await page.setViewportSize({ width: 720, height: 380 })
    await seedOverflowingConversation(page, modelScript, 3, PROMPTS)

    const outline = visibleOnly(page.locator(OUTLINE))
    await expect(outline).toHaveCount(0)

    await page.keyboard.press(`${PLATFORM_MOD}+Alt+o`)
    await expect(outline).toBeVisible()
    const search = visibleOnly(outline.locator(OUTLINE_FILTER_INPUT))
    await expect(search).toBeFocused()
    const ringColor = await search.evaluate((input) => {
      const swatch = document.createElement('span')
      swatch.style.color = getComputedStyle(input).getPropertyValue('--ring')
      return swatch.style.color
    })
    await expect(search).toHaveCSS('border-top-color', ringColor)

    await page.keyboard.press(`${PLATFORM_MOD}+Alt+o`)
    await expect(outline).toHaveCount(0)
  })

  test('lists the finished turns under "Needs you"', async ({ page, authenticatedWorkspace, modelScript }) => {
    await page.setViewportSize({ width: 720, height: 380 })
    await seedOverflowingConversation(page, modelScript, 3, PROMPTS)

    await openOutline(page)
    const outline = visibleOnly(page.locator(OUTLINE))
    await outline.getByRole('radio', { name: 'Needs you' }).click()

    const entries = outline.locator(`${OUTLINE_ENTRY}[data-role="turn-waiting"]`)
    await expect(entries).toHaveCount(3)
    await expect(entries.first()).toContainText('ok')
  })

  test('filters the episodes by prompt text', async ({ page, authenticatedWorkspace, modelScript }) => {
    await page.setViewportSize({ width: 720, height: 380 })
    await seedOverflowingConversation(page, modelScript, 3, PROMPTS)

    await openOutline(page)
    await visibleOnly(page.locator(OUTLINE_FILTER_INPUT)).fill('brav')

    const episodes = visibleOnly(page.locator(OUTLINE_EPISODE))
    await expect(episodes).toHaveCount(1)
    await expect(episodes.first()).toContainText('Bravo')
  })

  test('shows a panel in a wide pane', async ({ page, authenticatedWorkspace, modelScript }) => {
    await page.setViewportSize({ width: 1280, height: 600 })
    await seedOverflowingConversation(page, modelScript, 3, PROMPTS)

    await openOutline(page)
    const outline = visibleOnly(page.locator(OUTLINE))
    await expect(outline).toHaveAttribute('data-layout', 'panel')

    // The episode header navigation pill and docked Outline panel share the same
    // rail-clearing right edge (`CHAT_NAV_INSET`: 16px rail + 8px gap = 24px on desktop).
    const [pillBox, outlineBox] = await Promise.all([
      visibleOnly(page.locator(EPISODE_HEADER_STEP_BUTTONS)).boundingBox(),
      outline.boundingBox(),
    ])
    expect(pillBox).not.toBeNull()
    expect(outlineBox).not.toBeNull()
    expect(Math.abs((pillBox!.x + pillBox!.width) - (outlineBox!.x + outlineBox!.width))).toBeLessThanOrEqual(1)

    // Long prompt labels must truncate inside the episode button rather than overflowing
    // over the sibling expand toggle (Chrome <button> defaults align-items to center).
    const firstEpisode = outline.locator(OUTLINE_EPISODE).first()
    const firstToggle = outline.locator(OUTLINE_EPISODE_TOGGLE).first()
    const [episodeBox, toggleBox, overflows] = await Promise.all([
      firstEpisode.boundingBox(),
      firstToggle.boundingBox(),
      firstEpisode.evaluate(el => el.scrollWidth > el.clientWidth + 1),
    ])
    expect(episodeBox).not.toBeNull()
    expect(toggleBox).not.toBeNull()
    expect(episodeBox!.x).toBeGreaterThanOrEqual(toggleBox!.x + toggleBox!.width)
    expect(overflows).toBe(false)

    // Between 560px and 639px the Outline still renders as a docked panel, so the
    // header navigation pill must keep its rail-clearing inset and stay aligned.
    // Crossing the 768px shell breakpoint mounts the single-column mobile shell,
    // so wait for it to swap in before reopening the Outline at 600px.
    await page.setViewportSize({ width: 600, height: 600 })
    await expect(page.getByTestId('mobile-swipe-band')).toBeVisible()
    await openOutline(page)
    await expect(outline).toHaveAttribute('data-layout', 'panel')
    await expect.poll(async () => {
      const [narrowPill, narrowOutline] = await Promise.all([
        visibleOnly(page.locator(EPISODE_HEADER_STEP_BUTTONS)).boundingBox(),
        outline.boundingBox(),
      ])
      if (!narrowPill || !narrowOutline)
        return Number.POSITIVE_INFINITY
      return Math.abs((narrowPill.x + narrowPill.width) - (narrowOutline.x + narrowOutline.width))
    }).toBeLessThanOrEqual(1)
  })

  test('dismisses the outline panel on outside click, header toggle re-click, or tabbing outside without stealing focus', async ({ page, authenticatedWorkspace, modelScript }) => {
    await page.setViewportSize({ width: 1280, height: 600 })
    await waitForAgentStarted(page)
    await sendScriptedTurn(page, modelScript, { prompt: 'Check panel dismissal', answer: 'ok' })

    const outline = visibleOnly(page.locator(OUTLINE))
    const headerToggle = visibleOnly(page.locator(EPISODE_HEADER_TOGGLE))
    const search = visibleOnly(outline.locator(OUTLINE_FILTER_INPUT))

    // Clicking non-interactive chrome inside the outline keeps it open, and typing
    // while focus sits on non-input outline chrome must not type into the composer.
    await openOutline(page)
    await expect(outline).toHaveAttribute('data-layout', 'panel')
    await outline.getByText('Outline', { exact: true }).click()
    await expect(outline).toBeVisible()
    await page.keyboard.press('z')
    await expect(outline).toBeVisible()

    // Clicking the transcript to the left of the right-docked panel dismisses it.
    const [scrollerBox, outlineBox] = await Promise.all([
      chatScrollContainer(page).boundingBox(),
      outline.boundingBox(),
    ])
    expect(scrollerBox).not.toBeNull()
    expect(outlineBox).not.toBeNull()
    const outsideX = scrollerBox!.x + 24
    expect(outsideX).toBeLessThan(outlineBox!.x)
    await page.mouse.click(outsideX, scrollerBox!.y + scrollerBox!.height / 2)
    await expect(outline).toHaveCount(0)

    // Clicking the composer dismisses the panel and keeps focus in the composer (and empty).
    await openOutline(page)
    const editor = await focusComposer(page)
    await expect(outline).toHaveCount(0)
    await expect(editor).toBeFocused()
    await expect(editor).toHaveText('')

    // Re-clicking the episode header toggle closes the panel and does not immediately reopen it.
    await openOutline(page)
    await headerToggle.click()
    await expect(outline).toHaveCount(0)

    // With one prompt, forward Tab moves focus outside the outline in three steps
    // (search input -> episode toggle -> episode button -> outside).
    await openOutline(page)
    await expect(search).toBeFocused()
    const episodes = outline.locator(OUTLINE_EPISODE)
    await expect(episodes).toHaveCount(1)

    await page.keyboard.press('Tab')
    await expect(outline).toBeVisible()
    await expect(outline.locator(OUTLINE_EPISODE_TOGGLE).first()).toBeFocused()

    await page.keyboard.press('Tab')
    await expect(outline).toBeVisible()
    await expect(episodes.first()).toBeFocused()

    await page.keyboard.press('Tab')
    await expect(outline).toHaveCount(0)
    // Focus stays on the outside target instead of returning to the episode header toggle.
    await expect(headerToggle).not.toBeFocused()

    // Shift+Tab from the search input steps through the filter radio group and close button,
    // staying open inside the outline and dismissing once focus leaves backward.
    await openOutline(page)
    await expect(search).toBeFocused()

    await page.keyboard.press('Shift+Tab')
    await expect(outline).toBeVisible()
    await expect(outline.getByRole('radio', { name: 'All' })).toBeFocused()

    await page.keyboard.press('Shift+Tab')
    await expect(outline).toBeVisible()
    await expect(outline.locator(OUTLINE_CLOSE)).toBeFocused()

    await page.keyboard.press('Shift+Tab')
    await expect(outline).toHaveCount(0)
    await expect(headerToggle).not.toBeFocused()
  })

  test('shows a drop-down sheet below the episode header on a phone', async ({ page, authenticatedWorkspace, modelScript }) => {
    await page.setViewportSize({ width: 390, height: 700 })
    await seedOverflowingConversation(page, modelScript, 3, PROMPTS)

    await openOutline(page)
    const outline = visibleOnly(page.locator(OUTLINE))
    await expect(outline).toHaveAttribute('data-layout', 'sheet')

    const [headerBox, scrollerBox] = await Promise.all([
      visibleOnly(page.locator(EPISODE_HEADER)).boundingBox(),
      chatScrollContainer(page).boundingBox(),
    ])
    expect(headerBox).not.toBeNull()
    expect(scrollerBox).not.toBeNull()

    // Wait for the drop-down slide to settle flush against the bottom of the episode header.
    await expect.poll(async () => {
      const box = await outline.boundingBox()
      if (!box)
        return Number.POSITIVE_INFINITY
      return Math.abs(box.y - (headerBox!.y + headerBox!.height))
    }).toBeLessThanOrEqual(1)

    const outlineBox = await outline.boundingBox()
    expect(outlineBox).not.toBeNull()
    expect(Math.abs(outlineBox!.x - scrollerBox!.x)).toBeLessThanOrEqual(1)
    expect(Math.abs(outlineBox!.width - scrollerBox!.width)).toBeLessThanOrEqual(1)
    expect(outlineBox!.height).toBeLessThanOrEqual(scrollerBox!.height * 0.75 + 2)

    // The expand/collapse chevron aligns vertically with the episode's first-line icon, not the row midpoint.
    const [toggleIconBox, firstLineIconBox] = await Promise.all([
      outline.locator(OUTLINE_EPISODE_TOGGLE).first().locator('svg').boundingBox(),
      outline.locator(OUTLINE_EPISODE).first().locator('svg').boundingBox(),
    ])
    expect(toggleIconBox).not.toBeNull()
    expect(firstLineIconBox).not.toBeNull()
    const toggleCenterY = toggleIconBox!.y + toggleIconBox!.height / 2
    const firstLineCenterY = firstLineIconBox!.y + firstLineIconBox!.height / 2
    expect(Math.abs(toggleCenterY - firstLineCenterY)).toBeLessThanOrEqual(2)

    // Tapping the scrim below the sheet closes it.
    const scrim = visibleOnly(page.getByTestId('chat-outline-scrim'))
    await scrim.click({
      position: {
        x: Math.round(scrollerBox!.width / 2),
        y: Math.round(scrollerBox!.height - 16),
      },
    })
    await expect(outline).toHaveCount(0)

    // Reopen and jump to an episode: the sheet closes automatically.
    await openOutline(page)
    await visibleOnly(page.locator(OUTLINE_EPISODE)).filter({ hasText: 'Alpha' }).first().click()
    await expect(outline).toHaveCount(0)
    await expect(userBubbles(page).filter({ hasText: 'Alpha' }).first()).toBeInViewport()

    // Clicking outside the sheet scrim (into the composer) dismisses the sheet and keeps focus in the composer.
    await openOutline(page)
    const editor = await focusComposer(page)
    await expect(outline).toHaveCount(0)
    await expect(editor).toBeFocused()
  })

  test.describe('on a touch screen', () => {
    test.use(COARSE_POINTER_METRICS)

    test('steps and returns with the episode header pill on a touch screen', async ({ page, authenticatedWorkspace, modelScript }) => {
      await seedOverflowingConversation(page, modelScript, 3, PROMPTS)
      await jumpToOutlineEpisode(page, 'Bravo')
      await expect(visibleOnly(page.locator(OUTLINE))).toHaveCount(0)

      const pill = visibleOnly(page.locator(EPISODE_HEADER_STEP_BUTTONS))
      const prevBtn = visibleOnly(page.locator(EPISODE_HEADER_PREVIOUS_PROMPT))
      const backBtn = visibleOnly(page.locator(EPISODE_HEADER_BACK))
      await expect(pill).toBeVisible()
      await expect(prevBtn).toBeEnabled()
      await expect(backBtn).toBeEnabled()

      // Coarse pointers use 30×28px touch targets inside the 38px episode header.
      const prevBox = await prevBtn.boundingBox()
      expect(prevBox).not.toBeNull()
      expect(prevBox!.width).toBeGreaterThanOrEqual(29)
      expect(prevBox!.height).toBeGreaterThanOrEqual(26)

      await prevBtn.click()
      await expect(visibleOnly(page.locator(EPISODE_HEADER))).toContainText('Alpha')

      await backBtn.click()
      await expect.poll(() => chatDistanceFromBottom(page)).toBeLessThanOrEqual(4)
      await expect(backBtn).toBeDisabled()

      // Tapping the episode header toggle while the sheet is open closes it without reopening on GestureTap.
      const headerToggle = visibleOnly(page.locator(EPISODE_HEADER_TOGGLE))
      const outline = visibleOnly(page.locator(OUTLINE))
      await headerToggle.tap()
      await expect(outline).toBeVisible()
      await headerToggle.tap()
      await expect(outline).toHaveCount(0)
    })
  })
})
