import { exerciseSharedMemory } from '../helpers/sharedMemory'
import { museTest } from '../muse-fixtures'

museTest('gives the shared memory to the model', async ({ native }) => {
  await exerciseSharedMemory(native, { start: 'user' })
})
