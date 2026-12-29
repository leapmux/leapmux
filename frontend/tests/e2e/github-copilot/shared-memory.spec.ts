import { join } from 'node:path'
import { copilotTest } from '../copilot-fixtures'
import { withNativeConfigurationFile } from '../helpers/nativeConfigurationFile'
import { exerciseOwnMemory } from '../helpers/ownMemory'
import { getGlobalState } from '../helpers/server'
import { exerciseSharedMemory } from '../helpers/sharedMemory'

copilotTest('gives the shared memory to the model', async ({ native }) => {
  await exerciseSharedMemory(native, { start: 'system' })
})

// Copilot 1.0.129 offers its memory tools in a session of LeapMux only when the client asks for them, and its setting
// `memory` changes nothing there. When a newer version offers them by itself, the first step of this test fails. Remove
// `isOffInLeapMux` then, so that the test proves the switch of LeapMux.
copilotTest('has no memory of its own in LeapMux', async ({ native, leapmuxServer }) => {
  await withNativeConfigurationFile({
    path: join(leapmuxServer.agentEnv.COPILOT_HOME!, 'settings.json'),
    content: JSON.stringify({ memory: true }),
    runDir: getGlobalState().tmpDir,
  }, () => exerciseOwnMemory(native, { tools: ['store_memory', 'vote_memory'], isOffInLeapMux: true }))
})
