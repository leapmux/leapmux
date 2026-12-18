import type { AgentChatMessage } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import type { ManagedNativeScenarioContext } from './nativeScenario'
import { expect } from '@playwright/test'
import { nativeMessagesHoldingText, readAllAgentMessages } from './nativeMessages'
import { selectedAgentTabId } from './nativeScenario'
import { uniqueMarker } from './shellArguments'
import { savedControlAnswer } from './ui'

/** The words of a saved answer that sent a secret, as the browser shows them. */
export const SECRET_SENT = 'Secret sent'

/** The text that the Worker stores in place of a secret (`agent.SecretPlaceholder` in Go). */
export const SECRET_PLACEHOLDER = '[secret not stored]'

/** A secret for one test: a unique marker in the shape of an API key, never a real credential. */
export function testSecret(): string {
  return `sk-e2e-${uniqueMarker()}`
}

/**
 * Require that LeapMux keeps a secret nowhere after the answer to a secret request, and return the messages that the
 * Worker stores for the agent on screen:
 *
 * - The transcript holds one saved answer that reads `savedAnswer`, before and after a reload. For an answer that never
 *   reached the agent, `savedAnswer` is null, and the transcript holds no saved answer.
 * - The text of the page never holds the secret, before and after a reload.
 * - No stored message holds the secret.
 */
export async function expectSecretKeptNowhere(
  context: Pick<ManagedNativeScenarioContext, 'page' | 'leapmuxServer'>,
  secret: string,
  savedAnswer: string | null,
): Promise<AgentChatMessage[]> {
  if (!secret.trim())
    throw new Error('The secret proof needs the secret that the user typed.')
  const { page } = context
  for (const reload of [false, true]) {
    if (reload)
      await page.reload()
    if (savedAnswer === null)
      await expect(savedControlAnswer(page), 'the transcript holds no saved answer').toHaveCount(0)
    else
      await expect(savedControlAnswer(page).filter({ hasText: savedAnswer }), `the saved answer reads ${savedAnswer}`).toHaveCount(1)
    await expect(page.locator('body'), 'the page never shows the secret').not.toContainText(secret)
  }
  const messages = await readAllAgentMessages(context, await selectedAgentTabId(page))
  expect(nativeMessagesHoldingText(messages, secret).map(message => message.id), 'no stored message holds the secret').toEqual([])
  return messages
}

/**
 * Require that LeapMux sent a secret and stores only its placeholder: the proof of {@link expectSecretKeptNowhere}
 * with the saved answer "Secret sent", and a stored message that holds the placeholder in place of the secret.
 *
 * The caller proves that the agent received the secret, because only the agent or its server can see it.
 */
export async function expectSecretSentAndRedacted(
  context: Pick<ManagedNativeScenarioContext, 'page' | 'leapmuxServer'>,
  secret: string,
): Promise<void> {
  const messages = await expectSecretKeptNowhere(context, secret, SECRET_SENT)
  expect(nativeMessagesHoldingText(messages, SECRET_PLACEHOLDER), 'a stored message holds the placeholder of the secret').not.toEqual([])
}
