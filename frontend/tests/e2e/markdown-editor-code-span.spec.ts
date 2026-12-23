import { turnAtEachStop, typeAtEachStop } from '../../src/test-support/codeSpanCaret'
import { test } from './fixtures'
import { runScenarios } from './helpers/codeSpanCaret'

/**
 * Caret movement across the boundary of an inline code span in the composer.
 *
 * `src/test-support/codeSpanCaret.ts` explains the model and holds the scenarios.
 * `src/lib/editor/keyboardPlugins.codeSpan.test.ts` runs the same scenarios in CI, but
 * it moves the caret between two ordinary characters itself. Here the browser moves
 * it, and the browser also types into the DOM, which ProseMirror then reads.
 *
 * `markdown-editor-code-span-input.spec.ts` holds the other half. The launcher runs
 * spec files in parallel, so two files take half the time of one.
 */

test.describe('Composer code span caret', () => {
  test('types several characters at each stop', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    await runScenarios(page, typeAtEachStop('XYZ'))
  })

  test('turns around at each stop', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    await runScenarios(page, turnAtEachStop('XY'))
  })
})
