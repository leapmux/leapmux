import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { visibleOnly } from './ui'

/** Checks of the distances between the controls of the composer and the edges of its box. */

/**
 * Require the action row of the visible composer to keep the distance of the [+] button from the edges of the box,
 * and at least that distance from the [+] button. `footer` identifies the row in a failure.
 */
export async function expectActionRowAtComposerEdge(page: Page, footer: string): Promise<void> {
  // The box grows and shrinks with a transition, so the read repeats until the row rests.
  await expect(async () => {
    const edges = await visibleOnly(page.getByTestId('composer-box')).evaluate((box) => {
      const outer = box.getBoundingClientRect()
      const border = Number.parseFloat(getComputedStyle(box).borderTopWidth)
      const plus = box.querySelector('[data-testid="composer-plus-trigger"]')!.getBoundingClientRect()
      const buttons = Array.from(
        box.querySelectorAll('[data-testid="composer-footer-slot"] button'),
        button => button.getBoundingClientRect(),
      ).filter(rect => rect.width > 0)
      return {
        plus: Math.round(plus.left - outer.left - border),
        right: Math.round(outer.right - border - Math.max(...buttons.map(rect => rect.right))),
        bottom: Math.round(outer.bottom - border - Math.max(...buttons.map(rect => rect.bottom))),
        afterPlus: Math.round(Math.min(...buttons.map(rect => rect.left)) - plus.right),
      }
    })
    expect(edges.plus).toBeGreaterThan(0)
    expect(edges, `the row of ${footer}`).toMatchObject({ right: edges.plus, bottom: edges.plus })
    expect(edges.afterPlus, `the gap between the [+] button and the row of ${footer}`).toBeGreaterThanOrEqual(edges.plus)
  }).toPass({ timeout: 5000 })
}

/** Run `check` while the composer is as narrow as in a split or floating pane, then restore its width. */
export async function inNarrowComposer(page: Page, check: () => Promise<void>): Promise<void> {
  const style = await page.addStyleTag({ content: '[data-testid="agent-editor-panel"] { max-width: 260px; }' })
  try {
    await check()
  }
  finally {
    await style.evaluate(element => element.parentNode?.removeChild(element))
  }
}
