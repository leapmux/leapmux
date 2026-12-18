import { devinTest } from '../devin-fixtures'
import { openProfiledNativeChild } from '../helpers/runningChildProof'
import { expectUnsupportedSubagent } from '../helpers/unsupportedSubagent'
import { DEVIN_CHILD } from './childScenario'

// Devin offers a client no method that gives a message to a running subagent.
devinTest('refuses a message to an actual running subagent', async ({ native }) => {
  await expectUnsupportedSubagent(native, {
    operation: 'send',
    openChild: () => openProfiledNativeChild(native, DEVIN_CHILD),
  })
})
