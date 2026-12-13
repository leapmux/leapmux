import { expect } from '@playwright/test'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { openNewAgentFor, openStoredSessionRow, sessionMenuTrigger } from '../helpers/nativeResume'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { deliberateWorkingDir } from '../helpers/providerWorkingDir'
import { uniqueMarker } from '../helpers/shellArguments'
import { closeNativeAgentAndWait } from '../helpers/workerTabs'
import { piTest } from '../pi-fixtures'

piTest('applies only the verified directory grants through the native provider', async ({ native }) => {
  await exerciseAgentDirectories(native)
})

piTest('disables additional directories when resuming a saved session', async ({ native, page }) => {
  await sendNativeAnswer(native, 'Save this session for the directory picker.', uniqueMarker('SAVED'))
  const source = await currentNativeAgent(native)
  expect(source.agentSessionId).not.toBe('')
  await native.waitForNativeCheckpoint?.(source.agentSessionId)
  const handle = source.resumeHandle || source.agentSessionId
  await closeNativeAgentAndWait(native, source.id)
  const launcher = await openNewAgentFor(page, native.provider, deliberateWorkingDir(
    source.workingDir,
    'The picker lists the Pi session saved in this checkout.',
  ))
  const row = await openStoredSessionRow(launcher, handle)
  await row.click()
  await expect(sessionMenuTrigger(launcher)).toHaveAttribute('data-value', handle)
  await expect(launcher.getByRole('button', { name: 'Add folder' })).toBeDisabled()
  await launcher.getByRole('button', { name: 'Cancel', exact: true }).click()
})
