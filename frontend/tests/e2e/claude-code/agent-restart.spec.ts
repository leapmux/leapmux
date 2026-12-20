import { expect } from '@playwright/test'
import { claudeTest } from '../claude-fixtures'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { currentNativeAgent, expectSameNativeSession, nativeModelConversationTurns, nativeOptionValue, nativeScenarioModelContextText } from '../helpers/nativeScenario'
import { composerRestart, inspectRoot } from '../helpers/restart'
import { expectToastRecorded } from '../helpers/toast'
import { composerEditor, fillComposer, openWorkspace } from '../helpers/ui'

claudeTest('verifies the resumed conversation on the first real message', async ({ native }) => {
  const { page, modelScript, leapmuxServer } = native
  const prompt = 'Remember the cobalt key.'
  const answer = 'Cobalt key recorded.'
  await sendNativeAnswer(native, prompt, answer)
  const before = await currentNativeAgent(native)
  const process = await inspectRoot(leapmuxServer, before.id)
  const requests = (await modelScript.status()).requests.length
  await fillComposer(page, 'Unsent draft')
  const review = await composerRestart(page)
  await review.getByRole('button', { name: 'Restart Tab' }).click()
  await expectToastRecorded(page, 'The next message will verify the saved session.')
  await expect(composerEditor(page)).toHaveText('Unsent draft')
  expect((await modelScript.status()).requests).toHaveLength(requests)
  await fillComposer(page, '')
  const next = 'Use the saved key.'
  const request = await sendNativeAnswer(native, next, 'Used the saved key.')
  const history = nativeScenarioModelContextText(native, request)
  expect(history).toContain(prompt)
  expect(history).toContain(answer)
  expect(nativeModelConversationTurns(request).filter(turn => turn.role === 'user' && turn.text.includes(next))).toHaveLength(1)
  expect((await inspectRoot(leapmuxServer, before.id)).processInstanceId).not.toBe(process.processInstanceId)
  await page.reload()
  await openWorkspace(page, native.workspaceId)
  const after = await currentNativeAgent(native)
  expectSameNativeSession(before, after, 'manual restart')
  for (const key of ['model', 'effort', 'permissionMode'])
    expect(nativeOptionValue(after, key)).toBe(nativeOptionValue(before, key))
})
