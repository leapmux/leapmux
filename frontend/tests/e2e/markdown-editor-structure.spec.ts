import { BACKSPACE, CODE_BLOCKS, TABLES } from '../../src/test-support/composerScenarios'
import { test } from './fixtures'
import { runComposerScenarios } from './helpers/composerScenarios'

/** The keys that change the blocks of the composer. See `markdown-editor-typing.spec.ts`. */
test.describe('Composer structure', () => {
  for (const [name, scenarios] of [
    ['takes a block out with Backspace', BACKSPACE],
    ['opens and leaves code blocks', CODE_BLOCKS],
    ['fills, leaves, and removes tables', TABLES],
  ] as const) {
    test(name, async ({ page, authenticatedWorkspace }) => {
      void authenticatedWorkspace
      await runComposerScenarios(page, scenarios)
    })
  }
})
