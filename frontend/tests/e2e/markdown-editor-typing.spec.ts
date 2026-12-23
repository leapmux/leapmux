import { expect } from '@playwright/test'
import { ESCAPED_PAIRS, FORMAT_RESET, FORMATS, LINES, LISTS, NEEDED_ESCAPES, OVERLAPS, PLAIN_TEXT, TAKEN_BACK } from '../../src/test-support/composerScenarios'
import { test } from './fixtures'
import { composerOutline, copyFromComposer, runComposerScenarios } from './helpers/composerScenarios'
import { focusComposer, PLATFORM_MOD } from './helpers/ui'

/**
 * What the composer makes of typed keys, and the text that leaves it.
 *
 * `src/test-support/composerScenarios.ts` holds the scenarios, and
 * `editorSetup.scenarios.test.ts` runs most of them in CI. Here the browser handles the
 * keys. `markdown-editor-structure.spec.ts` holds the other half, because the launcher
 * runs spec files in parallel.
 */
test.describe('Composer typing', () => {
  for (const [name, scenarios] of [
    ['leaves commands and code as typed', PLAIN_TEXT],
    ['formats whole words, and nothing in code', FORMATS],
    ['formats an overlapping pair only as Markdown reads it', OVERLAPS],
    ['keeps a pair plain after a backslash', ESCAPED_PAIRS],
    ['takes a format back with Backspace and undo', TAKEN_BACK],
    ['escapes only what would render differently', NEEDED_ESCAPES],
    ['breaks lines', LINES],
    ['makes lists that keep the typed marker', LISTS],
    ['ends a format with its last text', FORMAT_RESET],
  ] as const) {
    test(name, async ({ page, authenticatedWorkspace }) => {
      void authenticatedWorkspace
      await runComposerScenarios(page, scenarios)
    })
  }

  test('makes an emphasis with the shortcut', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    const editor = await focusComposer(page)
    await page.keyboard.type('a ')
    await page.keyboard.press(`${PLATFORM_MOD}+i`)
    await page.keyboard.type('b')
    await page.keyboard.press(`${PLATFORM_MOD}+i`)
    await page.keyboard.type(' c')
    await expect.poll(() => composerOutline(editor)).toBe('p(a i(b) c)')
    await page.keyboard.press(`${PLATFORM_MOD}+a`)
    expect(await copyFromComposer(page)).toBe('a *b* c')
  })
})
