import type { Locator, Page } from '@playwright/test'
import type { CaretLine, CaretScenario, VisibleLine } from '../../../src/test-support/codeSpanCaret'
import { expect } from '@playwright/test'
import { applyCaretStep, describeCaretSteps, visibleLine } from '../../../src/test-support/codeSpanCaret'
import { focusComposer, PLATFORM_MOD } from './ui'

type TypeText = (text: string) => Promise<void>

function readLine(editor: Locator): Promise<VisibleLine> {
  return editor.evaluate((root) => {
    const paragraph = root.querySelector('p')!
    const content = Array.from(paragraph.childNodes, node => node.nodeName === 'CODE'
      ? `|${node.textContent}|`
      : node.textContent).join('')
    const { focusNode, focusOffset } = document.getSelection()!
    const beforeCaret = document.createRange()
    beforeCaret.selectNodeContents(paragraph)
    beforeCaret.setEnd(focusNode!, focusOffset)
    return {
      content,
      beforeCaret: beforeCaret.toString(),
    }
  })
}

/** Wait until the editor shows `line`. `message` says what the test did, for a failure. */
export async function expectLine(editor: Locator, line: CaretLine, message: string): Promise<void> {
  await expect.poll(() => readLine(editor), `${message} gives ${line}`).toEqual(visibleLine(line))
}

/** Replace the draft with `content`, and leave the caret at its end. A typed span leaves the caret outside it. */
export async function startLine(page: Page, editor: Locator, content: string): Promise<void> {
  await page.keyboard.press(`${PLATFORM_MOD}+a`)
  await page.keyboard.press('Backspace')
  await page.keyboard.type(content.replaceAll('|', '`'))
  await expectLine(editor, `${content}^`, `typing ${content}`)
}

/** Do each step in the model and in the editor, and compare the two after the step. */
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
      await expectLine(editor, line, describeCaretSteps(scenario, index + 1))
    }
  }
}
