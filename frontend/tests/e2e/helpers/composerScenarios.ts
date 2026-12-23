import type { Locator, Page } from '@playwright/test'
import type { ComposerScenario } from '../../../src/test-support/composerScenarios'
import { expect } from '@playwright/test'
import { composerOutlineOf } from '../../../src/test-support/composerOutline'
import { COMPOSER_KEYS, composerSteps } from '../../../src/test-support/composerScenarios'
import { focusComposer, PLATFORM_MOD } from './ui'

/** The blocks and formats of the composer, as `ComposerScenario.outline` writes them. */
export function composerOutline(editor: Locator): Promise<string> {
  return editor.evaluate(composerOutlineOf)
}

/** What a copy of the whole composer puts on the clipboard as text. This is the text that a send submits. */
export async function copyFromComposer(page: Page): Promise<string> {
  return page.evaluate(() => {
    let copied = ''
    const setData = DataTransfer.prototype.setData
    DataTransfer.prototype.setData = function (format: string, value: string) {
      if (format === 'text/plain')
        copied = value
      return setData.call(this, format, value)
    }
    try {
      document.execCommand('copy')
    }
    finally {
      DataTransfer.prototype.setData = setData
    }
    return copied
  })
}

/** Type a text of `ComposerScenario.keys`. */
export async function typeKeys(page: Page, keys: string): Promise<void> {
  for (const step of composerSteps(keys)) {
    if ('press' in step)
      await page.keyboard.press(step.press.replace('Mod', PLATFORM_MOD))
    else
      await page.keyboard.type(step.type)
  }
}

/** Empty the composer with the keys of a user. Each Backspace takes the last block out by one level. */
export async function clearComposer(page: Page, editor: Locator): Promise<void> {
  await page.keyboard.press(COMPOSER_KEYS['▣']!.replace('Mod', PLATFORM_MOD))
  await expect(async () => {
    await page.keyboard.press('Backspace')
    expect(await composerOutline(editor)).toBe('p()')
  }).toPass({
    intervals: [5, 10, 20, 50],
  })
}

export async function runComposerScenarios(page: Page, scenarios: ComposerScenario[]): Promise<void> {
  const editor = await focusComposer(page)
  for (const { keys, outline, sent } of scenarios) {
    await clearComposer(page, editor)
    await typeKeys(page, keys)
    await expect.poll(() => composerOutline(editor), {
      message: `the blocks of ${keys}`,
      intervals: [5, 10, 20, 50, 100],
    }).toBe(outline)
    await page.keyboard.press(`${PLATFORM_MOD}+a`)
    expect((await copyFromComposer(page)).trim(), `the text of ${keys}`).toBe(sent)
  }
}
