import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { cssAttributeValue } from './helpers/cssAttribute'
import { settleFrames } from './helpers/frames'
import { openLocalDraft } from './helpers/localDraft'
import { QUICK_BROWN_FOX, sayExactly, sendScriptedMarkdownTurn, sendScriptedTurn } from './helpers/scriptedTurn'
import { selectedText } from './helpers/selection'
import { tabIdSelector } from './helpers/tabSelectors'
import { ASSISTANT_BUBBLE_SELECTOR, assistantBubbles, chatScrollContainer, chatScrollTop, firstAssistantMessageRow, readAttached } from './helpers/ui'

/**
 * A text selection in the chat transcript must survive the mouse release, and
 * making one must not move the viewport.
 *
 * Both used to fail for one reason: a tile's `onFocus` fires on every click,
 * re-activating the tile's already-active tab, which stamped MRU onto its
 * metadata. A `Tab` is a join result rebuilt on any metadata change, and the
 * panes keyed their `<For>` rows on that object -- so the click that ENDED a
 * drag-select tore down the transcript it had just selected and rebuilt it,
 * restoring the saved scroll position on the way. See TileRenderer's
 * `tileAgentTabIds` and `tabMetadata.touchMru`.
 */
test.describe('chat text selection stability', () => {
  async function selectionLength(page: Page): Promise<number> {
    return (await selectedText(page)).trim().length
  }

  /**
   * Wait until the release of a drag-select settled: the quote popover shows, and the frames after it ran.
   * The popover shows from a rAF after the release, so the click handler and the re-render that the release can
   * start ran before it. It cannot show for a selection that the release collapsed.
   */
  async function expectReleaseSettled(page: Page): Promise<void> {
    await expect(page.locator('[data-testid="quote-selection-button"]'), 'the quote popover shows for the selection').toBeVisible()
    await settleFrames(page)
  }

  async function dragSelectFirstLine(page: Page) {
    const assistantBubble = firstAssistantMessageRow(page).locator(ASSISTANT_BUBBLE_SELECTOR)
    await expect(assistantBubble).toBeVisible()
    const messageContent = assistantBubble.locator('[data-testid="message-content"]')
    await expect(messageContent).toBeVisible()
    const box = (await messageContent.boundingBox())!
    const y = box.y + 8
    await page.mouse.move(box.x + 4, y)
    await page.mouse.down()
    await page.mouse.move(box.x + Math.min(box.width - 4, 220), y, { steps: 12 })
    const whileDown = await selectionLength(page)
    await page.mouse.up()
    return whileDown
  }

  test('a drag-selection survives the mouse release', async ({ page, authenticatedWorkspace, modelScript }) => {
    const local = await openLocalDraft(page, 'Keep unrelated local editor text')
    await page.locator(`[data-testid="tab"]${tabIdSelector(authenticatedWorkspace.agentId)}:visible`).click()
    await sendScriptedTurn(page, modelScript, sayExactly(QUICK_BROWN_FOX))

    // Retry the whole measure-and-drag as one unit. The box is read, then the
    // pointer walks it -- and between those the transcript can grow (the
    // turn-end divider lands after the thinking indicator clears, see
    // waitForAgentIdle), moving the bubble out from under the coordinates and
    // selecting nothing at all. That is how this failed: `whileDown` was 0, so
    // the drag never happened, not the release.
    await expect(async () => {
      expect(await dragSelectFirstLine(page), 'the drag selects text').toBeGreaterThan(0)
    }).toPass()

    // The release is the moment that used to lose it. The popover the
    // selection is FOR appears from a rAF after the click handler and any
    // re-render ran, and it cannot appear if the selection was collapsed
    // first. So its appearance ends the window, and the next frames flush
    // what it queued.
    await expectReleaseSettled(page)
    expect(await selectionLength(page), 'the selection survives the release').toBeGreaterThan(0)
    await expect(local).toHaveCount(1)
  })

  // An engine's own triple-click also selects what follows the paragraph up to
  // the next block it can place a caret in, which on a chat row is the row's
  // footer, so Copy took the timestamp too. The app selects the paragraph alone.
  test('a triple-click selects the paragraph and nothing past it', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace // fixture trigger
    const last = 'The last paragraph ends the reply.'
    // The Markdown helper: the rendered paragraphs hold no newline for the plain helper's text match.
    await sendScriptedMarkdownTurn(page, modelScript, sayExactly(`The first paragraph opens the reply.\n\n${last}`))
    const content = firstAssistantMessageRow(page).locator(ASSISTANT_BUBBLE_SELECTOR).locator('[data-testid="message-content"]')
    await expect(content).toContainText(last)

    await content.getByText(last).click({ clickCount: 3 })

    await expect.poll(() => selectedText(page)).toBe(last)
    await expectReleaseSettled(page)
    expect(await selectedText(page)).toBe(last)
  })

  // The list mounts only the rows near the view, and unmounting a row removes
  // its text from the document, and the selection with it. The rows that the
  // selection spans stay mounted, and the toolbar hides while they are out of
  // view.
  test('a selection survives a scroll that takes its row out of view', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace // fixture trigger
    const filler = Array.from({ length: 30 }, (_, i) => `Filler line ${i + 1} keeps the reply tall.`).join('\n\n')
    for (const n of [1, 2, 3, 4, 5, 6]) {
      await sendScriptedMarkdownTurn(page, modelScript, sayExactly(`Reply ${n} starts here. ${QUICK_BROWN_FOX}\n\n${filler}`))
      await expect(assistantBubbles(page).filter({ hasText: `Reply ${n} starts here.` })).toHaveCount(1)
    }

    // Select the last line of the last reply, which is in view at the bottom of the transcript.
    const lastLine = assistantBubbles(page).filter({ hasText: 'Reply 6 starts here.' }).getByText('Filler line 30 keeps the reply tall.')
    await expect(lastLine).toBeInViewport()
    await settleFrames(page)
    const rowId = await readAttached(lastLine, 'the row of the last line', matches =>
      matches.find(element => element.isConnected)?.closest('[data-chat-row-id]')?.getAttribute('data-chat-row-id') ?? null)
    expect(rowId).not.toBe('')
    const selectedRow = page.locator(`[data-chat-row-id="${cssAttributeValue(rowId)}"]`)
    const box = (await lastLine.boundingBox())!
    await page.mouse.move(box.x + 2, box.y + box.height / 2)
    await page.mouse.down()
    await page.mouse.move(box.x + Math.min(box.width - 2, 220), box.y + box.height / 2, { steps: 12 })
    await page.mouse.up()
    await expectReleaseSettled(page)
    const selected = await selectedText(page)
    expect(selected.length, 'the drag selects text').toBeGreaterThan(0)
    const toolbar = page.getByTestId('quote-selection-popover')

    const scroller = chatScrollContainer(page)
    await scroller.evaluate(el => el.scrollTo({ top: 0 }))
    await expect(lastLine).not.toBeInViewport()
    await settleFrames(page)
    await expect(selectedRow).toHaveCount(1)
    expect(await selectedText(page)).toBe(selected)
    await expect(toolbar).toBeHidden()

    await scroller.evaluate(el => el.scrollTo({ top: el.scrollHeight }))
    await expect(lastLine).toBeInViewport()
    await settleFrames(page)
    await expect(toolbar).toBeVisible()
    expect(await selectedText(page)).toBe(selected)

    // The control: without a selection, the same scroll unmounts the row, so the
    // row was kept for the selection and not by a window that reaches it.
    await page.evaluate(() => window.getSelection()?.removeAllRanges())
    await scroller.evaluate(el => el.scrollTo({ top: 0 }))
    await settleFrames(page)
    await expect(selectedRow).toHaveCount(0)
  })

  test('selecting text while scrolled up does not move the viewport', async ({ page, authenticatedWorkspace, modelScript }) => {
    // Enough turns to make the transcript scrollable, so "scrolled up" is a real state.
    for (const n of [1, 2, 3, 4])
      await sendScriptedTurn(page, modelScript, sayExactly(`line ${n} -- ${QUICK_BROWN_FOX.toLowerCase()}`))

    await chatScrollContainer(page).evaluate(el => el.scrollTo({ top: 0 }))
    // The first row is on screen, and the frames after the scroll ran the
    // re-anchoring that measuring the rows can do.
    await expect(firstAssistantMessageRow(page)).toBeInViewport()
    await settleFrames(page)
    const before = await chatScrollTop(page)

    // A drag that selects nothing cannot move the viewport for the reason this test guards.
    expect(await dragSelectFirstLine(page), 'the drag selects text').toBeGreaterThan(0)
    await expectReleaseSettled(page)

    const after = await chatScrollTop(page)
    expect(Math.abs(after - before), `viewport moved ${before} -> ${after} while selecting`).toBeLessThanOrEqual(2)
  })
})
