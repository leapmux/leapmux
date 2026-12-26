import { Buffer } from 'node:buffer'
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

test.describe('Base64 Image Paste Blocking', () => {
  test('pasting rich HTML with a data:image URL strips the image and preserves surrounding text', async ({ page, authenticatedWorkspace }) => {
    const editor = await focusComposer(page)

    await editor.evaluate((el) => {
      const data = new DataTransfer()
      data.setData('text/html', '<p>before<img src="data:image/png;base64,iVBORw0KGgo=">after</p>')
      data.setData('text/plain', 'beforeafter')
      el.dispatchEvent(new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }))
    })

    await expect(editor).toContainText('before')
    await expect(editor).toContainText('after')
    await expect(editor.locator('img')).toHaveCount(0)
    await expect(editor).not.toContainText('data:image')
  })

  test('pasting markdown containing a data:image URL strips the image and preserves formatting', async ({ page, authenticatedWorkspace }) => {
    const editor = await focusComposer(page)

    await pasteText(page, '**Note:**\n![](data:image/png;base64,iVBORw0KGgo=)')

    await expect(editor.locator('strong')).toHaveText('Note:')
    // ProseMirror inserts `<img class="ProseMirror-separator">` (no `src`) beside `<br>` nodes;
    // assert that zero real image nodes (`img[src]`) or `data:` image nodes exist.
    await expect(editor.locator('img:not(.ProseMirror-separator)')).toHaveCount(0)
    await expect(editor.locator('img[src]')).toHaveCount(0)
    await expect(editor).not.toContainText('data:image')
  })

  test('pasting and dropping an image file never inserts a data:image URL into the editor', async ({ page, authenticatedWorkspace }) => {
    const editor = await focusComposer(page)
    const pngBytes = [...Buffer.from([137, 80, 78, 71, 13, 10, 26, 10])]

    await editor.evaluate((el, bytes) => {
      const file = new File([new Uint8Array(bytes)], 'pasted.png', { type: 'image/png' })
      const data = new DataTransfer()
      data.items.add(file)
      el.dispatchEvent(new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }))
    }, pngBytes)

    await expect(attachmentPills(page)).toHaveCount(1)
    await expect(editor.locator('img')).toHaveCount(0)
    await expect(editor).not.toContainText('data:image')

    await editor.evaluate((el, bytes) => {
      const file = new File([new Uint8Array(bytes)], 'dropped.png', { type: 'image/png' })
      const data = new DataTransfer()
      data.items.add(file)
      el.dispatchEvent(new DragEvent('drop', { dataTransfer: data, bubbles: true, cancelable: true }))
    }, pngBytes)

    await expect(attachmentPills(page)).toHaveCount(2)
    await expect(editor.locator('img')).toHaveCount(0)
    await expect(editor).not.toContainText('data:image')

    while (await attachmentPills(page).count() > 0)
      await visibleOnly(page.getByTestId('attachment-remove')).first().click()
  })

  test('pasting or dropping an image file or data:image HTML when attachments are disallowed inserts no Base64 image', async ({ page, authenticatedWorkspace, modelScript }) => {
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

    await clearRecordedToasts(page)
    const pngBytes = [...Buffer.from([137, 80, 78, 71, 13, 10, 26, 10])]

    const pastePrevented = await goalEditor.evaluate((el, bytes) => {
      const file = new File([new Uint8Array(bytes)], 'pasted.png', { type: 'image/png' })
      const data = new DataTransfer()
      data.items.add(file)
      const event = new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true })
      el.dispatchEvent(event)
      return event.defaultPrevented
    }, pngBytes)

    expect(pastePrevented).toBe(true)
    await expectToastRecorded(page, 'Attachments are not available right now')
    await expect(goalEditor.locator('img:not(.ProseMirror-separator)')).toHaveCount(0)
    await expect(goalEditor.locator('img[src]')).toHaveCount(0)
    await expect(goalEditor).not.toContainText('data:image')
    await expect(attachmentPills(page)).toHaveCount(0)

    const dropPrevented = await goalEditor.evaluate((el, bytes) => {
      const file = new File([new Uint8Array(bytes)], 'dropped.png', { type: 'image/png' })
      const data = new DataTransfer()
      data.items.add(file)
      const event = new DragEvent('drop', { dataTransfer: data, bubbles: true, cancelable: true })
      el.dispatchEvent(event)
      return event.defaultPrevented
    }, pngBytes)

    expect(dropPrevented).toBe(true)
    await expect(goalEditor.locator('img:not(.ProseMirror-separator)')).toHaveCount(0)
    await expect(goalEditor.locator('img[src]')).toHaveCount(0)
    await expect(goalEditor).not.toContainText('data:image')
    await expect(attachmentPills(page)).toHaveCount(0)

    await goalEditor.evaluate((el) => {
      const data = new DataTransfer()
      data.setData('text/html', '<p>keep<img src="data:image/png;base64,iVBORw0KGgo=">text</p>')
      data.setData('text/plain', 'keeptext')
      el.dispatchEvent(new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }))
    })

    await expect(goalEditor).toContainText('keep')
    await expect(goalEditor).toContainText('text')
    await expect(goalEditor.locator('img:not(.ProseMirror-separator)')).toHaveCount(0)
    await expect(goalEditor.locator('img[src]')).toHaveCount(0)
    await expect(goalEditor).not.toContainText('data:image')
    await expect(attachmentPills(page)).toHaveCount(0)

    await page.locator('[data-testid="set-goal-dialog"]:visible').getByRole('button', { name: 'Cancel' }).click()
  })
})
