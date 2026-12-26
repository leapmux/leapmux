import { expect } from '@playwright/test'
import { isObject } from '../../../src/lib/jsonPick'
import { claudeTest } from '../claude-fixtures'
import { exerciseModelError } from '../helpers/nativeModelError'

claudeTest('reports a native model error and accepts the next turn', async ({ native, page }) => {
  // Claude Code 2.1.357 retries HTTP 400 in Auto mode with two tool sets across
  // its Sonnet fallback chain (claude-sonnet-5-6 -> claude-sonnet-5-5 ->
  // claude-sonnet-5, 10 requests each), emitting a model_fallback notification
  // that repeats the 400 message on each fallback. It drops safeguards on the
  // 8th and 10th request of each 10-request sequence.
  const failed = await exerciseModelError(native, {
    queueAfterFailure: 'running',
    attempts: 30,
    errorContents: page.locator('[data-testid="message-bubble"][data-category="result_divider"]:visible [data-testid="message-content"]'),
  })
  for (const [index, { body }] of failed.entries()) {
    if (!isObject(body))
      throw new TypeError(`Expected an object for Claude Code request ${index + 1}.`)
    const position = index % 10
    expect(Object.hasOwn(body, 'safeguards'), `request ${index + 1}`).toBe(position !== 7 && position !== 9)
  }
})
