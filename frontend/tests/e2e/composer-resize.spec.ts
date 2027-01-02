import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { fillComposer, focusComposer, stableBox } from './helpers/ui'

async function resizeComposer(page: Page, delta: number) {
  const handle = await stableBox(page.getByTestId('editor-resize-handle').filter({ visible: true }))
  const x = handle.x + handle.width / 2
  const y = handle.y + handle.height / 2
  await page.mouse.move(x, y)
  await page.mouse.down()
  await page.mouse.move(x, y - delta, { steps: 5 })
  await page.mouse.up()
}

test('dragging an empty composer down restores its single-line height and lets the next draft grow', async ({ page, authenticatedWorkspace }) => {
  await focusComposer(page)
  const box = page.getByTestId('composer-box').filter({ visible: true })
  const natural = await stableBox(box)
  await resizeComposer(page, 120)
  const taller = await stableBox(box)
  expect(taller.height).toBeGreaterThan(natural.height + 100)
  await resizeComposer(page, -140)
  expect((await stableBox(box)).height).toBe(natural.height)
  await fillComposer(page, 'A long draft with several wrapped lines. '.repeat(15))
  const editor = page.getByTestId('composer-editor').filter({ visible: true })
  expect((await stableBox(editor)).height).toBeGreaterThan(natural.height)
})

test('a multiline draft can shrink to one line and clearing it restores automatic sizing', async ({ page, authenticatedWorkspace }) => {
  await focusComposer(page)
  const editor = page.getByTestId('composer-editor').filter({ visible: true })
  // Use a different line height to catch a minimum fixed at the default size.
  await editor.evaluate((el) => {
    el.style.lineHeight = '27px'
  })
  const singleLine = await stableBox(editor)
  expect(singleLine.height).toBeGreaterThanOrEqual(27)
  const draft = 'A long draft with several wrapped lines. '.repeat(16)
  await fillComposer(page, draft)
  const expanded = await stableBox(editor)
  expect(expanded.height).toBeGreaterThan(singleLine.height)
  await resizeComposer(page, -expanded.height)
  expect((await stableBox(editor)).height).toBe(singleLine.height)
  expect(await editor.evaluate(el => el.scrollHeight > el.clientHeight)).toBe(true)
  await fillComposer(page, '')
  await fillComposer(page, draft)
  expect((await stableBox(editor)).height).toBe(expanded.height)
})
