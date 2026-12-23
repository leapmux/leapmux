import type { CDPSession, Locator, Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { composeText } from './helpers/ime'
import { fillComposer, focusComposer } from './helpers/ui'

/**
 * Input-method (IME) input in the composer, driven through Chrome DevTools
 * Protocol so that the browser generates genuine composition events. Playwright's
 * keyboard cannot compose.
 *
 * A bracket or a mark character wraps the text that the user selected. It must
 * not wrap the text that an input method selected while it composed the text.
 * src/lib/editor/inputPlugins.selectionWrap.test.ts covers each case of the
 * plugin. These specs prove that Chromium and the other plugins of the composer
 * give the plugin the transactions that those tests assume.
 */

const WRAP_CHARACTERS = [
  '(',
  ')',
  '[',
  ']',
  '{',
  '}',
  '`',
  '*',
  '_',
  '~',
]

/** Compose `steps` in turn, with the whole composed text selected at each step. */
async function composeSelected(cdp: CDPSession, steps: string[]): Promise<void> {
  for (const text of steps)
    await composeText(cdp, text, 'whole-text')
}

/** End the composition with `text`, or insert `text` when no composition is open. */
async function commit(cdp: CDPSession, text: string): Promise<void> {
  await cdp.send('Input.insertText', { text })
}

/** Expect `text` as plain text: no bracket pair around a part, and no mark. */
async function expectPlainText(editor: Locator, text: string): Promise<void> {
  await expect(editor).toHaveText(text)
  await expect(editor.locator('code, strong, em, del')).toHaveCount(0)
}

/** Replace the draft with `before`, and return the focused editor with the caret after it. */
async function startDraft(page: Page, before: string): Promise<Locator> {
  await fillComposer(page, '')
  const editor = await focusComposer(page)
  await page.keyboard.type(before)
  await expect(editor).toHaveText(before)
  return editor
}

test.describe('Composer IME input', () => {
  test('types a wrap character after the syllable that it commits', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    const cdp = await page.context().newCDPSession(page)
    for (const character of WRAP_CHARACTERS) {
      await test.step(`${character} in the commit`, async () => {
        const editor = await startDraft(page, '안')
        await composeSelected(cdp, ['ㄴ', '녀', '녕'])
        await commit(cdp, `녕${character}`)
        await expectPlainText(editor, `안녕${character}`)
      })
      await test.step(`${character} after the commit`, async () => {
        const editor = await startDraft(page, '안')
        await composeSelected(cdp, ['ㄴ', '녀', '녕'])
        await commit(cdp, '녕')
        await commit(cdp, character)
        await expectPlainText(editor, `안녕${character}`)
      })
    }
  })

  test('composes a wrap character as a candidate for the text', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    const cdp = await page.context().newCDPSession(page)
    for (const character of WRAP_CHARACTERS) {
      await test.step(character, async () => {
        const editor = await startDraft(page, 'x')
        await composeSelected(cdp, ['かっこ', '「', character])
        await commit(cdp, character)
        await expectPlainText(editor, `x${character}`)
      })
    }
  })

  test('wraps the composed text after the user selects it', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    const cdp = await page.context().newCDPSession(page)
    const editor = await startDraft(page, '안')
    await composeSelected(cdp, ['ㄴ', '녀', '녕'])
    await commit(cdp, '녕')
    await expect(editor).toHaveText('안녕')

    await page.keyboard.press('Shift+ArrowLeft')
    await page.keyboard.press('(')
    await expect(editor).toHaveText('안(녕)')
    // The wrap keeps the selection, so the next character marks the same syllable.
    await page.keyboard.press('`')
    await expect(editor.locator('code')).toHaveText('녕')
    await expect(editor).toHaveText('안(녕)')
  })
})
