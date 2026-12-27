import type { Locator } from '@playwright/test'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { attachmentPills } from './helpers/attachments'
import { codeBlockText, pasteText } from './helpers/composer'
import { expandGoalsAndTodosSection, goalAction, goalsAndTodosSection } from './helpers/goalsAndTodos'
import { sendScriptedTurn } from './helpers/scriptedTurn'
import { clearRecordedToasts, expectToastRecorded } from './helpers/toast'
import { focusComposer, PLATFORM_MOD, visibleOnly } from './helpers/ui'

test.describe('Markdown Paste', () => {
  test('pasting markdown list text creates a bullet list', async ({ page, authenticatedWorkspace }) => {
    const editor = await focusComposer(page)

    // Paste markdown list content through a paste event
    await pasteText(page, '- foo\n- bar\n- baz')

    // A bullet list should be created with the items
    await expect(editor.locator('ul')).toBeVisible()
    const items = editor.locator('ul > li')
    await expect(items).toHaveCount(3)
    await expect(items.nth(0)).toContainText('foo')
    await expect(items.nth(1)).toContainText('bar')
    await expect(items.nth(2)).toContainText('baz')
  })
})

test.describe('Clipboard Copy/Paste', () => {
  test('copy and paste preserves markdown structure', async ({ page, authenticatedWorkspace }) => {
    const editor = await focusComposer(page)

    // Create bold text. `**...**` is the strong input rule; the formatting
    // toolbar it replaced was deleted with the composer rewrite.
    await page.keyboard.type('**bold text**', { delay: 100 })

    // Verify bold text exists
    await expect(editor.locator('strong')).toHaveText('bold text')

    // Step 1: Verify that the copy serializer produces markdown with
    // inline formatting (our clipboardTextSerializer override).
    // Capture clipboard text by intercepting DataTransfer.setData
    // during a copy triggered via execCommand.
    await page.keyboard.press(`${PLATFORM_MOD}+a`)
    // Wait for the selection to be established before copying.
    await page.evaluate(() => new Promise(r => requestAnimationFrame(r)))
    const clipboardText = await page.evaluate(() => {
      let captured = ''
      const origSetData = DataTransfer.prototype.setData
      DataTransfer.prototype.setData = function (format: string, value: string) {
        if (format === 'text/plain')
          captured = value
        return origSetData.call(this, format, value)
      }
      document.execCommand('copy')
      DataTransfer.prototype.setData = origSetData
      return captured
    })
    // clipboardTextSerializer should produce markdown with bold markers
    expect(clipboardText).toContain('**')

    // Step 2: Verify that pasting markdown with inline formatting
    // restores the marks (our enhanced paste plugin). Clear the editor
    // first, then paste the captured markdown via synthetic paste event.
    await page.keyboard.press(`${PLATFORM_MOD}+a`)
    await page.keyboard.press('Backspace')
    await expect(editor.locator('strong')).toHaveCount(0)

    await pasteText(page, clipboardText)

    // The pasted markdown should produce bold text
    await expect(editor.locator('strong')).toHaveText('bold text')
  })
})

test.describe('Paste Into Code Context', () => {
  test('paste fenced code block into code_block strips delimiters', async ({ page, authenticatedWorkspace }) => {
    const editor = await focusComposer(page)

    // Create a code block
    // The ``` input rule fires on the third backtick.
    await page.keyboard.type('```')
    await expect(editor.locator('pre')).toBeVisible()

    // Set clipboard to a fenced code block and paste
    await pasteText(page, '```python\nprint("hello")\n```')

    // Should have stripped the fence delimiters
    // The paste reaches the document after the event returns, so the read retries.
    await expect.poll(() => codeBlockText(editor)).toBe('print("hello")')
    expect(await codeBlockText(editor)).not.toContain('```')
  })

  test('paste inline code into code_block strips backticks', async ({ page, authenticatedWorkspace }) => {
    const editor = await focusComposer(page)

    // Create a code block
    // The ``` input rule fires on the third backtick.
    await page.keyboard.type('```')
    await expect(editor.locator('pre')).toBeVisible()

    // Paste inline code
    await pasteText(page, '`myVariable`')

    // The paste reaches the document after the event returns, so the read retries.
    await expect.poll(() => codeBlockText(editor)).toBe('myVariable')
  })

  test('paste plain text into code_block is unchanged', async ({ page, authenticatedWorkspace }) => {
    const editor = await focusComposer(page)

    // Create a code block
    // The ``` input rule fires on the third backtick.
    await page.keyboard.type('```')
    await expect(editor.locator('pre')).toBeVisible()

    // Paste plain text (no backticks)
    await pasteText(page, 'just plain text')

    // The paste reaches the document after the event returns, so the read retries.
    await expect.poll(() => codeBlockText(editor)).toBe('just plain text')
  })
})

/** Pastes rich text, as a browser does after a copy from a web page. */
async function pasteHtml(editor: Locator, content: { html: string, text: string }): Promise<void> {
  await editor.evaluate((element, { html, text }) => {
    const data = new DataTransfer()
    data.setData('text/html', html)
    data.setData('text/plain', text)
    element.dispatchEvent(new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }))
  }, content)
}

/** Pastes or drops one PNG file, and answers whether the editor canceled the event. */
async function insertPng(editor: Locator, gesture: 'paste' | 'drop', name: string): Promise<boolean> {
  return editor.evaluate((element, { gesture, name }) => {
    const signature = new Uint8Array([137, 80, 78, 71, 13, 10, 26, 10])
    const data = new DataTransfer()
    data.items.add(new File([signature], name, { type: 'image/png' }))
    const event = gesture === 'paste'
      ? new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true })
      : new DragEvent('drop', { dataTransfer: data, bubbles: true, cancelable: true })
    element.dispatchEvent(event)
    return event.defaultPrevented
  }, { gesture, name })
}

/** Requires the document to hold no image and no Base64 text. */
async function expectNoImage(editor: Locator): Promise<void> {
  // ProseMirror puts an `<img class="ProseMirror-separator">` of its own beside a `<br>`.
  await expect(editor.locator('img:not(.ProseMirror-separator)')).toHaveCount(0)
  await expect(editor).not.toContainText('data:image')
}

const EMBEDDED_IMAGES_TOAST = 'The pasted content has embedded images, which were left out'

test.describe('Base64 Image Paste Blocking', () => {
  test('leaves a data:image URL out of pasted rich HTML, keeps the text around it, and says so', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    const editor = await focusComposer(page)
    await clearRecordedToasts(page)

    await pasteHtml(editor, { html: '<p>before<img src="data:image/png;base64,iVBORw0KGgo=">after</p>', text: 'beforeafter' })

    await expect(editor).toHaveText('beforeafter')
    await expectNoImage(editor)
    await expectToastRecorded(page, EMBEDDED_IMAGES_TOAST)
  })

  test('leaves a data:image URL out of pasted Markdown and keeps the formatting', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    const editor = await focusComposer(page)
    await clearRecordedToasts(page)

    await pasteText(page, '**Note:**\n![](data:image/png;base64,iVBORw0KGgo=)')

    await expect(editor.locator('strong')).toHaveText('Note:')
    await expectNoImage(editor)
    await expectToastRecorded(page, EMBEDDED_IMAGES_TOAST)
  })

  test('attaches a pasted and a dropped image file, and puts no image in the editor', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    const editor = await focusComposer(page)

    expect(await insertPng(editor, 'paste', 'pasted.png')).toBe(true)
    await expect(attachmentPills(page)).toHaveCount(1)
    await expectNoImage(editor)

    expect(await insertPng(editor, 'drop', 'dropped.png')).toBe(true)
    await expect(attachmentPills(page)).toHaveCount(2)
    await expectNoImage(editor)

    while (await attachmentPills(page).count() > 0)
      await visibleOnly(page.getByTestId('attachment-remove')).first().click()
  })

  test('refuses an image file in the goal editor, which takes no attachments, and keeps pasted text', async ({ page, authenticatedWorkspace, modelScript }) => {
    void authenticatedWorkspace
    // Claude starts lazily and advertises /goal in its first turn's init frame.
    await sendScriptedTurn(page, modelScript, { prompt: 'Reply with the single word: ready', answer: 'ready' })
    await expect(goalsAndTodosSection(page)).toBeVisible()
    await expandGoalsAndTodosSection(page)
    await expect(goalAction(page, 'set')).toBeVisible()
    await goalAction(page, 'set').click()

    const goalEditor = page.locator('[data-testid="goal-editor"]:visible .ProseMirror')
    await expect(goalEditor).toBeVisible()
    await expect(page.locator('[data-testid="set-goal-submit"]:visible')).toBeEnabled()
    await goalEditor.click()

    for (const gesture of ['paste', 'drop'] as const) {
      await clearRecordedToasts(page)
      expect(await insertPng(goalEditor, gesture, `${gesture}.png`)).toBe(true)
      await expectToastRecorded(page, 'Could not attach the file')
      await expectNoImage(goalEditor)
      await expect(attachmentPills(page)).toHaveCount(0)
    }

    await pasteHtml(goalEditor, { html: '<p>keep<img src="data:image/png;base64,iVBORw0KGgo=">text</p>', text: 'keeptext' })
    await expect(goalEditor).toHaveText('keeptext')
    await expectNoImage(goalEditor)

    await page.locator('[data-testid="set-goal-dialog"]:visible').getByRole('button', { name: 'Cancel' }).click()
  })
})
