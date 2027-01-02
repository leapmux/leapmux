import type { Locator, Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { selectedText } from './selection'

/** Select a paragraph in the visible transcript, or only `part` of its text, and save a draft comment. */
export async function commentOnParagraph(page: Page, paragraph: Locator, body: string, part?: string): Promise<void> {
  if (part === undefined) {
    const text = await paragraph.textContent()
    expect(text).toBeTruthy()
    await paragraph.click({ clickCount: 3 })
    await expect.poll(() => selectedText(page)).toBe(text)
  }
  else {
    await dragAcrossText(page, paragraph, part)
    await expect.poll(() => selectedText(page)).toBe(part)
  }
  await commentOnSelection(page, body)
}

/** Drag the mouse from the first to the last character of `text`, which one text node of `element` must hold. */
async function dragAcrossText(page: Page, element: Locator, text: string): Promise<void> {
  await element.scrollIntoViewIfNeeded()
  const { start, end } = await element.evaluate((root, wanted) => {
    const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT)
    for (let node = walker.nextNode(); node; node = walker.nextNode()) {
      const at = node.nodeValue!.indexOf(wanted)
      if (at < 0)
        continue
      const range = document.createRange()
      range.setStart(node, at)
      range.setEnd(node, at + wanted.length)
      // The text can wrap, so the drag ends on the last line box.
      const lines = [...range.getClientRects()].filter(line => line.width > 0)
      const first = lines[0]!
      const last = lines.at(-1)!
      return {
        start: { x: first.left + 1, y: first.top + first.height / 2 },
        end: { x: last.right - 1, y: last.top + last.height / 2 },
      }
    }
    throw new Error(`No text node of the element holds ${JSON.stringify(wanted)}.`)
  }, text)
  await page.mouse.move(start.x, start.y)
  await page.mouse.down()
  await page.mouse.move(end.x, end.y, { steps: 10 })
  await page.mouse.up()
}

export async function commentOnSelection(page: Page, body: string): Promise<void> {
  await page.getByTestId('comment-selection-button').click()
  const form = page.locator('[data-testid="floating-comment-popover"] [data-testid="draft-comment-editor-form"]')
  await expect(form).toBeVisible()
  const editor = form.locator('[contenteditable="true"]')
  await editor.locator(':scope > :first-child').click()
  await editor.fill(body)
  await form.getByTestId('draft-comment-submit').click()
  await expect(page.locator('[data-testid="floating-comment-popover"]')).toHaveCount(0)
}
