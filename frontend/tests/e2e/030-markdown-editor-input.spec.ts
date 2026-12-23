import { expect } from '@playwright/test'
import { test } from './fixtures'
import { focusComposer, queuePauseButton, visibleOnly } from './helpers/ui'

/**
 * The Tab plugin (plan mode on Shift+Tab, list-item indent, blockquote nesting,
 * code-block tab stops, modifier-key guards) is
 * exhaustively unit-tested against a real Milkdown editor mounted in jsdom in
 * `src/lib/editor/keyboardPlugins.test.ts`. The list-item shape and Markdown
 * round-trip live in those tests too.
 *
 * What only a real browser can verify is that list creation actually wires
 * through Milkdown's input rules and that the resulting DOM matches what the
 * chat send-pipeline expects to read. This single smoke exercises that
 * end-to-end path: the `- ` input rule → bullet list → Tab to indent → check
 * the rendered nested list.
 */
test.describe('Markdown editor input — smoke', () => {
  test('focuses the text beside action buttons in a narrow empty composer', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    await page.setViewportSize({ width: 1200, height: 800 })
    await page.addStyleTag({ content: '[data-testid="agent-editor-panel"] { max-width: 260px; }' })
    const box = visibleOnly(page.getByTestId('composer-box'))
    await expect(box).not.toHaveAttribute('data-expanded')
    const editor = await focusComposer(page)
    await expect(editor).toBeFocused()
    await page.keyboard.type('A narrow draft')
    await expect(editor).toHaveText('A narrow draft')
    await expect(queuePauseButton(page)).toHaveText('Pause Queue')
    await expect(page.getByTestId('schedule-send-popover')).toBeHidden()
  })

  test('the bullet-list input rule + Tab produces a nested list in the live editor', async ({ page, authenticatedWorkspace }) => {
    const editor = await focusComposer(page)
    // `- ` is the bullet-list input rule; the formatting toolbar it replaced
    // was deleted with the composer rewrite.
    await page.keyboard.type('- ', { delay: 50 })
    await page.keyboard.type('item 1', { delay: 50 })
    await page.keyboard.press('Enter')
    await page.keyboard.type('item 2', { delay: 50 })

    await page.keyboard.press('Tab')
    await expect(editor.locator('ul > li > ul > li')).toHaveText('item 2')

    // Backspace at the start of the item takes it out again.
    for (let index = 0; index < 'item 2'.length; index++)
      await page.keyboard.press('ArrowLeft')
    await page.keyboard.press('Backspace')
    await expect(editor.locator('ul:first-child > li')).toHaveCount(2)
  })

  test('Enter in an empty item in the middle leaves the list by one level', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    const editor = await focusComposer(page)
    for (const key of [
      '- a',
      'Enter',
      'Tab',
      'b',
      'Enter',
      'c',
      'Enter',
      'd',
      'ArrowUp',
      'Backspace',
    ]) {
      if (/^[A-Z]/.test(key))
        await page.keyboard.press(key)
      else
        await page.keyboard.type(key)
    }
    await expect(editor.locator('ul ul > li')).toHaveText(['b', '', 'd'])

    // From the nested list to the outer one, with the item below as its child.
    await page.keyboard.press('Enter')
    await expect(editor.locator(':scope > ul > li')).toHaveText(['ab', 'd'])
    await expect(editor.locator('ul ul > li')).toHaveText(['b', 'd'])

    // From the outer list to a paragraph between two lists.
    await page.keyboard.press('Enter')
    await page.keyboard.type('between')
    await expect(editor.locator(':scope > *')).toHaveText(['ab', 'between', 'd'])
    await expect(editor.locator(':scope > ul')).toHaveCount(2)
  })

  test('an arrow key makes a line between two code blocks, which goes away while it is empty', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    const editor = await focusComposer(page)
    const blocks = editor.locator(':scope > *')
    const code = editor.locator(':scope > pre code')
    await page.keyboard.type('```first')
    await page.keyboard.press('ArrowDown')
    await page.keyboard.type('```second')
    await expect(blocks).toHaveCount(2)
    // The text of a code block starts with its language label.
    await expect(code).toHaveText([/first$/, /second$/])

    // Up from the second block and then on into the first one, and back down.
    for (const key of ['ArrowUp', 'ArrowDown']) {
      await page.keyboard.press(key)
      await expect(blocks).toHaveCount(3)
      await page.keyboard.press(key)
      await expect(blocks).toHaveCount(2)
      await page.keyboard.type('X')
      await expect(code.nth(key === 'ArrowUp'
        ? 0
        : 1)).toContainText('X')
    }

    await page.keyboard.press('ArrowUp')
    await page.keyboard.type('between')
    await page.keyboard.press('ArrowUp')
    await expect(blocks).toHaveCount(3)
    await expect(blocks.nth(1)).toHaveText('between')
  })
})
