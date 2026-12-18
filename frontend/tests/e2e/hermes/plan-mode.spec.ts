import { expect } from '@playwright/test'
import { isObject } from '../../../src/lib/jsonPick'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { messageContents, waitForAgentIdle } from '../helpers/ui'
import { hermesTest } from '../hermes-fixtures'
import { exerciseHermesPlan, PLAN_DIRECTIVE } from './planScenario'

/** The text of the last user message of a request. */
function lastUserText(body: unknown): string {
  const messages = isObject(body) && Array.isArray(body.messages)
    ? body.messages.filter(isObject)
    : []
  return JSON.stringify(messages.findLast(message => message.role === 'user')?.content ?? '')
}

// Plan mode of Hermes is one prompt: `/plan <task>` puts the planning instructions around the task. It sets no mode,
// so the next prompt runs without them.
hermesTest('plans one task with the native plan command and leaves plan mode with the next prompt', async ({ native }) => {
  const { page } = native
  expect(lastUserText((await exerciseHermesPlan(native)).body)).toContain(PLAN_DIRECTIVE)
  for (const reload of [false, true]) {
    if (reload) {
      await page.reload()
      await waitForAgentIdle(page)
    }
    const typed = messageContents(page).filter({ hasText: '/plan Change the parser as' })
    await expect(typed).toHaveCount(1)
    await expect(typed, 'the transcript shows what the user typed').not.toContainText(PLAN_DIRECTIVE)
  }
  const next = await sendNativeAnswer(native, 'Implement the plan now.', 'The plan is implemented.')
  expect(lastUserText(next.body)).toContain('Implement the plan now.')
  expect(lastUserText(next.body)).not.toContain(PLAN_DIRECTIVE)
})
