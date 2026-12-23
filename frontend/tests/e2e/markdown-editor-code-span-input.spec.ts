import type { CaretLine } from '../../src/test-support/codeSpanCaret'
import { expect } from '@playwright/test'
import { ARROW_KEYS, typeAtEachStop, typeOnTheWay } from '../../src/test-support/codeSpanCaret'
import { test } from './fixtures'
import { expectLine, runScenarios, startLine } from './helpers/codeSpanCaret'
import { composeText } from './helpers/ime'
import { focusComposer, PLATFORM_MOD } from './helpers/ui'

/**
 * Text input on both sides of the boundary of an inline code span in the composer.
 * See `markdown-editor-code-span.spec.ts` for the model and for the unit test.
 */

test.describe('Composer code span input', () => {
  for (const text of ['X', 'XYZ', ' X ']) {
    test(`types "${text}" at each stop on the way through a line`, async ({ page, authenticatedWorkspace }) => {
      void authenticatedWorkspace
      await runScenarios(page, typeOnTheWay(text))
    })
  }

  for (const key of ARROW_KEYS) {
    test(`composes several syllables at each stop that ${key} reaches`, async ({ page, authenticatedWorkspace }) => {
      void authenticatedWorkspace
      const cdp = await page.context().newCDPSession(page)
      await runScenarios(page, typeAtEachStop('한글', key), async (text) => {
        for (const syllable of text) {
          await composeText(cdp, 'ㅎ', 'whole-text')
          await composeText(cdp, syllable, 'whole-text')
          await cdp.send('Input.insertText', { text: syllable })
        }
      })
    })
  }

  test('leaves a span when a deletion removes its last character', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    const editor = await focusComposer(page)
    const cases: [content: string, keys: string[], line: CaretLine][] = [
      [
        'a|b|',
        ['ArrowLeft', 'Backspace'],
        'aXYZ^',
      ],
      [
        '|b|',
        ['ArrowLeft', 'Backspace'],
        'XYZ^',
      ],
      [
        'a|🙂|c',
        ['ArrowLeft', 'ArrowLeft', 'Backspace'],
        'aXYZ^c',
      ],
      [
        'a|b|c',
        [
          'ArrowLeft',
          'ArrowLeft',
          'ArrowLeft',
          'Delete',
        ],
        'aXYZ^c',
      ],
      [
        '|ab|c',
        [`${PLATFORM_MOD}+a`, 'Backspace'],
        'XYZ^',
      ],
      // The span keeps a character, so the caret stays inside.
      [
        'a|bcd|',
        ['ArrowLeft', 'Backspace'],
        'a|bcXYZ^|',
      ],
    ]
    for (const [content, keys, line] of cases) {
      await startLine(page, editor, content)
      for (const key of keys)
        await page.keyboard.press(key)
      await page.keyboard.type('XYZ')
      await expectLine(editor, line, `${content}^ ${keys.join(' ')} "XYZ"`)
    }
  })

  test('draws no caret during a composition or without the focus', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    const cdp = await page.context().newCDPSession(page)
    const editor = await focusComposer(page)
    const drawnCaret = editor.locator('xpath=following-sibling::*[contains(@class, "code-span-caret")]')
    await startLine(page, editor, 'a|b|c')
    await page.keyboard.press('ArrowLeft')
    await expectLine(editor, 'a|b|^c', 'ArrowLeft')
    await expect(drawnCaret).toBeVisible()

    await composeText(cdp, 'ㅎ', 'whole-text')
    await expect(drawnCaret).toBeHidden()
    await cdp.send('Input.insertText', { text: '하' })
    await page.keyboard.press('ArrowLeft')
    await expectLine(editor, 'a|b|^하c', 'the composed syllable, then ArrowLeft')
    await expect(drawnCaret).toBeVisible()

    await editor.evaluate(root => (root as HTMLElement).blur())
    await expect(drawnCaret).toBeHidden()
    await editor.evaluate(root => (root as HTMLElement).focus())
    await expect(drawnCaret).toBeVisible()
  })

  test('keeps the drawn caret at the text when the line wraps', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    const editor = await focusComposer(page)
    const words = 'several words before the span '
    await startLine(page, editor, `${words}|code|`)
    const lineHeight = await editor.locator('p').evaluate(paragraph => paragraph.getBoundingClientRect().height)
    await page.addStyleTag({ content: '[data-testid="agent-editor-panel"] { max-width: 260px; }' })
    await expect.poll(() => editor.locator('p').evaluate(paragraph => paragraph.getBoundingClientRect().height), 'the line wraps')
      .toBeGreaterThan(lineHeight)
    await expectLine(editor, `${words}|code|^`, 'a narrow composer')
  })

  test('starts and removes a span with the shortcut', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    const editor = await focusComposer(page)
    await startLine(page, editor, 'a')
    await page.keyboard.press(`${PLATFORM_MOD}+e`)
    await page.keyboard.type('bcd')
    await expectLine(editor, 'a|bcd^|', 'the shortcut, then "bcd"')
    await page.keyboard.press(`${PLATFORM_MOD}+e`)
    await expectLine(editor, 'abcd^', 'the shortcut inside the span')
    await page.keyboard.type('ef')
    await expectLine(editor, 'abcdef^', '"ef" after the span is gone')
  })
})
