import { copilotTest } from '../copilot-fixtures'
import { exerciseSharedMemory } from '../helpers/sharedMemory'

copilotTest('gives the shared memory to the model', async ({ native }) => {
  await exerciseSharedMemory(native, { start: 'system' })
})
