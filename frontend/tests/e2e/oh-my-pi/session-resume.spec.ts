import { expect } from '@playwright/test'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { exerciseSessionResume } from '../helpers/nativeLifecycle'
import { currentNativeAgent, expectSameNativeSession, nativeScenarioModelContextText } from '../helpers/nativeScenario'
import { exerciseWorkerRestart } from '../helpers/nativeWorkerRestart'
import { composerRestart, inspectRoot } from '../helpers/restart'
import { expectToastRecorded } from '../helpers/toast'
import { ohMyPiTest } from '../ohmypi-fixtures'
import { createProviderProcessTest } from '../provider-fixture-factory'
import { nativeContext, OH_MY_PI_AGENT } from './scenarios'

ohMyPiTest('reopens the native picker handle and restores the saved transcript', async ({ native }) => {
  await exerciseSessionResume(native)
})

const restartTest = createProviderProcessTest({ agent: OH_MY_PI_AGENT, nativeContext })

for (const restart of ['worker', 'hub-and-worker'] as const) {
  restartTest(`retains native context and transcript after a ${restart} restart`, async ({ native, separateHubWorker }) => {
    await exerciseWorkerRestart(native, separateHubWorker, restart)
  })
}

ohMyPiTest('delivers live output after manual file resume', async ({ native }) => {
  const { page, leapmuxServer } = native
  await sendNativeAnswer(native, 'Remember the copper key.', 'The copper key is stored.')
  const before = await currentNativeAgent(native)
  const process = await inspectRoot(leapmuxServer, before.id)
  const dialog = await composerRestart(page)
  await dialog.getByRole('button', { name: 'Restart Tab' }).click()
  await expectToastRecorded(page, /Restarted /)
  expect((await inspectRoot(leapmuxServer, before.id)).processInstanceId).not.toBe(process.processInstanceId)
  const request = await sendNativeAnswer(native, 'Use the stored key.', 'Resumed the file.')
  expect(nativeScenarioModelContextText(native, request)).toContain('The copper key is stored.')
  expectSameNativeSession(before, await currentNativeAgent(native), 'manual file resume')
})
