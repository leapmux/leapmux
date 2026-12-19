import { expect } from '@playwright/test'
import { isObject } from '../../../src/lib/jsonPick'
import { claudeTest } from '../claude-fixtures'
import { exerciseModelError } from '../helpers/nativeModelError'

claudeTest('reports a native model error and accepts the next turn', async ({ native }) => {
  // Claude Code 2.1.347 retries HTTP 400 in Auto mode with two tool sets.
  // It drops safeguards on the last request of each sequence.
  const failed = await exerciseModelError(native, { queueAfterFailure: 'running', attempts: 10 })
  for (const [index, { body }] of failed.entries()) {
    if (!isObject(body))
      throw new TypeError(`Expected an object for Claude Code request ${index + 1}.`)
    expect(Object.hasOwn(body, 'safeguards'), `request ${index + 1}`).toBe(index !== 7 && index !== 9)
  }
})
