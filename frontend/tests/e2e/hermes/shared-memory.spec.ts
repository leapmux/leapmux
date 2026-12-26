import { exerciseSharedMemory } from '../helpers/sharedMemory'
import { hermesTest } from '../hermes-fixtures'

hermesTest('gives the shared memory to the model', async ({ native }) => {
  await exerciseSharedMemory(native, { start: 'user' })
})
