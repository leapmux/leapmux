import type { Locator, Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { settleFrames } from './frames'

/** Select lines of the file on screen by a drag down the line numbers. A diff numbers both sides, so `side` chooses the old or the new lines. */
export async function selectLines(page: Page, from: number, to: number, side: 'old' | 'new' = 'old'): Promise<void> {
  const viewer = page.locator('[data-testid="file-viewer-content"]:visible')
  const box = async (line: number) => {
    const numbers = viewer.locator(`[data-column-number="${line}"]`).filter({ visible: true })
    const number = side === 'old' ? numbers.first() : numbers.last()
    await expect(number).toBeVisible()
    return (await number.boundingBox())!
  }
  const [start, end] = [await box(from), await box(to)]
  await page.mouse.move(start.x + start.width / 2, start.y + start.height / 2)
  await page.mouse.down()
  await page.mouse.move(end.x + end.width / 2, end.y + end.height / 2, { steps: 10 })
  await page.mouse.up()
}

/** Select `text` inside `container` as a mouse drag does, so that the selection toolbar opens. */
export async function selectText(page: Page, container: Locator, text: string): Promise<void> {
  await expect(container).toBeVisible()
  await settleFrames(page)
  const box = (await container.boundingBox())!
  await page.mouse.up()
  await container.evaluate((el, target) => {
    const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT)
    let node = walker.nextNode()
    while (node) {
      const idx = (node.textContent ?? '').indexOf(target)
      if (idx >= 0) {
        const range = document.createRange()
        range.setStart(node, idx)
        range.setEnd(node, idx + target.length)
        const sel = window.getSelection()!
        sel.removeAllRanges()
        sel.addRange(range)
        break
      }
      node = walker.nextNode()
    }
  }, text)
  await container.dispatchEvent('mouseup', { clientX: box.x + Math.min(20, box.width / 2), clientY: box.y + box.height / 2 })
}
