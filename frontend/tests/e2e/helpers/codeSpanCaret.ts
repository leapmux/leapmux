import type { Locator, Page } from '@playwright/test'
import type { CaretLine, CaretScenario, VisibleLine } from '../../../src/test-support/codeSpanCaret'
import { expect } from '@playwright/test'
import { applyCaretStep, describeCaretSteps, touchedCharacter, visibleLine } from '../../../src/test-support/codeSpanCaret'
import { focusComposer, PLATFORM_MOD } from './ui'

type TypeText = (text: string) => Promise<void>

interface LineOnScreen extends VisibleLine {
  /** The character that the drawn caret touches, null while the native caret shows, or what is wrong. */
  touched: string | null
}

function readLine(editor: Locator): Promise<LineOnScreen> {
  return editor.evaluate((root) => {
    const paragraph = root.querySelector('p')!
    const content = Array.from(paragraph.childNodes, node => node.nodeName === 'CODE'
      ? `|${node.textContent}|`
      : node.textContent).join('')
    const { focusNode, focusOffset } = document.getSelection()!
    const beforeCaret = document.createRange()
    beforeCaret.selectNodeContents(paragraph)
    beforeCaret.setEnd(focusNode!, focusOffset)

    const readTouched = (): string | null => {
      const caret = root.parentElement!.querySelector('.code-span-caret')!
      const isDrawn = getComputedStyle(caret).display !== 'none'
      const isNativeHidden = getComputedStyle(root).caretColor === 'rgba(0, 0, 0, 0)'
      if (isDrawn !== isNativeHidden)
        return `drawn caret: ${isDrawn}, native caret: ${!isNativeHidden}`
      if (!isDrawn)
        return null
      const { left, top, bottom } = caret.getBoundingClientRect()
      // The end of the text before the caret, and the start of the text after it.
      const edges: { before?: DOMRect | undefined, after?: DOMRect | undefined } = {}
      let offset = 0
      for (const node of paragraph.childNodes) {
        const text = document.createRange()
        text.selectNodeContents(node)
        const rects = text.getClientRects()
        if (offset === beforeCaret.toString().length)
          edges.after = rects[0]
        offset += node.textContent!.length
        if (offset === beforeCaret.toString().length)
          edges.before = rects[rects.length - 1]
      }
      const touches = (x: number | undefined, line: DOMRect | undefined) =>
        x !== undefined && Math.abs(left - x) <= 1 && line !== undefined && Math.abs(top - line.top) <= 1 && Math.abs(bottom - line.bottom) <= 1
      if (touches(edges.before?.right, edges.before))
        return 'before'
      // Without a character after the span, the caret touches the background of the span.
      const background = Array.from(paragraph.querySelectorAll('code')).at(-1)!.getBoundingClientRect()
      if (edges.after
        ? touches(edges.after.left, edges.after)
        : touches(background.right, edges.before)) {
        return 'after'
      }
      return `caret at ${left},${top}-${bottom}, text ends at ${edges.before?.right}, starts at ${edges.after?.left}`
    }
    return {
      content,
      beforeCaret: beforeCaret.toString(),
      touched: readTouched(),
    }
  })
}

/** Wait until the editor shows `line`, with the caret on the correct side of a boundary. `message` says what the test did, for a failure. */
export async function expectLine(editor: Locator, line: CaretLine, message: string): Promise<void> {
  await expect.poll(() => readLine(editor), {
    message: `${message} gives ${line}`,
    // ProseMirror reads a caret that the browser moved in the next `selectionchange`
    // event. The default first interval of 100 ms makes each walk several times slower.
    intervals: [5, 10, 20, 50, 100, 250],
  }).toEqual({
    ...visibleLine(line),
    touched: touchedCharacter(line),
  })
}

/** Replace the draft with `content`, and leave the caret at its end. A typed span leaves the caret outside it. */
export async function startLine(page: Page, editor: Locator, content: string): Promise<void> {
  await page.keyboard.press(`${PLATFORM_MOD}+a`)
  await page.keyboard.press('Backspace')
  await page.keyboard.type(content.replaceAll('|', '`'))
  await expectLine(editor, `${content}^`, `typing ${content}`)
}

/**
 * Do each step in the model and in the editor, and compare the two after it. A step that
 * another scenario already checks needs no comparison here, and a comparison is slow.
 */
export async function runScenarios(page: Page, scenarios: CaretScenario[], typeText: TypeText = text => page.keyboard.type(text)): Promise<void> {
  const editor = await focusComposer(page)
  for (const scenario of scenarios) {
    await startLine(page, editor, scenario.content)
    let line: CaretLine = `${scenario.content}^`
    for (const [index, step] of scenario.steps.entries()) {
      if ('type' in step)
        await typeText(step.type)
      else
        await page.keyboard.press(step.press)
      line = applyCaretStep(line, step)
      if (index >= scenario.checkedSteps)
        await expectLine(editor, line, describeCaretSteps(scenario, index + 1))
    }
  }
}
