import { exerciseSharedMemory } from '../helpers/sharedMemory'
import { opencodeTest } from '../opencode-fixtures'

opencodeTest('gives the shared memory to the model', async ({ native }) => {
  await exerciseSharedMemory(native, { start: 'user' })
})
