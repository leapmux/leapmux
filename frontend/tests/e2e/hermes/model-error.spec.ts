import { expect } from '@playwright/test'
import { exerciseModelError } from '../helpers/nativeModelError'
import { exerciseModelRetry } from '../helpers/nativeModelRetry'
import { uniqueMarker } from '../helpers/shellArguments'
import { assistantBubbles, messageContents, sendMessage, waitForAgentIdle } from '../helpers/ui'
import { hermesTest } from '../hermes-fixtures'

hermesTest('shows the native model failure and accepts a later valid turn', async ({ native }) => {
  await exerciseModelError(native, { queueAfterFailure: 'running' })
})

hermesTest('folds native retries and resolves the retry row', async ({ native }) => {
  // Hermes repeats a failed stream once as a plain request, and announces only the call after that one.
  await exerciseModelRetry(native, {
    errors: [
      { status: 503, message: 'Service unavailable' },
      { status: 503, message: 'Service unavailable' },
    ],
  })
})

hermesTest('continues an answer whose stream broke in the same message', async ({ native }) => {
  const { page, modelScript } = native
  const rest = `RESTOFANSWER${uniqueMarker()}`
  const start = await modelScript.queue(
    {
      error: { status: 503, message: 'cut mid-stream', midStream: true },
    },
    { text: rest },
  )
  await sendMessage(page, modelScript.prompt('Stream the scripted answer.'))
  await modelScript.waitForSteps(start + 2)
  await waitForAgentIdle(page)
  // Hermes sends the received part back to the model and asks for the rest.
  const continuation = await modelScript.requestAt(start + 1)
  expect(JSON.stringify(continuation.body)).toContain('partial ')
  for (const reload of [false, true]) {
    if (reload) {
      await page.reload()
      await waitForAgentIdle(page)
    }
    await expect(messageContents(page).filter({ hasText: rest })).toHaveText(`partial ${rest}`)
    await expect(assistantBubbles(page).filter({ hasText: 'partial ' })).toHaveCount(1)
    await expect(page.locator('[data-testid="result-divider"]:visible').filter({ hasText: /failed/i })).toHaveCount(0)
  }
})
